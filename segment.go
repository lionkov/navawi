package navawi

import (
	"errors"
	"fmt"
	"hash/crc32"
	"sync"
	"syscall"
)

var ErrFull = errors.New("storage full")

var crcTable = crc32.MakeTable(crc32.Castagnoli)

const (
	SGHMagic	= 0x48d2a89d
	SGTMagic	= 0x59c1b98c

	SGHeaderSize	= 32

	// The version of the disk format, which every segment header holds.
	// A disk of another version is refused.
	FormatVersion	= 1
	SGTrailerSize	= 8
	SGSealed	= 0xd60e5e36
	SGUnsealed	= 0x0cd81675
	SGActive	= 0x2f858a21
	FGMagic 	= 0x5f3329ab
	FGHeaderSize	= 16

	// Fragments start and end on a multiple of FGAlign bytes from the
	// start of the segment. The trailer that follows the last fragment
	// then either is the trailer at the end of the segment or lies
	// wholly before it; it never overlaps it.
	FGAlign		= SGTrailerSize
)

type Segment struct {
	// Header
	// magic	uint32
	size		uint32
	prev		uint64		// address of the previous segment on disk
	next		uint64		// address of the next segment on disk
	// version	uint32		// FormatVersion
	// reserved	uint32

	// Trailer
	// magic	uint32		// SGSealed or SGUnsealed
	// reserved	uint32

	offset		uint64
	frag		*Fragment	// uncommitted fragment
	nextfrag	uint64		// offset of the next fragment
}

type Fragment struct {
	// magic	uint32
	size		uint32		// includes the header and the padding to FGAlign
	flags		uint32
	// checksum	uint32		// CRC-32C of the fragment, computed with this field zero

	offset		uint64
	DataOffset	uint64
	raw		[]byte		// the whole fragment, including header and trailer
	Data		[]byte		// data part of the fragment
}

type SegmentManager struct {
	sync.Mutex
	dc	*DiskCache	// for reading
	disk	Disk		// for writing
	seg	*Segment	// currently active segment
}

// NewSegmentManager finds the active segment and the end of the log in
// it. A crash can leave a partly written fragment at the end of the log;
// the log ends before it, and the next write replaces it.
func NewSegmentManager(dc *DiskCache, disk Disk) (*SegmentManager, error) {
	sm := new(SegmentManager)
	sm.dc = dc
	sm.disk = disk

	offset, err := FindActiveSegment(dc)
	if err!=nil {
		return nil, err
	}

	s, err := readSegmentHeader(dc, offset)
	if err!=nil {
		return nil, err
	}

	_, err = s.scan(dc, nil)
	if err!=nil {
		return nil, err
	}

	sm.seg = s
	return sm, nil
}

// segmentSize returns the size of the disk's segments, which are all of
// one size.
func (sm *SegmentManager) segmentSize() uint32 {
	sm.Lock()
	defer sm.Unlock()
	return sm.seg.size
}

func (sm *SegmentManager) writeTrailer(offset uint64, magic uint32) error {
	var tr [SGTrailerSize]byte

	p := pint32(magic, tr[0:])
	_ = pint32(0, p)	// reserved
	_, err := sm.disk.WriteAt(tr[0:], int64(offset))
	sm.dc.Discard(offset, offset+SGTrailerSize)
	return err
}

func FindActiveSegment(dc *DiskCache) (offset uint64, err error) {
	offset = 0
	for {
		var hdr, tr, p []byte
		var hmagic, tmagic, size uint32
		var next uint64

		// header
//		debug("FindActiveSegment offset %v\n", offset)
		hdr, err = dc.ReadAll(offset, SGHeaderSize)
		if err != nil {
			return 0, err
		}

		hmagic, p = gint32(hdr)
		if hmagic != SGHMagic {
			return 0, errors.New(fmt.Sprintf("not a segment: header %x expected %x", hmagic, SGHMagic))
		}

		size, p = gint32(p)
		_, p = gint64(p)
		next, p = gint64(p)

//		debug("FindActiveSegment offset %v size %v next %v ^0 %v\n", offset, size, next, ^uint64(0))
		// trailer
		tr, err = dc.ReadAll(offset+uint64(size) - SGTrailerSize, SGTrailerSize)
		if err != nil {
			return 0, err
		}

//		debug("FindActiveSegment offset %x data %v\n", offset+uint64(size) - SGTrailerSize, tr)
		// A segment is sealed only if its trailer says so. A crash
		// while the seal was written can leave anything else here;
		// the segment is then still active.
		tmagic, p = gint32(tr)
		if tmagic!=SGSealed {
			break
		}

		offset = next
		if offset == ^uint64(0) {
			return 0, errors.New("no active segment")
		}
	}

//	debug("active segment: %v\n", offset)
	return offset, nil		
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
	b := make([]byte, SGHeaderSize + SGTrailerSize)

	// segment header
//	debug("FormatSegment offset %v size %v prev %v next %v\n", offset, size, prev, next)
	p := pint32(SGHMagic, b)
	p = pint32(size, p)
	p = pint64(prev, p)
	p = pint64(next, p)
	p = pint32(FormatVersion, p)
	p = pint32(0, p)	// reserved

	// segment trailer
	p = pint32(SGUnsealed, p)
	_ = pint32(0, p)	// reserved

	_, err := disk.WriteAt(b, int64(offset))
	if err!=nil {
		return err
	}

	// write segment trailer at the end of the segment too
	_, err = disk.WriteAt(b[SGHeaderSize:], int64(offset+uint64(size)-SGTrailerSize))
	return err
}

func FormatDisk(disk Disk, disksz uint64, segsz uint32) error {
	var prev, offset uint64

	if segsz%FGAlign != 0 || segsz < SGHeaderSize + SGTrailerSize {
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

	if s.size%FGAlign != 0 || s.size < SGHeaderSize + SGTrailerSize {
		return nil, errors.New(fmt.Sprintf("invalid segment size %d at offset %d", s.size, offset))
	}

	s.nextfrag = offset + SGHeaderSize
	return s, nil
}

// ReadSegment reads the segment at offset and finds the end of its log.
func ReadSegment(dc *DiskCache, offset uint64) (*Segment, error) {
	s, err := readSegmentHeader(dc, offset)
	if err!=nil {
		return nil, err
	}

	_, err = s.scan(dc, nil)
	if err!=nil {
		return nil, err
	}

	return s, nil
}

// The checksum of a fragment, computed as if its checksum field were zero.
// raw is not modified: it may belong to the disk cache.
func fragmentChecksum(raw []byte) uint32 {
	var zero [4]byte

	c := crc32.Update(0, crcTable, raw[0:12])
	c = crc32.Update(c, crcTable, zero[0:])
	return crc32.Update(c, crcTable, raw[FGHeaderSize:])
}

// scan walks the fragments of the segment in log order and sets s.nextfrag
// to the end of the log. If f is not nil, scan calls it with the disk
// offset and the content of each fragment's data.
//
// The log ends at the first position that doesn't hold a fragment with a
// valid checksum. clean reports whether that position holds a segment
// trailer, as it does unless a write was interrupted or the segment is
// damaged.
func (s *Segment) scan(dc *DiskCache, f func(offset uint64, data []byte) error) (clean bool, err error) {
	var b []byte

	pos := s.offset + SGHeaderSize
	end := s.offset + uint64(s.size) - SGTrailerSize
	for {
		b, err = dc.ReadAll(pos, 4)
		if err!=nil {
			return false, err
		}

		m, _ := gint32(b)
		if m==SGSealed || m==SGUnsealed {
			clean = true
			break
		}

		if m!=FGMagic || pos+FGHeaderSize > end {
			break
		}

		b, err = dc.ReadAll(pos, FGHeaderSize)
		if err!=nil {
			return false, err
		}

		sz, _ := gint32(b[4:])
		if sz <= FGHeaderSize || sz%FGAlign != 0 || uint64(sz) > end-pos {
			break
		}

		b, err = dc.ReadAll(pos, sz)
		if err!=nil {
			return false, err
		}

		csum, _ := gint32(b[12:])
		if csum != fragmentChecksum(b) {
			break
		}

		if f!=nil {
			err = f(pos+FGHeaderSize, b[FGHeaderSize:])
			if err!=nil {
				return false, err
			}
		}

		pos += uint64(sz)
	}

	s.nextfrag = pos
	return clean, nil
}

// The size of a fragment that holds datasz bytes of data.
func fragmentSize(datasz uint32) uint32 {
	sz := datasz + FGHeaderSize
	return sz + (FGAlign - sz%FGAlign)%FGAlign
}

func (s *Segment) freeSpace() uint32 {
	return s.size - uint32(s.nextfrag - s.offset) - SGTrailerSize
}

func (s *Segment) isFull() bool {
	return s.freeSpace() == 0
}

func (sm *SegmentManager) AllocFragment(minsz, datasz uint32) (*Fragment, error) {
//	debug("SegmentManager.AllocFragment minsz %d datasz %d\n", minsz, datasz)
	// add the space for the header and the padding
	minsz = fragmentSize(minsz)
	datasz = fragmentSize(datasz)
	frag := new(Fragment)

	sm.Lock()
again:
	s := sm.seg
	if s.frag!=nil {
		sm.Unlock()
		return nil, errors.New("trying to allocate segment before the previous one is committed")
	}

	free := s.freeSpace()
	if free < minsz {
		err := sm.nextSegment()
		if err!=nil {
			sm.Unlock()
			return nil, err
		}

		goto again
	}

	if datasz > free {
		datasz = free
	}

	offset := s.nextfrag
	s.frag = frag
	sm.Unlock()

	frag.offset = offset
	frag.DataOffset = offset + FGHeaderSize
	frag.size = datasz
	frag.raw = make([]byte, datasz + SGTrailerSize)
	frag.Data = frag.raw[FGHeaderSize:datasz]
//	debug("SegmentManager.AllocFragment datasz %d len(Data) %d\n", datasz, len(frag.Data))
	return frag, nil
}

// called with sm locked
func (sm *SegmentManager) nextSegment() error {
	s := sm.seg
	if s.next == ^uint64(0) {
		// Leave the last segment active, so the disk can be opened again.
		debug("** storage full\n")
		return ErrFull
	}

	// The trailer at the end of the segment is what seals it. The one
	// after the last fragment must be durable first, so that the log of
	// a sealed segment always ends in a valid trailer, even if what a
	// crash left after the last fragment was not one.
	end := s.offset + uint64(s.size - SGTrailerSize)
	err := sm.writeTrailer(s.nextfrag, SGSealed)
	if err==nil && s.nextfrag != end {
		err = sm.disk.Sync()
		if err==nil {
			err = sm.writeTrailer(end, SGSealed)
		}
	}

	// The seal must be durable before anything is written to the next
	// segment. Otherwise a crash could keep a fragment there and lose
	// the seal; the log would resume in this segment and later run into
	// that stale fragment.
	if err==nil {
		err = sm.disk.Sync()
	}

	if err!=nil {
		return err
	}

	sm.seg, err = ReadSegment(sm.dc, s.next)
	if err!=nil {
		sm.seg = s
	}

	return err
}

func (sm *SegmentManager) CommitFragment(frag *Fragment, datasz uint32) error {
	var err error

	datasz = fragmentSize(datasz)
	if datasz > frag.size {
		return errors.New(fmt.Sprintf("data size exceeds initial allocation allocated %d requested %d", frag.size, datasz))
	}

//	debug("SegmentManager.CommitFragment: %v\n", frag.raw[0:datasz])
	frag.size = datasz
	frag.raw = frag.raw[0:datasz+SGTrailerSize]

	// write the header
	p := pint32(FGMagic, frag.raw)
	p = pint32(frag.size, p)
	p = pint32(0, p)
	_ = pint32(0, p)
	_ = pint32(fragmentChecksum(frag.raw[0:frag.size]), p)

	// write the trailer
	p = pint32(SGUnsealed, frag.raw[frag.size:])
	_ = pint32(0, p)

	debug("WriteAt %d count %d\n", frag.offset, len(frag.raw))
	_, err = sm.disk.WriteAt(frag.raw, int64(frag.offset))
	sm.dc.Discard(frag.offset, frag.offset+uint64(len(frag.raw)))
	if err==nil {
		err = sm.disk.Sync()
	}

	sm.Lock()
	sm.seg.nextfrag = frag.offset + uint64(frag.size)
	sm.seg.frag = nil
	sm.Unlock()
	return err
}

func fragmentFindBlock(btype uint16, buf []byte, offset uint64) (root uint64, err error) {
	for len(buf) >= BTHeaderSize {
		m, _ := gint32(buf)
		if m!=BTMagic {
			err = errors.New(fmt.Sprintf("invalid block magic at offset %d expected %x got %x", offset, BTMagic, m))
			return
		}

		sz, p := gint16(buf[4:])
		bt, _ := gint16(p)
		debug("fragmentFindBlock: offset %d sz %d type %x looking for %x\n", offset, sz, bt, btype)
		space := blockSpace(sz)
		if uint32(len(buf)) < space {
			err = errors.New(fmt.Sprintf("the block at offset %d runs past its fragment", offset))
			return
		}

		if bt==btype {
			root = blockID(offset, bt)
		}

		buf = buf[space:]
		offset += uint64(space)
		debug("fragmentFindBlock: remaining %d\n", len(buf))
	}

//	debug("block root %d\n", root)
	return
}

// FindBlock returns the ID of the last committed block of the specified
// type, or syscall.ENOENT if there is none.
func (sm *SegmentManager) FindBlock(btype uint16) (root uint64, err error) {
	find := func(offset uint64, data []byte) error {
		r, err := fragmentFindBlock(btype, data, offset)
		if r!=0 {
			root = r
		}

		return err
	}

	// Scan a copy of the active segment: a commit may be changing the
	// original. The scan can meet a fragment that is still being
	// written; it ends there, and no committed block is missed.
	sm.Lock()
	s := *sm.seg
	sm.Unlock()
	_, err = s.scan(sm.dc, find)
	for err==nil && root==0 {
		var ps *Segment
		var clean bool

		if s.prev == ^uint64(0) {
			return 0, syscall.ENOENT
		}

		ps, err = readSegmentHeader(sm.dc, s.prev)
		if err!=nil {
			break
		}

		s = *ps
		clean, err = s.scan(sm.dc, find)
		if err==nil && !clean {
			err = errors.New(fmt.Sprintf("corrupted fragment at offset %d", s.nextfrag))
		}
	}

	if err!=nil {
		debug("SegmentManager.FindBlock err %s\n", err)
		return 0, err
	}

	return root, nil
}
