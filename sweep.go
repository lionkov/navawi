package navawi

import (
	"fmt"
	"sort"
	"time"
)

// A Collection is the result of a pass of the garbage collector.
type Collection struct {
	// Mark is the mark that the pass began with, and Time how long
	// the pass took.
	Mark *Mark
	Time time.Duration

	// Swept is the number of segments whose free lists the pass wrote,
	// Blocks the number of free blocks on those lists, and Listed
	// the bytes in the large ones: those that hold any block, in which
	// the store promises room. Gained is how much more the large ones
	// hold than they did before. Small is the bytes in the others,
	// which take the blocks that fit them.
	Swept  int
	Blocks int
	Listed uint64
	Gained uint64
	Small  uint64

	// Stranded is the bytes of the swept segments that no live block
	// covers and that are in gaps too small to list.
	Stranded uint64

	// Discarded is the bytes of the free blocks on those lists that
	// the pass told the disk of, if Config.Discard is set and the disk
	// is a Discarder: all but their headers.
	Discarded uint64
}

// A segment's part of a pass: the free blocks to put on its list; the
// bytes in the large ones and their number; and the bytes in the small
// ones.
type sweep struct {
	seg    uint64
	blocks []extent
	free   uint32
	count  uint32
	small  uint32
}

// Collect runs a pass of the garbage collector: a mark from the roots
// that are held, and a sweep, which puts on the free list of each
// segment the space that no live block covers. Files may be read and
// written while it runs.
//
// A segment that the allocator writes into during the pass, or that the
// chain of fragments ends in, is left for a later pass. So is a segment
// whose list of live blocks the mark dropped to keep within
// Config.Markmem. A gap smaller than the smallest free block that the
// store uses is not listed.
//
// The pass lets go of the small free blocks that the allocator holds
// away from where it writes, and lists them again.
//
// A crash during a pass loses no data. It can leave the space of a
// segment off the lists until the next pass.
func (s *Store) Collect() (*Collection, error) {
	s.gc.Lock()
	defer s.gc.Unlock()
	return s.pass(nil)
}

// pass runs a pass of the collector. The caller holds s.gc. If stop is
// closed before the pass writes its lists, the pass ends with errStopped
// and has written no list.
func (s *Store) pass(stop <-chan struct{}) (*Collection, error) {
	start := time.Now()
	c, err := s.collect(stop)
	s.bc.passEnded(err)
	if err == nil {
		c.Time = time.Since(start)
		s.bc.countPass(c, stop != nil)
	}

	return c, err
}

// findRoom is for a write or a commit that found no room. It waits for
// the pass of the collector that is under way, if one is, and runs a pass
// if one may find space that the last did not.
func (s *Store) findRoom() error {
	s.gc.Lock()
	defer s.gc.Unlock()
	s.bc.Lock()
	garbage := s.bc.garbage
	s.bc.Unlock()
	if !garbage {
		return nil
	}

	_, err := s.pass(nil)
	return err
}

// collector runs the passes that begin in the background, when a commit
// leaves little room. It returns when s.gcstop is closed, and a pass that
// is under way then stops.
func (s *Store) collector() {
	defer close(s.gcexited)
	for {
		select {
		case <-s.gcstop:
			return
		case <-s.gclow:
		}

		// A pass may have ended since the commit asked for this one.
		s.gc.Lock()
		s.bc.Lock()
		low := s.bc.low()
		s.bc.Unlock()
		if low {
			_, err := s.pass(s.gcstop)
			if err == errStopped {
				err = nil
			}

			// Nobody waits for this pass. If a write comes to
			// need the room, it runs a pass of its own and has
			// the error.
			s.bc.Lock()
			s.bc.passerr = err
			s.bc.Unlock()
		}
		s.gc.Unlock()
	}
}

// collect is the work of a pass.
func (s *Store) collect(stop <-chan struct{}) (*Collection, error) {
	sm := s.sm
	m, err := s.mark(true, stop)
	if err != nil {
		return nil, err
	}

	// A mount follows the chain from the newest checkpoint, through
	// fragments that hold no live block and may lie in a segment that
	// this pass sweeps. With a checkpoint for the present end of the
	// chain, no fragment before it is needed.
	if err = sm.Checkpoint(); err != nil {
		return nil, err
	}

	// The segments with the fewest live blocks have the most to give.
	segs := make([]uint64, len(m.segs))
	for i := range segs {
		segs[i] = uint64(i)
	}
	sort.SliceStable(segs, func(i, j int) bool { return m.Count(segs[i]) < m.Count(segs[j]) })

	c := &Collection{Mark: m}
	r := &markReader{disk: s.disk, ahead: BTHeaderSize}
	var sweeps []sweep
	for _, seg := range segs {
		select {
		case <-stop:
			for _, sw := range sweeps {
				sm.endSweep(sw.seg, false, 0, 0, 0)
			}

			return nil, errStopped
		default:
		}

		// Without the list of a segment's live blocks, nothing in
		// the segment can be called free.
		starts, ok := m.Starts(seg)
		if !ok || !sm.beginSweep(seg) {
			continue
		}

		gaps, err := s.gaps(r, seg, starts)
		if err != nil {
			sm.endSweep(seg, false, 0, 0, 0)
			for _, sw := range sweeps {
				sm.endSweep(sw.seg, false, 0, 0, 0)
			}

			return nil, fmt.Errorf("sweep of segment %d: %v", seg, err)
		}

		sw := sweep{seg: seg}
		for _, g := range gaps {
			if n := g.end - g.start; n >= uint64(sm.floor) {
				sw.blocks = append(sw.blocks, g)
			} else {
				c.Stranded += n
			}
		}
		sw.free, sw.count, sw.small = sm.sizes(sw.blocks)

		// Gaps only grow, so a list as long as the one on the disk
		// is the one on the disk. A list read from the disk does not
		// tell how long it is in small free blocks: one with small
		// free blocks is written again by the first pass after a
		// mount.
		sm.Lock()
		same := sw.free == sm.listed[seg] && sw.small == sm.small[seg]
		sm.Unlock()
		if same {
			sm.endSweep(seg, false, 0, 0, 0)
			continue
		}

		sweeps = append(sweeps, sw)
	}

	// The lists are written in two steps, each made durable for all the
	// segments at once: the headers of the free blocks, and then the
	// records in the segment headers that name the first of them. A
	// crash between the two leaves the old lists, which may run onto
	// the new free blocks; all of that space is free.
	var all []extent
	for _, sw := range sweeps {
		all = append(all, sw.blocks...)
	}
	sort.Slice(all, func(i, j int) bool { return all[i].start < all[j].start })
	s.bc.purge(all)

	done := func(wrote bool) {
		for _, sw := range sweeps {
			sm.endSweep(sw.seg, wrote, sw.free, sw.count, sw.small)
		}
	}
	for _, sw := range sweeps {
		if err = sm.writeFreeBlocks(sw.seg*sm.segsz, sw.blocks); err != nil {
			break
		}
	}
	if err == nil {
		err = s.disk.Sync()
	}
	if err != nil {
		done(false)
		return nil, err
	}

	for _, sw := range sweeps {
		sm.Lock()
		before := sm.listed[sw.seg]
		sm.Unlock()
		if err = sm.writeList(sw.seg*sm.segsz, sw.blocks); err != nil {
			break
		}

		c.Swept++
		c.Blocks += len(sw.blocks)
		c.Listed += uint64(sw.free)
		c.Small += uint64(sw.small)
		if sw.free > before {
			c.Gained += uint64(sw.free - before)
		}
	}
	if err == nil {
		err = s.disk.Sync()
	}
	if err != nil {
		// Some records may be on the disk and some not. The lists
		// in memory stay as they were: they understate what is
		// free, which loses nothing.
		done(false)
		return nil, err
	}

	// The lists are durable, and until endSweep the allocator takes none
	// of them: nothing is written into the free blocks meanwhile, and
	// nothing reads what a free block holds after its header. The disk
	// may forget it. An old list that ran onto these blocks had headers
	// there, which is why the disk is not told before the records are
	// durable.
	if s.discarder != nil {
		for _, e := range all {
			n := e.end - e.start - FBHeaderSize
			if err = s.discarder.Discard(int64(e.start+FBHeaderSize), int64(n)); err != nil {
				// The lists are written, and stand.
				done(true)
				s.passes++
				return nil, fmt.Errorf("discard of %d bytes at offset %d: %w", n, e.start+FBHeaderSize, err)
			}

			c.Discarded += n
		}
	}

	done(true)
	s.passes++
	return c, nil
}

// gaps returns the runs of bytes in the body of the segment with the
// number seg that no live block covers, in order. starts has the
// offsets at which the segment's live blocks start, in order. A block's
// length comes from its own header, which gaps reads through r.
func (s *Store) gaps(r blockReader, seg uint64, starts []uint64) ([]extent, error) {
	var gaps []extent

	pos, end := s.sm.body(seg * s.sm.segsz)
	for _, start := range starts {
		if start < pos {
			return nil, fmt.Errorf("the live block at offset %d starts before offset %d, where the one before it ends", start, pos)
		}

		hdr, err := r.ReadAll(start, BTHeaderSize)
		if err != nil {
			return nil, err
		}

		magic, p := gint32(hdr)
		if magic != BTMagic {
			return nil, fmt.Errorf("no block at offset %d", start)
		}

		length, _ := gint16(p)
		if start > pos {
			gaps = append(gaps, extent{pos, start})
		}

		pos = start + uint64(blockSpace(length))
		if pos > end {
			return nil, fmt.Errorf("the live block at offset %d ends past the segment", start)
		}
	}

	if pos < end {
		gaps = append(gaps, extent{pos, end})
	}

	return gaps, nil
}
