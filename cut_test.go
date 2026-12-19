package navawi

import (
	"bytes"
	"math/rand"
	"testing"
)

// cutConfig is testConfig with leaves that are cut: a write of a quarter
// of a leaf or more cuts the leaf it changes, as in the default
// configuration. Commits come only when a test asks for one.
func cutConfig() Config {
	conf := testConfig
	conf.Mincutsz = conf.Maxdatablocksz / 4
	conf.Maxuncommitted = 1024 * 1024
	return conf
}

// leafSizes returns the sizes of the leaves and the holes of the file, in
// order.
func leafSizes(t *testing.T, st *Store, root uint64) []int {
	t.Helper()
	var sizes []int
	prev := uint64(0)
	for _, end := range leafEnds(t, st, root) {
		sizes = append(sizes, int(end-prev))
		prev = end
	}
	return sizes
}

// nodeEntries returns the number of entries in each index node above the
// leaves of the file, in order.
func nodeEntries(t *testing.T, st *Store, root uint64) []int {
	t.Helper()
	bp, err := st.find(root, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer bp.Release()

	var entries []int
	for {
		entries = append(entries, len(bp.entries[1].Data)/BTEntrySize)
		moved, err := bp.next(1)
		if err != nil {
			t.Fatal(err)
		}
		if !moved {
			return entries
		}
	}
}

// A write of Mincutsz bytes or more that replaces bytes of plain data
// leaves the pieces of the leaf it cuts as leaves of their own, and the
// next write to the same bytes writes them alone. It leaves alone a
// committed leaf of that size beside it, and so does a write that begins
// at the end of the file. A smaller write, a smaller piece, a smaller
// leaf beside the data, a leaf that is not committed, a leaf that is the
// root and a leaf of entries are as they were. Leaves are cut, and index
// nodes are not.
func TestCut(t *testing.T) {
	const leaf, page = 512, 128
	if c := cutConfig(); c.Maxdatablocksz != leaf || c.Mincutsz != page {
		t.Fatalf("leaves of %d bytes cut at %d; the test wants %d and %d", c.Maxdatablocksz, c.Mincutsz, leaf, page)
	}
	space := func(sizes ...int) uint64 {
		n := uint64(0)
		for _, s := range sizes {
			n += uint64(blockSpace(uint16(s)))
		}
		return n
	}

	// n bytes in place of those from off to end, and then a commit or not
	type write struct {
		off, end, n int
		sync        bool
	}
	w := func(off, n int) write { return write{off, off + n, n, false} }
	ws := func(off, n int) write { return write{off, off + n, n, true} }
	rm := func(off, end int) write { return write{off, end, 0, false} }
	full := func(n int) []int {
		sizes := make([]int, n)
		for i := range sizes {
			sizes[i] = leaf
		}
		return sizes
	}
	for _, c := range []struct {
		what   string
		size   int // of the file: full leaves, and what is left over
		ctype  uint16
		nocut  bool    // Mincutsz is zero
		before []write // what is written first, and committed
		writes []write // the writes that are counted, committed at the end
		leaves []int   // the leaves of the file at the end
		want   uint64  // bytes of leaves written for the counted writes
		nodes  []int   // the entries of the index nodes above the leaves; nil is any
	}{
		{"a page in a leaf", 4 * leaf, BTData, false,
			nil, []write{w(leaf+192, page)},
			[]int{leaf, 192, page, 192, leaf, leaf}, space(192, page, 192), nil},
		{"a page that is a leaf, between two pieces", 4 * leaf, BTData, false,
			[]write{w(leaf+192, page)}, []write{w(leaf+192, page)},
			[]int{leaf, 192, page, 192, leaf, leaf}, space(page), nil},
		{"a page in a leaf, with no cut", 4 * leaf, BTData, true,
			[]write{w(leaf+192, page)}, []write{w(leaf+192, page)},
			[]int{leaf, leaf, leaf, leaf}, space(leaf), nil},
		{"a write smaller than a page", 4 * leaf, BTData, false,
			nil, []write{w(leaf+192, page-1)},
			[]int{leaf, leaf, leaf, leaf}, space(leaf), nil},
		{"a page that leaves less than a page before it", 4 * leaf, BTData, false,
			nil, []write{w(leaf+64, page)},
			[]int{leaf, 64 + page, leaf - 64 - page, leaf, leaf}, space(64+page, leaf-64-page), nil},
		{"a page that leaves less than a page after it", 4 * leaf, BTData, false,
			nil, []write{w(2*leaf-64-page, page)},
			[]int{leaf, leaf - 64 - page, page + 64, leaf, leaf}, space(leaf-64-page, page+64), nil},
		{"a page after a committed leaf of a page", 4 * leaf, BTData, false,
			[]write{w(leaf+192, page)}, []write{w(leaf+192+page, page)},
			[]int{leaf, 192, page, 192, leaf, leaf}, space(192), nil},
		{"a page with a committed piece before the leaf it cuts", 4 * leaf, BTData, false,
			[]write{w(leaf+64, page)}, []write{w(leaf+64+page+64, page)},
			[]int{leaf, 64 + page, 64 + page, page, leaf, leaf}, space(64+page, page), nil},
		{"two pages that lie together, with no commit between them", 4 * leaf, BTData, false,
			nil, []write{w(leaf, page), w(leaf+page, page)},
			[]int{leaf, 2 * page, leaf - 2*page, leaf, leaf}, space(2*page, leaf-2*page), nil},
		{"two pages that lie together, each committed", 4 * leaf, BTData, false,
			nil, []write{ws(leaf, page), w(leaf+page, page)},
			[]int{leaf, page, page, leaf - 2*page, leaf, leaf}, space(page, leaf-page, page, leaf-2*page), nil},
		{"a leaf written again in pages, with no commit between them", 4 * leaf, BTData, false,
			nil, []write{w(leaf, page), w(leaf+page, page), w(leaf+2*page, page), w(leaf+3*page, page)},
			[]int{leaf, leaf, leaf, leaf}, space(leaf), nil},
		{"a page after a committed leaf smaller than a page", 4 * leaf, BTData, false,
			[]write{rm(leaf+64, 2*leaf)}, []write{w(leaf+64, page)},
			[]int{leaf, 64 + page, leaf - page, leaf}, space(64+page, leaf-page), nil},
		{"a page with a committed leaf smaller than a page before the leaf it cuts", 4 * leaf, BTData, false,
			[]write{rm(leaf+64, 2*leaf)}, []write{w(leaf+64+32, page)},
			[]int{leaf, 64 + 32 + page, leaf - 32 - page, leaf}, space(64+32+page, leaf-32-page), nil},
		{"a page before a committed leaf smaller than a page", 2*leaf + 64, BTData, false,
			nil, []write{w(2*leaf-page, page)},
			[]int{leaf, leaf - page, page + 64}, space(leaf-page, page+64), nil},
		{"a page with a leaf that is not committed before the leaf it cuts", 4 * leaf, BTData, false,
			nil, []write{w(leaf+192, page), w(leaf+192+page+32, page)},
			[]int{leaf, 192, page + 192, leaf, leaf}, space(192, page+192), nil},
		{"a page before a leaf that is not committed", 4 * leaf, BTData, false,
			nil, []write{w(leaf+192, page), w(leaf+64, page)},
			[]int{leaf, 192 + page, 192, leaf, leaf}, space(192+page, 192), nil},
		{"an append to a committed last leaf", 4*leaf + 200, BTData, false,
			nil, []write{w(4*leaf+200, 150)},
			[]int{leaf, leaf, leaf, leaf, 200, 150}, space(150), nil},
		{"an append to a committed last leaf, with no cut", 4*leaf + 200, BTData, true,
			nil, []write{w(4*leaf+200, 150)},
			[]int{leaf, leaf, leaf, leaf, 350}, space(350), nil},
		{"an append to a committed last leaf smaller than a page", 4*leaf + 100, BTData, false,
			nil, []write{w(4*leaf+100, 150)},
			[]int{leaf, leaf, leaf, leaf, 250}, space(250), nil},
		{"an append to a last leaf that is not committed", 4 * leaf, BTData, false,
			nil, []write{w(4*leaf, 200), w(4*leaf+200, 150)},
			[]int{leaf, leaf, leaf, leaf, 350}, space(350), nil},
		{"two appends to a committed last leaf, with no commit between them", 4*leaf + 200, BTData, false,
			nil, []write{w(4*leaf+200, 100), w(4*leaf+300, 100)},
			[]int{leaf, leaf, leaf, leaf, 200, 200}, space(200), nil},
		{"two appends to a committed last leaf, each committed", 4*leaf + 200, BTData, false,
			nil, []write{ws(4*leaf+200, 100), w(4*leaf+300, 100)},
			[]int{leaf, leaf, leaf, leaf, 200, 200}, space(100, 200), nil},
		{"an append to a committed leaf that is the root", 200, BTData, false,
			nil, []write{w(200, 150)},
			[]int{350}, space(350), nil},
		{"an append of entries to a committed last leaf", 4*leaf + 192, BTEntry1, false,
			nil, []write{w(4*leaf+192, 144)},
			[]int{leaf, leaf, leaf, leaf, 336}, space(336), nil},
		{"a page of entries", 4 * leaf, BTEntry1, false,
			nil, []write{w(leaf+192, page)},
			[]int{leaf, leaf, leaf, leaf}, space(leaf), nil},
		{"a page in a leaf, early in a full index node", 16 * leaf, BTData, false,
			nil, []write{w(leaf+192, page)},
			append([]int{leaf, 192, page, 192}, full(14)...), space(192, page, 192), []int{16, 2}},
		{"a page in a leaf, late in a full index node", 16 * leaf, BTData, false,
			nil, []write{w(8*leaf+192, page)},
			append(append(full(8), 192, page, 192), full(7)...), space(192, page, 192), []int{16, 2}},
	} {
		conf := cutConfig()
		if c.nocut {
			conf.Mincutsz = 0
		}
		st, d := newTestStore(t, 1024*1024, conf)
		rnd := rand.New(rand.NewSource(1))
		content := func(n int) []byte {
			data := make([]byte, n)
			rnd.Read(data)
			if c.ctype != BTData {
				for off := 0; off < n; off += EntryUnit {
					pint64(IDInval, data[off:])
				}
			}
			return data
		}

		model := content(c.size)
		root, err := st.Write(0, 0, 0, len(model), model, c.ctype)
		if err == nil {
			err = st.Sync(root)
		}
		if err != nil {
			t.Fatalf("%s: %v", c.what, err)
		}

		// navafs gives a write the end of its data as the end of what it
		// replaces, whether the file reaches so far or not.
		apply := func(wr write) {
			data := content(wr.n)
			if wr.n == 0 {
				data = nil
			}
			nroot, err := st.Write(root, uint64(wr.off), uint64(wr.end), wr.n, data, c.ctype)
			if err == nil {
				err = st.Forget(root)
			}
			if err == nil && wr.sync {
				err = st.Sync(nroot)
			}
			if err != nil {
				t.Fatalf("%s: %v", c.what, err)
			}
			root = nroot
			model = splice(model, uint64(wr.off), uint64(wr.end), wr.n, data)
		}
		for _, wr := range c.before {
			apply(wr)
		}
		if err = st.Sync(root); err != nil {
			t.Fatalf("%s: %v", c.what, err)
		}

		before := st.Counters()
		for _, wr := range c.writes {
			apply(wr)
		}
		if err = st.Sync(root); err != nil {
			t.Fatalf("%s: %v", c.what, err)
		}
		after := st.Counters()
		if got := after.DataBytes + after.EntryBytes - before.DataBytes - before.EntryBytes; got != c.want {
			t.Errorf("%s: %d bytes of leaves written, want %d", c.what, got, c.want)
		}
		if got := leafSizes(t, st, root); !equalInts(got, c.leaves) {
			t.Errorf("%s: the file has leaves of %v bytes, want %v", c.what, got, c.leaves)
		}
		if c.nodes != nil {
			if got := nodeEntries(t, st, root); !equalInts(got, c.nodes) {
				t.Errorf("%s: the index nodes above the leaves have %v entries, want %v", c.what, got, c.nodes)
			}
		}

		// The file is what it should be, in this store and in the one
		// that opens the disk next.
		if got, err := readFile(st, root); err != nil || !bytes.Equal(got, model) {
			t.Errorf("%s: the file is not what was written (%v)", c.what, err)
		}
		if err = st.SetRoot("file", root); err == nil {
			err = st.Close()
		}
		if err != nil {
			t.Fatalf("%s: %v", c.what, err)
		}

		st, err = OpenDisk(d, conf)
		if err != nil {
			t.Fatalf("%s: %v", c.what, err)
		}
		root, err = st.Root("file")
		if err != nil {
			t.Fatalf("%s: %v", c.what, err)
		}
		if got, err := readFile(st, root); err != nil || !bytes.Equal(got, model) {
			t.Errorf("%s: the file read from the disk is not what was written (%v)", c.what, err)
		}
		st.Close()
	}
}

func equalInts(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// A file that is written again from its start in pages keeps its full
// leaves if no commit comes between the writes. If each write is
// committed it comes to have leaves of a page, and a second pass writes
// the pages and no more. Written once more with no commit between the
// writes, it has full leaves again.
func TestCutRewrite(t *testing.T) {
	const size, leaf, page = 16 * 512, 512, 128
	conf := cutConfig()
	st, _ := newTestStore(t, 4*1024*1024, conf)
	defer st.Close()

	root, err := st.Write(0, 0, 0, size, make([]byte, size), BTData)
	if err == nil {
		err = st.Sync(root)
	}
	if err != nil {
		t.Fatal(err)
	}

	whole := uint64(size / leaf * int(blockSpace(leaf)))
	pages := uint64(size / page * int(blockSpace(page)))
	rnd := rand.New(rand.NewSource(1))
	for _, c := range []struct {
		what   string
		each   bool   // a commit after each write
		leaves int    // the size of the file's leaves afterwards
		want   uint64 // bytes of plain data blocks written; zero is any number
	}{
		{"no commit between the writes", false, leaf, whole},
		{"a commit after each write", true, page, 0},
		{"a commit after each write, again", true, page, pages},
		{"no commit between the writes, after the cuts", false, leaf, whole},
	} {
		before := st.Counters()
		model := make([]byte, size)
		rnd.Read(model)
		for off := 0; off < size; off += page {
			nroot, err := st.Write(root, uint64(off), uint64(off+page), page, model[off:off+page], BTData)
			if err == nil {
				err = st.Forget(root)
			}
			if err == nil && c.each {
				err = st.Sync(nroot)
			}
			if err != nil {
				t.Fatalf("%s: %v", c.what, err)
			}
			root = nroot
		}
		if err = st.Sync(root); err != nil {
			t.Fatalf("%s: %v", c.what, err)
		}

		if got := st.Counters().DataBytes - before.DataBytes; c.want != 0 && got != c.want {
			t.Errorf("%s: %d bytes of plain data blocks written, want %d", c.what, got, c.want)
		}
		for i, n := range leafSizes(t, st, root) {
			if n != c.leaves {
				t.Errorf("%s: leaf %d of the file has %d bytes, want %d", c.what, i, n, c.leaves)
				break
			}
		}
		if got, err := readFile(st, root); err != nil || !bytes.Equal(got, model) {
			t.Errorf("%s: the file is not what was written (%v)", c.what, err)
		}
	}
}

// A file that is appended to in records smaller than a page, with a
// commit after each, is written again from the end of its last leaf of a
// page or more: a leaf grows by a record at each commit until it has a
// page, and then stays. With no commit between the records the file has
// full leaves, each written once.
func TestCutAppend(t *testing.T) {
	const leaf, page, record, nrecords = 512, 128, 50, 60
	const first = 4 * leaf // what the file has before the records
	space := func(size int) uint64 { return uint64(blockSpace(uint16(size))) }

	// each commit writes the leaf that the records since the last full
	// one are in, and after the third record the leaf has a page
	const grown = 3 * record
	each := nrecords / 3 * (space(record) + space(2*record) + space(grown))
	// all the records in full leaves, and what is left over
	const rest = nrecords * record % leaf
	once := nrecords*record/leaf*space(leaf) + space(rest)

	for _, c := range []struct {
		what string
		each bool   // a commit after each record
		leaf int    // the size of the leaves that the records are in
		last int    // the size of the last of them
		want uint64 // bytes of plain data blocks written for the records
	}{
		{"a commit after each record", true, grown, grown, each},
		{"no commit between the records", false, leaf, rest, once},
	} {
		conf := cutConfig()
		st, d := newTestStore(t, 1024*1024, conf)
		rnd := rand.New(rand.NewSource(1))
		model := make([]byte, first+nrecords*record)
		rnd.Read(model)
		root, err := st.Write(0, 0, 0, first, model[:first], BTData)
		if err == nil {
			err = st.Sync(root)
		}
		if err != nil {
			t.Fatalf("%s: %v", c.what, err)
		}

		before := st.Counters()
		for off := first; off < len(model); off += record {
			nroot, err := st.Write(root, uint64(off), uint64(off+record), record, model[off:off+record], BTData)
			if err == nil {
				err = st.Forget(root)
			}
			if err == nil && c.each {
				err = st.Sync(nroot)
			}
			if err != nil {
				t.Fatalf("%s: %v", c.what, err)
			}
			root = nroot
		}
		if err = st.Sync(root); err != nil {
			t.Fatalf("%s: %v", c.what, err)
		}
		if got := st.Counters().DataBytes - before.DataBytes; got != c.want {
			t.Errorf("%s: %d bytes of plain data blocks written, want %d", c.what, got, c.want)
		}

		sizes := leafSizes(t, st, root)
		for i, n := range sizes {
			want := c.leaf
			if i < first/leaf {
				want = leaf
			} else if i == len(sizes)-1 {
				want = c.last
			}
			if n != want {
				t.Errorf("%s: leaf %d of the file has %d bytes, want %d", c.what, i, n, want)
				break
			}
		}

		// The file is what it should be, in this store and in the one
		// that opens the disk next.
		if got, err := readFile(st, root); err != nil || !bytes.Equal(got, model) {
			t.Errorf("%s: the file is not what was written (%v)", c.what, err)
		}
		if err = st.SetRoot("file", root); err == nil {
			err = st.Close()
		}
		if err != nil {
			t.Fatalf("%s: %v", c.what, err)
		}
		st, err = OpenDisk(d, conf)
		if err != nil {
			t.Fatalf("%s: %v", c.what, err)
		}
		root, err = st.Root("file")
		if err != nil {
			t.Fatalf("%s: %v", c.what, err)
		}
		if got, err := readFile(st, root); err != nil || !bytes.Equal(got, model) {
			t.Errorf("%s: the file read from the disk is not what was written (%v)", c.what, err)
		}
		st.Close()
	}
}

// Writes of every kind to a file whose leaves are cut leave the file as
// the model has it: in the store that made them, committed or not, and
// in the one that opens the disk afterwards.
func TestCutRandom(t *testing.T) {
	const minsize, maxsize = 8 * 1024, 24 * 1024

	conf := cutConfig()
	page := conf.Mincutsz
	st, d := newTestStore(t, 4*1024*1024, conf)
	rnd := rand.New(rand.NewSource(1))
	model := make([]byte, 16*1024)
	rnd.Read(model)
	root, err := st.Write(0, 0, 0, len(model), model, BTData)
	if err == nil {
		err = st.Sync(root)
	}
	if err != nil {
		t.Fatal(err)
	}

	cut := 0 // overwrites that left the file in more leaves
	for i := 0; i < 3000; i++ {
		size := len(model)
		ends := leafEnds(t, st, root)

		// where: anywhere, at a multiple of a page, or where a leaf ends
		start := rnd.Intn(size)
		switch rnd.Intn(3) {
		case 0:
			start -= start % page
		case 1:
			start = int(ends[rnd.Intn(len(ends))])
		}

		// an overwrite, or an append if it begins at the end of the file
		count := []int{page, page, 2 * page, 12, 1 + rnd.Intn(1500)}[rnd.Intn(5)]
		end := start + count
		data := make([]byte, count)
		rnd.Read(data)
		overwrite := end <= size
		switch op := rnd.Intn(20); {
		case size > maxsize || op == 0 && size > minsize:
			// remove
			data, count, overwrite = nil, 0, false
			end = start + rnd.Intn(2048)
		case op == 1:
			// insert
			end, overwrite = start, false
		case op == 2:
			// a hole
			data, end, overwrite = nil, start, false
		case op == 3:
			// past the end of the file
			start, overwrite = size+1+rnd.Intn(1024), false
			end = start
		}

		nroot, err := st.Write(root, uint64(start), uint64(end), count, data, BTData)
		if err != nil {
			t.Fatalf("write %d: %v", i, err)
		}
		model = splice(model, uint64(start), uint64(end), count, data)
		if err = st.Forget(root); err != nil {
			t.Fatalf("write %d: Forget: %v", i, err)
		}
		root = nroot
		if overwrite && len(leafEnds(t, st, root)) > len(ends) {
			cut++
		}

		if rnd.Intn(3) == 0 {
			if err = st.Sync(root); err != nil {
				t.Fatalf("write %d: Sync: %v", i, err)
			}
		}

		got, err := readFile(st, root)
		if err != nil || !bytes.Equal(got, model) {
			t.Fatalf("write %d, of %d bytes in place of %d to %d: the file of %d bytes is not the model of %d (%v)",
				i, count, start, end, len(got), len(model), err)
		}
	}

	if cut < 300 {
		t.Fatalf("%d overwrites left the file in more leaves; the test wants many", cut)
	}

	err = st.SetRoot("file", root)
	if err == nil {
		err = st.Close()
	}
	if err != nil {
		t.Fatal(err)
	}

	st, err = OpenDisk(d, conf)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	root, err = st.Root("file")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := readFile(st, root); err != nil || !bytes.Equal(got, model) {
		t.Fatalf("the file read from the disk is not the model (%v)", err)
	}
}

// A path that goes back a leaf and forward again is at the leaf it left,
// also when the leaf before it is the last of another index node, with
// fewer entries than the node the path was in. A write goes back and
// forward so when it looks at the leaf before its data and leaves it
// alone.
func TestPathBackAndForward(t *testing.T) {
	leaf := testConfig.Maxdatablocksz
	nleaves := 2 * testConfig.Maxblocksz / BTEntrySize // two full index nodes
	st, _ := newTestStore(t, 1024*1024, testConfig)
	defer st.Close()

	root, err := st.Write(0, 0, 0, nleaves*leaf, make([]byte, nleaves*leaf), BTData)
	if err != nil {
		t.Fatal(err)
	}
	// the first node loses a quarter of its entries
	nroot, err := st.Write(root, 0, uint64(nleaves/8*leaf), 0, nil, BTData)
	if err != nil {
		t.Fatal(err)
	}

	crossed := 0 // steps back that went into another node
	for off := leaf; off < (nleaves-nleaves/8)*leaf; off += leaf {
		// the first byte of a leaf: its end would be the leaf before
		bp, err := st.find(nroot, uint64(off+1))
		if err != nil {
			t.Fatal(err)
		}
		if bp.levels != 3 {
			t.Fatalf("the file has %d levels; the test wants 3", bp.levels)
		}
		was := bp.entries[0]
		node := bp.entries[1].Block
		if moved, err := bp.prev(0); err != nil || !moved {
			t.Fatalf("leaf at %d: prev: %v, %v", off, moved, err)
		}
		if bp.entries[1].Block != node {
			crossed++
		}
		if e := &bp.entries[1]; e.entnum != len(e.Data)/BTEntrySize {
			t.Fatalf("leaf at %d: after the step back the path counts %d entries in a node of %d", off, e.entnum, len(e.Data)/BTEntrySize)
		}
		if moved, err := bp.next(0); err != nil || !moved {
			t.Fatalf("leaf at %d: next: %v, %v", off, moved, err)
		}
		if e := bp.entries[0]; e.Block != was.Block || e.start != was.start || e.end != was.end {
			t.Errorf("leaf at %d: back and forward, the path is at %d to %d; it was at %d to %d", off, e.start, e.end, was.start, was.end)
		}
		bp.Release()
	}
	if crossed == 0 {
		t.Fatal("no step back went into another index node")
	}
}
