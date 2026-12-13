package navawi

import (
	"bytes"
	"testing"
)

// The counters of what the commits wrote agree with the writes that the
// disk saw: every fragment, its bytes, and whether the next followed it.
// The blocks account for all of a fragment but its header.
func TestCounters(t *testing.T) {
	st, d := newTestStore(t, 16*64*1024, testConfig)
	defer st.Close()
	nformat := len(d.writes)
	c := st.Counters()
	if c.DiskReads == 0 || c.DiskReads != uint64(d.reads) {
		t.Fatalf("a store just opened: %d reads of the disk are counted; the disk saw %d", c.DiskReads, d.reads)
	}
	c.DiskReads = 0
	if c != (Counters{}) {
		t.Fatalf("a store just opened: %+v", c)
	}

	// Files of one leaf and of several levels, and a named root, which
	// makes the root table: more than two segments in all.
	var roots []uint64
	for i := 0; i < 20; i++ {
		size := 100
		if i%2 == 1 {
			size = 15000
		}
		root, err := st.Write(0, 0, 0, size, bytes.Repeat([]byte{byte(i)}, size), BTData)
		if err == nil && i%4 == 3 {
			err = st.Sync(root)
		}
		if err != nil {
			t.Fatal(err)
		}
		roots = append(roots, root)
	}
	if err := st.SetRoot("file", roots[0]); err != nil {
		t.Fatal(err)
	}
	if err := st.Sync(roots[0]); err != nil {
		t.Fatal(err)
	}

	var frags, fragbytes, jumps uint64
	d.Lock()
	for _, w := range d.writes[nformat:] {
		if magic, p := gint32(w.data); len(w.data) >= FGHeaderSize && magic == FGMagic {
			size, p := gint32(p)
			_, p = gint64(p)
			next, _ := gint64(p)
			if int(size) != len(w.data) {
				t.Fatalf("a fragment of %d bytes written in %d", size, len(w.data))
			}
			frags++
			fragbytes += uint64(size)
			if next != uint64(w.off)+uint64(size) {
				jumps++
			}
		}
	}
	d.Unlock()
	c = st.Counters()
	if c.Fragments != frags || c.FragmentBytes != fragbytes || c.Jumps != jumps {
		t.Errorf("%d fragments of %d bytes and %d jumps are counted; the disk saw %d of %d bytes, and %d jumps", c.Fragments, c.FragmentBytes, c.Jumps, frags, fragbytes, jumps)
	}
	if frags < 6 || jumps < 2 {
		t.Errorf("%d fragments and %d jumps, too few for the test", frags, jumps)
	}
	if got := c.DataBytes + c.EntryBytes + c.NodeBytes; got != fragbytes-frags*FGHeaderSize {
		t.Errorf("the blocks counted take %d bytes; the fragments hold %d", got, fragbytes-frags*FGHeaderSize)
	}
	data := uint64(0)
	for i := range roots {
		size := 100
		if i%2 == 1 {
			size = 15000
		}
		for ; size > 0; size -= testConfig.Maxdatablocksz {
			data += uint64(blockSpace(uint16(min(size, testConfig.Maxdatablocksz))))
		}
	}
	if c.DataBytes != data || c.NodeBytes == 0 || c.EntryBytes == 0 || c.Blocks < 20 {
		t.Errorf("%d blocks: %d bytes of data, want %d; %d of entries; %d of index nodes", c.Blocks, c.DataBytes, data, c.EntryBytes, c.NodeBytes)
	}
	if c.Passes != 0 || c.WriteWaits != 0 || c.Refused != 0 || c.CommitWaits != 0 {
		t.Errorf("with room on the disk: %+v", c)
	}

	// A pass.
	letGo(t, st, roots[1:])
	col, err := st.Collect()
	if err != nil {
		t.Fatal(err)
	}
	c = st.Counters()
	last := c.LastPass
	if c.Passes != 1 || c.BackgroundPasses != 0 || c.Gained != col.Gained || c.Gained == 0 || c.PassTime != col.Time || c.PassTime <= 0 || c.MarkReads != col.Mark.Read || c.MarkReadBytes != col.Mark.ReadBytes {
		t.Errorf("after a pass: %+v; the pass: %+v", c, *col)
	}
	if last.Background || last.Time != col.Time || last.MarkTime != col.Mark.Time || last.MarkTime <= 0 || last.MarkTime > last.Time ||
		last.LiveBlocks != col.Mark.Blocks || last.Segments != len(col.Mark.Segments()) || last.Segments+last.EmptySegments != 16 ||
		last.MarkReads != col.Mark.Read || last.MarkMemory != col.Mark.Memory || last.Dropped != 0 ||
		last.Swept != col.Swept || last.Blocks != col.Blocks || last.Listed != col.Listed || last.Gained != col.Gained || last.Stranded != col.Stranded {
		t.Errorf("the last pass: %+v; the pass: %+v, its mark: %+v", last, *col, *col.Mark)
	}
}

// The block cache counts the committed blocks that it had and those that
// it read, and the disk cache its reads of the disk. A file read by a
// store just opened misses once for each of its blocks; read again, it
// misses none and reads nothing from the disk.
func TestCountersReads(t *testing.T) {
	st, d := newTestStore(t, 16*64*1024, testConfig)
	data := bytes.Repeat([]byte("read "), 2000)
	root, err := st.Write(0, 0, 0, len(data), data, BTData)
	if err == nil {
		err = st.SetRoot("file", root)
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	d.reads = 0
	st, err = OpenDisk(d, testConfig)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	root, err = st.Root("file")
	if err != nil {
		t.Fatal(err)
	}
	read := func() Counters {
		t.Helper()
		before := st.Counters()
		got, err := readFile(st, root)
		if err != nil || !bytes.Equal(got, data) {
			t.Fatalf("the file read back: %d bytes, %v", len(got), err)
		}
		c := st.Counters()
		if c.DiskReads != uint64(d.reads) {
			t.Fatalf("%d reads of the disk are counted; the disk saw %d", c.DiskReads, d.reads)
		}
		c.BlockHits -= before.BlockHits
		c.BlockMisses -= before.BlockMisses
		c.DiskReads -= before.DiskReads
		return c
	}

	// The blocks of the file, and the least reads that can bring in
	// its leaves.
	first := read()
	var sh testShape
	shapeOf(t, st, diskID(t, st, root), &sh)
	blocks := uint64(len(sh.leaves) + len(sh.nodes))
	if len(sh.leaves) != 20 || len(sh.nodes) < 3 {
		t.Fatalf("the file has %d leaves and %d index nodes", len(sh.leaves), len(sh.nodes))
	}
	if least := uint64(len(data) / int(testConfig.Dcacheblksz)); first.BlockMisses != blocks || first.DiskReads < least {
		t.Errorf("the first reading: %d blocks missed, of %d; %d reads of the disk, %d at the least", first.BlockMisses, blocks, first.DiskReads, least)
	}

	again := read()
	if again.BlockMisses != 0 || again.DiskReads != 0 || again.BlockHits < blocks {
		t.Errorf("the second reading: %d blocks missed and %d found, of %d; %d reads of the disk", again.BlockMisses, again.BlockHits, blocks, again.DiskReads)
	}
}

// A write that finds no room is counted as having waited, and as refused
// if it found none; so is the commit that found no free block. A pass
// that began in the background is counted as such.
func TestCountersFull(t *testing.T) {
	st, _, roots, start := lowStore(t)
	defer st.Close()
	before := st.Counters()
	if before.WriteWaits != 0 || before.Refused != 0 {
		t.Fatalf("before the disk is full: %+v", before)
	}

	// No room, and nothing for a pass to find but what the store
	// may have at its start.
	sp, err := st.Space()
	if err != nil {
		t.Fatal(err)
	}
	size := int(sp.Avail) + 10*lowFile
	if _, err := st.Write(0, 0, 0, size, make([]byte, size), BTData); err != ErrFull {
		t.Fatalf("a write with no room: %v", err)
	}
	c := st.Counters()
	if c.WriteWaits != 1 || c.Refused != 1 || c.WriteWaitTime <= 0 {
		t.Errorf("after a write was refused: %d waits of %v, %d refused", c.WriteWaits, c.WriteWaitTime, c.Refused)
	}

	// Room, after a wait.
	letGo(t, st, roots[:30])
	root, err := st.Write(0, 0, 0, size, make([]byte, size), BTData)
	if err != nil {
		t.Fatalf("a write with room to find: %v", err)
	}
	c = st.Counters()
	if c.WriteWaits != 2 || c.Refused != 1 || c.Passes == before.Passes {
		t.Errorf("after a write waited: %d waits, %d refused, %d passes", c.WriteWaits, c.Refused, c.Passes)
	}
	if err := st.Sync(root); err != nil {
		t.Fatal(err)
	}

	// A pass in the background.
	letGo(t, st, roots[30:40])
	passes := passCount(st)
	start()
	waitPasses(t, st, passes+1)
	c = st.Counters()
	if c.BackgroundPasses != 1 || !c.LastPass.Background || c.Passes != passes+1 {
		t.Errorf("after a pass in the background: %d passes, %d in the background, the last in the background %v", c.Passes, c.BackgroundPasses, c.LastPass.Background)
	}
}
