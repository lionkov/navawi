package main

import (
	"bytes"
	"errors"
	"fmt"
	"github.com/lionkov/ninep"
	"io"
	"syscall"
)

const (
	DirEntrySize = 70
	BTDirEntry   = 0x1234
	BTSuper      = 0x5678
)

type FileInfo struct {
	ninep.Dir

	Root        uint64 // id of the file
	entryOffset uint64 // offset in the parent file
	entrySize   uint64 // size of the entry
}

// Directory Entry Layout
//	0xFF
//	Fxbits[3]
//	Qid[13]
//	Mode[4]
//	Mtime[4]
//	Length[8]
//	Name[n]
//	Uid[n]
//	Gid[n]
//	Muid[n]
//	Ext[n]
//	Uidnum[4]
//	Gidnum[4]
//	Muidnum[4]
//	Root[10], seven bits a byte

var startMarker = []byte{0xFF}

var errBadEntry = errors.New("bad directory entry")
var errNoEncoding = errors.New("file attributes cannot be encoded")

// read forward starting from the specified offset until we reach the start marker
// of the next entry
func readUntilStart(dir, offset uint64, buf []byte) ([]byte, error) {
	var pos int

	for {
		if buf == nil {
			buf = make([]byte, DirEntrySize*2)
			pos = 0
		} else {
			tbuf := make([]byte, len(buf)+DirEntrySize*2)
			pos = copy(tbuf, buf)
			buf = tbuf
		}

		n, err, _ := store.Read(dir, offset+uint64(pos), buf[pos:], false)
		if err != nil {
			return nil, err
		}

		if n == 0 {
			return nil, io.EOF
		}

		buf = buf[0 : pos+n]
		if m := bytes.Index(buf[pos:], startMarker); m >= 0 {
			return buf[0 : m+4], nil
		}
	}
}

func readBackUntilStart(dir, offset uint64, buf []byte) (uint64, []byte, error) {
	for {
		size := DirEntrySize * 2
		if offset-uint64(size) < 0 {
			size = int(offset)
		}

		if buf == nil {
			buf = make([]byte, size)
		} else {
			tbuf := make([]byte, len(buf)+size)
			copy(tbuf[size:], buf)
		}

		n, err, _ := store.Read(dir, offset-uint64(size), buf[0:size], false)
		if err != nil {
			return 0, nil, err
		}

		if n != size {
			fmt.Printf("short read expected %d got %d\n", size, n)
			return 0, nil, errors.New("short read")
		}

		offset -= uint64(size)
		if m := bytes.LastIndex(buf[0:size], startMarker); m >= 0 {
			return offset + uint64(m), buf[m:], nil
		}
	}
}

// Find DirEntry at the specified offset. The offset doesn't need to point to
// the beginning of the entry, the function will find and return the offset
// of the beginning, as well as the content of the entry.
func findEntry(dir, offset uint64) (uint64, []byte, error) {
	var pos int
	var buf []byte

	// read forward until we find 0xFF
	for {
		if buf == nil {
			buf = make([]byte, DirEntrySize*2)
			pos = 0
		} else {
			tbuf := make([]byte, len(buf)+DirEntrySize*2)
			pos = copy(tbuf, buf)
			buf = tbuf
		}

		n, err, _ := store.Read(dir, offset+uint64(pos), buf[pos:], false)
		if err != nil {
			return 0, nil, err
		}

		buf = buf[0 : pos+n]
		if n == 0 {
			break
			//			return 0, nil, os.EOF
		}

		if m := bytes.IndexByte(buf[pos:], 0xFF); m >= 0 {
			buf = buf[0 : pos+m]
			break
		}
	}

	// read backward until we find 0xFF
L:
	for {
		size := DirEntrySize * 2
		if int64(offset)-int64(size) < 0 {
			size = int(offset)
		}

		if size == 0 {
			return 0, nil, errBadEntry
		}

		tbuf := make([]byte, len(buf)+size)
		copy(tbuf[size:], buf)
		buf = tbuf
		n, err, _ := store.Read(dir, offset-uint64(size), buf[0:size], false)
		if err != nil {
			return 0, nil, err
		}

		if n != size {
			fmt.Printf("short read expected %d got %d\n", size, n)
			return 0, nil, errors.New("short read")
		}

		for i := size - 1; i >= 0; i-- {
			offset--
			if buf[i] == 0xFF {
				buf = buf[i:]
				break L
			}
		}
	}

	return offset, buf, nil
}

// Encode file entry by replacing all 0xFF and 0xFE bytes with 0xFE, remembering
// the last bit for each occurance in the first four bytes of the array. First
// byte is always 0xFF
//
// The three bytes hold at most 24 occurances, and none of them may be 0xFF,
// which would read as the start of an entry. An entry that breaks either
// rule cannot be encoded: encodeEntry returns errNoEncoding, and data is
// left neither encoded nor as it was.
func encodeEntry(data []byte) error {
	bits := 0
	nbits := 0
	for i := len(data) - 1; i > 3; i-- {
		switch data[i] {
		case 0xFF:
			data[i] = 0xFE
			bits = (bits << 1) | 1
			nbits++

		case 0xFE:
			bits = bits << 1
			nbits++
		}
	}

	if nbits > 24 {
		return errNoEncoding
	}

	data[0] = 0xFF
	data[1] = uint8(bits)
	data[2] = uint8(bits >> 8)
	data[3] = uint8(bits >> 16)
	if data[1] == 0xFF || data[2] == 0xFF || data[3] == 0xFF {
		return errNoEncoding
	}

	return nil
}

// Opposite of encodeEntry
// Decode file entry by restoring the occurances of 0xFF and 0xFE, using the data
// in the first four bytes of the array. First byte should always be 0xFF
func decodeEntry(data []byte) {
	bits := uint32(data[1]) | (uint32(data[2]) << 8) | (uint32(data[3]) << 16)
	for i := 4; i < len(data); i++ {
		if data[i] == 0xFE {
			if bits&1 == 1 {
				data[i] = 0xFF
			}

			bits = bits >> 1
		}
	}
}

func entryName(data []byte) string {
	sz, _ := gint16(data[33:])
	return string(data[35 : 35+sz])
}

// Does binary search in the directory file, looking for the specified name
// If found, returns the offset of the entry as well as the content
// If not found, returns the offset where the entry with that name should be
// inserted and nil as entry content.
func bsearchEntry(dir uint64, name string) (uint64, []byte, error) {
	var b, t, n uint64
	var offset uint64
	var entry []byte

	n = 0
	b = 0
	t, err := store.Size(dir)
	if err != nil {
		return 0, nil, err
	}

	for b < t {
		n = (b + t) / 2
		offset, entry, err = findEntry(dir, n)
		if err != nil {
			return 0, nil, err
		}

		decodeEntry(entry)
		if err := checkEntry(entry); err != nil {
			return 0, nil, err
		}

		ename := entryName(entry)
		if ename == name {
			return offset, entry, nil
		} else if ename < name {
			b = offset + uint64(len(entry))
			offset = b
		} else {
			t = offset
		}
	}

	return offset, nil, nil
}

func pslice(slice, buf []byte) []byte {
	p := pint16(uint16(len(slice)), buf)
	copy(p, slice)

	return p[len(slice):]
}

func sizeFileInfo(fi *FileInfo) uint32 {
	name := []byte(fi.Name)
	uid := []byte(fi.Uid)
	gid := []byte(fi.Gid)
	muid := []byte(fi.Muid)
	ext := []byte(fi.Ext)
	sz := 4 + // marker + Fxbits
		13 + // Qid[13]
		4 + // Mode[4]
		4 + // Mtime[4]
		8 + // Length[8]
		2 + len(name) + // Name[n]
		2 + len(uid) + // Uid[n]
		2 + len(gid) + // Gid[n]
		2 + len(muid) + // Muid[n]
		2 + len(ext) + // Ext[n]
		4 + // Uidnum[4]
		4 + // Gidnum[4]
		4 + // Muidnum[4]
		idLen // Root[10]

	return uint32(sz)
}

// encodeFileInfo returns fi encoded as a directory entry, in buf if it is
// not nil, or errNoEncoding if fi's bytes defeat the encoding.
func encodeFileInfo(fi *FileInfo, buf []byte) ([]byte, error) {
	sz := sizeFileInfo(fi)
	name := []byte(fi.Name)
	uid := []byte(fi.Uid)
	gid := []byte(fi.Gid)
	muid := []byte(fi.Muid)
	ext := []byte(fi.Ext)

	if buf == nil {
		buf = make([]byte, sz)
	}

	p := pint8(fi.Qid.Type, buf[4:])
	p = pint32(fi.Version, p)
	p = pint64(fi.Path, p)
	p = pint32(fi.Mode, p)
	p = pint32(fi.Mtime, p)
	p = pint64(fi.Length, p)
	p = pslice(name, p)
	p = pslice(uid, p)
	p = pslice(gid, p)
	p = pslice(muid, p)
	p = pslice(ext, p)
	p = pint32(fi.Uidnum, p)
	p = pint32(fi.Gidnum, p)
	p = pint32(fi.Muidnum, p)
	encodeID(fi.Root, p)

	buf = buf[0:sz]
	if err := encodeEntry(buf); err != nil {
		return nil, err
	}

	return buf, nil
}

func gstr(buf []byte) (string, []byte) {
	n, p := gint16(buf)
	return string(p[0:n]), p[n:]
}

func decodeFileInfo(entry []byte, fi *FileInfo) []byte {
	var p []byte

	fi.Qid.Type, p = gint8(entry[4:])
	fi.Version, p = gint32(p)
	fi.Path, p = gint64(p)
	fi.Mode, p = gint32(p)
	fi.Mtime, p = gint32(p)
	fi.Length, p = gint64(p)
	fi.Name, p = gstr(p)
	fi.Uid, p = gstr(p)
	fi.Gid, p = gstr(p)
	fi.Muid, p = gstr(p)
	fi.Ext, p = gstr(p)
	fi.Uidnum, p = gint32(p)
	fi.Gidnum, p = gint32(p)
	fi.Muidnum, p = gint32(p)
	fi.Root = decodeID(p)
	p = p[idLen:]

	return p
}

func FindEntry(dir uint64, name string) (fi *FileInfo, err error) {
	offset, entry, err := bsearchEntry(dir, name)
	if err != nil {
		return nil, err
	}

	if entry == nil {
		return nil, syscall.ENOENT
	}

	fi = new(FileInfo)
	decodeFileInfo(entry, fi)
	fi.entryOffset = offset
	fi.entrySize = uint64(len(entry))

	return fi, nil
}

// checkEntry returns errBadEntry unless the decoded entry is exactly as
// long as its fields say, so that decoding it stays within it.
func checkEntry(entry []byte) error {
	n := 33 // marker and bits, Qid, Mode, Mtime, Length
	for i := 0; i < 5; i++ { // Name, Uid, Gid, Muid, Ext
		if len(entry) < n+2 {
			return errBadEntry
		}

		sz, _ := gint16(entry[n:])
		n += 2 + int(sz)
	}

	if len(entry) != n+12+idLen { // Uidnum, Gidnum, Muidnum, Root
		return errBadEntry
	}

	return nil
}

// readDir returns the entries of the directory file dir, in order.
func readDir(dir uint64) ([]FileInfo, error) {
	size, err := store.Size(dir)
	if err != nil {
		return nil, err
	}

	buf := make([]byte, size)
	n, err, _ := store.Read(dir, 0, buf, true)
	if err != nil {
		return nil, err
	}

	if uint64(n) != size {
		return nil, errors.New("short read")
	}

	var fis []FileInfo
	for len(buf) > 0 {
		n := bytes.IndexByte(buf[1:], 0xFF) + 1
		if n == 0 {
			n = len(buf)
		}

		entry := buf[0:n]
		decodeEntry(entry)
		if err := checkEntry(entry); err != nil {
			return nil, err
		}

		var fi FileInfo
		decodeFileInfo(entry, &fi)
		fis = append(fis, fi)
		buf = buf[n:]
	}

	return fis, nil
}

// The root ID at the end of an entry takes idLen bytes of seven bits each,
// low bits first. None of its bytes is 0xFE or 0xFF, so the encoding of
// an entry leaves it alone, and the store can rewrite it in place, as it
// does when it commits the entry.
const idLen = 10

func encodeID(id uint64, buf []byte) {
	for i := 0; i < idLen; i++ {
		buf[i] = byte(id & 0x7f)
		id >>= 7
	}
}

func decodeID(buf []byte) uint64 {
	var id uint64
	for i := idLen - 1; i >= 0; i-- {
		id = id<<7 | uint64(buf[i]&0x7f)
	}

	return id
}

type btDirEntry int

var btdirentry btDirEntry

func (btDirEntry) Id() uint16 {
	return BTDirEntry
}

// Refs returns the offsets of the root IDs in data, which holds whole
// entries: an ID ends each entry.
func (btDirEntry) Refs(data []byte) []int {
	var offs []int

	for start := 0; start < len(data); {
		end := len(data)
		if n := bytes.IndexByte(data[start+1:], 0xFF); n >= 0 {
			end = start + 1 + n
		}

		offs = append(offs, end-idLen)
		start = end
	}

	return offs
}

func (btDirEntry) IDLen() int                     { return idLen }
func (btDirEntry) EncodeID(id uint64, buf []byte) { encodeID(id, buf) }
func (btDirEntry) DecodeID(buf []byte) uint64     { return decodeID(buf) }

func gint8(buf []byte) (uint8, []byte) { return buf[0], buf[1:len(buf)] }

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

func pint8(val uint8, buf []byte) []byte {
	buf[0] = val
	return buf[1:len(buf)]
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
