package navawi

import (
	"fmt"
	"math/bits"
	"time"
)

// A Layout tells how the plain data of some files lies on the disk.
//
// An extent is a run of a file's leaves, in the order of the file, with
// nothing between them on the disk but index nodes of the same file. A
// fragment's header ends an extent, so no extent is longer than a
// fragment. Bytes over Extents is the mean extent; Bytes over Files is
// what it would be if every file lay in one piece.
type Layout struct {
	Files   uint64 // files with at least one leaf of plain data
	Leaves  uint64 // their leaves
	Bytes   uint64 // the space of those leaves on the disk, headers included
	Extents uint64
}

// Extents is what Store.Extents found.
type Extents struct {
	All  Layout // every file
	Long Layout // the files of two leaves or more

	// How far apart the extents of a file lie. Where an extent ends
	// and the next leaf of the file lies further on the disk, Gaps[n]
	// counts it, n being the number of bits of the bytes between the
	// two: 2^(n-1) bytes or more, and fewer than 2^n. Back counts the
	// extents whose next leaf lies before them. An extent ends after
	// the index nodes of the file that follow its last leaf. The
	// header of a fragment alone is a gap of 40 bytes, in Gaps[6].
	Gaps []uint64
	Back uint64

	// Time is how long the walk took, the commit before it left out.
	Time time.Duration
}

// Extents reports how the files that the file root leads to lie on the
// disk: root itself, and every file that an entry of one of them names.
// The caller holds root. A file that several entries name is counted
// once.
//
// Extents commits first, as Sync does, and measures the file as it then
// is on the disk; what is written to it afterwards is not counted. It
// reads the index nodes and the leaves of entries, and the header of
// each file that is a single leaf; it reads no plain data, and goes past
// the block cache and the disk cache. For the file it is on it keeps
// twelve bytes a leaf.
//
// Files may be written and the collector may run meanwhile: the caller's
// hold of root keeps every block that the walk reads.
func (s *Store) Extents(root uint64) (*Extents, error) {
	if err := s.Sync(root); err != nil {
		return nil, err
	}

	e := new(Extents)
	if root == IDNull {
		return e, nil
	}

	start := time.Now()
	id, err := s.Id(root)
	if err != nil {
		return nil, err
	}

	if id%2 != 0 {
		return nil, fmt.Errorf("extents: the root %d has no disk ID after a commit", root)
	}

	w := &extentWalk{
		e:       e,
		nodes:   &markReader{disk: s.disk, ahead: BTHeaderSize + uint32(s.conf.Maxblocksz)},
		headers: &markReader{disk: s.disk},
		roots:   []uint64{id},
	}
	seen := make(map[uint64]struct{})
	for len(w.roots) > 0 {
		id := w.roots[len(w.roots)-1]
		w.roots = w.roots[:len(w.roots)-1]
		if _, ok := seen[id]; ok {
			continue
		}

		seen[id] = struct{}{}
		if err := w.file(id); err != nil {
			return nil, fmt.Errorf("extents: %v", err)
		}
	}

	e.Time = time.Since(start)
	return e, nil
}

// An extentWalk is the state of Store.Extents.
type extentWalk struct {
	e       *Extents
	nodes   *markReader // for the blocks that hold IDs
	headers *markReader // for the headers of single leaves
	roots   []uint64    // the files still to walk
	b       Block

	// A copy of the node that the walk is in at each level, since
	// the reader has one buffer.
	levels [BTMaxLevels][]byte
}

// A fileShape is where the blocks of one file lie: its leaves of plain
// data start at offsets, in the order of the file, and take spaces; index
// has the space of each of its index nodes, by where the node starts.
type fileShape struct {
	offsets []uint64
	spaces  []uint32
	index   map[uint64]uint32
}

// file counts the file with the committed root id, and adds the files
// that its entries name to those still to walk.
func (w *extentWalk) file(id uint64) error {
	if id%2 != 0 || !validID(id) {
		return fmt.Errorf("invalid block ID %#x", id)
	}

	if id&idNoIDs != 0 {
		// one leaf of plain data
		length, _, _, err := readHeader(w.headers, id)
		if err != nil {
			return err
		}

		w.count(1, uint64(blockSpace(length)), 1)
		return nil
	}

	if err := readBlock(w.nodes, id, &w.b); err != nil {
		return err
	}

	if !isNode(w.b.Type()) {
		w.entries()
		return nil
	}

	f := &fileShape{index: make(map[uint64]uint32)}
	if err := w.node(f); err != nil {
		return err
	}

	if len(f.offsets) == 0 {
		// leaves of entries only, or holes only
		return nil
	}

	bytes := uint64(f.spaces[0])
	extents := uint64(1)
	for i := 1; i < len(f.offsets); i++ {
		bytes += uint64(f.spaces[i])

		// The leaf continues the extent if it starts where the
		// leaf before it ends, or where index nodes of the file
		// that follow that leaf end.
		pos := f.offsets[i-1] + uint64(f.spaces[i-1])
		for pos != f.offsets[i] {
			space, ok := f.index[pos]
			if !ok {
				extents++
				w.e.gap(pos, f.offsets[i])
				break
			}

			pos += uint64(space)
		}
	}

	w.count(uint64(len(f.offsets)), bytes, extents)
	return nil
}

// count adds a file of so many leaves, bytes and extents to the result.
func (w *extentWalk) count(leaves, bytes, extents uint64) {
	w.e.All.add(leaves, bytes, extents)
	if leaves >= 2 {
		w.e.Long.add(leaves, bytes, extents)
	}
}

// gap counts an extent that ends at end, the next leaf of its file
// starting at next.
func (e *Extents) gap(end, next uint64) {
	if next < end {
		e.Back++
		return
	}

	n := bits.Len64(next - end)
	for len(e.Gaps) <= n {
		e.Gaps = append(e.Gaps, 0)
	}

	e.Gaps[n]++
}

func (l *Layout) add(leaves, bytes, extents uint64) {
	l.Files++
	l.Leaves += leaves
	l.Bytes += bytes
	l.Extents += extents
}

// entries adds the files that the leaf of entries in w.b names to those
// still to walk.
func (w *extentWalk) entries() {
	esize := EntrySize(w.b.Type())
	if esize == 0 {
		return
	}

	for data := w.b.Data; len(data) >= esize; data = data[esize:] {
		if id, _ := gint64(data); id != IDNull && id != IDInval {
			w.roots = append(w.roots, id)
		}
	}
}

// node walks the subtree of the index node in w.b, in the order of the
// file, and adds its blocks to f.
func (w *extentWalk) node(f *fileShape) error {
	level := w.b.Level()
	f.index[idOffset(w.b.Offset)] = blockSpace(w.b.Length)
	data := append(w.levels[level][:0], w.b.Data...)
	w.levels[level] = data
	for ; len(data) >= BTEntrySize; data = data[BTEntrySize:] {
		child, p := gint64(data)
		size, _ := gint64(p)
		switch {
		case child == IDNull:
			// a hole
			continue
		case child%2 != 0 || !validID(child):
			return fmt.Errorf("invalid block ID %#x in an index node", child)
		case child&idNoIDs != 0:
			// a leaf of plain data, as long as the node says
			f.offsets = append(f.offsets, idOffset(child))
			f.spaces = append(f.spaces, blockSpace(uint16(size)))
			continue
		}

		if err := readBlock(w.nodes, child, &w.b); err != nil {
			return err
		}

		if !isNode(w.b.Type()) {
			w.entries()
		} else if err := w.node(f); err != nil {
			return err
		}
	}

	return nil
}
