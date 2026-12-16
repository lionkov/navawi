package navawi

import (
	"bytes"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// A holdDisk is a memDisk that can hold one read or one write: the call
// does its work, tells the test, and returns when the test lets it.
type holdDisk struct {
	*memDisk
	mu        sync.Mutex
	holdRead  bool
	holdWrite bool
	reads     int           // the reads so far
	held      chan struct{} // receives when a call is held
	release   chan struct{} // lets the held call return
	freed     sync.Once     // closes release
}

func (d *holdDisk) arm(read bool) {
	d.mu.Lock()
	d.holdRead, d.holdWrite = read, !read
	d.mu.Unlock()
}

// free lets the held call return, and holds no call from here on. A test
// that arms the disk defers it after Close: if the test fails while a
// call of the collector's is held, Close would otherwise wait for the
// collector without end.
func (d *holdDisk) free() {
	d.mu.Lock()
	d.holdRead, d.holdWrite = false, false
	d.mu.Unlock()
	d.freed.Do(func() { close(d.release) })
}

func (d *holdDisk) nreads() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.reads
}

func (d *holdDisk) ReadAt(p []byte, off int64) (int, error) {
	n, err := d.memDisk.ReadAt(p, off)
	d.mu.Lock()
	d.reads++
	hold := d.holdRead
	d.holdRead = false
	d.mu.Unlock()
	if hold {
		d.held <- struct{}{}
		<-d.release
	}
	return n, err
}

func (d *holdDisk) WriteAt(p []byte, off int64) (int, error) {
	n, err := d.memDisk.WriteAt(p, off)
	d.mu.Lock()
	hold := d.holdWrite
	d.holdWrite = false
	d.mu.Unlock()
	if hold {
		d.held <- struct{}{}
		<-d.release
	}
	return n, err
}

const (
	lowDisk = 8 * 64 * 1024 // the disk of lowStore
	lowFile = 8192          // the size of its files
)

// lowStore makes a store with little room and much for the collector to
// find: 50 files that their roots hold take most of the disk, and are
// committed. The test lets go of what it wants found. No pass begins in
// the background until the test calls start, which asks for one as a
// commit does; the collector then begins one whatever room the last pass
// left.
func lowStore(t *testing.T) (st *Store, d *holdDisk, roots []uint64, start func()) {
	t.Helper()
	conf := testConfig
	conf.Maxuncommitted = 4 * 1024 * 1024
	conf.Lowwater = lowDisk
	d = &holdDisk{memDisk: newMemDisk(lowDisk), held: make(chan struct{}, 1), release: make(chan struct{})}
	if err := FormatDisk(d, lowDisk, conf.Segmentsz); err != nil {
		t.Fatal(err)
	}
	st, err := OpenDisk(d, conf)
	if err != nil {
		t.Fatal(err)
	}
	st.bc.Lock()
	onLow := st.bc.onLow
	st.bc.onLow = nil
	st.bc.Unlock()

	for i := 0; i < 50; i++ {
		root, err := st.Write(0, 0, 0, lowFile, bytes.Repeat([]byte{byte(i)}, lowFile), BTData)
		if err == nil && i%5 == 4 {
			err = st.Sync(root)
		}
		if err != nil {
			t.Fatal(err)
		}
		roots = append(roots, root)
	}
	return st, d, roots, func() {
		st.bc.Lock()
		st.bc.passat = st.bc.lowwater
		st.bc.Unlock()
		onLow()
	}
}

// letGo gives up the roots, which are on the disk.
func letGo(t *testing.T, st *Store, roots []uint64) {
	t.Helper()
	for _, root := range roots {
		if err := st.Forget(root); err != nil {
			t.Fatal(err)
		}
	}
}

// passCount returns the number of passes of the collector that have
// ended. It waits for one that is under way.
func passCount(st *Store) uint64 {
	st.gc.Lock()
	defer st.gc.Unlock()
	return st.passes
}

// waitPasses waits until n passes of the collector have ended.
func waitPasses(t *testing.T, st *Store, n uint64) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); passCount(st) < n; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%d passes of the collector have ended, want %d", passCount(st), n)
		}
	}
}

// await receives from c. If nothing arrives in ten seconds the store has
// gone wrong, and await fails the test, having freed d so that the store
// can be closed.
func await[T any](t *testing.T, d *holdDisk, c <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-c:
		return v
	case <-time.After(10 * time.Second):
	}
	d.free()
	t.Fatalf("waited ten seconds for %s", what)
	panic("not reached")
}

// returned reports whether a value arrives on c within a short while.
func returned(c chan error) (error, bool) {
	select {
	case err := <-c:
		return err, true
	case <-time.After(50 * time.Millisecond):
		return nil, false
	}
}

// A commit asks for a pass in the background when it leaves less room
// than the mark and a pass may find space; after a pass, not until the
// room is half of what the pass left.
func TestLowWater(t *testing.T) {
	const lowwater = 150 * 1024

	conf := testConfig
	conf.Maxuncommitted = 4 * 1024 * 1024
	conf.Lowwater = lowwater
	st, _ := newTestStore(t, lowDisk, conf)
	defer st.Close()
	asked := 0
	st.bc.Lock()
	st.bc.onLow = func() { asked++ }
	st.bc.Unlock()
	room := func() uint64 {
		t.Helper()
		// Space counts the free blocks, if nothing has yet.
		if _, err := st.Space(); err != nil {
			t.Fatal(err)
		}
		st.bc.Lock()
		defer st.bc.Unlock()
		return st.bc.room()
	}
	// file writes a file of size bytes and commits it.
	file := func(size int) uint64 {
		t.Helper()
		root, err := st.Write(0, 0, 0, size, make([]byte, size), BTData)
		if err == nil {
			err = st.Sync(root)
		}
		if err != nil {
			t.Fatal(err)
		}
		return root
	}
	expect := func(what string, n int) {
		t.Helper()
		if asked != n {
			t.Fatalf("%s: a pass was asked for %d times, want %d; room %d, the next pass below %d", what, asked, n, room(), st.bc.passat)
		}
	}

	// With room above the mark no commit asks, though the store, just
	// opened, may have space to find.
	var roots []uint64
	for room() > lowwater+4*lowFile {
		roots = append(roots, file(lowFile))
	}
	expect("above the mark", 0)

	// Below it every commit asks, until a pass runs.
	for room() >= lowwater {
		roots = append(roots, file(lowFile))
	}
	expect("the first commit below the mark", 1)
	roots = append(roots, file(100))
	expect("the second commit below the mark", 2)

	// The pass finds nothing, and takes the promise of room with it:
	// no commit asks, though the room is below the mark. (The promise
	// returns when the allocator goes on to another segment, which
	// small files do not make it do here.)
	if _, err := st.Collect(); err != nil {
		t.Fatal(err)
	}
	left := room()
	if st.bc.passat != left/2 {
		t.Fatalf("after a pass that left %d bytes, the next begins below %d", left, st.bc.passat)
	}
	seg := st.sm.tipSegment()
	for i := 0; i < 3; i++ {
		roots = append(roots, file(100))
	}
	expect("with nothing to find", 2)

	// Nor would one ask if the next pass were to begin at the mark,
	// above the room that there is.
	st.bc.Lock()
	st.bc.passat = lowwater
	st.bc.Unlock()
	roots = append(roots, file(100))
	st.bc.Lock()
	st.bc.passat = left / 2
	st.bc.Unlock()
	if st.sm.tipSegment() != seg {
		t.Fatal("the allocator went on to another segment")
	}
	expect("with nothing to find and room below where a pass begins", 2)

	// With something to find, a commit asks only when half of what
	// the pass left is gone.
	letGo(t, st, roots[:4])
	roots = roots[4:]
	for room() > left/2+2*lowFile {
		roots = append(roots, file(lowFile))
	}
	expect("with more than half the room left", 2)
	for room() >= left/2 {
		roots = append(roots, file(lowFile))
	}
	expect("with less than half the room left", 3)

	// A pass that leaves more than twice the mark sets the mark
	// again, and above it no commit asks, whatever there is to find.
	letGo(t, st, roots[:len(roots)*3/4])
	roots = roots[len(roots)*3/4:]
	if _, err := st.Collect(); err != nil {
		t.Fatal(err)
	}
	if left = room(); left < 2*lowwater || st.bc.passat != lowwater {
		t.Fatalf("after a pass that left %d bytes, the next begins below %d", left, st.bc.passat)
	}
	letGo(t, st, roots[:2])
	roots = roots[2:]
	for room() > lowwater+4*lowFile {
		roots = append(roots, file(lowFile))
	}
	expect("above the mark, with space to find", 3)
	for room() >= lowwater {
		file(lowFile)
	}
	expect("below the mark again", 4)

	// While a pass is under way no commit asks for another.
	st.bc.Lock()
	st.bc.passing = true
	st.bc.Unlock()
	file(100)
	st.bc.Lock()
	st.bc.passing = false
	st.bc.Unlock()
	expect("during a pass", 4)
	file(100)
	expect("after it", 5)
}

// When a commit leaves little room, a pass of the collector runs in the
// background and finds the space of the files that were let go. No write
// is refused or waits for it.
func TestBackgroundPass(t *testing.T) {
	conf := testConfig
	conf.Maxuncommitted = 4 * 1024 * 1024
	conf.Lowwater = 200 * 1024
	st, d := newTestStore(t, lowDisk, conf)

	// The commits that ask for a pass are counted. A commit asks
	// before its Sync returns.
	var asked atomic.Int32
	st.bc.Lock()
	onLow := st.bc.onLow
	st.bc.onLow = func() {
		asked.Add(1)
		onLow()
	}
	st.bc.Unlock()

	var roots []uint64
	write := func(what string) {
		t.Helper()
		root, err := st.Write(0, 0, 0, lowFile, bytes.Repeat([]byte{byte(len(roots))}, lowFile), BTData)
		if err == nil {
			err = st.Sync(root)
		}
		if err != nil {
			t.Fatalf("%s, file %d: %v", what, len(roots), err)
		}
		roots = append(roots, root)
	}

	// The first commit below the mark starts a pass, which finds
	// nothing.
	for i := 0; i < 40; i++ {
		write("the first files")
	}
	waitPasses(t, st, 1)
	before, err := st.Space()
	if err != nil {
		t.Fatal(err)
	}
	if n := passCount(st); n != 1 || asked.Load() == 0 || before.Free >= conf.Lowwater {
		t.Fatalf("%d passes have ended and %d commits asked for one, with %d bytes free", n, asked.Load(), before.Free)
	}

	// Files are let go, and the room falls to where the next pass
	// begins, half of what that pass left. The commit that leaves so
	// little starts a pass.
	letGo(t, st, roots[:30])
	st.bc.Lock()
	passat := st.bc.passat
	st.bc.Unlock()
	if passat == 0 || passat >= before.Free {
		t.Fatalf("with %d bytes free the next pass begins below %d", before.Free, passat)
	}
	for n := asked.Load(); asked.Load() == n; {
		if len(roots) > 60 {
			t.Fatal("no commit asked for a pass")
		}
		write("the files that fill the disk")
	}
	waitPasses(t, st, 2)
	after, err := st.Space()
	if err != nil {
		t.Fatal(err)
	}
	if n := passCount(st); n != 2 || after.Free < passat+20*lowFile {
		t.Fatalf("a commit asked for a pass with less than %d bytes free; 30 files of %d had been let go, and after %d passes %d are free", passat, lowFile, n, after.Free)
	}
	if _, err := checkFree(st, false); err != nil {
		t.Fatal(err)
	}
	st.bc.Lock()
	passerr := st.bc.passerr
	st.bc.Unlock()
	if passerr != nil {
		t.Fatalf("the pass in the background: %v", passerr)
	}

	// The files that are held read as they were written, also after a
	// restart, which the collector's goroutine does not keep waiting.
	for i, root := range roots[30:] {
		if got, err := readFile(st, root); err != nil || !bytes.Equal(got, bytes.Repeat([]byte{byte(i + 30)}, lowFile)) {
			t.Fatalf("file %d: read %d bytes, error %v", i+30, len(got), err)
		}
	}
	if err := st.SetRoot("file", roots[40]); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-st.gcexited:
	default:
		t.Fatal("the collector's goroutine outlives the store")
	}
	if st, err = OpenDisk(d, conf); err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	root, err := st.Root("file")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := readFile(st, root); err != nil || !bytes.Equal(got, bytes.Repeat([]byte{40}, lowFile)) {
		t.Fatalf("after a restart: read %d bytes, error %v", len(got), err)
	}
}

// A write that finds no room while a pass is under way waits for the
// pass, and has the room that it finds.
func TestWriteWaitsForPass(t *testing.T) {
	st, d, roots, start := lowStore(t)
	defer st.Close()
	defer d.free()
	letGo(t, st, roots[:30])
	d.arm(true)
	start()
	await(t, d, d.held, "a pass in the background to read")

	// The pass is in its mark. It has taken the promise of room.
	sp, err := st.Space()
	if err != nil {
		t.Fatal(err)
	}
	size := int(sp.Avail) + 10*lowFile
	done := make(chan error, 1)
	var root uint64
	go func() {
		var err error
		root, err = st.Write(0, 0, 0, size, make([]byte, size), BTData)
		done <- err
	}()
	if err, ok := returned(done); ok {
		t.Fatalf("a write of %d bytes with %d available did not wait for the pass: %v", size, sp.Avail, err)
	}

	// A second request, made while the pass runs, finds after it that
	// nothing calls for another.
	start()
	d.release <- struct{}{}
	if err := await(t, d, done, "the write to return"); err != nil {
		t.Fatalf("the write, after the pass: %v", err)
	}
	for end := time.Now().Add(50 * time.Millisecond); time.Now().Before(end); time.Sleep(time.Millisecond) {
		if n := passCount(st); n != 1 {
			t.Fatalf("%d passes ran, want the one in the background", n)
		}
	}
	if err := st.Sync(root); err != nil {
		t.Fatal(err)
	}
}

// A commit that finds no free block while a pass is under way waits for
// the pass, and writes into the room that it finds.
func TestCommitWaitsForPass(t *testing.T) {
	st, d, roots, start := lowStore(t)
	defer st.Close()
	defer d.free()

	// With nothing for a pass to find, a file of more blocks than the
	// free blocks hold. The store would refuse it; the test lets it in.
	if _, err := st.Collect(); err != nil {
		t.Fatal(err)
	}
	sp, err := st.Space()
	if err != nil {
		t.Fatal(err)
	}
	st.bc.Lock()
	st.bc.usable = 2 * sp.Free
	st.bc.Unlock()
	root, err := st.Write(0, 0, 0, int(sp.Free), make([]byte, sp.Free), BTData)
	if err != nil {
		t.Fatal(err)
	}
	if sp, err = st.Space(); err != nil || sp.Free != 0 {
		t.Fatalf("the file leaves %d bytes free, error %v", sp.Free, err)
	}

	letGo(t, st, roots[:30])
	passes := passCount(st)
	d.arm(true)
	start()
	await(t, d, d.held, "a pass in the background to read")

	done := make(chan error, 1)
	go func() { done <- st.Sync(root) }()
	if err, ok := returned(done); ok {
		t.Fatalf("the commit did not wait for the pass: %v", err)
	}

	d.release <- struct{}{}
	if err := await(t, d, done, "the commit to return"); err != nil {
		t.Fatalf("the commit, after the pass: %v", err)
	}
	if n := passCount(st) - passes; n != 1 {
		t.Errorf("%d passes ran, want the one in the background", n)
	}
	if c := st.Counters(); c.CommitWaits != 1 || c.CommitWaitTime <= 0 {
		t.Errorf("%d commits are counted as having waited, for %v", c.CommitWaits, c.CommitWaitTime)
	}
	if got, err := readFile(st, root); err != nil || len(got) == 0 {
		t.Fatalf("the file: read %d bytes, error %v", len(got), err)
	}
}

// Close stops a pass that is under way in the background: in its mark,
// before it reads another block; and after its mark, before it sweeps a
// segment. A pass that was stopped has listed nothing.
func TestCloseStopsPass(t *testing.T) {
	for _, inMark := range []bool{true, false} {
		st, d, roots, start := lowStore(t)
		letGo(t, st, roots[:30])
		if _, err := checkFree(st, false); err != nil {
			t.Fatal(err)
		}
		before, _, _ := st.sm.freeBytes()

		// A read is the mark's; a write, the checkpoint that
		// follows the mark.
		d.arm(inMark)
		start()
		await(t, d, d.held, "a pass in the background to reach the disk")
		reads := d.nreads()
		st.gcstopped.Do(func() { close(st.gcstop) })
		d.release <- struct{}{}
		await(t, d, st.gcexited, "the collector to stop")
		if n := d.nreads() - reads; n != 0 {
			t.Errorf("in the mark %v: the pass read %d times after it was told to stop", inMark, n)
		}
		if n := passCount(st); n != 0 {
			t.Errorf("in the mark %v: %d passes ended", inMark, n)
		}
		st.bc.Lock()
		garbage, passing, passerr := st.bc.garbage, st.bc.passing, st.bc.passerr
		st.bc.Unlock()
		if !garbage || passing || passerr != nil {
			t.Errorf("in the mark %v: after the pass was stopped: space to find %v, a pass under way %v, error %v", inMark, garbage, passing, passerr)
		}

		// A pass lists large free blocks where files died. When it
		// begins, the allocator lets go of small ones that it holds,
		// which are then on no list until a pass ends.
		if _, err := checkFree(st, false); err != nil {
			t.Errorf("in the mark %v: %v", inMark, err)
		}
		if after, _, _ := st.sm.freeBytes(); after != before {
			t.Errorf("in the mark %v: %d bytes are in large free blocks; %d were", inMark, after, before)
		}

		if err := st.Close(); err != nil {
			t.Fatal(err)
		}
		conf := testConfig
		st, err := OpenDisk(d, conf)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := checkFree(st, false); err != nil {
			t.Errorf("in the mark %v, after a restart: %v", inMark, err)
		}
		if err := st.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

// A pass in the background that fails leaves the store working and what
// it would have found still to be found. Its error is kept for the
// statistics, and a write that comes to need the room has it from a pass
// of its own.
func TestBackgroundPassFails(t *testing.T) {
	st, d, roots, start := lowStore(t)
	defer st.Close()
	letGo(t, st, roots[:30])
	id := diskID(t, st, roots[40])
	if id&idNoIDs != 0 {
		t.Fatalf("the file's root, %#x, holds no IDs", id)
	}
	d.Lock()
	d.data[idOffset(id)+BTHeaderSize+20] ^= 1
	d.Unlock()

	start()
	failed := func() error {
		st.gc.Lock()
		defer st.gc.Unlock()
		st.bc.Lock()
		defer st.bc.Unlock()
		return st.bc.passerr
	}
	for deadline := time.Now().Add(10 * time.Second); failed() == nil; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the pass over a damaged block did not fail")
		}
	}
	st.bc.Lock()
	garbage, passing := st.bc.garbage, st.bc.passing
	st.bc.Unlock()
	if !garbage || passing || passCount(st) != 0 || !strings.Contains(st.Stats(), failed().Error()) {
		t.Errorf("after the pass failed: space to find %v, a pass under way %v, %d passes ended; the statistics:\n%s", garbage, passing, passCount(st), st.Stats())
	}

	// The store works.
	if got, err := readFile(st, roots[41]); err != nil || len(got) != lowFile {
		t.Fatalf("a read: %d bytes, error %v", len(got), err)
	}
	root, err := st.Write(0, 0, 0, 100, make([]byte, 100), BTData)
	if err == nil {
		err = st.Sync(root)
	}
	if err != nil {
		t.Fatalf("a small file: %v", err)
	}

	// A write with no room runs its own pass.
	sp, err := st.Space()
	if err != nil {
		t.Fatal(err)
	}
	size := int(sp.Avail) + 10*lowFile
	if _, err := st.Write(0, 0, 0, size, make([]byte, size), BTData); err == nil || err == ErrFull || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("a write that needs the room of the files let go: %v", err)
	}
	if c := st.Counters(); c.Refused != 0 || c.WriteWaits != 1 {
		t.Errorf("the write failed, and not for want of room: %d writes are counted as refused, %d as having waited", c.Refused, c.WriteWaits)
	}
}
