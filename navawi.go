package navawi

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"sync"
	"time"
)

type Config struct {
	// The largest index node and the largest leaf, in bytes. The length
	// of a block is a 16-bit number, so neither is more than 65,535. A
	// node holds whole entries, and two or more: Maxblocksz is a
	// multiple of BTEntrySize. OpenDisk refuses any other size.
	Maxblocksz	int		// maximum size of a b-tree node
	Maxdatablocksz	int		// maximum size of a data block
	// The smallest write that cuts a leaf of plain data in which it
	// replaces bytes, and the smallest piece of such a leaf that is
	// left as a leaf of its own: a file that is changed in pages of
	// this size or more comes to have leaves of a page, and a change
	// to a page writes the page and not the leaf it was cut from. A
	// committed leaf of this size or more is not joined to the data
	// of such a write either, nor to the data of a write that begins
	// at the end of the file. Zero is no cut: what remains of a leaf
	// is written again with the new data, and so is the last leaf
	// when the file is appended to.
	Mincutsz	int
	Segmentsz	uint32		// segment size; used only to format a disk
	Dcacheblksz	uint32		// size of a disk cache block
	Dcachesz	uint32		// number of blocks in the disk cache
	Bcachesz	uint32		// number of blocks in the block cache
	Maxuncommitted	uint32		// size of the uncommitted data that starts a commit
	// Free space that a write which makes its file longer must leave,
	// for the writes that do not: those that remove, cut short or
	// change in place. They too need room for their new blocks.
	Reserve		uint64
	// The most memory, in bytes, that a mark of the collector uses for
	// its lists of live blocks, four bytes a block. Past it the mark
	// drops the lists of the segments with the most live blocks, and
	// the pass does not sweep them. Zero is no limit.
	Markmem		uint64
	// The room below which a pass of the collector begins in the
	// background, if one may find space: the free space less the
	// blocks not yet committed, as a commit leaves it. Zero is no
	// such pass; the collector then runs only when a write or a commit
	// finds no room. It is also the room below which Reclaim looks for
	// space.
	Lowwater	uint64
	Committime	time.Duration	// time between periodic commits; more than zero
	// Discard has the collector tell the disk of the space that it puts
	// on the free lists, once the lists are durable, so that a device
	// can give up the flash behind it, or a file system the blocks. The
	// disk must be a Discarder.
	Discard		bool

	// For the tests, whose blocks are small: the smallest free block
	// that the store uses or lists, if not minFree.
	floor		uint32
}

var DefaultConfig = Config {
	Maxblocksz:	 1024,
	Maxdatablocksz:	16384,
	Mincutsz:	 4096,
	Segmentsz:	16*1024*1024,
	Dcacheblksz:	2*8192,
	Dcachesz:	8*1024,
	Bcachesz:	16*1024,
	Maxuncommitted:	64*1024*1024,
	Reserve:	16*1024*1024,
	Markmem:	64*1024*1024,
	Lowwater:	128*1024*1024,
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

// A Discarder is a Disk that can be told which of its bytes hold nothing.
//
// Discard tells the disk that the n bytes at off hold nothing that will be
// read before they are written again. The disk may forget all of them,
// some of them or none, and a read of them then returns anything. A crash
// may keep or lose a discard, as it may a write that is not synced.
type Discarder interface {
	Discard(off, n int64) error
}

// Store is an open navawi disk. Its methods can be called from many
// goroutines.
type Store struct {
	conf	Config
	disk	Disk
	discarder Discarder	// the disk, if the collector tells it of free space
	dc	*DiskCache
	sm	*SegmentManager
	bc	*BlockCache
	roots	rootTable
	gc	sync.Mutex	// held by a pass of the collector
	passes	uint64		// passes of the collector that have ended; guarded by gc

	// The collector's goroutine, for the passes in the background.
	gclow		chan struct{}	// a commit left little room
	gcstop		chan struct{}	// closed by Close
	gcstopped	sync.Once
	gcexited	chan struct{}	// closed when the goroutine returns
}

// minGap returns the size of the smallest large free block of a store
// with this configuration: one that holds a fragment with the largest
// block the store writes, and the header of the next fragment.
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

// minFree returns the size of the smallest free block that a store with
// this configuration uses or lists.
func (conf *Config) minFree() uint32 {
	if conf.floor != 0 {
		return conf.floor
	}

	return minFree
}

// check reports what in the configuration the store cannot work with.
func (conf *Config) check() error {
	// With nodes of one entry the tree of a file never narrows to a root.
	if conf.Maxblocksz < 2*BTEntrySize || conf.Maxblocksz > 65535 || conf.Maxblocksz%BTEntrySize != 0 {
		return fmt.Errorf("Maxblocksz %d: want a multiple of %d from %d to 65535", conf.Maxblocksz, BTEntrySize, 2*BTEntrySize)
	}

	if conf.Maxdatablocksz < 1 || conf.Maxdatablocksz > 65535 {
		return fmt.Errorf("Maxdatablocksz %d: want 1 to 65535", conf.Maxdatablocksz)
	}

	if conf.Committime <= 0 {
		return fmt.Errorf("Committime %v: want more than zero", conf.Committime)
	}

	return nil
}

// Open opens the store in the named file or device.
func Open(diskname string, conf Config) (*Store, error) {
	d, err := os.OpenFile(diskname, os.O_RDWR, 0666)
	if err!=nil {
		return nil, err
	}

	s, err := OpenDisk(FileDisk(d), conf)
	if err!=nil {
		d.Close()
		return nil, err
	}

	return s, nil
}

// OpenDisk opens the store on d. If the store was not closed, OpenDisk
// recovers it: the store has every file that Sync reported durable, and no
// partly written data. If OpenDisk fails, the caller still owns d. It
// fails, before it reads the disk, if the store cannot work with conf.
func OpenDisk(d Disk, conf Config) (*Store, error) {
	var err error

	err = conf.check()
	if err != nil {
		return nil, err
	}

	s := new(Store)
	s.conf = conf
	s.disk = d
	if conf.Discard {
		dd, ok := d.(Discarder)
		if !ok {
			return nil, errors.New("Discard is set, and the disk cannot discard")
		}

		s.discarder = dd
	}

	s.dc = NewDiskCache(d, conf.Dcacheblksz, conf.Dcachesz)
	s.sm, err = NewSegmentManager(s.dc, d, conf.minGap(), conf.minFree())
	if err != nil {
		return nil, err
	}

	s.bc, err = NewBlockCache(s.dc, s.sm, &s.conf)
	if err!=nil {
		return nil, err
	}

	err = s.loadRoots()
	if err!=nil {
		s.bc.close()
		return nil, err
	}

	// A commit that finds no free block lets the collector look for
	// space before it fails. One that leaves little room starts a
	// pass in the background, and does not wait for it.
	s.gclow = make(chan struct{}, 1)
	s.gcstop = make(chan struct{})
	s.gcexited = make(chan struct{})
	go s.collector()
	s.bc.Lock()
	s.bc.onFull = s.findRoom
	s.bc.onLow = func() {
		select {
		case s.gclow <- struct{}{}:
		default:
		}
	}
	s.bc.Unlock()
	return s, nil
}

// Close commits the live files and closes the disk. The store can't be
// used afterwards.
func (s *Store) Close() error {
	// The collector starts no pass in the background from here on,
	// and one that is under way stops.
	s.gcstopped.Do(func() { close(s.gcstop) })
	<-s.gcexited

	err := s.bc.close()
	if err == ErrClosed {
		return err
	}

	// The free blocks that the allocator holds go back on their lists,
	// once no pass of the collector is writing lists, and a checkpoint
	// records the end of the chain, so that the next mount has no
	// fragments to read. That holds too when the last commit found no
	// room: what it could not write is lost, and the disk is sound.
	s.gc.Lock()
	defer s.gc.Unlock()
	if err==nil || err==ErrFull {
		if rerr := s.sm.release(); rerr!=nil {
			err = rerr
		} else if cerr := s.sm.Checkpoint(); cerr!=nil {
			err = cerr
		}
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

// A Space is the room on a store's disk, in bytes.
type Space struct {
	// Total is the size of the segments less their headers.
	Total	uint64

	// Free is what lies in free blocks, less the blocks that are not
	// committed yet; until the next commit drops them, those include
	// the blocks that later writes replaced. What files on the disk
	// gave up since the last pass of the collector is not in it until
	// a pass finds it.
	Free	uint64

	// Avail is what a write that makes its file longer may use: the
	// room that the free blocks are sure to have for blocks, less the
	// blocks that are not committed, less the reserve. It is smaller
	// than Free less the reserve by what a commit may lose of the
	// free blocks: little where they are large, and most of Free
	// where they are small holes among live data.
	Avail	uint64

	// Small is what lies in the small free blocks that the store
	// knows of. It is not in Free, and no room is promised for it: a
	// small free block holds some blocks and not others. The store
	// does not know of the small free blocks on a list that no pass
	// of the collector has written since the store was opened, nor of
	// those that the allocator took and let go of, until a pass lists
	// them again.
	Small	uint64
}

// Space reports the room on the disk. The first call after the store is
// opened, if no Write came before it, reads the header of every segment.
func (s *Store) Space() (Space, error) {
	bc := s.bc
	bc.Lock()
	err, known := bc.err, bc.freeKnown
	bc.Unlock()
	if err==nil && !known {
		err = s.countFree()
	}

	if err!=nil {
		return Space{}, err
	}

	sp := Space{Total: s.sm.bodyBytes(), Small: s.sm.smallBytes()}
	bc.Lock()
	sp.Free = bc.free - min(bc.free, uint64(bc.ucsize))
	if room := bc.room(); room > bc.reserve {
		sp.Avail = room - bc.reserve
	}
	bc.Unlock()
	return sp, nil
}

// countFree counts the free space on the disk, for the first write since
// the store was opened: it reads the free list's record in the header of
// every segment.
func (s *Store) countFree() error {
	s.sm.Lock()
	err := s.sm.load()
	s.sm.Unlock()
	if err!=nil {
		return err
	}

	s.bc.Lock()
	s.bc.free, s.bc.usable, s.bc.freeKnown = s.sm.freeBytes()
	s.bc.Unlock()
	return nil
}

// Reclaim looks for the space that files gave up, for a caller about to
// report what is free. That space is not free until a commit lets the
// last of it go and a pass of the collector lists it, and a pass runs
// only when a write or a commit finds no room, or when a commit leaves
// little. So a full disk whose files were removed reports itself full
// until the next write that needs room. Where the room is below
// Config.Lowwater, and a pass may find space that the last did not,
// Reclaim commits, and runs a pass or waits for the one under way.
// Space then tells what was found. With more room than that, or with
// nothing let go since the last pass, Reclaim does nothing.
func (s *Store) Reclaim() error {
	bc := s.bc
	bc.Lock()
	err, known := bc.err, bc.freeKnown
	bc.Unlock()
	if err==nil && !known {
		err = s.countFree()
	}

	if err!=nil {
		return err
	}

	bc.Lock()
	stale := bc.garbage && bc.room() < bc.lowwater
	bc.Unlock()
	if !stale {
		return nil
	}

	// The table of the last commit names what was removed since, and
	// a pass keeps what it names.
	err = bc.Commit(1)
	if err!=nil && err!=ErrFull {
		return err
	}

	return s.findRoom()
}

// makeRoom looks for room on the disk for the blocks bs of a Write that
// found none, and stores them if it finds the room. A commit drops the
// uncommitted blocks that nothing holds any longer, and tells how much is
// free. That alone is often enough: the blocks that later writes replaced
// count against the room until a commit drops them. If it is not, the
// Write waits for the pass of the collector that is under way, if one is,
// and a pass follows if one may find more than the last did.
func (s *Store) makeRoom(bs []*Block, grows bool) error {
	defer s.bc.countWait(time.Now(), true)
	err := s.bc.Commit(1)
	if err!=nil && err!=ErrFull {
		return err
	}

	err = s.bc.StoreBlocks(bs, grows)
	if err!=ErrFull {
		return err
	}

	err = s.findRoom()
	if err!=nil {
		return err
	}

	return s.bc.StoreBlocks(bs, grows)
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
// a named root leads to it. Sync fails with ErrFull if the disk has no
// room; nothing is lost, and nothing more is durable.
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
