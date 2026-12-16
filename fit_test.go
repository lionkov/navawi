package navawi

import (
	"bytes"
	"fmt"
	"math/rand"
	"testing"
)

// The tests of the allocator here work on lists written by hand: free
// blocks of 2,048 bytes and more are large, and those of 256 and more
// are used. The largest block has 1,968 bytes.
const (
	fitSeg   = 64 * 1024
	fitGap   = 2048
	fitFloor = 256
)

// fitBlock returns a free block of size bytes at offset off of the
// segment with the number seg.
func fitBlock(seg, off, size uint64) extent {
	return extent{seg*fitSeg + off, seg*fitSeg + off + size}
}

// fitDisk formats a disk of nseg segments and gives each the list that
// lists has for its number, which is empty if lists has none. The chain
// then ends in the first segment, where no free block is.
func fitDisk(t *testing.T, nseg uint64, lists map[uint64][]extent) *memDisk {
	t.Helper()
	d := newMemDisk(int(nseg * fitSeg))
	if err := FormatDisk(d, nseg*fitSeg, fitSeg); err != nil {
		t.Fatal(err)
	}
	sm := fitManager(t, d)
	for seg := uint64(0); seg < nseg; seg++ {
		err := sm.writeFreeBlocks(seg*fitSeg, lists[seg])
		if err == nil {
			err = sm.writeList(seg*fitSeg, lists[seg])
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	return d
}

func fitManager(t *testing.T, d *memDisk) *SegmentManager {
	t.Helper()
	sm, err := NewSegmentManager(NewDiskCache(d, 4096, 16), d, fitGap, fitFloor)
	if err != nil {
		t.Fatal(err)
	}
	return sm
}

// fitAlloc allocates a fragment for a block of size bytes and no more,
// and returns it. It checks that the fragment lies at want, and that
// the chain has number fragments once it is allocated: a fragment more
// than the caller wrote is one that only leads the chain on.
func fitAlloc(t *testing.T, sm *SegmentManager, size uint32, want uint64, number uint64) *Fragment {
	t.Helper()
	frag, err := sm.AllocFragment(size, size)
	if err != nil {
		t.Fatalf("a fragment for a block of %d bytes: %v", size, err)
	}
	if frag.offset != want || sm.number != number {
		t.Fatalf("the fragment for a block of %d bytes lies at %d, and is number %d; want it at %d, with number %d", size, frag.offset, sm.number, want, number)
	}
	return frag
}

// fitCommit writes a fragment that fitAlloc returned, for a block of
// size bytes, and tells the allocator the size of the block that the
// next fragment begins with, or zero.
func fitCommit(t *testing.T, sm *SegmentManager, frag *Fragment, size, next uint32) {
	t.Helper()
	if err := sm.CommitFragment(frag, size, IDNull, next); err != nil {
		t.Fatal(err)
	}
}

func fitFree(t *testing.T, sm *SegmentManager, what string, wantFree, wantRoom uint64) {
	t.Helper()
	if free, room, ok := sm.freeBytes(); !ok || free != wantFree || room != wantRoom {
		t.Fatalf("%s: %d bytes free, with room for %d, counted: %v; want %d and %d", what, free, room, ok, wantFree, wantRoom)
	}
}

func fitSmall(t *testing.T, sm *SegmentManager, what string, want uint64) {
	t.Helper()
	if small := sm.smallBytes(); small != want {
		t.Fatalf("%s: %d bytes are counted in small free blocks; want %d", what, small, want)
	}
}

// The free blocks of the second segment in the tests below: one too
// small to use, three small ones, two large and a small one after them;
// and those of the third, a small one and a large.
var (
	fitTiny = fitBlock(1, 4096, 200)
	fitA    = fitBlock(1, 8192, 304)
	fitB    = fitBlock(1, 12288, 600)
	fitC    = fitBlock(1, 16384, 904)
	fitD    = fitBlock(1, 20480, 3000)
	fitE    = fitBlock(1, 28672, 5000)
	fitH    = fitBlock(1, 36864, 904)
	fitF    = fitBlock(2, 4096, 504)
	fitG    = fitBlock(2, 8192, 2400)
)

func fitLists() map[uint64][]extent {
	return map[uint64][]extent{
		1: {fitTiny, fitA, fitB, fitC, fitD, fitE, fitH},
		2: {fitF, fitG},
	}
}

// A block that does not fit what is left of the free block that the chain
// ends in goes to the nearest free block that holds it and the header of
// a fragment: onward in the segment, a small one before a large, and from
// the start of the segment when none lies onward. The next block goes on
// there for as long as it fits. A commit that knows the block to come
// names its place, and no fragment is written only to lead the chain
// there. What goes into small free blocks takes none of the room that is
// promised, which is in the large ones.
func TestFitNearest(t *testing.T) {
	d := fitDisk(t, 3, fitLists())
	sm := fitManager(t, d)

	// The chain ends where no free block is. A fragment leads it to
	// the first block that holds the first block: of the second
	// segment, whose list has the most in large free blocks.
	frag := fitAlloc(t, sm, 100, fitA.start, 2)
	large := uint64(3000 + 5000 + 2400)
	room := large - 3*fitGap
	fitFree(t, sm, "a fragment in a small free block", large, room)

	// The small free blocks of that segment are counted, less the
	// place of the fragment. Those of the third are not: its list was
	// read from the disk, and its record counts the large ones alone.
	fitSmall(t, sm, "a fragment in a small free block", 304-uint64(fragmentSize(100))+600+904+904)
	sm.Lock()
	for _, e := range heldBlocks(sm) {
		if e.end-e.start < fitFloor {
			t.Errorf("the allocator holds the free block %v, of less than %d bytes", e, fitFloor)
		}
	}
	sm.Unlock()

	// The block to come does not fit the rest of the free block, nor
	// the next free block: the fragment names the one after that.
	fitCommit(t, sm, frag, 100, 700)
	fitFree(t, sm, "a fragment written into a small free block", large, room)

	// What the fragment left of its free block is too small to use:
	// it is lost, and counted no longer.
	fitSmall(t, sm, "a fragment written into a small free block", 600+904+904)
	frag = fitAlloc(t, sm, 700, fitC.start, 3)
	fitCommit(t, sm, frag, 700, 1500)
	fitFree(t, sm, "two fragments written into small free blocks", large, room)
	fitSmall(t, sm, "two fragments written into small free blocks", 600+904)

	// No small free block holds the next: the nearest large one. What
	// the fragment leaves of it is less than a large free block, and
	// promises no room.
	frag = fitAlloc(t, sm, 1500, fitD.start, 4)
	rest := uint64(3000 - fragmentSize(1500))
	fitFree(t, sm, "a fragment in a large free block", rest+5000+2400, room-(3000-fitGap))
	fitCommit(t, sm, frag, 1500, 0)

	// A block that fits goes on where the chain ends.
	frag = fitAlloc(t, sm, 1000, fitD.start+uint64(fragmentSize(1500)), 5)
	fitCommit(t, sm, frag, 1000, 0)

	// One that does not, of which the commit before knew nothing: a
	// fragment leads the chain on. A large free block lies onward, and
	// past it a small one that holds the block: the small one, though
	// one behind the end of the chain holds the block as well. What
	// was left of the free block that the chain leaves, after the
	// fragment that leads the chain on, is large enough to use: the
	// allocator keeps it, as a small free block.
	frag = fitAlloc(t, sm, 550, fitH.start, 7)
	fitFree(t, sm, "a fragment in a small free block past a large one", 5000+2400, room-(3000-fitGap))
	left := uint64(3000 - fragmentSize(1500) - fragmentSize(1000) - FGHeaderSize)
	if left < fitFloor {
		t.Fatalf("%d bytes are left of the free block that the chain leaves; the test is of a small free block there", left)
	}
	fitSmall(t, sm, "a fragment in a small free block past a large one", 600+left+904-uint64(fragmentSize(550)))

	// No free block onward holds the next: the first small one from
	// the start of the segment that does, though a large one lies
	// nearer.
	fitCommit(t, sm, frag, 550, 400)
	frag = fitAlloc(t, sm, 400, fitB.start, 8)

	// No small free block holds the next: the large one that was
	// passed over twice.
	fitCommit(t, sm, frag, 400, 1000)

	sm.Lock()
	n, nbytes := sm.nfitted, sm.nfittedbytes
	tip, number := sm.tip, sm.number
	sm.Unlock()
	if want := uint64(fragmentSize(100) + fragmentSize(700) + fragmentSize(550) + fragmentSize(400)); n != 4 || nbytes != want {
		t.Errorf("%d fragments of %d bytes are counted as written into small free blocks; want 4 of %d", n, nbytes, want)
	}
	if tip != fitE.start {
		t.Errorf("the chain ends at %d; want it in the large free block at %d", tip, fitE.start)
	}

	// A mount follows the chain through all of them.
	sm = fitManager(t, d)
	if sm.tip != tip || sm.number != number {
		t.Errorf("after a mount the chain ends at %d with fragment %d; it ended at %d with %d", sm.tip, sm.number, tip, number)
	}
}

// What the chain leaves of a free block, when the block to come does not
// fit there, stays with the allocator if it is large enough to use. It is
// counted as a small free block, takes a later block that fits it, and
// goes back on its segment's list when the store is closed. None of that
// touches the room that is promised.
//
// The allocator used to drop what the chain left, until a pass of the
// collector listed it again: on a full disk where single files had died,
// three fifths of the bytes in small free blocks were such ends.
func TestFitKeepsEnd(t *testing.T) {
	d := fitDisk(t, 3, fitLists())
	sm := fitManager(t, d)
	large := uint64(3000 + 5000 + 2400)
	room := large - 3*fitGap
	frag := fitAlloc(t, sm, 100, fitA.start, 2)
	fitCommit(t, sm, frag, 100, 500)
	frag = fitAlloc(t, sm, 500, fitB.start, 3)
	fitCommit(t, sm, frag, 500, 300)

	// The block to come does not fit the rest of the third small free
	// block, which is large enough to use. The chain goes to the small
	// one past the large ones.
	frag = fitAlloc(t, sm, 300, fitC.start, 4)
	fitCommit(t, sm, frag, 300, 600)
	endC := extent{fitC.start + uint64(fragmentSize(300)), fitC.end}
	if n := endC.end - endC.start; n < uint64(fragmentSize(500)) || n >= uint64(fragmentSize(600)) {
		t.Fatalf("%d bytes are left of the free block that the chain leaves; the test is of an end that holds the block after the next", n)
	}
	fitSmall(t, sm, "the chain left a small free block", endC.end-endC.start+904)
	fitFree(t, sm, "the chain left a small free block", large, room)

	// The block after that fits what was kept, behind the end of the
	// chain, and goes there, not to a large free block. What the
	// chain leaves this time is kept as well.
	frag = fitAlloc(t, sm, 600, fitH.start, 5)
	fitCommit(t, sm, frag, 600, 500)
	endH := extent{fitH.start + uint64(fragmentSize(600)), fitH.end}
	if n := endH.end - endH.start; n < fitFloor {
		t.Fatalf("%d bytes are left of the free block that the chain leaves; the test is of an end large enough to use", n)
	}
	frag = fitAlloc(t, sm, 500, endC.start, 6)
	fitSmall(t, sm, "a fragment in what the chain had left", endC.end-endC.start-uint64(fragmentSize(500))+endH.end-endH.start)
	fitFree(t, sm, "a fragment in what the chain had left", large, room)
	sm.Lock()
	held := heldBlocks(sm)
	sm.Unlock()
	if want := []extent{endC, fitD, fitE, endH}; fmt.Sprint(held) != fmt.Sprint(want) {
		t.Fatalf("the allocator holds %v; want %v", held, want)
	}

	// The fragment fills what was kept. The allocator still holds the
	// other end, and puts it on the list with the large free blocks.
	fitCommit(t, sm, frag, 500, 0)
	if sm.tip != fitE.start {
		t.Fatalf("the chain ends at %d; want it in the largest free block, at %d", sm.tip, fitE.start)
	}
	tip, number := sm.tip, sm.number
	if err := sm.release(); err != nil {
		t.Fatal(err)
	}
	first, free, count, err := readList(sm.dc, fitSeg)
	if err != nil {
		t.Fatal(err)
	}
	blocks, err := sm.readFreeBlocks(fitSeg, first)
	if err != nil {
		t.Fatal(err)
	}
	if want := []extent{fitD, fitE, endH}; fmt.Sprint(blocks) != fmt.Sprint(want) {
		t.Fatalf("the list of the second segment is %v; want %v", blocks, want)
	}
	if free != 3000+5000 || count != 2 || uint64(sm.small[1]) != endH.end-endH.start {
		t.Errorf("the record of the list counts %d bytes in %d large free blocks, and the allocator %d in small ones; want %d in 2, and %d", free, count, sm.small[1], 3000+5000, endH.end-endH.start)
	}

	// A mount follows the chain into what was kept and out of it.
	sm = fitManager(t, d)
	if sm.tip != tip || sm.number != number {
		t.Errorf("after a mount the chain ends at %d with fragment %d; it ended at %d with %d", sm.tip, sm.number, tip, number)
	}
}

// A fragment that fills its free block names another for the fragment to
// come, of which it knows nothing: the largest that the allocator holds.
func TestFitFillsBlock(t *testing.T) {
	d := fitDisk(t, 3, fitLists())
	sm := fitManager(t, d)
	frag := fitAlloc(t, sm, 100, fitA.start, 2)
	fitCommit(t, sm, frag, 100, 560)

	// A block that fits a free block and leaves no room there for the
	// header of the next fragment.
	frag = fitAlloc(t, sm, 560, fitB.start, 3)
	if frag.size != 600 {
		t.Fatalf("the fragment has %d bytes of the free block's 600", frag.size)
	}
	fitCommit(t, sm, frag, 560, 0)
	fitAlloc(t, sm, 100, fitE.start, 4)
}

// The allocator's free blocks go back on the lists when the store is
// closed, the small ones among them, in the order of their addresses, and
// the record of a list counts its large blocks. The store that opens the
// disk finds the free block that the chain ends in, which need not be
// the first of its list, and goes on there.
func TestFitRelease(t *testing.T) {
	d := fitDisk(t, 3, fitLists())
	sm := fitManager(t, d)
	frag := fitAlloc(t, sm, 100, fitA.start, 2)
	fitCommit(t, sm, frag, 100, 1500)
	frag = fitAlloc(t, sm, 1500, fitD.start, 3)
	fitCommit(t, sm, frag, 1500, 0)
	frag = fitAlloc(t, sm, 600, fitD.start+uint64(fragmentSize(1500)), 4)
	fitCommit(t, sm, frag, 600, 0)
	tip := fitD.start + uint64(fragmentSize(1500)+fragmentSize(600))
	rest := extent{tip, fitD.end}
	if n := rest.end - rest.start; n < fitFloor || n >= fitGap {
		t.Fatalf("%d bytes are left of the free block that the chain ends in; the test is of a small free block there", n)
	}

	nwrites := len(d.writes)
	if err := sm.release(); err != nil {
		t.Fatal(err)
	}
	checkListOrder(t, d, nwrites, fitSeg)
	want := []extent{fitB, fitC, rest, fitE, fitH}
	first, free, count, err := readList(sm.dc, fitSeg)
	if err != nil {
		t.Fatal(err)
	}
	blocks, err := sm.readFreeBlocks(fitSeg, first)
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(blocks) != fmt.Sprint(want) {
		t.Fatalf("the list of the second segment is %v; want %v", blocks, want)
	}
	if free != 5000 || count != 1 || sm.listed[1] != 5000 || sm.nlisted[1] != 1 {
		t.Fatalf("the record of the list counts %d bytes in %d large free blocks, and the allocator %d in %d; want 5000 in 1", free, count, sm.listed[1], sm.nlisted[1])
	}
	if want := uint32(600 + 904 + 904 + rest.end - rest.start); sm.small[1] != want {
		t.Errorf("the allocator counts %d bytes in the small free blocks of the list; want %d", sm.small[1], want)
	}
	fitFree(t, sm, "the lists after a release", 5000+2400, 5000+2400-2*fitGap)

	// The store that opens the disk goes on where the chain ends, and
	// holds the other free blocks of the list.
	sm = fitManager(t, d)
	number := sm.number
	fitAlloc(t, sm, 100, tip, number)
	sm.Lock()
	held := heldBlocks(sm)
	sm.Unlock()
	if want := []extent{fitB, fitC, rest, fitE, fitH}; fmt.Sprint(held) != fmt.Sprint(want) {
		t.Errorf("after a mount the allocator holds %v; want %v", held, want)
	}
}

// The free blocks of the tests below, in three segments that the
// allocator takes in turn: the fourth segment first, which has the most
// in large free blocks.
var (
	fitS1  = fitBlock(1, 4096, 904)
	fitL1  = fitBlock(1, 8192, 2100)
	fitS2a = fitBlock(2, 4096, 304)
	fitS2b = fitBlock(2, 8192, 400)
	fitL2  = fitBlock(2, 12288, 3000)
	fitS3a = fitBlock(3, 4096, 304)
	fitS3b = fitBlock(3, 6144, 304)
	fitS3c = fitBlock(3, 8192, 504)
	fitL3  = fitBlock(3, 12288, 3960)
)

// fitThree returns an allocator that has taken the three segments, each
// when no free block that it held had room for the block to be written.
// It holds two small free blocks of the fourth segment and two of the
// third, and a small one of the second, where the chain ends, in what is
// left of a large one. Before it takes the last segment, maxheld is set.
func fitThree(t *testing.T, maxheld int) *SegmentManager {
	t.Helper()
	d := fitDisk(t, 4, map[uint64][]extent{
		1: {fitS1, fitL1},
		2: {fitS2a, fitS2b, fitL2},
		3: {fitS3a, fitS3b, fitS3c, fitL3},
	})
	sm := fitManager(t, d)
	frag := fitAlloc(t, sm, 100, fitS3a.start, 2)
	fitCommit(t, sm, frag, 100, 1900)
	frag = fitAlloc(t, sm, 1900, fitL3.start, 3)
	fitCommit(t, sm, frag, 1900, 1900)
	frag = fitAlloc(t, sm, 1900, fitL3.start+uint64(fragmentSize(1900)), 4)

	// No block held has room for the next: the chain stays, and a
	// fragment leads it on when the allocator has taken a segment.
	fitCommit(t, sm, frag, 1900, 1900)
	frag = fitAlloc(t, sm, 1900, fitL2.start, 6)
	fitCommit(t, sm, frag, 1900, 1900)
	if maxheld >= 0 {
		sm.maxheld = maxheld
	}
	frag = fitAlloc(t, sm, 1900, fitL1.start, 8)
	fitCommit(t, sm, frag, 1900, 100)
	return sm
}

// fitHeld returns the numbers of the segments that the allocator holds
// free blocks of, beside the one that the chain ends in, in the order in
// which it took them.
func fitHeld(sm *SegmentManager) []uint64 {
	sm.Lock()
	defer sm.Unlock()
	var segs []uint64
	for _, h := range sm.held {
		segs = append(segs, h.seg)
	}
	return segs
}

// Of the free blocks that hold a block, the allocator takes one of the
// segment that the chain ends in, though it lies behind the end of the
// chain and segments taken earlier have one: the chain then needs no
// checkpoint. When that segment has none, it takes the first of the
// segment that it took earliest.
func TestFitSameSegment(t *testing.T) {
	sm := fitThree(t, -1)
	if got := fmt.Sprint(fitHeld(sm)); got != "[3 2 1]" {
		t.Fatalf("the allocator holds free blocks of the segments %s", got)
	}

	at := fitL1.start + uint64(fragmentSize(1900))
	frag := fitAlloc(t, sm, 100, at, 9)
	fitCommit(t, sm, frag, 100, 350)
	frag = fitAlloc(t, sm, 350, fitS1.start, 10)
	fitCommit(t, sm, frag, 350, 350)
	frag = fitAlloc(t, sm, 350, fitS1.start+uint64(fragmentSize(350)), 11)

	// The second segment has no block for the next. The fourth, which
	// the allocator took first, has one after two that are too small,
	// and the third has a smaller one that holds it as well.
	fitCommit(t, sm, frag, 350, 350)
	fitAlloc(t, sm, 350, fitS3c.start, 12)
	if sm.ck.addr != fitS3c.start {
		t.Errorf("the chain went to another segment, and the newest checkpoint names %d, not its end at %d", sm.ck.addr, fitS3c.start)
	}
}

// When a pass of the collector begins, the allocator lets go of the
// small free blocks that it holds in segments where it holds no large
// one and the chain does not end. The pass may sweep those segments, and
// no other that the allocator holds blocks of.
func TestFitStartPass(t *testing.T) {
	sm := fitThree(t, -1)
	sm.startPass()
	if got := fmt.Sprint(fitHeld(sm)); got != "[1]" {
		t.Fatalf("after the start of a pass the allocator holds free blocks of the segments %s; want those of the second, where the chain ends", got)
	}
	for seg, want := range []bool{0: true, 1: false, 2: true, 3: true} {
		if got := sm.beginSweep(uint64(seg)); got != want {
			t.Errorf("the collector may sweep segment %d: %v; want %v", seg, got, want)
		}
	}

	// A segment with a large free block held stays the allocator's.
	sm = fitThree(t, -1)
	sm.Lock()
	sm.hold(3, []extent{fitBlock(3, 32768, 2048)})
	sm.Unlock()
	sm.startPass()
	if got := fmt.Sprint(fitHeld(sm)); got != "[1 3]" {
		t.Errorf("after the start of a pass the allocator holds free blocks of the segments %s; want the second, where the chain ends, and the fourth, with a large free block", got)
	}
}

// The allocator holds no more free blocks than its limit beside those of
// the segment that it took last: past it, it lets go of the segments
// that it took first, and never of the one that the chain ends in.
func TestFitLimit(t *testing.T) {
	// Two blocks of the fourth segment and two of the third are held
	// when the second is taken; the chain ends in the third.
	sm := fitThree(t, 3)
	if got := fmt.Sprint(fitHeld(sm)); got != "[2 1]" {
		t.Errorf("with a limit of 3 free blocks the allocator holds those of the segments %s; want [2 1]", got)
	}
	sm = fitThree(t, 4)
	if got := fmt.Sprint(fitHeld(sm)); got != "[3 2 1]" {
		t.Errorf("with a limit of 4 free blocks the allocator holds those of the segments %s; want [3 2 1]", got)
	}
	sm = fitThree(t, 0)
	if got := fmt.Sprint(fitHeld(sm)); got != "[2 1]" {
		t.Errorf("with a limit of no free block the allocator holds those of the segments %s; want [2 1], the chain's and the last taken", got)
	}
}

// A commit whose blocks do not fit one free block tells the allocator
// the block that the next fragment begins with, and each fragment names
// the place of the next. No fragment is written only to lead the chain
// from one free block to another.
func TestFitNamesNext(t *testing.T) {
	conf := testConfig
	conf.Maxuncommitted = 4 * 1024 * 1024
	st, _ := newTestStore(t, 4*int(conf.Segmentsz), conf)
	defer st.Close()

	// A file of more than a segment, on a new disk, where a segment
	// is one free block.
	data := make([]byte, conf.Segmentsz+conf.Segmentsz/2)
	root, err := st.Write(0, 0, 0, len(data), data, BTData)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Sync(root); err != nil {
		t.Fatal(err)
	}
	if cnt := st.Counters(); cnt.Fragments != 2 || cnt.Jumps != 1 {
		t.Errorf("the commit of a file that takes two free blocks wrote %d fragments, %d of them not followed by the next; want 2 and 1", cnt.Fragments, cnt.Jumps)
	}
}

// fitHoles makes a store whose disk has small holes among live files:
// small files are written together, the chain is led out of their
// segments, and every second file is removed. It returns the store, its
// disk, the files that are left by name, and the pass that lists the
// holes.
func fitHoles(t *testing.T, conf Config) (*Store, *memDisk, map[string][]byte, *Collection) {
	t.Helper()
	const nfiles = 400

	st, d := newTestStore(t, 8*int(conf.Segmentsz), conf)
	rnd := rand.New(rand.NewSource(13))
	want := map[string][]byte{}
	var names []string
	for i := 0; i < nfiles; i++ {
		data := make([]byte, 300+rnd.Intn(500))
		rnd.Read(data)
		name := fmt.Sprintf("small %d", i)
		writeNamed(t, st, name, data)
		names = append(names, name)
		want[name] = data
	}
	if err := st.bc.Commit(1); err != nil {
		t.Fatal(err)
	}
	filler, err := st.Write(0, 0, 0, int(conf.Segmentsz), make([]byte, conf.Segmentsz), BTData)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Sync(filler); err != nil {
		t.Fatal(err)
	}
	if err := st.Forget(filler); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < nfiles; i += 2 {
		if err := st.SetRoot(names[i], IDNull); err != nil {
			t.Fatal(err)
		}
		delete(want, names[i])
	}
	if err := st.bc.Commit(1); err != nil {
		t.Fatal(err)
	}
	c, err := st.Collect()
	if err != nil {
		t.Fatal(err)
	}
	return st, d, want, c
}

// The sweep lists the holes that are smaller than a large free block,
// and commits write into them the blocks that fit. A store that uses no
// small free blocks leaves the holes alone.
func TestFitHoles(t *testing.T) {
	plain := testConfig
	plain.floor = plain.minGap()
	pst, _, _, pc := fitHoles(t, plain)
	defer pst.Close()
	if pc.Small != 0 || pc.Stranded == 0 || pst.Counters().Fitted != 0 {
		t.Fatalf("a store that uses no small free blocks: the pass lists %d bytes in them and leaves %d; %d fragments went into them", pc.Small, pc.Stranded, pst.Counters().Fitted)
	}

	st, d, want, c := fitHoles(t, testConfig)
	if c.Small < pc.Stranded/2 || c.Stranded >= pc.Stranded/2 {
		t.Fatalf("the pass lists %d bytes in small free blocks and leaves %d in gaps; the other store left %d", c.Small, c.Stranded, pc.Stranded)
	}

	// Files of a leaf or two are written and made durable one by one.
	rnd := rand.New(rand.NewSource(14))
	for i := 0; i < 300; i++ {
		data := make([]byte, 100+rnd.Intn(600))
		rnd.Read(data)
		name := fmt.Sprintf("later %d", i)
		writeNamed(t, st, name, data)
		if err := st.bc.Commit(1); err != nil {
			t.Fatalf("file %d: %v", i, err)
		}
		want[name] = data
	}
	cnt := st.Counters()
	if cnt.Fitted < 50 || cnt.FittedBytes < c.Small/4 {
		t.Errorf("%d fragments of %d bytes went into small free blocks, which had %d bytes", cnt.Fitted, cnt.FittedBytes, c.Small)
	}
	check := func(st *Store) {
		t.Helper()
		for name, data := range want {
			root, err := st.Root(name)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			got, err := readFile(st, root)
			if err != nil || !bytes.Equal(got, data) {
				t.Fatalf("%s: %d bytes, error %v; want %d bytes", name, len(got), err, len(data))
			}
			if err := st.Forget(root); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := checkFree(st, false); err != nil {
			t.Fatal(err)
		}
	}
	check(st)

	// The lists of a store that is closed hold small free blocks. A
	// list does not tell how much it has in them, so the first pass
	// of the store that opens the disk writes those lists again, and
	// the next pass does not.
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st, err := OpenDisk(d, testConfig)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	check(st)
	if c, err = st.Collect(); err != nil || c.Swept == 0 || c.Small == 0 {
		t.Fatalf("the first pass after a mount: %+v, error %v; want lists with small free blocks written", c, err)
	}
	// The pass leaves the segment that the chain ends in, whose list
	// the allocator takes when it next writes.
	sm := st.sm
	for seg := range sm.small {
		if uint64(seg) == sm.tip/sm.segsz {
			continue
		}
		first, _, _, err := readList(st.dc, uint64(seg)*sm.segsz)
		if err != nil {
			t.Fatal(err)
		}
		blocks, err := sm.readFreeBlocks(uint64(seg)*sm.segsz, first)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, small := sm.sizes(blocks); sm.small[seg] != small {
			t.Errorf("after the first pass the allocator counts %d bytes in the small free blocks of segment %d; its list has %d", sm.small[seg], seg, small)
		}
	}
	if c, err = st.Collect(); err != nil || c.Swept != 0 {
		t.Fatalf("the second pass after a mount: %+v, error %v; want no list written", c, err)
	}
	check(st)
}
