package navawi

import (
	"errors"
	"fmt"
	"io"
	"sort"
	"time"
)

// A Mark is what a mark of the store found: the committed blocks that
// are live, which are those that its roots reach. A block is known by the
// disk offset at which it starts.
type Mark struct {
	// Blocks is the number of live blocks. Read is the number of them
	// that the mark read, the index nodes and the leaves of entries,
	// and ReadBytes their size on the disk.
	Blocks    uint64
	Read      uint64
	ReadBytes uint64

	// Time is how long the mark took.
	Time time.Duration

	// Memory is the most that the lists of live blocks took during
	// the mark, in bytes. Dropped is the number of segments whose
	// lists the mark dropped to keep within Config.Markmem. For such
	// a segment the mark has only a count, of the IDs it met that
	// name blocks there: a block that two blocks name is counted
	// twice, in the segment's count and in Blocks.
	Memory  uint64
	Dropped int

	segsz uint64
	limit uint64 // on bytes; 0 is none
	bytes uint64 // the capacity of the lists
	segs  []segMark
}

// What a mark has of a segment.
type segMark struct {
	// Where the live blocks start in the segment, in units of
	// blockAlign bytes; in order, each once, when the mark has ended.
	starts []uint32

	// If dropped is set the mark has no list, and count is the number
	// of IDs met that name blocks of the segment.
	dropped bool
	count   uint64
}

// Mark finds the committed blocks that are live. Its roots are the roots
// that are held, the root table among them, and the root table as the
// last commit recorded it, which is what a crash would leave. A root may
// be uncommitted; the mark then starts from the committed blocks that
// its uncommitted blocks refer to.
//
// The mark reads the index nodes and the leaves of entries that the roots
// reach, and no plain data. It reads the disk itself, and leaves the
// block cache and the disk cache as they are; only a store that has not
// yet counted its segments reads their headers first, through the disk
// cache. Files may be read and
// written while it runs: a block that a root reached when the mark
// began is in the result, whatever happens to the root afterwards, and a
// block written after that may or may not be.
//
// The mark keeps four bytes for each live block, in a list for each
// segment. If Config.Markmem is set, the lists take no more than that:
// when one must grow past it, the mark drops the list of the segment
// with the most live blocks so far and keeps a count for it. Besides the
// lists the mark keeps the set of the blocks it has read, which the
// limit does not cover.
//
// Mark fails if it cannot read a block that it must follow, or if what
// it reads is not the block that the ID names.
func (s *Store) Mark() (*Mark, error) {
	return s.mark(false, nil)
}

// The error of a pass of the collector that was told to stop.
var errStopped = errors.New("the pass of the collector was stopped")

// mark is Mark. If pass is set, the mark begins a pass of the collector:
// the segments that may receive blocks from now on are noted, and the
// result is complete for every other segment. If stop is closed, the
// mark ends with errStopped before it reads another block.
func (s *Store) mark(pass bool, stop <-chan struct{}) (*Mark, error) {
	s.sm.Lock()
	err := s.sm.load()
	nseg := len(s.sm.listed)
	s.sm.Unlock()
	if err != nil {
		return nil, err
	}

	start := time.Now()
	stack, err := s.bc.freeze(pass)
	if err != nil {
		return nil, err
	}

	m := &Mark{segsz: uint64(s.sm.segmentSize()), limit: s.conf.Markmem, segs: make([]segMark, nseg)}
	r := &markReader{disk: s.disk, ahead: BTHeaderSize + uint32(s.conf.Maxblocksz)}
	visited := make(map[uint64]struct{}) // the blocks that hold IDs, once followed
	var b Block
	for len(stack) > 0 {
		id := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if !validID(id) {
			return nil, fmt.Errorf("mark: invalid block ID %#x", id)
		}

		if id&idNoIDs != 0 {
			if err := m.add(id); err != nil {
				return nil, err
			}

			continue
		}

		if _, ok := visited[id]; ok {
			continue
		}

		select {
		case <-stop:
			return nil, errStopped
		default:
		}

		visited[id] = struct{}{}
		if err := m.add(id); err != nil {
			return nil, err
		}

		if err := readBlock(r, id, &b); err != nil {
			return nil, fmt.Errorf("mark: %v", err)
		}

		m.Read++
		m.ReadBytes += uint64(blockSpace(b.Length))
		esize := EntrySize(b.Type())
		if isNode(b.Type()) {
			esize = BTEntrySize
		}

		for data := b.Data; len(data) >= esize; data = data[esize:] {
			child, _ := gint64(data)
			switch {
			case child == IDNull || child == IDInval:
			case child%2 == 1:
				return nil, fmt.Errorf("mark: the committed block %#x refers to the uncommitted block %d", id, child)
			default:
				stack = append(stack, child)
			}
		}
	}

	// A block that two parents name was added twice.
	for i := range m.segs {
		sg := &m.segs[i]
		if sg.dropped {
			m.Blocks += sg.count
			continue
		}

		starts := sg.starts
		sort.Slice(starts, func(i, j int) bool { return starts[i] < starts[j] })
		n := 0
		for i, st := range starts {
			if i == 0 || st != starts[i-1] {
				starts[n] = st
				n++
			}
		}

		sg.starts = starts[:n]
		m.Blocks += uint64(n)
	}

	m.Time = time.Since(start)
	return m, nil
}

// add records that the block with the committed ID id is live.
func (m *Mark) add(id uint64) error {
	offset := idOffset(id)
	seg := offset / m.segsz
	if seg >= uint64(len(m.segs)) {
		return fmt.Errorf("mark: the block ID %#x is past the end of the disk", id)
	}

	sg := &m.segs[seg]
	if sg.dropped {
		sg.count++
		return nil
	}

	if len(sg.starts) == cap(sg.starts) {
		// The list grows much as append would grow it, by a known
		// amount, and only if the limit has room for that.
		n := cap(sg.starts)
		switch {
		case n == 0:
			n = 16
		case n < 256:
			n *= 2
		default:
			n += n / 4
		}

		more := 4 * uint64(n-cap(sg.starts))
		for m.limit != 0 && m.bytes+more > m.limit {
			full := m.fullest(seg)
			m.drop(full)
			if full == seg {
				sg.count++
				return nil
			}
		}

		starts := make([]uint32, len(sg.starts), n)
		copy(starts, sg.starts)
		sg.starts = starts
		m.bytes += more
		if m.bytes > m.Memory {
			m.Memory = m.bytes
		}
	}

	sg.starts = append(sg.starts, uint32((offset-seg*m.segsz)/blockAlign))
	return nil
}

// fullest returns the number of the segment with the longest list, or
// seg, which has a list, if none is longer than its own. A long list
// takes the most memory, and its segment has the least to give a sweep.
func (m *Mark) fullest(seg uint64) uint64 {
	for i := range m.segs {
		if len(m.segs[i].starts) > len(m.segs[seg].starts) {
			seg = uint64(i)
		}
	}

	return seg
}

// drop gives up the list of the segment numbered seg, and keeps its
// length as the segment's count.
func (m *Mark) drop(seg uint64) {
	sg := &m.segs[seg]
	m.bytes -= 4 * uint64(cap(sg.starts))
	sg.count = uint64(len(sg.starts))
	sg.starts = nil
	sg.dropped = true
	m.Dropped++
}

// Segments returns the numbers of the segments that hold live blocks, in
// order. Segment n starts at the disk offset n times the segment size.
func (m *Mark) Segments() []uint64 {
	var segs []uint64
	for i := range m.segs {
		if m.Count(uint64(i)) != 0 {
			segs = append(segs, uint64(i))
		}
	}

	return segs
}

// Count returns the number of live blocks in the segment numbered seg.
// If the mark dropped the segment's list, it is the number of IDs met
// that name blocks there, which is no less.
func (m *Mark) Count(seg uint64) int {
	if seg >= uint64(len(m.segs)) {
		return 0
	}

	if sg := &m.segs[seg]; sg.dropped {
		return int(sg.count)
	}

	return len(m.segs[seg].starts)
}

// Starts returns the disk offsets at which the live blocks of the segment
// numbered seg start, in order. It returns false if the mark dropped the
// segment's list: the segment has live blocks, and the mark cannot tell
// where.
func (m *Mark) Starts(seg uint64) ([]uint64, bool) {
	if seg >= uint64(len(m.segs)) {
		return nil, true
	}

	sg := &m.segs[seg]
	if sg.dropped {
		return nil, false
	}

	offsets := make([]uint64, len(sg.starts))
	for i, st := range sg.starts {
		offsets[i] = seg*m.segsz + uint64(st)*blockAlign
	}

	return offsets, true
}

// IsLive reports whether the block with the committed ID id is live. It
// reports true for any block of a segment whose list the mark dropped:
// the block may be live.
func (m *Mark) IsLive(id uint64) bool {
	offset := idOffset(id)
	seg := offset / m.segsz
	if seg >= uint64(len(m.segs)) {
		return false
	}

	sg := &m.segs[seg]
	if sg.dropped {
		return true
	}

	st := uint32((offset - seg*m.segsz) / blockAlign)
	i := sort.Search(len(sg.starts), func(i int) bool { return sg.starts[i] >= st })
	return i < len(sg.starts) && sg.starts[i] == st
}

// freeze returns the committed IDs from which a mark starts: the root
// table of the last commit, and the roots that are held, where they are
// committed, and otherwise the committed IDs that their uncommitted
// blocks refer to. It returns while no commit
// is under way, so that every block with a committed ID is on the disk.
// If pass is set, it tells the allocator that a pass of the collector
// begins here.
func (bc *BlockCache) freeze(pass bool) ([]uint64, error) {
	bc.Lock()
	defer bc.Unlock()

	// The blocks of a commit under way have their disk IDs and may not
	// be on the disk yet. Wait for it.
	for bc.err == nil && bc.committing {
		bc.commitdone.Wait()
	}

	if bc.err != nil {
		return nil, bc.err
	}

	// No commit is under way and the lock is held, so no uncommitted
	// block changes, and no block is written.
	if pass {
		bc.sm.startPass()
		bc.garbage = false
		bc.passing = true
	}

	var frozen []uint64
	seen := make(map[*Block]bool)
	var walk func(id uint64) error
	walk = func(id uint64) error {
		if id == IDNull || id == IDInval {
			return nil
		}

		if id%2 == 0 {
			frozen = append(frozen, id)
			return nil
		}

		b := bc.cache[id]
		if b == nil {
			// committed since the caller received the ID
			cid := bc.ucache[id]
			if cid == 0 {
				return fmt.Errorf("mark: uncommitted block %d not found", id)
			}

			frozen = append(frozen, cid)
			return nil
		}

		if seen[b] {
			return nil
		}

		seen[b] = true
		esize := EntrySize(b.Type())
		if isNode(b.Type()) {
			esize = BTEntrySize
		}

		if esize == 0 {
			return nil
		}

		for data := b.Data; len(data) >= esize; data = data[esize:] {
			child, _ := gint64(data)
			if err := walk(child); err != nil {
				return err
			}
		}

		return nil
	}

	for id := range bc.liveblocks {
		if err := walk(id); err != nil {
			return nil, err
		}
	}

	// A crash returns the store to its last commit, whose root table
	// may name files that the root table in memory no longer does.
	// Nobody holds that table. With no commit under way, it is the
	// newest that has a disk ID.
	if err := walk(bc.roottab); err != nil {
		return nil, err
	}

	return frozen, nil
}

// A markReader reads blocks from the disk for the mark, past the caches.
// readBlock asks for a block's header and then for the whole block; the
// reader reads ahead bytes for the first, which serve the second if the
// block is no longer than an index node.
type markReader struct {
	disk   Disk
	ahead  uint32
	offset uint64 // where buf was read
	buf    []byte
}

func (r *markReader) ReadAll(offset uint64, count uint32) ([]byte, error) {
	if offset != r.offset || uint32(len(r.buf)) < count {
		n := count
		if n < r.ahead {
			n = r.ahead
		}

		if uint32(cap(r.buf)) < n {
			r.buf = make([]byte, n)
		}

		// The read ahead may run past the end of the disk.
		r.buf = r.buf[:n]
		got, err := r.disk.ReadAt(r.buf, int64(offset))
		r.buf = r.buf[:got]
		r.offset = offset
		if uint32(got) < count {
			if err == nil || err == io.EOF {
				err = errors.New("short read")
			}

			return nil, fmt.Errorf("read of %d bytes at offset %d: %v", count, offset, err)
		}
	}

	return r.buf[:count], nil
}
