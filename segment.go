package navawi

import (
	"errors"
	"fmt"
	"hash/crc32"
	"sort"
	"sync"
)

// ErrFull is the error of a write or a commit that finds no room on the
// disk. It changes nothing, and the store goes on working.
//
// Write returns it for a write that makes its file longer, if the room
// in the free blocks would fall below the reserve; and for any write, if
// the free blocks are not sure to have room for its blocks with the
// blocks that are not yet committed (SegmentManager.freeBytes). Before it
// does, the store commits, and runs a pass of the collector if one may
// find room.
//
// Sync returns it if the commit finds no free block, which what Write
// lets in does not bring about. The blocks stay uncommitted, in memory,
// until room appears or their roots are let go.
var ErrFull = errors.New("storage full")

var crcTable = crc32.MakeTable(crc32.Castagnoli)

// The disk is a row of segments of one size. The space of a segment after
// its header, its body, holds blocks, in the fragments that commits wrote,
// and free space.
//
// Free space is a list in each segment. The segment header holds the
// offset of the first free block of the segment, and each free block
// begins with a header that holds its length and the offset of the next,
// in the order of their addresses. The allocator takes a segment's whole
// list: it empties the list on the disk, makes that durable, and only
// then writes into the free blocks, which it holds in memory. What it has
// not used when the store is closed goes back on the lists. The sweep of
// the garbage collector puts on a segment's list the space that no live
// block covers.
//
// The free blocks are of two kinds. A large one holds a fragment with the
// largest block that the store writes, and the header of the next
// fragment: any block fits it, and the store promises room only in
// those (freeBytes). A small one holds some blocks and not others. The
// record of a list counts its large blocks alone.
//
// A commit writes its blocks as a fragment, at the start of what is left
// of a free block, and goes on there for as long as the next block fits.
// For a block that does not, it takes the nearest free block held that
// holds the block and the header of a fragment, a small one before a
// large (fit). What was left of the other, if it is large enough to use,
// stays among the free blocks held (keep); less than that is lost until
// the collector sweeps its segment. The fragments form a chain: each has
// a number, one more than the last, and names the address where the next
// will be written. A checkpoint record says where the chain starts: it
// holds the number and the address of a fragment, and every fragment
// before that one is on the disk. Mount follows the chain from the newer
// of the two checkpoint records to its end, which is the first address
// that does not hold the fragment with the next number.
//
// A fragment also holds the ID of the root table as of its commit, so that
// the end of the chain gives the roots that the store has.
const (
	SGHMagic	= 0x48d2a89d
	SGHeaderSize	= 48

	// The record of the free list in a segment header, which is written
	// by itself.
	sgListAt	= 32
	sgListSize	= 16

	// The version of the disk format, which every segment header holds.
	// A disk of another version is refused.
	FormatVersion	= 4

	FGMagic 	= 0x5f3329ab
	FGHeaderSize	= 40

	// Fragments and free blocks start and end on a multiple of FGAlign
	// bytes.
	FGAlign		= 8

	FBMagic		= 0x6b1d3f52
	FBHeaderSize	= 16

	// The smallest free block that is listed and used, unless the
	// largest block of the store makes a large free block smaller than
	// this: the fragment of a block of 4,096 bytes. A gap below it is
	// left for the collector to find again when its neighbours die.
	minFree		= FGHeaderSize + 4096 + BTHeaderSize

	// The most free blocks that the allocator holds beside those of the
	// segment that it took last: a megabyte of memory. Past it, it lets
	// go of the segments that it took first.
	maxHeld		= 1 << 16

	// The two checkpoint records lie in the first segment, each at the
	// start of CKSize bytes of its own, so that the write of one cannot
	// tear the other. The first segment's body starts after them.
	CKMagic		= 0x1c3e85b7
	CKSize		= 4096
	ckRecordSize	= 32
)

// Segment header
//	magic		uint32
//	size		uint32
//	prev		uint64		// address of the previous segment on disk
//	next		uint64		// address of the next segment on disk
//	version		uint32		// FormatVersion
//	reserved	uint32
// and the record of the free list:
//	first		uint32		// offset in the segment of the first free block, 0 if there is none
//	free		uint32		// bytes in the large free blocks of the list
//	count		uint32		// the large free blocks of the list
//	checksum	uint32		// CRC-32C of the segment's address and the record
// A record whose checksum fails is an empty list. The list may hold small
// free blocks as well, which the record does not count. What is large
// depends on the largest block of the store that wrote the list; a store
// with another reads the record as it is, and promises no more room for
// it than the list has.
type Segment struct {
	size		uint32
	prev		uint64
	next		uint64

	offset		uint64
}

// Free block header, at the start of each free block of a list
//	magic		uint32
//	length		uint32		// of the free block, with this header
//	next		uint32		// offset in the segment of the next free block, 0 if there is none
//	checksum	uint32		// CRC-32C of the header's address and the header
//
// The address is part of the checksum so that bytes which are a free
// block header elsewhere, in a file that holds a copy of a disk, are
// none here.

// An extent is a run of bytes on the disk.
type extent struct {
	start, end	uint64
}

// Fragment header
//	magic		uint32
//	size		uint32		// includes the header and the padding to FGAlign
//	number		uint64
//	next		uint64		// address of the next fragment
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
//	addr		uint64		// address where that fragment is or will be
//	roottab		uint64		// ID of the root table before that fragment
type checkpoint struct {
	number		uint64
	addr		uint64
	roottab		uint64
}

// The free blocks of a segment that the allocator holds, in the order of
// their addresses.
type heldSegment struct {
	seg	uint64
	blocks	[]extent
}

type SegmentManager struct {
	sync.Mutex
	dc	*DiskCache	// for reading
	disk	Disk		// for writing
	segsz	uint64		// size of each segment
	mingap	uint32		// the smallest large free block: it holds a fragment with the largest block, and the header of the next fragment
	floor	uint32		// the smallest free block that is used or listed; no larger than mingap

	tip	uint64		// address of the next fragment
	number	uint64		// number of the next fragment
	roottab	uint64		// ID of the root table as of the last fragment
	frag	*Fragment	// allocated and not yet committed
	ck	checkpoint	// the newest checkpoint record on the disk
	ckslot	int		// the checkpoint record to write next

	// The free block that the chain ends in runs from tip to tipend,
	// once the allocator has looked for it (attached). It has room for
	// the header of a fragment, or the chain could not go on from it;
	// tipend is tip if the allocator found no free block there, and the
	// room is then on the disk all the same. tipsmall tells that the
	// free block was a small one when the chain came to it.
	tipend	uint64
	attached bool
	tipsmall bool

	// The other free blocks that the allocator holds, by their
	// segments, in the order in which it took those; a segment of
	// which it held nothing when it kept what the chain left there
	// comes after them. And the most that it holds beside the blocks
	// of the segment that it took last.
	held	[]heldSegment
	maxheld	int

	// For each segment, by its number: the bytes in the large free
	// blocks on its list on the disk, and the number of those. nil
	// until the allocator or the collector needs it. small is the
	// bytes in the small free blocks of the list, as far as they are
	// known: a list read from the disk does not tell.
	listed	[]uint32
	nlisted	[]uint32
	small	[]uint32

	// The segments, by their numbers, that the allocator has taken since
	// the last pass of the collector began, or holds blocks of. A block
	// written after the pass's mark began lies in one of them.
	busy	map[uint64]bool

	// The segments whose lists the collector is writing.
	sweeping map[uint64]bool

	// For the counters, since the store was opened: the fragments
	// written, their bytes, and the fragments that the next did not
	// follow on the disk; and the fragments with blocks that were
	// written into small free blocks, and their bytes.
	nfrag, nfragbytes, njumps uint64
	nfitted, nfittedbytes	uint64
}

// body returns the addresses between which the blocks and the free space
// of the segment at offset lie.
func (sm *SegmentManager) body(offset uint64) (start, end uint64) {
	return segmentBody(offset, sm.segsz)
}

func segmentBody(offset, segsz uint64) (start, end uint64) {
	start = offset + SGHeaderSize
	if offset == 0 {
		start = 3*CKSize
	}

	return start, offset + segsz
}

// NewSegmentManager finds the end of the chain of fragments. A crash can
// leave a partly written fragment there; the next write replaces it.
// mingap is the size of the smallest large free block, and floor the size
// of the smallest free block that the store uses, which is no larger.
func NewSegmentManager(dc *DiskCache, disk Disk, mingap, floor uint32) (*SegmentManager, error) {
	sm := new(SegmentManager)
	sm.dc = dc
	sm.disk = disk
	sm.mingap = mingap
	sm.floor = min(floor, mingap)
	sm.maxheld = maxHeld
	sm.busy = make(map[uint64]bool)
	sm.sweeping = make(map[uint64]bool)

	// the segments are all of the size of the first
	seg, err := readSegmentHeader(dc, 0)
	if err!=nil {
		return nil, err
	}

	sm.segsz = uint64(seg.size)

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

	sm.ck = *ck
	sm.number = ck.number
	sm.tip = ck.addr
	sm.roottab = ck.roottab
	for {
		if sm.tip < seg.offset || sm.tip >= seg.offset+sm.segsz {
			seg, err = readSegmentHeader(dc, sm.tip - sm.tip%sm.segsz)
			if err!=nil {
				return nil, err
			}
		}

		next, roottab, _, err := readFragment(dc, sm.segsz, sm.tip, sm.number)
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
	return uint32(sm.segsz)
}

// tipSegment returns the number of the segment in which the chain ends.
func (sm *SegmentManager) tipSegment() uint64 {
	sm.Lock()
	defer sm.Unlock()
	return sm.tip / sm.segsz
}

// freeBytes returns the bytes in the large free blocks, those on the lists
// and those that the allocator holds, with what is left of the free block
// that the chain ends in; and the room that they are sure to have for
// blocks. It returns false if the lists have not been read.
//
// The room is less than the bytes, because a commit cannot use all of a
// free block. It writes one fragment there, and goes on to another free
// block when the fragment does not hold the next block; in the last free
// block the fragment also leaves room for the header of the one to come.
// So the blocks that it puts in a large free block take all of it but the
// headers of two fragments and less than the space of the largest block:
// all but mingap bytes at the most. And a block is turned away from what
// is left of a free block only when that is less than mingap, so nothing
// counted here is left behind. Blocks whose space comes to no more than
// the bytes of the large free blocks, less mingap for each, therefore
// find room in them, whatever their sizes and whatever their order.
//
// The small free blocks are not counted. What a commit puts there is room
// that the large ones keep.
func (sm *SegmentManager) freeBytes() (free, room uint64, ok bool) {
	sm.Lock()
	defer sm.Unlock()
	if sm.listed==nil {
		return 0, 0, false
	}

	gap := uint64(sm.mingap)
	for seg, n := range sm.listed {
		free += uint64(n)
		if lost := uint64(sm.nlisted[seg]) * gap; uint64(n) > lost {
			room += uint64(n) - lost
		}
	}

	for _, h := range sm.held {
		for _, e := range h.blocks {
			if n := e.end - e.start; n >= gap {
				free += n
				room += n - gap
			}
		}
	}

	// A fragment that is being written has taken its place where the
	// chain ends.
	start := sm.tip
	if sm.frag!=nil {
		start = sm.frag.offset + uint64(sm.frag.size)
	}

	if n := sm.tipend - min(sm.tipend, start); n > 0 && !sm.tipsmall {
		free += n
		if n > gap {
			room += n - gap
		}
	}

	return free, room, true
}

// smallBytes returns the bytes in the small free blocks that the manager
// knows of: those on the lists that the collector or release wrote since
// the store was opened, those that the allocator holds, and what is left
// of a small one that the chain ends in. With the bytes that freeBytes
// counts they are all that is listed or held. Two kinds are not known: the
// small free blocks of a list read from the disk, whose record counts the
// large ones alone, and those that the allocator let go of, until the
// collector sweeps their segments.
func (sm *SegmentManager) smallBytes() uint64 {
	sm.Lock()
	defer sm.Unlock()
	small := uint64(0)
	for _, n := range sm.small {
		small += uint64(n)
	}

	gap := uint64(sm.mingap)
	for _, h := range sm.held {
		for _, e := range h.blocks {
			if n := e.end - e.start; n < gap {
				small += n
			}
		}
	}

	if sm.tipsmall {
		start := sm.tip
		if sm.frag!=nil {
			start = sm.frag.offset + uint64(sm.frag.size)
		}

		small += sm.tipend - min(sm.tipend, start)
	}

	return small
}

// bodyBytes returns the size of all the segments less their headers. The
// lists have been read.
func (sm *SegmentManager) bodyBytes() uint64 {
	sm.Lock()
	defer sm.Unlock()
	total := uint64(0)
	for seg := range sm.listed {
		start, end := sm.body(uint64(seg) * sm.segsz)
		total += end - start
	}

	return total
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

// The checksum of p, which lies on the disk at addr, and of addr.
func addrChecksum(addr uint64, p []byte) uint32 {
	var a [8]byte

	pint64(addr, a[0:])
	return crc32.Update(crc32.Update(0, crcTable, a[0:]), crcTable, p)
}

// listRecord returns the record of a free list for the header of the
// segment at offset: the list starts with the free block at first, an
// offset in the segment, and its large free blocks hold free bytes in
// count free blocks.
func listRecord(offset uint64, first, free, count uint32) []byte {
	rec := make([]byte, sgListSize)
	p := pint32(first, rec)
	p = pint32(free, p)
	p = pint32(count, p)
	pint32(addrChecksum(offset, rec[0:sgListSize-4]), p)
	return rec
}

// freeHeader returns the header of the free block e, which next follows
// on the list of the segment at offset. next is nil for the last.
func freeHeader(offset uint64, e extent, next *extent) []byte {
	hdr := make([]byte, FBHeaderSize)
	p := pint32(FBMagic, hdr)
	p = pint32(uint32(e.end - e.start), p)
	if next!=nil {
		p = pint32(uint32(next.start - offset), p)
	} else {
		p = pint32(0, p)
	}

	pint32(addrChecksum(e.start, hdr[0:FBHeaderSize-4]), p)
	return hdr
}

// FormatSegment writes the header of the segment at offset, and makes the
// segment's body one free block.
func FormatSegment(disk Disk, offset uint64, size uint32, prev, next uint64) error {
	b := make([]byte, SGHeaderSize)

//	debug("FormatSegment offset %v size %v prev %v next %v\n", offset, size, prev, next)
	p := pint32(SGHMagic, b)
	p = pint32(size, p)
	p = pint64(prev, p)
	p = pint64(next, p)
	p = pint32(FormatVersion, p)
	_ = pint32(0, p)	// reserved

	start, end := segmentBody(offset, uint64(size))
	copy(b[sgListAt:], listRecord(offset, uint32(start - offset), uint32(end - start), 1))
	_, err := disk.WriteAt(b, int64(offset))
	if err!=nil {
		return err
	}

	_, err = disk.WriteAt(freeHeader(offset, extent{start, end}, nil), int64(start))
	return err
}

// The size of the smallest segment: the first must hold the checkpoint
// records and have room for a fragment after them.
const minSegmentSize = 3*CKSize + FGHeaderSize + FBHeaderSize

// FormatDisk makes of the first disksz bytes of the disk as many segments
// of segsz bytes as lie whole in them; what is left over is not used.
func FormatDisk(disk Disk, disksz uint64, segsz uint32) error {
	var prev, offset uint64

	if segsz%FGAlign != 0 || segsz < minSegmentSize {
		return errors.New(fmt.Sprintf("invalid segment size %d", segsz))
	}

	if disksz < uint64(segsz) {
		return errors.New(fmt.Sprintf("a disk of %d bytes holds no segment of %d", disksz, segsz))
	}

	segnum := 0
	for prev, offset = ^uint64(0), 0; offset + uint64(segsz) <= disksz; offset += uint64(segsz) {
		next := offset + uint64(segsz)
		if next + uint64(segsz) > disksz {
			next = ^uint64(0)
		}

		err := FormatSegment(disk, offset, segsz, prev, next)
		if err!=nil {
			return err
		}

		prev = offset
		segnum++
	}

	// The chain starts at the head of the first segment's body, with
	// fragment 1. The second checkpoint record is left invalid.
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

	if s.size%FGAlign != 0 || s.size < minSegmentSize {
		return nil, errors.New(fmt.Sprintf("invalid segment size %d at offset %d", s.size, offset))
	}

	return s, nil
}

// readList returns the record of the free list in the header of the
// segment at offset: the offset in the segment of the first free block,
// the bytes in the large free blocks of the list, and the number of
// those. All are zero if the record is not whole.
func readList(dc *DiskCache, offset uint64) (first, free, count uint32, err error) {
	rec, err := dc.ReadAll(offset + sgListAt, sgListSize)
	if err!=nil {
		return 0, 0, 0, err
	}

	if csum, _ := gint32(rec[sgListSize-4:]); csum != addrChecksum(offset, rec[0:sgListSize-4]) {
		return 0, 0, 0, nil
	}

	first, p := gint32(rec)
	free, p = gint32(p)
	count, _ = gint32(p)
	return first, free, count, nil
}

// readFreeBlocks follows the free list of the segment at offset from the
// free block at first, and returns the free blocks. It stops at a header
// that is not whole or that does not continue the list in the order of
// addresses: what the list held from there on is lost to it.
func (sm *SegmentManager) readFreeBlocks(offset uint64, first uint32) ([]extent, error) {
	var blocks []extent

	pos, end := sm.body(offset)
	for first != 0 {
		addr := offset + uint64(first)
		if addr < pos || addr%FGAlign != 0 || addr+FBHeaderSize > end {
			break
		}

		hdr, err := sm.dc.ReadAll(addr, FBHeaderSize)
		if err!=nil {
			return nil, err
		}

		m, p := gint32(hdr)
		length, p := gint32(p)
		next, p := gint32(p)
		csum, _ := gint32(p)
		if m!=FBMagic || csum!=addrChecksum(addr, hdr[0:FBHeaderSize-4]) || length < FBHeaderSize || uint64(length) > end-addr {
			break
		}

		pos = addr + uint64(length)
		blocks = append(blocks, extent{addr, pos})
		first = next
	}

	return blocks, nil
}

// writeFreeBlocks writes the headers that make blocks, which lie in the
// segment at offset in the order of their addresses, a free list. The
// list is not in use until the segment's record names its first block.
func (sm *SegmentManager) writeFreeBlocks(offset uint64, blocks []extent) error {
	for i, e := range blocks {
		var next *extent

		if i+1 < len(blocks) {
			next = &blocks[i+1]
		}

		_, err := sm.disk.WriteAt(freeHeader(offset, e, next), int64(e.start))
		sm.dc.Discard(e.start, e.start+FBHeaderSize)
		if err!=nil {
			return err
		}
	}

	return nil
}

// sizes returns the bytes in the large free blocks among blocks and the
// number of those, and the bytes in the small ones.
func (sm *SegmentManager) sizes(blocks []extent) (free, count, small uint32) {
	for _, e := range blocks {
		if n := uint32(e.end - e.start); n >= sm.mingap {
			free += n
			count++
		} else {
			small += n
		}
	}

	return free, count, small
}

// writeList writes the record of the free list of the segment at offset:
// the list is blocks, whose headers are on the disk and durable.
func (sm *SegmentManager) writeList(offset uint64, blocks []extent) error {
	first := uint32(0)
	if len(blocks) > 0 {
		first = uint32(blocks[0].start - offset)
	}

	free, count, _ := sm.sizes(blocks)
	_, err := sm.disk.WriteAt(listRecord(offset, first, free, count), int64(offset + sgListAt))
	sm.dc.Discard(offset + sgListAt, offset + SGHeaderSize)
	return err
}

// load reads the record of the free list of every segment.
// called with sm locked
func (sm *SegmentManager) load() error {
	if sm.listed!=nil {
		return nil
	}

	var listed, nlisted []uint32
	for offset := uint64(0); offset != ^uint64(0); {
		s, err := readSegmentHeader(sm.dc, offset)
		if err!=nil {
			return err
		}

		if uint64(s.size) != sm.segsz {
			return errors.New(fmt.Sprintf("segment of %d bytes at offset %d", s.size, offset))
		}

		_, free, count, err := readList(sm.dc, offset)
		if err!=nil {
			return err
		}

		listed = append(listed, free)
		nlisted = append(nlisted, count)
		offset = s.next
	}

	sm.listed = listed
	sm.nlisted = nlisted
	sm.small = make([]uint32, len(listed))
	return nil
}

// take takes the free list of the segment with the number seg: it empties
// the list on the disk, makes that durable, and returns the free blocks
// that are large enough to use, in the order of their addresses. The
// others are lost to the list until the collector sweeps the segment.
// called with sm locked
func (sm *SegmentManager) take(seg uint64) ([]extent, error) {
	offset := seg * sm.segsz
	first, _, _, err := readList(sm.dc, offset)
	if err!=nil {
		return nil, err
	}

	// A crash must not find on the list a block that holds new data.
	err = sm.writeList(offset, nil)
	if err==nil {
		err = sm.disk.Sync()
	}

	if err!=nil {
		return nil, err
	}

	sm.listed[seg] = 0
	sm.nlisted[seg] = 0
	sm.small[seg] = 0
	sm.busy[seg] = true
	blocks, err := sm.readFreeBlocks(offset, first)
	if err!=nil {
		return nil, err
	}

	n := 0
	for _, e := range blocks {
		if e.end-e.start >= uint64(sm.floor) {
			blocks[n] = e
			n++
		}
	}

	return blocks[0:n], nil
}

// hold adds blocks, of the segment with the number seg, to the free
// blocks that the allocator holds. If it then holds more than maxheld
// beside them, it lets go of the segments that it took first, but for
// the one that the chain ends in. What it lets go of is lost until the
// collector sweeps those segments. No large free block is among it: the
// allocator takes a segment only when no block that it holds has room
// for the block to be written, and a large one has room for any.
// called with sm locked
func (sm *SegmentManager) hold(seg uint64, blocks []extent) {
	if len(blocks) == 0 {
		return
	}

	h := heldSegment{seg, nil}
	for i := range sm.held {
		if sm.held[i].seg == seg {
			h.blocks = sm.held[i].blocks
			sm.held = append(sm.held[:i], sm.held[i+1:]...)
			break
		}
	}

	h.blocks = append(h.blocks, blocks...)
	sort.Slice(h.blocks, func(i, j int) bool { return h.blocks[i].start < h.blocks[j].start })

	n := 0
	for _, o := range sm.held {
		n += len(o.blocks)
	}

	tipseg := sm.tip / sm.segsz
	for i := 0; n > sm.maxheld && i < len(sm.held); {
		if sm.held[i].seg == tipseg {
			i++
			continue
		}

		n -= len(sm.held[i].blocks)
		sm.held = append(sm.held[:i], sm.held[i+1:]...)
	}

	sm.held = append(sm.held, h)
}

// nheld returns the number of free blocks that the allocator holds beside
// the one that the chain ends in.
// called with sm locked
func (sm *SegmentManager) nheld() int {
	n := 0
	for _, h := range sm.held {
		n += len(h.blocks)
	}

	return n
}

// fit takes, from the free blocks that the allocator holds, the nearest
// of at least size bytes, so that the blocks of a file lie near each
// other. It looks in the segment that the chain ends in, onward from the
// end of the chain and then from the start of the segment: the chain
// stays in the segment and needs no checkpoint. Then it looks in the
// other segments, in the order in which the allocator took them. In each
// of those places it takes the first small free block of that size, and
// a large one only if the place has no such small one: what goes into a
// small free block takes none of the room that is promised. It returns
// false if no free block held is that large.
// called with sm locked
func (sm *SegmentManager) fit(size uint64) (extent, bool) {
	gap := uint64(sm.mingap)

	// first returns the place of the block to take among blocks, or -1.
	first := func(blocks []extent) int {
		large := -1
		for j, e := range blocks {
			n := e.end - e.start
			if n < size {
				continue
			}

			if n < gap {
				return j
			}

			if large < 0 {
				large = j
			}
		}

		return large
	}

	tipseg := sm.tip / sm.segsz
	for i, h := range sm.held {
		if h.seg != tipseg {
			continue
		}

		from := sort.Search(len(h.blocks), func(j int) bool { return h.blocks[j].start >= sm.tip })
		if j := first(h.blocks[from:]); j >= 0 {
			return sm.unhold(i, from+j), true
		}

		if j := first(h.blocks[0:from]); j >= 0 {
			return sm.unhold(i, j), true
		}

		break
	}

	for i, h := range sm.held {
		if h.seg == tipseg {
			continue
		}

		if j := first(h.blocks); j >= 0 {
			return sm.unhold(i, j), true
		}
	}

	return extent{}, false
}

// largest takes the largest free block that the allocator holds. It
// returns false if the allocator holds none.
// called with sm locked
func (sm *SegmentManager) largest() (extent, bool) {
	best, at := -1, 0
	for i, h := range sm.held {
		for j, e := range h.blocks {
			if best >= 0 {
				if b := sm.held[best].blocks[at]; e.end-e.start <= b.end-b.start {
					continue
				}
			}

			best, at = i, j
		}
	}

	if best < 0 {
		return extent{}, false
	}

	return sm.unhold(best, at), true
}

// unhold takes the free block at the given place from those of a segment
// that the allocator holds.
// called with sm locked
func (sm *SegmentManager) unhold(i, at int) extent {
	h := &sm.held[i]
	e := h.blocks[at]
	h.blocks = append(h.blocks[:at], h.blocks[at+1:]...)
	if len(h.blocks) == 0 {
		sm.held = append(sm.held[:i], sm.held[i+1:]...)
	}

	return e
}

// keep adds to the free blocks that the allocator holds what the chain
// leaves, from start on, of the free block that it ends in, if that is
// large enough to use. It is a small free block: no block is turned away
// from a large one. The allocator then holds no more blocks than before
// it took the one that the chain goes to.
// called with sm locked
func (sm *SegmentManager) keep(start uint64) {
	if sm.tipend < start || sm.tipend-start < uint64(sm.floor) {
		return
	}

	e := extent{start, sm.tipend}
	seg := start / sm.segsz
	for i := range sm.held {
		h := &sm.held[i]
		if h.seg != seg {
			continue
		}

		at := sort.Search(len(h.blocks), func(j int) bool { return h.blocks[j].start > start })
		h.blocks = append(h.blocks, extent{})
		copy(h.blocks[at+1:], h.blocks[at:])
		h.blocks[at] = e
		return
	}

	sm.held = append(sm.held, heldSegment{seg, []extent{e}})
}

// moveTo makes e the free block that the chain ends in. What was left of
// the one before is the caller's to keep (keep).
// called with sm locked
func (sm *SegmentManager) moveTo(e extent) {
	sm.tipend = e.end
	sm.tipsmall = e.end-e.start < uint64(sm.mingap)
}

// more adds free blocks to those that the allocator holds: those of the
// segment with the most space in the large free blocks of its list. It
// returns false if no segment has a large free block to give.
// called with sm locked
func (sm *SegmentManager) more() (bool, error) {
	err := sm.load()
	if err!=nil {
		return false, err
	}

	for {
		best := -1
		for seg, free := range sm.listed {
			if free >= sm.mingap && !sm.sweeping[uint64(seg)] && (best < 0 || free > sm.listed[best]) {
				best = seg
			}
		}

		if best < 0 {
			return false, nil
		}

		blocks, err := sm.take(uint64(best))
		if err!=nil {
			return false, err
		}

		if len(blocks) > 0 {
			sm.hold(uint64(best), blocks)
			return true, nil
		}
	}
}

// find takes the nearest free block of at least size bytes that the
// allocator holds (fit), and takes the lists of more segments until it
// holds one. It fails with ErrFull if no list gives one.
// called with sm locked
func (sm *SegmentManager) find(size uint64) (extent, error) {
	for {
		e, ok := sm.fit(size)
		if ok {
			return e, nil
		}

		ok, err := sm.more()
		if err!=nil {
			return extent{}, err
		}

		if !ok {
			debug("** storage full\n")
			return extent{}, ErrFull
		}
	}
}

// attach finds the free block that the chain ends in. After a mount the
// allocator holds none. If the store was closed, the list of the segment
// that the chain ends in has a free block at the end of the chain, with
// what the allocator held of the segment then. Otherwise the chain ends
// where a fragment left room for the header of the next and no more,
// and AllocFragment leads it from there to a free block of some list.
// called with sm locked
func (sm *SegmentManager) attach() error {
	if sm.attached {
		return nil
	}

	err := sm.load()
	if err!=nil {
		return err
	}

	seg := sm.tip / sm.segsz
	if !sm.sweeping[seg] {
		first, _, _, err := readList(sm.dc, seg*sm.segsz)
		if err!=nil {
			return err
		}

		blocks, err := sm.readFreeBlocks(seg*sm.segsz, first)
		if err!=nil {
			return err
		}

		at := sort.Search(len(blocks), func(i int) bool { return blocks[i].start >= sm.tip })
		if at < len(blocks) && blocks[at].start == sm.tip && blocks[at].end-sm.tip >= uint64(sm.floor) {
			blocks, err = sm.take(seg)
			if err!=nil {
				return err
			}

			for i, e := range blocks {
				if e.start == sm.tip {
					sm.moveTo(e)
					blocks = append(blocks[:i], blocks[i+1:]...)
					break
				}
			}

			sm.hold(seg, blocks)
		}
	}

	if sm.tipend == 0 {
		sm.tipend = sm.tip
	}

	sm.attached = true
	return nil
}

// startPass notes that a pass of the collector begins: a block written
// from now on lies in a segment that the allocator holds blocks of now,
// or takes later.
//
// The allocator lets go of the small free blocks that it holds in
// segments where it holds no large one, but for the segment that the
// chain ends in. The pass may then sweep those segments, and lists the
// blocks again; held, they would keep their segments from every pass.
// No room that is promised goes with them.
func (sm *SegmentManager) startPass() {
	sm.Lock()
	defer sm.Unlock()
	tipseg := sm.tip / sm.segsz
	sm.busy = make(map[uint64]bool)
	sm.busy[tipseg] = true
	n := 0
	for _, h := range sm.held {
		large := h.seg == tipseg
		for _, e := range h.blocks {
			large = large || e.end-e.start >= uint64(sm.mingap)
		}

		if !large {
			continue
		}

		sm.busy[h.seg] = true
		sm.held[n] = h
		n++
	}

	sm.held = sm.held[0:n]
}

// beginSweep reports whether the collector may write the list of the
// segment with the number seg, and if so keeps the allocator from taking
// the segment until endSweep. The collector may not if a block may have
// been written there since its pass began, or if the chain ends there:
// the end of the chain must stay as the last fragment or checkpoint named
// it.
func (sm *SegmentManager) beginSweep(seg uint64) bool {
	sm.Lock()
	defer sm.Unlock()
	if sm.busy[seg] || sm.tip / sm.segsz == seg {
		return false
	}

	sm.sweeping[seg] = true
	return true
}

// endSweep lets the allocator take the segment with the number seg. If
// the collector wrote the segment's list, free is the bytes in its large
// free blocks, count the number of those, and small the bytes in the
// others.
func (sm *SegmentManager) endSweep(seg uint64, wrote bool, free, count, small uint32) {
	sm.Lock()
	defer sm.Unlock()
	delete(sm.sweeping, seg)
	if wrote {
		sm.listed[seg] = free
		sm.nlisted[seg] = count
		sm.small[seg] = small
	}
}

// release puts the free blocks that the allocator holds back on the
// lists of their segments, for the next mount.
func (sm *SegmentManager) release() error {
	sm.Lock()
	defer sm.Unlock()

	// What is left of the free block that the chain ends in goes with
	// those of its segment. A block too small to use stays off the
	// lists, as at take.
	lists := make(map[uint64][]extent)
	if sm.tipend - min(sm.tipend, sm.tip) >= uint64(sm.floor) {
		lists[sm.tip - sm.tip%sm.segsz] = []extent{{sm.tip, sm.tipend}}
	}

	for _, h := range sm.held {
		offset := h.seg * sm.segsz
		lists[offset] = append(lists[offset], h.blocks...)
	}

	sm.held = nil
	sm.tipend = 0
	sm.attached = false
	if len(lists) == 0 {
		return nil
	}

	var offsets []uint64
	for offset, blocks := range lists {
		sort.Slice(blocks, func(i, j int) bool { return blocks[i].start < blocks[j].start })
		offsets = append(offsets, offset)
	}

	sort.Slice(offsets, func(i, j int) bool { return offsets[i] < offsets[j] })

	// The same two steps as a sweep: the headers of the free blocks,
	// and when they are durable the records that name them.
	for _, offset := range offsets {
		if err := sm.writeFreeBlocks(offset, lists[offset]); err!=nil {
			return err
		}
	}

	if err := sm.disk.Sync(); err!=nil {
		return err
	}

	for _, offset := range offsets {
		if err := sm.writeList(offset, lists[offset]); err!=nil {
			return err
		}

		seg := offset / sm.segsz
		sm.listed[seg], sm.nlisted[seg], sm.small[seg] = sm.sizes(lists[offset])
	}

	return sm.disk.Sync()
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
// and makes it durable, unless the newest record is one.
// called with sm locked
func (sm *SegmentManager) checkpoint() error {
	ck := checkpoint{sm.number, sm.tip, sm.roottab}
	if ck == sm.ck {
		return nil
	}

	err := writeCheckpoint(sm.disk, sm.ckslot, &ck)
	sm.dc.Discard(uint64(sm.ckslot+1)*CKSize, uint64(sm.ckslot+2)*CKSize)
	if err==nil {
		err = sm.disk.Sync()
	}

	if err==nil {
		sm.ck = ck
		sm.ckslot = 1 - sm.ckslot
	}

	return err
}

// Checkpoint records the end of the chain, so that the next mount has no
// fragments to read, and no fragment before the end of the chain is
// needed to find it.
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

// readFragment reads the fragment with the given number at addr, on a
// disk of segments of segsz bytes. It returns the address of the next
// fragment, the ID of the root table, and the fragment's data. If addr
// does not hold that fragment whole, readFragment returns addr as the
// next address: the chain ends there.
func readFragment(dc *DiskCache, segsz, addr, number uint64) (next, roottab uint64, data []byte, err error) {
	start, end := segmentBody(addr - addr%segsz, segsz)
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

	// A whole fragment names a place in the body of a segment, with
	// room for the header of a fragment.
	nstart, nend := segmentBody(next - next%segsz, segsz)
	if next == addr || next%FGAlign != 0 || next < nstart || next+FGHeaderSize > nend {
		return 0, 0, nil, errors.New(fmt.Sprintf("the fragment at offset %d names %d as the next", addr, next))
	}

	return next, roottab, b[FGHeaderSize:], nil
}

// The size of a fragment that holds datasz bytes of data.
func fragmentSize(datasz uint32) uint32 {
	sz := datasz + FGHeaderSize
	return sz + (FGAlign - sz%FGAlign)%FGAlign
}

// AllocFragment gives the place of the next fragment, with room for at
// least minsz bytes of data, which is the first block, and at most
// datasz. The place is the end of the chain, if the first block fits
// what is left of the free block there, and otherwise the nearest free
// block that holds it (fit); what the chain leaves is kept (keep). It
// fails with ErrFull if no free block has the room.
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

	if minsz + FGHeaderSize > sm.mingap {
		return nil, errors.New(fmt.Sprintf("a fragment of %d bytes does not fit in the smallest free block, of %d", minsz, sm.mingap))
	}

	err := sm.attach()
	if err!=nil {
		return nil, err
	}

	if sm.tipend - sm.tip < uint64(minsz) {
		// The chain must lead to the free block of the fragment: an
		// empty fragment here says so. Whoever named the end of the
		// chain as the place of a fragment left room there for the
		// header of one. What lies after that header is kept.
		e, err := sm.find(uint64(minsz))
		if err!=nil {
			return nil, err
		}

		sm.keep(sm.tip + FGHeaderSize)
		sm.moveTo(e)
		err = sm.writeFragment(make([]byte, FGHeaderSize), e.start, sm.roottab)
		if err!=nil {
			return nil, err
		}
	}

	// The fragment after this one needs a place that this one can name:
	// the rest of the free block, if the header of a fragment fits
	// there, or else another free block. Without another, this fragment
	// must leave that room.
	room := sm.tipend - sm.tip
	if room < uint64(datasz) + FGHeaderSize && sm.nheld() == 0 {
		_, err = sm.more()
		if err!=nil {
			return nil, err
		}
	}

	if sm.nheld() == 0 {
		room -= FGHeaderSize
		if room < uint64(minsz) {
			debug("** storage full\n")
			return nil, ErrFull
		}
	}

	if uint64(datasz) > room {
		datasz = uint32(room)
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
// of the one after it. If that is in another segment, writeFragment
// records the new end of the chain in a checkpoint, so that a mount
// follows the chain through one segment at most.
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

	sm.nfrag++
	sm.nfragbytes += uint64(len(raw))
	if next != sm.tip + uint64(len(raw)) {
		sm.njumps++
	}

	seg := sm.tip / sm.segsz
	sm.number++
	sm.tip = next
	sm.roottab = roottab
	if next / sm.segsz == seg {
		return nil
	}

	// The fragment is durable and leads to another segment. A crash
	// before the checkpoint is durable only makes the next mount follow
	// the chain from the last checkpoint.
	return sm.checkpoint()
}

// CommitFragment writes the first datasz bytes of the fragment's data,
// with the ID of the root table as of the commit, and makes them durable.
// nextsz is the size of the block that the fragment after this one will
// begin with, or zero if no block waits. The fragment names the place of
// the next: after itself, if that block and the header of a fragment fit
// there, and otherwise the nearest free block held that they fit (fit);
// what the chain leaves after the fragment is kept (keep). If none does,
// the chain stays here and AllocFragment leads it on.
func (sm *SegmentManager) CommitFragment(frag *Fragment, datasz uint32, roottab uint64, nextsz uint32) error {
	datasz = fragmentSize(datasz)
	if datasz > frag.size {
		return errors.New(fmt.Sprintf("data size exceeds initial allocation allocated %d requested %d", frag.size, datasz))
	}

//	debug("SegmentManager.CommitFragment: %v\n", frag.raw[0:datasz])
	sm.Lock()
	defer sm.Unlock()
	sm.frag = nil

	next := frag.offset + uint64(datasz)
	rest := sm.tipend - next
	need := uint64(0)
	if nextsz != 0 {
		need = uint64(fragmentSize(nextsz))
	}

	small := sm.tipsmall
	if rest < need || rest < FGHeaderSize {
		e, ok := extent{}, false
		if need != 0 {
			e, ok = sm.fit(need)
		}

		if !ok && rest < FGHeaderSize {
			// Any free block will do, and the largest has room for
			// most. AllocFragment made sure that one is held.
			e, ok = sm.largest()
			if !ok {
				return errors.New(fmt.Sprintf("no place for the fragment after the one at offset %d", frag.offset))
			}
		}

		if ok {
			sm.keep(next)
			sm.moveTo(e)
			next = e.start
		}
	}

	err := sm.writeFragment(frag.raw[0:datasz], next, roottab)
	if err==nil && small {
		sm.nfitted++
		sm.nfittedbytes += uint64(datasz)
	}

	return err
}
