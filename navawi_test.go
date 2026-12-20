package navawi

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// A root must stay resolvable under the ID Write returned until it is
// forgotten, even after commits renumber it, and Forget must clear its
// live mark. Each writer keeps its current root live until its next
// write, so commits renumber live roots; the small commit threshold makes
// commits frequent. An expired ID fails in Get; a missed mark stays in
// liveblocks.
func TestLiveRoots(t *testing.T) {
	const (
		threads = 8
		writes  = 1000
		datasz  = 4096
	)

	conf := DefaultConfig
	conf.Maxuncommitted = 16 * 1024
	st, _ := newTestStore(t, 256*1024*1024, conf)
	defer st.Close()

	var wg sync.WaitGroup
	errs := make(chan error, threads)
	for i := 0; i < threads; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			data := make([]byte, datasz)
			root := uint64(0)
			for j := 0; j < writes; j++ {
				newroot, err := st.Write(root, 0, datasz, datasz, data, BTData)
				if err == nil && root != 0 {
					err = st.Forget(root)
				}

				if err != nil {
					errs <- err
					return
				}

				root = newroot
			}

			errs <- st.Forget(root)
		}()
	}

	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}

	bc := st.bc
	bc.Lock()
	n := len(bc.liveblocks)
	bc.Unlock()
	if n != 0 {
		t.Errorf("%d live marks remain after every root was forgotten", n)
	}
}

// Two stores in one process must not share state.
func TestTwoStores(t *testing.T) {
	st1, _ := newTestStore(t, 1024*1024, testConfig)
	defer st1.Close()
	st2, _ := newTestStore(t, 1024*1024, testConfig)
	defer st2.Close()

	d1 := bytes.Repeat([]byte{1}, 3000)
	d2 := bytes.Repeat([]byte{2}, 5000)
	r1, err := st1.Write(0, 0, 0, len(d1), d1, BTData)
	if err != nil {
		t.Fatal(err)
	}

	r2, err := st2.Write(0, 0, 0, len(d2), d2, BTData)
	if err != nil {
		t.Fatal(err)
	}

	if err = st1.Sync(r1); err != nil {
		t.Fatal(err)
	}

	if err = st2.Sync(r2); err != nil {
		t.Fatal(err)
	}

	if b, err := readFile(st1, r1); err != nil || !bytes.Equal(b, d1) {
		t.Errorf("store 1: wrong content, error %v", err)
	}

	if b, err := readFile(st2, r2); err != nil || !bytes.Equal(b, d2) {
		t.Errorf("store 2: wrong content, error %v", err)
	}
}

// Close must commit the files that are held, and a closed store must
// refuse work.
func TestClose(t *testing.T) {
	st, d := newTestStore(t, 1024*1024, testConfig)
	data := bytes.Repeat([]byte{7}, 3000)
	root, err := st.Write(0, 0, 0, len(data), data, BTData)
	if err != nil {
		t.Fatal(err)
	}

	// A name leads to the file after the restart.
	if err = st.SetRoot("file", root); err != nil {
		t.Fatal(err)
	}

	if err = st.Close(); err != nil {
		t.Fatal(err)
	}

	if _, err = st.Write(0, 0, 0, len(data), data, BTData); err != ErrClosed {
		t.Errorf("Write on a closed store: error %v", err)
	}

	if err = st.Sync(root); err != ErrClosed {
		t.Errorf("Sync on a closed store: error %v", err)
	}

	if err = st.Forget(root); err != ErrClosed {
		t.Errorf("Forget on a closed store: error %v", err)
	}

	if err = st.Close(); err != ErrClosed {
		t.Errorf("second Close: error %v", err)
	}

	st, err = OpenDisk(d, testConfig)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	id, err := st.Root("file")
	if err != nil {
		t.Fatal(err)
	}

	if b, err := readFile(st, id); err != nil || !bytes.Equal(b, data) {
		t.Errorf("wrong content after Close, error %v", err)
	}
}

// Sync of a file that is not held must fail, not wait for a commit that
// will never include the file.
func TestSyncForgotten(t *testing.T) {
	st, _ := newTestStore(t, 1024*1024, testConfig)
	defer st.Close()

	root, err := st.Write(0, 0, 0, 100, make([]byte, 100), BTData)
	if err != nil {
		t.Fatal(err)
	}

	if err = st.Forget(root); err != nil {
		t.Fatal(err)
	}

	if err = st.Sync(root); !errors.Is(err, ErrNotHeld) {
		t.Errorf("Sync of a forgotten file: error %v", err)
	}
}

// A block damaged on the disk must fail its checksum when read.
func TestChecksum(t *testing.T) {
	st, d := newTestStore(t, 1024*1024, testConfig)
	data := bytes.Repeat([]byte{7}, 100)
	root, err := st.Write(0, 0, 0, len(data), data, BTData)
	if err != nil {
		t.Fatal(err)
	}

	root = diskID(t, st, root)

	// Fill the first segment, so that the damage is in a segment that
	// the chain has left. A damaged fragment after the last checkpoint
	// looks like an interrupted write and ends the chain.
	fill := make([]byte, 8192)
	for i := 0; i < 16; i++ {
		r, err := st.Write(0, 0, 0, len(fill), fill, BTData)
		if err == nil {
			err = st.Sync(r)
		}

		if err != nil {
			t.Fatal(err)
		}
	}

	if idOffset(root) >= uint64(testConfig.Segmentsz) || st.sm.tip < uint64(testConfig.Segmentsz) {
		t.Fatalf("root %#x is not in a segment that the chain has left", root)
	}

	if err = st.Close(); err != nil {
		t.Fatal(err)
	}

	d.data[idOffset(root)+BTHeaderSize+50] ^= 1
	st, err = OpenDisk(d, testConfig)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	holdDiskID(st, root)
	_, err = readFile(st, root)
	if err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Errorf("read of a damaged block: error %v", err)
	}
}

// A read of a block whose IDs its commit rewrites sees the block as it
// was before the rewrite or after it, never part way. Run it with -race
// as well.
func TestReadDuringCommit(t *testing.T) {
	st, _ := newTestStore(t, 64<<20, DefaultConfig)
	defer st.Close()

	var refs atomic.Uint64
	stop := make(chan bool)
	torn := make(chan string, 1)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		buf := make([]byte, 64*EntryUnit)
		for {
			select {
			case <-stop:
				return
			default:
			}

			root := refs.Load()
			if root == 0 {
				continue
			}

			n, err, _ := st.Read(root, 0, buf, true)
			if err != nil || n != len(buf) {
				torn <- "read failed"
				return
			}

			for p := buf[EntryUnit:]; len(p) > 0; p = p[EntryUnit:] {
				if !bytes.Equal(p[:IDSize], buf[:IDSize]) {
					torn <- "the copies differ"
					return
				}
			}
		}
	}()

	// Every root stays live: the reader may use any of them.
	for i := 0; i < 200; i++ {
		data, err := st.Write(0, 0, 0, 16, bytes.Repeat([]byte{byte(i)}, 16), BTData)
		if err != nil {
			t.Fatal(err)
		}

		block := make([]byte, 64*EntryUnit)
		for p := block; len(p) > 0; p = p[EntryUnit:] {
			pint64(data, p)
		}

		root, err := st.Write(0, 0, 0, len(block), block, BTEntry1)
		if err != nil {
			t.Fatal(err)
		}

		refs.Store(root)
		if err := st.Sync(root); err != nil {
			t.Fatal(err)
		}
	}

	close(stop)
	wg.Wait()
	select {
	case msg := <-torn:
		t.Fatal(msg)
	default:
	}
}

// Writers, each on its own file, replace the file's root at every write
// and forget the old one, while commits run after every few blocks. A
// writer that descends a tree reads an uncommitted ID in a node and then
// looks the block up; a commit in between gives the block its disk ID.
// And a writer makes a node for leaves that it made before a commit of
// another writer's newer blocks. Neither may lose a block. Run it with
// -race as well.
func TestWritersForget(t *testing.T) {
	for iter := 0; iter < 10; iter++ {
		st, _ := newTestStore(t, 64<<20, testConfig)
		failed := make(chan error, 4)
		var wg sync.WaitGroup
		for w := 0; w < 4; w++ {
			wg.Add(1)
			go func(w int) {
				defer wg.Done()
				var root uint64
				for i := 0; i < 400; i++ {
					chunk := bytes.Repeat([]byte{byte(w), byte(i)}, 700)
					nroot, err := st.Write(root, uint64(i%40)*1000, uint64(i%40)*1000+1400, len(chunk), chunk, BTData)
					if err != nil {
						failed <- fmt.Errorf("writer %d, round %d: Write(%d): %v", w, i, root, err)
						return
					}
					if root != 0 {
						st.Forget(root)
					}
					root = nroot
					if i%5 == w {
						if err := st.Sync(root); err != nil {
							failed <- fmt.Errorf("writer %d, round %d: Sync(%d): %v", w, i, root, err)
							return
						}
					}
				}
			}(w)
		}
		wg.Wait()
		select {
		case err := <-failed:
			t.Fatalf("store %d: %v", iter, err)
		default:
		}
		if err := st.Close(); err != nil {
			t.Fatalf("store %d: %v", iter, err)
		}
	}
}

// boundsConfig is testConfig with segments that hold the largest block a
// store can have.
func boundsConfig() Config {
	conf := testConfig
	conf.Segmentsz = 1024 * 1024
	conf.Maxuncommitted = 256 * 1024
	conf.floor = 0
	return conf
}

// OpenDisk refuses a configuration that the store cannot work with, and
// the disk is still its caller's. It used to take any: with index nodes
// of a size that is no multiple of an entry's, a file was written that
// could not be read; with a node or a leaf of no size, or of more than
// the 65,535 bytes that a block can have, Write panicked; with no time
// between commits, the goroutine that commits did.
func TestConfigRefused(t *testing.T) {
	for _, c := range []struct {
		name string
		set  func(conf *Config)
	}{
		{"a node of no size", func(conf *Config) { conf.Maxblocksz = 0 }},
		{"a node of one entry", func(conf *Config) { conf.Maxblocksz = BTEntrySize }},
		{"a node that splits an entry", func(conf *Config) { conf.Maxblocksz = 100 }},
		{"a node longer than a block", func(conf *Config) { conf.Maxblocksz = 65536 }},
		{"a leaf of no size", func(conf *Config) { conf.Maxdatablocksz = 0 }},
		{"a leaf longer than a block", func(conf *Config) { conf.Maxdatablocksz = 65536 }},
		{"no time between commits", func(conf *Config) { conf.Committime = 0 }},
		{"a time between commits below zero", func(conf *Config) { conf.Committime = -time.Second }},
	} {
		t.Run(c.name, func(t *testing.T) {
			good := boundsConfig()
			st, d := newTestStore(t, 8*1024*1024, good)
			data := bytes.Repeat([]byte{7}, 3000)
			root, err := st.Write(0, 0, 0, len(data), data, BTData)
			if err == nil {
				err = st.SetRoot("file", root)
			}
			if err == nil {
				err = st.Close()
			}
			if err != nil {
				t.Fatal(err)
			}

			bad := good
			c.set(&bad)
			if st, err := OpenDisk(d, bad); err == nil {
				st.Close()
				t.Fatal("OpenDisk took the configuration")
			}

			st, err = OpenDisk(d, good)
			if err != nil {
				t.Fatalf("the disk after the refusal: %v", err)
			}
			defer st.Close()
			if root, err = st.Root("file"); err != nil {
				t.Fatal(err)
			}
			if b, err := readFile(st, root); err != nil || !bytes.Equal(b, data) {
				t.Errorf("wrong content after the refusal, error %v", err)
			}
		})
	}
}

// The store works with the smallest and the largest index node and leaf
// that OpenDisk takes: a file is written, committed, read from the disk
// opened again, and is what it was after a pass of the collector.
func TestConfigLimits(t *testing.T) {
	leaf := testConfig.Maxdatablocksz
	for _, c := range []struct {
		name   string
		set    func(conf *Config)
		size   int // of the file
		levels int
	}{
		// 100 leaves under nodes of two entries
		{"a node of two entries", func(conf *Config) { conf.Maxblocksz = 2 * BTEntrySize }, 100 * leaf, 8},
		// 5,000 leaves under nodes of 4,095 entries
		{"the largest node", func(conf *Config) { conf.Maxblocksz = 65520 }, 5000 * leaf, 3},
		{"a leaf of one byte", func(conf *Config) { conf.Maxdatablocksz = 1 }, 100, 3},
		{"the largest leaf", func(conf *Config) { conf.Maxdatablocksz = 65535 }, 5 * 65535, 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			conf := boundsConfig()
			c.set(&conf)
			st, d := newTestStore(t, 16*1024*1024, conf)
			model := make([]byte, c.size)
			for i := range model {
				model[i] = byte(i * 7 >> 3)
			}
			root, err := st.Write(0, 0, 0, len(model), model, BTData)
			if err == nil {
				err = st.Sync(root)
			}
			if err == nil {
				err = st.SetRoot("file", root)
			}
			if err == nil {
				err = st.Close()
			}
			if err != nil {
				t.Fatal(err)
			}

			if st, err = OpenDisk(d, conf); err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			if root, err = st.Root("file"); err != nil {
				t.Fatal(err)
			}
			if got := fileLevels(t, st, root); got != c.levels {
				t.Errorf("the file has %d levels, want %d", got, c.levels)
			}
			if b, err := readFile(st, root); err != nil || !bytes.Equal(b, model) {
				t.Fatalf("the file is not what was written, error %v", err)
			}
			if _, err := st.Collect(); err != nil {
				t.Fatalf("a pass of the collector: %v", err)
			}
			if b, err := readFile(st, root); err != nil || !bytes.Equal(b, model) {
				t.Errorf("the file is not what was written after a pass of the collector, error %v", err)
			}
		})
	}
}
