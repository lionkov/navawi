package navawi

import (
	"bytes"
	"fmt"
	"math/rand"
	"testing"
)

// pathDiffers compares, from the level from up, what the path got holds
// with what the path want holds: the block, the offsets of its entry and,
// above the leaves, the entry's place in the node. It returns a
// description of the first difference, or "".
func pathDiffers(got, want *BTPath, from int) string {
	if got.levels != want.levels {
		return fmt.Sprintf("%d levels, want %d", got.levels, want.levels)
	}
	for l := from; l < got.levels; l++ {
		g, w := &got.entries[l], &want.entries[l]
		if g.Block != w.Block || g.start != w.start || g.end != w.end {
			return fmt.Sprintf("level %d: at %d to %d, want %d to %d (same block: %v)", l, g.start, g.end, w.start, w.end, g.Block == w.Block)
		}
		if l > 0 && (g.pos != w.pos || g.entnum != w.entnum) {
			return fmt.Sprintf("level %d: entry %d of %d, want %d of %d", l, g.pos, g.entnum, w.pos, w.entnum)
		}
	}
	return ""
}

// stepFile writes a file of three levels whose leaves have different
// sizes, with holes among them. It returns the root and the offset at
// which each leaf and each hole begins.
func stepFile(t *testing.T, st *Store) (uint64, []uint64) {
	t.Helper()
	rnd := rand.New(rand.NewSource(5))
	root, size := uint64(0), uint64(0)
	add := func(count int, data []byte) {
		t.Helper()
		nroot, err := st.Write(root, size, size, count, data, BTData)
		if err != nil {
			t.Fatal(err)
		}
		if root != 0 {
			if err := st.Forget(root); err != nil {
				t.Fatal(err)
			}
		}
		root, size = nroot, size+uint64(count)
	}
	for i := 0; i < 60; i++ {
		data := make([]byte, 100+rnd.Intn(400))
		if i%5 == 0 {
			// more than a leaf: a full leaf and the rest beside it
			data = make([]byte, 600+rnd.Intn(1000))
		}
		rnd.Read(data)
		add(len(data), data)
		add(2+rnd.Intn(900), nil)
	}

	var starts []uint64
	holes := 0
	prev := uint64(0)
	for _, end := range leafEnds(t, st, root) {
		if end-prev < 2 {
			t.Fatalf("a leaf of %d bytes; the test wants two or more", end-prev)
		}
		starts = append(starts, prev)
		prev = end
	}
	for _, off := range starts {
		bp, err := st.find(root, off+1)
		if err != nil {
			t.Fatal(err)
		}
		if bp.levels != 3 {
			t.Fatalf("the file has %d levels; the test wants 3", bp.levels)
		}
		if bp.entries[0].Block == nil {
			holes++
		}
		bp.Release()
	}
	if holes != 60 {
		t.Fatalf("the file has %d holes; the test wants 60", holes)
	}
	return root, starts
}

// A path that steps from leaf to leaf, forward and back, holds at every
// level what a path found from the root holds: the block, the offsets of
// its entry, and the entry's place in its node. So does a path that
// steps from node to node, from that level up.
func TestPathSteps(t *testing.T) {
	st, _ := newTestStore(t, 1024*1024, testConfig)
	defer st.Close()
	root, starts := stepFile(t, st)

	// found returns the path to the second byte of the leaf or the
	// hole: find puts the first byte's offset in the leaf before.
	found := func(i int) *BTPath {
		t.Helper()
		bp, err := st.find(root, starts[i]+1)
		if err != nil {
			t.Fatal(err)
		}
		return bp
	}

	bp := found(0)
	for i := 1; i < len(starts); i++ {
		if moved, err := bp.next(0); err != nil || !moved {
			t.Fatalf("leaf %d: next: %v, %v", i, moved, err)
		}
		want := found(i)
		if d := pathDiffers(bp, want, 0); d != "" {
			t.Fatalf("after %d steps forward, %s", i, d)
		}
		want.Release()
	}
	if moved, err := bp.next(0); err != nil || moved {
		t.Fatalf("next at the last leaf: %v, %v", moved, err)
	}
	for i := len(starts) - 2; i >= 0; i-- {
		if moved, err := bp.prev(0); err != nil || !moved {
			t.Fatalf("leaf %d: prev: %v, %v", i, moved, err)
		}
		want := found(i)
		if d := pathDiffers(bp, want, 0); d != "" {
			t.Fatalf("back at leaf %d, %s", i, d)
		}
		want.Release()
	}
	if moved, err := bp.prev(0); err != nil || moved {
		t.Fatalf("prev at the first leaf: %v, %v", moved, err)
	}
	bp.Release()

	// The first and the last leaf of each node above the leaves.
	var firsts, lasts []int
	var node *Block
	for i := range starts {
		fp := found(i)
		if b := fp.entries[1].Block; b != node {
			node = b
			firsts = append(firsts, i)
			lasts = append(lasts, i)
		}
		lasts[len(lasts)-1] = i
		fp.Release()
	}
	if len(firsts) < 4 {
		t.Fatalf("the file has %d nodes above its leaves; the test wants 4 or more", len(firsts))
	}

	bp = found(0)
	for k := 1; k < len(firsts); k++ {
		if moved, err := bp.next(1); err != nil || !moved {
			t.Fatalf("node %d: next: %v, %v", k, moved, err)
		}
		want := found(firsts[k])
		if d := pathDiffers(bp, want, 1); d != "" {
			t.Fatalf("after %d steps forward from node to node, %s", k, d)
		}
		want.Release()
	}
	if moved, err := bp.next(1); err != nil || moved {
		t.Fatalf("next at the last node: %v, %v", moved, err)
	}
	for k := len(firsts) - 2; k >= 0; k-- {
		if moved, err := bp.prev(1); err != nil || !moved {
			t.Fatalf("node %d: prev: %v, %v", k, moved, err)
		}
		// a step back leaves the path at the node's last entry
		want := found(lasts[k])
		if d := pathDiffers(bp, want, 1); d != "" {
			t.Fatalf("back at node %d, %s", k, d)
		}
		want.Release()
	}
	bp.Release()
}

// A path that seeks to an offset holds what a path found from the root to
// that offset holds: the block and the offsets of its entry, at every
// level. In a file of one leaf seek left the end of the leaf at zero,
// unless the offset was inside the leaf and the path already there.
func TestPathSeeks(t *testing.T) {
	st, _ := newTestStore(t, 1024*1024, testConfig)
	defer st.Close()

	seeks := func(t *testing.T, root uint64, offsets []uint64) {
		t.Helper()
		for _, from := range offsets {
			for _, to := range offsets {
				bp, err := st.find(root, from)
				if err != nil {
					t.Fatal(err)
				}
				if err := bp.seek(to); err != nil {
					t.Fatalf("from %d to %d: %v", from, to, err)
				}
				want, err := st.find(root, to)
				if err != nil {
					t.Fatal(err)
				}
				if d := pathDiffers(bp, want, 0); d != "" {
					t.Fatalf("from %d to %d: %s", from, to, d)
				}
				bp.Release()
				want.Release()
			}
		}
	}

	t.Run("one leaf", func(t *testing.T) {
		data := make([]byte, 100)
		root, err := st.Write(0, 0, 0, len(data), data, BTData)
		if err != nil {
			t.Fatal(err)
		}
		if levels := fileLevels(t, st, root); levels != 1 {
			t.Fatalf("the file has %d levels; the test wants 1", levels)
		}
		// the start, inside, the end, and past the end
		seeks(t, root, []uint64{0, 1, 40, 99, 100, 101, 150})
	})

	t.Run("three levels", func(t *testing.T) {
		root, starts := stepFile(t, st)
		size, err := st.Size(root)
		if err != nil {
			t.Fatal(err)
		}
		// where a leaf or a hole begins, its second byte, and past the end
		offsets := []uint64{size, size + 1, size + 700}
		for i := 0; i < len(starts); i += 7 {
			offsets = append(offsets, starts[i], starts[i]+1)
		}
		seeks(t, root, offsets)
	})
}

// fileLevels returns the number of levels of the file: 1 if it is one
// leaf.
func fileLevels(t *testing.T, st *Store, root uint64) int {
	t.Helper()
	bp, err := st.find(root, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer bp.Release()
	return bp.levels
}

// A write that leaves a file shorter leaves it no more levels than its
// blocks need, and a write inside a file of one leaf leaves it one leaf.
// A full leaf that the write does not copy keeps a node above it: the
// leaf itself is not the root.
func TestFileShrinks(t *testing.T) {
	leaf := testConfig.Maxdatablocksz
	const nleaves = 48 // three levels, at 16 entries a node
	for _, c := range []struct {
		name       string
		size       int // of the file before the write
		start, end int // what the write replaces
		count      int // with as many bytes
		levels     int
		nodes      []int // the entries of the nodes above the leaves
	}{
		{"one leaf, its start written again", 100, 0, 10, 10, 1, nil},
		{"one leaf, written in its middle", 100, 40, 50, 10, 1, nil},
		{"cut to 100 bytes", nleaves * leaf, 100, nleaves * leaf, 0, 1, nil},
		{"cut to one leaf, which stays", nleaves * leaf, leaf, nleaves * leaf, 0, 2, []int{1}},
		{"cut to five leaves", nleaves * leaf, 5 * leaf, nleaves * leaf, 0, 2, []int{5}},
		{"cut to twenty leaves", nleaves * leaf, 20 * leaf, nleaves * leaf, 0, 3, []int{16, 4}},
		{"all but the last 100 bytes removed", nleaves * leaf, 0, nleaves*leaf - 100, 0, 1, nil},
		{"all but the last leaf removed, which stays", nleaves * leaf, 0, (nleaves - 1) * leaf, 0, 2, []int{1}},
		{"all removed", nleaves * leaf, 0, nleaves * leaf, 0, 0, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			st, _ := newTestStore(t, 1024*1024, testConfig)
			defer st.Close()
			rnd := rand.New(rand.NewSource(int64(c.size + c.start)))
			model := make([]byte, c.size)
			rnd.Read(model)
			root, err := st.Write(0, 0, 0, len(model), model, BTData)
			if err == nil {
				err = st.Sync(root)
			}
			if err != nil {
				t.Fatal(err)
			}
			if c.size > leaf && fileLevels(t, st, root) != 3 {
				t.Fatalf("the file has %d levels; the test wants 3", fileLevels(t, st, root))
			}

			// write makes the change in the file and in the model, and
			// compares them.
			write := func(start, end, count int) {
				t.Helper()
				data := make([]byte, count)
				rnd.Read(data)
				nroot, err := st.Write(root, uint64(start), uint64(end), count, data, BTData)
				if err != nil {
					t.Fatal(err)
				}
				model = splice(model, uint64(start), uint64(end), count, data)
				root = nroot
				if root == 0 {
					if len(model) != 0 {
						t.Fatalf("no file, and a model of %d bytes", len(model))
					}
					return
				}
				if got, err := readFile(st, root); err != nil || !bytes.Equal(got, model) {
					t.Fatalf("the file of %d bytes is not the model of %d (%v)", len(got), len(model), err)
				}
				if n, err, _ := st.Read(root, uint64(len(model)), make([]byte, 10), true); n != 0 || err != nil {
					t.Fatalf("a read at the end of the file: %d bytes, %v", n, err)
				}
			}

			write(c.start, c.end, c.count)
			if c.levels == 0 {
				if root != 0 {
					t.Fatalf("the empty file has the root %d", root)
				}
			} else if got := fileLevels(t, st, root); got != c.levels {
				t.Errorf("the file of %d bytes has %d levels, want %d", len(model), got, c.levels)
			} else if c.nodes != nil {
				if got := nodeEntries(t, st, root); fmt.Sprint(got) != fmt.Sprint(c.nodes) {
					t.Errorf("the nodes above the leaves have %v entries, want %v", got, c.nodes)
				}
			}

			// The file grows again from what is left of it.
			write(len(model), len(model), nleaves*leaf)
			if got := fileLevels(t, st, root); got != 3 {
				t.Errorf("grown again to %d bytes, the file has %d levels, want 3", len(model), got)
			}
			if err := st.Sync(root); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// Through writes of every kind, among them cuts that leave a few leaves
// or none, a file is what its model is, a read at its end reads nothing,
// and its root, if it is an index node of one entry, is the node above a
// leaf or a hole: no node has for its only content another node.
func TestRootAfterRandomWrites(t *testing.T) {
	const maxsize = 64 * 1024
	leaf := testConfig.Maxdatablocksz
	st, _ := newTestStore(t, 8*1024*1024, testConfig)
	defer st.Close()
	rnd := rand.New(rand.NewSource(11))
	var model []byte
	root := uint64(0)
	deepest, cuts := 0, 0
	for i := 0; i < 3000; i++ {
		size := len(model)
		start := 0
		if size > 0 {
			start = rnd.Intn(size + 1)
		}
		count := 1 + rnd.Intn(3000)
		end := start + count
		data := make([]byte, count)
		rnd.Read(data)
		switch op := rnd.Intn(20); {
		case size > maxsize || op == 0:
			// remove
			data, count = nil, 0
			end = start + rnd.Intn(4096)
		case op == 1:
			// insert
			end = start
		case op == 2:
			// a hole
			data, end = nil, start
		case op == 3:
			// cut the file to a few leaves or to none
			start = rnd.Intn(4*leaf) % (size + 1)
			data, count, end = nil, 0, size
			cuts++
		case op == 4:
			// remove the start of the file, but for a few leaves
			start = 0
			data, count, end = nil, 0, max(0, size-rnd.Intn(4*leaf))
			cuts++
		}

		nroot, err := st.Write(root, uint64(start), uint64(end), count, data, BTData)
		if err != nil {
			t.Fatalf("write %d: %v", i, err)
		}
		model = splice(model, uint64(start), uint64(end), count, data)
		if root != 0 {
			if err = st.Forget(root); err != nil {
				t.Fatalf("write %d: Forget: %v", i, err)
			}
		}
		root = nroot
		what := fmt.Sprintf("write %d, of %d bytes in place of %d to %d", i, count, start, end)
		if root == 0 {
			if len(model) != 0 {
				t.Fatalf("%s: no file, and a model of %d bytes", what, len(model))
			}
			continue
		}
		if rnd.Intn(3) == 0 {
			if err = st.Sync(root); err != nil {
				t.Fatalf("write %d: Sync: %v", i, err)
			}
		}
		if got, err := readFile(st, root); err != nil || !bytes.Equal(got, model) {
			t.Fatalf("%s: the file of %d bytes is not the model of %d (%v)", what, len(got), len(model), err)
		}
		if n, err, _ := st.Read(root, uint64(len(model)), make([]byte, 10), true); n != 0 || err != nil {
			t.Fatalf("%s: a read at the end of the file: %d bytes, %v", what, n, err)
		}

		bp, err := st.find(root, 0)
		if err != nil {
			t.Fatal(err)
		}
		deepest = max(deepest, bp.levels)
		if bp.levels > 2 && bp.entries[bp.levels-1].entnum == 1 {
			t.Fatalf("%s: the file of %d bytes has %d levels, and its root one entry", what, len(model), bp.levels)
		}
		bp.Release()
	}
	if deepest < 3 || cuts < 100 {
		t.Fatalf("the file had %d levels at most and was cut %d times; the test wants 3 levels and 100 cuts", deepest, cuts)
	}
}
