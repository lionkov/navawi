package navawi

import (
	"bytes"
	"fmt"
	"testing"
)

// The records of the tests are 48-byte entries: an ID and filler. With
// leaves of at most 512 bytes, a leaf holds ten of them and 32 bytes
// would be left over, so the store must round the limit down.
const recLen = 48

const recFiller = ": filler of the record, forty bytes long"

var btTestRecords = EntryType(recLen)

// records returns the records that name ids.
func records(ids ...uint64) []byte {
	var data []byte
	for _, id := range ids {
		rec := append(make([]byte, IDSize), recFiller...)
		pint64(id, rec)
		data = append(data, rec...)
	}
	return data
}

// checkRecords checks that the file root holds a record for each of want,
// in order, and that each record's ID, once its file is committed, is the
// committed ID of a file with the content contents[want[i]]. A want of
// IDNull or IDInval is a record that holds that ID. It takes each file
// from its record with Ref, as the only holder that the file may have.
func checkRecords(t *testing.T, st *Store, root uint64, want []uint64, contents map[uint64][]byte, committed bool) {
	t.Helper()
	data, err := readFile(st, root)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) != len(want)*recLen {
		t.Fatalf("file of %d bytes, want %d records", len(data), len(want))
	}
	for i, w := range want {
		id, p := gint64(data[i*recLen:])
		// A record in a hole is all zeros.
		rest := p[:recLen-IDSize]
		if string(rest) != recFiller && !(w == IDNull && bytes.Equal(rest, make([]byte, len(rest)))) {
			t.Fatalf("record %d holds %q after its ID", i, rest)
		}
		switch {
		case w == IDNull || w == IDInval:
			if id != w {
				t.Fatalf("record %d names %d, want %d", i, id, w)
			}
		case committed && id%2 != 0:
			t.Fatalf("record %d names %d, which is not a committed ID", i, id)
		default:
			// The record may have received the file's committed ID
			// since it was read.
			held, err := st.Ref(root, uint64(i*recLen))
			if err != nil || held != id && held%2 != 0 {
				t.Fatalf("record %d names %d: Ref gave %d, error %v", i, id, held, err)
			}
			got, err := readFile(st, held)
			if err != nil {
				t.Fatalf("record %d names %d: %v", i, held, err)
			}
			if !bytes.Equal(got, contents[w]) {
				t.Fatalf("record %d names %d, which does not hold file %d", i, held, w)
			}
			if err := st.Forget(held); err != nil {
				t.Fatalf("record %d names %d: Forget: %v", i, held, err)
			}
		}
	}
}

// checkLeaves checks that each leaf of entries of the file root holds a
// whole number of entries and at most max bytes. It returns the number of
// such leaves.
func checkLeaves(t *testing.T, st *Store, root uint64, max int) int {
	t.Helper()
	bp, err := st.find(root, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer bp.Release()
	n := 0
	for {
		e := &bp.entries[0]
		if e.Block != nil {
			if esize := EntrySize(e.Type()); esize != 0 {
				n++
				if len(e.Data)%esize != 0 || len(e.Data) > max {
					t.Fatalf("leaf at %d: %d bytes of %d-byte entries, with a limit of %d", e.start, len(e.Data), esize, max)
				}
			}
		}
		moved, err := bp.next(0)
		if err != nil {
			t.Fatal(err)
		}
		if !moved {
			return n
		}
	}
}

// The store keeps the files that the IDs in entries name, and replaces
// each ID with its file's committed ID when it commits the entries,
// whatever leaves they lie in and however splices move them. No leaf
// holds a part of an entry. The first run commits only when the test
// syncs; the second also commits whenever 4 KB is uncommitted, between
// the splices.
func TestEntries(t *testing.T) {
	quiet := testConfig
	quiet.Maxuncommitted = 1024 * 1024
	t.Run("synced", func(t *testing.T) { runEntries(t, quiet) })
	t.Run("busy", func(t *testing.T) { runEntries(t, testConfig) })
}

func runEntries(t *testing.T, conf Config) {
	st, d := newTestStore(t, 1024*1024, conf)
	maxleaf := conf.Maxdatablocksz - conf.Maxdatablocksz%recLen

	// Files for the records to name. Their contents are keyed by their
	// first IDs, which the model uses to name them.
	contents := map[uint64][]byte{}
	var files []uint64
	for i := 0; i < 60; i++ {
		data := bytes.Repeat([]byte(fmt.Sprintf("file %d;", i)), 30)
		id, err := st.Write(0, 0, 0, len(data), data, BTData)
		if err != nil {
			t.Fatal(err)
		}
		contents[id] = data
		files = append(files, id)
	}

	model := append([]uint64(nil), files[:40]...)
	root, err := st.Write(0, 0, 0, len(model)*recLen, records(model...), btTestRecords)
	if err != nil {
		t.Fatal(err)
	}

	// splice replaces the records [start, end) with ids and then a hole
	// of hole records. A start past the end leaves a hole before them.
	splice := func(start, end, hole int, ids ...uint64) {
		t.Helper()
		var data []byte
		if len(ids) > 0 {
			data = records(ids...)
		}
		count := (len(ids) + hole) * recLen
		nroot, err := st.Write(root, uint64(start*recLen), uint64(end*recLen), count, data, btTestRecords)
		if err != nil {
			t.Fatal(err)
		}
		st.Forget(root)
		root = nroot
		for len(model) < start {
			model = append(model, IDNull)
		}
		if end > len(model) {
			end = len(model)
		}
		m := append(append([]uint64(nil), model[:start]...), ids...)
		m = append(m, make([]uint64, hole)...)
		model = append(m, model[end:]...)
		checkLeaves(t, st, root, maxleaf)
	}

	// Moves of every record, removals, and replacements, all before any
	// commit. Some records hold the IDs that name no block.
	splice(0, 0, 0, IDNull, IDInval, IDNull)
	splice(10, 15, 0)
	splice(20, 21, 0, files[45])
	splice(len(model), len(model), 0, files[46], IDInval, files[47])

	// Holes, which the store keeps out of the leaves beside them: the
	// leaves split there.
	splice(len(model)+2, len(model)+2, 0, files[48])
	splice(5, 5, 1, files[49])

	if n := checkLeaves(t, st, root, maxleaf); n < 4 {
		t.Fatalf("the file has %d leaves, too few to test their cuts", n)
	}

	// Only the records keep the files now.
	for _, id := range files {
		st.Forget(id)
	}

	if err = st.Sync(root); err != nil {
		t.Fatal(err)
	}
	checkRecords(t, st, root, model, contents, true)

	// Splices of committed leaves, around IDs that are new.
	data := []byte("a newer file")
	newer, err := st.Write(0, 0, 0, len(data), data, BTData)
	if err != nil {
		t.Fatal(err)
	}
	contents[newer] = data
	splice(0, 0, 0, IDNull, newer)
	splice(30, 31, 0, newer)
	st.Forget(newer)
	if err = st.Sync(root); err != nil {
		t.Fatal(err)
	}
	checkRecords(t, st, root, model, contents, true)

	// After a restart only a name leads to the records.
	if err := st.SetRoot("records", root); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st, err = OpenDisk(d, conf)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if root, err = st.Root("records"); err != nil {
		t.Fatal(err)
	}
	checkRecords(t, st, root, model, contents, true)
	checkLeaves(t, st, root, maxleaf)
}

// An ID in uncommitted entries stays resolvable, though its file was
// committed and forgotten, when a commit leaves the entries uncommitted.
func TestEntriesOutliveForget(t *testing.T) {
	st, _ := newTestStore(t, 1024*1024, testConfig)
	defer st.Close()

	data := []byte("the file the record names")
	file, err := st.Write(0, 0, 0, len(data), data, BTData)
	if err != nil {
		t.Fatal(err)
	}
	later, err := st.Write(0, 0, 0, len(data), data, BTData)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Sync(later); err != nil {
		t.Fatal(err)
	}

	root, err := st.Write(0, 0, 0, recLen, records(file), btTestRecords)
	if err != nil {
		t.Fatal(err)
	}
	st.Forget(file)

	// What a commit that leaves the record uncommitted does: it drops
	// the uncommitted IDs that no uncommitted block can hold.
	st.bc.Lock()
	c1 := st.bc.coffset
	for b := st.bc.ucfirst; b != nil; b = b.ucnext {
		if b.coffset < c1 {
			c1 = b.coffset
		}
	}
	st.bc.removeUncommitted(c1)
	st.bc.Unlock()

	if err = st.Sync(root); err != nil {
		t.Fatal(err)
	}
	checkRecords(t, st, root, []uint64{file}, map[uint64][]byte{file: data}, true)
}

// A leaf holds at least one entry, though the entry is longer than the
// limit on leaves.
func TestEntryLongerThanLeaf(t *testing.T) {
	st, _ := newTestStore(t, 1024*1024, testConfig)
	defer st.Close()

	data := bytes.Repeat([]byte{0xab}, 3*MaxEntrySize)
	for off := 0; off < len(data); off += MaxEntrySize {
		pint64(IDInval, data[off:])
	}
	root, err := st.Write(0, 0, 0, len(data), data, BTEntry64)
	if err != nil {
		t.Fatal(err)
	}
	if n := checkLeaves(t, st, root, MaxEntrySize); n != 3 {
		t.Fatalf("%d leaves, want 3", n)
	}
	if got, err := readFile(st, root); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("read back %d bytes, error %v", len(got), err)
	}
}

// Write refuses what would leave a part of an entry in a leaf, an entry
// with an ID that can name nothing, and a type that is not a type of data.
// The file is as it was afterwards.
func TestWriteEntriesRefused(t *testing.T) {
	st, _ := newTestStore(t, 1024*1024, testConfig)
	defer st.Close()

	data := records(IDNull, IDInval, IDNull, IDNull)
	root, err := st.Write(0, 0, 0, len(data), data, btTestRecords)
	if err != nil {
		t.Fatal(err)
	}

	rec := records(IDNull)
	bad := records(IDNull)
	pint64(4, bad)
	for _, c := range []struct {
		what       string
		start, end uint64
		data       []byte
		ctype      uint16
	}{
		{"of a type that is not a type of data", 0, 0, rec, 0x1234},
		{"of a node type", 0, 0, rec, BTNode1},
		{"of part of an entry", 0, 0, rec[:recLen-1], btTestRecords},
		{"of an entry and a part", 0, 0, append(records(IDNull), 1, 2, 3), btTestRecords},
		{"of an entry with a reserved ID", 0, 0, bad, btTestRecords},
		{"that starts inside an entry", 8, recLen, rec, btTestRecords},
		{"that ends inside an entry", recLen, 2*recLen - 1, rec, btTestRecords},
		{"that inserts inside an entry", recLen + 8, recLen + 8, rec, btTestRecords},
		{"that removes part of an entry", recLen, recLen + 8, nil, btTestRecords},
		{"of plain data inside an entry", 8, 8, []byte("data"), BTData},
		{"of entries of another size inside an entry", 16, 16, make([]byte, 16), BTEntry1},
	} {
		if _, err := st.Write(root, c.start, c.end, len(c.data), c.data, c.ctype); err == nil {
			t.Errorf("Write %s succeeded", c.what)
		}
	}

	if got, err := readFile(st, root); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("the file changed: %d bytes, error %v", len(got), err)
	}
}

// A write past the end of a file of entries cuts no entry, wherever it
// starts and ends: a hole lies between the entries and the new data.
func TestWritePastEntries(t *testing.T) {
	st, _ := newTestStore(t, 1024*1024, testConfig)
	defer st.Close()

	model := records(IDInval)
	root, err := st.Write(0, 0, 0, len(model), model, btTestRecords)
	if err != nil {
		t.Fatal(err)
	}

	data := []byte("plain data")
	for _, c := range []struct{ start, end uint64 }{{100, 100}, {recLen + 1, 105}, {200, 230}} {
		if root, err = st.Write(root, c.start, c.end, len(data), data, BTData); err != nil {
			t.Fatalf("write from %d to %d: %v", c.start, c.end, err)
		}
		model = splice(model, c.start, c.end, len(data), data)
	}

	if got, err := readFile(st, root); err != nil || !bytes.Equal(got, model) {
		t.Fatalf("the file is\n%q, error %v; want\n%q", got, err, model)
	}
	checkLeaves(t, st, root, recLen)
}

// Each entry size from EntryUnit to MaxEntrySize has a type, and nothing
// else has.
func TestEntryTypes(t *testing.T) {
	for size := -EntryUnit; size <= MaxEntrySize+EntryUnit; size++ {
		bt := EntryType(size)
		if size <= 0 || size > MaxEntrySize || size%EntryUnit != 0 {
			if bt != BTUnknown {
				t.Fatalf("entries of %d bytes have the type %#x", size, bt)
			}
			continue
		}
		if bt < BTEntry1 || bt > BTEntry64 || EntrySize(bt) != size {
			t.Fatalf("entries of %d bytes: type %#x, which holds entries of %d", size, bt, EntrySize(bt))
		}
	}
	if EntryType(EntryUnit) != BTEntry1 || EntryType(MaxEntrySize) != BTEntry64 {
		t.Fatal("the first and last entry types are misnumbered")
	}
	for _, bt := range []uint16{BTData, BTNode1, BTNode7, BTHole, BTUnknown, BTEntry1 - 1, BTEntry64 + 1} {
		if EntrySize(bt) != 0 {
			t.Errorf("type %#x holds entries of %d bytes", bt, EntrySize(bt))
		}
	}
}

// IDInval is never a file: every call that takes a root refuses it.
func TestIDInval(t *testing.T) {
	st, _ := newTestStore(t, 1024*1024, testConfig)
	defer st.Close()

	var buf [8]byte
	if _, err := st.Write(IDInval, 0, 0, len(buf), buf[:], BTData); err == nil {
		t.Error("Write succeeded")
	}
	if _, err, _ := st.Read(IDInval, 0, buf[:], true); err == nil {
		t.Error("Read succeeded")
	}
	if _, err := st.Size(IDInval); err == nil {
		t.Error("Size succeeded")
	}
	if _, err := st.Id(IDInval); err == nil {
		t.Error("Id succeeded")
	}
	if err := st.Forget(IDInval); err == nil {
		t.Error("Forget succeeded")
	}
}

// A write into a leaf of another type leaves the parts of that leaf where
// they were, between the new data and the leaves beside it, and with their
// own type, though a leaf beside it is small and has the type of the new
// data.
func TestWriteBetweenTypes(t *testing.T) {
	st, _ := newTestStore(t, 1024*1024, testConfig)
	defer st.Close()

	plain := bytes.Repeat([]byte("p"), 100)
	entries := make([]byte, 4*EntryUnit)
	for i := range entries {
		entries[i] = byte(0x80 + i)
	}
	for off := 0; off < len(entries); off += EntryUnit {
		pint64(IDInval, entries[off:])
	}

	// plain data, entries, plain data
	model := append(append(append([]byte(nil), plain...), entries...), plain...)
	root, err := st.Write(0, 0, 0, len(plain), plain, BTData)
	if err != nil {
		t.Fatal(err)
	}
	if root, err = st.Write(root, 100, 100, len(entries), entries, BTEntry1); err != nil {
		t.Fatal(err)
	}
	if root, err = st.Write(root, 164, 164, len(plain), plain, BTData); err != nil {
		t.Fatal(err)
	}

	// Plain data over the second entry: an entry is left on each side.
	data := bytes.Repeat([]byte("d"), EntryUnit)
	if root, err = st.Write(root, 116, 132, len(data), data, BTData); err != nil {
		t.Fatal(err)
	}
	model = splice(model, 116, 132, len(data), data)

	got, err := readFile(st, root)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, model) {
		t.Fatalf("the file is\n%q, want\n%q", got, model)
	}

	var buf [256]byte
	for _, c := range []struct {
		off   uint64
		n     int
		ctype uint16
	}{
		{0, 100, BTData}, {100, 16, BTEntry1}, {116, 16, BTData}, {132, 32, BTEntry1}, {164, 100, BTData},
	} {
		n, err, ctype := st.Read(root, c.off, buf[:], false)
		if err != nil || n != c.n || ctype != c.ctype {
			t.Errorf("at %d: %d bytes of type %#x, error %v; want %d bytes of type %#x", c.off, n, ctype, err, c.n, c.ctype)
		}
	}
}
