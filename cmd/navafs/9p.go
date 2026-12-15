package main

import (
	"github.com/lionkov/ninep"
	"github.com/lionkov/ninep/srv"
	"log"
	"strings"
	"sync"
	"syscall"
)

type Fs struct {
	srv.Srv
	user  ninep.User
	group ninep.Group
}

// A Fid is navafs's state of a srv.Fid.
type Fid struct {
	sync.Mutex
	file *File

	// The listing that the reads of an open directory serve, made by
	// the read at offset 0: stats for Tread, entries for Treaddir.
	stats   []byte
	statpos uint64 // the offset at which the next Tread continues
	dirents []ninep.Dirent
}

var errSmallRead error = &ninep.Error{Err: "too small read size for dir entry", Errornum: ninep.EINVAL}

func fileOf(sfid *srv.Fid) *File {
	return sfid.Aux.(*Fid).File()
}

func (fid *Fid) File() *File {
	fid.Lock()
	defer fid.Unlock()
	return fid.file
}

// setFile makes the fid stand for f, and drops its reference to the file
// it stood for.
func (fid *Fid) setFile(f *File) {
	f.Ref()
	fid.Lock()
	old := fid.file
	fid.file = f
	fid.stats, fid.dirents = nil, nil
	fid.Unlock()
	if old != nil {
		old.Unref()
	}
}

func qidOf(f *File) *ninep.Qid {
	treeLock.RLock()
	qid := f.Qid
	treeLock.RUnlock()
	return &qid
}

// ReqProcess and ReqRespond are ninep's hooks around a request: the first
// runs the request, the second finishes one that has its answer, before
// the answer is sent. They do what ninep does without them, and count the
// requests for the statistics.
func (*Fs) ReqProcess(req *srv.Req) {
	counters.requests.Add(1)
	counters.tbytes.Add(uint64(req.Tc.Size))
	req.Process()
}

func (*Fs) ReqRespond(req *srv.Req) {
	counters.answered.Add(1)
	counters.rbytes.Add(uint64(req.Rc.Size))
	req.PostProcess()
}

func (*Fs) ConnOpened(conn *srv.Conn) {
	if conn.Srv.Debuglevel > 0 {
		log.Println("connected")
	}
}

func (*Fs) ConnClosed(conn *srv.Conn) {
	if conn.Srv.Debuglevel > 0 {
		log.Println("disconnected")
	}

	dropLocks(conn)
}

func (*Fs) FidDestroy(sfid *srv.Fid) {
	fid, ok := sfid.Aux.(*Fid)
	if !ok {
		return
	}

	if f := fid.File(); f != nil {
		f.Unref()
	}
}

func (*Fs) Attach(req *srv.Req) {
	if req.Afid != nil {
		req.RespondError(srv.Enoauth)
		return
	}

	fid := new(Fid)
	fid.setFile(super.root)
	req.Fid.Aux = fid
	req.RespondRattach(qidOf(super.root))
}

func (*Fs) Flush(req *srv.Req) {}

func (*Fs) Walk(req *srv.Req) {
	var err error

	tc := req.Tc
	f := fileOf(req.Fid)
	wqids := make([]ninep.Qid, 0, len(tc.Wname))
	treeLock.RLock()
	for _, name := range tc.Wname {
		if f, err = f.lookup(name); err != nil {
			break
		}

		wqids = append(wqids, f.Qid)
	}
	treeLock.RUnlock()

	if len(tc.Wname) > 0 && len(wqids) == 0 {
		req.RespondError(err)
		return
	}

	// A walk that stops short leaves newfid as it was.
	if len(wqids) == len(tc.Wname) {
		nfid, _ := req.Newfid.Aux.(*Fid)
		if nfid == nil {
			nfid = new(Fid)
			req.Newfid.Aux = nfid
		}

		nfid.setFile(f)
	}

	req.RespondRwalk(wqids)
}

func (*Fs) Open(req *srv.Req) {
	f := fileOf(req.Fid)
	if req.Tc.Mode&ninep.OTRUNC != 0 && !f.isDir() {
		if err := f.setSize(0); err != nil {
			req.RespondError(err)
			return
		}
	}

	req.RespondRopen(qidOf(f), 0)
}

// Create makes a file owned by the fid's user, in the group of its
// directory, as in Plan 9.
func (*Fs) Create(req *srv.Req) {
	tc := req.Tc
	fid := req.Fid.Aux.(*Fid)
	dir := fid.File()
	user := req.Fid.User

	treeLock.Lock()
	o := owner{uidnum: uint32(user.Id()), gidnum: dir.Gidnum}
	f, err := dir.create(tc.Name, tc.Perm, tc.Ext, o)
	var qid ninep.Qid
	if err == nil {
		qid = f.Qid
	}
	treeLock.Unlock()

	if err != nil {
		req.RespondError(err)
		return
	}

	fid.setFile(f)
	req.RespondRcreate(&qid, 0)
}

func (*Fs) Read(req *srv.Req) {
	var count int
	var err error

	fid := req.Fid.Aux.(*Fid)
	f := fid.File()
	tc := req.Tc
	rc := req.Rc
	err = ninep.InitRread(rc, tc.Count)
	if err != nil {
		req.RespondError(err)
		return
	}

	if f.isDir() {
		count, err = fid.readStats(f, tc.Offset, rc.Data, req.Conn.Dotu, req.Conn.Srv.Upool)
	} else {
		count, err = f.Read(tc.Offset, rc.Data)
	}

	if err != nil {
		req.RespondError(err)
		return
	}

	ninep.SetRreadCount(rc, uint32(count))
	req.Respond()
}

// readStats serves a Tread of the directory f at offset into buf: the
// stats of as many whole entries as fit, from the listing that the read
// at offset 0 made. A read must continue where the last one ended.
func (fid *Fid) readStats(f *File, offset uint64, buf []byte, dotu bool, upool ninep.Users) (int, error) {
	fid.Lock()
	defer fid.Unlock()

	if offset == 0 {
		fis, err := listDir(f)
		if err != nil {
			return 0, err
		}

		fid.stats = nil
		for i := range fis {
			d := statOf(&fis[i].Dir, upool)
			fid.stats = append(fid.stats, ninep.PackDir(&d, dotu)...)
		}
		fid.statpos = 0
	} else if offset != fid.statpos || fid.stats == nil {
		return 0, srv.Ebadoffset
	}

	n := 0
	for p := fid.stats[fid.statpos:]; len(p) > 0; {
		sz, _ := gint16(p)
		m := int(sz) + 2
		if n+m > len(buf) {
			if n == 0 {
				return 0, errSmallRead
			}
			break
		}

		copy(buf[n:], p[0:m])
		n += m
		p = p[m:]
	}

	fid.statpos += uint64(n)
	return n, nil
}

// statOf returns the stat of a file as 9P2000 carries it, given the file's
// stat as navafs keeps it. navafs keeps the owner and the group by number:
// their names come from upool, and are empty for a number it does not
// know. navafs keeps neither the time of the last access, which is given
// as that of the last change, nor the last user to change the file, who
// is given as the owner.
func statOf(fd *ninep.Dir, upool ninep.Users) ninep.Dir {
	d := *fd
	d.Atime = d.Mtime
	if u := upool.Uid2User(int(d.Uidnum)); u != nil {
		d.Uid = u.Name()
	}

	if g := upool.Gid2Group(int(d.Gidnum)); g != nil {
		d.Gid = g.Name()
	}

	d.Muid, d.Muidnum = d.Uid, d.Uidnum
	return d
}

// listDir returns the entries of the directory dir.
func listDir(dir *File) ([]FileInfo, error) {
	treeLock.RLock()
	defer treeLock.RUnlock()
	return readDir(dir.Root)
}

func (*Fs) Write(req *srv.Req) {
	f := fileOf(req.Fid)
	appending := req.Fid.Omode&ninep.OAPPEND != 0 || f.Qid.Type&ninep.QTAPPEND != 0
	n, err := f.Write(req.Tc.Offset, req.Tc.Data, appending)
	if err != nil {
		req.RespondError(err)
		return
	}

	req.RespondRwrite(uint32(n))
}

func (*Fs) Clunk(req *srv.Req) { req.RespondRclunk() }

func (*Fs) Remove(req *srv.Req) {
	f := fileOf(req.Fid)
	treeLock.Lock()
	err := f.remove()
	treeLock.Unlock()
	if err != nil {
		req.RespondError(err)
		return
	}

	req.RespondRremove()
}

func (*Fs) Stat(req *srv.Req) {
	f := fileOf(req.Fid)
	treeLock.RLock()
	d := statOf(&f.Dir, req.Conn.Srv.Upool)
	treeLock.RUnlock()

	req.RespondRstat(&d)
}

// The bits of a file's mode that a Twstat or Tsetattr may change. The
// others say what the file is.
const permBits = 0777 | ninep.DMSETUID | ninep.DMSETGID

// Wstat makes the changes that the Twstat's stat asks for. It checks what
// it can before it changes anything. A stat that asks for no change asks
// for the file to be made durable, as in Plan 9.
func (*Fs) Wstat(req *srv.Req) {
	f := fileOf(req.Fid)
	d := &req.Tc.Dir
	dotu := req.Conn.Dotu
	if wstatSync(d, dotu) {
		if err := syncFs(); err != nil {
			req.RespondError(err)
			return
		}

		req.RespondRwstat()
		return
	}

	if d.ChangeName() && !validName(d.Name) {
		req.RespondError(srv.Ebadname)
		return
	}

	if d.ChangeMode() && (d.Mode&ninep.DMDIR != 0) != f.isDir() {
		req.RespondError(srv.Edirchange)
		return
	}

	// The owner and group go by number, if the stat gives one, and
	// otherwise by name.
	upool := req.Conn.Srv.Upool
	var uidnum, gidnum uint32
	chown, chgrp := false, false
	if dotu && d.Uidnum != ninep.NOUID {
		uidnum, chown = d.Uidnum, true
	} else if d.Uid != "" {
		u := upool.Uname2User(d.Uid)
		if u == nil {
			req.RespondError(srv.Enouser)
			return
		}
		uidnum, chown = uint32(u.Id()), true
	}

	if dotu && d.Gidnum != ninep.NOUID {
		gidnum, chgrp = d.Gidnum, true
	} else if d.Gid != "" {
		g := upool.Gname2Group(d.Gid)
		if g == nil {
			req.RespondError(srv.Enouser)
			return
		}
		gidnum, chgrp = uint32(g.Id()), true
	}

	rename := false
	if d.ChangeName() {
		treeLock.RLock()
		var err error
		switch {
		case f.dir == nil:
			err = srv.Eperm
		case d.Name != f.Name:
			rename = true
			if _, lerr := f.dir.lookup(d.Name); lerr == nil {
				err = syscall.EEXIST
			}
		}
		treeLock.RUnlock()
		if err != nil {
			req.RespondError(err)
			return
		}
	}

	if d.ChangeLength() {
		if err := f.setSize(d.Length); err != nil {
			req.RespondError(err)
			return
		}
	}

	treeLock.Lock()
	var err error
	if d.ChangeMode() || d.ChangeMtime() || chown || chgrp {
		fi := f.FileInfo
		if d.ChangeMode() {
			fi.Mode = fi.Mode&^permBits | d.Mode&permBits
		}
		if d.ChangeMtime() {
			fi.Mtime = d.Mtime
		}
		if chown {
			fi.Uidnum = uidnum
		}
		if chgrp {
			fi.Gidnum = gidnum
		}
		err = f.setInfo(&fi)
	}
	if err == nil && rename {
		err = f.rename(f.dir, d.Name, false)
	}
	treeLock.Unlock()

	if err != nil {
		req.RespondError(err)
		return
	}

	req.RespondRwstat()
}

// wstatSync reports whether the stat of a Twstat asks for no change.
func wstatSync(d *ninep.Dir, dotu bool) bool {
	none := !d.ChangeMode() && !d.ChangeMtime() && !d.ChangeLength() && !d.ChangeName() &&
		d.Atime == ^uint32(0) && d.Uid == "" && d.Gid == "" && d.Muid == ""
	if dotu {
		none = none && d.Uidnum == ninep.NOUID && d.Gidnum == ninep.NOUID && d.Muidnum == ninep.NOUID
	}

	return none
}

// validName reports whether name can name a file in a directory.
func validName(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, "/\x00")
}
