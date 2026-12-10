package main

import (
	"github.com/lionkov/ninep"
	"github.com/lionkov/navawi"
	"sync"
	"sync/atomic"
	"time"
)

type Super struct {
	// block layout: the root directory's entry, encoded as in a
	// directory, then nextpath[8]
	sync.Mutex
	id       uint64 // id of the super file
	root     *File
	nextpath uint64
	blocksz  uint64
}

type btSuper int

var btsuper btSuper
var super Super

func NextPath() uint64 {
	return atomic.AddUint64(&super.nextpath, 1)
}

// ReadSuper reads the latest super file. It returns syscall.ENOENT if the
// store holds none.
func ReadSuper() error {
	var err error

	super.id, err = store.Find(BTSuper | navawi.BTRoot)
	if err != nil {
		return err
	}

	super.blocksz, err = store.Size(super.id)
	if err != nil {
		return err
	}

	buf := make([]byte, super.blocksz)
	_, err, _ = store.Read(super.id, 0, buf, false)
	if err != nil {
		return err
	}

	if len(buf) < 8 {
		return errBadEntry
	}

	entry := buf[0 : len(buf)-8]
	decodeEntry(entry)
	if err := checkEntry(entry); err != nil {
		return err
	}

	super.root = new(File)
	decodeFileInfo(entry, &super.root.FileInfo)
	super.root.Ref()
	super.nextpath, _ = gint64(buf[len(buf)-8:])
	return nil
}

// UpdateSuper writes a super file that names the root directory as it is
// now. Its caller holds treeLock exclusively.
func UpdateSuper() error {
	super.Lock()
	defer super.Unlock()

	entry, err := encodeFileInfo(&super.root.FileInfo, nil)
	if err != nil {
		return err
	}

	data := make([]byte, len(entry)+8)
	copy(data, entry)
	pint64(atomic.LoadUint64(&super.nextpath), data[len(entry):])
	id, err := store.Write(super.id, 0, super.blocksz, len(data), data, BTSuper)
	if err != nil {
		return err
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
	root.Uid = fs.user.Name()
	root.Uidnum = uint32(fs.user.Id())
	root.Muid = root.Uid
	root.Muidnum = root.Uidnum
	root.Gid = fs.group.Name()
	root.Gidnum = uint32(fs.group.Id())
	root.Name = ""
	//	root.Ctime = time.Seconds()
	root.Mtime = uint32(time.Now().Unix())
	root.Root = 0
	root.Ref()
	super.root = root

	return UpdateSuper()
}

func (btSuper) Id() uint16 {
	return BTSuper
}

// The super file holds the root directory's entry, then nextpath; the
// entry's root ID ends idLen bytes before nextpath.
func (btSuper) Refs(data []byte) []int {
	return []int{len(data) - 8 - idLen}
}

func (btSuper) IDLen() int                     { return idLen }
func (btSuper) EncodeID(id uint64, buf []byte) { encodeID(id, buf) }
func (btSuper) DecodeID(buf []byte) uint64     { return decodeID(buf) }
