package navawi

import (
	"bytes"
	"math/rand"
	"testing"
)

// The smallest free block that the tests of the chain use: their
// fragments are larger than the blocks of testConfig.
const chainGap = 16 * 1024

// scanSegment calls f with the disk offset and the content of the data of
// each fragment in the segment at offset, as far as whole fragments
// follow one another from the head of the segment's body.
func scanSegment(dc *DiskCache, offset uint64, f func(offset uint64, data []byte) error) error {
	s, err := readSegmentHeader(dc, offset)
	if err != nil {
		return err
	}

	addr, end := segmentBody(offset, uint64(s.size))
	for addr+FGHeaderSize <= end {
		hdr, err := dc.ReadAll(addr, FGHeaderSize)
		if err != nil {
			return err
		}

		number, _ := gint64(hdr[8:])
		next, _, data, err := readFragment(dc, uint64(s.size), addr, number)
		if err != nil {
			return err
		}

		if next == addr {
			break
		}

		if err := f(addr+FGHeaderSize, data); err != nil {
			return err
		}

		addr += FGHeaderSize + uint64(len(data))
	}

	return nil
}

// A chainState is where the chain of fragments ends.
type chainState struct {
	number, tip, roottab uint64
}

func stateOf(sm *SegmentManager) chainState {
	return chainState{sm.number, sm.tip, sm.roottab}
}

// mountChain mounts the disk content data and returns where its chain
// ends.
func mountChain(data []byte) (chainState, error) {
	d := &memDisk{data: data}
	sm, err := NewSegmentManager(NewDiskCache(d, 4096, 16), d, chainGap, chainGap)
	if err != nil {
		return chainState{}, err
	}

	return stateOf(sm), nil
}

// newestCheckpoint returns the newer of the checkpoint records in the disk
// content data, as the end of a chain.
func newestCheckpoint(t *testing.T, data []byte) chainState {
	t.Helper()
	d := &memDisk{data: data}
	dc := NewDiskCache(d, 4096, 16)
	var ck *checkpoint
	for slot := 0; slot < 2; slot++ {
		c, err := readCheckpoint(dc, slot)
		if err != nil {
			t.Fatal(err)
		}
		if c != nil && (ck == nil || c.number > ck.number) {
			ck = c
		}
	}
	if ck == nil {
		t.Fatal("no valid checkpoint record")
	}
	return chainState{ck.number, ck.addr, ck.roottab}
}

// writeChain writes fragments of the given sizes of data, each with a
// root table of its own, and returns the state of the chain after each,
// with the number of disk writes made by then. Where the chain had to be
// led to the next segment before a fragment, links has the state after
// that, with the index of the fragment before. It stops at ErrFull.
func writeChain(t *testing.T, d *memDisk, sm *SegmentManager, sizes []uint32) (states []chainState, nwrites []int, links map[chainState]int) {
	t.Helper()
	links = map[chainState]int{}
	for i, size := range sizes {
		before := stateOf(sm)
		frag, err := sm.AllocFragment(size, size)
		if err == ErrFull {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if stateOf(sm) != before {
			links[stateOf(sm)] = i - 1
		}

		for j := range frag.Data {
			frag.Data[j] = byte(i)
		}
		if uint32(len(frag.Data)) < size {
			t.Fatalf("fragment %d: room for %d bytes, asked for %d", i, len(frag.Data), size)
		}
		if err := sm.CommitFragment(frag, size, uint64(1000+i)*blockAlign, 0); err != nil {
			t.Fatal(err)
		}

		states = append(states, stateOf(sm))
		nwrites = append(nwrites, len(d.writes))
	}

	return states, nwrites, links
}

// The chain of fragments leads from the checkpoint through the segments.
// A mount of the disk as it is after any fragment finds the end of the
// chain where the writer left it, with the root table of that fragment,
// and writes go on from there. When the last segment has no room, writes
// fail and the disk still mounts.
func TestChain(t *testing.T) {
	const segsz = 64 * 1024

	d := newMemDisk(3 * segsz)
	if err := FormatDisk(d, 3*segsz, segsz); err != nil {
		t.Fatal(err)
	}

	sm, err := NewSegmentManager(NewDiskCache(d, 4096, 16), d, chainGap, chainGap)
	if err != nil {
		t.Fatal(err)
	}
	if want := (chainState{1, 3 * CKSize, IDNull}); stateOf(sm) != want {
		t.Fatalf("a formatted disk: chain %+v, want %+v", stateOf(sm), want)
	}

	// Sizes that leave every amount of room at the end of a segment:
	// none, less than a fragment header, and more.
	rnd := rand.New(rand.NewSource(1))
	var sizes []uint32
	for i := 0; i < 200; i++ {
		sizes = append(sizes, uint32(rnd.Intn(6000))&^7+uint32(rnd.Intn(2))*uint32(rnd.Intn(8)))
	}

	initial := append([]byte(nil), d.data...)
	nformat := len(d.writes)
	states, nwrites, links := writeChain(t, d, sm, sizes)
	if len(links) == 0 {
		t.Fatal("no fragment had to be led to the next segment")
	}
	if len(states) == len(sizes) || len(states) < 20 {
		t.Fatalf("%d of %d fragments fit; the disk should fill", len(states), len(sizes))
	}
	last := states[len(states)-1]
	if seg := last.tip / segsz; seg != 2 {
		t.Fatalf("the chain ends at %d, in segment %d", last.tip, seg)
	}

	for i, want := range states {
		state := append([]byte(nil), initial...)
		for _, w := range d.writes[nformat:nwrites[i]] {
			copy(state[w.off:], w.data)
		}
		got, err := mountChain(state)
		if err != nil || got != want {
			t.Fatalf("after fragment %d: mounted chain %+v, error %v; want %+v", i, got, err, want)
		}
		if i > 0 && want.number <= states[i-1].number {
			t.Fatalf("fragment %d has the number %d after %d", i, want.number, states[i-1].number)
		}
	}

	// Before the first segment's body, only its free list's record and
	// the checkpoint records are written. The newest checkpoint names
	// the head of the last segment that the chain entered.
	for _, w := range d.writes[nformat:] {
		list := w.off == sgListAt && len(w.data) == sgListSize
		ck := w.off == CKSize || w.off == 2*CKSize
		if w.off < 3*CKSize && !list && !(ck && len(w.data) == CKSize) {
			t.Fatalf("a write of %d bytes at %d, before the first segment's body", len(w.data), w.off)
		}
	}
	if ck := newestCheckpoint(t, d.data); ck.tip != 2*segsz+SGHeaderSize {
		t.Fatalf("the newest checkpoint record names %d; the chain entered the segment at %d", ck.tip, 2*segsz)
	}

	checkListOrder(t, d, nformat, segsz)

	// A whole fragment with another number, where the chain ends, is not
	// part of the chain: here a copy of the first fragment after the
	// third.
	state := append([]byte(nil), initial...)
	for _, w := range d.writes[nformat:nwrites[2]] {
		copy(state[w.off:], w.data)
	}
	fsize, _ := gint32(state[3*CKSize+4:])
	copy(state[states[2].tip:], state[3*CKSize:3*CKSize+uint64(fsize)])
	if got, err := mountChain(state); err != nil || got != states[2] {
		t.Fatalf("with a stale fragment after the third: chain %+v, error %v; want %+v", got, err, states[2])
	}

	// The full disk mounts, refuses a write, and is as it was.
	before := append([]byte(nil), d.data...)
	sm, err = NewSegmentManager(NewDiskCache(d, 4096, 16), d, chainGap, chainGap)
	if err != nil || stateOf(sm) != last {
		t.Fatalf("the full disk: chain %+v, error %v; want %+v", stateOf(sm), err, last)
	}
	if _, err := sm.AllocFragment(8000, 8000); err != ErrFull {
		t.Fatalf("a write to the full disk: %v", err)
	}
	if !bytes.Equal(d.data, before) {
		t.Fatal("the refused write changed the disk")
	}

	// After a checkpoint the mount reads the end of the chain from the
	// record, in either place.
	for i := 0; i < 3; i++ {
		if err := sm.Checkpoint(); err != nil {
			t.Fatal(err)
		}
		if got, err := mountChain(d.data); err != nil || got != last {
			t.Fatalf("after checkpoint %d: chain %+v, error %v; want %+v", i, got, err, last)
		}
		if ck := newestCheckpoint(t, d.data); ck != last {
			t.Fatalf("checkpoint %d records %+v; the chain ends at %+v", i, ck, last)
		}
	}
}

// Whatever a crash leaves of the writes of a chain, a mount finds the
// chain as it was after some fragment, no earlier than the last one whose
// commit had returned. Torn checkpoint records and torn fragments are
// among the states.
func TestChainCrash(t *testing.T) {
	const segsz = 64 * 1024

	d := newMemDisk(4 * segsz)
	if err := FormatDisk(d, 4*segsz, segsz); err != nil {
		t.Fatal(err)
	}
	initial := append([]byte(nil), d.data...)
	nformat := len(d.writes)
	d.syncs = nil

	sm, err := NewSegmentManager(NewDiskCache(d, 4096, 16), d, chainGap, chainGap)
	if err != nil {
		t.Fatal(err)
	}
	first := stateOf(sm)

	rnd := rand.New(rand.NewSource(2))
	var sizes []uint32
	for i := 0; i < 40; i++ {
		sizes = append(sizes, uint32(rnd.Intn(9000))&^7)
	}
	states, nwrites, known := writeChain(t, d, sm, sizes)
	if len(states) != len(sizes) || states[len(states)-1].tip/segsz < 2 {
		t.Fatalf("%d fragments, the chain ends at %d", len(states), states[len(states)-1].tip)
	}
	if err := sm.Checkpoint(); err != nil {
		t.Fatal(err)
	}

	known[first] = -1
	for i, s := range states {
		known[s] = i
	}

	writes := d.writes[nformat:]
	dsyncs := make([]int, len(d.syncs))
	for i, n := range d.syncs {
		dsyncs[i] = n - nformat
	}
	ncrashes := 0
	crashStates(initial, writes, dsyncs, true, rnd, func(what string, n int, state []byte) bool {
		ncrashes++
		got, err := mountChain(state)
		if err != nil {
			t.Errorf("crash at write %d, %s: %v", n, what, err)
			return false
		}
		i, ok := known[got]
		if !ok {
			t.Errorf("crash at write %d, %s: the chain %+v is that of no fragment", n, what, got)
			return false
		}

		// the last fragment whose commit had returned
		durable := -1
		for j, nw := range nwrites {
			if nw-nformat <= n {
				durable = j
			}
		}
		if i < durable {
			t.Errorf("crash at write %d, %s: the chain ends after fragment %d; fragment %d was committed", n, what, i, durable)
			return false
		}
		return true
	})
	if ncrashes < 300 {
		t.Errorf("only %d crashes", ncrashes)
	}
}

// A disk whose size is not a whole number of segments gets the segments
// that lie whole in it. FormatDisk made one more, which ran past the end
// of the disk: the store counted room that the disk did not have, and a
// read there failed.
func TestFormatPartSegment(t *testing.T) {
	const segsz = 64 * 1024

	for _, size := range []int{segsz, segsz + 1, 2*segsz + segsz/2, 3*segsz - 1, 3 * segsz} {
		d := newMemDisk(size)
		if err := FormatDisk(d, uint64(size), segsz); err != nil {
			t.Fatalf("%d bytes: %v", size, err)
		}
		dc := NewDiskCache(d, 4096, 16)
		n := 0
		for offset := uint64(0); offset != ^uint64(0); n++ {
			s, err := readSegmentHeader(dc, offset)
			if err != nil {
				t.Fatalf("%d bytes: segment %d at %d: %v", size, n, offset, err)
			}
			if offset+uint64(s.size) > uint64(size) {
				t.Fatalf("%d bytes: segment %d at %d ends at %d", size, n, offset, offset+uint64(s.size))
			}
			offset = s.next
		}
		if n != size/segsz {
			t.Errorf("%d bytes: %d segments, want %d", size, n, size/segsz)
		}
		if _, err := NewSegmentManager(dc, d, 4096, 4096); err != nil {
			t.Errorf("%d bytes: %v", size, err)
		}
	}

	d := newMemDisk(segsz)
	if err := FormatDisk(d, segsz-1, segsz); err == nil {
		t.Error("formatted a disk smaller than a segment")
	}
}

// A disk with no valid checkpoint record does not mount.
func TestNoCheckpoint(t *testing.T) {
	const segsz = 64 * 1024

	d := newMemDisk(2 * segsz)
	if err := FormatDisk(d, 2*segsz, segsz); err != nil {
		t.Fatal(err)
	}
	d.data[CKSize+10] ^= 1
	if s, err := mountChain(d.data); err == nil {
		t.Fatalf("mounted a disk with no checkpoint: %+v", s)
	}
}

// When the allocator holds one free block and can take no other, a
// fragment may fill the block only up to the room for the header of the
// next fragment: the chain must have a place to go on from.
func TestLastFreeBlock(t *testing.T) {
	const (
		segsz  = 64 * 1024
		mingap = 24000
	)

	d := newMemDisk(segsz)
	if err := FormatDisk(d, segsz, segsz); err != nil {
		t.Fatal(err)
	}
	sm, err := NewSegmentManager(NewDiskCache(d, 4096, 16), d, mingap, mingap)
	if err != nil {
		t.Fatal(err)
	}
	write := func(size uint32) error {
		frag, err := sm.AllocFragment(size, size)
		if err != nil {
			return err
		}
		return sm.CommitFragment(frag, size, IDNull, 0)
	}
	for _, size := range []uint32{23000, 10000} {
		if err := write(size); err != nil {
			t.Fatal(err)
		}
	}
	room := uint32(segsz - sm.tip)

	// A fragment that would leave less than a header's room is refused;
	// one that leaves just that is written.
	if err := write(room - 2*FGHeaderSize + 8); err != ErrFull {
		t.Fatalf("a fragment that leaves %d bytes of the last free block: %v", FGHeaderSize-8, err)
	}
	if err := write(room - 2*FGHeaderSize); err != nil {
		t.Fatalf("a fragment that leaves %d bytes of the last free block: %v", FGHeaderSize, err)
	}
	if sm.tip != segsz-FGHeaderSize {
		t.Fatalf("the chain ends at %d", sm.tip)
	}
	if err := write(8); err != ErrFull {
		t.Fatalf("a fragment for which no room is left: %v", err)
	}
	want := stateOf(sm)
	if got, err := mountChain(d.data); err != nil || got != want {
		t.Fatalf("the full disk mounts with the chain %+v, error %v; want %+v", got, err, want)
	}
}
