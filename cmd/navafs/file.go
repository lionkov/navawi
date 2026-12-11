package main

import (
	"errors"
	"github.com/lionkov/navawi"
	"github.com/lionkov/ninep"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// Locking.
//
// treeLock guards the file tree: the FileInfo, dir, children and removed
// fields of every File, and the super. A change takes it exclusively; a
// lookup, a listing or a stat takes it shared, and so may read a
// directory's file from the store under it.
//
// cacheLock guards the children maps from the lookups that add to them
// while they hold treeLock shared.
//
// A File's wlock serializes the changes of its data, so that a write can
// splice the file's tree without holding treeLock. Only wlock's holder
// changes the file's Root and Length, so it may read them without
// treeLock.
//
// The locks are taken in the order wlock, treeLock, cacheLock, lockMu.
var treeLock sync.RWMutex
var cacheLock sync.Mutex

// A File is a file or directory of the tree.
//
// Its Root is 0 or an ID that the File holds in the store, once: the ID
// came from a Write, or from the Ref that took it out of the file's
// directory entry. Whoever replaces the Root, or drops the File, gives
// the hold up with forget.
type File struct {
	FileInfo
	dir      *File            // the directory that holds the file; nil for the root
	children map[string]*File // the files of a directory looked up so far
	removed  bool             // the file is no longer in its directory
	ref      int32            // the fids that stand for the file
	wlock    sync.Mutex
	records  []record // POSIX record locks; guarded by lockMu
}

// An owner is the user and group that a new file is given.
type owner struct {
	uidnum, gidnum uint32
}

func (f *File) isDir() bool {
	// A file's type never changes, so its Qid.Type needs no lock.
	return f.Qid.Type&ninep.QTDIR != 0
}

// lookup returns the file name in the directory dir; "." is dir itself and
// ".." its parent. The caller holds treeLock, shared or exclusive.
func (dir *File) lookup(name string) (*File, error) {
	if !dir.isDir() {
		return nil, syscall.ENOTDIR
	}

	switch name {
	case ".":
		return dir, nil
	case "..":
		if dir.dir == nil {
			return dir, nil
		}
		return dir.dir, nil
	}

	cacheLock.Lock()
	f := dir.children[name]
	cacheLock.Unlock()
	if f != nil {
		return f, nil
	}

	if dir.removed {
		return nil, syscall.ENOENT
	}

	fi, err := FindEntry(dir.Root, name)
	if err != nil {
		return nil, err
	}

	// The store gives the root with a hold. The directory's file does
	// not change under treeLock, so the entry is where FindEntry found
	// it.
	fi.Root, err = store.Ref(dir.Root, fi.entryOffset)
	if err != nil {
		return nil, err
	}

	cacheLock.Lock()
	if f = dir.children[name]; f == nil {
		f = &File{FileInfo: *fi, dir: dir}
		if dir.children == nil {
			dir.children = make(map[string]*File)
		}
		dir.children[name] = f
		fi = nil
	}
	cacheLock.Unlock()

	if fi != nil {
		// Another lookup made the File first, with a hold of its own.
		storeForget(fi.Root)
	}

	return f, nil
}

func (f *File) Ref() {
	atomic.AddInt32(&f.ref, 1)
}

// Unref drops a fid's reference to f. The last reference to a removed
// file forgets its root.
func (f *File) Unref() {
	if atomic.AddInt32(&f.ref, -1) > 0 {
		return
	}

	treeLock.RLock()
	removed := f.removed
	treeLock.RUnlock()
	if !removed {
		return
	}

	treeLock.Lock()
	if atomic.LoadInt32(&f.ref) == 0 {
		f.release()
	}
	treeLock.Unlock()
}

// release forgets the root of a removed file that no fid stands for. The
// caller holds treeLock exclusively.
func (f *File) release() {
	forget(f.Root)
	f.Root = 0
}

// Read reads the file's data at offset into buf.
func (f *File) Read(offset uint64, buf []byte) (int, error) {
	treeLock.RLock()
	root := f.Root
	hold(root)
	treeLock.RUnlock()

	count, err, _ := store.Read(root, offset, buf, true)
	release(root)
	counters.reads.Add(1)
	counters.read.Add(uint64(count))
	return count, err
}

// Write writes data at offset, or at the end of the file if appending.
func (f *File) Write(offset uint64, data []byte, appending bool) (int, error) {
	f.wlock.Lock()
	defer f.wlock.Unlock()

	if appending {
		offset = f.Length
	}

	end := offset + uint64(len(data))
	root, err := store.Write(f.Root, offset, end, len(data), data, navawi.BTData)
	if err != nil {
		return 0, storeErr(err)
	}

	treeLock.Lock()
	old := f.Root
	f.Root = root
	if end > f.Length {
		f.Length = end
	}
	f.touch()
	err = f.propagate()
	treeLock.Unlock()
	forget(old)
	if err != nil {
		return 0, err
	}

	counters.writes.Add(1)
	counters.written.Add(uint64(len(data)))
	return len(data), nil
}

// setSize truncates the file, or extends it with a hole, to size.
func (f *File) setSize(size uint64) error {
	if f.isDir() {
		return syscall.EISDIR
	}

	f.wlock.Lock()
	defer f.wlock.Unlock()

	root := f.Root
	var err error
	switch {
	case size < f.Length:
		root, err = store.Write(f.Root, size, f.Length, 0, nil, navawi.BTData)
	case size > f.Length:
		root, err = store.Write(f.Root, f.Length, f.Length, int(size-f.Length), nil, navawi.BTData)
	}
	if err != nil {
		return storeErr(err)
	}

	treeLock.Lock()
	old := f.Root
	f.Root = root
	f.Length = size
	f.touch()
	err = f.propagate()
	treeLock.Unlock()
	if old != root {
		forget(old)
	}

	return err
}

// touch records a change of f's data now. The caller holds treeLock
// exclusively.
func (f *File) touch() {
	f.Mtime = uint32(time.Now().Unix())
	f.Qid.Version++
}

// propagate stores f's FileInfo in its entry, and each directory's in its
// parent's, then writes the super. The caller holds treeLock exclusively.
func (f *File) propagate() error {
	if err := f.storeEntries(); err != nil {
		return err
	}

	return UpdateSuper()
}

// storeEntries stores f's FileInfo in its entry, and each directory's in
// its parent's, up to the root, whose FileInfo the super holds. The
// caller holds treeLock exclusively.
func (f *File) storeEntries() error {
	if f.removed {
		return nil
	}

	for d := f.dir; d != nil; f, d = d, d.dir {
		if err := d.rewrite(f); err != nil {
			return err
		}
	}

	return nil
}

// splice replaces the oldsize bytes at off in the directory's file with
// entry, and moves the entries of the directory's cached files that
// follow them. The caller holds treeLock exclusively.
func (dir *File) splice(off, oldsize uint64, entry []byte) error {
	delta := int64(len(entry)) - int64(oldsize)
	root, err := store.Write(dir.Root, off, off+oldsize, len(entry), entry, btDir)
	if err != nil {
		return storeErr(err)
	}

	forget(dir.Root)
	dir.Root = root
	if delta != 0 {
		for _, c := range dir.children {
			if c.entryOffset >= off+oldsize {
				c.entryOffset = uint64(int64(c.entryOffset) + delta)
			}
		}
	}

	return nil
}

// insert adds the entry of f, which no directory holds, to dir. The
// caller holds treeLock exclusively.
func (dir *File) insert(f *File) error {
	off, fi, err := bsearchEntry(dir.Root, f.Name)
	if err != nil {
		return err
	}

	if fi != nil {
		return syscall.EEXIST
	}

	data := encodeFileInfo(&f.FileInfo)
	if err := dir.splice(off, 0, data); err != nil {
		return err
	}

	f.entryOffset = off
	f.entrySize = uint64(len(data))
	f.dir = dir
	if dir.children == nil {
		dir.children = make(map[string]*File)
	}
	dir.children[f.Name] = f
	dir.Mtime = uint32(time.Now().Unix())
	return nil
}

// unlink removes the entry of f from dir. The caller holds treeLock
// exclusively.
func (dir *File) unlink(f *File) error {
	if err := dir.splice(f.entryOffset, f.entrySize, nil); err != nil {
		return err
	}

	delete(dir.children, f.Name)
	dir.Mtime = uint32(time.Now().Unix())
	return nil
}

// rewrite stores the FileInfo of f in its entry in dir. The caller holds
// treeLock exclusively.
func (dir *File) rewrite(f *File) error {
	data := encodeFileInfo(&f.FileInfo)
	if err := dir.splice(f.entryOffset, f.entrySize, data); err != nil {
		return err
	}

	f.entrySize = uint64(len(data))
	return nil
}

// empty reports whether the directory holds no files. The caller holds
// treeLock.
func (dir *File) empty() (bool, error) {
	size, err := store.Size(dir.Root)
	return size == 0, err
}

// create makes the file name in dir with the mode, which holds the file's
// type, and the extension of 9P2000.u, and returns it. The caller holds
// treeLock exclusively.
func (dir *File) create(name string, mode uint32, ext string, o owner) (*File, error) {
	if !dir.isDir() {
		return nil, syscall.ENOTDIR
	}

	if dir.removed {
		return nil, syscall.ENOENT
	}

	f := new(File)
	f.Qid.Type = uint8(mode >> 24)
	f.Qid.Version = 1
	f.Qid.Path = NextPath()
	f.Mode = mode
	f.Mtime = uint32(time.Now().Unix())
	f.Name = name
	f.Uidnum, f.Gidnum = o.uidnum, o.gidnum
	if mode&extModes != 0 {
		f.Ext = ext
	}
	if mode&ninep.DMSYMLINK != 0 {
		f.Length = uint64(len(ext))
	}

	if err := dir.insert(f); err != nil {
		return nil, err
	}

	if err := dir.propagate(); err != nil {
		return nil, err
	}

	return f, nil
}

// remove removes f from its directory. A directory must be empty. The
// caller holds treeLock exclusively.
func (f *File) remove() error {
	dir := f.dir
	switch {
	case dir == nil:
		return syscall.EBUSY
	case f.removed:
		return syscall.ENOENT
	}

	if f.isDir() {
		empty, err := f.empty()
		if err != nil {
			return err
		}
		if !empty {
			return syscall.ENOTEMPTY
		}
	}

	if err := dir.unlink(f); err != nil {
		return err
	}

	f.removed = true
	if atomic.LoadInt32(&f.ref) == 0 {
		f.release()
	}

	return dir.propagate()
}

// rename moves f to the directory newdir under name. If newdir holds a
// file of that name, rename replaces it, as rename(2) does, if replace is
// true, and otherwise fails, as a 9P2000 rename does. The caller holds
// treeLock exclusively.
func (f *File) rename(newdir *File, name string, replace bool) error {
	olddir := f.dir
	switch {
	case olddir == nil:
		return syscall.EBUSY
	case f.removed || newdir.removed:
		return syscall.ENOENT
	case !newdir.isDir():
		return syscall.ENOTDIR
	case olddir == newdir && name == f.Name:
		return nil
	}

	// A directory cannot move into itself or below.
	if f.isDir() {
		for d := newdir; d != nil; d = d.dir {
			if d == f {
				return syscall.EINVAL
			}
		}
	}

	// Check everything that can fail before changing anything.
	target, err := newdir.lookup(name)
	switch {
	case err == nil && !replace:
		return syscall.EEXIST
	case err == nil:
		if err := f.canReplace(target); err != nil {
			return err
		}
	case err != syscall.ENOENT:
		return err
	}

	// The entry under the new name goes in first, in the place of the
	// target's if there is one. Of the steps, it alone can make a
	// directory longer and so find the disk full, and then nothing has
	// changed.
	fi := f.FileInfo
	fi.Name = name
	entry := encodeFileInfo(&fi)
	var off uint64
	if target != nil {
		off = target.entryOffset
		if err := newdir.splice(off, target.entrySize, entry); err != nil {
			return err
		}

		delete(newdir.children, name)
		target.removed = true
		if atomic.LoadInt32(&target.ref) == 0 {
			target.release()
		}
	} else {
		off, _, err = bsearchEntry(newdir.Root, name)
		if err != nil {
			return err
		}

		if err := newdir.splice(off, 0, entry); err != nil {
			return err
		}
	}

	// The entry under the old name, which the new one moved if it lies
	// before it in the same directory.
	oldoff, oldsize := f.entryOffset, f.entrySize
	if err := olddir.splice(oldoff, oldsize, nil); err != nil {
		return err
	}

	if olddir == newdir && oldoff < off {
		off -= oldsize
	}

	now := uint32(time.Now().Unix())
	delete(olddir.children, f.Name)
	olddir.Mtime = now
	f.Name = name
	f.entryOffset = off
	f.entrySize = uint64(len(entry))
	f.dir = newdir
	if newdir.children == nil {
		newdir.children = make(map[string]*File)
	}
	newdir.children[name] = f
	newdir.Mtime = now

	if olddir != newdir {
		if err := olddir.storeEntries(); err != nil {
			return err
		}
	}

	return newdir.propagate()
}

// canReplace returns why f cannot replace target in a rename, or nil if
// it can: a directory replaces only an empty directory, and a file only a
// file. The caller holds treeLock.
func (f *File) canReplace(target *File) error {
	switch {
	case target.isDir() && !f.isDir():
		return syscall.EISDIR
	case !target.isDir() && f.isDir():
		return syscall.ENOTDIR
	case target.isDir():
		empty, err := target.empty()
		if err != nil {
			return err
		}
		if !empty {
			return syscall.ENOTEMPTY
		}
	}

	return nil
}

// setInfo gives f the mode, mtime, owner and group of fi, a copy of f's
// FileInfo, and stores them. It changes no other field: a writer holding
// wlock reads Root and Length without treeLock, and isDir reads Qid.Type
// without any lock. The caller holds treeLock exclusively.
func (f *File) setInfo(fi *FileInfo) error {
	f.Mode, f.Mtime = fi.Mode, fi.Mtime
	f.Uidnum = fi.Uidnum
	f.Gidnum = fi.Gidnum
	return f.propagate()
}

// syncFs makes every change made so far durable.
func syncFs() error {
	treeLock.RLock()
	id := super.id
	hold(id)
	treeLock.RUnlock()

	err := store.Sync(id)
	release(id)
	counters.syncs.Add(1)
	return storeErr(err)
}

// storeErr returns the error of a call of the store as a client should
// see it: a disk with no room is ENOSPC. The store refuses, for want of
// room, only a write that makes its file longer, until the disk has no
// room at all. Removing a file, cutting one short and changing one in
// place go on when a new file, a longer one or a new name is refused.
func storeErr(err error) error {
	if errors.Is(err, navawi.ErrFull) {
		return syscall.ENOSPC
	}

	return err
}

// Roots in use outside treeLock: by reads of files, and by syncFs. A root
// replaced while it is in use is forgotten when the last use ends; until
// then navafs holds it in the store, which refuses a root that is not
// held.
var holds = struct {
	sync.Mutex
	n    map[uint64]int  // uses of each root
	dead map[uint64]bool // roots to forget when their last use ends
}{n: make(map[uint64]int), dead: make(map[uint64]bool)}

func hold(root uint64) {
	if root == 0 {
		return
	}

	holds.Lock()
	holds.n[root]++
	holds.Unlock()
}

func release(root uint64) {
	if root == 0 {
		return
	}

	holds.Lock()
	holds.n[root]--
	last := holds.n[root] == 0
	dead := last && holds.dead[root]
	if last {
		delete(holds.n, root)
		delete(holds.dead, root)
	}
	holds.Unlock()

	if dead {
		storeForget(root)
	}
}

// forget tells the store that navafs no longer needs root, once no read
// uses it. Whoever replaced root in its File or in the super calls forget,
// after the replacement, so no new use of root can begin.
func forget(root uint64) {
	if root == 0 {
		return
	}

	holds.Lock()
	if holds.n[root] > 0 {
		holds.dead[root] = true
		holds.Unlock()
		return
	}
	holds.Unlock()

	storeForget(root)
}

// storeForget gives up the hold that navafs has of root in the store. To
// give up a hold that navafs does not have is a fault in navafs's
// accounting, which would leave some file's root unheld: it panics.
func storeForget(root uint64) {
	if err := store.Forget(root); errors.Is(err, navawi.ErrNotHeld) {
		panic(err)
	}
}
