package main

import (
	"flag"
	"fmt"
	"github.com/lionkov/navawi"
)

var root = flag.Int64("r", 0, "file id")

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

	s, err := store.Dump(uint64(*root), true)
	fmt.Printf("%s", s)
}
