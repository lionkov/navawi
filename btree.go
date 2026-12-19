package navawi

import (
	"errors"
	"fmt"
	"sync/atomic"
)

const (
	BTEntrySize	= 16
	BTMaxLevels	= 8
)

type BTEntry struct {
	block	uint64	// block that describes the subtree this entry is root of (0 == hole)
	size	uint64	// size of all data that is defined by the subtree
}

type BTPath struct {
	bc	*BlockCache
	levels	int
	entries	[BTMaxLevels] BPathEntry
}

type BPathEntry struct {
	*Block
	pos		uint64		// current entry in the block (if not leaf)
	entnum		int		// number of entries (if not leaf)
	start, end	uint64		// offset of the beginning of the entry
}

func search(base uint64, offset uint64, data []byte) (pos int, start, end uint64) {
	pos = 0
	start = base
	end = base
	nent := len(data) / BTEntrySize
	for pos=0; pos < nent-1; pos++ {
		sz, _ := gint64(data[pos*BTEntrySize+8:])
		end = start + sz
		if offset <= end {
//			debug("search: offset %d pos %d start %d end %d\n", offset, pos, start, end)
			return
		}

		start = end
	}

	// last element
	sz, _ := gint64(data[pos*BTEntrySize+8:])
	end = start + sz
//	debug("search: offset %d pos %d start %d end %d\n", offset, pos, start, end)
	return
}

func (s *Store) find(root uint64, offset uint64) (bp *BTPath, err error) {
	var b *Block
	var pos int
	var end uint64

	bc := s.bc
	bp = new(BTPath)
	bp.bc = bc
	if root==0 {
		// empty file
//		bp.entries[0].pos = offset
		return bp, nil
	}

	b, err = bc.GetRoot(root)
	if err!=nil {
		bc.Unref(b)
		return nil, err
	}

	if !b.IsRoot() {
		return nil, errors.New("not root")
	}

//	debug("Root level %d %v\n", b.Level(), b.Data)
	start := uint64(0)
	bp.levels = b.Level() + 1
//	debug("levels: %v\n", bp.levels)
	for l := bp.levels - 1; l >= 0; l-- {
		e := &bp.entries[l]
		e.Block = b
		if l==0 {
//			debug("levels ------------------ %d\n", bp.levels)
			if bp.levels>1 {
				e.start = bp.entries[l+1].start
			} else {
				e.start = 0
			}

			if b!=nil {
				e.end = e.start + uint64(len(e.Data))
			} else {
				e.end = bp.entries[l+1].end
			}

			e.pos = offset - e.start
			if e.pos > e.end-e.start {
				e.pos = e.end - e.start
			}

//			if e.Block!=nil {
//				debug("********** pos %d len %d start %d end %d offset %d\n", e.pos, len(e.Data), e.start, e.end, offset)
//			} else {
//				debug("********** hole pos %d start %d end %d offset %d\n", e.pos, e.start, e.end, offset)
//			}
			break
		}

		e.entnum = len(b.Data) / BTEntrySize
		b.RLock()
		pos, start, end = search(start, offset, b.Data)
//		debug("find: level %d pos %d start %d end %d\n", l, pos, start, end)
		e.pos = uint64(pos)
		e.start = start
		e.end = end

		blk := uint64(0)
		if b!=nil {
			blk, _ = gint64(b.Data[pos*BTEntrySize:])
		}
		b.RUnlock()

		if blk==0 {
			b = nil
			continue
		}

		b, err = bc.getChild(b, uint64(pos)*BTEntrySize, blk)
		if err!=nil {
			for i:=0; i<BTMaxLevels; i++ {
				if bp.entries[i].Block != nil {
					bc.Unref(bp.entries[i].Block)
				}
			}

			return nil, err
		}
	}

	return
}

// Moves the specified BTPath to the next block on the specified level, returns false if end of file
// After the call, entries below the specified level are not up-to-date
func (bp *BTPath) next(level int) (bool, error) {
	var l int

	bc := bp.bc

	for l = level + 1; l < bp.levels; l++ {
		e := &bp.entries[l]

		if int(e.pos+1) < e.entnum {
			break
		}
	}

	if l >= bp.levels {
		// end of file
		return false, nil
	}

	e := &bp.entries[l]
	e.pos++
//	debug("BTPath.next l %d e.pos %d e.entnum %d len %d\n", l, e.pos, e.entnum, len(e.Data))
	e.RLock()
	blk, p := gint64(e.Data[e.pos*BTEntrySize:])
	sz, _ := gint64(p)
	e.RUnlock()
//	debug("BTPath.next blk %v sz %v\n", blk, sz)
	e.start = e.end
	e.end = e.start + sz
	for ; l > level; l-- {
		e := &bp.entries[l - 1]
		if blk==0 {
			// hole
			e.Block = nil
			e.pos = 0
			e.start = bp.entries[l].start
			e.end = e.start + sz
		} else {
			b, err := bc.getChild(bp.entries[l].Block, bp.entries[l].pos*BTEntrySize, blk)
			if err!=nil {
				return false, err
			}

			bc.Unref(e.Block)
			e.pos = 0
			e.entnum = len(b.Data) / BTEntrySize
			if l>1 {
				b.RLock()
				blk, p = gint64(b.Data)
				sz, _ = gint64(p)
				b.RUnlock()
			}

			// The first entry of the block begins where the entry
			// above it does. The entry at this level before the
			// step may be out of date, and is not asked.
			e.start = bp.entries[l].start
			e.end = e.start + sz
			e.Block = b
		}

//		debug("BTPath.next level %d start %v end %v\n", l - 1, e.start, e.end)
	}

	return true, nil
}

// Size of the next data block, 0 if hole or the end of the file
// Doesn't change the specified BTPath
func (bp *BTPath) nextSize(level int) (int, error) {
	var l int

	bc := bp.bc

	for l = level + 1; l < bp.levels; l++ {
		e := &bp.entries[l]

		if int(e.pos+1) < e.entnum {
			break
		}
	}

	if l >= bp.levels {
		// end of file
		return 0, nil
	}

	e := &bp.entries[l]
	e.RLock()
	blk, p := gint64(e.Data[(e.pos+1)*BTEntrySize:])
	sz, _ := gint64(p)
	e.RUnlock()
//	debug("nextSize: level %d pos %d entnum %d sz %d\n", l, e.pos, e.entnum, sz)

	// where blk was read: in the block pb, at the offset poff of its data
	pb, poff := e.Block, (e.pos+1)*BTEntrySize
	for ; l>level+1; l-- {
		b, err := bc.getChild(pb, poff, blk)
		if err!=nil {
//			debug("nextSize: error %v\n", err)
			return 0, err
		}

		b.RLock()
		blk, p = gint64(b.Data)
		sz, _ = gint64(p)
		b.RUnlock()
		bc.Unref(b)
		pb, poff = b, 0
	}

	if l > 0 {
		b, err := bc.getChild(pb, poff, blk)
		if err!=nil {
			return 0, err
		}

		sz = uint64(len(b.Data))
		bc.Unref(b)
	} else if blk==0 {
		sz = 0
	}

	return int(sz), nil
}

// Moves the specified BTPath to the previous data block, returns false if beginning of file.
// Entries below the specified level are not up-to-date after the call
func (bp *BTPath) prev(level int) (bool, error) {
	var l int

	bc := bp.bc

	// find the first useful entry
	for l = level + 1; l < bp.levels; l++ {
//		debug("prev: finding the first useful entry l %d pos %d\n", l, bp.entries[l].pos)
		if bp.entries[l].pos>0 {
			break
		}
	}

	if l >= bp.levels {
		// beginning of the file
//		debug("prev: 1 pos %d\n", bp.entries[level].pos)
		return false, nil
	}

	e := &bp.entries[l]
	e.pos--
	e.RLock()
	blk, p := gint64(e.Data[e.pos*BTEntrySize:])
	sz, _ := gint64(p)
	e.RUnlock()
	e.end = e.start
	e.start -= sz
//	debug("prev: l %d bp.levels %d pos %d blk %d sz %d\n", l, bp.levels, e.pos, blk, sz)

	for ; l > level; l-- {
		e := &bp.entries[l - 1]
//		opos := e.pos
		if blk==0 {
			// hole
			e.Block = nil
			e.pos = 0
			e.start = bp.entries[l].start
			e.end = e.start + sz
		} else {
			b, err := bc.getChild(bp.entries[l].Block, bp.entries[l].pos*BTEntrySize, blk)
			if err!=nil {
				return false, err
			}

			bc.Unref(e.Block)
			e.Block = b
			e.entnum = len(b.Data) / BTEntrySize
			if l > 1 {
				// The last entry of the block ends where the
				// entry above it does.
				e.pos = uint64(len(b.Data) / BTEntrySize - 1)
				b.RLock()
				blk, p = gint64(b.Data[e.pos*BTEntrySize:])
				sz, _ = gint64(p)
				b.RUnlock()
				e.end = bp.entries[l].end
				e.start = e.end - sz
			} else {
				e.pos = 0
				e.start = bp.entries[l].start
				e.end = e.start + uint64(b.Length)
			}
		}

//		debug("prev: level %d old pos %d pos %d\n", l - 1, opos, e.pos)
	}

//	debug("prev: 2 pos %d\n", bp.entries[level].pos)
	return true, nil
}

// Size of the previous data block. 0 if hole or beginning of file
// Doesn't change the specified BTPath
func (bp *BTPath) prevSize(level int) (int, error) {
	var l int

	bc := bp.bc

//	debug("prevSize: level %d\n", level)
	// find the first useful entry
	for l = level + 1; l < bp.levels; l++ {
		if bp.entries[l].pos>0 {
			break
		}
	}

	if l >= bp.levels {
		// beginning of the file
//		debug("prevSize: beginning of file\n")
		return 0, nil
	}

	e := &bp.entries[l]
	pos := e.pos - 1
	e.RLock()
	blk, p := gint64(e.Data[pos*BTEntrySize:])
	sz, _ := gint64(p)
	e.RUnlock()

//	debug("prevSize: l %d bp.levels %d pos %d blk %d sz %d\n", l, bp.levels, pos, blk, sz)
	// where blk was read: in the block pb, at the offset poff of its data
	pb, poff := e.Block, pos*BTEntrySize
	for ; l > level+1; l-- {
		b, err := bc.getChild(pb, poff, blk)
		if err!=nil {
//			debug("prevSize: error %v\n", err)
			return 0, err
		}

		if l > 1 {
			en := len(b.Data) / BTEntrySize
			b.RLock()
			blk, p = gint64(b.Data[(en - 1)*BTEntrySize:])
			sz, _ = gint64(p)
			b.RUnlock()
			pb, poff = b, uint64(en - 1)*BTEntrySize
		}

		bc.Unref(b)
	}

	if l > 0 {
		b, err := bc.getChild(pb, poff, blk)
		if err!=nil {
			return 0, err
		}

		sz = uint64(len(b.Data))
		bc.Unref(b)
	} else if blk==0 {
		sz = 0
	}
 
//	debug("prevSize blk %d\n", blk)
	return int(sz), nil
}

func (bp *BTPath) isStartOfFile(level int) bool {
	for level++; level < bp.levels; level++ {
//		debug("isStartOfFile level %d pos %d start %d end %d\n", level, bp.entries[level].pos, bp.entries[level].start, bp.entries[level].end)
		if bp.entries[level].pos != 0 {
			return false
		}
	}

	return true
}

// isLast reports whether the block that the path is at on the level is the
// last of the file on that level: its entry is the last of the node above
// it, and so at every level above.
func (bp *BTPath) isLast(level int) bool {
	for level++; level < bp.levels; level++ {
//		debug("isLast level %d pos %d entnum %d\n", level, bp.entries[level].pos, bp.entries[level].entnum)
		if int(bp.entries[level].pos)+1 < bp.entries[level].entnum {
			return false
		}
	}

	return true
}

// isEndOfFile reports whether the path is at the end of the file: at the
// end of its last leaf or hole.
func (bp *BTPath) isEndOfFile() bool {
	if bp.entries[0].pos < bp.entries[0].end - bp.entries[0].start {
		return false
	}

	return bp.isLast(0)
}

func (bp *BTPath) clone() *BTPath {
	nbp := new(BTPath)
	*nbp = *bp
	for i:= 0; i<bp.levels; i++ {
		e := &bp.entries[i]
		if e.Block!=nil {
			bp.bc.Ref(e.Block)
		}
	}

	return nbp
}

func (bp *BTPath) seek(offset uint64) error {
	var l int
	var end uint64

	bc := bp.bc

	e := &bp.entries[0]
	if e.start<offset && e.end>offset {
		e.pos = offset - e.start
		return nil
	}

	for l=1; l < bp.levels; l++ {
		e = &bp.entries[l]
		if e.Block == nil {
			continue
		}

		if e.start<offset && e.end>offset {
			break
		}
	}

//	debug("BTPath.seek l %v bp.levels %v\n", l, bp.levels)
	base := uint64(0)
	if l < bp.levels {
		base = bp.entries[l].start
	}

	b := bp.entries[l-1].Block
	for l--; l >= 0; l-- {
		var pos int

		e = &bp.entries[l]
		e.Block = b
		if l==0 {
//			debug("BTPath.seek l 0 start %d pos %d\n", e.start, e.pos)
			if bp.levels>0 {
				e.start = bp.entries[l+1].start
				e.end = bp.entries[l+1].end
			} else {
				e.start = 0
				if e.Block != nil {
					e.end = e.start + uint64(e.Length)
				} else {
					e.end = 0
				}
			}

			e.pos = offset - e.start
//			if e.Block!=nil {
//				if e.pos > uint64(len(e.Data)) {
//					debug("######## pos %d len %d start %d end %d offset %d\n", e.pos, len(e.Data), e.start, e.end, offset)
//				}
//			} else {
//				debug("######## hole pos %d start %d end %d offset %d\n", e.pos, e.start, e.end, offset)
//			}

			break
		}

		if b==nil {
			e.pos = 0
			e.start = bp.entries[l+1].start
			continue
		}

		e.entnum = len(b.Data) / BTEntrySize
		pos, base, end = search(base, offset, e.Data)
//		debug("BTPath.seek pos %d base %d end %d\n", pos, base, end)
		e.pos = uint64(pos)
		e.start = base
		e.end = end
		if pos < e.entnum {
			b.RLock()
			blk, _ := gint64(b.Data[pos*BTEntrySize:])
			b.RUnlock()
			if blk!=0 {
				var err error

//				debug("BTPath.seek: %d get %d\n", b.Offset, blk)
				b, err = bc.getChild(b, uint64(pos)*BTEntrySize, blk)
				if err!=nil {
					return err
				}
			} else {
				b = nil
			}
		} else {
			b = nil
		}

	}

	return nil
}

func (bp *BTPath) Release() {
	for i:=0; i<bp.levels; i++ {
		bp.bc.Unref(bp.entries[i].Block)
		bp.entries[i].Block = nil
	}
}

// returns the total size of the block.
// if level==0 returns the length of the block
// if level > 0 reads the sizes of all blocks and returns the total
func blockSize(b *Block) uint64 {
	if b.Level() == 0 {
		return uint64(len(b.Data))
	}

	total := uint64(0)
	b.RLock()
	for p:=b.Data; len(p) >= BTEntrySize; {
		var sz uint64

//		debug("blockSize: len(p) %d\n", len(p))
		p = p[8:]		// skip block address
		sz, p = gint64(p)
		total += sz
	}
	b.RUnlock()

//	debug("blockSize: %d %d %v\n", b.Offset, total, b.Data)
	return total
}

// copy data from the multiple []byte slices to a list of blocks of type ctype
func (bc *BlockCache) copyToBlocks(ds [][]byte, bs []*Block, datasz int, ctype uint16, maxblksz int) []*Block {
//	debug("copyToBlocks ds %v datasz %d\n", ds, datasz)
	bnum := datasz / maxblksz
	if datasz%maxblksz != 0 {
		bnum++
	}

	blks := make([]*Block, bnum)
	b := bs[0]
	if b != nil {
		b.RLock()
	}

	for di, bi, dpos, bpos := 0, 0, 0, 0; datasz > 0; {
		if ds[di] == nil || len(ds[di]) == 0 {
			if b != nil {
				b.RUnlock()
				b = nil
			}

			di++
			if di < len(bs) {
				b = bs[di]
				if b != nil {
					b.RLock()
				}
			} else {
				b = nil
			}

			continue
		}

		if blks[bi] == nil {
			sz := datasz
			if sz > maxblksz {
				sz = maxblksz
			}

			blks[bi] = bc.NewBlock(ctype, false, uint16(sz))
			bpos = 0
		}

		m := copy(blks[bi].Data[bpos:], ds[di][dpos:])
		bpos += m

		c := atomic.LoadUint64(&blks[bi].coffset)
		if b!=nil && b.coffset!=0 {
//			debug("block %d data from block %d c %d b.coffset %d\n", blks[bi].Offset, b.Offset, c, b.coffset)
			for (c==0 || b.coffset<c) {
//				debug("block %d replace %d with %d\n", blks[bi].Offset, c, b.coffset)
				if !atomic.CompareAndSwapUint64(&blks[bi].coffset, c, b.coffset) {
					break
				}

				c = atomic.LoadUint64(&blks[bi].coffset)
			}
		}

		if len(blks[bi].Data) <= bpos {
			bi++
		}

		dpos += m
		if len(ds[di]) <= dpos {
			if b != nil {
				b.RUnlock()
			}

			di++
			if di < len(bs) {
				b = bs[di]
				if b != nil {
					b.RLock()
				}
			} else {
				b = nil
			}

			dpos = 0
		}

		datasz -= m
	}

	if b != nil {
		b.RUnlock()
	}

	return blks
}

// Replace the content of (@start, @end) with region @count bytes long, with content @data
// The function creates a file with the changes and returns its ID, which the caller holds
// until it gives the ID to Forget. The caller must hold @root, and every root that an entry
// in @data names; Write fails with ErrNotHeld otherwise. A file that nobody holds is kept
// if its ID is stored in an entry of a file that is kept.
// Write fails with ErrFull, and changes nothing, if the disk has no room for it.
//
// Examples:
// 1) insert 100 bytes at offset 1000
//	write(, 1000, 1000, 100, data)	// len(data) == 100
// 2) insert 100 byte hole at offset 1000
//	write(, 1000, 1000, 100, nil)
// 3) delete 100 bytes at offset 1000
//	write(, 1000, 1100, 0, nil)
// 4) rewrite 100 bytes at offset 1000
//	write(, 1000, 1100, 100, data)	// len(data) == 100
//
func (s *Store) Write(root, start, end uint64, count int, data []byte, ctype uint16) (uint64, error) {
	return s.write(root, start, end, count, data, ctype, false)
}

// write is Write. If tab is set, the file is the root table: the commit
// that writes the new root records it as the root table.
func (s *Store) write(root, start, end uint64, count int, data []byte, ctype uint16, tab bool) (uint64, error) {
	var l int
	var newblocks []*Block
	var rootblk *Block

	bc := s.bc

	// The oldest uncommitted ID in the entries of data, if there is one.
	// The new leaves keep it resolvable until they are committed.
	var keep uint64
	esize := EntrySize(ctype)
	if ctype!=BTData {
		if esize==0 {
			return 0, errors.New(fmt.Sprintf("type %x is not a type of data", ctype))
		}

		var err error
		keep, err = checkEntries(data, esize)
		if err!=nil {
			return 0, err
		}

		// An entry names only a root that the caller holds: any other
		// number may be the ID of no block, of a block that is no
		// root, or of space that has been reused.
		err = bc.checkEntriesHeld(data, esize)
		if err!=nil {
			return 0, err
		}
	}

	debug("Write root %v start %v end %v count %d\n", root, start, end, count)
	sbp, err := s.find(root, start)
	if err != nil {
		return 0, err
	}

	ebp := sbp.clone()
	err = ebp.seek(end)
	if err != nil {
		sbp.Release()
		ebp.Release()
		return 0, err
	}

	// A leaf of entries is cut only between entries.
	if !sbp.entries[0].onEntry() || !ebp.entries[0].onEntry() {
		sbp.Release()
		ebp.Release()
		return 0, errors.New("write cuts an entry")
	}

	grows, replaces := growth(sbp, ebp, start, end, count)

//	debug("** sbp %v\n", sbp)
//	debug("** ebp %v\n", ebp)
	datalen := 0
	if data!=nil {
		datalen = len(data)
	}

	if count < datalen {
		datalen = count
	}

	rholesz := uint64(count - datalen)
	lholesz := uint64(0)
	if sbp.entries[0].end < start {
		// if the start is past end of file, put hole on the left
//		debug("Write: past end of file: start %d end %d start %d\n", sbp.entries[0].start, sbp.entries[0].end, start)
		lholesz = start - sbp.entries[0].end
		start = sbp.entries[0].end
	}

	if sbp.entries[0].Block == nil {
		// if the start is within a hole, recalculate the hole size
//		debug("Write: start within a hole start %d pos %d\n", sbp.entries[0].start, sbp.entries[0].pos)
		lholesz += start - sbp.entries[0].start
		sbp.entries[0].pos = 0
	}

	if ebp.entries[0].Block == nil && ebp.entries[0].end > end {
		// if the end is within a hole, recalculate the hole size
//		debug("Write: end within a hole end %d pos %d\n", ebp.entries[0].end, ebp.entries[0].pos)
		rholesz += ebp.entries[0].end - end
		ebp.entries[0].pos = ebp.entries[0].end - ebp.entries[0].start
	}

	// if we are inserting a hole, merge lhole, hole and rhole
//	debug("first lholesz %v rholesz %v\n", lholesz, rholesz)
	if data==nil {
		lholesz += rholesz
		count = 0
		rholesz = 0
	}

//	debug("second lholesz %v rholesz %v\n", lholesz, rholesz)
	maxblksz := s.conf.Maxdatablocksz
	if esize!=0 {
		// a leaf of entries holds whole entries, and at least one
		maxblksz -= maxblksz%esize
		if maxblksz==0 {
			maxblksz = esize
		}
	}

	// A write of Mincutsz bytes or more of plain data, in place of bytes
	// that the file has, cuts the leaves at its bounds: what remains of a
	// leaf, if it has Mincutsz bytes or more, is left as a leaf of its
	// own, where otherwise it is joined to the data and written with it
	// at every such write. The pieces are apart whether the leaf is
	// committed or not, so that pages written one by one in a leaf
	// before a commit do not make the leaf whole again. A whole leaf of
	// Mincutsz bytes or more beside the data is left alone if it is
	// committed. One that is not is joined as before: writes that follow
	// one another with no commit between them fill their leaves, and
	// nothing is written for it that would not be written anyway.
	//
	// A write that begins at the end of the file replaces nothing and
	// cuts nothing, and it too leaves alone a committed leaf of Mincutsz
	// bytes or more: the last leaf, or the one before it if the last is
	// one that the write joins. A file that is appended to with a commit
	// after each append is then written a leaf of Mincutsz bytes at a
	// time, and not its whole last leaf at each append.
	mincut := s.conf.Mincutsz
	cuts := mincut>0 && ctype==BTData && replaces
	apart := cuts && datalen>=mincut	// pieces of mincut bytes or more are left apart
	// a committed leaf of mincut bytes or more beside the data is left alone
	alone := cuts || mincut>0 && ctype==BTData && sbp.isEndOfFile()

	// one at the level above a leaf that stays: the node there keeps the
	// leaf's entry
	kept := uint64(0)
	for l = 0; l < BTMaxLevels; l++ {
//		debug("Level %d -----------\n", l)
//		debug("sbp %v\n", sbp)
//		debug("ebp %v\n", ebp)
		se := &sbp.entries[l]
		ee := &ebp.entries[l]

		// calculate the total size of the data that will need new entries
		// this includes:
		//	- 0 - data block that is just before the currently overwritten block (if it is too small)
		//	- 1 - data from the block partially overwritten by the new data at the beginning
		//	- 2 - new data
		//	- 3 - data from the block partially overwritten by the new data at the end
		//	- 4 - data block that is just after the currently overwritten block (if it is too small and len(data) == count)
		datasz := 0
		ds := make([][]byte, 5)	// prev-block, left-overwritten, data, right-overwritten, next-block
		bs := make([]*Block, 5)
		ds[2] = data
		if data != nil {
			datasz = len(data)
		}

		// find puts an offset at which a leaf ends in that leaf. If the
		// write joins nothing to the leaf, because the leaf is full, or
		// a hole or data of another type follows it, or the leaf is one
		// that the write leaves alone, the leaf stays as it is, and its
		// entry stays in the node above: a copy of it would be written
		// for nothing. A leaf that is the root has no node above it, and
		// is copied.
		lstay := l==0 && se.Block!=nil && se.pos>0 && se.pos>=uint64(len(se.Data)) && sbp.levels>1 &&
			(lholesz!=0 || ctype!=se.Type() || len(se.Data)>=maxblksz ||
			alone && len(se.Data)>=mincut && sbp.leafCommitted())

		lb := (*Block)(nil)
		lbuf := []byte(nil)
		if se.Block != nil && se.pos + kept > 0 && !lstay {
//			debug("partially overwritten at the beginning: level %d len(e.Data) %d e.start %v e.end %v pos %v\n", l, len(se.Data), se.start, se.end, se.pos)
			lb = se.Block
			if l==0 {
				lbuf = se.Data[0:se.pos]
			} else {
				lbuf = se.Data[0:(se.pos+kept)*BTEntrySize]
			}
		}

		kept = 0
		if lstay {
			kept = 1
		}
//		debug("lbuf %v\n", lbuf)

		// if no hole on the left, combine the left fragment with the data,
		// unless it is a piece that the write cuts off: a whole leaf is not
		if lholesz==0 && se.Block!=nil && ctype==se.Type() &&
			!(apart && l==0 && len(lbuf)>=mincut && len(lbuf)<len(se.Data)) {
			ds[1] = lbuf
			bs[1] = lb
			lbuf = nil
			lb = nil
			datasz += len(ds[1])
		}

		rb := (*Block)(nil)
		rbuf := []byte(nil)
		if ee.Block != nil {
//			debug("partially overwritten at the end: len(e.Data) %d e.start %v e.end %v end %v pos %v\n", len(ee.Data), ee.start, ee.end, end, ee.pos)
			rb = ee.Block
			if l==0 {
				if ee.pos < uint64(len(ee.Data)) {
					rbuf = ee.Data[ee.pos:]
				}
			} else {
				pos := (ee.pos + 1) * BTEntrySize
				if pos < uint64(len(ee.Data)) {
					rbuf = ee.Data[pos:]
				}
			}
		}
//		debug("rbuf %v\n", rbuf)

		// if no hole on the right, combine the right fragment with the data
//		if ee.Block!=nil {
//			debug("level %d rholesz %d ee.Block %p ctype %x ee.Type %x\n", l, rholesz, ee.Block, ctype, ee.Type())
//		} else {
//			debug("level %d rholesz %d ee.Block %p\n", l, rholesz, ee.Block)
//		}
		if rholesz == 0 && ee.Block!=nil && ctype==ee.Type() &&
			!(apart && l==0 && len(rbuf)>=mincut) {
			ds[3] = rbuf
			bs[3] = rb
			rbuf = nil
			rb = nil
			datasz += len(ds[3])
		}

		// A fragment of another type, if one is left, lies between the
		// data and the neighbour: the neighbour does not adjoin the data.
		// Nor does it if the leaf before the data stays.
		if lholesz==0 && lbuf==nil && !lstay {
			ssz, err := sbp.prevSize(l)
			if err!=nil {
				return 0, err
			}

//			debug("prevSize: %d\n", ssz)
			if ssz>0 && ssz<maxblksz {
				sbp.prev(l)
				if l==0 && sbp.entries[l].Block!=nil && (sbp.entries[l].Type()!=ctype ||
					alone && ssz>=mincut && sbp.leafCommitted()) {
					// different content type, or a leaf that the
					// write leaves alone: can't merge
//					debug("can't merge with prev\n")
					sbp.next(l)
				} else {
					ds[0] = sbp.entries[l].Data
					bs[0] = sbp.entries[l].Block
					datasz += len(ds[0])
					start = sbp.entries[l].start
				}
				se = &sbp.entries[l]
			}
		}

		if rholesz==0 && rbuf==nil {
			esz, err := ebp.nextSize(l)
			if err!=nil {
				return 0, err
			}

//			debug("nextSize: %d\n", esz)
			if esz>0 && esz<maxblksz {
				ebp.next(l)
				if l==0 && (ebp.entries[l].Type()!=ctype ||
					alone && esz>=mincut && ebp.leafCommitted()) {
					// different content type, or a leaf that the
					// write leaves alone: can't merge
//					debug("can't merge with next\n")
					ebp.prev(l)
				} else {
					ds[4] = ebp.entries[l].Data
					bs[4] = ebp.entries[l].Block
					datasz += len(ds[4])
					end = ebp.entries[l].start + uint64(len(ds[4]))
				}
				ee = &ebp.entries[l]
			}
		}

//		debug("Write: ds %v\n", ds)
		blks := bc.copyToBlocks(ds, bs, datasz, ctype, maxblksz)
		if l==0 && keep!=0 {
			for _, b := range blks {
				keepID(b, keep)
			}
		}

		bnum := len(blks)
		lblk := (*Block)(nil)
		if lbuf!=nil {
			lblk = bc.NewBlock(lb.Type(), false, uint16(len(lbuf)))
			lb.RLock()
			copy(lblk.Data, lbuf)
			keepIDs(lblk, lb)
			lb.RUnlock()
			bnum++
//			debug("lblk %p\n", lblk)
		}

		if lholesz>0 {
			bnum++
		}

		if rholesz>0 {
			bnum++
		}

		rblk := (*Block)(nil)
		if rbuf!=nil {
			rblk = bc.NewBlock(rb.Type(), false, uint16(len(rbuf)))
			rb.RLock()
			copy(rblk.Data, rbuf)
			keepIDs(rblk, rb)
			rb.RUnlock()
			bnum++
//			debug("rblk %p %v\n", rblk, rblk.Data)
		}

		// a leaf that stays lies before the new blocks: they do not
		// begin the file. They end it if no block follows the one that
		// the end is in: what that block has after the end is among
		// them, whether the end is in a leaf, a hole or a node.
		sof := sbp.isStartOfFile(l) && !lstay
		eof := ebp.isLast(l)
//		debug("bnum %d sof %v eof %v\n", bnum, sof, eof)
		if bnum==1 && sof && eof && len(blks) == 1 {
			rootblk = blks[0]
			break
		} else if bnum==0 && sof && eof {
			return 0, nil
		}

		data = make([]byte, bnum * BTEntrySize)
		p := data
		if lblk != nil {
			// left unmerged data
			newblocks = append(newblocks, lblk)
//			debug("Store block %v type %x %v\n", lblk.Offset, lblk.Type(), lblk.Data)
			p = pint64(lblk.Offset, p)
			p = pint64(blockSize(lblk), p)
		}

		if lholesz > 0 {
			// left hole
			p = pint64(0, p)
			p = pint64(lholesz, p)
			lholesz = 0
		}

		newblocks = append(newblocks, blks...)
		for i:=0; i < len(blks); i++ {
//			debug("Store block %v type %x %v\n", blks[i].Offset, blks[i].Type(), blks[i].Data)
			p = pint64(blks[i].Offset, p)
			p = pint64(blockSize(blks[i]), p)
		}

		if rholesz > 0 {
			// right hole
			p = pint64(0, p)
			p = pint64(rholesz, p)
			rholesz = 0
		}

		if rblk != nil {
			// left unmerged data
			newblocks = append(newblocks, rblk)
//			debug("Store block %v type %x %v\n", rblk.Offset, rblk.Type(), rblk.Data)
			p = pint64(rblk.Offset, p)
			p = pint64(blockSize(rblk), p)
		}

		maxblksz = s.conf.Maxblocksz
		ctype = BTNode1 + uint16(l)
	}

	// now store all the blocks...
	if rootblk == nil {
		return 0, errors.New("file is too big")
	}

	rootblk.SetRoot(true)
	rootblk.tabroot = tab
	newblocks = append(newblocks, rootblk)
//	debug("Store root block %v %p %v\n", rootblk.Offset, rootblk.Data, rootblk.Data)
	// Read the ID before StoreBlocks makes the block visible to the commit
	// goroutine, which may renumber it. StoreBlocks marks this ID live.
	id := rootblk.Offset
	err = bc.StoreBlocks(newblocks, grows)
	if err==errFreeUnknown {
		// the first write since the store was opened
		err = s.countFree()
		if err==nil {
			err = bc.StoreBlocks(newblocks, grows)
		}
	}

	if err==ErrFull {
		err = s.makeRoom(newblocks, grows)
	}

	if err!=nil {
		bc.discard(newblocks, err==ErrFull)
	}

	return id, err
}

func (s *Store) Read(root, offset uint64, data []byte, any bool) (int, error, uint16) {
//	debug("Read root %v offset %v count %v\n", root, offset, len(data))
	bp, err := s.find(root, offset)
	if err!=nil || bp.isEndOfFile() {
		return 0, err, BTHole
	}

	count := 0
	e := &bp.entries[0]
	ctype := uint16(BTHole)
	if e.Block != nil {
		ctype = e.Type()
	}

	for len(data) > 0 {
//		debug("Read: entry start %v end %v pos %v b %p\n", e.start, e.end, e.pos, e.Block)
		n := len(data)
		if n > int(e.end - e.start - uint64(e.pos)) {
			n = int(e.end - e.start - uint64(e.pos))
		}

		if n>0 {
			if e.Block==nil {
//				debug("Hole for %d bytes\n", n)
				for i:=0; i < n; i++ {
					data[i] = 0
				}
				ctype = BTHole
			} else {
//				debug("Data for %d bytes start %d end %d pos %d len %d\n", n, e.start, e.end, e.pos, len(e.Data))
				if int(e.pos)+n > len(e.Data) {
					return 0, errors.New(fmt.Sprintf("short block offset %d pos %d n %d len %d start %d\n", e.Offset, e.pos, n, len(e.Data), e.start)), BTHole
				}

				// A leaf of entries changes in place when its
				// commit, which holds the block's lock, replaces
				// the uncommitted IDs in it. A plain data block
				// never changes once made, and needs no lock.
				if e.Type()!=BTData {
					e.RLock()
					copy(data, e.Data[e.pos:e.pos+uint64(n)])
					e.RUnlock()
				} else {
					copy(data, e.Data[e.pos:e.pos+uint64(n)])
				}
			}

			count += n
			if n==len(data) {
				break
			}

			data = data[n:]
		}

		moved, err := bp.next(0)
		if err!=nil {
			return 0, err, BTUnknown
		}

		if !moved {
			break
		}

		if count==0 {
			// The offset led to the end of a block, and the data
			// starts in this one: its type is the type of the data.
			ctype = e.Type()
			continue
		}

		if n==0 {
			continue
		}

		if e.Block==nil {
			if ctype != BTHole {
				break
			}
		} else if (!any && e.Type() != ctype) {
			break
		}
	}

//	debug("Read: got %d bytes type %x\n", count, ctype)
	return count, nil, ctype
}

func (st *Store) Dump(root uint64, showlevels bool) (string, error) {
	s := fmt.Sprintf("Dump file %d", root)
	bp, err := st.find(root, 0)
	if err!=nil {
		s = fmt.Sprintf("%s\n\tError: %s\n", s, err)
		return s, err
	}

	if showlevels {
		s = fmt.Sprintf("%s levels %d:\nLevel 0\n", s, bp.levels)
	} else {
		s = fmt.Sprintf("%s:\n", s)
	}

	offset := uint64(0)
	for {
		e := &bp.entries[0]
		n := e.end - e.start - uint64(e.pos)
		if e.Block == nil {
			s = fmt.Sprintf("%s\t%06d hole %d\n", s, offset, n)
		} else {
			s = fmt.Sprintf("%s\t%06d data %d blk %d\n", s, offset, n, e.Offset)
		}

		offset += n
		moved, err := bp.next(0)
		if err!=nil {
			s = fmt.Sprintf("%s\tError: %s\n", s, err)
			return s, err
		}

		if !moved {
			break
		}
	}

	s = fmt.Sprintf("%s\t%06d EOF\n", s, offset)

	if !showlevels {
		return s, nil
	}

	lvl := bp.levels
	for l := 1; l < lvl; l++ {
		bp, err := st.find(root, 0)
		if err!=nil {
			s = fmt.Sprintf("%s\tError: %s\n", s, err)
			return s, err
		}
			
		e := &bp.entries[l]
		s = fmt.Sprintf("%sLevel %d\n", s, l)
		for {
			s = fmt.Sprintf("%s\t%06d %d\n", s, e.start, len(e.Data))
			moved, err := bp.next(l)
			if err!=nil {
				s = fmt.Sprintf("%s\tError: %s\n", s, err)
				return s, err
			}

			if !moved {
				break
			}
		}
	}

	return s, nil
}

// getChild returns the block with the ID id, which the caller read in
// the index node p, at the offset off of its data. Between that read and
// this call a commit may have given the block its disk ID, replaced id
// with it in p, and dropped the means of resolving id, which no block
// holds any longer. getChild then reads the ID in p again.
func (bc *BlockCache) getChild(p *Block, off uint64, id uint64) (*Block, error) {
	b, err := bc.Get(id)
	if err!=nil && id%2==1 {
		p.RLock()
		nid, _ := gint64(p.Data[off:])
		p.RUnlock()
		if nid!=id {
			return bc.Get(nid)
		}
	}

	return b, err
}

// nodeFiles returns the IDs of the children that the index node data
// names.
func nodeFiles(data []byte) []uint64 {
	bnum := len(data) / BTEntrySize
	blks := make([]uint64, bnum)
	for i :=0; i < bnum; i++ {
		blks[i], _ = gint64(data[i*BTEntrySize:(i+1)*BTEntrySize])
	}

	return blks
}

// entryFiles returns the uncommitted IDs that the entries of data, each
// esize bytes long, begin with. The result is not nil.
func entryFiles(data []byte, esize int) []uint64 {
	ids := make([]uint64, 0)
	for ; len(data) >= esize; data = data[esize:] {
		if id, _ := gint64(data); id%2 == 1 {
			ids = append(ids, id)
		}
	}

	return ids
}

// checkEntries checks that data, which is to be written as entries of
// esize bytes, is whole entries. It returns the oldest uncommitted ID
// that an entry begins with, or zero if there is none. Whether the IDs
// are those of roots is for checkEntriesHeld.
func checkEntries(data []byte, esize int) (uint64, error) {
	if len(data)%esize != 0 {
		return 0, errors.New(fmt.Sprintf("data of %d bytes is not a whole number of %d-byte entries", len(data), esize))
	}

	keep := uint64(0)
	for off := 0; off < len(data); off += esize {
		id, _ := gint64(data[off:])
		if id%2 == 1 && (keep==0 || id<keep) {
			keep = id
		}
	}

	return keep, nil
}

// onEntry reports whether the position of e in its block is one where the
// block may be cut: any position, unless the block is a leaf of entries,
// which is cut only between entries. A position past the end of the
// block, which a path to an offset past the end of the file has, cuts
// nothing.
func (e *BPathEntry) onEntry() bool {
	if e.Block==nil || e.pos>=uint64(len(e.Data)) {
		return true
	}

	esize := EntrySize(e.Type())
	return esize==0 || e.pos%uint64(esize)==0
}

// growth reports whether a write that puts count bytes in place of the
// bytes from start to end makes its file longer, and whether it replaces
// bytes that the file has. sbp is the path to start
// and ebp the path to end, as find and seek leave them. The part of the
// range past the end of the file holds no bytes to replace, and a start
// past the end adds a hole.
func growth(sbp, ebp *BTPath, start, end uint64, count int) (grows, replaces bool) {
	// A path to an offset past the end of the file stops at the last
	// leaf. find leaves the leaf's end there, and seek a position past
	// the leaf's data.
	rstart := start
	if eof := sbp.entries[0].end; eof < rstart {
		rstart = eof
	}

	rend := end
	e := &ebp.entries[0]
	if e.Block!=nil {
		if n := uint64(len(e.Data)); e.pos > n {
			rend -= e.pos - n
		}
	} else if e.end < rend {
		rend = e.end
	}

	if rend < rstart {
		rend = rstart
	}

	return start-rstart + uint64(count) > rend-rstart, rend > rstart
}

// leafCommitted reports whether the leaf that the path is at had its place
// on the disk when the node above it was written or last committed: the
// ID that the node has for it is then even. A leaf that was committed
// since, while the node was not, is reported as not committed.
func (bp *BTPath) leafCommitted() bool {
	e := &bp.entries[1]
	e.RLock()
	id, _ := gint64(e.Data[e.pos*BTEntrySize:])
	e.RUnlock()
	return id%2==0
}

// keepIDs records that the block nb holds a copy of bytes of b: it keeps
// the IDs that b may hold resolvable while nb is uncommitted, as
// copyToBlocks does. The caller holds b's lock.
func keepIDs(nb, b *Block) {
	if b.coffset!=0 {
		keepID(nb, b.coffset)
	}
}

// keepID records that the block b, not yet committed, may hold the
// uncommitted ID id. A block's coffset is the oldest uncommitted ID it may
// hold, and commits keep every ID from the oldest coffset on resolvable.
func keepID(b *Block, id uint64) {
	for c := atomic.LoadUint64(&b.coffset); c==0 || id<c; c = atomic.LoadUint64(&b.coffset) {
		if atomic.CompareAndSwapUint64(&b.coffset, c, id) {
			break
		}
	}
}

func (bp *BTPath) String() string {
	s := ""
	for l := 0; l<bp.levels; l++ {
		e := &bp.entries[l]
		s = fmt.Sprintf("%s(l%d p%d s%d e%d n%d b%p) ", s, l, e.pos, e.start, e.end, e.entnum, e.Block)
	}

	return s
}
