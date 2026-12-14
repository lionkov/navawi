package navawi

import (
	"bytes"
	"errors"
	"math/rand"
	"strings"
	"testing"
)

// An ID gives back the offset it was made from and says whether the block
// holds IDs.
func TestBlockID(t *testing.T) {
	for _, offset := range []uint64{minBlockOffset, 1 << 20, 1 << 50, 1<<64 - blockAlign} {
		for _, c := range []struct {
			blktype uint16
			ids     bool
		}{
			{BTData, false}, {BTData | BTRoot, false},
			{BTNode1, true}, {BTNode7 | BTRoot, true},
			{BTEntry1, true}, {BTEntry64 | BTRoot, true},
		} {
			id := blockID(offset, c.blktype)
			switch {
			case id%2 != 0 || !validID(id):
				t.Fatalf("ID %#x is not that of a committed block", id)
			case idOffset(id) != offset:
				t.Fatalf("ID %#x: offset %d, want %d", id, idOffset(id), offset)
			case (id&idNoIDs == 0) != c.ids:
				t.Fatalf("ID %#x of a block of type %#x: holds IDs %v", id, c.blktype, id&idNoIDs == 0)
			}
		}
	}

	for _, id := range []uint64{IDNull, IDInval, blockAlign, blockID(blockAlign, BTData), minBlockOffset - blockAlign, blockID(1<<20, BTData) | idSpare} {
		if validID(id) {
			t.Errorf("ID %#x is taken for that of a committed block", id)
		}
	}
}

// The space of a block on the disk is a multiple of blockAlign that holds
// the header and the data.
func TestBlockSpace(t *testing.T) {
	for _, length := range []uint16{0, 1, 7, 8, 9, 4095, 4096, 65535} {
		space := blockSpace(length)
		if space%blockAlign != 0 || space < uint32(length)+BTHeaderSize || space >= uint32(length)+BTHeaderSize+blockAlign {
			t.Errorf("%d bytes on disk for %d bytes of data", space, length)
		}
	}
}

// Blocks lie on the disk at multiples of blockAlign, whatever their
// lengths, and a root's ID names the offset of its block.
func TestBlockAlignment(t *testing.T) {
	st, d := newTestStore(t, 1024*1024, testConfig)
	defer st.Close()

	for n := 1; n <= 2*blockAlign+1; n++ {
		data := bytes.Repeat([]byte{byte(n)}, n)
		root, err := st.Write(0, 0, 0, n, data, BTData)
		if err != nil {
			t.Fatal(err)
		}

		root = diskID(t, st, root)
		offset := idOffset(root)
		if offset%blockAlign != 0 || root != offset|idNoIDs {
			t.Fatalf("%d bytes: ID %#x, offset %d", n, root, offset)
		}
		if magic, _ := gint32(d.data[offset:]); magic != BTMagic {
			t.Fatalf("%d bytes: no block at offset %d", n, offset)
		}
		if !bytes.Equal(d.data[offset+BTHeaderSize:offset+BTHeaderSize+uint64(n)], data) {
			t.Fatalf("%d bytes: the block at offset %d holds other data", n, offset)
		}
	}
}

// A read fails for an ID that does not agree with the block at its
// offset, and for one that names no block's start.
func TestReadChecksID(t *testing.T) {
	st, d := newTestStore(t, 1024*1024, testConfig)
	data := bytes.Repeat([]byte{7}, 100)
	root, err := st.Write(0, 0, 0, len(data), data, BTData)
	if err != nil {
		t.Fatal(err)
	}
	root = diskID(t, st, root)
	if err = st.Close(); err != nil {
		t.Fatal(err)
	}

	for _, c := range []struct {
		what string
		id   uint64
	}{
		{"that says the block holds IDs", root &^ idNoIDs},
		{"with the spare bit", root | idSpare},
		{"of an offset inside the block", root + blockAlign},
		{"of an offset in a segment header", blockAlign | idNoIDs},
	} {
		// a store that has not read the block
		st, err = OpenDisk(d, testConfig)
		if err != nil {
			t.Fatal(err)
		}
		// held, so that the read fails for what the ID is
		holdDiskID(st, c.id)
		holdDiskID(st, root)
		if _, err := readFile(st, c.id); err == nil || errors.Is(err, ErrNotHeld) {
			t.Errorf("read of an ID %s: error %v", c.what, err)
		}
		if got, err := readFile(st, root); err != nil || !bytes.Equal(got, data) {
			t.Errorf("after the ID %s: read %d bytes, error %v", c.what, len(got), err)
		}
		if err = st.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

// A disk whose segment headers hold another format version is refused.
func TestFormatVersion(t *testing.T) {
	const versionAt = 24 // in a segment header

	st, d := newTestStore(t, 1024*1024, testConfig)
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	if v, _ := gint32(d.data[versionAt:]); v != FormatVersion {
		t.Fatalf("the first segment header holds version %d", v)
	}

	for _, v := range []uint32{0, FormatVersion + 1} {
		pint32(v, d.data[versionAt:])
		if st, err := OpenDisk(d, testConfig); err == nil {
			st.Close()
			t.Errorf("a disk of format version %d opened", v)
		} else if !strings.Contains(err.Error(), "version") {
			t.Errorf("a disk of format version %d: %v", v, err)
		}
	}

	// The second segment's header is read when the log reaches it.
	pint32(FormatVersion, d.data[versionAt:])
	pint32(FormatVersion+1, d.data[uint64(testConfig.Segmentsz)+versionAt:])
	st, err := OpenDisk(d, testConfig)
	if err != nil {
		t.Fatal(err)
	}
	fill := make([]byte, 8192)
	for i := 0; i < 16 && err == nil; i++ {
		var r uint64
		if r, err = st.Write(0, 0, 0, len(fill), fill, BTData); err == nil {
			err = st.Sync(r)
		}
	}
	if err == nil || !strings.Contains(err.Error(), "version") {
		t.Errorf("writing into a segment of another format version: %v", err)
	}
	st.Close()
}

// A block may be as long as its 16-bit length allows: with its header it
// is longer than 64 KB.
func TestLargestBlock(t *testing.T) {
	conf := testConfig
	conf.Maxdatablocksz = 65535
	conf.Segmentsz = 1 << 20
	st, d := newTestStore(t, 8<<20, conf)
	data := make([]byte, 5*65535+100)
	rand.New(rand.NewSource(3)).Read(data)
	root, err := st.Write(0, 0, 0, len(data), data, BTData)
	if err != nil {
		t.Fatal(err)
	}
	longest := 0
	bp, err := st.find(root, 0)
	if err != nil {
		t.Fatal(err)
	}
	for moved := true; moved; {
		if e := &bp.entries[0]; e.Block != nil && len(e.Data) > longest {
			longest = len(e.Data)
		}
		if moved, err = bp.next(0); err != nil {
			t.Fatal(err)
		}
	}
	bp.Release()
	if longest != 65535 {
		t.Fatalf("the longest leaf of the file has %d bytes, want 65535", longest)
	}

	// A change in place of a whole leaf and more.
	chunk := make([]byte, 70000)
	rand.New(rand.NewSource(4)).Read(chunk)
	nroot, err := st.Write(root, 60000, 130000, len(chunk), chunk, BTData)
	if err != nil {
		t.Fatal(err)
	}
	copy(data[60000:], chunk)
	if err := st.Forget(root); err != nil {
		t.Fatal(err)
	}
	if err := st.SetRoot("file", nroot); err != nil {
		t.Fatal(err)
	}
	if err := st.Sync(nroot); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Collect(); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	if st, err = OpenDisk(d, conf); err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if root, err = st.Root("file"); err != nil {
		t.Fatal(err)
	}
	if got, err := readFile(st, root); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("after a restart: read %d bytes, error %v", len(got), err)
	}
	if _, err := checkFree(st, false); err != nil {
		t.Fatal(err)
	}
}

// A disk written with large leaves opens in a store with smaller ones,
// as after a change of the default leaf. The old leaves read back; a
// change to part of one is written in leaves of the new size; and the
// store fills, gives back its space and restarts as any other.
func TestSmallerLeaf(t *testing.T) {
	// As 57,344 bytes to 16,384.
	large := testConfig
	large.Maxdatablocksz = 7 * testConfig.Maxdatablocksz / 2
	st, d := newTestStore(t, 16*64*1024, large)
	rnd := rand.New(rand.NewSource(5))

	// Two files written by turns, and one of them removed: the lists
	// then hold free blocks that were large or small for this store.
	size := 60 * large.Maxdatablocksz
	data := make([]byte, size)
	rnd.Read(data)
	var root, other uint64
	write := func(st *Store, root *uint64, off int, p []byte) {
		t.Helper()
		nroot, err := st.Write(*root, uint64(off), uint64(off+len(p)), len(p), p, BTData)
		if err != nil {
			t.Fatal(err)
		}
		if *root != 0 {
			if err := st.Forget(*root); err != nil {
				t.Fatal(err)
			}
		}
		*root = nroot
	}
	for off := 0; off < size; off += 3000 {
		n := min(3000, size-off)
		write(st, &root, off, data[off:off+n])
		write(st, &other, off, data[off:off+n])
		if err := st.Sync(root); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.Forget(other); err != nil {
		t.Fatal(err)
	}
	if err := st.SetRoot("file", root); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Collect(); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	longest := func(st *Store, root uint64) int {
		t.Helper()
		n := 0
		bp, err := st.find(root, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer bp.Release()
		for moved := true; moved; {
			if e := &bp.entries[0]; e.Block != nil && len(e.Data) > n {
				n = len(e.Data)
			}
			if moved, err = bp.next(0); err != nil {
				t.Fatal(err)
			}
		}
		return n
	}
	check := func(st *Store, root uint64, when string) {
		t.Helper()
		if got, err := readFile(st, root); err != nil || !bytes.Equal(got, data) {
			t.Fatalf("%s: read %d bytes, error %v", when, len(got), err)
		}
	}

	st, err := OpenDisk(d, testConfig)
	if err != nil {
		t.Fatal(err)
	}
	if root, err = st.Root("file"); err != nil {
		t.Fatal(err)
	}
	check(st, root, "with smaller leaves")
	if n := longest(st, root); n != large.Maxdatablocksz {
		t.Fatalf("the longest leaf written with large leaves has %d bytes, want %d", n, large.Maxdatablocksz)
	}

	// Changes to parts of the old leaves, made durable one at a time.
	for i := 0; i < 40; i++ {
		chunk := make([]byte, 1+rnd.Intn(2*large.Maxdatablocksz))
		rnd.Read(chunk)
		off := rnd.Intn(size - len(chunk))
		write(st, &root, off, chunk)
		copy(data[off:], chunk)
		if err := st.Sync(root); err != nil {
			t.Fatalf("change %d: %v", i, err)
		}
	}
	check(st, root, "after changes in place")

	// Every old leaf changed in part: none is left of the old size.
	for off := 100; off < size; off += large.Maxdatablocksz {
		chunk := make([]byte, 10)
		rnd.Read(chunk)
		write(st, &root, off, chunk)
		copy(data[off:], chunk)
	}
	if err := st.Sync(root); err != nil {
		t.Fatal(err)
	}
	check(st, root, "after a change to every leaf")
	if n := longest(st, root); n > testConfig.Maxdatablocksz {
		t.Errorf("after a change to every leaf the longest has %d bytes, want %d at the most", n, testConfig.Maxdatablocksz)
	}
	if err := st.SetRoot("file", root); err != nil {
		t.Fatal(err)
	}

	// The disk is filled, and gives back what is then let go.
	var files []uint64
	for {
		var f uint64
		p := make([]byte, 5000)
		nroot, err := st.Write(0, 0, 0, len(p), p, BTData)
		if err == ErrFull {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		f = nroot
		if err := st.Sync(f); err != nil {
			t.Fatalf("file %d: %v", len(files), err)
		}
		files = append(files, f)
	}
	if len(files) < 20 {
		t.Fatalf("the disk took %d files", len(files))
	}
	for _, f := range files {
		if err := st.Forget(f); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.Collect(); err != nil {
		t.Fatal(err)
	}
	if _, err := checkFree(st, false); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	if st, err = OpenDisk(d, testConfig); err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if root, err = st.Root("file"); err != nil {
		t.Fatal(err)
	}
	check(st, root, "after a restart")
	if _, err := checkFree(st, false); err != nil {
		t.Fatal(err)
	}
}
