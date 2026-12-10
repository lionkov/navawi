package navawi

import (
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
}

type diskWrite struct {
	off  int64
	data []byte
}

// memDisk is a Disk kept in memory. It records every write, and the number
// of writes that each Sync made durable, so that a test can build the
// states in which a crash could leave the disk.
type memDisk struct {
	sync.Mutex
	data   []byte
	writes []diskWrite
	syncs  []int // number of writes made durable by each Sync
}

func newMemDisk(size int) *memDisk {
	return &memDisk{data: make([]byte, size)}
}

func (d *memDisk) ReadAt(p []byte, off int64) (int, error) {
	d.Lock()
	defer d.Unlock()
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
	defer d.Unlock()
	if off < 0 || off+int64(len(p)) > int64(len(d.data)) {
		return 0, errors.New("write past the end of the disk")
	}

	copy(d.data[off:], p)
	d.writes = append(d.writes, diskWrite{off, append([]byte(nil), p...)})
	return len(p), nil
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

// A crash can tear the trailer that seals a segment. If the segment is
// full, that trailer is also the one that ends its log. The segment must
// then still be the active one, and must seal properly later.
func TestTornSeal(t *testing.T) {
	const segsz = 64 * 1024

	d := newMemDisk(2 * segsz)
	if err := FormatDisk(d, 2*segsz, segsz); err != nil {
		t.Fatal(err)
	}

	sm, err := NewSegmentManager(NewDiskCache(d, 4096, 16), d)
	if err != nil {
		t.Fatal(err)
	}

	// fill the first segment exactly
	n := sm.seg.freeSpace() - FGHeaderSize
	frag, err := sm.AllocFragment(n, n)
	if err == nil {
		err = sm.CommitFragment(frag, n)
	}

	if err != nil {
		t.Fatal(err)
	}

	if !sm.seg.isFull() {
		t.Fatalf("%d bytes free in the segment", sm.seg.freeSpace())
	}

	// the next allocation seals the segment: crash in that write
	state := append([]byte(nil), d.data...)
	nwrites := len(d.writes)
	if _, err = sm.AllocFragment(8, 8); err != nil {
		t.Fatal(err)
	}

	if len(d.writes) != nwrites+1 || sm.seg.offset != segsz {
		t.Fatalf("sealing made %d writes, active segment %d", len(d.writes)-nwrites, sm.seg.offset)
	}

	w := d.writes[nwrites]
	copy(state[w.off:], w.data[:3])

	d = &memDisk{data: state}
	dc := NewDiskCache(d, 4096, 16)
	sm, err = NewSegmentManager(dc, d)
	if err != nil {
		t.Fatal(err)
	}

	if sm.seg.offset != 0 || !sm.seg.isFull() {
		t.Fatalf("after the crash: active segment %d, %d bytes free", sm.seg.offset, sm.seg.freeSpace())
	}

	frag, err = sm.AllocFragment(8, 8)
	if err == nil {
		err = sm.CommitFragment(frag, 8)
	}

	if err != nil {
		t.Fatal(err)
	}

	s, err := readSegmentHeader(dc, 0)
	if err != nil {
		t.Fatal(err)
	}

	if clean, err := s.scan(dc, nil); err != nil || !clean {
		t.Errorf("first segment after sealing: clean %v, error %v", clean, err)
	}

	if off, err := FindActiveSegment(dc); err != nil || off != segsz {
		t.Errorf("active segment %d, error %v", off, err)
	}
}
