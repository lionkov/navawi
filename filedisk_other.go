//go:build !linux

package navawi

import "os"

// FileDisk returns f as a Disk. It is a Discarder only on Linux.
func FileDisk(f *os.File) Disk {
	return f
}
