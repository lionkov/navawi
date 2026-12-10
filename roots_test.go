package navawi

import (
	"bytes"
	"fmt"
	"strings"
	"syscall"
	"testing"
)

// writeNamed writes a file with the content data, gives it the name, and
// forgets it: only the name keeps it.
func writeNamed(t *testing.T, st *Store, name string, data []byte) {
	t.Helper()
	root, err := st.Write(0, 0, 0, len(data), data, BTData)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetRoot(name, root); err != nil {
		t.Fatal(err)
	}
	if err := st.Forget(root); err != nil {
		t.Fatal(err)
	}
}

// checkNamed checks that the roots named in want, and no others among
// names, are there and hold the contents that want gives.
func checkNamed(t *testing.T, st *Store, names []string, want map[string][]byte) {
	t.Helper()
	for _, name := range names {
		root, err := st.Root(name)
		data, ok := want[name]
		if !ok {
			if err != syscall.ENOENT {
				t.Fatalf("the name %q: root %d, error %v; want none", name, root, err)
			}
			continue
		}
		if err != nil {
			t.Fatalf("the name %q: %v", name, err)
		}
		got, err := readFile(st, root)
		if err != nil || !bytes.Equal(got, data) {
			t.Fatalf("the name %q: %d bytes, error %v; want %d bytes", name, len(got), err, len(data))
		}
		if err := st.Forget(root); err != nil {
			t.Fatal(err)
		}
	}
}

// A named root is kept though nobody holds it, is found under its name
// before and after the commits that renumber it, and after a restart. A
// name can be given to another file and taken away. The names are many
// enough for the table to take several leaves.
func TestRoots(t *testing.T) {
	st, d := newTestStore(t, 4*1024*1024, testConfig)
	want := map[string][]byte{}
	var names []string
	for i := 0; i < 40; i++ {
		// in no order, and of every length
		name := fmt.Sprintf("%d-%s", (i*17)%40, strings.Repeat("n", (i*7)%(MaxRootName-3)))
		names = append(names, name)
		want[name] = bytes.Repeat([]byte(name), 1+i*30)
		writeNamed(t, st, name, want[name])
		if i%7 == 0 {
			checkNamed(t, st, names, want)
		}
	}
	names = append(names, "no such name")
	checkNamed(t, st, names, want)

	// The store holds the root table as it is now, and no older one.
	if n := heldRoots(st); n != 1 {
		t.Fatalf("%d roots are held; the root table should be the only one", n)
	}
	if n := checkLeaves(t, st, st.roots.root, testConfig.Maxdatablocksz); n < 4 {
		t.Fatalf("the root table takes %d leaves", n)
	}

	// commits, which give the roots and the table their disk IDs
	for i := 0; i < 3; i++ {
		if err := st.bc.Commit(1); err != nil {
			t.Fatal(err)
		}
		checkNamed(t, st, names, want)
	}

	// another file under a name, and a name taken away
	want[names[3]] = []byte("another file")
	writeNamed(t, st, names[3], want[names[3]])
	if err := st.SetRoot(names[5], IDNull); err != nil {
		t.Fatal(err)
	}
	delete(want, names[5])
	if err := st.SetRoot("never named", IDNull); err != nil {
		t.Fatal(err)
	}
	checkNamed(t, st, names, want)

	for i := 0; i < 2; i++ {
		if err := st.Close(); err != nil {
			t.Fatal(err)
		}

		// Close leaves a checkpoint record of the end of the chain,
		// so that the mount has no fragments to read.
		if end, err := mountChain(d.data); err != nil || newestCheckpoint(t, d.data) != end {
			t.Fatalf("after Close the checkpoint records %+v; the chain ends at %+v, error %v", newestCheckpoint(t, d.data), end, err)
		}

		var err error
		if st, err = OpenDisk(d, testConfig); err != nil {
			t.Fatal(err)
		}
		checkNamed(t, st, names, want)

		// a name taken away can be given again
		want[names[5]] = []byte("back again")
		writeNamed(t, st, names[5], want[names[5]])
	}
	st.Close()
}

// A naming is durable once a Sync has returned, and not before: a crash
// keeps the names as they were at the last commit.
func TestRootsCrash(t *testing.T) {
	st, d := newTestStore(t, 1024*1024, testConfig)
	writeNamed(t, st, "kept", []byte("the first file"))
	root, err := st.Root("kept")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Sync(root); err != nil {
		t.Fatal(err)
	}
	st.Forget(root)

	// renamings that no commit follows
	state := append([]byte(nil), d.data...)
	writeNamed(t, st, "kept", []byte("a second file, which the crash loses"))
	writeNamed(t, st, "lost", []byte("a third"))
	st.Close()

	st, err = OpenDisk(&memDisk{data: state}, testConfig)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	checkNamed(t, st, []string{"kept", "lost"}, map[string][]byte{"kept": []byte("the first file")})
}

// SetRoot refuses a name that the table cannot hold.
func TestRootNames(t *testing.T) {
	st, _ := newTestStore(t, 1024*1024, testConfig)
	defer st.Close()
	root, err := st.Write(0, 0, 0, 4, []byte("file"), BTData)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"", strings.Repeat("n", MaxRootName+1), "a\x00b"} {
		if err := st.SetRoot(name, root); err == nil {
			t.Errorf("the name %q was accepted", name)
		}
	}
	if err := st.SetRoot("invalid", IDInval); err == nil {
		t.Error("the ID that names no block was given a name")
	}
	if _, err := st.Root("invalid"); err != syscall.ENOENT {
		t.Errorf("the name refused: %v", err)
	}
	if err := st.SetRoot(strings.Repeat("n", MaxRootName), root); err != nil {
		t.Errorf("a name of %d bytes: %v", MaxRootName, err)
	}
	if _, err := st.Root(""); err != syscall.ENOENT {
		t.Errorf("the empty name: %v", err)
	}
}

// Ref gives the ID that an entry holds and holds the file it names, which
// then outlives the entry. It gives IDNull for an entry in a hole and
// IDInval as it is, and fails where no entry starts.
func TestRef(t *testing.T) {
	st, _ := newTestStore(t, 1024*1024, testConfig)
	defer st.Close()

	data := []byte("the file the record names")
	file, err := st.Write(0, 0, 0, len(data), data, BTData)
	if err != nil {
		t.Fatal(err)
	}
	// records 0 to 29, a hole of two records, and a last record
	ids := make([]uint64, 30)
	ids[7], ids[8], ids[29] = file, IDInval, file
	rec := records(ids...)
	first, err := st.Write(0, 0, 0, len(rec), rec, btTestRecords)
	if err != nil {
		t.Fatal(err)
	}
	last := records(file)
	root, err := st.Write(first, 32*recLen, 32*recLen, len(last), last, btTestRecords)
	if err != nil {
		t.Fatal(err)
	}
	st.Forget(first)
	st.Forget(file)

	for _, c := range []struct {
		n    uint64
		want uint64
	}{{0, IDNull}, {7, file}, {8, IDInval}, {29, file}, {30, IDNull}, {31, IDNull}, {32, file}} {
		id, err := st.Ref(root, c.n*recLen)
		if err != nil || id != c.want {
			t.Fatalf("record %d: ID %d, error %v; want %d", c.n, id, err, c.want)
		}
	}
	for _, offset := range []uint64{1, 8, 7*recLen + 8, 33 * recLen, 1 << 30} {
		if id, err := st.Ref(root, offset); err == nil {
			t.Errorf("Ref at offset %d gave %d", offset, id)
		}
	}
	if id, err := st.Ref(file, 0); err == nil {
		t.Errorf("Ref in plain data gave %d", id)
	}
	if id, err := st.Ref(IDNull, 0); err == nil {
		t.Errorf("Ref in the empty file gave %d", id)
	}

	// The three holds keep the file after the records are gone. Two of
	// them are given up before any commit: the one left keeps the file
	// through the commit, which drops what nothing holds.
	st.Forget(root)
	for i := 0; i < 2; i++ {
		if err := st.Forget(file); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.bc.Commit(1); err != nil {
		t.Fatal(err)
	}
	if got, err := readFile(st, file); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("with one hold: read %d bytes, error %v", len(got), err)
	}
	if err := st.Forget(file); err != nil {
		t.Fatal(err)
	}
	if n := heldRoots(st); n != 0 {
		t.Errorf("%d roots are held after the last was forgotten", n)
	}
}
