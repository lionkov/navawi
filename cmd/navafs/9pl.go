package main

import (
	"fmt"
	"syscall"
	"time"

	"github.com/lionkov/ninep"
	"github.com/lionkov/ninep/srv"
)

// The 9P2000.L operations. srv has checked the fids and names of each
// request before it reaches them.
//
// navafs keeps what a 9P2000.u stat holds and nothing more: one time, the
// mtime, which stands for the atime and the ctime as well; no sticky bit;
// no extended attributes. It refuses hard links.

const (
	v9fsMagic = 0x01021997 // the type Linux gives a 9P file system
	blockSize = 4096       // the block size files and the file system report: nominal
	unknownID = 65534      // the owner or group Linux shows for one it cannot map
)

var errNoXattrs error = &ninep.Error{Err: "extended attributes not supported", Errornum: ninep.EOPNOTSUPP}
var errNotSymlink error = &ninep.Error{Err: "not a symbolic link", Errornum: ninep.EINVAL}

// Statfs reports the sizes that the store gives, in blocks of blockSize
// bytes: the free space, and under "available" the part of it that new
// and longer files may take. navafs has no limit on the number of files
// and reports none.
//
// Where little room is left, the store first looks for the space of
// files that were removed: a commit, and a pass of the collector. A
// full disk would otherwise report itself full after its files were
// removed, until a write came to need the room.
func (*Fs) Statfs(req *srv.Req) {
	if err := store.Reclaim(); err != nil {
		req.RespondError(storeErr(err))
		return
	}

	sp, err := store.Space()
	if err != nil {
		req.RespondError(storeErr(err))
		return
	}

	req.RespondRstatfs(&ninep.Statfs{
		Type:    v9fsMagic,
		Bsize:   blockSize,
		Blocks:  sp.Total / blockSize,
		Bfree:   sp.Free / blockSize,
		Bavail:  sp.Avail / blockSize,
		Namelen: 255,
	})
}

func (*Fs) Lopen(req *srv.Req) {
	f := fileOf(req.Fid)
	if req.Tc.Flags&ninep.LOTRUNC != 0 && !f.isDir() {
		if err := f.setSize(0); err != nil {
			req.RespondError(err)
			return
		}
	}

	req.RespondRlopen(qidOf(f), 0)
}

// makeFile creates the file name, owned by the fid's user and in the group
// gid, in the directory of the request's fid.
func makeFile(req *srv.Req, name string, mode uint32, ext string, gid uint32) (*File, ninep.Qid, error) {
	dir := fileOf(req.Fid)
	user := req.Fid.User
	o := owner{uidnum: uint32(user.Id()), gidnum: gid}
	treeLock.Lock()
	defer treeLock.Unlock()
	f, err := dir.create(name, mode, ext, o)
	if err != nil {
		return nil, ninep.Qid{}, err
	}

	return f, f.Qid, nil
}

func (*Fs) Lcreate(req *srv.Req) {
	tc := req.Tc
	f, qid, err := makeFile(req, tc.Name, ninep.DirMode(tc.Perm&07777), "", tc.Ngid)
	if err != nil {
		req.RespondError(err)
		return
	}

	req.Fid.Aux.(*Fid).setFile(f)
	req.RespondRlcreate(&qid, 0)
}

func (*Fs) Mkdir(req *srv.Req) {
	tc := req.Tc
	_, qid, err := makeFile(req, tc.Name, ninep.DMDIR|ninep.DirMode(tc.Perm&07777), "", tc.Ngid)
	if err != nil {
		req.RespondError(err)
		return
	}

	req.RespondRmkdir(&qid)
}

// Symlink keeps the target in the extension, as 9P2000.u does.
func (*Fs) Symlink(req *srv.Req) {
	tc := req.Tc
	_, qid, err := makeFile(req, tc.Name, ninep.DMSYMLINK|0777, tc.Target, tc.Ngid)
	if err != nil {
		req.RespondError(err)
		return
	}

	req.RespondRsymlink(&qid)
}

// Mknod keeps a device's number in the extension, as 9P2000.u does.
func (*Fs) Mknod(req *srv.Req) {
	tc := req.Tc
	ext := ""
	switch tc.Perm & ninep.SIFMT {
	case ninep.SIFCHR:
		ext = fmt.Sprintf("c %d %d", tc.Major, tc.Minor)
	case ninep.SIFBLK:
		ext = fmt.Sprintf("b %d %d", tc.Major, tc.Minor)
	case ninep.SIFDIR, ninep.SIFLNK:
		req.RespondError(syscall.EINVAL)
		return
	}

	_, qid, err := makeFile(req, tc.Name, ninep.DirMode(tc.Perm), ext, tc.Ngid)
	if err != nil {
		req.RespondError(err)
		return
	}

	req.RespondRmknod(&qid)
}

func (*Fs) Rename(req *srv.Req) {
	f := fileOf(req.Fid)
	dir := fileOf(req.Dfid)
	treeLock.Lock()
	err := f.rename(dir, req.Tc.Name, true)
	treeLock.Unlock()
	if err != nil {
		req.RespondError(err)
		return
	}

	req.RespondRrename()
}

func (*Fs) Renameat(req *srv.Req) {
	tc := req.Tc
	olddir := fileOf(req.Fid)
	newdir := fileOf(req.Dfid)
	treeLock.Lock()
	f, err := olddir.lookup(tc.Oldname)
	if err == nil {
		err = f.rename(newdir, tc.Name, true)
	}
	treeLock.Unlock()
	if err != nil {
		req.RespondError(err)
		return
	}

	req.RespondRrenameat()
}

func (*Fs) Unlinkat(req *srv.Req) {
	tc := req.Tc
	dir := fileOf(req.Fid)
	treeLock.Lock()
	f, err := dir.lookup(tc.Name)
	if err == nil {
		rmdir := tc.Flags&ninep.ATREMOVEDIR != 0
		switch {
		case rmdir && !f.isDir():
			err = syscall.ENOTDIR
		case !rmdir && f.isDir():
			err = syscall.EISDIR
		default:
			err = f.remove()
		}
	}
	treeLock.Unlock()
	if err != nil {
		req.RespondError(err)
		return
	}

	req.RespondRunlinkat()
}

// Link refuses: an entry holds its file's root, which one entry alone can
// keep up to date.
func (*Fs) Link(req *srv.Req) { req.RespondError(srv.Eperm) }

func (*Fs) Readlink(req *srv.Req) {
	f := fileOf(req.Fid)
	treeLock.RLock()
	mode, target := f.Mode, f.Ext
	treeLock.RUnlock()
	if mode&ninep.DMSYMLINK == 0 {
		req.RespondError(errNotSymlink)
		return
	}

	req.RespondRreadlink(target)
}

// Getattr gives the basic attributes, whichever the request asks for.
func (*Fs) Getattr(req *srv.Req) {
	f := fileOf(req.Fid)
	treeLock.RLock()
	a := attr(&f.Dir)
	treeLock.RUnlock()
	req.RespondRgetattr(a)
}

// attr returns the attributes of a file whose stat is d as Rgetattr
// carries them. An owner or group that has no number is unknownID.
func attr(d *ninep.Dir) *ninep.Attr {
	t := ninep.Timespec{Sec: uint64(d.Mtime)}
	a := &ninep.Attr{
		Valid:   ninep.GABASIC,
		Qid:     d.Qid,
		Mode:    ninep.LinuxMode(d.Mode, d.Ext),
		Uid:     d.Uidnum,
		Gid:     d.Gidnum,
		Nlink:   1,
		Size:    d.Length,
		Blksize: blockSize,
		Blocks:  (d.Length + 511) / 512,
		Atime:   t,
		Mtime:   t,
		Ctime:   t,
	}

	if a.Uid == ninep.NOUID {
		a.Uid = unknownID
	}

	if a.Gid == ninep.NOUID {
		a.Gid = unknownID
	}

	if d.Mode&ninep.DMDEVICE != 0 {
		var c rune
		var major, minor uint32
		if n, _ := fmt.Sscanf(d.Ext, "%c %d %d", &c, &major, &minor); n == 3 {
			a.Rdev = ninep.LinuxDev(major, minor)
		}
	}

	return a
}

// Setattr changes the size, mode, owner, group and mtime. A change of the
// atime or the ctime alone, which navafs does not keep, succeeds and
// changes nothing.
func (*Fs) Setattr(req *srv.Req) {
	f := fileOf(req.Fid)
	sa := &req.Tc.SetAttr
	if sa.Valid&ninep.SASIZE != 0 {
		if err := f.setSize(sa.Size); err != nil {
			req.RespondError(err)
			return
		}
	}

	const changes = ninep.SAMODE | ninep.SAUID | ninep.SAGID | ninep.SAMTIME
	if sa.Valid&changes == 0 {
		req.RespondRsetattr()
		return
	}

	treeLock.Lock()
	fi := f.FileInfo
	if sa.Valid&ninep.SAMODE != 0 {
		fi.Mode = fi.Mode&^permBits | ninep.DirMode(sa.Mode&07777)&permBits
	}

	if sa.Valid&ninep.SAUID != 0 {
		fi.Uidnum = sa.Uid
	}

	if sa.Valid&ninep.SAGID != 0 {
		fi.Gidnum = sa.Gid
	}

	if sa.Valid&ninep.SAMTIME != 0 {
		if sa.Valid&ninep.SAMTIMESET != 0 {
			fi.Mtime = uint32(sa.Mtime.Sec)
		} else {
			fi.Mtime = uint32(time.Now().Unix())
		}
	}

	err := f.setInfo(&fi)
	treeLock.Unlock()
	if err != nil {
		req.RespondError(err)
		return
	}

	req.RespondRsetattr()
}

func (*Fs) Fsync(req *srv.Req) {
	if err := syncFs(); err != nil {
		req.RespondError(err)
		return
	}

	req.RespondRfsync()
}

// Readdir serves the entries of the listing that the Treaddir at offset
// 0, or the fid's first, made: ".", "..", and the directory's files, each
// with its index plus one as the offset at which the listing resumes
// after it.
func (*Fs) Readdir(req *srv.Req) {
	fid := req.Fid.Aux.(*Fid)
	f := fid.File()
	tc := req.Tc

	fid.Lock()
	var err error
	if tc.Offset == 0 || fid.dirents == nil {
		fid.dirents, err = dirents(f)
	}

	n := 0
	if err == nil {
		err = ninep.InitRreaddir(req.Rc, tc.Count)
	}
	for i := tc.Offset; err == nil && i < uint64(len(fid.dirents)); i++ {
		m, perr := ninep.PackDirent(req.Rc.Data[n:], &fid.dirents[i])
		if perr != nil {
			continue // a name no message can carry
		}

		if m == 0 {
			if n == 0 {
				err = errSmallRead
			}
			break
		}

		n += m
	}
	fid.Unlock()

	if err != nil {
		req.RespondError(err)
		return
	}

	ninep.SetRreaddirCount(req.Rc, uint32(n))
	req.Respond()
}

// dirents lists the directory dir for Treaddir.
func dirents(dir *File) ([]ninep.Dirent, error) {
	treeLock.RLock()
	defer treeLock.RUnlock()

	fis, err := readDir(dir.Root)
	if err != nil {
		return nil, err
	}

	parent := dir.dir
	if parent == nil {
		parent = dir
	}

	ents := make([]ninep.Dirent, 0, len(fis)+2)
	ents = append(ents, dirent(".", &dir.Dir, 1), dirent("..", &parent.Dir, 2))
	for i := range fis {
		ents = append(ents, dirent(fis[i].Name, &fis[i].Dir, uint64(len(ents)+1)))
	}

	return ents, nil
}

func dirent(name string, d *ninep.Dir, offset uint64) ninep.Dirent {
	return ninep.Dirent{
		Qid:    d.Qid,
		Offset: offset,
		Type:   ninep.DirentType(ninep.LinuxMode(d.Mode, d.Ext)),
		Name:   name,
	}
}

func (*Fs) Xattrwalk(req *srv.Req)   { req.RespondError(errNoXattrs) }
func (*Fs) Xattrcreate(req *srv.Req) { req.RespondError(errNoXattrs) }

// Xattrcommit is never called: Xattrcreate refuses every attribute.
func (*Fs) Xattrcommit(req *srv.Req) { req.RespondError(errNoXattrs) }
