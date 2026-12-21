package navawi

import (
	"os"
	"syscall"
)

// From <linux/falloc.h>, which package syscall does not have.
const (
	fallocKeepSize  = 0x1
	fallocPunchHole = 0x2
)

// fileDisk is a regular file as a Disk that discards: the file system
// gives up the blocks of a discarded range, and the file has a hole there.
type fileDisk struct {
	*os.File
	unit int64 // the file system's block size
}

// FileDisk returns f as a Disk. If f is a regular file of a file system
// that makes holes, the disk is a Discarder, on Linux. A block device is
// not one yet.
func FileDisk(f *os.File) Disk {
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		return f
	}

	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || st.Blksize <= 0 {
		return f
	}

	// Asked for a hole past the end of the file, a file system that
	// makes holes does nothing, and one that makes none says so. If the
	// request fails for another reason, the first discard reports it.
	d := &fileDisk{f, int64(st.Blksize)}
	end := (fi.Size() + d.unit - 1) / d.unit * d.unit
	if d.punch(end, d.unit) == syscall.EOPNOTSUPP {
		return f
	}

	return d
}

// Discard punches a hole in the file where the range covers whole blocks
// of the file system. The rest of the range stays as it is: a hole in
// part of a block would be a write of zeros.
func (d *fileDisk) Discard(off, n int64) error {
	start := (off + d.unit - 1) / d.unit * d.unit
	end := (off + n) / d.unit * d.unit
	if start >= end {
		return nil
	}

	return d.punch(start, end-start)
}

// punch asks the file system for a hole of n bytes at off.
func (d *fileDisk) punch(off, n int64) error {
	for {
		err := syscall.Fallocate(int(d.Fd()), fallocKeepSize|fallocPunchHole, off, n)
		if err != syscall.EINTR {
			return err
		}
	}
}
