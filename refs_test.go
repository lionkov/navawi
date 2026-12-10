package navawi

import (
	"bytes"
	"fmt"
	"testing"
)

// btTestRecords is the type of data made of 18-byte records: an ID in ten
// bytes of seven bits, at recID, among filler; an ID of 0 names no file.
// The leaf boundaries of a file of whole records fall inside IDs.
const btTestRecords = 0x4322

const (
	recLen = 18
	recID  = 5
)

type testRecords struct{}

func (testRecords) Id() uint16 { return btTestRecords }
func (testRecords) IDLen() int { return 10 }

func (testRecords) Refs(data []byte) []int {
	var offs []int
	for off := 0; off+recLen <= len(data); off += recLen {
		offs = append(offs, off+recID)
	}
	return offs
}

func (testRecords) EncodeID(id uint64, buf []byte) {
	for i := range buf {
		buf[i] = byte(id & 0x7f)
		id >>= 7
	}
}

func (testRecords) DecodeID(buf []byte) uint64 {
	var id uint64
	for i := len(buf) - 1; i >= 0; i-- {
		id = id<<7 | uint64(buf[i]&0x7f)
	}
	return id
}

// records returns the records that name ids.
func records(ids ...uint64) []byte {
	var data []byte
	for _, id := range ids {
		rec := []byte("filler: id 0123456")
		testRecords{}.EncodeID(id, rec[recID:recID+10])
		data = append(data, rec...)
	}
	return data
}

// checkRecords checks that the file root holds a record for each of want,
// in order, and that each record's ID, once its file is committed, is the
// disk offset of a file with the content contents[want[i]]. A want of 0
// is a filler record.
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
		off := i*recLen + recID
		id := testRecords{}.DecodeID(data[off : off+10])
		switch {
		case w == 0:
			if id != 0 {
				t.Fatalf("record %d names %d, want none", i, id)
			}
		case committed && id%2 != 0:
			t.Fatalf("record %d names %d, which is not a disk offset", i, id)
		default:
			got, err := readFile(st, id)
			if err != nil {
				t.Fatalf("record %d names %d: %v", i, id, err)
			}
			if !bytes.Equal(got, contents[w]) {
				t.Fatalf("record %d names %d, which does not hold file %d", i, id, w)
			}
		}
	}
}

// The store keeps the files that the IDs in an application's data name,
// and replaces each ID with its file's disk offset when it commits the
// data, whatever leaves the IDs lie in and however splices move them. The
// first run commits only when the test syncs; the second also commits
// whenever 4 KB is uncommitted, between the splices.
func TestRefs(t *testing.T) {
	quiet := testConfig
	quiet.Maxuncommitted = 1024 * 1024
	t.Run("synced", func(t *testing.T) { runRefs(t, quiet, true) })
	t.Run("busy", func(t *testing.T) { runRefs(t, testConfig, false) })
}

func runRefs(t *testing.T, conf Config, synced bool) {
	st, d := newTestStore(t, 1024*1024, conf)
	if !st.RegisterDataType(testRecords{}) {
		t.Fatal("can't register the type")
	}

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
			model = append(model, 0)
		}
		if end > len(model) {
			end = len(model)
		}
		m := append(append([]uint64(nil), model[:start]...), ids...)
		m = append(m, make([]uint64, hole)...)
		model = append(m, model[end:]...)
	}

	// Moves of every record, removals, and replacements, all before any
	// commit.
	splice(0, 0, 0, 0, 0, 0)
	splice(10, 15, 0)
	splice(20, 21, 0, files[45])
	splice(len(model), len(model), 0, files[46], 0, files[47])

	// Holes, which the store keeps out of the leaves beside them: the
	// leaves split there.
	splice(len(model)+2, len(model)+2, 0, files[48])
	splice(5, 5, 1, files[49])

	// Some ID lies across two leaves, when nothing has been committed.
	straddles := !synced
	st.bc.Lock()
	for b := st.bc.ucfirst; b != nil; b = b.ucnext {
		for _, r := range b.refs {
			straddles = straddles || r.n < testRecords{}.IDLen()
		}
	}
	st.bc.Unlock()
	if !straddles {
		t.Fatal("no ID lies across leaves")
	}

	// Only the records keep the files now.
	for _, id := range files {
		st.Forget(id)
	}

	if root, err = st.Sync(root); err != nil {
		t.Fatal(err)
	}
	checkRecords(t, st, root, model, contents, true)

	// Splices of committed leaves, around IDs that are new.
	st.bc.AddLiveBlock(root)
	data := []byte("a newer file")
	newer, err := st.Write(0, 0, 0, len(data), data, BTData)
	if err != nil {
		t.Fatal(err)
	}
	contents[newer] = data
	splice(0, 0, 0, 0, newer)
	splice(30, 31, 0, newer)
	st.Forget(newer)
	if root, err = st.Sync(root); err != nil {
		t.Fatal(err)
	}
	checkRecords(t, st, root, model, contents, true)

	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st, err = OpenDisk(d, conf)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if !st.RegisterDataType(testRecords{}) {
		t.Fatal("can't register the type")
	}
	checkRecords(t, st, root, model, contents, true)
}

// An ID in uncommitted data stays resolvable, though its file was
// committed and forgotten, when a commit leaves the data uncommitted.
func TestRefsOutliveForget(t *testing.T) {
	st, _ := newTestStore(t, 1024*1024, testConfig)
	defer st.Close()
	if !st.RegisterDataType(testRecords{}) {
		t.Fatal("can't register the type")
	}

	data := []byte("the file the record names")
	file, err := st.Write(0, 0, 0, len(data), data, BTData)
	if err != nil {
		t.Fatal(err)
	}
	later, err := st.Write(0, 0, 0, len(data), data, BTData)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Sync(later); err != nil {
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

	if root, err = st.Sync(root); err != nil {
		t.Fatal(err)
	}
	checkRecords(t, st, root, []uint64{file}, map[uint64][]byte{file: data}, true)
}

type badRefs struct{ testRecords }

func (badRefs) Id() uint16             { return btTestRecords }
func (badRefs) Refs(data []byte) []int { return []int{len(data) - 5} }

// Write refuses an ID that runs past its data, and a type that is not
// registered.
func TestWriteRefsRefused(t *testing.T) {
	st, _ := newTestStore(t, 1024*1024, testConfig)
	defer st.Close()
	data := records(0, 0)
	if _, err := st.Write(0, 0, 0, len(data), data, btTestRecords); err == nil {
		t.Fatal("Write of an unregistered type succeeded")
	}
	if !st.RegisterDataType(badRefs{}) {
		t.Fatal("can't register the type")
	}
	if _, err := st.Write(0, 0, 0, len(data), data, btTestRecords); err == nil {
		t.Fatal("Write of an ID past the data succeeded")
	}
}

type numbered struct {
	testRecords
	id  uint16
	len int
}

func (n numbered) Id() uint16 { return n.id }
func (n numbered) IDLen() int { return n.len }

// RegisterDataType refuses the store's own types, roots, a type with no
// ID length, and a type registered already.
func TestRegisterDataType(t *testing.T) {
	st, _ := newTestStore(t, 1024*1024, testConfig)
	defer st.Close()
	for _, dt := range []numbered{
		{id: BTData, len: 8}, {id: BTNode1, len: 8}, {id: BTNode7, len: 8},
		{id: BTHole, len: 8}, {id: BTUnknown, len: 8}, {id: BTRoot, len: 8},
		{id: 0x4400, len: 0},
	} {
		if st.RegisterDataType(dt) {
			t.Errorf("type %#x with IDs of %d bytes registered", dt.id, dt.len)
		}
	}
	if !st.RegisterDataType(numbered{id: 0x4400, len: 8}) {
		t.Fatal("can't register a type")
	}
	if st.RegisterDataType(numbered{id: 0x4400, len: 8}) {
		t.Fatal("a type registered twice")
	}
}
