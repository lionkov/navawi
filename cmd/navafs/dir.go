package main

import (
	"errors"
	"github.com/lionkov/navawi"
	"github.com/lionkov/ninep"
	"syscall"
)

// A directory is a file of entries of DirEntrySize bytes, which the store
// knows as leaves of the type btDir: each entry begins with an ID. A file
// takes a head entry and as many continuation entries as its tail needs.
// The files of a directory are in the order of their names.
//
// Head entry
//
//	Root[8]		the file's root, or navawi.IDNull if the file is empty
//	Path[8]		Qid path
//	Length[8]
//	Mode[4]		the Qid type is its high byte
//	Mtime[4]
//	Version[4]	Qid version
//	Uidnum[4]
//	Gidnum[4]
//	Namelen[2]
//	the first headTail bytes of the tail
//
// Continuation entry
//
//	navawi.IDInval[8]
//	the next contTail bytes of the tail
//
// The tail is the name. For a file whose mode says it has an extension, a
// symbolic link or a device, Extlen[2] and the extension follow the name.
// Zeros fill the last entry.
const (
	DirEntrySize = 64
	headSize     = 46
	headTail     = DirEntrySize - headSize
	contTail     = DirEntrySize - navawi.IDSize

	// the modes of the files that have an extension
	extModes = ninep.DMSYMLINK | ninep.DMDEVICE
)

var btDir = navawi.EntryType(DirEntrySize)

type FileInfo struct {
	ninep.Dir

	Root        uint64 // id of the file
	entryOffset uint64 // offset in the parent file
	entrySize   uint64 // size of the file's entries
}

var errBadEntry = errors.New("bad directory entry")

// isCont reports whether the entry is a continuation entry.
func isCont(entry []byte) bool {
	id, _ := gint64(entry)
	return id == navawi.IDInval
}

// encodeFileInfo returns the entries of fi: a head and its continuations.
// It keeps the owner and the group by number only, and the extension only
// of a file whose mode says it has one.
func encodeFileInfo(fi *FileInfo) []byte {
	tail := []byte(fi.Name)
	if fi.Mode&extModes != 0 {
		var extlen [2]byte
		pint16(uint16(len(fi.Ext)), extlen[:])
		tail = append(append(tail, extlen[:]...), fi.Ext...)
	}

	n := 1
	if len(tail) > headTail {
		n += (len(tail) - headTail + contTail - 1) / contTail
	}

	buf := make([]byte, n*DirEntrySize)
	p := pint64(fi.Root, buf)
	p = pint64(fi.Path, p)
	p = pint64(fi.Length, p)
	p = pint32(fi.Mode, p)
	p = pint32(fi.Mtime, p)
	p = pint32(fi.Version, p)
	p = pint32(fi.Uidnum, p)
	p = pint32(fi.Gidnum, p)
	p = pint16(uint16(len(fi.Name)), p)
	tail = tail[copy(p[:headTail], tail):]
	for e := buf[DirEntrySize:]; len(e) > 0; e = e[DirEntrySize:] {
		pint64(navawi.IDInval, e)
		tail = tail[copy(e[navawi.IDSize:DirEntrySize], tail):]
	}

	return buf
}

// decodeFileInfo decodes into fi the file whose entries start buf, which
// holds whole entries: the file's and perhaps those of the files after
// it. It returns the size of the file's entries, or errBadEntry if they
// are not exactly the entries that the file's fields call for.
func decodeFileInfo(buf []byte, fi *FileInfo) (int, error) {
	if len(buf) < DirEntrySize || isCont(buf) {
		return 0, errBadEntry
	}

	var namelen uint16
	fi.Root, buf = gint64(buf)
	fi.Path, buf = gint64(buf)
	fi.Length, buf = gint64(buf)
	fi.Mode, buf = gint32(buf)
	fi.Mtime, buf = gint32(buf)
	fi.Version, buf = gint32(buf)
	fi.Uidnum, buf = gint32(buf)
	fi.Gidnum, buf = gint32(buf)
	namelen, buf = gint16(buf)
	fi.Qid.Type = uint8(fi.Mode >> 24)

	// the tail: what is left of the head, then the continuations
	tail := append([]byte(nil), buf[:headTail]...)
	n := DirEntrySize
	for buf = buf[headTail:]; len(buf) >= DirEntrySize && isCont(buf); buf = buf[DirEntrySize:] {
		tail = append(tail, buf[navawi.IDSize:DirEntrySize]...)
		n += DirEntrySize
	}

	used := int(namelen)
	if len(tail) < used {
		return 0, errBadEntry
	}

	fi.Name = string(tail[:used])
	fi.Ext = ""
	if fi.Mode&extModes != 0 {
		if len(tail) < used+2 {
			return 0, errBadEntry
		}

		extlen, p := gint16(tail[used:])
		used += 2 + int(extlen)
		if len(tail) < used {
			return 0, errBadEntry
		}

		fi.Ext = string(p[:extlen])
	}

	// no continuation that the tail does not need
	if used <= headTail && n != DirEntrySize || used > headTail && len(tail)-used >= contTail {
		return 0, errBadEntry
	}

	return n, nil
}

// readEntries reads the entries of the directory file dir, size bytes
// long, from offset on: at most count bytes of them.
func readEntries(dir, size, offset uint64, count int) ([]byte, error) {
	if uint64(count) > size-offset {
		count = int(size - offset)
	}

	buf := make([]byte, count)
	n, err, _ := store.Read(dir, offset, buf, true)
	if err != nil {
		return nil, err
	}

	if n != count {
		return nil, errors.New("short read")
	}

	return buf, nil
}

// fileEntries returns the entries of the file that the entry at offset
// in the directory file dir, size bytes long, belongs to, and the offset
// of the first of them, the head.
func fileEntries(dir, size, offset uint64) (uint64, []byte, error) {
	const window = 4 * DirEntrySize

	buf, err := readEntries(dir, size, offset, window)
	if err != nil {
		return 0, nil, err
	}

	// back to the head
	for isCont(buf) {
		if offset == 0 {
			return 0, nil, errBadEntry
		}

		back := uint64(window)
		if back > offset {
			back = offset
		}

		pre, err := readEntries(dir, size, offset-back, int(back))
		if err != nil {
			return 0, nil, err
		}

		i := int(back) - DirEntrySize
		for i > 0 && isCont(pre[i:]) {
			i -= DirEntrySize
		}

		buf = append(pre[i:], buf...)
		offset -= back - uint64(i)
	}

	// on to the last continuation
	end := DirEntrySize
	for {
		for end < len(buf) && isCont(buf[end:]) {
			end += DirEntrySize
		}

		if end < len(buf) || offset+uint64(end) == size {
			return offset, buf[:end], nil
		}

		more, err := readEntries(dir, size, offset+uint64(end), window)
		if err != nil {
			return 0, nil, err
		}

		buf = append(buf, more...)
	}
}

// bsearchEntry does a binary search in the directory file dir for the
// file name. If it finds the file, it returns the file's FileInfo, with
// the offset and the size of its entries. If not, it returns nil and the
// offset where the file's entries should be inserted.
func bsearchEntry(dir uint64, name string) (uint64, *FileInfo, error) {
	size, err := store.Size(dir)
	if err != nil {
		return 0, nil, err
	}

	if size%DirEntrySize != 0 {
		return 0, nil, errBadEntry
	}

	// b and t are entry numbers
	b, t := uint64(0), size/DirEntrySize
	for b < t {
		offset, entries, err := fileEntries(dir, size, (b+t)/2*DirEntrySize)
		if err != nil {
			return 0, nil, err
		}

		fi := new(FileInfo)
		if _, err := decodeFileInfo(entries, fi); err != nil {
			return 0, nil, err
		}

		if fi.Name == name {
			fi.entryOffset = offset
			fi.entrySize = uint64(len(entries))
			return offset, fi, nil
		} else if fi.Name < name {
			b = (offset + uint64(len(entries))) / DirEntrySize
		} else {
			t = offset / DirEntrySize
		}
	}

	return b * DirEntrySize, nil, nil
}

func FindEntry(dir uint64, name string) (*FileInfo, error) {
	_, fi, err := bsearchEntry(dir, name)
	if err != nil {
		return nil, err
	}

	if fi == nil {
		return nil, syscall.ENOENT
	}

	return fi, nil
}

// readDir returns the entries of the directory file dir, in order.
func readDir(dir uint64) ([]FileInfo, error) {
	size, err := store.Size(dir)
	if err != nil {
		return nil, err
	}

	if size%DirEntrySize != 0 {
		return nil, errBadEntry
	}

	buf, err := readEntries(dir, size, 0, int(size))
	if err != nil {
		return nil, err
	}

	var fis []FileInfo
	for len(buf) > 0 {
		var fi FileInfo
		n, err := decodeFileInfo(buf, &fi)
		if err != nil {
			return nil, err
		}

		fis = append(fis, fi)
		buf = buf[n:]
	}

	return fis, nil
}

func gint16(buf []byte) (uint16, []byte) {
	return uint16(buf[0]) | (uint16(buf[1]) << 8), buf[2:len(buf)]
}

func gint32(buf []byte) (uint32, []byte) {
	return uint32(buf[0]) | (uint32(buf[1]) << 8) | (uint32(buf[2]) << 16) |
		(uint32(buf[3]) << 24),
		buf[4:len(buf)]
}

func gint64(buf []byte) (uint64, []byte) {
	return uint64(buf[0]) | (uint64(buf[1]) << 8) | (uint64(buf[2]) << 16) |
		(uint64(buf[3]) << 24) | (uint64(buf[4]) << 32) | (uint64(buf[5]) << 40) |
		(uint64(buf[6]) << 48) | (uint64(buf[7]) << 56),
		buf[8:len(buf)]
}

func pint16(val uint16, buf []byte) []byte {
	buf[0] = uint8(val)
	buf[1] = uint8(val >> 8)
	return buf[2:len(buf)]
}

func pint32(val uint32, buf []byte) []byte {
	buf[0] = uint8(val)
	buf[1] = uint8(val >> 8)
	buf[2] = uint8(val >> 16)
	buf[3] = uint8(val >> 24)
	return buf[4:len(buf)]
}

func pint64(val uint64, buf []byte) []byte {
	buf[0] = uint8(val)
	buf[1] = uint8(val >> 8)
	buf[2] = uint8(val >> 16)
	buf[3] = uint8(val >> 24)
	buf[4] = uint8(val >> 32)
	buf[5] = uint8(val >> 40)
	buf[6] = uint8(val >> 48)
	buf[7] = uint8(val >> 56)
	return buf[8:len(buf)]
}
