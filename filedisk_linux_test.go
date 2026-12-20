package navawi

import (
	"bytes"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// fileBlocks returns the bytes that the file system holds for the file.
func fileBlocks(t *testing.T, path string) uint64 {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return uint64(fi.Sys().(*syscall.Stat_t).Blocks) * 512
}

// A store with Config.Discard on a regular file gives back to the file
// system the blocks of the space that a pass frees: the file comes to
// have holes, of whole blocks of the file system. The files that stay
// are read from the file as they were written, and new files go into
// the holes.
func TestFileDiscard(t *testing.T) {
	const disksz, filesz = 16 * 1024 * 1024, 1024 * 1024
	path := filepath.Join(t.TempDir(), "disk")
	f, err := os.Create(path)
	if err == nil {
		err = f.Truncate(disksz)
	}
	conf := boundsConfig()
	conf.Discard = true
	if err == nil {
		err = FormatDisk(f, disksz, conf.Segmentsz)
	}
	if err == nil {
		err = f.Close()
	}
	if err != nil {
		t.Fatal(err)
	}

	st, err := Open(path, conf)
	if err != nil {
		t.Fatal(err)
	}
	rnd := rand.New(rand.NewSource(13))
	kept := map[string][]byte{}
	write := func(name string) uint64 {
		t.Helper()
		data := make([]byte, filesz)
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
		kept[name] = data
		return root
	}
	roots := map[string]uint64{}
	for i := 0; i < 8; i++ {
		name := fmt.Sprintf("file %d", i)
		roots[name] = write(name)
	}
	written := fileBlocks(t, path)
	if written < 8*filesz {
		t.Fatalf("the file system holds %d bytes for a disk with %d bytes of files", written, 8*filesz)
	}

	for i := 0; i < 6; i++ {
		name := fmt.Sprintf("file %d", i)
		err := st.SetRoot(name, IDNull)
		if err == nil {
			err = st.Forget(roots[name])
		}
		if err != nil {
			t.Fatal(err)
		}
		delete(kept, name)
	}
	if err := st.Sync(roots["file 7"]); err != nil {
		t.Fatal(err)
	}
	c, err := st.Collect()
	if errors.Is(err, syscall.EOPNOTSUPP) {
		t.Skipf("the file system of %s makes no holes", path)
	}
	if err != nil {
		t.Fatal(err)
	}

	// A hole is of whole blocks of the file system, so each free block
	// may keep less than a block at either end.
	fi, _ := os.Stat(path)
	unit := uint64(fi.Sys().(*syscall.Stat_t).Blksize)
	holds := fileBlocks(t, path)
	freed := written - min(written, holds)
	if c.Discarded < 5*filesz || freed > c.Discarded || freed+2*unit*uint64(c.Blocks) < c.Discarded {
		t.Fatalf("the pass discarded %d bytes in %d free blocks; the file system held %d bytes and holds %d; its block has %d bytes",
			c.Discarded, c.Blocks, written, holds, unit)
	}

	check := func() {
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
	reopen := func() {
		t.Helper()
		if err := st.Close(); err != nil {
			t.Fatal(err)
		}
		if st, err = Open(path, conf); err != nil {
			t.Fatal(err)
		}
		check()
	}
	reopen()
	for i := 0; i < 4; i++ {
		write(fmt.Sprintf("new file %d", i))
	}
	if got := fileBlocks(t, path); got < written-freed+3*filesz {
		t.Errorf("the file system holds %d bytes after 4 new files of %d; it held %d before them", got, filesz, written-freed)
	}
	reopen()
	st.Close()
}
