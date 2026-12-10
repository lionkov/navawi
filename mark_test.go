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
		starts := m.Starts(seg)
		if len(starts) != m.Count(seg) || len(starts) == 0 {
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
