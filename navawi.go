package navawi

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"sync"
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
	roots	rootTable
	gc	sync.Mutex	// held by a pass of the collector
	passes	uint64		// passes of the collector that have ended; guarded by gc
}

// minGap returns the size of the smallest free block that a store with
// this configuration uses or lists: one that holds a fragment with the
// largest block the store writes, and the header of the next fragment.
func (conf *Config) minGap() uint32 {
	max := conf.Maxblocksz
	if max < conf.Maxdatablocksz {
		max = conf.Maxdatablocksz
	}

	// a leaf holds at least one entry
	if max < MaxEntrySize {
		max = MaxEntrySize
	}

	if max > 65535 {
		max = 65535
	}

	return 2*FGHeaderSize + blockSpace(uint16(max))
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
	s.sm, err = NewSegmentManager(s.dc, d, conf.minGap())
	if err != nil {
		return nil, err
	}

	s.bc, err = NewBlockCache(s.dc, s.sm, &s.conf)
	if err!=nil {
		return nil, err
	}

	// A commit that finds no free block lets the collector look for
	// space before it fails.
	s.bc.Lock()
	s.bc.onFull = func() error {
		_, err := s.Collect()
		return err
	}
	s.bc.Unlock()

	err = s.loadRoots()
	if err!=nil {
		s.bc.close()
		return nil, err
	}

	return s, nil
}

// Close commits the live files and closes the disk. The store can't be
// used afterwards.
func (s *Store) Close() error {
	err := s.bc.close()
	if err == ErrClosed {
		return err
	}

	// The free blocks that the allocator holds go back on their lists,
	// once no pass of the collector is writing lists, and a checkpoint
	// records the end of the chain, so that the next mount has no
	// fragments to read.
	s.gc.Lock()
	defer s.gc.Unlock()
	if err==nil {
		err = s.sm.release()
	}

	if err==nil {
		err = s.sm.Checkpoint()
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

func (s *Store) Stats() string {
	return s.bc.Stats()
}

// Id returns the ID that the file root, which the caller holds, has on the
// disk, or root itself if the file is not committed. The ID is for
// reports: it is not held, and the store refuses it.
func (s *Store) Id(root uint64) (uint64, error) {
	b, err := s.bc.GetRoot(root)
	if err!=nil {
		return 0, err
	}

	return b.Offset, nil
}

// Sync writes the file root, which the caller holds, to the disk, with
// everything else that is written and not yet there, and returns when it
// is durable. After a crash the file is found if it is a named root or if
// a named root leads to it.
func (s *Store) Sync(root uint64) error {
//	debug("Sync %v\n", root)
	err := s.bc.checkHeld(root)
	if err!=nil || root==IDNull {
		return err
	}

	return s.bc.Commit(root)
}

// Forget gives up one hold of the file root: one for each time that
// Write, Root or Ref returned the ID. A file that nobody holds, and that
// no entry of a file that is kept names, is garbage.
//
// The ID that the caller was given stays good, whatever commits do to the
// file, until the caller's last hold of it is given up.
func (s *Store) Forget(root uint64) error {
//	debug("Forget %d\n", root)
	if root==IDNull {
		return nil
	}

	return s.bc.RemoveLiveBlock(root)
}

// Size returns the size of the file root, which the caller holds.
func (s *Store) Size(root uint64) (uint64, error) {
	b, err := s.bc.GetRoot(root)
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
