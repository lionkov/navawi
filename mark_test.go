package navawi

import (
	"bytes"
	"fmt"
	"strings"
	"sync"
	"testing"
)

// reach adds to blocks the committed blocks that the file root reaches,
// by their IDs, with the space each takes. It reads through the block
// cache, as the mark does not.
func reach(t *testing.T, st *Store, id uint64, blocks map[uint64]uint32) {
	t.Helper()
	if id == IDNull || id == IDInval {
		return
	}
	b, err := st.bc.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	b.RLock()
	bid, space := b.Offset, blockSpace(b.Length)
	esize := EntrySize(b.Type())
	if isNode(b.Type()) {
		esize = BTEntrySize
	}
	var children []uint64
	if esize != 0 {
		for data := b.Data; len(data) >= esize; data = data[esize:] {
			child, _ := gint64(data)
			children = append(children, child)
		}
	}
	b.RUnlock()
	if bid%2 == 0 {
		if _, ok := blocks[bid]; ok {
			return
		}
		blocks[bid] = space
	}
	for _, child := range children {
		reach(t, st, child, blocks)
	}
}

// checkMark checks that the mark found exactly the blocks of want, and
// read exactly those of them that hold IDs.
func checkMark(t *testing.T, st *Store, m *Mark, want map[uint64]uint32) {
	t.Helper()
	if m.Blocks != uint64(len(want)) {
		t.Errorf("the mark found %d blocks, want %d", m.Blocks, len(want))
	}

	offsets := map[uint64]bool{}
	var read, readBytes uint64
	for id, space := range want {
		offsets[idOffset(id)] = true
		if id&idNoIDs == 0 {
			read++
			readBytes += uint64(space)
		}
	}
	if m.Read != read || m.ReadBytes != readBytes {
		t.Errorf("the mark read %d blocks of %d bytes; %d blocks of %d bytes hold IDs", m.Read, m.ReadBytes, read, readBytes)
	}

	n := 0
	last := uint64(0)
	for _, seg := range m.Segments() {
		starts, ok := m.Starts(seg)
		if !ok || len(starts) != m.Count(seg) || len(starts) == 0 {
			t.Fatalf("segment %d: %d starts, count %d", seg, len(starts), m.Count(seg))
		}
		for _, offset := range starts {
			if !offsets[offset] {
				t.Errorf("the mark found a block at %d that no root reaches", offset)
			}
			if offset <= last || offset/uint64(st.sm.segmentSize()) != seg {
				t.Errorf("segment %d: the start %d follows %d", seg, offset, last)
			}
			last = offset
			n++
		}
	}
	if n != len(want) {
		t.Errorf("the mark lists %d starts, want %d", n, len(want))
	}

	for id := range want {
		if !m.IsLive(id) {
			t.Errorf("the mark does not have the block %#x", id)
		}
		if next := idOffset(id) + blockAlign; !offsets[next] && m.IsLive(next) {
			t.Errorf("the mark has a block at %d", next)
		}
	}
}

// markStore makes a store with files of each shape, named in a file of
// records that is the only root held, and garbage between them. It
// returns the root and an ID of the garbage.
func markStore(t *testing.T) (st *Store, d *memDisk, root, garbage uint64) {
	t.Helper()
	st, d = newTestStore(t, 4*1024*1024, testConfig)
	write := func(old uint64, start, end uint64, data []byte) uint64 {
		t.Helper()
		id, err := st.Write(old, start, end, len(data), data, BTData)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}

	// garbage of more than a segment, so that the files lie in several
	fill := func() {
		t.Helper()
		for i := 0; i < 40; i++ {
			id := write(0, 0, 0, bytes.Repeat([]byte{byte(i)}, 8192))
			garbage = diskID(t, st, id)
			st.Forget(id)
		}
	}

	var files []uint64
	for i := 0; i < 30; i++ {
		files = append(files, write(0, 0, 0, []byte(fmt.Sprintf("a small file, number %d", i))))
	}
	fill()

	// a file of several levels, with a hole, and a later version of it
	// that shares most of its blocks
	first := write(0, 0, 0, bytes.Repeat([]byte("big "), 5000))
	big := write(first, 30000, 30000, []byte("past a hole"))
	st.Forget(first)
	files = append(files, big)
	if err := st.Sync(big); err != nil {
		t.Fatal(err)
	}
	fill()
	files = append(files, write(big, 7000, 7010, []byte("a change")))

	// the records, in a file of several levels too, with entries that
	// name nothing among them
	var ids []uint64
	for i, id := range files {
		ids = append(ids, id, IDNull, IDInval)
		if i%3 == 0 {
			ids = append(ids, id) // named twice
		}
	}
	data := records(ids...)
	root, err := st.Write(0, 0, 0, len(data), data, btTestRecords)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range files {
		st.Forget(id)
	}
	if n := checkLeaves(t, st, root, testConfig.Maxdatablocksz); n < 10 {
		t.Fatalf("the records take %d leaves", n)
	}
	return st, d, root, garbage
}

// The mark finds the blocks that the roots held reach, each once, and no
// others. It reads only the blocks that hold IDs. After a restart, when
// nobody holds a root, it finds the same blocks from the root table.
func TestMark(t *testing.T) {
	st, d, root, garbage := markStore(t)
	if err := st.Sync(root); err != nil {
		t.Fatal(err)
	}

	want := map[uint64]uint32{}
	reach(t, st, root, want)
	m, err := st.Mark()
	if err != nil {
		t.Fatal(err)
	}
	checkMark(t, st, m, want)
	if len(m.Segments()) < 3 {
		t.Errorf("the live blocks lie in %d segments, too few to test", len(m.Segments()))
	}
	if m.IsLive(garbage) {
		t.Error("the mark found a forgotten file")
	}

	// A name for the root adds the blocks of the root table.
	if err := st.SetRoot("records", root); err != nil {
		t.Fatal(err)
	}
	if err := st.Sync(root); err != nil {
		t.Fatal(err)
	}
	reach(t, st, st.roots.root, want)
	if m, err = st.Mark(); err != nil {
		t.Fatal(err)
	}
	checkMark(t, st, m, want)

	// The same in a store where only the root table is held.
	if err := st.Forget(root); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st, err = OpenDisk(d, testConfig)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if m, err = st.Mark(); err != nil {
		t.Fatal(err)
	}
	checkMark(t, st, m, want)
}

// The mark starts from the committed blocks that uncommitted blocks
// refer to: a file changed since its last commit keeps the blocks that
// the change left alone, though the root that was committed is
// forgotten.
func TestMarkUncommitted(t *testing.T) {
	st, _ := newTestStore(t, 1024*1024, testConfig)
	defer st.Close()

	if m, err := st.Mark(); err != nil || m.Blocks != 0 {
		t.Fatalf("a mark in a store with no roots: %+v, %v", m, err)
	}

	data := bytes.Repeat([]byte("data"), 5000)
	old, err := st.Write(0, 0, 0, len(data), data, BTData)
	if err != nil {
		t.Fatal(err)
	}
	committed := diskID(t, st, old)
	root, err := st.Write(old, 100, 110, 6, []byte("change"), BTData)
	if err != nil {
		t.Fatal(err)
	}
	st.Forget(old)

	// a record that names the changed file, itself uncommitted
	rec := records(root)
	dir, err := st.Write(0, 0, 0, len(rec), rec, btTestRecords)
	if err != nil {
		t.Fatal(err)
	}
	st.Forget(root)

	want := map[uint64]uint32{}
	reach(t, st, dir, want)
	if len(want) < 30 {
		t.Fatalf("the change left %d committed blocks", len(want))
	}
	m, err := st.Mark()
	if err != nil {
		t.Fatal(err)
	}
	checkMark(t, st, m, want)
	if m.IsLive(committed) {
		t.Error("the mark found the root that the change replaced")
	}
}

// The mark fails on a damaged block that it must follow, and on a root
// whose ID names no block. Damage to plain data, which it does not read,
// does not stop it.
func TestMarkDamage(t *testing.T) {
	st, d, root, _ := markStore(t)
	defer st.Close()
	rid := diskID(t, st, root)

	for _, id := range []uint64{blockAlign, blockAlign | idNoIDs, 1<<20 | idNoIDs | idSpare, rid | idSpare, rid + blockAlign, 12345} {
		holdDiskID(st, id)
		if _, err := st.Mark(); err == nil {
			t.Errorf("a mark from the ID %#x succeeded", id)
		}
		if err := st.Forget(id); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.Mark(); err != nil {
		t.Fatalf("a mark from the root alone: %v", err)
	}

	// the first leaf of the records, and a small file it names
	bp, err := st.find(root, 0)
	if err != nil {
		t.Fatal(err)
	}
	leaf := bp.entries[0].Offset
	file, _ := gint64(bp.entries[0].Data)
	bp.Release()
	if leaf&idNoIDs != 0 || file&idNoIDs == 0 {
		t.Fatalf("the leaf %#x, the file %#x", leaf, file)
	}

	d.data[idOffset(file)+BTHeaderSize] ^= 1
	if _, err := st.Mark(); err != nil {
		t.Errorf("a mark over damaged plain data: %v", err)
	}
	d.data[idOffset(leaf)+BTHeaderSize+20] ^= 1
	if _, err := st.Mark(); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Errorf("a mark over a damaged leaf of entries: %v", err)
	}
}

// The mark leaves the block cache and the disk cache as they were.
func TestMarkLeavesCaches(t *testing.T) {
	st, _, root, _ := markStore(t)
	defer st.Close()
	if err := st.Sync(root); err != nil {
		t.Fatal(err)
	}

	state := func() string {
		st.bc.Lock()
		defer st.bc.Unlock()
		st.dc.Lock()
		defer st.dc.Unlock()
		return fmt.Sprintf("block cache: %d blocks, %d hits, %d misses, %d drops; disk cache: %d blocks, %d reads, %d hits, %d drops",
			len(st.bc.cache), st.bc.nhits, st.bc.nmisses, st.bc.ndrops, len(st.dc.cache), st.dc.nreads, st.dc.nhits, st.dc.ndrops)
	}
	before := state()
	if m, err := st.Mark(); err != nil || m.Read == 0 {
		t.Fatalf("mark: %+v, %v", m, err)
	}
	if after := state(); after != before {
		t.Errorf("the caches before the mark: %s\nand after: %s", before, after)
	}
}

// Marks run while files are written, committed and forgotten. Each
// finds every block of a file that is held throughout. Run it with -race
// as well.
func TestMarkConcurrent(t *testing.T) {
	st, _ := newTestStore(t, 64<<20, testConfig)
	defer st.Close()

	data := bytes.Repeat([]byte("held"), 5000)
	held, err := st.Write(0, 0, 0, len(data), data, BTData)
	if err != nil {
		t.Fatal(err)
	}
	if err = st.Sync(held); err != nil {
		t.Fatal(err)
	}
	want := map[uint64]uint32{}
	reach(t, st, held, want)

	// Each writer splices its own file, forgets the old version, and
	// commits now and then.
	const rounds = 400
	failed := make(chan error, 8)
	var wg sync.WaitGroup
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			var root uint64
			for i := 0; i < rounds; i++ {
				chunk := bytes.Repeat([]byte{byte(w), byte(i)}, 700)
				nroot, err := st.Write(root, uint64(i%40)*1000, uint64(i%40)*1000+1400, len(chunk), chunk, BTData)
				if err != nil {
					failed <- err
					return
				}
				if root != 0 {
					st.Forget(root)
				}
				root = nroot
				if i%5 == w {
					if err := st.Sync(root); err != nil {
						failed <- err
						return
					}
				}
			}
		}(w)
	}
	done := make(chan bool)
	go func() {
		wg.Wait()
		close(done)
	}()

	marks := 0
	for running := true; running; marks++ {
		select {
		case <-done:
			running = false
		default:
		}
		m, err := st.Mark()
		if err != nil {
			t.Errorf("mark %d: %v", marks, err)
			break
		}
		for id := range want {
			if !m.IsLive(id) {
				t.Errorf("mark %d missed the block %#x of the held file", marks, id)
			}
		}
	}
	<-done
	if marks < 20 {
		t.Errorf("only %d marks ran beside the writers", marks)
	}
	select {
	case err := <-failed:
		t.Fatal(err)
	default:
	}
}

// limitStore makes a store whose segments hold different numbers of live
// blocks, among garbage: eight groups of small files, each larger than
// the one before, with a segment's worth of garbage after each. It
// returns the root of a file of records that names the files, which is
// committed and is the only root held.
func limitStore(t *testing.T) (*Store, *memDisk, uint64) {
	t.Helper()
	st, d := newTestStore(t, 2*1024*1024, testConfig)
	var files []uint64
	for group := 1; group <= 8; group++ {
		for i := 0; i < 6*group; i++ {
			data := []byte(fmt.Sprintf("file %d of group %d", i, group))
			id, err := st.Write(0, 0, 0, len(data), data, BTData)
			if err != nil {
				t.Fatal(err)
			}
			files = append(files, id)
		}
		for i := 0; i < 7; i++ {
			id, err := st.Write(0, 0, 0, 8192, bytes.Repeat([]byte{byte(i)}, 8192), BTData)
			if err == nil {
				err = st.Sync(id)
			}
			if err == nil {
				err = st.Forget(id)
			}
			if err != nil {
				t.Fatal(err)
			}
		}
	}

	data := records(files...)
	root, err := st.Write(0, 0, 0, len(data), data, btTestRecords)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range files {
		if err := st.Forget(id); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.Sync(root); err != nil {
		t.Fatal(err)
	}
	return st, d, root
}

// A mark with a limit on its memory keeps its lists within the limit. It
// drops the lists of some segments and keeps a count for each; the lists
// that it keeps are those of a mark with no limit, and it reads the same
// blocks.
func TestMarkLimit(t *testing.T) {
	st, _, root := limitStore(t)
	defer st.Close()
	want := map[uint64]uint32{}
	reach(t, st, root, want)
	reach(t, st, st.bc.roottab, want)
	all, err := st.Mark()
	if err != nil {
		t.Fatal(err)
	}
	checkMark(t, st, all, want)
	segs := all.Segments()
	if all.Dropped != 0 || all.Memory < 16*4*uint64(len(segs)) || len(segs) < 6 {
		t.Fatalf("the mark with no limit: %d lists dropped, %d bytes, %d segments", all.Dropped, all.Memory, len(segs))
	}

	for _, limit := range []uint64{all.Memory, all.Memory - 1, all.Memory / 2, all.Memory / 4, 64, 63} {
		st.conf.Markmem = limit
		m, err := st.Mark()
		if err != nil {
			t.Fatal(err)
		}
		if m.Memory > limit {
			t.Errorf("limit %d: the lists took %d bytes", limit, m.Memory)
		}
		switch {
		case limit == all.Memory:
			if m.Dropped != 0 {
				t.Errorf("limit %d, which every list fits: %d lists dropped", limit, m.Dropped)
			}
			checkMark(t, st, m, want)
		case limit < 64:
			if m.Dropped != len(segs) || m.Memory != 0 {
				t.Errorf("limit %d, which no list fits: %d lists dropped of %d, %d bytes", limit, m.Dropped, len(segs), m.Memory)
			}
		case limit == 64:
			// One list of sixteen blocks fits. The mark keeps
			// that of the segment it comes to last, if the
			// segment has no more live blocks than that; where
			// the blocks lie is the allocator's choice.
			if m.Dropped < len(segs)-1 {
				t.Errorf("limit %d, which one list fits: %d lists dropped of %d", limit, m.Dropped, len(segs))
			}
		case m.Dropped == 0 || m.Dropped >= len(segs):
			t.Errorf("limit %d: %d lists dropped of %d", limit, m.Dropped, len(segs))
		}
		if m.Read != all.Read || m.ReadBytes != all.ReadBytes {
			t.Errorf("limit %d: the mark read %d blocks of %d bytes; with no limit, %d of %d", limit, m.Read, m.ReadBytes, all.Read, all.ReadBytes)
		}
		if fmt.Sprint(m.Segments()) != fmt.Sprint(segs) {
			t.Errorf("limit %d: live blocks in the segments %v, want %v", limit, m.Segments(), segs)
		}

		dropped, blocks := 0, 0
		for _, seg := range segs {
			wantStarts, _ := all.Starts(seg)
			starts, ok := m.Starts(seg)
			if ok {
				if fmt.Sprint(starts) != fmt.Sprint(wantStarts) || m.Count(seg) != len(starts) {
					t.Errorf("limit %d, segment %d: the list %v, count %d, want %v", limit, seg, starts, m.Count(seg), wantStarts)
				}
				if m.IsLive(wantStarts[0] + blockAlign) {
					t.Errorf("limit %d, segment %d: a block that is not live is called live", limit, seg)
				}
				blocks += len(starts)
				continue
			}

			dropped++
			blocks += m.Count(seg)
			if starts != nil || m.Count(seg) < len(wantStarts) {
				t.Errorf("limit %d, segment %d, whose list was dropped: the list %v, count %d; %d blocks are live", limit, seg, starts, m.Count(seg), len(wantStarts))
			}
			if !m.IsLive(wantStarts[0]) || !m.IsLive(wantStarts[0]+blockAlign) {
				t.Errorf("limit %d, segment %d, whose list was dropped: a block is called dead", limit, seg)
			}
		}
		if dropped != m.Dropped || m.Blocks != uint64(blocks) || m.Blocks < all.Blocks {
			t.Errorf("limit %d: %d lists dropped, %d segments without one; %d blocks, the segments have %d, and %d are live", limit, m.Dropped, dropped, m.Blocks, blocks, all.Blocks)
		}
	}
}

// When a list must grow past the limit, the mark drops the longest list
// and keeps its length. The blocks met later in that segment are counted.
// A list that is itself the longest is the one dropped.
func TestMarkDrop(t *testing.T) {
	const segsz = 1 << 16
	m := &Mark{segsz: segsz, limit: 4 * (128 + 16 + 16), segs: make([]segMark, 4)}
	next := make([]uint64, 4)
	add := func(seg uint64, n int) {
		t.Helper()
		for i := 0; i < n; i++ {
			if err := m.add(seg*segsz + 4096 + next[seg]*blockAlign); err != nil {
				t.Fatal(err)
			}
			next[seg]++
		}
	}
	check := func(when string, bytes uint64, dropped int, counts ...int) {
		t.Helper()
		if m.bytes != bytes || m.Dropped != dropped {
			t.Fatalf("%s: the lists take %d bytes and %d are dropped, want %d and %d", when, m.bytes, m.Dropped, bytes, dropped)
		}
		for seg, n := range counts {
			if m.Count(uint64(seg)) != n {
				t.Fatalf("%s: segment %d has the count %d, want %d", when, seg, m.Count(uint64(seg)), n)
			}
		}
	}

	add(1, 100)
	add(2, 10)
	add(3, 16)
	check("at the limit", 4*(128+16+16), 0, 0, 100, 10, 16)

	add(3, 1)
	check("past the limit", 4*(16+32), 1, 0, 100, 10, 17)
	if _, ok := m.Starts(1); ok {
		t.Fatal("the longest list was not the one dropped")
	}
	add(1, 1)
	check("after a block in the segment without a list", 4*(16+32), 1, 0, 101, 10, 17)

	add(3, 111)
	check("at the limit again", 4*(16+128), 1, 0, 101, 10, 128)
	add(3, 1)
	check("past the limit again", 4*16, 2, 0, 101, 10, 129)
	if _, ok := m.Starts(3); ok {
		t.Fatal("the list that grew, the longest, was not the one dropped")
	}
	if m.Memory != 4*(128+16+16) {
		t.Errorf("the lists took %d bytes at the most, want %d", m.Memory, 4*(128+16+16))
	}

	starts, ok := m.Starts(2)
	if !ok || len(starts) != 10 || starts[0] != 2*segsz+4096 || starts[9] != 2*segsz+4096+9*blockAlign {
		t.Errorf("the list that was kept: %v, %v", starts, ok)
	}
	if starts, ok := m.Starts(0); !ok || len(starts) != 0 {
		t.Errorf("the segment with no live block: %v, %v", starts, ok)
	}
	if err := m.add(4*segsz + 4096); err == nil {
		t.Error("the mark took a block past the last segment")
	}
}
