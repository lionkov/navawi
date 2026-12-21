package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"log"
	"os"
	"os/signal"
	"runtime/pprof"
	"strings"
	"sync/atomic"
	"syscall"
	"github.com/lionkov/navawi"
	"github.com/lionkov/ninep"
)

var addr = flag.String("addr", ":5640", "network address")
var statsaddr = flag.String("stats", ":6060", "network address of the statistics, over HTTP")
var debug = flag.Int("d", 0, "print debug messages")
var disk *string = flag.String("disk", "godisk", "navawi disk")

// The settings of the store that measurements vary.
var leaf = flag.Int("leaf", navawi.DefaultConfig.Maxdatablocksz, "largest data block, in bytes")
var node = flag.Int("node", navawi.DefaultConfig.Maxblocksz, "largest index node, in bytes")
var reserve = flag.Uint64("reserve", navawi.DefaultConfig.Reserve, "free space kept from longer files, in bytes")
var lowwater = flag.Uint64("lowwater", navawi.DefaultConfig.Lowwater, "room below which the collector runs in the background, in bytes; 0 for never")
var markmem = flag.Uint64("markmem", navawi.DefaultConfig.Markmem, "limit on the memory of the collector's mark, in bytes; 0 for none")
var discard = flag.Bool("discard", navawi.DefaultConfig.Discard, "tell the disk of the space that the collector frees, if it can be told: a file comes to have holes")

var fs *Fs
var store *navawi.Store
var conf navawi.Config	// what the store was opened with

// What the clients have done since the server started.
var counters struct {
	writes, written	atomic.Uint64	// writes, and their bytes
	reads, read	atomic.Uint64	// reads, and the bytes returned
	syncs		atomic.Uint64	// requests to make the file system durable

	// The 9P requests of all the connections: those begun and those
	// answered, and the bytes of the requests and of the answers.
	requests, answered	atomic.Uint64
	tbytes, rbytes		atomic.Uint64
}

// The largest and the smallest data block that the flag allows. A block's
// length is 16 bits wide; no leaf smaller than 4096 bytes has been
// tried.
const (
	maxLeaf = 65535
	minLeaf = 4096
)

// The largest and the smallest index node that the flag allows: the
// sizes that have been tried. A node is made of whole entries. The limit
// is for the nodes that the server writes; it reads nodes of any size,
// so a disk can be served with another limit than it was written with.
const (
	maxNode = 8192
	minNode = 256
)

func main() {
	flag.Parse()
	if *leaf < minLeaf || *leaf > maxLeaf {
		log.Printf("-leaf %d: want %d to %d", *leaf, minLeaf, maxLeaf)
		os.Exit(2)
	}
	if *node < minNode || *node > maxNode || *node%navawi.BTEntrySize != 0 {
		log.Printf("-node %d: want a multiple of %d from %d to %d", *node, navawi.BTEntrySize, minNode, maxNode)
		os.Exit(2)
	}

	c := navawi.DefaultConfig
	c.Maxdatablocksz = *leaf
	c.Maxblocksz = *node
	c.Reserve = *reserve
	c.Lowwater = *lowwater
	c.Markmem = *markmem
	c.Discard = *discard

	d, err := os.OpenFile(*disk, os.O_RDWR, 0666)
	if err != nil {
		log.Println(err)
		return
	}

	err = setup(navawi.FileDisk(d), c)
	if err != nil {
		log.Println(err)
		return
	}

	// Commit the file system before exiting.
	sigc := make(chan os.Signal, 1)
	signal.Notify(sigc, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sigc
		if err := store.Close(); err != nil {
			log.Println(err)
			os.Exit(1)
		}

		os.Exit(0)
	}()

	store.HandleStats(http.DefaultServeMux)
	http.HandleFunc("/navafs/stats", serveStats)
	http.HandleFunc("/navafs/extents", serveExtents)
	http.HandleFunc("/navafs/goroutines", serveGoroutines)
	go func() {
		if err := http.ListenAndServe(*statsaddr, nil); err != nil {
			log.Println(err)
		}
	}()
	err = fs.StartNetListener("tcp", *addr)
	if err != nil {
		log.Println(err)
	}
}

// A Stats is what /navafs/stats reports: the settings of the store, the
// room on its disk, its counters, and what the clients have done. The
// write amplification is Store.FragmentBytes over WrittenBytes.
//
// The last four tell where a client that waits for an answer waits. They
// count the 9P requests of all the connections: those that the server
// began to serve and those that it answered, with the bytes of the
// requests and of the answers. While no request is being served the two
// numbers are equal, RequestBytes is what the connections received, and
// ReplyBytes what they sent; `ss -ti` shows the last two for a socket. A
// flush disturbs this: a request that was flushed is counted as answered,
// with the bytes of an answer, though none is sent, and one flushed
// before it began is not counted as begun.
type Stats struct {
	Config	navawi.Config
	Space	navawi.Space
	Store	navawi.Counters

	Writes, WrittenBytes	uint64
	Reads, ReadBytes	uint64
	Syncs			uint64

	Requests, Answered		uint64
	RequestBytes, ReplyBytes	uint64
}

func stats() (*Stats, error) {
	sp, err := store.Space()
	if err != nil {
		return nil, err
	}

	return &Stats{
		Config:		conf,
		Space:		sp,
		Store:		store.Counters(),
		Writes:		counters.writes.Load(),
		WrittenBytes:	counters.written.Load(),
		Reads:		counters.reads.Load(),
		ReadBytes:	counters.read.Load(),
		Syncs:		counters.syncs.Load(),
		Requests:	counters.requests.Load(),
		Answered:	counters.answered.Load(),
		RequestBytes:	counters.tbytes.Load(),
		ReplyBytes:	counters.rbytes.Load(),
	}, nil
}

// serveStats writes the statistics as JSON.
func serveStats(w http.ResponseWriter, r *http.Request) {
	st, err := stats()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.Encode(st)
}

// serveGoroutines writes the stack of every goroutine, as the runtime
// prints them when the server is killed with SIGQUIT. It is for a server
// that does not answer a client: the stacks show the request that waits,
// and for what. The runtime stops the server's goroutines while it
// collects them.
func serveGoroutines(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	pprof.Lookup("goroutine").WriteTo(w, 2)
}

// extents measures how the file or directory at path, and the files
// under it, lie on the disk. The path is from the root of the file
// system; an empty one is the root. It commits the file system first.
func extents(path string) (*navawi.Extents, error) {
	treeLock.RLock()
	f := super.root
	for _, name := range strings.Split(path, "/") {
		if name == "" {
			continue
		}

		var err error
		f, err = f.lookup(name)
		if err != nil {
			treeLock.RUnlock()
			return nil, err
		}
	}

	root := f.Root
	hold(root)
	treeLock.RUnlock()

	e, err := store.Extents(root)
	release(root)
	return e, storeErr(err)
}

// serveExtents writes, as JSON, the extents of the files under the path
// that the query names: /navafs/extents?path=/a/b.
func serveExtents(w http.ResponseWriter, r *http.Request) {
	e, err := extents(r.URL.Query().Get("path"))
	if err != nil {
		code := http.StatusInternalServerError
		if errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ENOTDIR) {
			code = http.StatusNotFound
		}

		http.Error(w, err.Error(), code)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.Encode(e)
}

// setup opens the store on the disk d, with the settings c, reads the
// file system it holds, or makes one if it holds none, and readies the 9P
// server fs.
func setup(d navawi.Disk, c navawi.Config) error {
	var err error

	// The statistics give the settings, and should say what the store
	// does.
	if _, ok := d.(navawi.Discarder); c.Discard && !ok {
		log.Println("the disk cannot be told of free space: the collector does not discard")
		c.Discard = false
	}

	store, err = navawi.OpenDisk(d, c)
	if err != nil {
		return err
	}

	conf = c
	counters.writes.Store(0)
	counters.written.Store(0)
	counters.reads.Store(0)
	counters.read.Store(0)
	counters.syncs.Store(0)
	counters.requests.Store(0)
	counters.answered.Store(0)
	counters.tbytes.Store(0)
	counters.rbytes.Store(0)

	fs = new(Fs)
	fs.Dotu = true
	fs.Dotl = true
	fs.Id = "ufs"
	fs.Debuglevel = *debug
	fs.user = ninep.OsUsers.Uid2User(os.Geteuid())
	fs.group = ninep.OsUsers.Gid2Group(os.Getegid())

	// Make a file system only on a disk that holds none: a super that
	// cannot be read is an error, not a reason to hide it under a new one.
	if err := ReadSuper(); err != nil {
		if err != syscall.ENOENT {
			return err
		}

		fmt.Printf("no super found, trying to create one...\n")
		if err := CreateSuper(); err != nil {
			return err
		}
	}

	if !fs.Start(fs) {
		return errors.New("can't start the 9P server")
	}

	return nil
}
