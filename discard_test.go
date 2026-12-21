package navawi

import (
	"bytes"
	"errors"
	"fmt"
	"math/rand"
	"testing"
)

// discardFiles writes 30 files of 12,000 bytes to a new store on a disk
// of 512 KB, each named and committed, and then removes every other one.
// It returns the store, its disk, and the content of the files that
// stay, by their names.
func discardFiles(t *testing.T, conf Config) (*Store, *memDisk, map[string][]byte) {
	t.Helper()
	st, d := newTestStore(t, 512*1024, conf)
	rnd := rand.New(rand.NewSource(11))
	kept := map[string][]byte{}
	roots := map[string]uint64{}
	for i := 0; i < 30; i++ {
		name := fmt.Sprintf("file %d", i)
		data := make([]byte, 12000)
		rnd.Read(data)
		root, err := st.Write(0, 0, 0, len(data), data, BTData)
		if err == nil {
			err = st.SetRoot(name, root)
		}
		if err == nil {
			err = st.Sync(root)
		}
		if err != nil {
			t.Fatal(err)
		}
		roots[name] = root
		if i%2 == 1 {
			kept[name] = data
		}
	}
	for name, root := range roots {
		if kept[name] != nil {
			continue
		}
		err := st.SetRoot(name, IDNull)
		if err == nil {
			err = st.Forget(root)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := st.Sync(roots["file 1"]); err != nil {
		t.Fatal(err)
	}
	for name, root := range roots {
		if kept[name] != nil {
			if err := st.Forget(root); err != nil {
				t.Fatal(err)
			}
		}
	}
	return st, d, kept
}

// checkKept reads the named files and compares them with their content.
func checkKept(t *testing.T, st *Store, kept map[string][]byte) {
	t.Helper()
	for name, data := range kept {
		root, err := st.Root(name)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		got, err := readFile(st, root)
		if err != nil || !bytes.Equal(got, data) {
			t.Fatalf("%s is not what was written, error %v", name, err)
		}
		if err := st.Forget(root); err != nil {
			t.Fatal(err)
		}
	}
}

// A pass of a store with Config.Discard tells the disk of each free block
// on the lists that it writes, of all of the block but its header, when
// the lists are durable and before the allocator may take them, and of
// nothing else. The disk makes garbage of those bytes. The files that
// stay are read from the disk as they were written, the lists are whole,
// and the store writes into the free blocks. A pass that writes no list
// tells the disk of nothing.
func TestDiscard(t *testing.T) {
	conf := testConfig
	conf.Discard = true
	st, d, kept := discardFiles(t, conf)
	if len(d.discards) != 0 {
		t.Fatalf("%d discards before any pass", len(d.discards))
	}

	// While the disk is told of a free block, the allocator is kept
	// from the block's segment: it writes nothing there meanwhile.
	d.discarding = func(off, n int64) {
		seg := uint64(off) / st.sm.segsz
		st.sm.Lock()
		sweeping := st.sm.sweeping[seg]
		st.sm.Unlock()
		if !sweeping {
			t.Errorf("the discard at offset %d: the allocator may take segment %d", off, seg)
		}
	}
	nwrites := len(d.writes)
	c, err := st.Collect()
	d.discarding = nil
	if err != nil {
		t.Fatal(err)
	}
	if c.Swept == 0 || c.Discarded == 0 {
		t.Fatalf("the pass: %+v", *c)
	}

	// Each discard is the body of a free block on a list, and of a
	// block of its own.
	lists, err := freeLists(st, false)
	if err != nil {
		t.Fatal(err)
	}
	bodies := map[extent]bool{}
	for _, blocks := range lists {
		for _, e := range blocks {
			bodies[extent{e.start + FBHeaderSize, e.end}] = true
		}
	}
	total := uint64(0)
	for _, e := range d.discards {
		if !bodies[e] {
			t.Fatalf("the discard of %d to %d is not what follows the header of a free block on a list", e.start, e.end)
		}
		delete(bodies, e)
		total += e.end - e.start
	}
	if len(d.discards) != c.Blocks || total != c.Discarded || c.Discarded != st.Counters().Discarded {
		t.Errorf("%d discards of %d bytes; the pass lists %d free blocks and counts %d bytes discarded, the store %d",
			len(d.discards), total, c.Blocks, c.Discarded, st.Counters().Discarded)
	}

	// The discards follow the sync of the records, with no other write
	// between or among them.
	first := -1
	for i := nwrites; i < len(d.writes); i++ {
		if w := d.writes[i]; w.discard && first < 0 {
			first = i
		} else if !w.discard && first >= 0 {
			t.Fatalf("write %d, at offset %d, follows the discard that is write %d", i, w.off, first)
		}
	}
	if first < 0 || d.syncs[len(d.syncs)-1] != first {
		t.Fatalf("the first discard is write %d, and the last sync covers %d writes", first, d.syncs[len(d.syncs)-1])
	}
	checkListOrder(t, d, 0, uint64(conf.Segmentsz))

	if _, err := checkFree(st, false); err != nil {
		t.Fatal(err)
	}
	checkKept(t, st, kept)

	ndiscards := len(d.discards)
	if c, err = st.Collect(); err != nil || c.Swept != 0 || c.Discarded != 0 || len(d.discards) != ndiscards {
		t.Fatalf("a second pass: %+v, error %v, %d discards more", c, err, len(d.discards)-ndiscards)
	}

	// The disk is read, not the caches.
	reopen := func() {
		t.Helper()
		if err := st.Close(); err != nil {
			t.Fatal(err)
		}
		if st, err = OpenDisk(d, conf); err != nil {
			t.Fatal(err)
		}
		if _, err := checkFree(st, false); err != nil {
			t.Fatal(err)
		}
		checkKept(t, st, kept)
	}
	reopen()

	// New files, more than the segments that were never written hold,
	// go into the blocks that were discarded.
	rnd := rand.New(rand.NewSource(12))
	for i := 0; i < 16; i++ {
		name := fmt.Sprintf("new file %d", i)
		data := make([]byte, 12000)
		rnd.Read(data)
		root, err := st.Write(0, 0, 0, len(data), data, BTData)
		if err == nil {
			err = st.SetRoot(name, root)
		}
		if err == nil {
			err = st.Sync(root)
		}
		if err == nil {
			err = st.Forget(root)
		}
		if err != nil {
			t.Fatal(err)
		}
		kept[name] = data
	}
	into := 0
	for _, w := range d.writes[first+ndiscards:] {
		for _, e := range d.discards {
			if !w.discard && uint64(w.off) >= e.start && uint64(w.off) < e.end {
				into++
				break
			}
		}
	}
	if into == 0 {
		t.Errorf("no write went into a block that was discarded")
	}
	checkKept(t, st, kept)
	reopen()
	st.Close()
}

// A store without Config.Discard tells the disk of nothing.
func TestNoDiscard(t *testing.T) {
	st, d, kept := discardFiles(t, testConfig)
	defer st.Close()
	c, err := st.Collect()
	if err != nil {
		t.Fatal(err)
	}
	if c.Swept == 0 || c.Discarded != 0 || len(d.discards) != 0 {
		t.Fatalf("the pass: %+v, with %d discards", *c, len(d.discards))
	}
	checkKept(t, st, kept)
}

// A store with Config.Discard opens on a disk that cannot be told, and
// works there as it does without the setting: a pass frees the space of
// what was removed and tells the disk of nothing.
func TestDiscardCannot(t *testing.T) {
	st, d, kept := discardFiles(t, testConfig)
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	conf := testConfig
	conf.Discard = true
	st, err := OpenDisk(struct{ Disk }{d}, conf)
	if err != nil {
		t.Fatalf("a disk with no Discard, and Config.Discard: %v", err)
	}
	defer st.Close()
	c, err := st.Collect()
	if err != nil {
		t.Fatal(err)
	}
	if c.Swept == 0 || c.Gained == 0 || c.Discarded != 0 || st.Counters().Discarded != 0 || len(d.discards) != 0 {
		t.Fatalf("the pass: %+v, with %d discards", *c, len(d.discards))
	}
	checkKept(t, st, kept)
}

// A discard that fails fails its pass, with the disk's error. The lists
// that the pass wrote stand: the store has the room, the files that stay
// are whole, and the next pass finds the lists written.
func TestDiscardFails(t *testing.T) {
	conf := testConfig
	conf.Discard = true
	st, d, kept := discardFiles(t, conf)
	defer st.Close()
	before, _, _ := st.sm.freeBytes()

	failure := errors.New("the disk does not discard")
	d.Lock()
	d.discardErr = failure
	d.Unlock()
	if _, err := st.Collect(); !errors.Is(err, failure) {
		t.Fatalf("the pass: error %v", err)
	}
	after, _, _ := st.sm.freeBytes()
	if after <= before {
		t.Fatalf("%d bytes are in large free blocks; %d were before the pass", after, before)
	}
	if _, err := checkFree(st, false); err != nil {
		t.Fatal(err)
	}
	checkKept(t, st, kept)

	d.Lock()
	d.discardErr = nil
	d.Unlock()
	if c, err := st.Collect(); err != nil || c.Swept != 0 {
		t.Fatalf("the next pass: %+v, error %v", c, err)
	}
	checkKept(t, st, kept)
}
