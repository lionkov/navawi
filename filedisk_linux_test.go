package navawi

import (
	"bytes"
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

// makesHoles tells whether the file system of dir makes holes, by asking
// it for one in a new file there.
func makesHoles(t *testing.T, dir string) bool {
	t.Helper()
	f, err := os.CreateTemp(dir, "holes")
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if _, err := f.Write(make([]byte, 8192)); err != nil {
		t.Fatal(err)
	}
	err = syscall.Fallocate(int(f.Fd()), fallocKeepSize|fallocPunchHole, 0, 4096)
	if err != nil && err != syscall.EOPNOTSUPP {
		t.Fatal(err)
	}
	return err == nil
}

// A store with Config.Discard on a regular file gives back to the file
// system the blocks of the space that a pass frees: the file comes to
// have holes, of whole blocks of the file system. The files that stay
// are read from the file as they were written, and new files go into
// the holes.
func TestFileDiscard(t *testing.T) {
	const disksz, filesz = 16 * 1024 * 1024, 1024 * 1024
	dir := t.TempDir()
	if !makesHoles(t, dir) {
		t.Skipf("the file system of %s makes no holes", dir)
	}
	path := filepath.Join(dir, "disk")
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

// A regular file of a file system that makes holes is a Discarder.
// FileDisk asks the file system whether it makes them, and the question
// leaves the file as it was: its size, its blocks and what it holds.
func TestFileDiskAsks(t *testing.T) {
	dir := t.TempDir()
	if !makesHoles(t, dir) {
		t.Skipf("the file system of %s makes no holes", dir)
	}
	for _, size := range []int{0, 4096, 20000} {
		path := filepath.Join(dir, fmt.Sprintf("disk of %d", size))
		data := make([]byte, size)
		rand.New(rand.NewSource(int64(size))).Read(data)
		f, err := os.Create(path)
		if err == nil {
			_, err = f.Write(data)
		}
		if err == nil {
			err = f.Sync()
		}
		if err != nil {
			t.Fatal(err)
		}
		held := fileBlocks(t, path)
		_, ok := FileDisk(f).(Discarder)
		f.Close()
		if !ok {
			t.Fatalf("a file of %d bytes of a file system that makes holes is no Discarder", size)
		}
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, data) || fileBlocks(t, path) != held {
			t.Errorf("a file of %d bytes, for which the file system held %d: after FileDisk it has %d bytes and the file system holds %d, and the bytes are the same: %v",
				size, held, len(got), fileBlocks(t, path), bytes.Equal(got, data))
		}
	}
}

// A regular file of a file system that makes no holes is no Discarder,
// nor is a file that is not regular. The file that stands for the first
// is one of /proc: it is regular, it can be written, and its file system
// makes no holes.
func TestFileDiskCannot(t *testing.T) {
	f, err := os.OpenFile("/proc/self/comm", os.O_RDWR, 0)
	if err != nil {
		t.Skip(err)
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	err = syscall.Fallocate(int(f.Fd()), fallocKeepSize|fallocPunchHole, 0, 4096)
	if !fi.Mode().IsRegular() || err != syscall.EOPNOTSUPP {
		t.Skipf("%s: mode %v, and a request for a hole gives the error %v", f.Name(), fi.Mode(), err)
	}
	if d, ok := FileDisk(f).(Discarder); ok {
		t.Errorf("a file of a file system that makes no holes is a Discarder: %T", d)
	}

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	if d, ok := FileDisk(w).(Discarder); ok {
		t.Errorf("a pipe is a Discarder: %T", d)
	}
}

// A request for a hole that fails for another reason than that the file
// system makes none is not taken for that: the file is a Discarder, and
// its discards report the failure. The file here is open for reading
// only.
func TestFileDiskFails(t *testing.T) {
	dir := t.TempDir()
	if !makesHoles(t, dir) {
		t.Skipf("the file system of %s makes no holes", dir)
	}
	path := filepath.Join(dir, "disk")
	if err := os.WriteFile(path, make([]byte, 16384), 0666); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	d, ok := FileDisk(f).(Discarder)
	if !ok {
		t.Fatal("a file that is open for reading only is no Discarder")
	}
	if err := d.Discard(0, 8192); err == nil {
		t.Error("a discard in a file that is open for reading only reported no error")
	}
}
