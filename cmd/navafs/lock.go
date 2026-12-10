package main

import (
	"math"
	"sync"

	"github.com/lionkov/ninep"
	"github.com/lionkov/ninep/srv"
)

// POSIX record locks, as fcntl(2) takes them for a process. An owner's
// locks conflict with every other owner's, on any connection, but not
// with its own; a lock or an unlock replaces whatever the owner held in
// its range. The locks live in memory: a restart, or the close of the
// owner's connection, releases them.
//
// The server never waits for a lock, whatever LFBLOCK says: it answers
// LSBLOCKED, and a client that would wait asks again.

// A lockOwner holds locks: a process of a client, which a Tlock names by
// its id and the client's name, on one connection.
type lockOwner struct {
	conn   *srv.Conn
	client string
	proc   uint32
}

// A record is a range of a file that an owner has locked.
type record struct {
	owner      lockOwner
	typ        uint8  // ninep.LTRDLCK or ninep.LTWRLCK
	start, end uint64 // [start, end); end is math.MaxUint64 for a lock to the end of the file, however far it grows
}

// lockMu guards the records of every File, and locked, the Files that
// hold records.
var lockMu sync.Mutex
var locked = make(map[*File]bool)

// lockRange returns the range that lk covers.
func lockRange(lk *ninep.Lock) (uint64, uint64) {
	end := lk.Start + lk.Length
	if lk.Length == 0 || end < lk.Start {
		end = math.MaxUint64
	}

	return lk.Start, end
}

// conflict returns the first record of f that keeps o from locking
// [start, end) with typ, or nil if none does. The caller holds lockMu.
func (f *File) conflict(o lockOwner, typ uint8, start, end uint64) *record {
	for i := range f.records {
		r := &f.records[i]
		if r.owner != o && r.start < end && start < r.end && (typ == ninep.LTWRLCK || r.typ == ninep.LTWRLCK) {
			return r
		}
	}

	return nil
}

// setLock gives o the lock typ over [start, end), or releases o's locks
// there if typ is ninep.LTUNLCK. The caller holds lockMu.
func (f *File) setLock(o lockOwner, typ uint8, start, end uint64) {
	var recs []record
	for _, r := range f.records {
		if r.owner != o || r.end <= start || end <= r.start {
			recs = append(recs, r)
			continue
		}

		if r.start < start {
			left := r
			left.end = start
			recs = append(recs, left)
		}

		if end < r.end {
			right := r
			right.start = end
			recs = append(recs, right)
		}
	}

	if typ != ninep.LTUNLCK {
		recs = append(recs, record{owner: o, typ: typ, start: start, end: end})
	}

	f.records = recs
	if len(recs) > 0 {
		locked[f] = true
	} else {
		delete(locked, f)
	}
}

func (*Fs) Lock(req *srv.Req) {
	f := fileOf(req.Fid)
	lk := &req.Tc.Lock
	o := lockOwner{conn: req.Conn, client: lk.ClientID, proc: lk.ProcID}
	start, end := lockRange(lk)

	status := uint8(ninep.LSSUCCESS)
	lockMu.Lock()
	if lk.Type != ninep.LTUNLCK && f.conflict(o, lk.Type, start, end) != nil {
		status = ninep.LSBLOCKED
	} else {
		f.setLock(o, lk.Type, start, end)
	}
	lockMu.Unlock()
	req.RespondRlock(status)
}

// Getlock answers with a lock that would keep the owner from taking the
// one asked for, or with the request and the type LTUNLCK if none would.
func (*Fs) Getlock(req *srv.Req) {
	f := fileOf(req.Fid)
	lk := req.Tc.Lock
	o := lockOwner{conn: req.Conn, client: lk.ClientID, proc: lk.ProcID}
	start, end := lockRange(&lk)

	lockMu.Lock()
	if r := f.conflict(o, lk.Type, start, end); r != nil {
		lk.Type = r.typ
		lk.Start = r.start
		lk.Length = 0
		if r.end != math.MaxUint64 {
			lk.Length = r.end - r.start
		}
		lk.ProcID = r.owner.proc
		lk.ClientID = r.owner.client
	} else {
		lk.Type = ninep.LTUNLCK
	}
	lockMu.Unlock()
	req.RespondRgetlock(&lk)
}

// dropLocks releases the locks of every owner on conn.
func dropLocks(conn *srv.Conn) {
	lockMu.Lock()
	defer lockMu.Unlock()
	for f := range locked {
		var recs []record
		for _, r := range f.records {
			if r.owner.conn != conn {
				recs = append(recs, r)
			}
		}

		f.records = recs
		if len(recs) == 0 {
			delete(locked, f)
		}
	}
}
