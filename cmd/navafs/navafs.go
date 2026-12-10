package main

import (
	"errors"
	"flag"
	"fmt"
	"net/http"
	"log"
	"os"
	"os/signal"
	"syscall"
	"github.com/lionkov/navawi"
	"github.com/lionkov/ninep"
)

var addr = flag.String("addr", ":5640", "network address")
var debug = flag.Int("d", 0, "print debug messages")
var disk *string = flag.String("disk", "godisk", "navawi disk")
var fs *Fs
var store *navawi.Store

func main() {
	flag.Parse()

	d, err := os.OpenFile(*disk, os.O_RDWR, 0666)
	if err != nil {
		log.Println(err)
		return
	}

	err = setup(d, navawi.DefaultConfig)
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
	go http.ListenAndServe(":6060", nil)
	err = fs.StartNetListener("tcp", *addr)
	if err != nil {
		log.Println(err)
	}
}

// setup opens the store on the disk d, reads the file system it holds,
// or makes one if it holds none, and readies the 9P server fs.
func setup(d navawi.Disk, conf navawi.Config) error {
	var err error

	store, err = navawi.OpenDisk(d, conf)
	if err != nil {
		return err
	}

	if ok:=store.RegisterDataType(btsuper); !ok {
		return errors.New("can't register super type")
	}

	if ok:=store.RegisterDataType(btdirentry); !ok {
		return errors.New("can't register directory entry type")
	}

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
