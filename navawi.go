package navawi

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"
)

type Config struct {
	Maxblocksz	int		// maximum size of a b-tree node
	Maxdatablocksz	int		// maximum size of a data block
	Segmentsz	uint32		// segment size; used only to format a disk
	Dcacheblksz	uint32		// size of a disk cache block
	Dcachesz	uint32		// number of blocks in the disk cache
	Bcachesz	uint32		// number of blocks in the block cache
	Maxuncommitted	uint32		// size of the uncommitted data that starts a commit
	Committime	time.Duration	// time between periodic commits
}

var DefaultConfig = Config {
	Maxblocksz:	 8192,
	Maxdatablocksz:	65536 - 8192,
	Segmentsz:	16*1024*1024,
	Dcacheblksz:	2*8192,
	Dcachesz:	8*1024,
	Bcachesz:	16*1024,
	Maxuncommitted:	64*1024*1024,
	Committime:	30*time.Second,
}

// Disk is the device or file that holds a store. Its size must be a
// multiple of Config.Dcacheblksz.
//
// Sync returns when all data written before the call is durable. Until
// then a crash may keep any part of any unsynced write.
type Disk interface {
	io.ReaderAt
	io.WriterAt
	Sync() error
	Close() error
}

// Store is an open navawi disk. Its methods can be called from many
// goroutines.
type Store struct {
	conf	Config
	disk	Disk
	dc	*DiskCache
	sm	*SegmentManager
	bc	*BlockCache
}

// Open opens the store in the named file or device.
func Open(diskname string, conf Config) (*Store, error) {
	d, err := os.OpenFile(diskname, os.O_RDWR, 0666)
	if err!=nil {
		return nil, err
	}

	s, err := OpenDisk(d, conf)
	if err!=nil {
		d.Close()
		return nil, err
	}

	return s, nil
}

// OpenDisk opens the store on d. If the store was not closed, OpenDisk
// recovers it: the store has every file that Sync reported durable, and no
// partly written data. If OpenDisk fails, the caller still owns d.
func OpenDisk(d Disk, conf Config) (*Store, error) {
	var err error

	s := new(Store)
	s.conf = conf
	s.disk = d
	s.dc = NewDiskCache(d, conf.Dcacheblksz, conf.Dcachesz)
	s.sm, err = NewSegmentManager(s.dc, d)
	if err != nil {
		return nil, err
	}

	s.bc, err = NewBlockCache(s.dc, s.sm, &s.conf)
	if err!=nil {
		return nil, err
	}

	s.initBtree()
	return s, nil
}

// Close commits the live files and closes the disk. The store can't be
// used afterwards.
func (s *Store) Close() error {
	err := s.bc.close()
	if err == ErrClosed {
		return err
	}

	if cerr := s.disk.Close(); err==nil {
		err = cerr
	}

	return err
}

// HandleStats registers handlers that report the statistics of the block
// cache and the disk cache, under /navawi/bcache and /navawi/dcache.
func (s *Store) HandleStats(mux *http.ServeMux) {
	mux.Handle("/navawi/bcache", s.bc)
	mux.Handle("/navawi/dcache", s.dc)
}

func (s *Store) RegisterDataType(bt DataType) bool {
	return s.bc.RegisterDataType(bt)
}

func (s *Store) Stats() string {
	return s.bc.Stats()
}

// Return the up-to-date ID for the specified root
func (s *Store) Id(root uint64) (uint64, error) {
	b, err := s.bc.Get(root)
	if err!=nil {
		return 0, err
	}

	return b.Offset, nil
}

// Sync makes the file with ID root durable and returns its final ID. The
// file must be live. When Sync returns without error, the file survives a
// crash.
func (s *Store) Sync(root uint64) (uint64, error) {
//	debug("Sync %v\n", root)
	if root==0 {
		return 0, nil
	}

	if root%2==0 {
		return root, s.bc.Commit(root)
	}

	b, err := s.bc.Get(root)
	if err!=nil {
		return root, err
	}

//	debug("blk %p type %x\n", b, b.blktype)
	if !b.IsRoot() {
		return root, errors.New("not root")
	}

	err = s.bc.Commit(root)
	if err!=nil {
		return root, err
	}

	// If the file was not live, the commit dropped it and Id fails.
	return s.Id(root)
}

// Forget the file with ID root. If the file is not referenced by other files
// it will be garbage collected (eventually)
//
// A root written by Write stays live, and its ID resolvable, until Forget
// is called with the ID that Write returned, even after the root is
// committed.
func (s *Store) Forget(root uint64) error {
//	debug("Forget %d\n", root)
	b, err := s.bc.Get(root)
	if err!=nil {
		return err
	}

	if !b.IsRoot() {
		return errors.New("not root")
	}

	s.bc.RemoveLiveBlock(root)
	return nil
}

// Find the latest file that contains data of the specified type
// Current implementation allows only short files (with root block at
// level 0) to be found. Find returns syscall.ENOENT if there is no such
// file.
func (s *Store) Find(btype uint16) (uint64, error) {
	bc := s.bc

	btype |= BTRoot
	root := uint64(0)

	// first search the uncommitted blocks
	bc.Lock()
	for b := bc.uclast; b != nil; b = b.ucprev {
		if b.blktype == btype {
			root = b.Offset
			break
		}
	}
	bc.Unlock()

	if root!=0 {
		return root, nil
	}

	// search the committed blocks
	return s.sm.FindBlock(btype)
}

func (s *Store) Size(root uint64) (uint64, error) {
	b, err := s.bc.Get(root)
	if err!= nil {
		return 0, err
	}

	sz := uint64(0)
	blktype := b.Type()
	if blktype<BTNode1 || blktype>BTNode7 {
		sz = uint64(len(b.Data))
	} else {
		nent := len(b.Data)/BTEntrySize
//		debug("Size: nent %d %v\n", nent, b.Data)
		for i:=0; i<nent; i++ {
			n, _ := gint64(b.Data[i*BTEntrySize+8:])
			sz += n
		}
	}

//	debug("Size %d %d\n", root, sz)
	return sz, nil
}

var debugFlag bool

func SetDebug(on bool) {
	debugFlag = on
}

func debug(f string, a ...interface{}) {
	if debugFlag {
		fmt.Printf(f, a...)
	}
}
