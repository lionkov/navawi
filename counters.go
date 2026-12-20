package navawi

import "time"

// Counters are what a store has done since it was opened, for
// measurements. Reads and writes pay nothing for them: they are kept by
// the commits, by the passes of the collector, where a write is made to
// wait or is refused, and by the two caches under the locks that a read
// takes in any case.
type Counters struct {
	// What the commits wrote. A fragment that only leads the chain to
	// another free block is counted. FragmentBytes has the headers and
	// the padding; the checkpoints and the headers of free blocks,
	// which are small, are not in it. Jumps is the number of fragments
	// that the next one did not follow on the disk, so the mean run
	// of a write is FragmentBytes over Jumps+1. Fitted is the number
	// of fragments with blocks that went into small free blocks, in
	// which the store promises no room, and FittedBytes their bytes.
	Fragments     uint64
	FragmentBytes uint64
	Jumps         uint64
	Fitted        uint64
	FittedBytes   uint64

	// The blocks that the commits wrote, and the space on the disk of
	// each kind: plain data, leaves of entries, and index nodes.
	Blocks     uint64
	DataBytes  uint64
	EntryBytes uint64
	NodeBytes  uint64

	// The passes of the collector that ended, those of them that
	// began in the background, the time they took, what their marks
	// read, the bytes they added to the free lists, and the bytes of
	// free blocks that they told the disk of (Config.Discard).
	Passes           uint64
	BackgroundPasses uint64
	PassTime         time.Duration
	MarkReads        uint64
	MarkReadBytes    uint64
	Gained           uint64
	Discarded        uint64
	LastPass         PassCounters

	// Writes that found no room and looked for it, with a commit and
	// perhaps a pass, and the time that took; and those refused in the
	// end. Commits that found no free block and waited for a pass or
	// ran one, and the time that took. A commit so counted may be one
	// that a write so counted asked for.
	WriteWaits     uint64
	WriteWaitTime  time.Duration
	Refused        uint64
	CommitWaits    uint64
	CommitWaitTime time.Duration

	// The committed blocks that were asked of the block cache and
	// were in it, and those that were not and were read. The reads
	// that the disk cache made of the disk, each of
	// Config.Dcacheblksz bytes, those of opening the store among
	// them. The mark and Extents read the disk past both caches and
	// are not counted here.
	BlockHits   uint64
	BlockMisses uint64
	DiskReads   uint64
}

// PassCounters describe one pass of the collector.
type PassCounters struct {
	Background bool
	Time       time.Duration // of the whole pass
	MarkTime   time.Duration // of its mark

	// What the mark found: the live blocks, the segments that hold
	// them, and the segments that hold none; what it read; the memory
	// of its lists, and the lists it dropped.
	LiveBlocks    uint64
	Segments      int
	EmptySegments int
	MarkReads     uint64
	MarkReadBytes uint64
	MarkMemory    uint64
	Dropped       int

	// What the sweep did, as in Collection.
	Swept    int
	Blocks   int
	Listed   uint64
	Gained   uint64
	Small    uint64
	Stranded uint64
}

// Counters returns the store's counters.
func (s *Store) Counters() Counters {
	s.bc.Lock()
	c := s.bc.cnt
	c.BlockHits, c.BlockMisses = s.bc.nhits, s.bc.nmisses
	s.bc.Unlock()
	s.dc.Lock()
	c.DiskReads = s.dc.nreads
	s.dc.Unlock()
	s.sm.Lock()
	c.Fragments, c.FragmentBytes, c.Jumps = s.sm.nfrag, s.sm.nfragbytes, s.sm.njumps
	c.Fitted, c.FittedBytes = s.sm.nfitted, s.sm.nfittedbytes
	s.sm.Unlock()
	return c
}

// countPass adds a pass that ended to the counters.
func (bc *BlockCache) countPass(c *Collection, background bool) {
	m := c.Mark
	live := len(m.Segments())
	last := PassCounters{
		Background:    background,
		Time:          c.Time,
		MarkTime:      m.Time,
		LiveBlocks:    m.Blocks,
		Segments:      live,
		EmptySegments: len(m.segs) - live,
		MarkReads:     m.Read,
		MarkReadBytes: m.ReadBytes,
		MarkMemory:    m.Memory,
		Dropped:       m.Dropped,
		Swept:         c.Swept,
		Blocks:        c.Blocks,
		Listed:        c.Listed,
		Gained:        c.Gained,
		Small:         c.Small,
		Stranded:      c.Stranded,
	}

	bc.Lock()
	cnt := &bc.cnt
	cnt.Passes++
	if background {
		cnt.BackgroundPasses++
	}
	cnt.PassTime += c.Time
	cnt.MarkReads += m.Read
	cnt.MarkReadBytes += m.ReadBytes
	cnt.Gained += c.Gained
	cnt.Discarded += c.Discarded
	cnt.LastPass = last
	bc.Unlock()
}

// countWait adds a wait for room, which began at start, to the counters:
// a write's, or a commit's.
func (bc *BlockCache) countWait(start time.Time, write bool) {
	d := time.Since(start)
	bc.Lock()
	if write {
		bc.cnt.WriteWaits++
		bc.cnt.WriteWaitTime += d
	} else {
		bc.cnt.CommitWaits++
		bc.cnt.CommitWaitTime += d
	}
	bc.Unlock()
}
