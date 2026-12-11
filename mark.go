package navawi

import (
	"errors"
	"fmt"
	"io"
	"sort"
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

	segsz uint64

	// For each segment that holds live blocks, by its number: where
	// they start in it, in units of blockAlign bytes, in order.
	live map[uint64][]uint32
}

// Mark finds the committed blocks that are live. Its roots are the roots
// that are held, the root table among them, and the root table as the
// last commit recorded it, which is what a crash would leave. A root may
// be uncommitted; the mark then starts from the committed blocks that
// its uncommitted blocks refer to.
//
// The mark reads the index nodes and the leaves of entries that the roots
// reach, and no plain data. It reads the disk itself, and leaves the
// block cache and the disk cache as they are. Files may be read and
// written while it runs: a block that a root reached when the mark
// began is in the result, whatever happens to the root afterwards, and a
// block written after that may or may not be.
//
// Mark fails if it cannot read a block that it must follow, or if what
// it reads is not the block that the ID names.
func (s *Store) Mark() (*Mark, error) {
	return s.mark(false)
}

// mark is Mark. If pass is set, the mark begins a pass of the collector:
// the segments that may receive blocks from now on are noted, and the
// result is complete for every other segment.
func (s *Store) mark(pass bool) (*Mark, error) {
	stack, err := s.bc.freeze(pass)
	if err != nil {
		return nil, err
	}

	m := &Mark{segsz: uint64(s.sm.segmentSize()), live: make(map[uint64][]uint32)}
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
			m.add(id)
			continue
		}

		if _, ok := visited[id]; ok {
			continue
		}

		visited[id] = struct{}{}
		m.add(id)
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
	for seg, starts := range m.live {
		sort.Slice(starts, func(i, j int) bool { return starts[i] < starts[j] })
		n := 0
		for i, st := range starts {
			if i == 0 || st != starts[i-1] {
				starts[n] = st
				n++
			}
		}

		m.live[seg] = starts[:n]
		m.Blocks += uint64(n)
	}

	return m, nil
}

func (m *Mark) add(id uint64) {
	offset := idOffset(id)
	seg := offset / m.segsz
	m.live[seg] = append(m.live[seg], uint32((offset-seg*m.segsz)/blockAlign))
}

// Segments returns the numbers of the segments that hold live blocks, in
// order. Segment n starts at the disk offset n times the segment size.
func (m *Mark) Segments() []uint64 {
	segs := make([]uint64, 0, len(m.live))
	for seg := range m.live {
		segs = append(segs, seg)
	}

	sort.Slice(segs, func(i, j int) bool { return segs[i] < segs[j] })
	return segs
}

// Count returns the number of live blocks in the segment numbered seg.
func (m *Mark) Count(seg uint64) int {
	return len(m.live[seg])
}

// Starts returns the disk offsets at which the live blocks of the segment
// numbered seg start, in order.
func (m *Mark) Starts(seg uint64) []uint64 {
	offsets := make([]uint64, len(m.live[seg]))
	for i, st := range m.live[seg] {
		offsets[i] = seg*m.segsz + uint64(st)*blockAlign
	}

	return offsets
}

// IsLive reports whether the block with the committed ID id is live.
func (m *Mark) IsLive(id uint64) bool {
	offset := idOffset(id)
	seg := offset / m.segsz
	starts := m.live[seg]
	st := uint32((offset - seg*m.segsz) / blockAlign)
	i := sort.Search(len(starts), func(i int) bool { return starts[i] >= st })
	return i < len(starts) && starts[i] == st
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
