package main

import (
	"github.com/lionkov/ninep"
	"github.com/lionkov/navawi"
	"sync"
	"sync/atomic"
	"time"
)

// The super file is one entry of superSize bytes, which the store knows
// as a leaf of the type btSuper: the root directory's head entry, as in a
// directory, then nextpath[8], then zeros. The store's root table names
// it, under superName.
const (
	superSize = 2 * DirEntrySize
	superName = "navafs"
)

var btSuper = navawi.EntryType(superSize)

type Super struct {
	sync.Mutex
	id       uint64 // id of the super file
	root     *File
	nextpath uint64
	blocksz  uint64
}

var super Super

func NextPath() uint64 {
	return atomic.AddUint64(&super.nextpath, 1)
}

// ReadSuper reads the latest super file. It returns syscall.ENOENT if the
// store holds none.
func ReadSuper() error {
	var err error

	super.id, err = store.Root(superName)
	if err != nil {
		return err
	}

	super.blocksz, err = store.Size(super.id)
	if err != nil {
		return err
	}

	if super.blocksz != superSize {
		return errBadEntry
	}

	buf := make([]byte, superSize)
	_, err, _ = store.Read(super.id, 0, buf, false)
	if err != nil {
		return err
	}

	super.root = new(File)
	if _, err := decodeFileInfo(buf[:DirEntrySize], &super.root.FileInfo); err != nil {
		return err
	}

	// The root directory's File holds its root, as every File does.
	super.root.Root, err = store.Ref(super.id, 0)
	if err != nil {
		return err
	}

	super.root.Ref()
	super.nextpath, _ = gint64(buf[DirEntrySize:])
	return nil
}

// UpdateSuper writes a super file that names the root directory as it is
// now. Its caller holds treeLock exclusively.
func UpdateSuper() error {
	super.Lock()
	defer super.Unlock()

	// The root directory has no name, so its entry is a head alone.
	data := make([]byte, superSize)
	copy(data, encodeFileInfo(&super.root.FileInfo))
	pint64(atomic.LoadUint64(&super.nextpath), data[DirEntrySize:])
	id, err := store.Write(super.id, 0, super.blocksz, len(data), data, btSuper)
	if err != nil {
		return storeErr(err)
	}

	if err := store.SetRoot(superName, id); err != nil {
		return storeErr(err)
	}

	forget(super.id)
	super.id = id
	super.blocksz = uint64(len(data))
	return nil
}

func CreateSuper() error {
	super.id = 0
	super.blocksz = 0
	super.nextpath = 1
	root := new(File)
	root.Mode = ninep.DMDIR | 0777
	root.Qid.Type = ninep.QTDIR
	root.Qid.Path = NextPath()
	root.Uidnum = uint32(fs.user.Id())
	root.Gidnum = uint32(fs.group.Id())
	root.Name = ""
	//	root.Ctime = time.Seconds()
	root.Mtime = uint32(time.Now().Unix())
	root.Root = 0
	root.Ref()
	super.root = root

	return UpdateSuper()
}
