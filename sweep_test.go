package navawi

import (
	"bytes"
	"errors"
	"fmt"
	"math/rand"
	"sort"
	"sync"
	"testing"
)

// heldBlocks returns the free blocks that the allocator holds, with what
// is left of the one that the chain ends in, in the order of their
// addresses. The caller holds sm.
func heldBlocks(sm *SegmentManager) []extent {
	var blocks []extent
	if sm.tipend > sm.tip {
		blocks = append(blocks, extent{sm.tip, sm.tipend})
	}
	for _, h := range sm.held {
		blocks = append(blocks, h.blocks...)
	}
	sort.Slice(blocks, func(i, j int) bool { return blocks[i].start < blocks[j].start })
	return blocks
}

// freeLists returns the free blocks on the list of each segment of the
// disk, by the segment's number, with those that the allocator holds. It
// checks each list against its record and against what the store keeps
// in memory. A record counts the large free blocks of its list. After a
// crash in a sweep a list may differ from its record: a torn header ends
// it early, and the headers of the old list may be those of the new,
// longer free blocks. If crashed is not set, the two must agree.
func freeLists(st *Store, crashed bool) (map[uint64][]extent, error) {
	sm := st.sm
	sm.Lock()
	err := sm.load()
	listed := append([]uint32(nil), sm.listed...)
	nlisted := append([]uint32(nil), sm.nlisted...)
	held := heldBlocks(sm)
	sm.Unlock()
	if err != nil {
		return nil, err
	}

	lists := map[uint64][]extent{}
	for seg := range listed {
		offset := uint64(seg) * sm.segsz
		first, free, count, err := readList(st.dc, offset)
		if err != nil {
			return nil, err
		}
		blocks, err := sm.readFreeBlocks(offset, first)
		if err != nil {
			return nil, err
		}
		sum, n, _ := sm.sizes(blocks)
		if (sum != free || n != count) && !crashed || free != listed[seg] || count != nlisted[seg] {
			return nil, fmt.Errorf("segment %d: %d bytes in %d large blocks on the list, %d in %d in its record, %d in %d in memory", seg, sum, n, free, count, listed[seg], nlisted[seg])
		}
		if len(blocks) > 0 {
			lists[uint64(seg)] = blocks
		}
	}
	for _, e := range held {
		seg := e.start / sm.segsz
		if len(lists[seg]) > 0 {
			return nil, fmt.Errorf("segment %d: the allocator holds a block of it, and its list is not empty", seg)
		}
	}
	for _, e := range held {
		seg := e.start / sm.segsz
		lists[seg] = append(lists[seg], e)
	}
	return lists, nil
}

// liveExtents returns where the blocks that the mark m found lie in the
// segment with the number seg, in order.
func liveExtents(st *Store, m *Mark, seg uint64) ([]extent, error) {
	var live []extent
	hdr := make([]byte, BTHeaderSize)
	starts, ok := m.Starts(seg)
	if !ok {
		return nil, fmt.Errorf("the mark has no list for segment %d", seg)
	}
	for _, start := range starts {
		if _, err := st.disk.ReadAt(hdr, int64(start)); err != nil {
			return nil, err
		}
		if magic, _ := gint32(hdr); magic != BTMagic {
			return nil, fmt.Errorf("no block at offset %d, where the mark found one", start)
		}
		length, _ := gint16(hdr[4:])
		live = append(live, extent{start, start + uint64(blockSpace(length))})
	}
	return live, nil
}

// checkFree checks the free space of a store that nothing is writing to:
// every free block lies in the body of its segment, after the one before
// it, and covers no block that a root reaches. It returns the bytes that
// are free. crashed is as for freeLists.
func checkFree(st *Store, crashed bool) (uint64, error) {
	lists, err := freeLists(st, crashed)
	if err != nil {
		return 0, err
	}
	m, err := st.Mark()
	if err != nil {
		return 0, err
	}

	total := uint64(0)
	for seg, blocks := range lists {
		live, err := liveExtents(st, m, seg)
		if err != nil {
			return 0, err
		}
		pos, end := st.sm.body(seg * st.sm.segsz)
		for _, e := range blocks {
			if e.start < pos || e.end > end || e.end-e.start < FBHeaderSize {
				return 0, fmt.Errorf("segment %d: the free block %d to %d, after %d in a body that ends at %d", seg, e.start, e.end, pos, end)
			}
			pos = e.end
			total += e.end - e.start
			i := sort.Search(len(live), func(i int) bool { return live[i].end > e.start })
			if i < len(live) && live[i].start < e.end {
				return 0, fmt.Errorf("segment %d: the free block %d to %d covers the live block %d to %d", seg, e.start, e.end, live[i].start, live[i].end)
			}
		}
	}
	return total, nil
}

// checkListOrder checks the order in which the writes of d from write
// number from on, on a disk of segments of segsz bytes, changed the free
// lists. A record that names a list is written when the headers of the
// free blocks are durable: the two steps of a sweep. And a record that
// empties a list is durable before anything else is written: the
// allocator may then write into the blocks.
func checkListOrder(t *testing.T, d *memDisk, from int, segsz uint64) {
	t.Helper()
	synced := map[int]bool{}
	for _, n := range d.syncs {
		synced[n] = true
	}
	headers := 0 // free headers written and not yet durable
	for i := from; i < len(d.writes); i++ {
		w := d.writes[i]
		if synced[i] {
			headers = 0
		}
		switch {
		case uint64(w.off)%segsz == sgListAt && len(w.data) == sgListSize:
			if first, _ := gint32(w.data); first == 0 {
				if !synced[i+1] {
					t.Fatalf("write %d empties the list of segment %d, and write %d follows with no sync between", i, uint64(w.off)/segsz, i+1)
				}
			} else if headers > 0 {
				t.Fatalf("write %d names the list of segment %d while %d free headers are not durable", i, uint64(w.off)/segsz, headers)
			}
		case len(w.data) == FBHeaderSize:
			if magic, _ := gint32(w.data); magic == FBMagic {
				headers++
			}
		}
	}
}

// wantLists returns the free lists that a sweep should leave: for each
// segment but those in busy, the gaps between the live blocks that are
// no smaller than the smallest free block.
func wantLists(t *testing.T, st *Store, busy map[uint64]bool) map[uint64][]extent {
	t.Helper()
	m, err := st.Mark()
	if err != nil {
		t.Fatal(err)
	}
	st.sm.Lock()
	nseg := uint64(len(st.sm.listed))
	st.sm.Unlock()
	want := map[uint64][]extent{}
	for seg := uint64(0); seg < nseg; seg++ {
		if busy[seg] {
			continue
		}
		live, err := liveExtents(st, m, seg)
		if err != nil {
			t.Fatal(err)
		}
		pos, end := st.sm.body(seg * st.sm.segsz)
		live = append(live, extent{end, end})
		for _, e := range live {
			if e.start-pos >= uint64(st.sm.mingap) {
				want[seg] = append(want[seg], extent{pos, e.start})
			}
			pos = e.end
		}
	}
	return want
}

// blockImage returns the contents of the committed blocks that the file
// root reaches, by their IDs.
func blockImage(t *testing.T, st *Store, root uint64) map[uint64][]byte {
	t.Helper()
	blocks := map[uint64]uint32{}
	reach(t, st, root, blocks)
	data := map[uint64][]byte{}
	for id := range blocks {
		b, err := st.bc.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		data[id] = append([]byte(nil), b.Data...)
	}
	return data
}

// A pass lists exactly the gaps between live blocks that are large
// enough, in every segment but the one the allocator writes into. The
// files read as before, from the disk and after a restart, and a second
// pass has nothing to do.
func TestCollect(t *testing.T) {
	st, d, root, _ := markStore(t)
	if err := st.SetRoot("records", root); err != nil {
		t.Fatal(err)
	}
	if err := st.Sync(root); err != nil {
		t.Fatal(err)
	}
	image := func() map[uint64][]byte {
		t.Helper()
		return blockImage(t, st, root)
	}
	before := image()

	// A file that dies with its blocks in the block cache, and its
	// uncommitted ID still resolvable, in a segment that the allocator
	// has left.
	gdata := bytes.Repeat([]byte("cached and dead "), 200)
	dead, err := st.Write(0, 0, 0, len(gdata), gdata, BTData)
	if err != nil {
		t.Fatal(err)
	}
	deadID := diskID(t, st, dead)
	for i := 0; i < 12; i++ {
		fill, err := st.Write(0, 0, 0, 8192, make([]byte, 8192), BTData)
		if err == nil {
			err = st.Sync(fill)
		}
		if err == nil {
			err = st.Forget(fill)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if got, err := readFile(st, dead); err != nil || !bytes.Equal(got, gdata) {
		t.Fatalf("the file that is to die: %d bytes, error %v", len(got), err)
	}
	if err := st.Forget(dead); err != nil {
		t.Fatal(err)
	}
	st.bc.Lock()
	cached, resolved := st.bc.cache[deadID] != nil, st.bc.ucache[dead] == deadID
	st.bc.Unlock()
	if !cached || !resolved || idOffset(deadID)/st.sm.segsz == st.sm.tip/st.sm.segsz {
		t.Fatalf("the dead file: cached %v, its uncommitted ID resolves %v, at %d with the chain's end at %d", cached, resolved, idOffset(deadID), st.sm.tip)
	}

	if _, err := checkFree(st, false); err != nil {
		t.Fatal(err)
	}
	large, _, _ := st.sm.freeBytes()

	c, err := st.Collect()
	if err != nil {
		t.Fatal(err)
	}
	if c.Swept < 3 || c.Gained < 2*uint64(testConfig.Segmentsz) || c.Gained > c.Listed {
		t.Fatalf("the pass: %+v", *c)
	}
	after, err := checkFree(st, false)
	if err != nil {
		t.Fatal(err)
	}

	// The gain is counted in the large free blocks. The allocator held
	// small ones as well, which the chain had left, and the pass lists
	// those as part of the large ones that their segments now are.
	if got, _, _ := st.sm.freeBytes(); got != large+c.Gained {
		t.Errorf("%d bytes were in large free blocks, the pass gained %d, and %d are", large, c.Gained, got)
	}

	// The lists are those that the live blocks call for. The segment
	// that the chain ends in keeps what the allocator holds of it.
	check := func(st *Store) {
		t.Helper()
		tipseg := st.sm.tip / st.sm.segsz
		lists, err := freeLists(st, false)
		if err != nil {
			t.Fatal(err)
		}
		want := wantLists(t, st, map[uint64]bool{tipseg: true})
		delete(lists, tipseg)
		if len(lists) != len(want) {
			t.Fatalf("%d segments have free lists, want %d", len(lists), len(want))
		}
		for seg, blocks := range want {
			if fmt.Sprint(lists[seg]) != fmt.Sprint(blocks) {
				t.Fatalf("segment %d: the list %v, want %v", seg, lists[seg], blocks)
			}
		}
	}
	check(st)

	// The block cache holds no block of a free block, and resolves no
	// uncommitted ID to one.
	lists, err := freeLists(st, false)
	if err != nil {
		t.Fatal(err)
	}
	inFree := func(id uint64) bool {
		offset := idOffset(id)
		for _, e := range lists[offset/st.sm.segsz] {
			if e.start <= offset && offset < e.end {
				return true
			}
		}
		return false
	}
	if !inFree(deadID) {
		t.Errorf("the dead file's root, %#x, is not in a free block", deadID)
	}
	st.bc.Lock()
	for id := range st.bc.cache {
		if id%2 == 0 && inFree(id) {
			t.Errorf("the block cache holds the block %#x, which lies in a free block", id)
		}
	}
	for id, cid := range st.bc.ucache {
		if inFree(cid) {
			t.Errorf("the uncommitted ID %d resolves to %#x, which lies in a free block", id, cid)
		}
	}
	st.bc.Unlock()

	// The blocks that the pass dropped from the cache read the same
	// from the disk.
	for id, data := range image() {
		if !bytes.Equal(data, before[id]) {
			t.Fatalf("the block %#x changed", id)
		}
	}
	if c, err = st.Collect(); err != nil || c.Swept != 0 {
		t.Fatalf("a second pass: %+v, error %v", c, err)
	}

	if err := st.Forget(root); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	if st, err = OpenDisk(d, testConfig); err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if root, err = st.Root("records"); err != nil {
		t.Fatal(err)
	}
	if got, err := checkFree(st, false); err != nil || got != after {
		t.Fatalf("after a restart %d bytes are free, error %v; %d were", got, err, after)
	}
	for id, data := range image() {
		if !bytes.Equal(data, before[id]) {
			t.Fatalf("after a restart the block %#x changed", id)
		}
	}
	if len(image()) != len(before) {
		t.Fatalf("after a restart the root reaches %d blocks; it reached %d", len(image()), len(before))
	}
	checkListOrder(t, d, 0, uint64(testConfig.Segmentsz))
}

// Files on a small disk are rewritten, cut and replaced until many times
// the disk's size has been written. The store finds the space in what
// the files left behind, and every file keeps its content, through
// commits, passes of the collector and a restart.
func TestReuse(t *testing.T) {
	const (
		disksz = 16 * 64 * 1024
		nfiles = 24
		volume = 24 * disksz
	)
	written := volume
	if testing.Short() {
		written = 3 * disksz
	}

	st, d := newTestStore(t, disksz, testConfig)
	rnd := rand.New(rand.NewSource(3))
	roots := make([]uint64, nfiles)
	model := make([][]byte, nfiles)
	// other is set for a store that reads lists which a store with
	// another largest block wrote: their records count what was large
	// for that one, and are not checked against the lists.
	check := func(st *Store, other bool) {
		t.Helper()
		for i, root := range roots {
			got, err := readFile(st, root)
			if err != nil || !bytes.Equal(got, model[i]) {
				t.Fatalf("file %d: read %d bytes, error %v; want %d bytes", i, len(got), err, len(model[i]))
			}
		}
		if _, err := checkFree(st, other); err != nil {
			t.Fatal(err)
		}
	}

	total := 0
	for n := 0; total < written; n++ {
		i := rnd.Intn(nfiles)
		start, end := 0, len(model[i])
		if rnd.Intn(4) != 0 && end > 0 {
			// a part of the file; otherwise the whole of it
			start = rnd.Intn(end)
			end = start + rnd.Intn(end-start+1)
		}
		data := make([]byte, rnd.Intn(12000))
		rnd.Read(data)
		if len(model[i])-(end-start)+len(data) > 16000 {
			data = nil
		}

		root, err := st.Write(roots[i], uint64(start), uint64(end), len(data), data, BTData)
		if err != nil {
			t.Fatalf("write %d, after %d bytes: %v", n, total, err)
		}
		if err := st.Forget(roots[i]); err != nil {
			t.Fatal(err)
		}
		roots[i] = root
		model[i] = splice(model[i], uint64(start), uint64(end), len(data), data)
		total += len(data)
		if rnd.Intn(8) == 0 {
			if err := st.Sync(root); err != nil {
				t.Fatalf("write %d, after %d bytes: Sync: %v", n, total, err)
			}
		}
		if n%500 == 0 {
			if err := st.Sync(root); err != nil {
				t.Fatal(err)
			}
			check(st, false)
		}
	}

	st.gc.Lock()
	passes := st.passes
	st.gc.Unlock()
	st.sm.Lock()
	fragments := st.sm.number
	st.sm.Unlock()
	t.Logf("%d bytes written to a disk of %d in %d fragments; %d passes of the collector", total, disksz, fragments, passes)
	if passes < uint64(written/disksz)/2 {
		t.Errorf("%d passes of the collector", passes)
	}

	// The files under a name, for the restart.
	dir, err := st.Write(0, 0, 0, nfiles*recLen, records(roots...), btTestRecords)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetRoot("files", dir); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	if st, err = OpenDisk(d, testConfig); err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if dir, err = st.Root("files"); err != nil {
		t.Fatal(err)
	}
	for i := range roots {
		if roots[i], err = st.Ref(dir, uint64(i*recLen)); err != nil {
			t.Fatal(err)
		}
	}
	check(st, false)
	checkListOrder(t, d, 0, uint64(testConfig.Segmentsz))

	// A store with larger blocks opens the disk. The lists hold free
	// blocks that are too small for it to use, which it leaves alone.
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	conf := testConfig
	conf.Maxdatablocksz = 8192
	conf.floor = 0
	if st, err = OpenDisk(d, conf); err != nil {
		t.Fatal(err)
	}
	// The records count what was large for the store that wrote the
	// lists, and so do not agree with the lists as this store sees
	// them.
	small := 0
	lists, err := freeLists(st, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, blocks := range lists {
		for _, e := range blocks {
			if e.end-e.start < uint64(conf.minFree()) {
				small++
			}
		}
	}
	if small == 0 {
		t.Fatal("the lists hold no free block smaller than the larger store uses")
	}

	// Which lists the allocator takes below is a matter of the layout.
	// On a copy of the disk it takes every one, and has no block that
	// is too small.
	d.Lock()
	d2 := newMemDisk(len(d.data))
	copy(d2.data, d.data)
	d.Unlock()
	st2, err := OpenDisk(d2, conf)
	if err != nil {
		t.Fatal(err)
	}
	st2.sm.Lock()
	if err := st2.sm.load(); err != nil {
		t.Fatal(err)
	}
	for seg := range lists {
		blocks, err := st2.sm.take(seg)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range blocks {
			if e.end-e.start < uint64(conf.minFree()) {
				t.Errorf("segment %d: the allocator took the free block %v, smaller than the %d bytes it needs", seg, e, conf.minFree())
			}
		}
	}
	st2.sm.Unlock()
	if err := st2.Close(); err != nil {
		t.Fatal(err)
	}
	if dir, err = st.Root("files"); err != nil {
		t.Fatal(err)
	}
	for i := range roots {
		old, err := st.Ref(dir, uint64(i*recLen))
		if err != nil {
			t.Fatal(err)
		}
		model[i] = bytes.Repeat([]byte{byte(i)}, 9000)
		if roots[i], err = st.Write(old, 0, 1<<20, len(model[i]), model[i], BTData); err != nil {
			t.Fatal(err)
		}
		if err := st.Forget(old); err != nil {
			t.Fatal(err)
		}
		if err := st.Sync(roots[i]); err != nil {
			t.Fatalf("file %d: Sync: %v", i, err)
		}
	}
	check(st, true)
}

// When the files that are held fill the disk, a write fails with ErrFull
// after the collector has found nothing. The disk then mounts, with
// every file that was durable.
func TestFull(t *testing.T) {
	const disksz = 6 * 64 * 1024

	st, d := newTestStore(t, disksz, testConfig)
	rnd := rand.New(rand.NewSource(4))
	var names []string
	want := map[string][]byte{}
	var err error
	for i := 0; err == nil; i++ {
		if i > 200 {
			t.Fatal("the disk does not fill")
		}
		data := make([]byte, 1+rnd.Intn(8000))
		rnd.Read(data)
		var root uint64
		if root, err = st.Write(0, 0, 0, len(data), data, BTData); err != nil {
			break
		}
		name := fmt.Sprintf("file %d", i)
		if err = st.SetRoot(name, root); err == nil {
			err = st.Sync(root)
		}
		if err == nil {
			err = st.Forget(root)
			names = append(names, name)
			want[name] = data
		}
	}
	if !errors.Is(err, ErrFull) {
		t.Fatalf("the write that found the disk full: %v", err)
	}
	size := 0
	for _, data := range want {
		size += len(data)
	}
	if size < disksz*3/4 {
		t.Errorf("the disk of %d bytes was full with %d bytes in files", disksz, size)
	}
	st.gc.Lock()
	passes := st.passes
	st.gc.Unlock()
	if passes == 0 {
		t.Error("no pass of the collector ran before the store gave up")
	}
	st.Close()

	if st, err = OpenDisk(d, testConfig); err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	checkNamed(t, st, names, want)
	if _, err := checkFree(st, false); err != nil {
		t.Fatal(err)
	}
}

// A free list is read as far as its headers are whole, lie where they
// were written, and follow one another in the order of their addresses.
// A record that is not whole, or not the segment's own, is an empty
// list.
func TestFreeList(t *testing.T) {
	const segsz = 64 * 1024

	d := newMemDisk(2 * segsz)
	if err := FormatDisk(d, 2*segsz, segsz); err != nil {
		t.Fatal(err)
	}
	// a store that has read nothing of the disk
	list := func(seg uint64) ([]extent, uint32, uint32) {
		t.Helper()
		sm, err := NewSegmentManager(NewDiskCache(d, 4096, 16), d, 1024, 1024)
		if err != nil {
			t.Fatal(err)
		}
		first, free, count, err := readList(sm.dc, seg*segsz)
		if err != nil {
			t.Fatal(err)
		}
		blocks, err := sm.readFreeBlocks(seg*segsz, first)
		if err != nil {
			t.Fatal(err)
		}
		return blocks, free, count
	}
	check := func(what string, want []extent, wantFree uint32) {
		t.Helper()
		if got, free, _ := list(1); fmt.Sprint(got) != fmt.Sprint(want) || free != wantFree {
			t.Errorf("%s: the list %v with %d bytes in its record, want %v with %d", what, got, free, want, wantFree)
		}
	}

	// A formatted segment's body is one free block.
	for seg := uint64(0); seg < 2; seg++ {
		start, end := segmentBody(seg*segsz, segsz)
		if got, free, count := list(seg); len(got) != 1 || got[0] != (extent{start, end}) || uint64(free) != end-start || count != 1 {
			t.Fatalf("segment %d after the format: the list %v, %d bytes in %d blocks", seg, got, free, count)
		}
	}

	blocks := []extent{{segsz + 4096, segsz + 8192}, {segsz + 16384, segsz + 20000}, {segsz + 40000, 2 * segsz}}
	total := uint32(4096 + 3616 + segsz - 40000)
	sm, err := NewSegmentManager(NewDiskCache(d, 4096, 16), d, 1024, 1024)
	if err != nil {
		t.Fatal(err)
	}
	if err := sm.writeFreeBlocks(segsz, blocks); err != nil {
		t.Fatal(err)
	}
	if err := sm.writeList(segsz, blocks); err != nil {
		t.Fatalf("writeList: %v", err)
	}
	check("the list as written", blocks, total)
	if _, _, count := list(1); count != 3 {
		t.Errorf("the record of a list of 3 free blocks says %d", count)
	}

	good := append([]byte(nil), d.data...)
	second := blocks[1].start
	damage := func(what string, want []extent, wantFree uint32, change func()) {
		t.Helper()
		change()
		check(what, want, wantFree)
		copy(d.data, good)
	}
	damage("a header with a wrong byte", blocks[:1], total, func() { d.data[second+5] ^= 1 })
	damage("a header that belongs elsewhere", blocks[:1], total, func() {
		copy(d.data[second:], good[blocks[2].start:blocks[2].start+FBHeaderSize])
	})
	damage("a header that names an earlier block as the next", blocks[:2], total, func() {
		copy(d.data[second:], freeHeader(segsz, blocks[1], &blocks[0]))
	})
	damage("a header of a block that ends past the segment", blocks[:1], total, func() {
		copy(d.data[second:], freeHeader(segsz, extent{second, 2*segsz + 8}, nil))
	})
	damage("a record with a wrong byte", nil, 0, func() { d.data[segsz+sgListAt+1] ^= 1 })
	damage("the record of another segment", nil, 0, func() {
		copy(d.data[segsz+sgListAt:], listRecord(0, 4096, total, 3))
	})
	check("the list restored", blocks, total)
}

// Passes of the collector run while writers splice their files and
// commits take the segments that the passes list. Every file keeps its
// content. Run it with -race as well.
func TestCollectConcurrent(t *testing.T) {
	const (
		disksz  = 32 * 64 * 1024
		writers = 4
		rounds  = 800
	)

	st, _ := newTestStore(t, disksz, testConfig)
	defer st.Close()
	failed := make(chan error, writers+1)
	roots := make([]uint64, writers)
	models := make([][]byte, writers)
	var wg sync.WaitGroup
	for w := 0; w < writers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			rnd := rand.New(rand.NewSource(int64(w)))
			for i := 0; i < rounds; i++ {
				start := uint64(0)
				if n := len(models[w]); n > 0 {
					start = uint64(rnd.Intn(n))
				}
				end := start + uint64(rnd.Intn(3000))
				if end > uint64(len(models[w])) {
					end = uint64(len(models[w]))
				}
				chunk := make([]byte, rnd.Intn(3000))
				rnd.Read(chunk)
				if len(models[w]) > 40000 {
					chunk = nil
				}
				root, err := st.Write(roots[w], start, end, len(chunk), chunk, BTData)
				if err == nil {
					err = st.Forget(roots[w])
				}
				if err == nil && i%5 == w {
					err = st.Sync(root)
				}
				if err != nil {
					failed <- fmt.Errorf("writer %d, round %d: %v", w, i, err)
					return
				}
				roots[w] = root
				models[w] = splice(models[w], start, end, len(chunk), chunk)
				if i%50 == 0 {
					if got, err := readFile(st, root); err != nil || !bytes.Equal(got, models[w]) {
						failed <- fmt.Errorf("writer %d, round %d: read %d bytes, error %v; want %d", w, i, len(got), err, len(models[w]))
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

	passes := 0
	for running := true; running; passes++ {
		select {
		case <-done:
			running = false
		default:
		}
		if _, err := st.Collect(); err != nil {
			t.Errorf("pass %d: %v", passes, err)
			break
		}
	}
	<-done
	select {
	case err := <-failed:
		t.Fatal(err)
	default:
	}
	if passes < 20 {
		t.Errorf("only %d passes ran beside the writers", passes)
	}
	for w, root := range roots {
		if got, err := readFile(st, root); err != nil || !bytes.Equal(got, models[w]) {
			t.Fatalf("file %d: read %d bytes, error %v; want %d", w, len(got), err, len(models[w]))
		}
	}
	if err := st.Sync(roots[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := checkFree(st, false); err != nil {
		t.Fatal(err)
	}
}

// A sweep writes over fragments that hold no live block. A mount follows
// the chain from the newest checkpoint through such fragments, so the
// pass first makes a checkpoint of the present end of the chain. Here
// the store is mounted on a disk whose only checkpoint is the format's,
// as a crash can leave it for the length of a segment.
func TestCollectCheckpoint(t *testing.T) {
	st, d := newTestStore(t, 8*64*1024, testConfig)
	initial := append([]byte(nil), d.data...)
	nformat := len(d.writes)

	// garbage through the first segment into the second, and then the
	// file to keep
	for i := 0; st.sm.tip < uint64(testConfig.Segmentsz); i++ {
		data := bytes.Repeat([]byte{byte(i)}, 6000)
		root, err := st.Write(0, 0, 0, len(data), data, BTData)
		if err == nil {
			err = st.Sync(root)
		}
		if err == nil {
			err = st.Forget(root)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	want := map[string][]byte{"keep": bytes.Repeat([]byte("kept "), 500)}
	writeNamed(t, st, "keep", want["keep"])
	if err := st.bc.Commit(1); err != nil {
		t.Fatal(err)
	}

	// the disk without the checkpoints written since the format
	state := initial
	nck := 0
	for _, w := range d.writes[nformat:] {
		if w.off == CKSize || w.off == 2*CKSize {
			nck++
			continue
		}
		copy(state[w.off:], w.data)
	}
	if nck == 0 {
		t.Fatal("no checkpoint was written when the chain entered the second segment")
	}
	st.Close()

	d = &memDisk{data: state}
	st, err := OpenDisk(d, testConfig)
	if err != nil {
		t.Fatal(err)
	}
	checkNamed(t, st, []string{"keep"}, want)
	c, err := st.Collect()
	if err != nil {
		t.Fatal(err)
	}
	if c.Gained < uint64(testConfig.Segmentsz)/2 {
		t.Fatalf("the pass: %+v", *c)
	}

	// a crash right after the pass
	st2, err := OpenDisk(&memDisk{data: append([]byte(nil), d.data...)}, testConfig)
	if err != nil {
		t.Fatal(err)
	}
	checkNamed(t, st2, []string{"keep"}, want)
	if _, err := checkFree(st2, false); err != nil {
		t.Error(err)
	}
	st2.Close()
	st.Close()
}

// A pass leaves alone a segment that the allocator holds free blocks of,
// though nothing is written there yet when the pass begins.
func TestSweepLeavesHeld(t *testing.T) {
	const segsz = 64 * 1024

	d := newMemDisk(3 * segsz)
	if err := FormatDisk(d, 3*segsz, segsz); err != nil {
		t.Fatal(err)
	}
	sm, err := NewSegmentManager(NewDiskCache(d, 4096, 16), d, chainGap, chainGap)
	if err != nil {
		t.Fatal(err)
	}

	// A commit that does not fit in what is left of the first segment
	// makes the allocator take the second. The commit then writes
	// less, and leaves the first segment in use.
	frag, err := sm.AllocFragment(100, 2*segsz)
	if err != nil {
		t.Fatal(err)
	}
	if err := sm.CommitFragment(frag, 100, IDNull, 0); err != nil {
		t.Fatal(err)
	}
	if held := heldBlocks(sm); len(held) != 2 || held[0].start/segsz != 0 || held[1].start/segsz != 1 {
		t.Fatalf("the allocator holds %v", held)
	}

	sm.startPass()
	for seg := uint64(0); seg < 2; seg++ {
		if sm.beginSweep(seg) {
			t.Errorf("the collector may sweep segment %d, which the allocator holds blocks of", seg)
		}
	}
	if !sm.beginSweep(2) {
		t.Error("the collector may not sweep a segment that nothing uses")
	}
	sm.endSweep(2, false, 0, 0, 0)

	// A segment that the allocator takes during the pass is left alone
	// too, though the allocator has gone on from it when the collector
	// comes to it.
	sm.startPass()
	sizes := make([]uint32, 60)
	for i := range sizes {
		sizes[i] = 4000
	}
	states, _, _ := writeChain(t, d, sm, sizes[:40])
	if len(states) != 40 || states[39].tip/segsz != 2 {
		t.Fatalf("%d fragments were written, and the chain ends at %d", len(states), states[len(states)-1].tip)
	}
	if sm.beginSweep(1) {
		t.Error("the collector may sweep a segment that was written into after its pass began")
	}
}

// The allocator does not take a segment whose list the collector is
// writing.
func TestSweepKeepsAllocatorOut(t *testing.T) {
	const segsz = 64 * 1024

	d := newMemDisk(2 * segsz)
	if err := FormatDisk(d, 2*segsz, segsz); err != nil {
		t.Fatal(err)
	}
	sm, err := NewSegmentManager(NewDiskCache(d, 4096, 16), d, chainGap, chainGap)
	if err != nil {
		t.Fatal(err)
	}
	sm.Lock()
	err = sm.load()
	sm.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if !sm.beginSweep(1) {
		t.Fatal("the collector may not sweep a segment that nothing uses")
	}
	if sm.beginSweep(0) {
		t.Fatal("the collector may sweep the segment in which the chain ends")
	}

	sizes := make([]uint32, 40)
	for i := range sizes {
		sizes[i] = 4000
	}
	states, _, _ := writeChain(t, d, sm, sizes)
	if len(states) == len(sizes) || len(states) == 0 || states[len(states)-1].tip >= segsz {
		t.Fatalf("%d fragments were written, and the chain ends at %d", len(states), states[len(states)-1].tip)
	}

	sm.endSweep(1, false, 0, 0, 0)
	states, _, _ = writeChain(t, d, sm, sizes[:3])
	if len(states) != 3 || states[2].tip < segsz {
		t.Fatalf("after the sweep %d fragments were written, and the chain ends at %d", len(states), states[len(states)-1].tip)
	}
	checkListOrder(t, d, 0, segsz)
}

// A pass whose mark dropped the lists of some segments leaves the free
// lists of those segments as they were, and sweeps the others. A later
// pass, with memory for every list, sweeps them.
func TestCollectLimit(t *testing.T) {
	st, d, root := limitStore(t)
	if err := st.SetRoot("records", root); err != nil {
		t.Fatal(err)
	}
	if err := st.Sync(root); err != nil {
		t.Fatal(err)
	}
	image := blockImage(t, st, root)
	all, err := st.Mark()
	if err != nil {
		t.Fatal(err)
	}
	before, err := freeLists(st, false)
	if err != nil {
		t.Fatal(err)
	}

	st.conf.Markmem = all.Memory / 2
	c, err := st.Collect()
	st.conf.Markmem = 0
	if err != nil {
		t.Fatal(err)
	}
	m := c.Mark
	if m.Dropped < 2 || m.Dropped > len(all.Segments())-2 || m.Memory > all.Memory/2 {
		t.Fatalf("the mark dropped %d lists of %d and took %d bytes of %d", m.Dropped, len(all.Segments()), m.Memory, all.Memory/2)
	}
	if c.Swept < 2 || c.Gained == 0 {
		t.Fatalf("the pass: %+v", *c)
	}
	if _, err := checkFree(st, false); err != nil {
		t.Fatal(err)
	}

	// The lists of the segments that the mark kept are those that the
	// live blocks call for; the others are as they were.
	check := func(st *Store, dropped func(seg uint64) bool) {
		t.Helper()
		tipseg := st.sm.tip / st.sm.segsz
		lists, err := freeLists(st, false)
		if err != nil {
			t.Fatal(err)
		}
		want := wantLists(t, st, map[uint64]bool{tipseg: true})
		for seg := uint64(0); seg < uint64(len(st.sm.listed)); seg++ {
			switch {
			case seg == tipseg:
			case dropped(seg):
				if fmt.Sprint(lists[seg]) != fmt.Sprint(before[seg]) {
					t.Errorf("segment %d, which the mark had no list for: the free list %v; it was %v", seg, lists[seg], before[seg])
				}
				if fmt.Sprint(lists[seg]) == fmt.Sprint(want[seg]) {
					t.Errorf("segment %d, which the mark had no list for, has nothing to sweep", seg)
				}
			case fmt.Sprint(lists[seg]) != fmt.Sprint(want[seg]):
				t.Errorf("segment %d: the free list %v, want %v", seg, lists[seg], want[seg])
			}
		}
	}
	check(st, func(seg uint64) bool {
		_, ok := m.Starts(seg)
		return !ok
	})

	c, err = st.Collect()
	if err != nil {
		t.Fatal(err)
	}
	if c.Mark.Dropped != 0 || c.Swept < m.Dropped-1 || c.Gained == 0 {
		t.Fatalf("the pass with no limit: %+v, %d lists dropped", *c, c.Mark.Dropped)
	}
	check(st, func(uint64) bool { return false })

	if err := st.Forget(root); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	if st, err = OpenDisk(d, testConfig); err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if root, err = st.Root("records"); err != nil {
		t.Fatal(err)
	}
	got := blockImage(t, st, root)
	if len(got) != len(image) {
		t.Fatalf("after a restart the root reaches %d blocks; it reached %d", len(got), len(image))
	}
	for id, data := range got {
		if !bytes.Equal(data, image[id]) {
			t.Fatalf("after a restart the block %#x changed", id)
		}
	}
}

// A segment that the allocator takes while a pass is under way is left
// for a later pass: the mark of this one knows nothing of the blocks
// written there. Here the pass is held in its mark while commits fill two
// segments and go on to a third.
func TestSweepLeavesTaken(t *testing.T) {
	d := &holdDisk{memDisk: newMemDisk(8 * 64 * 1024), held: make(chan struct{}, 1), release: make(chan struct{})}
	if err := FormatDisk(d, uint64(len(d.data)), testConfig.Segmentsz); err != nil {
		t.Fatal(err)
	}
	st, err := OpenDisk(d, testConfig)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	defer d.free()
	var roots []uint64
	file := func() {
		t.Helper()
		root, err := st.Write(0, 0, 0, 8192, bytes.Repeat([]byte{byte(len(roots))}, 8192), BTData)
		if err == nil {
			err = st.Sync(root)
		}
		if err != nil {
			t.Fatal(err)
		}
		roots = append(roots, root)
	}
	for i := 0; i < 4; i++ {
		file()
	}

	d.arm(true)
	done := make(chan error, 1)
	go func() {
		_, err := st.Collect()
		done <- err
	}()
	await(t, d, d.held, "the pass to read")
	for i := 0; i < 20; i++ {
		file()
	}
	d.release <- struct{}{}
	if err := await(t, d, done, "the pass to end"); err != nil {
		t.Fatal(err)
	}

	// The files written during the pass lie in segments that the
	// allocator has left, as well as in the one it writes into.
	tipseg := st.sm.tipSegment()
	left := map[uint64]bool{}
	for _, root := range roots[4:] {
		if seg := idOffset(diskID(t, st, root)) / st.sm.segsz; seg != tipseg {
			left[seg] = true
		}
	}
	if len(left) < 2 {
		t.Fatalf("the files written during the pass lie in %d segments besides the one that the store writes into", len(left))
	}
	if _, err := checkFree(st, false); err != nil {
		t.Fatal(err)
	}
	for i, root := range roots {
		if got, err := readFile(st, root); err != nil || !bytes.Equal(got, bytes.Repeat([]byte{byte(i)}, 8192)) {
			t.Fatalf("file %d: read %d bytes, error %v", i, len(got), err)
		}
	}
}
