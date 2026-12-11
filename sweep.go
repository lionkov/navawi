package navawi

import (
	"fmt"
	"sort"
)

// A Collection is the result of a pass of the garbage collector.
type Collection struct {
	// Mark is the mark that the pass began with.
	Mark *Mark

	// Swept is the number of segments whose free lists the pass wrote,
	// Blocks the number of free blocks on those lists, and Listed
	// their bytes. Gained is how much more those lists hold than they
	// did before.
	Swept  int
	Blocks int
	Listed uint64
	Gained uint64

	// Stranded is the bytes of the swept segments that no live block
	// covers and that are in gaps too small to list.
	Stranded uint64
}

// A segment's part of a pass: the free blocks to put on its list, and
// their bytes.
type sweep struct {
	seg    uint64
	blocks []extent
	free   uint32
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
// A crash during a pass loses no data. It can leave the space of a
// segment off the lists until the next pass.
func (s *Store) Collect() (*Collection, error) {
	s.gc.Lock()
	defer s.gc.Unlock()
	c, err := s.collect()

	// What a pass that failed would have found is still to be found.
	// One that ended tells the writers how much is free.
	s.bc.Lock()
	if err != nil {
		s.bc.garbage = true
	} else {
		s.bc.free, s.bc.freeKnown = s.sm.freeBytes()
	}
	s.bc.Unlock()
	return c, err
}

// collect is Collect. The caller holds s.gc.
func (s *Store) collect() (*Collection, error) {
	sm := s.sm
	m, err := s.mark(true)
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
		// Without the list of a segment's live blocks, nothing in
		// the segment can be called free.
		starts, ok := m.Starts(seg)
		if !ok || !sm.beginSweep(seg) {
			continue
		}

		gaps, err := s.gaps(r, seg, starts)
		if err != nil {
			sm.endSweep(seg, false, 0)
			for _, sw := range sweeps {
				sm.endSweep(sw.seg, false, 0)
			}

			return nil, fmt.Errorf("sweep of segment %d: %v", seg, err)
		}

		sw := sweep{seg: seg}
		for _, g := range gaps {
			if n := g.end - g.start; n >= uint64(sm.mingap) {
				sw.blocks = append(sw.blocks, g)
				sw.free += uint32(n)
			} else {
				c.Stranded += n
			}
		}

		// Gaps only grow, so a list as long as the one on the disk
		// is the one on the disk.
		sm.Lock()
		same := sw.free == sm.listed[seg]
		sm.Unlock()
		if same {
			sm.endSweep(seg, false, 0)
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
			sm.endSweep(sw.seg, wrote, sw.free)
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
		if _, err = sm.writeList(sw.seg*sm.segsz, sw.blocks); err != nil {
			break
		}

		c.Swept++
		c.Blocks += len(sw.blocks)
		c.Listed += uint64(sw.free)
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
