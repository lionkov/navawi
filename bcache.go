package navawi

import (
	"errors"
	"fmt"
	"hash/crc32"
	"sort"
	"sync"
	"sync/atomic"
	"time"
	"io"
	"net/http"
)

const (
	BTMagic		= 0x3d86bfe0		// standard block
	BTHeaderSize	= 16
)

const (	// Predefined Block Types
	BTRoot		= 0x8000
	BTData		= 0x0000	// data, no block references
	BTUnknown	= 0x7F7F	// unknown type
	BTHole		= 0x7FFF	// not saved on disk

	// b-tree nodes
	BTNode1		= 0x28b1	// level 1 (children are leafs)
	BTNode2		= 0x28b2	// level 2 (chldren are level 1)
	BTNode3		= 0x28b3	// level 3
	BTNode4		= 0x28b4	// level 4
	BTNode5		= 0x28b5	// level 5
	BTNode6		= 0x28b6	// level 6
	BTNode7		= 0x28b7	// level 7

	// leaves of entries: the type BTEntry1+N-1, for N from 1 to 64,
	// holds entries of N*EntryUnit bytes
	BTEntry1	= 0x4001
	BTEntry64	= 0x4040
)

// The ID of a committed block is the disk offset of the block, a multiple
// of blockAlign, with tags in the bits that the alignment leaves free:
//
//	bit 2	zero
//	bit 1	the block holds no IDs: it is neither an index node nor a
//		leaf of entries
//	bit 0	zero
//
// The ID of a block that is not committed is odd: a counter. Only
// readBlock takes an ID for a disk offset.
const (
	blockAlign	= 8
	idOffsetMask	= ^uint64(blockAlign - 1)
	idNoIDs		= 2
	idSpare		= 4
)

const (	// IDs that name no block
	IDNull		= 0	// the empty file
	IDInval		= 2	// never a valid ID; an entry may hold it

	// the lowest offset a block can have: the first segment's header
	// and the header of its first fragment come before it
	minBlockOffset	= SGHeaderSize + FGHeaderSize
)

// A leaf of one of the entry types holds a whole number of entries of one
// size, a multiple of EntryUnit bytes. The first IDSize bytes of an entry
// are an ID, as pint64 writes it: the ID of a file's root, IDNull or
// IDInval. The rest of the entry is the application's. The store finds the
// IDs in such leaves by itself: it keeps the files they name, and when it
// commits a leaf it replaces each uncommitted ID with the ID the file
// received on the disk. It never cuts a leaf inside an entry.
const (
	IDSize		= 8
	EntryUnit	= 16
	MaxEntrySize	= (BTEntry64 - BTEntry1 + 1) * EntryUnit
)

var ErrClosed = errors.New("store is closed")

// ErrNotHeld is the error of a call that is given a root that nobody
// holds. A root is held from the time that Write, Root or Ref returns it
// until Forget is given it, once for each time it was returned. The store
// keeps the files that are held, the files that the root table names, and
// the files that entries of those name. It may reuse the space of any
// other.
var ErrNotHeld = errors.New("root not held")

const (
	CBlack	= iota
	CWhite
)

type Block struct {
	sync.RWMutex		// protects Data
	Offset		uint64	// the block's ID; if odd, the block is not committed to disk

	// Data Layout on disk
//	magic		uint32
	Length		uint16
	blktype		uint16	// block type
//	checksum	uint32	// CRC-32C of the eight bytes above and the data
//	reserved	uint32
	Data		[]byte
	raw		[]byte	// raw data, including the header

	// uncommitted blocks only
	ucprev, ucnext	*Block	// list of uncommitted blocks
	coffset		uint64	// BlockCache.coffset at the time the block is stored
	blkref		[]uint64// list of IDs of blocks referenced by an index node or a leaf of entries
	tabroot		bool	// the block is the root of a version of the root table
	color		int	// for garbage collection

	// block cache stuff
	lru, mru	*Block
}

type BlockCache struct {
	sync.Mutex
	err		error
	dc		*DiskCache
	sm		*SegmentManager
	maxcount	uint32
	maxucsize	uint32
	cache		map[uint64] *Block
	ucache		map[uint64] uint64	// mapping between uncommitted id that can still be used and the commited one
	ucpending	[]uint64	// the IDs in ucache that removeUncommitted has yet to drop, or to find held
	lru, mru	*Block
	nullblk		*Block

	// uncommitted blocks
	ucoffset	uint64	// next odd integer to use as id for uncommitted blocks
	coffset		uint64	// (fake/odd) offset of the oldest block that was made and not yet stored at the last commit
	ocoffset	uint64	// oldest fake offset that might be present in an uncommitted block content
	ucfirst, uclast	*Block
	ucsize		uint32	// size of the uncommitted data
	liveblocks	map[uint64] int	// the roots that callers hold, by the IDs they were given, and how many times each
	commitdone	*sync.Cond	// signalled when a commit ends, or fails
	onFull		func() error	// looks for space when a commit finds none; nil if nothing can
	onLow		func()		// starts a pass of the collector in the background; nil if nothing can

	// The room on the disk, by which a write is let in or refused.
	// free is the bytes in free blocks as of the last commit or pass of
	// the collector, and usable is the room that they are sure to have
	// for blocks (SegmentManager.freeBytes). Neither is known until the
	// first write after a mount, which counts them. reserve is the part
	// of usable that a write which makes its
	// file longer must leave. garbage tells that a pass may find space
	// that the last one did not. Since that pass began, a root that is
	// on the disk was let go; or a commit dropped an uncommitted block
	// that names a block on the disk, and may have been the last to
	// name it; or the root table of the last commit changed; or the
	// allocator went on to another segment.
	free		uint64
	usable		uint64
	freeKnown	bool
	reserve		uint64
	garbage		bool

	// The pass of the collector that begins in the background, to
	// find room before a write has to wait for it. One begins after a
	// commit that leaves less room than passat, which is lowwater
	// until a pass ends and then no more than half the room that the
	// pass left. passing is set while any pass is under way, from the
	// moment it takes the promise of room that garbage holds.
	lowwater	uint64
	passat		uint64
	passing		bool
	passerr		error	// why the last pass in the background failed, if it did
	roottab		uint64	// ID of the newest root table whose root has been given a disk ID
	committing	bool	// some blocks have their disk IDs, but are not durable yet
	committime	time.Duration
	commitchan	chan chan error
	done		chan bool	// closed to stop commitproc
	exited		chan bool	// closed when commitproc returns

	usfirst		*Block	// list of allocated, but not stored yet

	// stats
	nhits		uint64
	nmisses		uint64
	ndrops		uint64
	cnt		Counters	// but for the fragments, which the segment manager counts
}

// isNode reports whether blktype is that of an index node.
func isNode(blktype uint16) bool {
	return blktype>=BTNode1 && blktype<=BTNode7
}

// holdsIDs reports whether a block of type blktype holds IDs: whether it
// is an index node or a leaf of entries.
func holdsIDs(blktype uint16) bool {
	blktype &^= BTRoot
	return isNode(blktype) || EntrySize(blktype)!=0
}

// blockSpace returns the space on disk of a block with length bytes of
// data: the header, the data, and the padding to blockAlign.
func blockSpace(length uint16) uint32 {
	return (uint32(length) + BTHeaderSize + blockAlign - 1) &^ (blockAlign - 1)
}

// blockID returns the ID of the committed block of the type blktype at
// the disk offset.
func blockID(offset uint64, blktype uint16) uint64 {
	if !holdsIDs(blktype) {
		offset |= idNoIDs
	}

	return offset
}

// idOffset returns the disk offset of the block that the committed ID
// names.
func idOffset(id uint64) uint64 {
	return id & idOffsetMask
}

// validID reports whether the even ID id can be the ID of a committed
// block. readBlock needs no such check: nothing that it finds at the
// offset of an ID that fails this one is a block with that ID.
func validID(id uint64) bool {
	return id&idSpare==0 && idOffset(id)>=minBlockOffset
}

// EntryType returns the type of the leaves that hold entries of size
// bytes, or BTUnknown if no type holds entries of that size.
func EntryType(size int) uint16 {
	if size<=0 || size>MaxEntrySize || size%EntryUnit!=0 {
		return BTUnknown
	}

	return uint16(BTEntry1 + size/EntryUnit - 1)
}

// EntrySize returns the size of the entries that a leaf of type blktype
// holds, or zero if blktype is not a type of entries.
func EntrySize(blktype uint16) int {
	if blktype<BTEntry1 || blktype>BTEntry64 {
		return 0
	}

	return int(blktype - BTEntry1 + 1) * EntryUnit
}

func NewBlockCache(dc *DiskCache, sm *SegmentManager, conf *Config) (*BlockCache, error) {
	bc := new(BlockCache)
	bc.dc = dc
	bc.sm = sm
	bc.maxcount = conf.Bcachesz
	bc.cache = make(map[uint64] *Block)
	bc.ucache = make(map[uint64] uint64)
	bc.ucoffset = 1	// should be odd!
	bc.coffset = 1
	bc.ocoffset = 1
	bc.liveblocks = make(map[uint64] int)
	bc.commitdone = sync.NewCond(&bc.Mutex)
	bc.roottab = sm.rootTable()
	bc.maxucsize = conf.Maxuncommitted
	bc.reserve = conf.Reserve
	bc.lowwater = conf.Lowwater
	bc.passat = conf.Lowwater
	bc.garbage = true	// whatever was let go before the mount
	bc.committime = conf.Committime
	bc.commitchan = make(chan chan error)
	bc.done = make(chan bool)
	bc.exited = make(chan bool)

	nblk := new(Block)
	nblk.Offset = 0
	nblk.blktype = BTData
	nblk.Length = 0
	nblk.Data = make([]byte, 0)
	bc.nullblk = nblk

	go bc.commitproc()
	return bc, nil
}

func (bc *BlockCache) commitproc() {
	defer close(bc.exited)

	tick := time.NewTicker(bc.committime)
	defer tick.Stop()
	for {
		var c chan error
		var force bool

		select {
		case <-bc.done:
			return

		case <-tick.C:
			force = true

		case c = <-bc.commitchan:
			force = c!=nil
		}

		// After a failed commit the cache state is unknown: don't try again.
		bc.Lock()
		err := bc.err
		onFull := bc.onFull
		garbage := bc.garbage
		bc.Unlock()
		if err==nil {
			seg := bc.sm.tipSegment()
			err = bc.commit(force)
			if err==ErrFull {
				// A pass that is under way has taken the promise
				// of room and may yet keep it.
				bc.Lock()
				garbage = garbage || bc.passing
				bc.Unlock()
			}

			if err==ErrFull && onFull!=nil && garbage {
				// The commit changed nothing. Let the collector
				// find space, and try once more.
				start := time.Now()
				if cerr := onFull(); cerr!=nil {
					err = fmt.Errorf("no free block, and the collector failed: %v", cerr)
				} else {
					err = bc.commit(force)
				}

				bc.countWait(start, false)
			}

			// A commit that finds no free block changes nothing and
			// leaves the store as it was: its blocks stay
			// uncommitted, and whoever asked for the commit is told.
			// Any other failure leaves the state unknown.
			bc.Lock()
			if err!=nil && err!=ErrFull {
				bc.err = err
				bc.commitdone.Broadcast()
			}

			bc.free, bc.usable, bc.freeKnown = bc.sm.freeBytes()
			if bc.sm.tipSegment() != seg {
				bc.garbage = true
			}

			onLow := bc.onLow
			if !bc.low() {
				onLow = nil
			}
			bc.Unlock()
			if onLow!=nil {
				onLow()
			}
		}

		if c!=nil {
			c <- err
		}
	}
}

// Commits the uncommitted blocks, stops commitproc, and makes every later
// operation fail with ErrClosed.
func (bc *BlockCache) close() error {
	bc.Lock()
	if bc.err == ErrClosed {
		bc.Unlock()
		return ErrClosed
	}
	bc.Unlock()

	err := bc.Commit(1)
	close(bc.done)
	<-bc.exited
	bc.Lock()
	if err==nil {
		err = bc.err
	}

	bc.err = ErrClosed
	bc.Unlock()
	return err
}

// The checksum of a block, given its raw content: header and data.
func blockChecksum(raw []byte) uint32 {
	c := crc32.Update(0, crcTable, raw[0:8])
	return crc32.Update(c, crcTable, raw[BTHeaderSize:])
}

// A blockReader reads count bytes of the disk at offset. The disk cache
// is one; the mark has its own, which leaves the caches alone.
type blockReader interface {
	ReadAll(offset uint64, count uint32) ([]byte, error)
}

// readHeader reads through r the header of the committed block that id
// names and checks that it agrees with the ID. It returns the length of
// the block's data, the block's type, and the checksum that the header
// records.
func readHeader(r blockReader, id uint64) (length, blktype uint16, csum uint32, err error) {
	offset := idOffset(id)
	hdr, err := r.ReadAll(offset, BTHeaderSize)
	if err!=nil {
		return 0, 0, 0, err
	}

//	debug("BlockCache.readBlock: offset %v header %v\n", offset, hdr)
	magic, p := gint32(hdr)
	if magic != BTMagic {
//		var str *string
//		*str = "boo"
		return 0, 0, 0, errors.New(fmt.Sprintf("invalid block header: offset %d %x instead of %x", offset, magic, BTMagic))
	}

	length, p = gint16(p)
	blktype, p = gint16(p)
	csum, _ = gint32(p)
	if blockID(offset, blktype) != id {
		return 0, 0, 0, errors.New(fmt.Sprintf("the block at offset %d, of type %x, is not the block of ID %#x", offset, blktype, id))
	}

	return length, blktype, csum, nil
}

// readBlock reads through r the committed block that id names and checks
// that what the disk holds there is that block: its header agrees with
// the ID, and its checksum with its content.
func readBlock(r blockReader, id uint64, b *Block) error {
	debug("readBlock id %x\n", id)
	offset := idOffset(id)
	b.Offset = id
	length, blktype, csum, err := readHeader(r, id)
	if err!=nil {
		return err
	}

	b.Length = length
	b.blktype = blktype
	b.raw, err = r.ReadAll(offset, uint32(b.Length) + BTHeaderSize)
	if err!=nil {
		return err
	}

	if csum != blockChecksum(b.raw) {
		return errors.New(fmt.Sprintf("invalid block checksum: offset %d", offset))
	}

	b.Data = b.raw[BTHeaderSize:]
	return nil
}

// called with bc lock held
func (bc *BlockCache) lrucheck() {
	m := make(map[string] *Block)
	for b := bc.mru; b != nil; b = b.lru {
		s := fmt.Sprintf("%p", b)
		if m[s] != nil {
			panic(fmt.Sprintf("b %p offset %d\n", b, b.Offset))
		}
		m[s] = b
	}
}

// called with bc lock held
func (bc *BlockCache) lruadd(b *Block) {
	b.mru = nil
	b.lru = bc.mru
	if bc.mru!=nil {
		bc.mru.mru = b
	}

	bc.mru = b
	if bc.lru==nil {
		bc.lru = b
	}

//	bc.lrucheck()
}

// called with bc lock held
func (bc *BlockCache) lruremove(b *Block) {
	if b.lru!=nil {
		b.lru.mru = b.mru
	} else {
		bc.lru = b.mru
	}

	if b.mru!=nil {
		b.mru.lru = b.lru
	} else {
		bc.mru = b.lru
	}

	b.lru = nil
	b.mru = nil

//	bc.lrucheck()
}

// called with bc lock held
func (bc *BlockCache) lruupdate(b *Block) {
	bc.lruremove(b)
	bc.lruadd(b)
}

// make space for a new block in the cache
// called with bc lock held
func (bc *BlockCache) makeSpace() {
	if uint32(len(bc.cache)) >= bc.maxcount {
		db := bc.lru
		if db==nil {
			return
		}

		delete(bc.cache, db.Offset)
		bc.lruremove(db)
		bc.ndrops++
	}
}

func (bc *BlockCache) Get(offset uint64) (*Block, error) {
	return bc.get(offset, false)
}

// GetRoot is Get for the root of a file that a caller of the store names.
// It fails with ErrNotHeld unless the root is held.
func (bc *BlockCache) GetRoot(offset uint64) (*Block, error) {
	return bc.get(offset, true)
}

// get returns the block with the ID offset. If root is set, the ID is
// that of a file's root as a caller of the store gave it, and must be
// held.
func (bc *BlockCache) get(offset uint64, root bool) (*Block, error) {
	var err error

	if offset==0 {
		return bc.nullblk, nil
	}

	err = nil
	bc.Lock()
	if bc.err != nil {
		bc.Unlock()
		return nil, bc.err
	}

	if root && bc.liveblocks[offset]==0 {
		bc.Unlock()
		return nil, notHeld(offset)
	}

again:
	b := bc.cache[offset]
	if offset%2 == 1 {
		// uncommitted blocks are handled differently
		// 1. can be in the ucache
		// 2. if not, no reading from the disk
		// 3. not in the lru list
		if b==nil {
			o := bc.ucache[offset]
			if o != 0 {
				offset = o
				goto again
			}

			bc.Unlock()
			return nil, errors.New(fmt.Sprintf("uncommitted block %d not found", offset))
		}

		bc.Unlock()
		return b, err
	}

	if b!=nil && (b.lru!=nil || bc.lru==b) {
		bc.lruupdate(b)
	}

	if b==nil {
		bc.nmisses++
	} else {
		bc.nhits++
	}
	bc.Unlock()

	if b == nil {
		b = new(Block)
		err = readBlock(bc.dc, offset, b)
		if err!=nil {
			return nil, err
		}

		bc.Lock()
		b.coffset = bc.coffset
		bc.makeSpace()
		bc.lruadd(b)
		bc.cache[offset] = b
		bc.Unlock()
	} else if b.Data == nil {
		// the block is in the cache, but hasn't been read from the disk
		// nothing bad should happen even if the block is read simultaneously
		// from more than one goroutine
		err = readBlock(bc.dc, offset, b)
		if err!=nil {
			return nil, err
		}
	}

	return b, nil
}

func (bc *BlockCache) Ref(b *Block) {
	// should it do anything ???
}

func (bc *BlockCache) Unref(b *Block) {
	// should it do anything ???
}

// if specified, blkref should return the same list that Blocks() call for the
// block type
// called with bc lock held
func (bc *BlockCache) store(b *Block, live bool, blkref []uint64) error {
	if b.coffset == 0 {
		b.coffset = bc.coffset
	}

//	debug("b %d coffset %d btype %x\n", b.Offset, b.coffset, b.Type())
	p := pint32(BTMagic, b.raw)
	p = pint16(b.Length, p)
	p = pint16(b.blktype, p)

	if bc.err != nil {
		return bc.err
	}

	if b.ucprev != nil {
		b.ucprev.ucnext = b.ucnext
	} else {
		bc.usfirst = b.ucnext
	}

	if b.ucnext != nil {
		b.ucnext.ucprev = b.ucprev
	}

//	b.coffset = bc.coffset
	bc.cache[b.Offset] = b
	b.ucprev = bc.uclast
	b.ucnext = nil
	if bc.ucfirst == nil {
		bc.ucfirst = b
	} else {
		bc.uclast.ucnext = b
	}

	bc.uclast = b
	bc.ucsize += blockSpace(b.Length)
	b.blkref = blkref
	if live {
		bc.liveblocks[b.Offset]++
	}

	return nil
}

func (bc *BlockCache) Store(b *Block, live bool, blkref []uint64) error {
	bc.Lock()
	defer bc.Unlock()
	err := bc.store(b, live, blkref)
	bc.checkCommit()
	return err
}

// Store all blocks from the array atomically, making the root ones live.
// The blocks are those of one Write. StoreBlocks stores none of them, and
// returns ErrFull, if the disk is not sure to have room for them with the
// blocks already stored and not committed. If grows is set, the Write
// makes its file longer, and must also leave the reserve. It returns
// errFreeUnknown, and stores nothing, if the free space has not been
// counted.
func (bc *BlockCache) StoreBlocks(bs []*Block, grows bool) error {
	bc.Lock()
	defer bc.Unlock()
	if bc.err != nil {
		return bc.err
	}

	if !bc.freeKnown {
		return errFreeUnknown
	}

	need := uint64(bc.ucsize)
	for _, b := range bs {
		need += uint64(blockSpace(b.Length))
	}

	if grows {
		need += bc.reserve
	}

	if bc.usable < need {
		return ErrFull
	}

	for _, b := range bs {
		err := bc.store(b, b.IsRoot(), nil)
		if err!=nil {
			return err
		}
	}

	bc.checkCommit()
	return nil
}

// Commit returns when the block with the specified ID, if it is live, is
// durable. It commits every uncommitted block.
// room returns the room that the free blocks are sure to have, less the
// blocks that are not committed.
// called with bc locked
func (bc *BlockCache) room() uint64 {
	if n := uint64(bc.ucsize); bc.usable > n {
		return bc.usable - n
	}

	return 0
}

// low reports whether a pass of the collector should begin in the
// background: the room has fallen below the mark for it, a pass may find
// space that the last did not, and none is under way.
// called with bc locked
func (bc *BlockCache) low() bool {
	return bc.freeKnown && bc.garbage && !bc.passing && bc.room() < bc.passat
}

// passEnded notes the end of a pass of the collector, which failed if err
// is set. What a pass that failed would have found is still to be found;
// one that ended tells the writers how much is free. Either way the next
// pass in the background waits until the room is half of what this one
// left, so that a pass which found little is not followed by another at
// once.
func (bc *BlockCache) passEnded(err error) {
	bc.Lock()
	bc.passing = false
	if err!=nil {
		bc.garbage = true
	} else {
		bc.free, bc.usable, bc.freeKnown = bc.sm.freeBytes()
	}

	if bc.freeKnown {
		bc.passat = min(bc.lowwater, bc.room()/2)
	}
	bc.Unlock()
}

// The error of StoreBlocks before the first count of the free space.
var errFreeUnknown = errors.New("the free space is not counted")

// discard drops blocks that a Write made and will not store. If full is
// set, the Write was refused for want of room.
func (bc *BlockCache) discard(bs []*Block, full bool) {
	bc.Lock()
	defer bc.Unlock()
	if full {
		bc.cnt.Refused++
	}

	for _, b := range bs {
		if b.ucprev != nil {
			b.ucprev.ucnext = b.ucnext
		} else {
			bc.usfirst = b.ucnext
		}

		if b.ucnext != nil {
			b.ucnext.ucprev = b.ucprev
		}

		b.ucprev = nil
		b.ucnext = nil
	}
}

func (bc *BlockCache) Commit(offset uint64) error {
	if offset%2 == 0 {
		// The block has its disk ID. It is durable unless the commit
		// that assigned the ID is still writing.
		bc.Lock()
		err := bc.err
		committing := bc.committing
		bc.Unlock()
		if err!=nil || !committing {
			return err
		}
	}

	c := make(chan error)
	select {
	case bc.commitchan <- c:
		return <-c

	case <-bc.done:
		return ErrClosed
	}
}

// called with bc lock held
func (bc *BlockCache) checkCommit() {
	if bc.ucsize > bc.maxucsize {
		// force commit
		select {
		default:
		case bc.commitchan <- nil:
		}
	}
}

// called with bc lock held
func (bc *BlockCache) gc() error {
	// mark
	// The held roots that are not committed are in the list of
	// uncommitted blocks, and a mark from a committed root marks
	// nothing. The list is walked, and not the held roots: a caller may
	// hold one for every file it knows, and a commit must not cost a
	// visit to each.
	for b := bc.ucfirst; b != nil; b = b.ucnext {
		if bc.liveblocks[b.Offset]==0 {
			continue
		}

//		debug("BlockCache.gc live block %p\n", b)
		err := bc.mark(b)
		if err!=nil {
			return err
		}
	}

	// sweep
	for b := bc.ucfirst; b != nil; {
		bnext := b.ucnext
		if b.color == CBlack {
			// not referenced
			if !bc.garbage && bc.namesDisk(b) {
				bc.garbage = true
			}

//			debug("remove garbage from cache block %d %p prev %p next %p ucfirst %p uclast %p\n", b.Offset, b, b.ucprev, b.ucnext, bc.ucfirst, bc.uclast)
			// remove from the list of uncommitted blocks
			if b.ucnext!=nil {
				b.ucnext.ucprev = b.ucprev
			} else {
				bc.uclast = b.ucprev
			}

			if b.ucprev!=nil {
				b.ucprev.ucnext = bnext
			} else {
				bc.ucfirst = bnext
			}

			// remove from the cache
			delete(bc.cache, b.Offset)

			bc.ucsize -= blockSpace(b.Length)
		}

		b.color = CBlack
		b = bnext
	}

	return nil
}

// namesDisk reports whether the uncommitted block b holds the ID of a
// block that is on the disk: a disk ID, or an uncommitted ID that
// resolves to one.
// called with bc lock held, in the thread of the commit
func (bc *BlockCache) namesDisk(b *Block) bool {
	esize := EntrySize(b.Type())
	if isNode(b.Type()) {
		esize = BTEntrySize
	}

	if esize==0 {
		return false
	}

	for data := b.Data; len(data) >= esize; data = data[esize:] {
		id, _ := gint64(data)
		if id!=IDNull && id!=IDInval && (id%2==0 || bc.ucache[id]!=0) {
			return true
		}
	}

	return false
}

// called with bc lock held
func (bc *BlockCache) mark(b *Block) error {
	if b==nil || b.color == CWhite || b.Offset%2 == 0 {
		return nil
	}

	b.color = CWhite
	if b.blkref==nil {
		// it is safe to access the data without locking, mark is called in the same thread as commit
		if isNode(b.Type()) {
			b.blkref = nodeFiles(b.Data)
		} else if esize := EntrySize(b.Type()); esize!=0 {
			b.blkref = entryFiles(b.Data, esize)
		}
	}

	for _, id := range b.blkref {
		if err := bc.markRef(b, id); err!=nil {
			return err
		}
	}

	return nil
}

// markRef marks the block id that b refers to, if it is uncommitted.
// called with bc lock held
func (bc *BlockCache) markRef(b *Block, id uint64) error {
	if id%2 == 0 {
		return nil
	}

	bb := bc.cache[id]
	if bb==nil {
		if bc.ucache[id]==0 {
			return errors.New(fmt.Sprintf("block %d refers to block %d, which doesn't exist", b.Offset, id))
		}

		return nil
	}

	return bc.mark(bb)
}

// commitIDs replaces the uncommitted IDs in data with the IDs that their
// blocks received on the disk. The data is that of an index node or of a
// leaf of entries, and esize is the size of its entries, each of which
// begins with an ID. It returns false if a block has received none. The
// caller holds the block's lock.
func (bc *BlockCache) commitIDs(data []byte, esize int) bool {
	for ; len(data) >= esize; data = data[esize:] {
		bid, _ := gint64(data)
		if (bid%2) == 1 {
			cb, err := bc.Get(bid)
			if err!=nil || !cb.IsCommitted() {
				return false
			}

			pint64(cb.Offset, data)
		}
	}

	return true
}

// removeUncommitted drops the uncommitted IDs below c1 that nobody holds:
// no block that is yet to be committed can name one. It looks only at
// ucpending, which has every ID in ucache that is not held: the IDs of
// the blocks committed since it last ran, those that it kept then for
// being at or above c1, and those let go since. An ID that it finds held
// leaves ucpending until RemoveLiveBlock returns it, so that a commit
// does not visit every root that is held. c1 can be lower than it was
// the last time, because a new block may name an old ID that is held.
// An ID that is let go before removeUncommitted has found it held is in
// ucpending twice, which does no harm.
// called with bc lock held
func (bc *BlockCache) removeUncommitted(c1 uint64) {
	n := 0
	for _, id := range bc.ucpending {
		switch {
		case bc.liveblocks[id]!=0:
		case id < c1:
			delete(bc.ucache, id)
		default:
			bc.ucpending[n] = id
			n++
		}
	}

	bc.ucpending = bc.ucpending[0:n]
}

// if force is true, commit all blocks that are in the uncommitted list
func (bc *BlockCache) commit(force bool) error {
	var b, blast *Block

	bc.Lock()
again:
	err := bc.gc()
	if err!=nil {
		bc.Unlock()
		return err
	}

	blast = nil
	if force {
		blast = bc.uclast
	}

	if bc.ucsize==0 || (!force && bc.ucsize < bc.maxucsize) {
		if bc.ocoffset < bc.coffset {
			c1 := bc.coffset
			for b := bc.ucfirst; b != nil; b = b.ucnext {
				if c1 > b.coffset {
					c1 = b.coffset
				}
			}

			for b := bc.usfirst; b != nil; b = b.ucnext {
				c := atomic.LoadUint64(&b.coffset)
				if c!=0 && c1 > c {
					c1 = c
				}
			}

//			debug("BlockCache.commit: remove ! blocks from %d to %d len(cache) %d\n", bc.ocoffset, c1, len(bc.cache))
			bc.removeUncommitted(c1)
		}

		bc.Unlock()
		return nil
	}

//	debug("BlockCache.commit ucsize %d ucfirst %p\n", bc.ucsize, bc.ucfirst)
	// the fragment must have space for at least the first block
	frag, err := bc.sm.AllocFragment(blockSpace(bc.ucfirst.Length), bc.ucsize)
	if err!=nil {
		bc.Unlock()
		return err
	}

//	debug("BlockCache.commit frag size %v len(Data) %v\n", frag.size, len(frag.Data))
	offset := frag.DataOffset
	count := uint32(len(frag.Data))
	c1 := bc.coffset
	n := uint32(0)
	sb := bc.ucfirst
	for b = sb; b!=nil && n<count ; b = b.ucnext {
		m := blockSpace(b.Length)
		if n+m > count {
			break
		}

//		debug("BlockCache.commit %d (%d) --> %d (%d)\n", b.Offset, b.coffset, offset, b.Length)
		// A live mark stays on the uncommitted ID: that is the ID the
		// caller holds, and the mark keeps removeUncommitted from dropping
		// the ucache entry that resolves it.
		id := blockID(offset, b.blktype)
		if b.tabroot {
			// Nothing reaches the table before this one any more.
			bc.roottab = id
			bc.garbage = true
		}

		bc.ucache[b.Offset] = id
		bc.ucpending = append(bc.ucpending, b.Offset)
		delete(bc.cache, b.Offset)
		b.Offset = id
		bc.cache[b.Offset] = b
		offset += uint64(m)
		n += m
		if c1 > b.coffset {
			c1 = b.coffset
		}
	}

	// The fragment after this one begins with the block that did not
	// fit this one, if there is such a block.
	nextsz := uint32(0)
	if b!=nil {
		nextsz = blockSpace(b.Length)
		b.ucprev = nil
		bc.ucfirst = b
		b.ucprev = nil
	} else {
		bc.ucfirst = nil
	}

	if bc.ucfirst == nil {
		bc.uclast = nil
	}

	// A block made from now on names, of its own accord, only blocks
	// that its Write makes: those now made and not yet stored, and newer
	// ones. (An ID that it copies from another block, or that an
	// application puts in an entry, comes with its own bound.) Blocks are
	// committed in the order they were stored, which is not the order of
	// their IDs when several writers work at once, so the last ID
	// committed is no bound.
	bc.coffset = bc.ucoffset
	for ub := bc.usfirst; ub != nil; ub = ub.ucnext {
		if bc.coffset > ub.Offset {
			bc.coffset = ub.Offset
		}
	}

//	debug("BlockCache.commit ucsize %v n %v\n", bc.ucsize, n)
	if n==0 {
		bc.Unlock()
		return errors.New("fragment too small for the first uncommitted block")
	}

	// The blocks leave the count of the uncommitted here, and take
	// their room on the disk only when they are written. Until the
	// free space is counted again, after the commit, they are taken
	// off it with the header of their fragment, or writes would be
	// let in for the same room.
	taken := uint64(n) + FGHeaderSize
	bc.ucsize -= n
	bc.free -= min(bc.free, taken)
	bc.usable -= min(bc.usable, taken)

	bc.committing = true
	roottab := bc.roottab
	bc.Unlock()

	// now replace the uncommitted IDs in the blocks and copy the data
	buf := frag.Data
	p := buf
	var nblocks, ndata, nentry, nnode uint64	// for the counters
	for bb:=sb; bb!=b; bb = bb.ucnext {
		// the only place where the content of a block can change
		ok := true
		esize := EntrySize(bb.Type())
		nblocks++
		if isNode(bb.Type()) {
			esize = BTEntrySize
			nnode += uint64(blockSpace(bb.Length))
		} else if esize!=0 {
			nentry += uint64(blockSpace(bb.Length))
		} else {
			ndata += uint64(blockSpace(bb.Length))
		}

		if esize!=0 {
			bb.Lock()
			ok = bc.commitIDs(bb.Data, esize)
			bb.coffset = bc.coffset
			bb.Unlock()
		}

		if !ok {
			// The block refers to a block that has no disk ID.
			// Writing it would put an ID on the disk that
			// nothing can resolve.
			return errors.New(fmt.Sprintf("block %d refers to an uncommitted block", bb.Offset))
		}

		copy(p, bb.raw[0:uint32(bb.Length) + BTHeaderSize])
		pint32(blockChecksum(p[0:uint32(bb.Length) + BTHeaderSize]), p[8:])
		p = p[blockSpace(bb.Length):]
	}

	err = bc.sm.CommitFragment(frag, n, roottab, nextsz)
	if err != nil {
		return err
	}

	// remove uncommitted blocks with odd offsets from the cache
	bc.Lock()
	bc.committing = false
	bc.commitdone.Broadcast()
	bc.cnt.Blocks += nblocks
	bc.cnt.DataBytes += ndata
	bc.cnt.EntryBytes += nentry
	bc.cnt.NodeBytes += nnode

	// first make sure that c1 is the min of the rest of the coffset for the uncommitted blocks
	for b := bc.ucfirst; b != nil; b = b.ucnext {
		if c1 > b.coffset {
			c1 = b.coffset
		}
	}

	for b := bc.usfirst; b != nil; b = b.ucnext {
		c := atomic.LoadUint64(&b.coffset)
		if c!=0 && c1 > c {
			c1 = c
		}
	}
//	debug("BlockCache.commit: remove @ blocks from %d to %d len(cache) %d\n", bc.ocoffset, c1, len(bc.cache))
	bc.removeUncommitted(c1)
	bc.ocoffset = c1
	for bb, bbnext :=sb, sb.ucnext; bb!=b; bb = bbnext {
		bbnext = bb.ucnext

		// add to the LRU list
		bb.blkref = nil
		bc.makeSpace()
		bc.lruadd(bb)
		bb.ucprev = nil
		bb.ucnext = nil
	}

	if force {
		// make sure that we committed all blocks we promised to commit
		for b := bc.ucfirst; b != nil; b = b.ucnext {
			if b==blast {
				goto again
			}
		}
	}
	bc.Unlock()

	return nil
}

func (bc *BlockCache) NewBlock(blktype uint16, root bool, length uint16) *Block {
	if blktype!=BTData && !isNode(blktype) && EntrySize(blktype)==0 {
		return nil
	}

	b := new(Block)
	b.raw = make([]byte, int(length) + BTHeaderSize)	// more than 16 bits
	b.Length = length
	b.blktype = blktype
	if root {
		b.blktype |= BTRoot
	}

	b.Data = b.raw[BTHeaderSize:]
	bc.Lock()
	b.coffset = bc.coffset
	b.Offset = bc.ucoffset
	bc.ucoffset += 2
	b.ucprev = nil
	b.ucnext = bc.usfirst
	if bc.usfirst != nil {
		bc.usfirst.ucprev = b
	}

	bc.usfirst = b
	bc.Unlock()

	return b
}

func notHeld(id uint64) error {
	return fmt.Errorf("root %d: %w", id, ErrNotHeld)
}

// AddLiveBlock holds the root offset once more.
func (bc *BlockCache) AddLiveBlock(offset uint64) {
	bc.Lock()
//	debug("BlockCache.AddLiveBlock %p\n", b)
	bc.liveblocks[offset]++
	bc.Unlock()
}

// RemoveLiveBlock gives up one hold of the root offset.
func (bc *BlockCache) RemoveLiveBlock(offset uint64) error {
//	debug("Remove live block %p id %d ucid %d\n", b, b.Offset, b.ucid)
	bc.Lock()
	defer bc.Unlock()
	if bc.err != nil {
		return bc.err
	}

	// Leave the ucache entry: uncommitted blocks may still refer to the
	// ID, and removeUncommitted drops it once none can.
	switch n := bc.liveblocks[offset]; {
	case n > 1:
		bc.liveblocks[offset]--
	case n == 1:
		delete(bc.liveblocks, offset)

		// An uncommitted root takes no room on the disk. What it
		// alone names there is found when a commit drops it.
		if offset%2==0 {
			bc.garbage = true
		} else if bc.ucache[offset]!=0 {
			bc.garbage = true

			// removeUncommitted may have passed the ID over
			// while it was held.
			bc.ucpending = append(bc.ucpending, offset)
		}
	default:
		return notHeld(offset)
	}

	return nil
}

// purge drops what the block cache holds of the extents, which lie in the
// order of their addresses and are about to become free blocks: the
// cached blocks there, which nothing can reach, and the uncommitted IDs
// that resolve to them. A block written there later gets the ID that a
// block there had.
func (bc *BlockCache) purge(gaps []extent) {
	free := func(id uint64) bool {
		offset := idOffset(id)
		i := sort.Search(len(gaps), func(i int) bool { return gaps[i].end > offset })
		return i < len(gaps) && gaps[i].start <= offset
	}

	bc.Lock()
	defer bc.Unlock()
	for id, b := range bc.cache {
		if id%2 == 0 && free(id) {
			delete(bc.cache, id)
			if b.lru!=nil || bc.lru==b {
				bc.lruremove(b)
			}
		}
	}

	for id, cid := range bc.ucache {
		if free(cid) {
			delete(bc.ucache, id)
		}
	}
}

// checkHeld returns an error unless the root id is held.
func (bc *BlockCache) checkHeld(id uint64) error {
	bc.Lock()
	defer bc.Unlock()
	if bc.err != nil {
		return bc.err
	}

	if id!=IDNull && bc.liveblocks[id]==0 {
		return notHeld(id)
	}

	return nil
}

// checkEntriesHeld returns an error unless every root that the entries in
// data name is held. esize is the size of an entry.
func (bc *BlockCache) checkEntriesHeld(data []byte, esize int) error {
	bc.Lock()
	defer bc.Unlock()
	for ; len(data) >= esize; data = data[esize:] {
		id, _ := gint64(data)
		if id!=IDNull && id!=IDInval && bc.liveblocks[id]==0 {
			return notHeld(id)
		}
	}

	return nil
}

func (bc *BlockCache) Stats() string {
	bc.Lock()
	s := fmt.Sprintf("cache entries: %d\n", len(bc.cache))
	n := 0
	for offset, _ := range(bc.cache) {
		if offset%2==0 {
			n++
		}
	}
	s = fmt.Sprintf("%scommitted entries: %d\n", s, n)

	n = 0
	for b := bc.mru; b != nil; b = b.lru {
		n++
	}
	s = fmt.Sprintf("%sMRU list size: %d\n", s, n)

	n = 0
	for b := bc.lru; b != nil; b = b.mru {
		n++
	}
	s = fmt.Sprintf("%sLRU list size: %d\n", s, n)
	s = fmt.Sprintf("%suncommitted: %d bytes\n", s, bc.ucsize)
	if bc.freeKnown {
		s = fmt.Sprintf("%sfree: %d bytes, %d of them sure to hold blocks, reserve %d\n", s, bc.free, bc.usable, bc.reserve)
	}
	if bc.lowwater!=0 {
		s = fmt.Sprintf("%sthe collector starts below %d bytes of room\n", s, bc.passat)
	}
	if bc.passerr!=nil {
		s = fmt.Sprintf("%sthe last pass of the collector in the background failed: %v\n", s, bc.passerr)
	}
	bc.Unlock()

	return s
}

func (b *Block) SetRoot(root bool) {
	if root {
		b.blktype |= BTRoot
	} else {
		b.blktype &= ^uint16(BTRoot)
	}
}

func (b *Block) IsRoot() bool {
	return (b.blktype & BTRoot) != 0
}

func (b *Block) Type() uint16 {
	if b==nil {
		return BTHole
	}

	return b.blktype & ^uint16(BTRoot)
}

func (b *Block) Level() int {
	blktype := b.blktype & 0x7FFF

	if blktype<BTNode1 || blktype>BTNode7 {
		return 0
	}

	return int(blktype - BTNode1) + 1
}

func (b *Block) IsCommitted() bool {
	return b.Offset%2 == 0
}

func (bc *BlockCache) ServeHTTP(c http.ResponseWriter, r *http.Request) {
	io.WriteString(c, fmt.Sprintf("<html><body><h1>Block Cache</h1>"))
	defer io.WriteString(c, "</body></html>")

	bc.Lock()
	io.WriteString(c, fmt.Sprintf("<p>Cache size: %d\n", len(bc.cache)))
	io.WriteString(c, fmt.Sprintf("<p>Number of hits: %d\n", bc.nhits))
	io.WriteString(c, fmt.Sprintf("<p>Number of misses: %d\n", bc.nmisses))
	io.WriteString(c, fmt.Sprintf("<p>Number of drops: %d\n", bc.ndrops))
	bc.Unlock()
}
