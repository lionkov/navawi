package navawi

import (
	"bytes"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// refused checks that each call of the store that takes a root refuses
// the root id, which nobody holds, with ErrNotHeld.
func refused(t *testing.T, st *Store, what string, id uint64) {
	t.Helper()
	var buf [8]byte
	check := func(call string, err error) {
		t.Helper()
		if !errors.Is(err, ErrNotHeld) {
			t.Errorf("%s of %s: error %v", call, what, err)
		}
	}
	_, err, _ := st.Read(id, 0, buf[:], true)
	check("Read", err)
	_, err = st.Write(id, 0, 0, len(buf), buf[:], BTData)
	check("Write", err)
	_, err = st.Size(id)
	check("Size", err)
	_, err = st.Id(id)
	check("Id", err)
	_, err = st.Ref(id, 0)
	check("Ref", err)
	check("Sync", st.Sync(id))
	check("Forget", st.Forget(id))
	check("SetRoot", st.SetRoot("refused", id))
	_, err = st.Write(0, 0, 0, recLen, records(id), btTestRecords)
	check("Write of an entry that names", err)
	_, err = st.Write(0, 0, 0, 3*recLen, records(IDNull, IDInval, id), btTestRecords)
	check("Write of a third entry that names", err)
	if _, err := st.Root("refused"); err == nil {
		t.Errorf("SetRoot of %s left a name", what)
	}
}

// The store takes a root only from a caller that holds it: one that
// Write, Root or Ref returned and Forget has not been given. It refuses a
// root that was forgotten, the disk ID of a file that is held under the
// ID that Write returned, and a number that was never a root. The empty
// file needs no hold.
func TestHoldRule(t *testing.T) {
	st, d := newTestStore(t, 1024*1024, testConfig)
	data := bytes.Repeat([]byte("held "), 600)
	write := func() uint64 {
		t.Helper()
		id, err := st.Write(0, 0, 0, len(data), data, BTData)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}

	// forgotten before any commit, and after one
	early := write()
	if err := st.Forget(early); err != nil {
		t.Fatal(err)
	}
	refused(t, st, "a root forgotten before its commit", early)
	late := write()
	lateID := diskID(t, st, late)
	if err := st.Forget(late); err != nil {
		t.Fatal(err)
	}
	refused(t, st, "a root forgotten after its commit", late)
	refused(t, st, "the disk ID of a forgotten root", lateID)

	// held, under the ID that Write returned and no other
	root := write()
	id := diskID(t, st, root)
	refused(t, st, "the disk ID of a root held under another ID", id)
	refused(t, st, "a number that is no root", 12345)
	if got, err := readFile(st, root); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("the held root: read %d bytes, error %v", len(got), err)
	}

	// the empty file
	var buf [8]byte
	if n, err, _ := st.Read(IDNull, 0, buf[:], true); err != nil || n != 0 {
		t.Errorf("Read of the empty file: %d bytes, error %v", n, err)
	}
	if size, err := st.Size(IDNull); err != nil || size != 0 {
		t.Errorf("Size of the empty file: %d, error %v", size, err)
	}
	if err := st.Sync(IDNull); err != nil {
		t.Errorf("Sync of the empty file: %v", err)
	}
	if err := st.Forget(IDNull); err != nil {
		t.Errorf("Forget of the empty file: %v", err)
	}

	// An entry may name a root that is held, and then keeps the file:
	// Ref takes it from the entry, with a hold for each time.
	dir, err := st.Write(0, 0, 0, 2*recLen, records(root, IDNull), btTestRecords)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Forget(root); err != nil {
		t.Fatal(err)
	}
	refused(t, st, "a root that only an entry names", root)
	a, err := st.Ref(dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	b, err := st.Ref(dir, 0)
	if err != nil || b != a {
		t.Fatalf("the second Ref gave %d, error %v; the first gave %d", b, err, a)
	}
	for i := 0; i < 2; i++ {
		if got, err := readFile(st, a); err != nil || !bytes.Equal(got, data) {
			t.Fatalf("with %d holds: read %d bytes, error %v", 2-i, len(got), err)
		}
		if err := st.Forget(a); err != nil {
			t.Fatal(err)
		}
	}
	refused(t, st, "a root whose holds are given up", a)

	// Root gives a hold each time, and a restart leaves none but the
	// root table's.
	if err := st.SetRoot("dir", dir); err != nil {
		t.Fatal(err)
	}
	if err := st.Forget(dir); err != nil {
		t.Fatal(err)
	}
	refused(t, st, "a root that only a name keeps", dir)
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st, err = OpenDisk(d, testConfig)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	refused(t, st, "the disk ID of a file, after a restart", id)
	x, err := st.Root("dir")
	if err != nil {
		t.Fatal(err)
	}
	y, err := st.Root("dir")
	if err != nil || y != x {
		t.Fatalf("the second Root gave %d, error %v; the first gave %d", y, err, x)
	}
	file, err := st.Ref(x, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := readFile(st, file); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("after the restart: read %d bytes, error %v", len(got), err)
	}
	for _, r := range []uint64{x, y, file} {
		if err := st.Forget(r); err != nil {
			t.Fatal(err)
		}
	}
	refused(t, st, "a named root whose holds are given up", x)
	refused(t, st, "a file whose hold is given up, after a restart", file)

	// Only the root table is held now.
	if n := heldRoots(st); n != 1 {
		t.Errorf("%d roots are held; the root table should be the only one", n)
	}
}

// A reader takes a file from an entry with Ref while commits give the
// file, and then the entry, their disk IDs. Whichever ID the entry held,
// the reader's hold keeps it good. Run it with -race as well.
func TestRefDuringCommit(t *testing.T) {
	st, _ := newTestStore(t, 64<<20, testConfig)
	defer st.Close()

	var dir atomic.Uint64
	stop := make(chan bool)
	failed := make(chan error, 1)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		var buf [16]byte
		for {
			select {
			case <-stop:
				return
			default:
			}

			root := dir.Load()
			if root == 0 {
				continue
			}

			file, err := st.Ref(root, 0)
			if err == nil {
				var n int
				if n, err, _ = st.Read(file, 0, buf[:], true); err == nil && n != len(buf) {
					err = errors.New("short read")
				}
			}
			if err == nil {
				err = st.Forget(file)
			}
			if err != nil {
				failed <- err
				return
			}
		}
	}()

	// Every version of the records stays held: the reader may use any.
	for i := 0; i < 300; i++ {
		file, err := st.Write(0, 0, 0, 16, bytes.Repeat([]byte{byte(i)}, 16), BTData)
		if err != nil {
			t.Fatal(err)
		}

		// Every other file is committed before its record is written,
		// so that the record is uncommitted and names a file that is
		// not.
		if i%2 == 0 {
			if err := st.Sync(file); err != nil {
				t.Fatal(err)
			}
		}
		root, err := st.Write(0, 0, 0, recLen, records(file), btTestRecords)
		if err != nil {
			t.Fatal(err)
		}
		dir.Store(root)
		if err := st.Forget(file); err != nil {
			t.Fatal(err)
		}
		if err := st.Sync(root); err != nil {
			t.Fatal(err)
		}
	}

	close(stop)
	wg.Wait()
	select {
	case err := <-failed:
		t.Fatal(err)
	default:
	}
}

// ucacheHas reports whether the store still resolves the uncommitted ID,
// and returns the number of IDs that the next commit will look at.
func ucacheHas(st *Store, id uint64) (bool, int) {
	st.bc.Lock()
	defer st.bc.Unlock()
	return st.bc.ucache[id] != 0, len(st.bc.ucpending)
}

// The uncommitted ID of a committed root resolves for as long as the root
// is held, and a commit after the root is let go drops it. A commit looks
// at an ID that is held once, and not again until it is let go.
func TestUncommittedIDs(t *testing.T) {
	st, _ := newTestStore(t, 1024*1024, testConfig)
	defer st.Close()
	data := []byte("a file")
	commit := func() uint64 {
		t.Helper()
		id, err := st.Write(0, 0, 0, len(data), data, BTData)
		if err == nil {
			err = st.Sync(id)
		}
		if err != nil {
			t.Fatal(err)
		}
		return id
	}

	root := commit()
	for i := 0; i < 3; i++ {
		commit()
		if has, pending := ucacheHas(st, root); !has || pending != 0 {
			t.Fatalf("after %d more commits the ID of a held root resolves: %v; %d IDs are left to look at", i+1, has, pending)
		}
	}
	if got, err := readFile(st, root); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("the held root: read %q, error %v", got, err)
	}

	if err := st.Forget(root); err != nil {
		t.Fatal(err)
	}
	if has, pending := ucacheHas(st, root); !has || pending != 1 {
		t.Fatalf("before the next commit the ID of the root let go resolves: %v; %d IDs are left to look at", has, pending)
	}
	commit()
	if has, pending := ucacheHas(st, root); has || pending != 0 {
		t.Errorf("after a commit the ID of the root let go resolves: %v; %d IDs are left to look at", has, pending)
	}

	// Nobody holds the leaves and the index nodes of a file: their IDs
	// go with the commit after their own, and the roots' stay.
	long := bytes.Repeat(data, 1000)
	id, err := st.Write(0, 0, 0, len(long), long, BTData)
	if err == nil {
		err = st.Sync(id)
	}
	if err != nil {
		t.Fatal(err)
	}
	commit()
	st.bc.Lock()
	n := len(st.bc.ucache)
	st.bc.Unlock()
	if held := heldRoots(st); n != held {
		t.Errorf("%d uncommitted IDs resolve, and %d roots are held", n, held)
	}
}

// A commit does not visit every root that is held. A file server holds
// one for each file it knows, and with 200,000 held a commit that
// visited each took 7 ms, two thousand times what it takes with none
// held. The test allows twenty times, and a fifth of a second for what
// else the machine is doing.
func TestCommitManyHeld(t *testing.T) {
	if testing.Short() {
		t.Skip("holds 200,000 roots")
	}

	// commits returns the time of 400 commits beside held roots.
	commits := func(held int) time.Duration {
		// No pass of the collector begins by itself: it would take
		// the time that the test measures.
		conf := DefaultConfig
		conf.Lowwater = 0
		st, _ := newTestStore(t, 64*1024*1024, conf)
		defer st.Close()
		data := []byte("a small file")
		write := func() uint64 {
			t.Helper()
			id, err := st.Write(0, 0, 0, len(data), data, BTData)
			if err != nil {
				t.Fatal(err)
			}
			return id
		}

		for i := 0; i < held; i++ {
			write()
		}
		if err := st.Sync(write()); err != nil {
			t.Fatal(err)
		}

		start := time.Now()
		for i := 0; i < 400; i++ {
			id := write()
			if err := st.Sync(id); err != nil {
				t.Fatal(err)
			}
			if err := st.Forget(id); err != nil {
				t.Fatal(err)
			}
		}
		return time.Since(start)
	}

	alone := commits(0)
	beside := commits(200000)
	if beside > 20*alone+200*time.Millisecond {
		t.Errorf("400 commits took %v beside 200,000 held roots, and %v beside none", beside, alone)
	}
	t.Logf("400 commits: %v beside 200,000 held roots, %v beside none", beside, alone)
}
