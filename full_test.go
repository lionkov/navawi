package navawi

import (
	"bytes"
	"fmt"
	"math/rand"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fill writes named files until a write finds the disk full, and returns
// their names. It adds the contents to want. A file is named, made
// durable and forgotten, so that only its name keeps it.
func fill(t *testing.T, st *Store, rnd *rand.Rand, prefix string, want map[string][]byte) []string {
	t.Helper()
	var names []string
	for i := 0; ; i++ {
		if i > 2000 {
			t.Fatal("the disk does not fill")
		}
		data := make([]byte, 1+rnd.Intn(8000))
		rnd.Read(data)
		root, err := st.Write(0, 0, 0, len(data), data, BTData)
		if err == ErrFull {
			return names
		}
		if err != nil {
			t.Fatalf("file %d: Write: %v", i, err)
		}
		name := fmt.Sprintf("%s %d", prefix, i)
		err = st.SetRoot(name, root)
		if err == nil {
			err = st.Sync(root)
		}
		if ferr := st.Forget(root); ferr != nil {
			t.Fatal(ferr)
		}
		if err == ErrFull {
			// The name did not get in, or did and is not durable.
			if serr := st.SetRoot(name, IDNull); serr != nil {
				t.Fatalf("file %d: taking the name away: %v", i, serr)
			}
			return names
		}
		if err != nil {
			t.Fatalf("file %d: %v", i, err)
		}
		names = append(names, name)
		want[name] = data
	}
}

// A store whose disk is full refuses the writes that make files longer,
// with ErrFull, and goes on working. The reserve is left for the writes
// that do not: files are rewritten in place and names taken away. The
// space that those free takes new files, and all of it survives a
// restart.
func TestFullStore(t *testing.T) {
	const disksz = 12 * 64 * 1024

	conf := testConfig
	conf.Reserve = 64 * 1024
	st, d := newTestStore(t, disksz, conf)
	rnd := rand.New(rand.NewSource(6))
	want := map[string][]byte{}
	names := fill(t, st, rnd, "first", want)
	size := 0
	for _, data := range want {
		size += len(data)
	}
	if size < disksz/2 {
		t.Fatalf("the disk of %d bytes is full with %d bytes in %d files", disksz, size, len(names))
	}

	// The store works: the files read, a commit succeeds, and the
	// reserve is free.
	checkNamed(t, st, names, want)
	if err := st.bc.Commit(1); err != nil {
		t.Fatalf("a commit on the full store: %v", err)
	}
	if _, err := checkFree(st, false); err != nil {
		t.Fatal(err)
	}
	sp, err := st.Space()
	if err != nil {
		t.Fatal(err)
	}
	if sp.Free < conf.Reserve || sp.Free > 2*conf.Reserve {
		t.Errorf("%d bytes are free in large free blocks on the full disk, with a reserve of %d", sp.Free, conf.Reserve)
	}

	// A write that does not make its file longer goes into the reserve.
	// Here a file is rewritten in place many times over, which takes
	// more than the reserve unless the old versions are collected.
	name := names[0]
	root, err := st.Root(name)
	if err != nil {
		t.Fatal(err)
	}
	n := len(want[name])
	for i := 0; i < 60; i++ {
		data := bytes.Repeat([]byte{byte(i)}, n)
		nroot, err := st.Write(root, 0, uint64(n), n, data, BTData)
		if err == nil {
			err = st.SetRoot(name, nroot)
		}
		if err == nil {
			err = st.Sync(nroot)
		}
		if err != nil {
			t.Fatalf("rewrite %d of a file of %d bytes on the full disk: %v", i, n, err)
		}
		if err := st.Forget(root); err != nil {
			t.Fatal(err)
		}
		root = nroot
		want[name] = data
	}
	// The disk was full for the file that fill could not write, which
	// may be longer than a leaf; and a pass that joins free blocks
	// adds to the room that they are sure to have. Small files take
	// what room there is for longer ones.
	var small []uint64
	for {
		sroot, err := st.Write(0, 0, 0, 100, make([]byte, 100), BTData)
		if err == ErrFull {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		small = append(small, sroot)
	}

	// One byte more is refused, however the write names its range.
	for _, r := range [][2]uint64{{uint64(n), uint64(n)}, {uint64(n), uint64(n) + 1}, {uint64(n) - 1, uint64(n) + 5}, {uint64(n) + 10, uint64(n) + 10}, {0, 0}} {
		count := int(r[1]-r[0]) + 1
		if r[0] >= uint64(n) {
			count = 1
		}
		if _, err := st.Write(root, r[0], r[1], count, make([]byte, count), BTData); err != ErrFull {
			t.Errorf("a write of %d bytes in place of %d to %d of a file of %d bytes, on the full disk: %v", count, r[0], r[1], n, err)
		}
	}
	// A write that makes it no longer is not, though its range runs
	// past the end.
	if nroot, err := st.Write(root, uint64(n)-4, uint64(n)+100, 4, []byte("tail"), BTData); err != nil {
		t.Errorf("a write that keeps the file's length, on the full disk: %v", err)
	} else {
		st.Forget(nroot)
	}
	if err := st.Forget(root); err != nil {
		t.Fatal(err)
	}
	letGo(t, st, small)
	checkNamed(t, st, names, want)

	// Names are taken away, and the files they kept make room.
	for i, name := range names {
		if i%2 == 1 {
			if err := st.SetRoot(name, IDNull); err != nil {
				t.Fatalf("taking a name away on the full disk: %v", err)
			}
			delete(want, name)
		}
	}
	if err := st.bc.Commit(1); err != nil {
		t.Fatal(err)
	}
	more := fill(t, st, rnd, "second", want)
	if len(more) < len(names)/4 {
		t.Errorf("after %d files were removed, %d fit", len(names)/2, len(more))
	}
	names = append(names, more...)
	checkNamed(t, st, names, want)
	st.gc.Lock()
	passes := st.passes
	st.gc.Unlock()
	if passes < 3 || passes > 20 {
		t.Errorf("%d passes of the collector", passes)
	}

	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	if st, err = OpenDisk(d, conf); err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	checkNamed(t, st, names, want)
	if _, err := checkFree(st, false); err != nil {
		t.Fatal(err)
	}
}

// Writes that do not make a file longer still need room for the new
// blocks. When the old versions are held, nothing can be collected, and
// such a write is refused once the blocks would not fit on the disk: the
// store does not take them into memory. When the old versions are let
// go, the writes go on.
func TestFullOfVersions(t *testing.T) {
	const disksz = 6 * 64 * 1024

	conf := testConfig
	conf.Reserve = 32 * 1024
	st, _ := newTestStore(t, disksz, conf)
	defer st.Close()

	data := bytes.Repeat([]byte("version "), 1000)
	n := len(data)
	root, err := st.Write(0, 0, 0, n, data, BTData)
	if err != nil {
		t.Fatal(err)
	}
	versions := []uint64{root}
	for err == nil {
		if len(versions) > 1000 {
			t.Fatal("the disk does not fill")
		}
		// No Sync: the commits that run on their own, and fail when
		// the disk is full, tell the writer nothing. The write itself
		// must be refused.
		data = bytes.Repeat([]byte{byte(len(versions))}, n)
		if root, err = st.Write(root, 0, uint64(n), n, data, BTData); err == nil {
			versions = append(versions, root)
		}
	}
	if err != ErrFull {
		t.Fatalf("version %d: %v", len(versions), err)
	}
	if len(versions) < disksz/n/2 {
		t.Errorf("the disk of %d bytes was full with %d versions of %d bytes", disksz, len(versions), n)
	}
	st.bc.Lock()
	ucsize := st.bc.ucsize
	st.bc.Unlock()
	if ucsize > 2*uint32(n) {
		t.Errorf("%d bytes are uncommitted on the full disk", ucsize)
	}

	// The blocks of the write that was refused are not kept.
	st.bc.Lock()
	made := st.bc.usfirst
	st.bc.Unlock()
	if made != nil {
		t.Error("the store keeps blocks of a write that it refused")
	}

	// Every version reads, the last with what it was given.
	last := versions[len(versions)-1]
	want := bytes.Repeat([]byte{byte(len(versions) - 1)}, n)
	for _, v := range versions {
		got, err := readFile(st, v)
		if err != nil || len(got) != n || v == last && !bytes.Equal(got, want) {
			t.Fatalf("version %d: read %d bytes, error %v", v, len(got), err)
		}
	}

	for _, v := range versions[:len(versions)-1] {
		if err := st.Forget(v); err != nil {
			t.Fatal(err)
		}
	}
	root = last
	for i := 0; i < 20; i++ {
		nroot, err := st.Write(root, 0, uint64(n), n, data, BTData)
		if err == nil {
			err = st.Sync(nroot)
		}
		if err != nil {
			t.Fatalf("rewrite %d after the versions were let go: %v", i, err)
		}
		if err := st.Forget(root); err != nil {
			t.Fatal(err)
		}
		root = nroot
	}
	if got, err := readFile(st, root); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("the file: read %d bytes, error %v", len(got), err)
	}
}

// growth tells a write that makes its file longer from one that does
// not, for files of one leaf and of several levels, with holes inside
// them and at their ends, and for ranges that start or end anywhere,
// past the end of the file among the places.
func TestGrowth(t *testing.T) {
	st, _ := newTestStore(t, 4*1024*1024, testConfig)
	defer st.Close()

	type part struct {
		hole bool
		n    int
	}
	for fi, parts := range [][]part{
		nil,
		{{false, 128}},
		{{false, 5000}},
		{{false, 700}, {true, 3000}, {false, 900}},
		{{false, 300}, {true, 2000}},
		{{true, 1500}, {false, 100}},
		{{true, 4096}},
	} {
		var root uint64
		size := uint64(0)
		for _, p := range parts {
			var data []byte
			if !p.hole {
				data = bytes.Repeat([]byte{7}, p.n)
			}
			nroot, err := st.Write(root, size, size, p.n, data, BTData)
			if err != nil {
				t.Fatal(err)
			}
			st.Forget(root)
			root = nroot
			size += uint64(p.n)
		}
		if got, err := st.Size(root); err != nil || got != size {
			t.Fatalf("file %d: size %d, error %v; want %d", fi, got, err, size)
		}

		// the places: the ends of the file and of its parts, the
		// ends of leaves, and offsets around them
		places := []uint64{0, 1, 100, 511, 512, 513, 1024, size + 1, size + 700, 3 * size}
		at := uint64(0)
		for _, p := range parts {
			at += uint64(p.n)
			places = append(places, at-1, at, at+1)
		}
		for _, start := range places {
			for _, end := range places {
				if end < start {
					continue
				}
				for _, count := range []int{0, 1, int(end - start), int(end-start) + 1, 600} {
					newsize := size
					if start > size {
						newsize = start
					}
					replaced := uint64(0)
					if start < size {
						replaced = size - start
						if end < size {
							replaced = end - start
						}
					}
					newsize = newsize - replaced + uint64(count)

					sbp, err := st.find(root, start)
					if err != nil {
						t.Fatal(err)
					}
					ebp := sbp.clone()
					if err := ebp.seek(end); err != nil {
						t.Fatal(err)
					}
					if got, _ := growth(sbp, ebp, start, end, count); got != (newsize > size) {
						t.Errorf("file %d, of %d bytes: %d bytes in place of %d to %d: growth %v; the file would have %d bytes", fi, size, count, start, end, got, newsize)
					}
					sbp.Release()
					ebp.Release()
				}
			}
		}
		st.Forget(root)
	}
}

// A store that has just been opened counts the free space at its first
// write, and refuses a file that the disk has no room for.
//
// A commit that finds no room fails with ErrFull and leaves the store
// working: what it could not write stays in memory until its holder lets
// it go. A write is let in only if the free blocks are sure to have room
// for its blocks, so the test lets in a file by the count of free bytes,
// which takes no account of the headers of fragments: one whose blocks
// just fit it cannot be committed whole. The store uses no small free
// blocks here, in which such a file would find room after all.
func TestCommitFull(t *testing.T) {
	const disksz = 8 * 64 * 1024

	quiet := testConfig
	quiet.Maxuncommitted = 4 * 1024 * 1024
	quiet.floor = quiet.minGap()
	st, d := newTestStore(t, disksz, quiet)
	rnd := rand.New(rand.NewSource(8))
	want := map[string][]byte{}
	names := fill(t, st, rnd, "file", want)
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	st, err := OpenDisk(d, quiet)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.Write(0, 0, 0, 200*1024, make([]byte, 200*1024), BTData); err != ErrFull {
		t.Fatalf("the first write to the store, of more than the disk has room for: %v", err)
	}
	st.bc.Lock()
	free := st.bc.free
	st.bc.Unlock()
	if free < 200 {
		t.Fatalf("%d bytes are free, too few for the test", free)
	}

	// The longest file whose blocks fit the free bytes. They take all
	// but a few.
	st.bc.Lock()
	st.bc.usable = 2 * free
	st.bc.Unlock()
	var root, space uint64
	var data []byte
	for n := int(free); n > 0; n -= 8 {
		data = bytes.Repeat([]byte{byte(n)}, n)
		if root, err = st.Write(0, 0, 0, n, data, BTData); err != nil {
			t.Fatal(err)
		}
		st.bc.Lock()
		space = uint64(st.bc.ucsize)
		st.bc.Unlock()
		if space <= free {
			break
		}
		if err := st.Forget(root); err != nil {
			t.Fatal(err)
		}
		if err := st.bc.Commit(1); err != nil {
			t.Fatalf("a commit after a file was let go: %v", err)
		}
		st.bc.Lock()
		st.bc.usable = 2 * free
		st.bc.Unlock()
	}
	if space > free || space+2*FGHeaderSize <= free {
		t.Fatalf("the file's blocks take %d bytes of the %d that are free", space, free)
	}

	if err := st.Sync(root); err != ErrFull {
		t.Fatalf("the commit of a file that fits the free bytes and not the free blocks: %v", err)
	}
	checkNamed(t, st, names, want)
	if got, err := readFile(st, root); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("the file that is not committed: read %d bytes, error %v", len(got), err)
	}

	// Let go, the file needs no room, and the store commits again.
	if err := st.Forget(root); err != nil {
		t.Fatal(err)
	}
	if err := st.bc.Commit(1); err != nil {
		t.Fatalf("a commit after the file was let go: %v", err)
	}
	if err := st.SetRoot(names[0], IDNull); err != nil {
		t.Fatal(err)
	}
	delete(want, names[0])
	if err := st.bc.Commit(1); err != nil {
		t.Fatal(err)
	}
	checkNamed(t, st, names, want)
}

// The store finds room, when a write needs it, in what has been let go:
// a pass of the collector runs if a root was forgotten since the last
// pass began, or if the root table of the last commit has changed. And
// uncommitted blocks that nothing holds take no room.
func TestRoomAfterLettingGo(t *testing.T) {
	const disksz = 8 * 64 * 1024

	quiet := testConfig
	quiet.Maxuncommitted = 4 * 1024 * 1024
	quiet.Reserve = 32 * 1024
	st, _ := newTestStore(t, disksz, quiet)
	defer st.Close()
	rnd := rand.New(rand.NewSource(9))

	// two files of 60 KB, one held and one named, and then a full disk
	data := make([]byte, 60*1024)
	held, err := st.Write(0, 0, 0, len(data), data, BTData)
	if err != nil {
		t.Fatal(err)
	}
	writeNamed(t, st, "named", data)
	if err := st.Sync(held); err != nil {
		t.Fatal(err)
	}
	want := map[string][]byte{}
	first := fill(t, st, rnd, "file", want)
	grow := func(what string, want error) {
		t.Helper()
		root, err := st.Write(0, 0, 0, 20*1024, make([]byte, 20*1024), BTData)
		if err != want {
			t.Fatalf("a new file %s: %v", what, err)
		}
		if err == nil {
			// kept, so that the room is used
			if err := st.SetRoot("new "+what, root); err != nil {
				t.Fatal(err)
			}
			if err := st.Sync(root); err != nil {
				t.Fatal(err)
			}
			if err := st.Forget(root); err != nil {
				t.Fatal(err)
			}
		}
	}
	grow("on the full disk", ErrFull)

	// A root is forgotten: nothing is written, and the next write that
	// needs room finds it.
	if err := st.Forget(held); err != nil {
		t.Fatal(err)
	}
	grow("after a file was forgotten", nil)
	grow("after a file was forgotten, again", nil)
	fill(t, st, rnd, "more", want)
	grow("on the disk filled again", ErrFull)

	// A name is taken away, and a pass runs before the commit: the
	// table of the last commit still names the file, and the pass
	// keeps it. The write that needs room commits, which changes that
	// table, and so a second pass runs and finds the file.
	if err := st.SetRoot("named", IDNull); err != nil {
		t.Fatal(err)
	}
	c, err := st.Collect()
	if err != nil {
		t.Fatal(err)
	}
	if c.Gained >= uint64(len(data)) {
		t.Fatalf("the pass before the commit gained %d bytes", c.Gained)
	}
	grow("after a name was taken away", nil)

	// A file on the disk and a later version of it that is not
	// committed, which shares its blocks. The first is let go, and a
	// pass keeps the blocks for the second. When the second is let go,
	// no root on the disk was let go; the commit that drops its blocks
	// tells that a pass may find room.
	for _, name := range first[:len(first)/2] {
		if err := st.SetRoot(name, IDNull); err != nil {
			t.Fatal(err)
		}
	}
	v1, err := st.Write(0, 0, 0, len(data), data, BTData)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Sync(v1); err != nil {
		t.Fatal(err)
	}
	fill(t, st, rnd, "last", want)
	grow("while the file is held", ErrFull)
	v2, err := st.Write(v1, 0, 4, 4, []byte("new!"), BTData)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Forget(v1); err != nil {
		t.Fatal(err)
	}
	if c, err := st.Collect(); err != nil || c.Gained >= uint64(len(data))/2 {
		t.Fatalf("the pass while the second version is held: %+v, error %v", c, err)
	}
	if err := st.Forget(v2); err != nil {
		t.Fatal(err)
	}
	grow("after the second version was let go", nil)

	// Files written and let go before any commit take no room, however
	// many they are.
	st.gc.Lock()
	passes := st.passes
	st.gc.Unlock()
	for i := 0; i < 400; i++ {
		root, err := st.Write(0, 0, 0, 4096, make([]byte, 4096), BTData)
		if err == nil {
			err = st.Forget(root)
		}
		if err != nil {
			t.Fatalf("file %d, written and let go: %v", i, err)
		}
	}
	st.gc.Lock()
	passes = st.passes - passes
	st.gc.Unlock()
	if passes > 2 {
		t.Errorf("%d passes of the collector ran for files that were never committed", passes)
	}
}

// A pass leaves alone the segment that the store is writing into. What
// was let go there is found by a later pass, which the store runs, when
// a write needs room, because the allocator has gone on to another
// segment since.
func TestRoomAfterSegment(t *testing.T) {
	const disksz = 8 * 64 * 1024

	quiet := testConfig
	quiet.Maxuncommitted = 4 * 1024 * 1024
	quiet.Reserve = 32 * 1024
	st, _ := newTestStore(t, disksz, quiet)
	defer st.Close()

	data := make([]byte, 40*1024)
	a, err := st.Write(0, 0, 0, len(data), data, BTData)
	if err == nil {
		err = st.Sync(a)
	}
	if err == nil {
		err = st.Forget(a)
	}
	if err != nil {
		t.Fatal(err)
	}
	c, err := st.Collect()
	if err != nil {
		t.Fatal(err)
	}
	if c.Gained != 0 {
		t.Fatalf("the pass gained %d bytes in the segment that the store is writing into", c.Gained)
	}

	// Files that stay held, so that nothing else is let go, until the
	// disk is full.
	for i := 0; ; i++ {
		if i > 1000 {
			t.Fatal("the disk does not fill")
		}
		root, err := st.Write(0, 0, 0, 6000, make([]byte, 6000), BTData)
		if err == nil {
			err = st.Sync(root)
		}
		if err == ErrFull {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	st.gc.Lock()
	passes := st.passes
	st.gc.Unlock()
	if passes < 2 {
		t.Errorf("%d passes of the collector; no write that needed room ran one", passes)
	}

	// Nothing is left for a pass to find.
	if c, err = st.Collect(); err != nil || c.Gained >= uint64(len(data))/2 {
		t.Errorf("a pass on the full disk: %+v, error %v", c, err)
	}
}

// The blocks that later writes replaced count against the room until a
// commit drops them. A write that finds no room for that reason commits
// and goes on: no pass of the collector runs for it. Here a file of 600
// bytes is rewritten six times for every new file, as a directory is
// when files are made in it, and its versions on the disk die in gaps too
// small to list, so that a pass would find nothing.
func TestRoomAfterCommit(t *testing.T) {
	const disksz = 16 * 64 * 1024

	quiet := testConfig
	quiet.Maxuncommitted = 4 * 1024 * 1024
	quiet.Reserve = 32 * 1024
	st, _ := newTestStore(t, disksz, quiet)
	defer st.Close()

	data := make([]byte, 600)
	dir, err := st.Write(0, 0, 0, len(data), data, BTData)
	if err != nil {
		t.Fatal(err)
	}
	waits := func() uint64 {
		st.bc.Lock()
		defer st.bc.Unlock()
		return st.bc.cnt.WriteWaits
	}

	// New files, which stay held, until one is refused.
	files := 0
	for ; ; files++ {
		if files > 4000 {
			t.Fatal("the disk does not fill")
		}
		_, err := st.Write(0, 0, 0, 300, make([]byte, 300), BTData)
		if err == ErrFull {
			break
		}
		if err != nil {
			t.Fatalf("file %d: %v", files, err)
		}
		for v := 0; v < 6; v++ {
			data[0]++
			next, err := st.Write(dir, 0, uint64(len(data)), len(data), data, BTData)
			if err != nil {
				t.Fatalf("file %d: version %d of the file that is rewritten: %v", files, v, err)
			}
			if err := st.Forget(dir); err != nil {
				t.Fatal(err)
			}
			dir = next
		}
	}

	// The writes did wait for commits, many times; and one pass ran,
	// for the write that the commit made no room for.
	st.gc.Lock()
	passes := st.passes
	st.gc.Unlock()
	if n := waits(); n < 10 {
		t.Errorf("%d writes waited for room; the test is of writes that do", n)
	}
	if passes > 1 {
		t.Errorf("%d passes of the collector ran while %d files filled the disk; a commit made the room for all the writes but the last", passes, files)
	}

	// The disk is full of what was written.
	sp, err := st.Space()
	if err != nil {
		t.Fatal(err)
	}
	if sp.Avail > 4096 {
		t.Errorf("the disk that refused a file has room for longer files: %+v", sp)
	}
	if got, err := readFile(st, dir); err != nil || !bytes.Equal(got, data) {
		t.Errorf("the file that was rewritten: %d bytes, error %v", len(got), err)
	}
}

// A syncDisk is a memDisk whose Sync can be held, which holds a commit
// after it has taken its blocks and before it ends.
type syncDisk struct {
	*memDisk
	hold    atomic.Bool
	held    chan bool // receives when a Sync is held
	release chan bool // closed to let the held Sync, and every later one, return
}

func (d *syncDisk) Sync() error {
	if d.hold.Load() {
		select {
		case d.held <- true:
		default:
		}
		<-d.release
	}
	return d.memDisk.Sync()
}

// While a commit writes its blocks, they are counted neither as
// uncommitted nor yet as written. The room they take is not given to
// other writes meanwhile.
func TestRoomDuringCommit(t *testing.T) {
	const disksz = 4 * 64 * 1024

	// commits only when the test asks
	quiet := testConfig
	quiet.Maxuncommitted = 4 * 1024 * 1024
	md := newMemDisk(disksz)
	if err := FormatDisk(md, disksz, quiet.Segmentsz); err != nil {
		t.Fatal(err)
	}
	d := &syncDisk{memDisk: md, held: make(chan bool, 1), release: make(chan bool)}
	st, err := OpenDisk(d, quiet)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	var once sync.Once
	release := func() { once.Do(func() { close(d.release) }) }
	defer release()

	// Files that stay held, until less than 80 KB is free.
	data := make([]byte, 8000)
	write := func() error {
		_, err := st.Write(0, 0, 0, len(data), data, BTData)
		return err
	}
	room := func() (usable, uncommitted uint64) {
		st.bc.Lock()
		defer st.bc.Unlock()
		return st.bc.usable, uint64(st.bc.ucsize)
	}
	var per uint64
	for {
		if err := write(); err != nil {
			t.Fatal(err)
		}
		_, per = room()
		if err := st.bc.Commit(1); err != nil {
			t.Fatal(err)
		}
		if free, _ := room(); free < 80*1024 {
			break
		}
	}
	free, _ := room()
	if per < 8000 || free < 4*per {
		t.Fatalf("a file takes %d bytes, and %d are free", per, free)
	}

	// A commit of one file, held in its sync. The file's blocks and
	// the header of their fragment are out of the count already.
	counts := func() (free, usable uint64) {
		st.bc.Lock()
		defer st.bc.Unlock()
		return st.bc.free, st.bc.usable
	}
	before, _ := counts()
	if err := write(); err != nil {
		t.Fatal(err)
	}
	d.hold.Store(true)
	committed := make(chan error, 1)
	go func() { committed <- st.bc.Commit(1) }()
	<-d.held
	if _, uncommitted := room(); uncommitted != 0 {
		t.Fatalf("%d bytes are uncommitted while the commit is held", uncommitted)
	}
	if b, u := counts(); b != before-per-FGHeaderSize || u != free-per-FGHeaderSize {
		t.Fatalf("while a commit writes %d bytes of blocks, %d bytes are counted free, with room for %d; before it, %d and %d", per, b, u, before, free)
	}

	// As many more files as the free space has room for, less the one
	// that is being written.
	n := int((free-FGHeaderSize)/per) - 1
	for i := 0; i < n; i++ {
		if err := write(); err != nil {
			t.Fatalf("file %d of %d that fit: %v", i, n, err)
		}
	}

	// One more does not fit: the store waits for the commit before it
	// decides.
	done := make(chan error, 1)
	go func() { done <- write() }()
	select {
	case err := <-done:
		t.Fatalf("a file was let in for the room of the blocks being written: error %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	release()
	if err := <-committed; err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil && err != ErrFull {
		t.Fatal(err)
	}
}

// The first write to a store counts the free space and, finding room,
// goes in: no commit, no pass of the collector, nothing written to the
// disk.
func TestFirstWrite(t *testing.T) {
	st, d := newTestStore(t, 1024*1024, testConfig)
	defer st.Close()
	nwrites := len(d.writes)
	root, err := st.Write(0, 0, 0, 100, make([]byte, 100), BTData)
	if err != nil {
		t.Fatal(err)
	}
	st.gc.Lock()
	passes := st.passes
	st.gc.Unlock()
	d.Lock()
	n := len(d.writes) - nwrites
	d.Unlock()
	if passes != 0 || n != 0 {
		t.Errorf("the first write ran %d passes of the collector and made %d disk writes", passes, n)
	}
	if got, err := readFile(st, root); err != nil || len(got) != 100 {
		t.Fatalf("read %d bytes, error %v", len(got), err)
	}
}

// Space reports the size of the segments less their headers, the free
// blocks less what is not committed, and the part of that which the
// reserve leaves to longer files.
func TestSpace(t *testing.T) {
	const nseg = 8
	const reserve = 100 * 1024

	conf := testConfig
	conf.Maxuncommitted = 4 * 1024 * 1024
	conf.Reserve = reserve
	st, d := newTestStore(t, nseg*int(conf.Segmentsz), conf)
	space := func() Space {
		t.Helper()
		sp, err := st.Space()
		if err != nil {
			t.Fatal(err)
		}
		st.sm.Lock()
		listed := st.sm.listed != nil
		st.sm.Unlock()
		free, room, _ := st.sm.freeBytes()
		st.bc.Lock()
		free -= uint64(st.bc.ucsize)
		room -= min(room, uint64(st.bc.ucsize)+reserve)
		st.bc.Unlock()
		if !listed || sp.Free != free {
			t.Fatalf("%d bytes are reported free; the lists are read: %v, and the free blocks less the uncommitted have %d", sp.Free, listed, free)
		}
		if sp.Free > sp.Total || sp.Avail != room || sp.Avail > sp.Free {
			t.Fatalf("the space: %+v; the free blocks are sure to have room for %d bytes more of longer files", sp, room)
		}
		return sp
	}

	// On a new disk all is free but the headers of the free blocks'
	// segments, and the store asks the disk before any write does.
	sp := space()
	total := uint64(nseg*(conf.Segmentsz-SGHeaderSize) - (3*CKSize - SGHeaderSize))
	if sp.Total != total || sp.Free != total {
		t.Fatalf("a new disk: %+v, want %d bytes in all, and free", sp, total)
	}

	// A file takes its room when it is written, not when it is
	// committed.
	data := bytes.Repeat([]byte("space "), 2000)
	root, err := st.Write(0, 0, 0, len(data), data, BTData)
	if err != nil {
		t.Fatal(err)
	}
	st.bc.Lock()
	ucsize := uint64(st.bc.ucsize)
	st.bc.Unlock()
	written := space()
	if ucsize < uint64(len(data)) || written.Free != sp.Free-ucsize {
		t.Fatalf("after a write of %d bytes in blocks, %d are free; %d were", ucsize, written.Free, sp.Free)
	}
	if err := st.Sync(root); err != nil {
		t.Fatal(err)
	}
	if synced := space(); synced.Free > written.Free || synced.Free+1024 < written.Free {
		t.Fatalf("after the commit %d bytes are free; %d were before it", synced.Free, written.Free)
	}

	// When a longer file is refused, less than it needs is available.
	roots := []uint64{root}
	for {
		root, err := st.Write(0, 0, 0, len(data), data, BTData)
		if err == ErrFull {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		roots = append(roots, root)
	}
	full := space()
	if full.Avail >= ucsize || full.Free < reserve {
		t.Fatalf("on a disk with no room for a file of %d bytes in blocks: %+v", ucsize, full)
	}

	// What is let go is free after a pass of the collector.
	for _, root := range roots[1:] {
		if err := st.Forget(root); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.bc.Commit(1); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Collect(); err != nil {
		t.Fatal(err)
	}
	if sp := space(); sp.Avail < 2*uint64(conf.Segmentsz) {
		t.Fatalf("after the files were let go and a pass: %+v", sp)
	}

	// A store that was just opened reads the lists to answer.
	if err := st.SetRoot("file", roots[0]); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	if st, err = OpenDisk(d, conf); err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if sp := space(); sp.Avail < 2*uint64(conf.Segmentsz) {
		t.Fatalf("after a restart: %+v", sp)
	}
}

// The space of files that were removed is free only after a commit and
// a pass of the collector, and on a full disk nothing brings a pass
// about until a write finds no room: the removal itself finds room after
// a commit. Reclaim looks for the space, for whoever is about to report
// what is free. It does so only where the room is below the low-water
// mark and something was let go since the last pass.
func TestReclaim(t *testing.T) {
	const nseg = 16

	conf := testConfig
	conf.Maxuncommitted = 4 * 1024 * 1024
	conf.Reserve = 32 * 1024
	conf.Lowwater = 12 * uint64(conf.Segmentsz)
	st, d := newTestStore(t, nseg*int(conf.Segmentsz), conf)
	rnd := rand.New(rand.NewSource(11))

	// No pass begins in the background, which would find the space
	// first if it came in time: the mark is for Reclaim alone.
	st.bc.Lock()
	st.bc.onLow = nil
	st.bc.Unlock()
	space := func() Space {
		t.Helper()
		sp, err := st.Space()
		if err != nil {
			t.Fatal(err)
		}
		return sp
	}
	reclaim := func() {
		t.Helper()
		if err := st.Reclaim(); err != nil {
			t.Fatal(err)
		}
	}
	remove := func(names []string) {
		t.Helper()
		for _, name := range names {
			if err := st.SetRoot(name, IDNull); err != nil {
				t.Fatalf("taking away %s: %v", name, err)
			}
		}
	}

	// With more room than the mark, a name taken away brings about
	// neither a commit nor a pass.
	writeNamed(t, st, "first", make([]byte, 4096))
	if err := st.bc.Commit(1); err != nil {
		t.Fatal(err)
	}
	remove([]string{"first"})
	reclaim()
	st.bc.Lock()
	ucsize := st.bc.ucsize
	st.bc.Unlock()
	if n := passCount(st); n != 0 || ucsize == 0 {
		t.Fatalf("on a disk with room, %d passes ran, and %d bytes are left uncommitted", n, ucsize)
	}

	// The disk is filled, and half of its files are removed. The
	// removal is committed, and the disk still counts as full.
	names := fill(t, st, rnd, "file", map[string][]byte{})
	half := len(names) / 2
	remove(names[:half])
	if err := st.bc.Commit(1); err != nil {
		t.Fatal(err)
	}
	full, passes := space(), passCount(st)
	if full.Avail > uint64(conf.Segmentsz) {
		t.Fatalf("after half of %d files were removed and no pass ran: %+v; the test is of space that is not counted", len(names), full)
	}

	// Reclaim runs one pass, which finds the space.
	reclaim()
	halved := space()
	if n := passCount(st); n != passes+1 || halved.Avail < full.Total/4 {
		t.Fatalf("after Reclaim, %d passes ran, and the space is %+v; it was %+v", n-passes, halved, full)
	}

	// Nothing was let go since: a new file brings about neither a
	// commit nor a pass.
	if _, err := st.Write(0, 0, 0, 300, make([]byte, 300), BTData); err != nil {
		t.Fatal(err)
	}
	reclaim()
	st.bc.Lock()
	ucsize = st.bc.ucsize
	st.bc.Unlock()
	if n := passCount(st); n != passes+1 || ucsize == 0 {
		t.Fatalf("with nothing let go since the last pass, %d passes ran, and %d bytes are left uncommitted", n-passes-1, ucsize)
	}

	// The rest is removed, and the removal is not committed. The
	// table of the last commit names the files, and a pass keeps what
	// it names: Reclaim commits before the pass.
	remove(names[half:])
	reclaim()
	empty := space()
	if empty.Avail < full.Total*7/8 {
		t.Fatalf("after the rest was removed, and Reclaim: %+v; with half removed: %+v", empty, halved)
	}

	// A store that was just opened reads the lists, finds more room
	// than the mark, and runs no pass.
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	var err error
	if st, err = OpenDisk(d, conf); err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	reclaim()
	if n, sp := passCount(st), space(); n != 0 || sp.Avail+uint64(conf.Segmentsz) < empty.Avail {
		t.Fatalf("after a restart, %d passes ran, and the space is %+v; it was %+v", n, sp, empty)
	}
}

// checkCounted checks that the store counts every free block that is
// listed or held, among the large ones or among the small ones. The
// store has written every list on the disk since it was opened, and
// nothing writes to it.
func checkCounted(t *testing.T, st *Store, what string) {
	t.Helper()
	total, err := checkFree(st, false)
	if err != nil {
		t.Fatalf("%s: %v", what, err)
	}
	sp, err := st.Space()
	if err != nil {
		t.Fatalf("%s: %v", what, err)
	}
	if free, _, _ := st.sm.freeBytes(); free+sp.Small != total {
		t.Fatalf("%s: %d bytes are counted in large free blocks and %d in small ones; the lists and the allocator have %d", what, free, sp.Small, total)
	}
}

// A disk whose free space is in small holes among live data. A commit
// cannot use all of a hole: it loses the end that the next block does
// not fit in, and the headers of fragments. A write is let in only for
// room that the holes are sure to have, so what is let in is committed,
// and the full disk still has its reserve: names are taken away, and the
// space they kept takes new files.
//
// The store used to let a write in by the bytes that were free. Filled
// again, such a disk came to a commit that found no free block with
// blocks still to write, and from then on refused every write, the
// taking away of a name among them.
func TestFullOfHoles(t *testing.T) {
	const disksz = 32 * 64 * 1024

	// commits only when the test asks, so that all that is let in
	// waits for one commit
	conf := testConfig
	conf.Maxuncommitted = 4 * 1024 * 1024
	conf.Reserve = 64 * 1024
	seeds := 6
	if testing.Short() {
		seeds = 2
	}
	for seed := 1; seed <= seeds; seed++ {
		st, d := newTestStore(t, disksz, conf)
		rnd := rand.New(rand.NewSource(int64(seed)))

		// Files of two to five leaves fill the disk, in the order in
		// which they are written, and every second one goes. The
		// first seed has them all of three leaves, and fills the
		// holes with files of one whole leaf: a hole takes two, and
		// loses a quarter of its room.
		size := func(max int) int {
			if seed == 1 {
				return max / 2
			}
			return 1 + rnd.Intn(max)
		}
		want := map[string][]byte{}
		var names []string
		for i := 0; ; i++ {
			data := make([]byte, 600+size(1600))
			rnd.Read(data)
			root, err := st.Write(0, 0, 0, len(data), data, BTData)
			if err == ErrFull {
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			name := fmt.Sprintf("first %d", i)
			err = st.SetRoot(name, root)
			if ferr := st.Forget(root); ferr != nil {
				t.Fatal(ferr)
			}
			if err == ErrFull {
				if err := st.SetRoot(name, IDNull); err != nil {
					t.Fatal(err)
				}
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			names = append(names, name)
			want[name] = data
			if i%16 == 15 {
				if err := st.bc.Commit(1); err != nil {
					t.Fatalf("seed %d: %v", seed, err)
				}
			}
		}
		removed := 0
		for i, name := range names {
			if i%2 == 1 {
				if err := st.SetRoot(name, IDNull); err != nil {
					t.Fatalf("seed %d: taking a name away: %v", seed, err)
				}
				removed += len(want[name])
				delete(want, name)
			}
		}
		if err := st.bc.Commit(1); err != nil {
			t.Fatalf("seed %d: %v", seed, err)
		}
		if _, err := st.Collect(); err != nil {
			t.Fatal(err)
		}
		st.sm.Lock()
		holes := len(heldBlocks(st.sm))
		for _, n := range st.sm.nlisted {
			holes += int(n)
		}
		st.sm.Unlock()
		if holes < len(names)/4 {
			t.Fatalf("seed %d: %d files of %d were removed, and the free blocks are %d", seed, len(names)/2, len(names), holes)
		}
		checkCounted(t, st, fmt.Sprintf("seed %d: the holes", seed))

		// The holes are filled until a write is refused. The files
		// stay held, and are committed only when a write finds no
		// room.
		var roots []uint64
		written := 0
		for {
			data := make([]byte, size(1024))
			root, err := st.Write(0, 0, 0, len(data), data, BTData)
			if err == ErrFull {
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			roots = append(roots, root)
			written += len(data)
		}
		if written < removed/4 {
			t.Errorf("seed %d: %d bytes were written where %d had been removed", seed, written, removed)
		}
		if err := st.bc.Commit(1); err != nil {
			t.Fatalf("seed %d: the commit of %d bytes that were let in, where %d had been removed: %v", seed, written, removed, err)
		}
		st.bc.Lock()
		ucsize := st.bc.ucsize
		st.bc.Unlock()
		if ucsize != 0 {
			t.Fatalf("seed %d: %d bytes are uncommitted after the commit", seed, ucsize)
		}

		// The commit went through many holes and lost a part of
		// each. The store's counts are again those of the allocator.
		st.gc.Lock()
		free, room, _ := st.sm.freeBytes()
		st.bc.Lock()
		counted, usable := st.bc.free, st.bc.usable
		st.bc.Unlock()
		st.gc.Unlock()
		if counted != free || usable != room {
			t.Fatalf("seed %d: after the commit the store counts %d bytes free, with room for %d; the free blocks have %d and %d", seed, counted, usable, free, room)
		}
		sp, err := st.Space()
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("seed %d: %d files, %d bytes removed in %d holes, %d written; %+v", seed, len(names), removed, holes, written, sp)
		checkCounted(t, st, fmt.Sprintf("seed %d: the full disk", seed))
		if sp.Avail > 4096 {
			t.Errorf("seed %d: the full disk: %+v", seed, sp)
		}

		// The full disk gives up names, and takes files in the room
		// that makes.
		for i, name := range names {
			if i%4 == 0 {
				if err := st.SetRoot(name, IDNull); err != nil {
					t.Fatalf("seed %d: taking a name away on the full disk: %v", seed, err)
				}
				delete(want, name)
			}
		}
		letGo(t, st, roots)
		if err := st.bc.Commit(1); err != nil {
			t.Fatalf("seed %d: the commit after names were taken away: %v", seed, err)
		}
		data := make([]byte, 4000)
		rnd.Read(data)
		writeNamed(t, st, "last", data)
		want["last"] = data
		names = append(names, "last")

		if err := st.Close(); err != nil {
			t.Fatal(err)
		}
		if st, err = OpenDisk(d, conf); err != nil {
			t.Fatal(err)
		}
		var left []string
		for _, name := range names {
			if want[name] != nil {
				left = append(left, name)
			}
		}
		checkNamed(t, st, left, want)
		if _, err := checkFree(st, false); err != nil {
			t.Fatalf("seed %d: %v", seed, err)
		}
		st.Close()
	}
}

// With the bytes in the free blocks the allocator counts the room that
// they are sure to have for blocks: each free block less the smallest
// free block. The place of a fragment that is being written is not free.
func TestRoomOfFreeBlocks(t *testing.T) {
	const segsz, mingap = 64 * 1024, 1024

	d := newMemDisk(3 * segsz)
	if err := FormatDisk(d, 3*segsz, segsz); err != nil {
		t.Fatal(err)
	}

	// The second segment's list has three small free blocks, one of
	// them of the smallest size.
	blocks := []extent{{segsz + 4096, segsz + 4096 + mingap}, {segsz + 16384, segsz + 20000}, {segsz + 40000, segsz + 42000}}
	sm, err := NewSegmentManager(NewDiskCache(d, 4096, 16), d, mingap, mingap)
	if err != nil {
		t.Fatal(err)
	}
	if err := sm.writeFreeBlocks(segsz, blocks); err != nil {
		t.Fatal(err)
	}
	if err := sm.writeList(segsz, blocks); err != nil {
		t.Fatal(err)
	}

	if sm, err = NewSegmentManager(NewDiskCache(d, 4096, 16), d, mingap, mingap); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := sm.freeBytes(); ok {
		t.Fatal("the free blocks are counted before the lists are read")
	}
	sm.Lock()
	err = sm.load()
	sm.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	free := uint64(0)
	for _, seg := range []uint64{0, 2} {
		start, end := sm.body(seg * segsz)
		free += end - start
	}
	for _, e := range blocks {
		free += e.end - e.start
	}
	room := free - 5*mingap
	check := func(what string, wantFree, wantRoom uint64) {
		t.Helper()
		if free, room, ok := sm.freeBytes(); !ok || free != wantFree || room != wantRoom {
			t.Fatalf("%s: %d bytes free, with room for %d, counted: %v; want %d and %d", what, free, room, ok, wantFree, wantRoom)
		}
	}
	check("the lists", free, room)

	// A fragment has its place from the moment it is allocated, and
	// when it is written gives back what it did not use.
	frag, err := sm.AllocFragment(100, 5000)
	if err != nil {
		t.Fatal(err)
	}
	check("a fragment allocated", free-uint64(fragmentSize(5000)), room-uint64(fragmentSize(5000)))
	if err := sm.CommitFragment(frag, 3000, 1000*blockAlign, 0); err != nil {
		t.Fatal(err)
	}
	free -= uint64(fragmentSize(3000))
	room -= uint64(fragmentSize(3000))
	check("the fragment written", free, room)

	// What the allocator holds goes back on the lists, and counts as
	// before.
	if err := sm.release(); err != nil {
		t.Fatal(err)
	}
	check("the lists after a release", free, room)

	// A store whose smallest free block is larger finds on the second
	// segment's list no room at all, and not less than none.
	if sm, err = NewSegmentManager(NewDiskCache(d, 4096, 16), d, 4*mingap, 4*mingap); err != nil {
		t.Fatal(err)
	}
	sm.Lock()
	err = sm.load()
	sm.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	small := uint64(0)
	for _, e := range blocks {
		small += e.end - e.start
	}
	check("the lists, for larger blocks", free, free-small-2*4*mingap)
}
