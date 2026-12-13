package navawi

import (
	"bytes"
	"math/bits"
	"slices"
	"sync"
	"testing"
)

// The configuration of the extent tests: a commit and a segment large
// enough that a file of forty leaves lies in one fragment.
var extentConfig = func() Config {
	conf := testConfig
	conf.Maxuncommitted = 1 << 20
	conf.Segmentsz = 1 << 20
	return conf
}()

// A testShape is where a file's blocks lie: its leaves of plain data in
// the order of the file, and its index nodes, each as the disk offsets
// of its start and its end. roots are the files that its entries name.
type testShape struct {
	leaves, nodes [][2]uint64
	roots         []uint64
}

// shapeOf adds to sh the blocks under the committed block id. It reads
// through the block cache, and takes the length of each leaf from the
// leaf, as Store.Extents does not.
func shapeOf(t *testing.T, st *Store, id uint64, sh *testShape) {
	t.Helper()
	b, err := st.bc.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	b.RLock()
	at := [2]uint64{idOffset(b.Offset), idOffset(b.Offset) + uint64(blockSpace(b.Length))}
	blktype := b.Type()
	esize := EntrySize(blktype)
	if isNode(blktype) {
		esize = BTEntrySize
	}
	var ids []uint64
	if esize != 0 {
		for data := b.Data; len(data) >= esize; data = data[esize:] {
			child, _ := gint64(data)
			ids = append(ids, child)
		}
	}
	b.RUnlock()
	if id%2 != 0 || b.Offset != id {
		t.Fatalf("the block %d is not committed", id)
	}

	switch {
	case isNode(blktype):
		sh.nodes = append(sh.nodes, at)
		for _, child := range ids {
			if child != IDNull {
				shapeOf(t, st, child, sh)
			}
		}
	case esize != 0:
		for _, child := range ids {
			if child != IDNull && child != IDInval {
				sh.roots = append(sh.roots, child)
			}
		}
	default:
		sh.leaves = append(sh.leaves, at)
	}
}

// extentsOf counts the extents of a shape by another way than
// Store.Extents: a leaf continues an extent if every unit of blockAlign
// bytes between it and the leaf before lies in an index node of the
// file. strict counts a node between two leaves as a break. Where a leaf
// does not continue the extent, the bytes from the first unit that is
// not the file's to the leaf are added to gaps, by the number of their
// bits, or the leaf is counted in back if it lies before that unit.
func (sh *testShape) extentsOf(strict bool, gaps *[]uint64, back *uint64) uint64 {
	own := map[uint64]bool{}
	if !strict {
		for _, n := range sh.nodes {
			for off := n[0]; off < n[1]; off += blockAlign {
				own[off] = true
			}
		}
	}
	n := uint64(1)
	for i := 1; i < len(sh.leaves); i++ {
		end, next := sh.leaves[i-1][1], sh.leaves[i][0]
		for own[end] {
			end += blockAlign
		}
		if end == next {
			continue
		}
		n++
		if next < end {
			*back++
			continue
		}
		nbits := 0
		for d := next - end; d != 0; d >>= 1 {
			nbits++
		}
		for len(*gaps) <= nbits {
			*gaps = append(*gaps, 0)
		}
		(*gaps)[nbits]++
	}
	return n
}

// layoutOf is what Store.Extents should report of the committed root id.
func layoutOf(t *testing.T, st *Store, id uint64) (all, long Layout, gaps []uint64, back uint64) {
	t.Helper()
	seen := map[uint64]bool{}
	roots := []uint64{id}
	for len(roots) > 0 {
		id := roots[0]
		roots = roots[1:]
		if seen[id] {
			continue
		}
		seen[id] = true
		var sh testShape
		shapeOf(t, st, id, &sh)
		roots = append(roots, sh.roots...)
		if len(sh.leaves) == 0 {
			continue
		}
		var bytes uint64
		for _, l := range sh.leaves {
			bytes += l[1] - l[0]
		}
		extents := sh.extentsOf(false, &gaps, &back)
		for _, l := range []*Layout{&all, &long} {
			if l == &long && len(sh.leaves) < 2 {
				continue
			}
			l.Files++
			l.Leaves += uint64(len(sh.leaves))
			l.Bytes += bytes
			l.Extents += extents
		}
	}
	return all, long, gaps, back
}

// breaks is the number of ends of extents that e has a gap for.
func breaks(e *Extents) uint64 {
	n := e.Back
	for _, g := range e.Gaps {
		n += g
	}
	return n
}

// checkExtents checks that Store.Extents reports of root what layoutOf
// finds, and returns it.
func checkExtents(t *testing.T, st *Store, root uint64) *Extents {
	t.Helper()
	e, err := st.Extents(root)
	if err != nil {
		t.Fatal(err)
	}
	all, long, gaps, back := layoutOf(t, st, diskID(t, st, root))
	if e.All != all || e.Long != long {
		t.Fatalf("the extents of %d: all %+v, long %+v; want %+v and %+v", root, e.All, e.Long, all, long)
	}
	if !slices.Equal(e.Gaps, gaps) || e.Back != back {
		t.Fatalf("the gaps of %d: %v and %d back; want %v and %d", root, e.Gaps, e.Back, gaps, back)
	}
	if n := breaks(e); n != e.All.Extents-e.All.Files {
		t.Fatalf("the gaps of %d: %d, for %d extents in %d files", root, n, e.All.Extents, e.All.Files)
	}
	return e
}

// Extents counts each file that a root leads to once, and its extents as
// the file lies on the disk: one for a file written in one piece, index
// nodes of its own between its leaves or not, and more for a file
// written in turns with another or changed after it was committed.
func TestExtents(t *testing.T) {
	st, _ := newTestStore(t, 4<<20, extentConfig)
	defer st.Close()
	write := func(old, start, end uint64, data []byte) uint64 {
		t.Helper()
		id, err := st.Write(old, start, end, len(data), data, BTData)
		if err != nil {
			t.Fatal(err)
		}
		if old != 0 {
			if err := st.Forget(old); err != nil {
				t.Fatal(err)
			}
		}
		return id
	}

	if e, err := st.Extents(IDNull); err != nil || e.All != (Layout{}) || e.Long != (Layout{}) {
		t.Fatalf("the extents of the empty file: %+v, %v", e, err)
	}

	// a file of one leaf, not committed when it is measured
	small := write(0, 0, 0, []byte("a small file"))
	if e := checkExtents(t, st, small); e.All != (Layout{1, 1, uint64(blockSpace(12)), 1}) || e.Long != (Layout{}) {
		t.Errorf("a file of one leaf: %+v", e)
	}

	// a file of three levels, written at once: the nodes follow the leaves
	whole := write(0, 0, 0, bytes.Repeat([]byte("big "), 5000))
	if e := checkExtents(t, st, whole); e.All.Leaves != 40 || e.All.Extents != 1 || e.Long != e.All {
		t.Errorf("a file written at once: %+v", e)
	}

	// the same, made longer before it is committed: the nodes that the
	// second write left alone lie between the leaves of the two
	grown := write(0, 0, 0, bytes.Repeat([]byte("big "), 5000))
	grown = write(grown, 20000, 20000, bytes.Repeat([]byte("more"), 1000))
	e := checkExtents(t, st, grown)
	var sh testShape
	shapeOf(t, st, diskID(t, st, grown), &sh)
	var gaps []uint64
	var back uint64
	if strict := sh.extentsOf(true, &gaps, &back); e.All.Extents != 1 || strict < 2 {
		t.Errorf("a file made longer: %+v; %d extents if a node ends one", e, strict)
	}

	// The same again, with another file written between the two
	// writes: the gap is that file's leaf, counted from the end of the
	// nodes that follow the leaves of the first write.
	apart := write(0, 0, 0, bytes.Repeat([]byte("big "), 5000))
	between := write(0, 0, 0, []byte("another file"))
	apart = write(apart, 20000, 20000, bytes.Repeat([]byte("more"), 1000))
	e = checkExtents(t, st, apart)
	if n := bits.Len64(uint64(blockSpace(12))); e.All.Extents != 2 || e.Back != 0 || len(e.Gaps) != n+1 || e.Gaps[n] != 1 {
		t.Errorf("a file made longer after another was written: %+v", e)
	}

	// two files written in turns: a leaf of the other lies in each gap
	var turns [2]uint64
	for i := uint64(0); i < 8; i++ {
		for j := range turns {
			turns[j] = write(turns[j], i*512, i*512, bytes.Repeat([]byte{byte('a' + j)}, 512))
		}
	}
	for _, id := range turns {
		e := checkExtents(t, st, id)
		if n := bits.Len64(uint64(blockSpace(512))); e.All.Leaves != 8 || e.All.Extents < 4 || e.Back != 0 || len(e.Gaps) <= n || e.Gaps[n] < 3 {
			t.Errorf("a file written in turns with another: %+v", e)
		}
	}

	// a file changed in the middle after it was committed: the new
	// leaf lies after the old ones, and the rest of the file before it
	changed := write(0, 0, 0, bytes.Repeat([]byte("old "), 5000))
	diskID(t, st, changed)
	changed = write(changed, 10000, 10010, []byte("new content"))
	if e := checkExtents(t, st, changed); e.All.Leaves < 40 || e.All.Extents != 3 || e.Back != 1 {
		t.Errorf("a file changed in the middle: %+v", e)
	}

	// a file with a hole
	hole := write(0, 0, 0, bytes.Repeat([]byte("data"), 300))
	hole = write(hole, 30000, 30000, bytes.Repeat([]byte("past"), 300))
	checkExtents(t, st, hole)

	// A directory of all of them, in several leaves, with a file named
	// twice, entries that name nothing, and a directory of its own that
	// names two of the files again and one more.
	other := write(0, 0, 0, bytes.Repeat([]byte("sub "), 400))
	data := records(other, turns[0], small)
	sub, err := st.Write(0, 0, 0, len(data), data, btTestRecords)
	if err != nil {
		t.Fatal(err)
	}
	files := []uint64{small, whole, grown, apart, between, turns[0], turns[1], changed, hole}
	var ids []uint64
	for i := 0; i < 12; i++ {
		ids = append(ids, files[i%len(files)], IDNull, IDInval)
	}
	ids = append(ids, sub)
	data = records(ids...)
	root, err := st.Write(0, 0, 0, len(data), data, btTestRecords)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range append(files, other, sub) {
		if err := st.Forget(id); err != nil {
			t.Fatal(err)
		}
	}
	if n := checkLeaves(t, st, root, extentConfig.Maxdatablocksz); n < 3 {
		t.Fatalf("the directory takes %d leaves", n)
	}

	e = checkExtents(t, st, root)
	if e.All.Files != uint64(len(files))+1 || e.Long.Files != e.All.Files-2 {
		t.Errorf("the directory: %+v, of %d files", e, len(files)+1)
	}

	// the directory inside it, alone
	id, err := st.Ref(root, uint64(len(data)-recLen))
	if err != nil {
		t.Fatal(err)
	}
	if e := checkExtents(t, st, id); e.All.Files != 3 {
		t.Errorf("the directory within: %+v", e)
	}

	// A root that the caller does not hold is refused.
	if err := st.Forget(id); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Extents(id); err == nil {
		t.Error("the extents of a root that is not held")
	}
}

// Extents takes the length of a file of one leaf from the leaf's header,
// and fails if what the ID names does not begin as a block does.
func TestExtentsHeader(t *testing.T) {
	st, d := newTestStore(t, 1<<20, extentConfig)
	defer st.Close()
	data := bytes.Repeat([]byte{7}, 100)
	root, err := st.Write(0, 0, 0, len(data), data, BTData)
	if err != nil {
		t.Fatal(err)
	}
	if e, err := st.Extents(root); err != nil || e.All.Bytes != uint64(blockSpace(100)) {
		t.Fatalf("a file of one leaf: %+v, %v", e, err)
	}

	d.Lock()
	d.data[idOffset(diskID(t, st, root))] ^= 0xff // in the magic number
	d.Unlock()
	if e, err := st.Extents(root); err == nil {
		t.Errorf("a file whose leaf has no block header: %+v", e)
	}
}

// Extents reads the disk while files are written and the collector
// runs: what the caller holds stays as it was.
func TestExtentsBesideWrites(t *testing.T) {
	conf := testConfig
	conf.Lowwater = 1 << 20 // a pass after each commit that leaves garbage
	st, _ := newTestStore(t, 1<<20, conf)
	defer st.Close()

	const nfiles = 12
	rounds := 4000
	if testing.Short() {
		rounds = 1500
	}

	// The writer makes each file anew, in turn, and names them all in
	// a directory, which it makes the root "dir".
	var files [nfiles]uint64
	step := func(i int) {
		data := bytes.Repeat([]byte{byte(i)}, 600+i%900)
		id, err := st.Write(0, 0, 0, len(data), data, BTData)
		if err != nil {
			t.Error(err)
			return
		}
		old := files[i%nfiles]
		files[i%nfiles] = id
		data = records(files[:]...)
		dir, err := st.Write(0, 0, 0, len(data), data, btTestRecords)
		if err != nil {
			t.Error(err)
			return
		}
		if err := st.SetRoot("dir", dir); err != nil {
			t.Error(err)
		}
		st.Forget(dir)
		st.Forget(old)
	}
	for i := 0; i < nfiles; i++ {
		step(i)
	}

	var wg sync.WaitGroup
	done := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer close(done)
		for i := nfiles; i < nfiles+rounds && !t.Failed(); i++ {
			step(i)
		}
	}()

	n := 0
	for {
		select {
		case <-done:
			wg.Wait()
			if c := st.Counters(); c.Passes < 2 || n == 0 {
				t.Errorf("%d passes of the collector and %d walks: too few to test", c.Passes, n)
			}
			return
		default:
		}

		dir, err := st.Root("dir")
		if err != nil {
			t.Fatal(err)
		}
		e, err := st.Extents(dir)
		if err != nil {
			t.Fatal(err)
		}
		if e.All.Files != nfiles || e.Long.Files != nfiles || e.All.Extents < nfiles {
			t.Fatalf("beside writes: %+v", e)
		}
		if err := st.Forget(dir); err != nil {
			t.Fatal(err)
		}
		n++
	}
}
