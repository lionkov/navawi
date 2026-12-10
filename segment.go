package navawi

import (
	"errors"
	"fmt"
	"hash/crc32"
	"sync"
)

var ErrFull = errors.New("storage full")

var crcTable = crc32.MakeTable(crc32.Castagnoli)

// The disk is a row of segments of one size. A commit writes its blocks as
// a fragment. The fragments form a chain: each has a number, one more than
// the last, and names the address where the next will be written. A
// checkpoint record says where the chain starts: it holds the number and
// the address of a fragment, and every fragment before that one is on the
// disk. Mount follows the chain from the newer of the two checkpoint
// records to its end, which is the first address that does not hold the
// fragment with the next number.
//
// A fragment also holds the ID of the root table as of its commit, so that
// the end of the chain gives the roots that the store has.
const (
	SGHMagic	= 0x48d2a89d
	SGHeaderSize	= 32

	// The version of the disk format, which every segment header holds.
	// A disk of another version is refused.
	FormatVersion	= 2

	FGMagic 	= 0x5f3329ab
	FGHeaderSize	= 40

	// Fragments start and end on a multiple of FGAlign bytes.
	FGAlign		= 8

	// The two checkpoint records lie in the first segment, each at the
	// start of CKSize bytes of its own, so that the write of one cannot
	// tear the other. The first segment's fragments start after them.
	CKMagic		= 0x1c3e85b7
	CKSize		= 4096
	ckRecordSize	= 32
)

type Segment struct {
	// Header
	// magic	uint32
	size		uint32
	prev		uint64		// address of the previous segment on disk
	next		uint64		// address of the next segment on disk
	// version	uint32		// FormatVersion
	// reserved	uint32

	offset		uint64
}

// Fragment header
//	magic		uint32
//	size		uint32		// includes the header and the padding to FGAlign
//	number		uint64
//	next		uint64		// address of the next fragment, 0 if the disk has no room for one
//	roottab		uint64		// ID of the root table
//	reserved	uint32
//	checksum	uint32		// CRC-32C of the fragment, computed with this field zero
type Fragment struct {
	size		uint32		// space allocated; the fragment written may be smaller

	offset		uint64
	DataOffset	uint64
	raw		[]byte		// the whole fragment, including the header
	Data		[]byte		// data part of the fragment
}

// Checkpoint record
//	magic		uint32
//	checksum	uint32		// CRC-32C of the rest of the record
//	number		uint64		// number of the fragment at addr
//	addr		uint64		// address where that fragment is or will be, 0 if the disk has no room for it
//	roottab		uint64		// ID of the root table before that fragment
type checkpoint struct {
	number		uint64
	addr		uint64
	roottab		uint64
}

type SegmentManager struct {
	sync.Mutex
	dc	*DiskCache	// for reading
	disk	Disk		// for writing
	seg	*Segment	// the segment that the next fragment goes to
	tip	uint64		// address of the next fragment, 0 if the disk has no room for one
	number	uint64		// number of the next fragment
	roottab	uint64		// ID of the root table as of the last fragment
	frag	*Fragment	// allocated and not yet committed
	ckslot	int		// the checkpoint record to write next
}

// body returns the addresses between which the fragments of the segment
// lie.
func (s *Segment) body() (start, end uint64) {
	start = s.offset + SGHeaderSize
	if s.offset == 0 {
		start = 3*CKSize
	}

	return start, s.offset + uint64(s.size)
}

// NewSegmentManager finds the end of the chain of fragments. A crash can
// leave a partly written fragment there; the next write replaces it.
func NewSegmentManager(dc *DiskCache, disk Disk) (*SegmentManager, error) {
	var err error

	sm := new(SegmentManager)
	sm.dc = dc
	sm.disk = disk

	// the segments are all of the size of the first
	sm.seg, err = readSegmentHeader(dc, 0)
	if err!=nil {
		return nil, err
	}

	// the newer checkpoint record; the next goes over the other
	var ck *checkpoint
	for slot := 0; slot < 2; slot++ {
		c, err := readCheckpoint(dc, slot)
		if err!=nil {
			return nil, err
		}

		if c!=nil && (ck==nil || c.number>ck.number) {
			ck = c
			sm.ckslot = 1 - slot
		}
	}

	if ck==nil {
		return nil, errors.New("no valid checkpoint record")
	}

	segsz := uint64(sm.seg.size)
	sm.number = ck.number
	sm.tip = ck.addr
	sm.roottab = ck.roottab
	for sm.tip != 0 {
		if sm.tip < sm.seg.offset || sm.tip >= sm.seg.offset+segsz {
			sm.seg, err = readSegmentHeader(dc, sm.tip - sm.tip%segsz)
			if err!=nil {
				return nil, err
			}
		}

		next, roottab, _, err := sm.seg.readFragment(dc, sm.tip, sm.number)
		if err!=nil {
			return nil, err
		}

		if next == sm.tip {
			// the end of the chain
			break
		}

		sm.number++
		sm.tip = next
		sm.roottab = roottab
	}

	return sm, nil
}

// segmentSize returns the size of the disk's segments, which are all of
// one size.
func (sm *SegmentManager) segmentSize() uint32 {
	sm.Lock()
	defer sm.Unlock()
	return sm.seg.size
}

// rootTable returns the ID of the root table as of the last fragment.
func (sm *SegmentManager) rootTable() uint64 {
	sm.Lock()
	defer sm.Unlock()
	return sm.roottab
}

// checkVersion checks the version of the disk format in a segment header,
// of which p is the part from the version on.
func checkVersion(p []byte) error {
	if v, _ := gint32(p); v != FormatVersion {
		return errors.New(fmt.Sprintf("disk format version %d, expected %d", v, FormatVersion))
	}

	return nil
}

func FormatSegment(disk Disk, offset uint64, size uint32, prev, next uint64) error {
	b := make([]byte, SGHeaderSize)

//	debug("FormatSegment offset %v size %v prev %v next %v\n", offset, size, prev, next)
	p := pint32(SGHMagic, b)
	p = pint32(size, p)
	p = pint64(prev, p)
	p = pint64(next, p)
	p = pint32(FormatVersion, p)
	_ = pint32(0, p)	// reserved

	_, err := disk.WriteAt(b, int64(offset))
	return err
}

func FormatDisk(disk Disk, disksz uint64, segsz uint32) error {
	var prev, offset uint64

	// The first segment holds the checkpoint records and must have room
	// for a fragment after them.
	if segsz%FGAlign != 0 || segsz < 3*CKSize + FGHeaderSize {
		return errors.New(fmt.Sprintf("invalid segment size %d", segsz))
	}

	segnum := 0
	for prev, offset = ^uint64(0), 0; offset < disksz; offset += uint64(segsz) {
		next := offset + uint64(segsz)
		if next >= disksz {
			next = ^uint64(0)
		}

		err := FormatSegment(disk, offset, segsz, prev, next)
		if err!=nil {
			return err
		}

		prev = offset
		segnum++
	}

	// The chain starts at the head of the first segment, with fragment 1.
	// The second checkpoint record is left invalid.
	err := writeCheckpoint(disk, 0, &checkpoint{1, 3*CKSize, IDNull})
	if err!=nil {
		return err
	}

//	debug("Formatted %d segments\n", segnum)
	return disk.Sync()
}

func readSegmentHeader(dc *DiskCache, offset uint64) (*Segment, error) {
	b, err := dc.ReadAll(offset, SGHeaderSize)
	if err!=nil {
		return nil, err
	}

	s := new(Segment)
	s.offset = offset
	m, p := gint32(b)
	if m!=SGHMagic {
		return nil, errors.New(fmt.Sprintf("not a segment: header %x expected %x", m, SGHMagic))
	}

	s.size, p = gint32(p)
	s.prev, p = gint64(p)
	s.next, p = gint64(p)
	if err := checkVersion(p); err != nil {
		return nil, err
	}

	if s.size%FGAlign != 0 || s.size < 3*CKSize + FGHeaderSize {
		return nil, errors.New(fmt.Sprintf("invalid segment size %d at offset %d", s.size, offset))
	}

	return s, nil
}

func checkpointChecksum(rec []byte) uint32 {
	return crc32.Update(0, crcTable, rec[8:ckRecordSize])
}

// writeCheckpoint writes ck as the checkpoint record in the given place.
func writeCheckpoint(disk Disk, slot int, ck *checkpoint) error {
	b := make([]byte, CKSize)
	p := pint32(CKMagic, b)
	p = pint32(0, p)
	p = pint64(ck.number, p)
	p = pint64(ck.addr, p)
	_ = pint64(ck.roottab, p)
	pint32(checkpointChecksum(b), b[4:])
	_, err := disk.WriteAt(b, int64(slot+1)*CKSize)
	return err
}

// readCheckpoint returns the checkpoint record in the given place, or nil
// if the place holds no valid record.
func readCheckpoint(dc *DiskCache, slot int) (*checkpoint, error) {
	b, err := dc.ReadAll(uint64(slot+1)*CKSize, ckRecordSize)
	if err!=nil {
		return nil, err
	}

	m, p := gint32(b)
	csum, p := gint32(p)
	if m!=CKMagic || csum!=checkpointChecksum(b) {
		return nil, nil
	}

	ck := new(checkpoint)
	ck.number, p = gint64(p)
	ck.addr, p = gint64(p)
	ck.roottab, _ = gint64(p)
	return ck, nil
}

// checkpoint writes a checkpoint record for the present end of the chain
// and makes it durable.
// called with sm locked
func (sm *SegmentManager) checkpoint() error {
	err := writeCheckpoint(sm.disk, sm.ckslot, &checkpoint{sm.number, sm.tip, sm.roottab})
	sm.dc.Discard(uint64(sm.ckslot+1)*CKSize, uint64(sm.ckslot+2)*CKSize)
	if err==nil {
		err = sm.disk.Sync()
	}

	if err==nil {
		sm.ckslot = 1 - sm.ckslot
	}

	return err
}

// Checkpoint records the end of the chain, so that the next mount has no
// fragments to read.
func (sm *SegmentManager) Checkpoint() error {
	sm.Lock()
	defer sm.Unlock()
	return sm.checkpoint()
}

// The checksum of a fragment, computed as if its checksum field were zero.
// raw is not modified: it may belong to the disk cache.
func fragmentChecksum(raw []byte) uint32 {
	var zero [4]byte

	c := crc32.Update(0, crcTable, raw[0:FGHeaderSize-4])
	c = crc32.Update(c, crcTable, zero[0:])
	return crc32.Update(c, crcTable, raw[FGHeaderSize:])
}

// readFragment reads the fragment with the given number at addr, in the
// segment s. It returns the address of the next fragment, the ID of the
// root table, and the fragment's data. If addr does not hold that
// fragment whole, readFragment returns addr as the next address: the
// chain ends there.
func (s *Segment) readFragment(dc *DiskCache, addr, number uint64) (next, roottab uint64, data []byte, err error) {
	start, end := s.body()
	if addr < start || addr+FGHeaderSize > end {
		return addr, 0, nil, nil
	}

	b, err := dc.ReadAll(addr, FGHeaderSize)
	if err!=nil {
		return 0, 0, nil, err
	}

	m, p := gint32(b)
	sz, p := gint32(p)
	n, _ := gint64(p)
	if m!=FGMagic || n!=number || sz < FGHeaderSize || sz%FGAlign != 0 || uint64(sz) > end-addr {
		return addr, 0, nil, nil
	}

	b, err = dc.ReadAll(addr, sz)
	if err!=nil {
		return 0, 0, nil, err
	}

	csum, _ := gint32(b[FGHeaderSize-4:])
	if csum != fragmentChecksum(b) {
		return addr, 0, nil, nil
	}

	next, p = gint64(b[16:])
	roottab, _ = gint64(p)

	// A whole fragment names the place after it in its segment, the
	// head of the next segment, or no place.
	if next != 0 && next != addr+uint64(sz) && (s.next == ^uint64(0) || next != s.next+SGHeaderSize) {
		return 0, 0, nil, errors.New(fmt.Sprintf("the fragment at offset %d names %d as the next", addr, next))
	}

	return next, roottab, b[FGHeaderSize:], nil
}

// The size of a fragment that holds datasz bytes of data.
func fragmentSize(datasz uint32) uint32 {
	sz := datasz + FGHeaderSize
	return sz + (FGAlign - sz%FGAlign)%FGAlign
}

// after returns the address of the fragment that follows one that ends at
// end in the segment s: end itself if the segment has room there for a
// fragment header, otherwise the head of the next segment, or 0 if there
// is none.
func (s *Segment) after(end uint64) uint64 {
	if _, bend := s.body(); bend-end >= FGHeaderSize {
		return end
	}

	if s.next == ^uint64(0) {
		return 0
	}

	return s.next + SGHeaderSize
}

// AllocFragment gives the place of the next fragment, with room for at
// least minsz bytes of data and at most datasz.
func (sm *SegmentManager) AllocFragment(minsz, datasz uint32) (*Fragment, error) {
//	debug("SegmentManager.AllocFragment minsz %d datasz %d\n", minsz, datasz)
	// add the space for the header and the padding
	minsz = fragmentSize(minsz)
	datasz = fragmentSize(datasz)
	frag := new(Fragment)

	sm.Lock()
	defer sm.Unlock()
	if sm.frag!=nil {
		return nil, errors.New("trying to allocate segment before the previous one is committed")
	}

	if sm.tip == 0 {
		debug("** storage full\n")
		return nil, ErrFull
	}

	_, end := sm.seg.body()
	if end-sm.tip < uint64(minsz) {
		// The fragment must go to the next segment, and the chain must
		// lead there: an empty fragment here says so.
		if sm.seg.next == ^uint64(0) {
			// Leave the chain as it is, so the disk can be opened again.
			debug("** storage full\n")
			return nil, ErrFull
		}

		link := make([]byte, FGHeaderSize)
		err := sm.writeFragment(link, sm.seg.next + SGHeaderSize, sm.roottab)
		if err!=nil {
			return nil, err
		}

		_, end = sm.seg.body()
		if end-sm.tip < uint64(minsz) {
			return nil, errors.New(fmt.Sprintf("a fragment of %d bytes does not fit in a segment", minsz))
		}
	}

	if uint64(datasz) > end-sm.tip {
		datasz = uint32(end - sm.tip)
	}

	sm.frag = frag
	frag.offset = sm.tip
	frag.DataOffset = sm.tip + FGHeaderSize
	frag.size = datasz
	frag.raw = make([]byte, datasz)
	frag.Data = frag.raw[FGHeaderSize:]
//	debug("SegmentManager.AllocFragment datasz %d len(Data) %d\n", datasz, len(frag.Data))
	return frag, nil
}

// writeFragment writes raw, a fragment but for its header, at the end of
// the chain and makes it durable. The fragment names next as the address
// of the one after it. If that is in another segment, writeFragment goes
// on to that segment and records the new place in a checkpoint.
// called with sm locked
func (sm *SegmentManager) writeFragment(raw []byte, next, roottab uint64) error {
	p := pint32(FGMagic, raw)
	p = pint32(uint32(len(raw)), p)
	p = pint64(sm.number, p)
	p = pint64(next, p)
	p = pint64(roottab, p)
	p = pint32(0, p)
	_ = pint32(0, p)
	pint32(fragmentChecksum(raw), raw[FGHeaderSize-4:])

	debug("WriteAt %d count %d\n", sm.tip, len(raw))
	_, err := sm.disk.WriteAt(raw, int64(sm.tip))
	sm.dc.Discard(sm.tip, sm.tip+uint64(len(raw)))
	if err==nil {
		err = sm.disk.Sync()
	}

	if err!=nil {
		return err
	}

	sm.number++
	sm.tip = next
	sm.roottab = roottab
	if next == 0 || next < sm.seg.offset+uint64(sm.seg.size) {
		return nil
	}

	// The fragment is durable and leads to the next segment. A crash
	// before the checkpoint is durable only makes the next mount follow
	// the chain from the last checkpoint.
	s, err := readSegmentHeader(sm.dc, sm.seg.next)
	if err!=nil {
		return err
	}

	sm.seg = s
	return sm.checkpoint()
}

// CommitFragment writes the first datasz bytes of the fragment's data,
// with the ID of the root table as of the commit, and makes them durable.
func (sm *SegmentManager) CommitFragment(frag *Fragment, datasz uint32, roottab uint64) error {
	datasz = fragmentSize(datasz)
	if datasz > frag.size {
		return errors.New(fmt.Sprintf("data size exceeds initial allocation allocated %d requested %d", frag.size, datasz))
	}

//	debug("SegmentManager.CommitFragment: %v\n", frag.raw[0:datasz])
	sm.Lock()
	defer sm.Unlock()
	sm.frag = nil
	return sm.writeFragment(frag.raw[0:datasz], sm.seg.after(frag.offset+uint64(datasz)), roottab)
}
