package navawi

import (
	"errors"
	"fmt"
	"sort"
	"sync"
	"syscall"
)

// The root table names the roots that an application wants kept and found
// again after a restart. It is a file of entries, each the ID of a root
// and the root's name, in the order of the names. Every commit records the
// ID of the table's own root in its fragment, which is how a mount finds
// it. An entry stays once it is made: a name that is taken away keeps its
// entry, with IDNull for its root.
const (
	rootEntrySize = 64

	// MaxRootName is the length of the longest name of a root.
	MaxRootName = rootEntrySize - IDSize
)

var btRoots = EntryType(rootEntrySize)

type rootTable struct {
	sync.Mutex
	root  uint64   // the root of the table's file, which the store holds; IDNull until a root is named
	names []string // entry i of the file is that of names[i]
}

// loadRoots reads the names of the root table that the last commit
// recorded.
func (s *Store) loadRoots() error {
	t := &s.roots
	t.root = s.sm.rootTable()
	if t.root == IDNull {
		return nil
	}

	s.bc.AddLiveBlock(t.root)
	size, err := s.Size(t.root)
	if err != nil {
		return err
	}

	buf := make([]byte, size)
	for p := buf; len(p) > 0; {
		n, err, _ := s.Read(t.root, size-uint64(len(p)), p, false)
		if err != nil {
			return err
		}

		if n == 0 {
			return errors.New("short read of the root table")
		}

		p = p[n:]
	}

	if size%rootEntrySize != 0 {
		return fmt.Errorf("root table of %d bytes", size)
	}

	for ; len(buf) > 0; buf = buf[rootEntrySize:] {
		name := buf[IDSize:rootEntrySize]
		for i, c := range name {
			if c == 0 {
				name = name[:i]
				break
			}
		}

		if len(name) == 0 {
			return errors.New("root table: an entry with no name")
		}

		if n := len(t.names); n > 0 && string(name) <= t.names[n-1] {
			return fmt.Errorf("root table: the name %q follows %q", name, t.names[n-1])
		}

		t.names = append(t.names, string(name))
	}

	return nil
}

// SetRoot gives the file root the name name, in place of the file that had
// it. The file is then kept, whether or not the caller goes on holding
// it, and Root finds it after a restart, once a Sync or a commit has made
// the naming durable. The caller must hold root. SetRoot with IDNull
// takes the name away.
//
// A name is 1 to MaxRootName bytes, none of them zero.
func (s *Store) SetRoot(name string, root uint64) error {
	if len(name) == 0 || len(name) > MaxRootName {
		return fmt.Errorf("root name of %d bytes", len(name))
	}

	for i := 0; i < len(name); i++ {
		if name[i] == 0 {
			return errors.New("root name with a zero byte")
		}
	}

	// Write would take it, as the ID of an entry that names no file.
	if root == IDInval {
		return errors.New("invalid root")
	}

	t := &s.roots
	t.Lock()
	defer t.Unlock()
	i := sort.SearchStrings(t.names, name)
	found := i < len(t.names) && t.names[i] == name
	if !found && root == IDNull {
		return nil
	}

	entry := make([]byte, rootEntrySize)
	copy(pint64(root, entry), name)
	start := uint64(i) * rootEntrySize
	end := start
	if found {
		end += rootEntrySize
	}

	// Only this entry is written: the others pass from the old leaves
	// to the new within the store, with the means of resolving the IDs
	// they hold.
	nroot, err := s.write(t.root, start, end, rootEntrySize, entry, btRoots, true)
	if err != nil {
		return err
	}

	if t.root != IDNull {
		if err := s.Forget(t.root); err != nil {
			return err
		}
	}

	t.root = nroot
	if !found {
		t.names = append(t.names, "")
		copy(t.names[i+1:], t.names[i:])
		t.names[i] = name
	}

	return nil
}

// Root returns the root that has the name name, and holds it: the caller
// must give the ID to Forget when it no longer uses the file. Root returns
// syscall.ENOENT if no root has the name.
func (s *Store) Root(name string) (uint64, error) {
	t := &s.roots
	t.Lock()
	defer t.Unlock()
	i := sort.SearchStrings(t.names, name)
	if i == len(t.names) || t.names[i] != name {
		return 0, syscall.ENOENT
	}

	root, err := s.Ref(t.root, uint64(i)*rootEntrySize)
	if err != nil {
		return 0, err
	}

	if root == IDNull {
		return 0, syscall.ENOENT
	}

	return root, nil
}

// Ref returns the ID that the entry at offset in the file root, which the
// caller holds, begins with, and holds the file that the ID names: the
// caller must give the ID to Forget when it no longer uses the file. IDNull and IDInval are
// returned as they are, and are not held. An entry in a hole holds
// IDNull.
//
// Ref fails if offset is not the start of an entry.
func (s *Store) Ref(root, offset uint64) (uint64, error) {
	bp, err := s.find(root, offset)
	if err != nil {
		return 0, err
	}

	defer bp.Release()
	e := &bp.entries[0]
	if offset >= e.end {
		// The offset is where a leaf or a hole ends: the entry, if
		// there is one, starts what follows.
		moved, err := bp.next(0)
		if err != nil {
			return 0, err
		}

		if !moved {
			return 0, fmt.Errorf("no entry at offset %d", offset)
		}
	}

	if e.Block == nil {
		return IDNull, nil
	}

	esize := uint64(EntrySize(e.Type()))
	if esize == 0 || e.pos%esize != 0 || e.pos >= uint64(len(e.Data)) {
		return 0, fmt.Errorf("no entry at offset %d", offset)
	}

	// The lock keeps a commit from replacing the ID in the leaf, and so
	// from dropping the means of resolving it, until the hold is in
	// place.
	e.RLock()
	defer e.RUnlock()
	id, _ := gint64(e.Data[e.pos:])
	if id != IDNull && id != IDInval {
		s.bc.AddLiveBlock(id)
	}

	return id, nil
}
