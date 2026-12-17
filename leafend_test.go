package navawi

import (
	"bytes"
	"math/rand"
	"testing"
)

// leafEnds returns the offsets at which the leaves and the holes of the
// file end, in order.
func leafEnds(t *testing.T, st *Store, root uint64) []uint64 {
	t.Helper()
	if root == 0 {
		return nil
	}

	bp, err := st.find(root, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer bp.Release()

	var ends []uint64
	for off := uint64(0); ; {
		e := &bp.entries[0]
		off += e.end - e.start
		ends = append(ends, off)
		moved, err := bp.next(0)
		if err != nil {
			t.Fatal(err)
		}
		if !moved {
			return ends
		}
	}
}

// A write that begins where a leaf ends, and joins nothing to that leaf,
// writes no copy of it: not when the leaf is full, nor when a hole or
// data of another type follows it.
func TestLeafBeforeWriteStays(t *testing.T) {
	leaf := testConfig.Maxdatablocksz
	entries := make([]byte, 2*EntryUnit)
	for off := 0; off < len(entries); off += EntryUnit {
		pint64(IDInval, entries[off:])
	}

	for _, c := range []struct {
		what       string
		size       int // of the file: full leaves, and what is left over
		start, end uint64
		data       []byte
		ctype      uint16
		want       uint32 // bytes of plain data blocks written
	}{
		{"an overwrite of the first leaf", 8 * leaf, 0, uint64(leaf), bytes.Repeat([]byte("n"), leaf), BTData,
			blockSpace(uint16(leaf))},
		{"an overwrite of the fourth leaf", 8 * leaf, uint64(3 * leaf), uint64(4 * leaf), bytes.Repeat([]byte("n"), leaf), BTData,
			blockSpace(uint16(leaf))},
		{"an overwrite in the fourth leaf, from its start", 8 * leaf, uint64(3 * leaf), uint64(3*leaf + 100), bytes.Repeat([]byte("n"), 100), BTData,
			blockSpace(uint16(leaf))},
		{"an append to a full leaf", 8 * leaf, uint64(8 * leaf), uint64(8 * leaf), bytes.Repeat([]byte("n"), 100), BTData,
			blockSpace(100)},
		{"a write past the end of the file", 8*leaf + 100, uint64(9 * leaf), uint64(9 * leaf), bytes.Repeat([]byte("n"), 50), BTData,
			blockSpace(50)},
		{"entries after a short leaf of plain data", 8*leaf + 100, uint64(8*leaf + 100), uint64(8*leaf + 100), entries, BTEntry1,
			0},
	} {
		st, d := newTestStore(t, 1024*1024, testConfig)
		model := make([]byte, c.size)
		rand.New(rand.NewSource(1)).Read(model)
		root, err := st.Write(0, 0, 0, len(model), model, BTData)
		if err == nil {
			err = st.Sync(root)
		}
		if err != nil {
			t.Fatalf("%s: %v", c.what, err)
		}

		before := st.Counters()
		nroot, err := st.Write(root, c.start, c.end, len(c.data), c.data, c.ctype)
		if err == nil {
			err = st.Sync(nroot)
		}
		if err != nil {
			t.Fatalf("%s: %v", c.what, err)
		}
		if got := st.Counters().DataBytes - before.DataBytes; got != uint64(c.want) {
			t.Errorf("%s: %d bytes of plain data blocks written, want %d", c.what, got, c.want)
		}

		// The file is what it should be, in this store and in the one
		// that opens the disk next; the old version is as it was.
		model2 := splice(model, c.start, c.end, len(c.data), c.data)
		if got, err := readFile(st, root); err != nil || !bytes.Equal(got, model) {
			t.Errorf("%s: the old version of the file changed (%v)", c.what, err)
		}
		if got, err := readFile(st, nroot); err != nil || !bytes.Equal(got, model2) {
			t.Errorf("%s: the file is not what was written (%v)", c.what, err)
		}
		if err = st.SetRoot("file", nroot); err == nil {
			err = st.Close()
		}
		if err != nil {
			t.Fatalf("%s: %v", c.what, err)
		}

		st, err = OpenDisk(d, testConfig)
		if err != nil {
			t.Fatalf("%s: %v", c.what, err)
		}
		nroot, err = st.Root("file")
		if err != nil {
			t.Fatalf("%s: %v", c.what, err)
		}
		if got, err := readFile(st, nroot); err != nil || !bytes.Equal(got, model2) {
			t.Errorf("%s: the file read from the disk is not what was written (%v)", c.what, err)
		}
		st.Close()
	}
}

// Writes, holes, removals and truncations that begin where a leaf or a
// hole of the file ends leave the file as the model has it: in the store
// that made them, committed or not, and in the one that opens the disk
// afterwards.
func TestWritesAtLeafEnds(t *testing.T) {
	const maxsize = 24 * 1024

	st, d := newTestStore(t, 4*1024*1024, testConfig)
	rnd := rand.New(rand.NewSource(1))
	var model []byte
	root := uint64(0)
	full := 0 // writes that began where a full leaf ended
	for i := 0; i < 2000; i++ {
		// where a leaf ends: one in two times, the last one
		start := uint64(0)
		ends := leafEnds(t, st, root)
		if n := len(ends); n > 0 {
			start = ends[n-1]
			if rnd.Intn(2) == 0 {
				start = ends[rnd.Intn(n)]
			}
			prev := uint64(0)
			for j := 0; ends[j] != start; j++ {
				prev = ends[j]
			}
			if start-prev == uint64(testConfig.Maxdatablocksz) {
				full++
			}
		}

		end, count := start, 0
		var data []byte
		switch op := rnd.Intn(8); {
		case len(model) > maxsize || op == 0:
			// remove, sometimes to the end of the file
			end = start + uint64(rnd.Intn(4096))
			if rnd.Intn(4) == 0 {
				end = uint64(len(model))
			}
		case op == 1:
			// a hole
			count = 1 + rnd.Intn(2048)
		case op == 2:
			// past the end of the file
			start = uint64(len(model) + 1 + rnd.Intn(2048))
			end = start
			count = 1 + rnd.Intn(1024)
			data = make([]byte, count)
		case op < 5:
			// insert
			count = 1 + rnd.Intn(2048)
			data = make([]byte, count)
		default:
			// overwrite, or append at the end of the file
			count = 1 + rnd.Intn(2048)
			end = start + uint64(count)
			data = make([]byte, count)
		}
		rnd.Read(data)

		nroot, err := st.Write(root, start, end, count, data, BTData)
		if err != nil {
			t.Fatalf("write %d: %v", i, err)
		}
		model = splice(model, start, end, count, data)
		if root != 0 && root != nroot {
			if err = st.Forget(root); err != nil {
				t.Fatalf("write %d: Forget: %v", i, err)
			}
		}
		root = nroot

		if root != 0 && rnd.Intn(4) == 0 {
			if err = st.Sync(root); err != nil {
				t.Fatalf("write %d: Sync: %v", i, err)
			}
		}

		var got []byte
		if root != 0 {
			if got, err = readFile(st, root); err != nil {
				t.Fatalf("write %d: %v", i, err)
			}
		}
		if !bytes.Equal(got, model) {
			t.Fatalf("write %d, of %d bytes in place of %d to %d: the file of %d bytes is not the model of %d",
				i, count, start, end, len(got), len(model))
		}
	}

	if full < 100 {
		t.Fatalf("%d writes began where a full leaf ended; the test wants many", full)
	}
	if len(model) == 0 {
		t.Fatal("the file ended empty")
	}

	err := st.SetRoot("file", root)
	if err == nil {
		err = st.Close()
	}
	if err != nil {
		t.Fatal(err)
	}

	st, err = OpenDisk(d, testConfig)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	root, err = st.Root("file")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := readFile(st, root); err != nil || !bytes.Equal(got, model) {
		t.Fatalf("the file read from the disk is not the model (%v)", err)
	}
}
