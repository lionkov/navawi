package navawi

import (
	"bytes"
	"errors"
	"io"
	"math/rand"
	"sync"
	"testing"
	"time"
)

// A small configuration: the trees are deep, the caches evict, and the
// segments fill after a few commits, all with little data.
var testConfig = Config{
	Maxblocksz:     256,
	Maxdatablocksz: 512,
	Segmentsz:      64 * 1024,
	Dcacheblksz:    4096,
	Dcachesz:       64,
	Bcachesz:       128,
	Maxuncommitted: 4 * 1024,
	Committime:     time.Hour,

	// The largest block has 1,024 bytes, and a large free block 1,120.
	// As in a store of the default configuration, free blocks of a
	// quarter of that and more are used.
	floor: 256,
}

type diskWrite struct {
	off  int64
	data []byte

	// The write is a discard, and data what it left of the bytes.
	discard bool
}

// memDisk is a Disk kept in memory. It records every write, and the number
// of writes that each Sync made durable, so that a test can build the
// states in which a crash could leave the disk.
type memDisk struct {
	sync.Mutex
	data   []byte
	reads  int // number of reads
	writes []diskWrite
	syncs  []int // number of writes made durable by each Sync

	// If set, wrote is called after each write, with what was written.
	wrote func(p []byte)

	// The ranges that were discarded, in order, and the error that
	// Discard returns, if it is to fail. If set, discarding is called
	// before each discard.
	discards   []extent
	discardErr error
	discarding func(off, n int64)
}

func newMemDisk(size int) *memDisk {
	return &memDisk{data: make([]byte, size)}
}

func (d *memDisk) ReadAt(p []byte, off int64) (int, error) {
	d.Lock()
	defer d.Unlock()
	d.reads++
	if off < 0 || off >= int64(len(d.data)) {
		return 0, io.EOF
	}

	n := copy(p, d.data[off:])
	if n < len(p) {
		return n, io.EOF
	}

	return n, nil
}

func (d *memDisk) WriteAt(p []byte, off int64) (int, error) {
	d.Lock()
	if off < 0 || off+int64(len(p)) > int64(len(d.data)) {
		d.Unlock()
		return 0, errors.New("write past the end of the disk")
	}

	copy(d.data[off:], p)
	d.writes = append(d.writes, diskWrite{off: off, data: append([]byte(nil), p...)})
	wrote := d.wrote
	d.Unlock()
	if wrote != nil {
		wrote(p)
	}

	return len(p), nil
}

// Discard makes garbage of the range, the worst that a disk may do with
// it: whoever reads the bytes before writing them reads no block, no
// header and no fragment. The discard is recorded as a write of the
// garbage, since a crash may keep it or lose it as it may a write.
func (d *memDisk) Discard(off, n int64) error {
	d.Lock()
	discarding := d.discarding
	d.Unlock()
	if discarding != nil {
		discarding(off, n)
	}

	d.Lock()
	defer d.Unlock()
	if d.discardErr != nil {
		return d.discardErr
	}
	if off < 0 || n <= 0 || off+n > int64(len(d.data)) {
		return errors.New("discard past the end of the disk")
	}

	garbage := bytes.Repeat([]byte{0xdd}, int(n))
	copy(d.data[off:], garbage)
	d.writes = append(d.writes, diskWrite{off, garbage, true})
	d.discards = append(d.discards, extent{uint64(off), uint64(off + n)})
	return nil
}

func (d *memDisk) Sync() error {
	d.Lock()
	d.syncs = append(d.syncs, len(d.writes))
	d.Unlock()
	return nil
}

func (d *memDisk) Close() error {
	return nil
}

// tear applies part of the write w to the disk content data: either the
// first bytes of it, or some of its 512-byte sectors.
func tear(data []byte, w diskWrite, rnd *rand.Rand) {
	if rnd.Intn(2) == 0 {
		n := rnd.Intn(len(w.data) + 1)
		copy(data[w.off:], w.data[:n])
		return
	}

	for start := 0; start < len(w.data); {
		// sectors are aligned on the disk, not in the write
		end := start + 512 - int(w.off+int64(start))%512
		if end > len(w.data) {
			end = len(w.data)
		}

		if rnd.Intn(2) == 0 {
			copy(data[w.off+int64(start):], w.data[start:end])
		}

		start = end
	}
}

// newTestStore formats a disk of the specified size and opens a store on
// it.
func newTestStore(t *testing.T, size int, conf Config) (*Store, *memDisk) {
	t.Helper()
	d := newMemDisk(size)
	err := FormatDisk(d, uint64(size), conf.Segmentsz)
	if err != nil {
		t.Fatal(err)
	}

	st, err := OpenDisk(d, conf)
	if err != nil {
		t.Fatal(err)
	}

	return st, d
}

// readFile reads the whole file with the specified root.
func readFile(st *Store, root uint64) ([]byte, error) {
	size, err := st.Size(root)
	if err != nil {
		return nil, err
	}

	buf := make([]byte, size)
	for p := buf; len(p) > 0; {
		n, err, _ := st.Read(root, size-uint64(len(p)), p, true)
		if err != nil {
			return nil, err
		}

		if n == 0 {
			return nil, errors.New("short read")
		}

		p = p[n:]
	}

	return buf, nil
}

// diskID makes the file root durable and returns its ID on the disk. The
// ID is for looking at the disk: nobody holds it, and the store refuses
// it.
func diskID(t *testing.T, st *Store, root uint64) uint64 {
	t.Helper()
	err := st.Sync(root)
	if err != nil {
		t.Fatal(err)
	}

	id, err := st.Id(root)
	if err != nil {
		t.Fatal(err)
	}

	if id%2 != 0 {
		t.Fatalf("root %d has no disk ID after Sync", root)
	}

	return id
}

// holdDiskID holds the block with the disk ID id as a root. Only a test
// can do it: the store gives its callers no ID without a hold, and takes
// none from them without one.
func holdDiskID(st *Store, id uint64) {
	st.bc.AddLiveBlock(id)
}

// heldRoots returns the number of roots that are held.
func heldRoots(st *Store) int {
	st.bc.Lock()
	defer st.bc.Unlock()
	return len(st.bc.liveblocks)
}

// gateDisk is a memDisk whose reads can be held after they have taken the
// data, so that a test can change the disk before a read returns.
type gateDisk struct {
	*memDisk
	hold    bool
	reading chan bool // receives when a held read has taken its data
	release chan bool // lets a held read return
}

func (d *gateDisk) ReadAt(p []byte, off int64) (int, error) {
	n, err := d.memDisk.ReadAt(p, off)
	if d.hold {
		d.reading <- true
		<-d.release
	}

	return n, err
}

// A read that took its data before a write must not leave that data in
// the cache after the write's Discard.
func TestDiskCacheDiscard(t *testing.T) {
	const blksz = 4096

	d := &gateDisk{memDisk: newMemDisk(4 * blksz), reading: make(chan bool), release: make(chan bool)}
	dc := NewDiskCache(d, blksz, 4)

	d.hold = true
	done := make(chan error)
	go func() {
		_, err := dc.ReadAll(0, 8)
		done <- err
	}()

	<-d.reading
	d.hold = false
	if _, err := d.WriteAt([]byte{1, 2, 3, 4, 5, 6, 7, 8}, 0); err != nil {
		t.Fatal(err)
	}

	dc.Discard(0, 8)
	d.release <- true
	if err := <-done; err != nil {
		t.Fatal(err)
	}

	b, err := dc.ReadAll(0, 8)
	if err != nil {
		t.Fatal(err)
	}

	if b[0] != 1 || b[7] != 8 {
		t.Errorf("read after a write returned stale data: %v", b)
	}
}
