package navawi

import (
	"errors"
	"fmt"
	"hash/crc32"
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
)

var ErrClosed = errors.New("store is closed")

const (
	CBlack	= iota
	CWhite
)

type Block struct {
	sync.RWMutex		// protects Data
	Offset		uint64	// block offset, if odd not committed to disk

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
	blkref		[]uint64// list of IDs of blocks referenced by an index node
	refs		[]blockRef	// the uncommitted IDs in a block of an application's type; guarded by the block's lock
	dt		DataType	// the type of the block, if it has refs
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
	lru, mru	*Block
	dtypes		map[uint16] DataType	// the applications' types
	nullblk		*Block

	// uncommitted blocks
	ucoffset	uint64	// next odd integer to use as id for uncommitted blocks
	coffset		uint64	// (fake/odd) offset of the last uncommitted block that was committed
	ocoffset	uint64	// oldest fake offset that might be present in an uncommitted block content
	ucfirst, uclast	*Block
	ucsize		uint32	// size of the uncommitted data
	liveblocks	map[uint64] bool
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
}

// A DataType describes the data of an application's files that hold the
// IDs of other files. The store finds the IDs in the data an application
// writes, keeps the files they name, and replaces each uncommitted ID with
// the disk offset its file receives, when the data is committed. The
// application never sees how its data is cut into blocks.
type DataType interface {
	// Id returns the type's number, which the application passes to
	// Write. It must be below BTRoot and not one of the store's.
	Id() uint16

	// Refs returns the offsets, in data, of the IDs that data holds:
	// data is what the application passes to one Write. Each ID must lie
	// whole within the data of the Write that writes it, and an ID is
	// replaced whole or not at all.
	Refs(data []byte) []int

	// IDLen returns the length of an ID as the type writes it. EncodeID
	// writes id into buf, which is IDLen bytes long, and DecodeID reads
	// it back. An ID's encoding depends on the ID alone, so that the
	// store can rewrite it without touching the bytes around it.
	IDLen() int
	EncodeID(id uint64, buf []byte)
	DecodeID(buf []byte) uint64
}

// A blockRef is a part of an uncommitted ID that a block of an
// application's type holds: the bytes [off, off+n) of the block's data are
// the bytes [skip, skip+n) of the encoded ID of target. An ID can lie
// across two blocks; each block holds its part, and its commit replaces
// that part with the same part of the target's disk offset.
type blockRef struct {
	off, skip, n	int
	target		uint64
}

// refsIn returns the parts of the IDs that lie in the bytes [off, off+n) of
// b's data, cut to that range and placed relative to off.
func (b *Block) refsIn(off, n int) []blockRef {
	if b==nil {
		return nil
	}

	b.RLock()
	defer b.RUnlock()
	return clipRefs(b.refs, off, n)
}

// clipRefs returns the parts of refs that lie in [off, off+n), placed
// relative to off.
func clipRefs(refs []blockRef, off, n int) []blockRef {
	var c []blockRef

	for _, r := range refs {
		start, end := r.off, r.off+r.n
		if start < off {
			start = off
		}

		if end > off+n {
			end = off+n
		}

		if start < end {
			c = append(c, blockRef{start-off, r.skip+start-r.off, end-start, r.target})
		}
	}

	return c
}

// isNode reports whether blktype is that of an index node.
func isNode(blktype uint16) bool {
	return blktype>=BTNode1 && blktype<=BTNode7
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
	bc.liveblocks = make(map[uint64] bool)
	bc.maxucsize = conf.Maxuncommitted
	bc.committime = conf.Committime
	bc.commitchan = make(chan chan error)
	bc.done = make(chan bool)
	bc.exited = make(chan bool)
	bc.dtypes = make(map[uint16] DataType)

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
		bc.Unlock()
		if err==nil {
			err = bc.commit(force)
			if err!=nil {
				bc.Lock()
				bc.err = err
				bc.Unlock()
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

func (bc *BlockCache) RegisterDataType(dt DataType) bool {
	id := dt.Id()
	if id >= BTRoot || id==BTData || id==BTUnknown || id==BTHole || isNode(id) || dt.IDLen() <= 0 {
		return false
	}

	bc.Lock()
	defer bc.Unlock()
	if bc.dtypes[id]!=nil {
		return false
	}

	bc.dtypes[id] = dt
	return true
}

// dataType returns the application's type numbered id, or nil if there is
// none.
func (bc *BlockCache) dataType(id uint16) DataType {
	bc.Lock()
	defer bc.Unlock()
	return bc.dtypes[id]
}

// The checksum of a block, given its raw content: header and data.
func blockChecksum(raw []byte) uint32 {
	c := crc32.Update(0, crcTable, raw[0:8])
	return crc32.Update(c, crcTable, raw[BTHeaderSize:])
}

// reads a block from the disk and parses the header
func (bc *BlockCache) readBlock(offset uint64, b *Block) error {
	debug("BlockCache.readBlock offset %d\n", offset)
	b.Offset = offset
	hdr, err := bc.dc.ReadAll(offset, BTHeaderSize)
	if err!=nil {
		return err
	}

//	debug("BlockCache.readBlock: offset %v header %v\n", offset, hdr)
	magic, p := gint32(hdr)
	if magic != BTMagic {
//		var str *string
//		*str = "boo"
		return errors.New(fmt.Sprintf("invalid block header: offset %d %x instead of %x", offset, magic, BTMagic))
	}

	b.Length, p = gint16(p)
	b.blktype, p = gint16(p)
	csum, _ := gint32(p)
	b.raw, err = bc.dc.ReadAll(offset, uint32(b.Length) + BTHeaderSize)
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
		err = bc.readBlock(offset, b)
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
		err = bc.readBlock(offset, b)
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
	bc.ucsize += uint32(b.Length + b.Length%2) + BTHeaderSize
	b.blkref = blkref
	if live {
		bc.liveblocks[b.Offset] = true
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

// Store all blocks from the array atomically, making the root ones live
func (bc *BlockCache) StoreBlocks(bs []*Block) error {
	bc.Lock()
	defer bc.Unlock()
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
	for offset, _ := range bc.liveblocks {
		b := bc.cache[offset]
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

			bc.ucsize -= uint32(b.Length + b.Length%2 + BTHeaderSize)
		}

		b.color = CBlack
		b = bnext
	}

	return nil
}

// called with bc lock held
func (bc *BlockCache) mark(b *Block) error {
	if b==nil || b.color == CWhite || b.Offset%2 == 0 {
		return nil
	}

	b.color = CWhite
	if isNode(b.Type()) {
		if b.blkref==nil {
			// it is safe to access the data without locking, mark is called in the same thread as commit
			b.blkref = nodeFiles(b.Data)
		}

		for _, id := range b.blkref {
			if err := bc.markRef(b, id); err!=nil {
				return err
			}
		}

		return nil
	}

	// Only the commit, in this goroutine, changes refs once the block is
	// stored.
	for _, r := range b.refs {
		if err := bc.markRef(b, r.target); err!=nil {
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

// commitNode replaces the uncommitted IDs in the index node data with
// their disk offsets. It returns false if one has none.
func (bc *BlockCache) commitNode(data []byte) bool {
	n := len(data) / BTEntrySize
	for i := 0; i < n; i++ {
		ent := data[i*BTEntrySize:(i+1)*BTEntrySize]
		bid, _ := gint64(ent)
		if (bid%2) == 1 {
			cb, err := bc.Get(bid)
			if err!=nil || !cb.IsCommitted() {
				return false
			}

			pint64(cb.Offset, ent)
		}
	}

	return true
}

// commitRefs replaces the parts of uncommitted IDs that b holds with the
// same parts of their disk offsets. It returns false if one has none.
// The caller holds b's lock.
func (bc *BlockCache) commitRefs(b *Block) bool {
	enc := make([]byte, b.dt.IDLen())
	for _, r := range b.refs {
		cb, err := bc.Get(r.target)
		if err!=nil || !cb.IsCommitted() {
			return false
		}

		b.dt.EncodeID(cb.Offset, enc)
		copy(b.Data[r.off:r.off+r.n], enc[r.skip:r.skip+r.n])
	}

	return true
}

// called with bc lock held
func (bc *BlockCache) removeUncommitted(c1 uint64) {
	for offset, _ := range bc.ucache {
		if offset < c1 && !bc.liveblocks[offset] {
			delete(bc.ucache, offset)
		}
	}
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
	minsz := uint32(bc.ucfirst.Length)
	minsz += minsz%2 + BTHeaderSize
	frag, err := bc.sm.AllocFragment(minsz, bc.ucsize)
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
		m := uint32(b.Length)
		m += m%2
		if n+m+BTHeaderSize > count {
			break
		}

//		debug("BlockCache.commit %d (%d) --> %d (%d)\n", b.Offset, b.coffset, offset, b.Length)
		bc.coffset = b.Offset
		// A live mark stays on the uncommitted ID: that is the ID the
		// caller holds, and the mark keeps removeUncommitted from dropping
		// the ucache entry that resolves it.
		bc.ucache[b.Offset] = offset
		delete(bc.cache, b.Offset)
		b.Offset = offset
		bc.cache[b.Offset] = b
		offset += uint64(m) + BTHeaderSize
		n += m + BTHeaderSize
		if c1 > b.coffset {
			c1 = b.coffset
		}
	}

	if b!=nil {
		b.ucprev = nil
		bc.ucfirst = b
		b.ucprev = nil
	} else {
		bc.ucfirst = nil
	}

	if bc.ucfirst == nil {
		bc.uclast = nil
	}
//	debug("BlockCache.commit ucsize %v n %v\n", bc.ucsize, n)
	if n==0 {
		bc.Unlock()
		return errors.New("fragment too small for the first uncommitted block")
	}

	bc.ucsize -= n
	bc.committing = true
	bc.Unlock()

	// now call the commit callbacks (if any) and copy the data
	buf := frag.Data
	p := buf
	for bb:=sb; bb!=b; bb = bb.ucnext {
		// the only place where the content of a block can change
		ok := true
		switch {
		case isNode(bb.Type()):
			bb.Lock()
			ok = bc.commitNode(bb.Data)
			bb.coffset = bc.coffset
			bb.Unlock()

		case len(bb.refs) > 0:
			bb.Lock()
			ok = bc.commitRefs(bb)
			bb.refs = nil
			bb.coffset = bc.coffset
			bb.Unlock()
		}

		if !ok {
			// The block refers to a block that has no disk ID.
			// Writing it would put an ID on the disk that
			// nothing can resolve.
			return errors.New(fmt.Sprintf("block %d refers to an uncommitted block", bb.Offset))
		}

		m := bb.Length
		m += m%2
		copy(p, bb.raw[0:bb.Length + BTHeaderSize])
		pint32(blockChecksum(p[0:bb.Length + BTHeaderSize]), p[8:])
		p = p[m+BTHeaderSize:]
	}

	err = bc.sm.CommitFragment(frag, n)
	if err != nil {
		return err
	}

	// remove uncommitted blocks with odd offsets from the cache
	bc.Lock()
	bc.committing = false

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
	if blktype!=BTData && !isNode(blktype) && bc.dataType(blktype)==nil {
		return nil
	}

	b := new(Block)
	b.raw = make([]byte, length + BTHeaderSize)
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

func (bc *BlockCache) AddLiveBlock(offset uint64) {
	bc.Lock()
//	debug("BlockCache.AddLiveBlock %p\n", b)
	bc.liveblocks[offset] = true
	bc.Unlock()
}

func (bc *BlockCache) RemoveLiveBlock(offset uint64) {
//	debug("Remove live block %p id %d ucid %d\n", b, b.Offset, b.ucid)
	bc.Lock()
	// Leave the ucache entry: uncommitted blocks may still refer to the
	// ID, and removeUncommitted drops it once none can.
	delete(bc.liveblocks, offset)
	bc.Unlock()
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
