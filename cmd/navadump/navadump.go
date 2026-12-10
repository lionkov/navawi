package main

import (
	"flag"
	"fmt"
	"github.com/lionkov/navawi"
)

var name = flag.String("n", "navafs", "name of the root to dump")

func main() {
	flag.Parse()
	if flag.NArg() != 1 {
		fmt.Printf("disk name expected\n")
		return
	}

	store, err := navawi.Open(flag.Arg(0), navawi.DefaultConfig)
	if err != nil {
		fmt.Printf("Error: %s\n", err)
		return
	}

	// The store reads only a root that is held, and a named root is the
	// only one that a new process can take.
	root, err := store.Root(*name)
	if err != nil {
		fmt.Printf("Error: root %q: %s\n", *name, err)
		return
	}

	s, _ := store.Dump(root, true)
	fmt.Printf("%s", s)
}
