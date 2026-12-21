package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/lionkov/navawi"
	"github.com/lionkov/ninep"
	"github.com/lionkov/ninep/clnt"
)

// A testFs serves a fresh navawi disk, in a temporary directory, to the
// clients a test mounts.
//
// A client must clunk every fid it walks before the test restarts the
// server or ends: srv releases the fids of a closed connection with
// nothing to wait on, and that would race with the next server.
type testFs struct {
	t       *testing.T
	path    string
	disk    *crashDisk
	version string // the dialect that mount asks for
	conf    navawi.Config
	clients []*clnt.Clnt
}

// A crashDisk is a disk file whose writes, once it has crashed, are lost.
type crashDisk struct {
	*os.File
	crashed atomic.Bool
}

func (d *crashDisk) WriteAt(p []byte, off int64) (int, error) {
	if d.crashed.Load() {
		return len(p), nil
	}
	return d.File.WriteAt(p, off)
}

func (d *crashDisk) Sync() error {
	if d.crashed.Load() {
		return nil
	}
	return d.File.Sync()
}

const testDiskSize = 64 << 20

// The store commits only when a test syncs it or closes it.
var testConfig = func() navawi.Config {
	conf := navawi.DefaultConfig
	conf.Committime = 24 * time.Hour
	return conf
}()

var dialects = []string{"9P2000.u", "9P2000.L"}

func newTestFs(t *testing.T, version string) *testFs {
	t.Helper()
	return newTestFsConf(t, version, testConfig)
}

// newTestFsConf is newTestFs with the store opened as conf says.
func newTestFsConf(t *testing.T, version string, conf navawi.Config) *testFs {
	t.Helper()
	tf := &testFs{t: t, path: filepath.Join(t.TempDir(), "disk"), version: version, conf: conf}
	f, err := os.Create(tf.path)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(testDiskSize); err != nil {
		t.Fatal(err)
	}
	if err := navawi.FormatDisk(f, testDiskSize, navawi.DefaultConfig.Segmentsz); err != nil {
		t.Fatal(err)
	}
	f.Close()

	tf.start()
	t.Cleanup(tf.stop)
	return tf
}

// eachDialect runs test on a fresh server once for each dialect.
func eachDialect(t *testing.T, test func(t *testing.T, tf *testFs, c *clnt.Clnt)) {
	for _, v := range dialects {
		t.Run(v, func(t *testing.T) {
			tf := newTestFs(t, v)
			test(t, tf, tf.mount())
		})
	}
}

func (tf *testFs) start() {
	tf.t.Helper()
	f, err := os.OpenFile(tf.path, os.O_RDWR, 0)
	if err != nil {
		tf.t.Fatal(err)
	}
	tf.disk = &crashDisk{File: f}
	if err := setup(tf.disk, tf.conf); err != nil {
		tf.t.Fatal(err)
	}
}

func (tf *testFs) unmount() {
	for _, c := range tf.clients {
		c.Clunk(c.Root)
		c.Unmount()
	}
	tf.clients = nil
}

// stop disconnects the clients and closes the store, which commits it.
func (tf *testFs) stop() {
	tf.unmount()
	if store != nil {
		if err := store.Close(); err != nil {
			tf.t.Error(err)
		}
	}
	tf.reset()
}

func (tf *testFs) reset() {
	store = nil
	fs = nil
	super = Super{}
}

// restart stops the server and serves the disk again, as after an exit,
// and mounts a client.
func (tf *testFs) restart() *clnt.Clnt {
	tf.t.Helper()
	tf.stop()
	tf.start()
	return tf.mount()
}

// crash loses every write the disk has not yet been asked to make, and
// serves the disk again, as after a crash, and mounts a client. The store
// that crashed is left as it is; it commits nothing more on its own.
func (tf *testFs) crash() *clnt.Clnt {
	tf.t.Helper()
	tf.disk.crashed.Store(true)
	tf.unmount()
	tf.reset()
	tf.start()
	return tf.mount()
}

// mount connects a client that asks for the testFs's dialect.
func (tf *testFs) mount() *clnt.Clnt {
	tf.t.Helper()
	return tf.mountAs(ninep.OsUsers.Uid2User(os.Geteuid()))
}

// mountAs connects a client that attaches as user.
func (tf *testFs) mountAs(user ninep.User) *clnt.Clnt {
	tf.t.Helper()
	sc, cc := net.Pipe()
	fs.NewConn(sc)
	c, err := clnt.MountConnVersion(cc, "", 8192, user, tf.version)
	if err != nil {
		tf.t.Fatal(err)
	}
	if c.Dotl != (tf.version == "9P2000.L") {
		tf.t.Fatalf("asked for %s, got 9P2000.L %v", tf.version, c.Dotl)
	}
	tf.clients = append(tf.clients, c)
	return c
}

// syncStore commits everything the store holds, twice: the second commit,
// which has nothing to write, lets the store drop the uncommitted IDs
// that nothing holds.
func syncStore(t *testing.T) {
	t.Helper()
	for i := 0; i < 2; i++ {
		if err := syncFs(); err != nil {
			t.Fatal(err)
		}
	}
}

func errno(err error) uint32 {
	var e *ninep.Error
	if errors.As(err, &e) {
		return e.Errornum
	}
	return 0
}

// writeFile creates the file path, or truncates it if it exists, and
// writes data to it.
func writeFile(t *testing.T, c *clnt.Clnt, path string, data []byte) {
	t.Helper()
	if err := tryWriteFile(c, path, data); err != nil {
		t.Fatal(err)
	}
}

func tryWriteFile(c *clnt.Clnt, path string, data []byte) error {
	f, err := c.FCreate(path, 0644, ninep.OWRITE)
	if errno(err) == ninep.EEXIST {
		f, err = c.FOpen(path, ninep.OWRITE|ninep.OTRUNC)
	}
	if err != nil {
		return fmt.Errorf("open %s: %w", path, err)
	}
	defer f.Close()
	if len(data) > 0 {
		if _, err := f.Writen(data, 0); err != nil {
			return fmt.Errorf("write %s: %w", path, err)
		}
	}
	return nil
}

func readFile(t *testing.T, c *clnt.Clnt, path string) []byte {
	t.Helper()
	data, err := tryReadFile(c, path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func tryReadFile(c *clnt.Clnt, path string) ([]byte, error) {
	f, err := c.FOpen(path, ninep.OREAD)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	defer f.Close()
	var data []byte
	buf := make([]byte, 8192)
	for off := int64(0); ; {
		n, err := f.ReadAt(buf, off)
		data = append(data, buf[:n]...)
		off += int64(n)
		if err == io.EOF || (err == nil && n == 0) {
			return data, nil
		}
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", path, err)
		}
	}
}

func mkdir(t *testing.T, c *clnt.Clnt, path string) {
	t.Helper()
	f, err := c.FCreate(path, ninep.DMDIR|0755, ninep.OREAD)
	if err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	f.Close()
}

func stat(t *testing.T, c *clnt.Clnt, path string) *ninep.Dir {
	t.Helper()
	d, err := c.FStat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	return d
}

// list returns the sorted names in the directory path.
func list(t *testing.T, c *clnt.Clnt, path string) []string {
	t.Helper()
	names, err := tryList(c, path)
	if err != nil {
		t.Fatal(err)
	}
	return names
}

func tryList(c *clnt.Clnt, path string) ([]string, error) {
	f, err := c.FOpen(path, ninep.OREAD)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	defer f.Close()
	dirs, err := f.Readdir(0)
	if err != nil && err != io.EOF {
		return nil, fmt.Errorf("readdir %s: %w", path, err)
	}
	var names []string
	for _, d := range dirs {
		names = append(names, d.Name)
	}
	sort.Strings(names)
	return names, nil
}

// mustWalk walks to path; the fid is clunked when the test ends.
func mustWalk(t *testing.T, c *clnt.Clnt, path string) *clnt.Fid {
	t.Helper()
	fid, err := c.FWalk(path)
	if err != nil {
		t.Fatalf("walk %s: %v", path, err)
	}
	t.Cleanup(func() { c.Clunk(fid) })
	return fid
}

// mustOpen opens path, with 9P2000.L's flags or 9P2000's mode as the
// client speaks; the file is closed when the test ends.
func mustOpen(t *testing.T, c *clnt.Clnt, path string, mode uint8) *clnt.File {
	t.Helper()
	f, err := c.FOpen(path, mode)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	t.Cleanup(func() { f.Close() })
	return f
}

func TestOpenTrunc(t *testing.T) {
	eachDialect(t, func(t *testing.T, tf *testFs, c *clnt.Clnt) {
		writeFile(t, c, "/a", []byte("hello world"))
		writeFile(t, c, "/a", []byte("replaced"))
		if got := readFile(t, c, "/a"); string(got) != "replaced" {
			t.Fatalf("after truncating open: %q", got)
		}
		if n := stat(t, c, "/a").Length; n != 8 {
			t.Fatalf("length %d, want 8", n)
		}
	})
}

// A walk whose newfid is its fid moves the fid's reference from the file
// it starts at to the file it ends at.
func TestWalkSameFid(t *testing.T) {
	eachDialect(t, func(t *testing.T, tf *testFs, c *clnt.Clnt) {
		writeFile(t, c, "/a", nil)

		before := atomic.LoadInt32(&super.root.ref)
		fid := c.FidAlloc()
		if _, err := c.Walk(c.Root, fid, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := c.Walk(fid, fid, []string{"a"}); err != nil {
			t.Fatal(err)
		}
		if _, err := c.Walk(fid, fid, []string{"nonexistent"}); err == nil {
			t.Fatal("walk to a missing file succeeded")
		}
		c.Clunk(fid)
		if after := atomic.LoadInt32(&super.root.ref); after != before {
			t.Fatalf("root's references: %d before the walks, %d after", before, after)
		}
	})
}

// ".." walks to the parent, and stays at the root.
func TestWalkDotDot(t *testing.T) {
	eachDialect(t, func(t *testing.T, tf *testFs, c *clnt.Clnt) {
		mkdir(t, c, "/d")
		fid := mustWalk(t, c, "/")
		root := stat(t, c, "/").Qid
		for _, names := range [][]string{{".."}, {"d", ".."}, {"d", ".", "..", ".."}} {
			nfid := c.FidAlloc()
			qids, err := c.Walk(fid, nfid, names)
			if err != nil {
				t.Fatalf("walk %q: %v", names, err)
			}
			c.Clunk(nfid)
			if q := qids[len(qids)-1]; q != root {
				t.Fatalf("walk %q ends at %+v, not the root %+v", names, q, root)
			}
		}
	})
}

func TestMkdir(t *testing.T) {
	eachDialect(t, func(t *testing.T, tf *testFs, c *clnt.Clnt) {
		mkdir(t, c, "/d")
		writeFile(t, c, "/d/f", []byte("in d"))
		mkdir(t, c, "/d/e")
		if got := list(t, c, "/d"); strings.Join(got, " ") != "e f" {
			t.Fatalf("/d holds %q", got)
		}

		c = tf.restart()
		if got := readFile(t, c, "/d/f"); string(got) != "in d" {
			t.Fatalf("after restart /d/f holds %q", got)
		}
		if d := stat(t, c, "/d/e"); d.Mode&ninep.DMDIR == 0 {
			t.Fatalf("/d/e is not a directory: %+v", d)
		}
	})
}

func TestRmdirNotEmpty(t *testing.T) {
	eachDialect(t, func(t *testing.T, tf *testFs, c *clnt.Clnt) {
		mkdir(t, c, "/d")
		writeFile(t, c, "/d/f", nil)
		if err := c.FRemove("/d"); errno(err) != ninep.ENOTEMPTY {
			t.Fatalf("removing a full directory: %v", err)
		}
		if got := list(t, c, "/d"); len(got) != 1 {
			t.Fatalf("/d holds %q", got)
		}
		if err := c.FRemove("/d/f"); err != nil {
			t.Fatal(err)
		}
		if err := c.FRemove("/d"); err != nil {
			t.Fatalf("removing an empty directory: %v", err)
		}
		if got := list(t, c, "/"); len(got) != 0 {
			t.Fatalf("/ holds %q", got)
		}
	})
}

// A file removed while open stays readable and writable through its fid.
func TestRemoveOpen(t *testing.T) {
	eachDialect(t, func(t *testing.T, tf *testFs, c *clnt.Clnt) {
		writeFile(t, c, "/a", []byte("before"))
		f := mustOpen(t, c, "/a", ninep.ORDWR)
		if err := c.FRemove("/a"); err != nil {
			t.Fatal(err)
		}
		if _, err := c.FStat("/a"); errno(err) != ninep.ENOENT {
			t.Fatalf("stat of a removed file: %v", err)
		}
		syncStore(t)
		if _, err := f.Writen([]byte("after!"), 0); err != nil {
			t.Fatal(err)
		}
		buf := make([]byte, 6)
		if _, err := f.Readn(buf, 0); err != nil || string(buf) != "after!" {
			t.Fatalf("read %q, %v", buf, err)
		}
	})
}

// A file stays readable and writable after the commits that follow its
// last clunk.
func TestReopenAfterCommit(t *testing.T) {
	eachDialect(t, func(t *testing.T, tf *testFs, c *clnt.Clnt) {
		writeFile(t, c, "/a", []byte("first"))
		syncStore(t)
		if got := readFile(t, c, "/a"); string(got) != "first" {
			t.Fatalf("read %q", got)
		}
		writeFile(t, c, "/a", []byte("second"))
		syncStore(t)
		if got := readFile(t, c, "/a"); string(got) != "second" {
			t.Fatalf("read %q", got)
		}
		c = tf.restart()
		if got := readFile(t, c, "/a"); string(got) != "second" {
			t.Fatalf("after restart: %q", got)
		}
	})
}

// A listing larger than one read comes out whole.
func TestListLarge(t *testing.T) {
	eachDialect(t, func(t *testing.T, tf *testFs, c *clnt.Clnt) {
		var want []string
		for i := 0; i < 300; i++ {
			n := fmt.Sprintf("file-%03d", i)
			writeFile(t, c, "/"+n, nil)
			want = append(want, n)
		}
		if got := list(t, c, "/"); strings.Join(got, " ") != strings.Join(want, " ") {
			t.Fatalf("listed %d names: %q", len(got), got)
		}
	})
}

// Lookups find files that take more entries than the directory reads a
// lookup makes hold. The names differ in length, up to 255 bytes, so that
// a binary search's midpoints fall on heads and on continuations, near
// and far from their heads.
func TestLongNames(t *testing.T) {
	eachDialect(t, func(t *testing.T, tf *testFs, c *clnt.Clnt) {
		var names []string
		for i := 0; i < 40; i++ {
			n := fmt.Sprintf("%03d-%s", i, strings.Repeat("x", 10+i*37%242))
			writeFile(t, c, "/"+n, []byte(n[:3]))
			names = append(names, n)
		}
		c = tf.restart()
		for _, n := range names {
			if got := readFile(t, c, "/"+n); string(got) != n[:3] {
				t.Fatalf("%s holds %q", n[:3], got)
			}
		}
		if got := list(t, c, "/"); len(got) != len(names) {
			t.Fatalf("listed %d names, want %d", len(got), len(names))
		}
	})
}

// A write sets the mtime to the present.
func TestWriteMtime(t *testing.T) {
	eachDialect(t, func(t *testing.T, tf *testFs, c *clnt.Clnt) {
		writeFile(t, c, "/a", []byte("x"))
		fid := mustWalk(t, c, "/a")
		if c.Dotl {
			sa := &ninep.SetAttr{Valid: ninep.SAMTIME | ninep.SAMTIMESET, Mtime: ninep.Timespec{Sec: 1000}}
			if err := c.Setattr(fid, sa); err != nil {
				t.Fatal(err)
			}
		} else {
			d := ninep.NewWstatDir()
			d.Mtime = 1000
			if err := c.Wstat(fid, d); err != nil {
				t.Fatal(err)
			}
		}
		if m := stat(t, c, "/a").Mtime; m != 1000 {
			t.Fatalf("mtime %d, want 1000", m)
		}

		f := mustOpen(t, c, "/a", ninep.OWRITE)
		if _, err := f.Writen([]byte("y"), 1); err != nil {
			t.Fatal(err)
		}
		if m := stat(t, c, "/a").Mtime; m < uint32(time.Now().Unix()-60) {
			t.Fatalf("mtime %d after a write", m)
		}
	})
}

// A write to a file opened to append goes to its end.
func TestAppend(t *testing.T) {
	eachDialect(t, func(t *testing.T, tf *testFs, c *clnt.Clnt) {
		writeFile(t, c, "/a", []byte("abc"))
		f := mustOpen(t, c, "/a", ninep.OWRITE|ninep.OAPPEND)
		if _, err := f.Writen([]byte("def"), 0); err != nil {
			t.Fatal(err)
		}
		if got := readFile(t, c, "/a"); string(got) != "abcdef" {
			t.Fatalf("read %q", got)
		}
	})
}

// A directory many leaves long keeps every entry across commits and a
// restart.
func TestBigDirectory(t *testing.T) {
	eachDialect(t, func(t *testing.T, tf *testFs, c *clnt.Clnt) {
		const n = 1500
		mkdir(t, c, "/d")
		for i := 0; i < n; i++ {
			writeFile(t, c, fmt.Sprintf("/d/file-%04d", i), []byte{byte(i)})
			if i%500 == 0 {
				syncStore(t)
			}
		}
		if size, err := store.Size(super.root.children["d"].Root); err != nil || size <= uint64(testConfig.Maxdatablocksz) {
			t.Fatalf("directory of %d bytes, %v; want more than a leaf", size, err)
		}

		c = tf.restart()
		if got := list(t, c, "/d"); len(got) != n {
			t.Fatalf("listed %d names, want %d", len(got), n)
		}
		for _, i := range []int{0, 777, n - 1} {
			if got := readFile(t, c, fmt.Sprintf("/d/file-%04d", i)); !bytes.Equal(got, []byte{byte(i)}) {
				t.Fatalf("file-%04d holds %v", i, got)
			}
		}
		if err := c.FRemove("/d/file-0777"); err != nil {
			t.Fatal(err)
		}
		writeFile(t, c, "/d/file-0777x", []byte("new"))
		c = tf.restart()
		if got := list(t, c, "/d"); len(got) != n {
			t.Fatalf("listed %d names, want %d", len(got), n)
		}
	})
}

// After the client syncs a file, a crash loses nothing written before.
func TestSyncSurvivesCrash(t *testing.T) {
	eachDialect(t, func(t *testing.T, tf *testFs, c *clnt.Clnt) {
		mkdir(t, c, "/d")
		writeFile(t, c, "/d/a", []byte("synced"))
		f, err := c.FOpen("/d/a", ninep.OREAD)
		if err != nil {
			t.Fatal(err)
		}
		if err := c.FSync(f.Fid()); err != nil {
			t.Fatal(err)
		}
		f.Close()
		writeFile(t, c, "/d/b", []byte("not synced"))

		c = tf.crash()
		if got := readFile(t, c, "/d/a"); string(got) != "synced" {
			t.Fatalf("after the crash /d/a holds %q", got)
		}
		// Nothing commits without a sync here, so the crash is real.
		if _, err := c.FStat("/d/b"); errno(err) != ninep.ENOENT {
			t.Fatalf("after the crash /d/b: %v", err)
		}
	})
}

// A stat names the owner and the group, which navafs keeps by number, and
// gives the owner as the last to change the file. A Twstat that changes
// only the mode leaves the owner and group alone; one that changes the
// owner sets the owner, not the group.
func TestWstatOwner(t *testing.T) {
	tf := newTestFs(t, "9P2000.u")
	c := tf.mount()
	writeFile(t, c, "/a", nil)
	d0 := stat(t, c, "/a")
	user := ninep.OsUsers.Uid2User(os.Geteuid())
	group := ninep.OsUsers.Gid2Group(os.Getegid())
	if d0.Uid != user.Name() || d0.Uidnum != uint32(user.Id()) || d0.Gid != group.Name() || d0.Gidnum != uint32(group.Id()) || d0.Muid != d0.Uid || d0.Muidnum != d0.Uidnum {
		t.Fatalf("stat of a new file: %+v", d0)
	}

	fid := mustWalk(t, c, "/a")
	d := ninep.NewWstatDir()
	d.Mode = 0600
	if err := c.Wstat(fid, d); err != nil {
		t.Fatal(err)
	}
	d1 := stat(t, c, "/a")
	if d1.Mode != 0600 || d1.Uid != d0.Uid || d1.Uidnum != d0.Uidnum || d1.Gid != d0.Gid || d1.Gidnum != d0.Gidnum {
		t.Fatalf("chmod: before %+v, after %+v", d0, d1)
	}

	d = ninep.NewWstatDir()
	d.Uidnum = d0.Uidnum
	if err := c.Wstat(fid, d); err != nil {
		t.Fatal(err)
	}
	d2 := stat(t, c, "/a")
	if d2.Uid != d0.Uid || d2.Uidnum != d0.Uidnum || d2.Gidnum != d0.Gidnum {
		t.Fatalf("chown: before %+v, after %+v", d0, d2)
	}

	c = tf.restart()
	d3 := stat(t, c, "/a")
	if d3.Uid != d0.Uid || d3.Gid != d0.Gid || d3.Muid != d0.Muid || d3.Uidnum != d0.Uidnum || d3.Gidnum != d0.Gidnum {
		t.Fatalf("after a restart: before %+v, after %+v", d0, d3)
	}
}

// A file made after a restart has a Qid path that no earlier file has.
func TestPathsAfterRestart(t *testing.T) {
	tf := newTestFs(t, "9P2000.u")
	c := tf.mount()
	paths := map[uint64]string{stat(t, c, "/").Qid.Path: "/"}
	for _, n := range []string{"/a", "/b", "/c"} {
		writeFile(t, c, n, nil)
		paths[stat(t, c, n).Qid.Path] = n
	}

	c = tf.restart()
	for _, n := range []string{"/d", "/e", "/f", "/g", "/h", "/i"} {
		writeFile(t, c, n, nil)
		p := stat(t, c, n).Qid.Path
		if old, ok := paths[p]; ok {
			t.Fatalf("%s has the Qid path of %s", n, old)
		}
		paths[p] = n
	}
}

// A Twstat rename moves an entry past its neighbours in the sorted
// directory, and refuses a name the directory has.
func TestRenameWstat(t *testing.T) {
	tf := newTestFs(t, "9P2000.u")
	c := tf.mount()
	for _, n := range []string{"a", "c", "e"} {
		writeFile(t, c, "/"+n, []byte(n))
	}
	if err := c.Rename(mustWalk(t, c, "/a"), "d"); err != nil {
		t.Fatal(err)
	}
	if err := c.Rename(mustWalk(t, c, "/e"), "b"); err != nil {
		t.Fatal(err)
	}
	if err := c.Rename(mustWalk(t, c, "/b"), "c"); errno(err) != ninep.EEXIST {
		t.Fatalf("rename onto an existing name: %v", err)
	}
	check := func() {
		t.Helper()
		if got := list(t, c, "/"); strings.Join(got, " ") != "b c d" {
			t.Fatalf("/ holds %q", got)
		}
		for n, want := range map[string]string{"b": "e", "c": "c", "d": "a"} {
			if got := readFile(t, c, "/"+n); string(got) != want {
				t.Fatalf("/%s holds %q, want %q", n, got, want)
			}
		}
	}
	check()
	c = tf.restart()
	check()
}

// Getattr reports what the file is; Setattr changes it.
func TestDotlAttr(t *testing.T) {
	tf := newTestFs(t, "9P2000.L")
	c := tf.mount()
	writeFile(t, c, "/a", []byte("12345"))
	mkdir(t, c, "/d")
	uid := uint32(os.Geteuid())

	a, err := c.Getattr(mustWalk(t, c, "/a"), ninep.GAALL)
	if err != nil {
		t.Fatal(err)
	}
	if a.Mode != ninep.SIFREG|0644 || a.Size != 5 || a.Uid != uid || a.Nlink != 1 || a.Valid&ninep.GABASIC != ninep.GABASIC {
		t.Fatalf("file: %+v", a)
	}
	a, err = c.Getattr(mustWalk(t, c, "/d"), ninep.GAALL)
	if err != nil {
		t.Fatal(err)
	}
	if a.Mode != ninep.SIFDIR|0755 {
		t.Fatalf("directory: %+v", a)
	}

	fid := mustWalk(t, c, "/a")
	sa := &ninep.SetAttr{
		Valid: ninep.SAMODE | ninep.SAUID | ninep.SAGID | ninep.SASIZE | ninep.SAMTIME | ninep.SAMTIMESET,
		Mode:  ninep.SISUID | 0700, Uid: 1234, Gid: 5678, Size: 2,
		Mtime: ninep.Timespec{Sec: 2000},
	}
	if err := c.Setattr(fid, sa); err != nil {
		t.Fatal(err)
	}
	check := func() {
		t.Helper()
		a, err := c.Getattr(mustWalk(t, c, "/a"), ninep.GAALL)
		if err != nil {
			t.Fatal(err)
		}
		if a.Mode != ninep.SIFREG|ninep.SISUID|0700 || a.Uid != 1234 || a.Gid != 5678 || a.Size != 2 || a.Mtime.Sec != 2000 {
			t.Fatalf("after setattr: %+v", a)
		}
		if got := readFile(t, c, "/a"); string(got) != "12" {
			t.Fatalf("after truncation: %q", got)
		}
	}
	check()
	c = tf.restart()
	check()
}

// An attachUser is a user as a Tattach names one: by name, by number, or
// by both.
type attachUser struct {
	name string
	id   uint32
}

func (u attachUser) Name() string              { return u.name }
func (u attachUser) Id() int                   { return int(u.id) }
func (u attachUser) Groups() []ninep.Group     { return nil }
func (u attachUser) IsMember(ninep.Group) bool { return false }

// A file belongs to the user of the attach it was made over, and to the
// group that the request names. The Linux client names the user by number
// alone when it attaches for a user, as access=user has it do. It names
// "nobody", with no number, when it attaches for the mount, and with
// access=any every user works over that attach.
func TestDotlAttachOwner(t *testing.T) {
	nobody := ninep.OsUsers.Uname2User("nobody")
	if nobody == nil {
		t.Skip("this system has no user nobody")
	}
	tf := newTestFs(t, "9P2000.L")
	uid := uint32(os.Geteuid())
	for _, tc := range []struct {
		name  string
		user  attachUser
		owner uint32
	}{
		{"number", attachUser{"", uid}, uid},
		{"nobody", attachUser{"nobody", ninep.NOUID}, uint32(nobody.Id())},
	} {
		c := tf.mountAs(tc.user)
		if _, err := c.Mkdir(c.Root, tc.name, 0755, 77); err != nil {
			t.Fatal(err)
		}
		dir := mustWalk(t, c, "/"+tc.name)
		a, err := c.Getattr(dir, ninep.GABASIC)
		if err != nil {
			t.Fatal(err)
		}
		if a.Uid != tc.owner || a.Gid != 77 {
			t.Errorf("a directory made over an attach as %+v belongs to %d:%d, want %d:77", tc.user, a.Uid, a.Gid, tc.owner)
		}

		if err := c.Lcreate(dir, "f", uint32(os.O_WRONLY), 0644, 78); err != nil {
			t.Fatal(err)
		}
		a, err = c.Getattr(dir, ninep.GABASIC)
		if err != nil {
			t.Fatal(err)
		}
		if a.Uid != tc.owner || a.Gid != 78 {
			t.Errorf("a file made over an attach as %+v belongs to %d:%d, want %d:78", tc.user, a.Uid, a.Gid, tc.owner)
		}
	}
}

// Rename and Renameat move files between directories and replace what
// rename(2) replaces.
func TestDotlRename(t *testing.T) {
	tf := newTestFs(t, "9P2000.L")
	c := tf.mount()
	for _, d := range []string{"/x", "/y", "/y/full", "/y/empty", "/x/sub"} {
		mkdir(t, c, d)
	}
	for _, f := range []string{"/x/a", "/x/b", "/x/c", "/x/z", "/y/a", "/y/full/f"} {
		writeFile(t, c, f, []byte(f))
	}
	x, y := mustWalk(t, c, "/x"), mustWalk(t, c, "/y")

	// To another directory, replacing a file there.
	if err := c.Renameat(x, "a", y, "a"); err != nil {
		t.Fatal(err)
	}
	// Within a directory, past a neighbour, forward and back.
	if err := c.Lrename(mustWalk(t, c, "/x/b"), x, "d"); err != nil {
		t.Fatal(err)
	}
	if err := c.Lrename(mustWalk(t, c, "/x/z"), x, "a0"); err != nil {
		t.Fatal(err)
	}
	// A directory onto an empty directory.
	if err := c.Renameat(x, "sub", y, "empty"); err != nil {
		t.Fatal(err)
	}
	for _, r := range []struct {
		olddir *clnt.Fid
		old    string
		newdir *clnt.Fid
		new    string
		errno  uint32
	}{
		{x, "c", y, "full", ninep.EISDIR},
		{y, "empty", y, "a", ninep.ENOTDIR},
		{y, "empty", y, "full", ninep.ENOTEMPTY},
		{c.Root, "y", y, "inside", ninep.EINVAL},
		{x, "missing", y, "z", ninep.ENOENT},
	} {
		if err := c.Renameat(r.olddir, r.old, r.newdir, r.new); errno(err) != r.errno {
			t.Fatalf("rename %s to %s: %v, want errno %d", r.old, r.new, err, r.errno)
		}
	}

	// Each file that moved within its directory is written, which
	// stores its entry where the renames left it.
	writeFile(t, c, "/x/d", []byte("/x/b"))
	writeFile(t, c, "/x/a0", []byte("/x/z"))

	check := func() {
		t.Helper()
		want := map[string]string{"/x": "a0 c d", "/y": "a empty full", "/y/empty": "", "/y/full": "f"}
		for d, names := range want {
			if got := strings.Join(list(t, c, d), " "); got != names {
				t.Fatalf("%s holds %q, want %q", d, got, names)
			}
		}
		for f, data := range map[string]string{"/y/a": "/x/a", "/x/d": "/x/b", "/x/a0": "/x/z", "/x/c": "/x/c", "/y/full/f": "/y/full/f"} {
			if got := readFile(t, c, f); string(got) != data {
				t.Fatalf("%s holds %q, want %q", f, got, data)
			}
		}
	}
	check()
	c = tf.restart()
	check()
}

func TestDotlUnlinkat(t *testing.T) {
	tf := newTestFs(t, "9P2000.L")
	c := tf.mount()
	mkdir(t, c, "/d")
	writeFile(t, c, "/f", nil)
	root := c.Root
	if err := c.Unlinkat(root, "d", 0); errno(err) != ninep.EISDIR {
		t.Fatalf("unlink of a directory: %v", err)
	}
	if err := c.Unlinkat(root, "f", ninep.ATREMOVEDIR); errno(err) != ninep.ENOTDIR {
		t.Fatalf("rmdir of a file: %v", err)
	}
	if err := c.Unlinkat(root, "d", ninep.ATREMOVEDIR); err != nil {
		t.Fatal(err)
	}
	if err := c.Unlinkat(root, "f", 0); err != nil {
		t.Fatal(err)
	}
	if got := list(t, c, "/"); len(got) != 0 {
		t.Fatalf("/ holds %q", got)
	}
}

func TestDotlSpecialFiles(t *testing.T) {
	tf := newTestFs(t, "9P2000.L")
	c := tf.mount()
	if _, err := c.Symlink(c.Root, "link", "some/target", 0); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Mknod(c.Root, "null", ninep.SIFCHR|0666, 1, 3, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Mknod(c.Root, "fifo", ninep.SIFIFO|0600, 0, 0, 0); err != nil {
		t.Fatal(err)
	}
	if err := c.Link(c.Root, mustWalk(t, c, "/fifo"), "hard"); errno(err) != ninep.EPERM {
		t.Fatalf("link: %v", err)
	}

	check := func() {
		t.Helper()
		link := mustWalk(t, c, "/link")
		if target, err := c.Readlink(link); err != nil || target != "some/target" {
			t.Fatalf("readlink: %q, %v", target, err)
		}
		if a, err := c.Getattr(link, ninep.GAALL); err != nil || a.Mode != ninep.SIFLNK|0777 || a.Size != 11 {
			t.Fatalf("symlink: %+v, %v", a, err)
		}
		if a, err := c.Getattr(mustWalk(t, c, "/null"), ninep.GAALL); err != nil || a.Mode != ninep.SIFCHR|0666 || a.Rdev != ninep.LinuxDev(1, 3) {
			t.Fatalf("device: %+v, %v", a, err)
		}
		if a, err := c.Getattr(mustWalk(t, c, "/fifo"), ninep.GAALL); err != nil || a.Mode != ninep.SIFIFO|0600 {
			t.Fatalf("fifo: %+v, %v", a, err)
		}
		if _, err := c.Readlink(mustWalk(t, c, "/fifo")); errno(err) != ninep.EINVAL {
			t.Fatalf("readlink of a fifo: %v", err)
		}
	}
	check()
	c = tf.restart()
	check()
}

// Treaddir gives ".", "..", and the files, and resumes from any entry's
// offset.
func TestDotlReaddir(t *testing.T) {
	tf := newTestFs(t, "9P2000.L")
	c := tf.mount()
	mkdir(t, c, "/d")
	for i := 0; i < 50; i++ {
		writeFile(t, c, fmt.Sprintf("/d/f%02d", i), nil)
	}
	f := mustOpen(t, c, "/d", ninep.OREAD)
	all, err := c.Readdir(f.Fid(), 0, 8192)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 52 || all[0].Name != "." || all[1].Name != ".." || all[2].Name != "f00" {
		t.Fatalf("readdir gave %d entries, first %+v", len(all), all[:3])
	}
	if all[1].Qid != stat(t, c, "/").Qid || all[1].Type != ninep.DTDIR || all[2].Type != ninep.DTREG {
		t.Fatalf("entries %+v", all[:3])
	}

	// Small reads, each resuming after an entry of the one before.
	var names []string
	for off := uint64(0); ; {
		ents, err := c.Readdir(f.Fid(), off, 64)
		if err != nil {
			t.Fatal(err)
		}
		if len(ents) == 0 {
			break
		}
		names = append(names, ents[0].Name)
		off = ents[0].Offset
	}
	if len(names) != len(all) {
		t.Fatalf("resumed listing gave %d entries, want %d", len(names), len(all))
	}
}

func TestDotlMisc(t *testing.T) {
	tf := newTestFs(t, "9P2000.L")
	c := tf.mount()
	writeFile(t, c, "/a", nil)
	st, err := c.Statfs(c.Root)
	if err != nil || st.Type != v9fsMagic || st.Bsize != blockSize {
		t.Fatalf("statfs: %+v, %v", st, err)
	}

	// The sizes: the disk less a few headers; what is free, of which
	// the reserve is not available, nor what a commit may lose of a
	// free block, which is less than two of the largest leaves. An
	// empty segment is one free block. A file takes its room when it
	// is written, and until the commit so do the blocks that its
	// later writes replaced.
	reserve := testConfig.Reserve / blockSize
	lost := uint64(testDiskSize/testConfig.Segmentsz) * 2 * uint64(testConfig.Maxdatablocksz) / blockSize
	if st.Blocks > testDiskSize/blockSize || st.Blocks < testDiskSize/blockSize-8 {
		t.Errorf("statfs: %d blocks on a disk of %d", st.Blocks, testDiskSize/blockSize)
	}
	if st.Bfree > st.Blocks || st.Bfree < st.Blocks-8 || st.Bavail >= st.Bfree-reserve || st.Bavail < st.Bfree-reserve-lost {
		t.Errorf("statfs on an empty disk: %d blocks, %d free, %d available, with %d in reserve", st.Blocks, st.Bfree, st.Bavail, reserve)
	}
	writeFile(t, c, "/big", make([]byte, 1<<20))
	written, err := c.Statfs(c.Root)
	if err != nil {
		t.Fatal(err)
	}
	if used := st.Bfree - written.Bfree; used < 1<<20/blockSize || st.Bavail-written.Bavail != used {
		t.Errorf("statfs after a file of 1 MB was written: %+v; before it: %+v", written, st)
	}
	syncStore(t)
	after, err := c.Statfs(c.Root)
	if err != nil {
		t.Fatal(err)
	}
	if used := st.Bfree - after.Bfree; used < 1<<20/blockSize || used > 1<<20/blockSize+8 || st.Bavail-after.Bavail != used || after.Blocks != st.Blocks {
		t.Errorf("statfs after a file of 1 MB was committed: %+v; before it: %+v", after, st)
	}
	if _, err := c.Getxattr(mustWalk(t, c, "/a"), "user.x"); errno(err) != ninep.EOPNOTSUPP {
		t.Fatalf("getxattr: %v", err)
	}
	if err := c.Setxattr(mustWalk(t, c, "/a"), "user.x", []byte("v"), 0); errno(err) != ninep.EOPNOTSUPP {
		t.Fatalf("setxattr: %v", err)
	}
}

// Record locks conflict between owners, not within one, and go with the
// owner's connection.
func TestDotlLocks(t *testing.T) {
	tf := newTestFs(t, "9P2000.L")
	c1 := tf.mount()
	c2 := tf.mount()
	writeFile(t, c1, "/a", nil)
	f1, err := c1.FOpen("/a", ninep.ORDWR) // closed below, with its connection
	if err != nil {
		t.Fatal(err)
	}
	f2 := mustOpen(t, c2, "/a", ninep.ORDWR)

	lock := func(c *clnt.Clnt, f *clnt.File, typ uint8, start, length uint64, proc uint32, want uint8) {
		t.Helper()
		lk := &ninep.Lock{Type: typ, Start: start, Length: length, ProcID: proc, ClientID: "client"}
		status, err := c.Llock(f.Fid(), lk)
		if err != nil || status != want {
			t.Fatalf("lock type %d [%d,+%d) by %d: status %d, %v; want %d", typ, start, length, proc, status, err, want)
		}
	}

	lock(c1, f1, ninep.LTWRLCK, 0, 100, 1, ninep.LSSUCCESS)
	lock(c2, f2, ninep.LTRDLCK, 50, 10, 2, ninep.LSBLOCKED)
	lock(c2, f2, ninep.LTWRLCK, 100, 0, 2, ninep.LSSUCCESS) // [100, end)
	lock(c1, f1, ninep.LTWRLCK, 10, 20, 1, ninep.LSSUCCESS) // its own

	lk, err := c2.Getlock(f2.Fid(), &ninep.Lock{Type: ninep.LTWRLCK, Start: 0, Length: 0, ProcID: 2, ClientID: "client"})
	if err != nil || lk.Type != ninep.LTWRLCK || lk.ProcID != 1 || lk.Start != 0 {
		t.Fatalf("getlock: %+v, %v", lk, err)
	}

	// Releasing the middle of a lock keeps its ends.
	lock(c1, f1, ninep.LTUNLCK, 40, 20, 1, ninep.LSSUCCESS)
	lock(c2, f2, ninep.LTRDLCK, 45, 10, 2, ninep.LSSUCCESS)
	lock(c2, f2, ninep.LTRDLCK, 30, 1, 2, ninep.LSBLOCKED)

	// A read lock is shared.
	lock(c1, f1, ninep.LTRDLCK, 45, 5, 1, ninep.LSSUCCESS)

	// The first client's locks go when its connection does.
	f1.Close()
	c1.Clunk(c1.Root)
	c1.Unmount()
	tf.clients = tf.clients[1:]
	deadline := time.Now().Add(5 * time.Second)
	for {
		lk := &ninep.Lock{Type: ninep.LTWRLCK, Start: 0, Length: 40, ProcID: 2, ClientID: "client"}
		status, err := c2.Llock(f2.Fid(), lk)
		if err != nil {
			t.Fatal(err)
		}
		if status == ninep.LSSUCCESS {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the locks of a closed connection stay")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A root that a read holds stays readable when a write replaces it and
// the store commits, until the read releases it; the store then refuses
// it. That holds for a root that a write made and for one that a lookup
// took from the directory after a restart.
func TestReadHoldsRoot(t *testing.T) {
	tf := newTestFs(t, "9P2000.L")
	c := tf.mount()
	writeFile(t, c, "/a", []byte("old"))
	check := func(content, next string, committed bool) {
		t.Helper()
		treeLock.RLock()
		f := super.root.children["a"]
		treeLock.RUnlock()
		if f == nil {
			t.Fatal("no File for /a")
		}
		old := f.Root
		if (old%2 == 0) != committed {
			t.Fatalf("the root of /a is %d", old)
		}

		hold(old) // as Read does
		writeFile(t, c, "/a", []byte(next))
		syncStore(t)
		buf := make([]byte, len(content))
		if _, err, _ := store.Read(old, 0, buf, true); err != nil || string(buf) != content {
			t.Fatalf("held root: %q, %v", buf, err)
		}

		release(old)
		syncStore(t)
		if _, err, _ := store.Read(old, 0, buf, true); !errors.Is(err, navawi.ErrNotHeld) {
			t.Fatalf("a released root: error %v", err)
		}
	}
	check("old", "new", false)

	c = tf.restart()
	if got := readFile(t, c, "/a"); string(got) != "new" {
		t.Fatalf("after the restart /a holds %q", got)
	}
	check("new", "newer", true)
	if got := readFile(t, c, "/a"); string(got) != "newer" {
		t.Fatalf("/a holds %q", got)
	}
}

// A file is replaced until several times the disk's size has been
// written. The store finds the space in what the old versions left, and
// the file and its neighbour keep their contents, also after a restart.
func TestSpaceReuse(t *testing.T) {
	const filesz = 5 << 20

	rounds := 3 * testDiskSize / filesz
	if testing.Short() {
		rounds = testDiskSize/filesz + 4
	}

	tf := newTestFs(t, "9P2000.L")
	c := tf.mount()
	keep := bytes.Repeat([]byte("a neighbour that stays. "), 3000)
	writeFile(t, c, "/keep", keep)
	data := make([]byte, filesz)
	rand.New(rand.NewSource(5)).Read(data)
	for i := 0; i < rounds; i++ {
		copy(data, fmt.Sprintf("version %d;", i))
		writeFile(t, c, "/big", data)
		syncStore(t)
	}

	for i := 0; i < 2; i++ {
		if got := readFile(t, c, "/big"); !bytes.Equal(got, data) {
			t.Fatalf("/big: %d bytes that differ from the last version", len(got))
		}
		if got := readFile(t, c, "/keep"); !bytes.Equal(got, keep) {
			t.Fatalf("/keep: %d bytes that differ from what was written", len(got))
		}
		c = tf.restart()
	}
}

// Files are written until the disk is full. The server then refuses, with
// ENOSPC, what needs more room: a new file, a longer one, a new name.
// What needs none goes on: reading, changing a file in place, cutting
// one short, removing one. The room that a removal makes takes a new
// file, and the tree is the same after a restart.
func TestDiskFull(t *testing.T) {
	const filesz = 2 << 20

	tf := newTestFs(t, "9P2000.L")
	c := tf.mount()
	rnd := rand.New(rand.NewSource(7))
	want := map[string][]byte{}
	var names []string
	for i := 0; ; i++ {
		if i > testDiskSize/filesz {
			t.Fatal("the disk does not fill")
		}
		name := fmt.Sprintf("/f%d", i)
		data := make([]byte, filesz)
		rnd.Read(data)
		err := tryWriteFile(c, name, data)
		if err == nil {
			err = syncFs()
		}
		if err != nil {
			if errno(err) != uint32(syscall.ENOSPC) && err != syscall.ENOSPC {
				t.Fatalf("%s: %v", name, err)
			}
			// What was written of the file that did not fit stays.
			break
		}
		names = append(names, name)
		want[name] = data
	}
	if len(names) < 12 {
		t.Fatalf("the disk of %d bytes is full with %d files of %d", testDiskSize, len(names), filesz)
	}

	// Small files take what room is left for a new one.
	for i := 0; ; i++ {
		if i > 5000 {
			t.Fatal("small files do not fill the disk")
		}
		name := fmt.Sprintf("/pad%d", i)
		err := tryWriteFile(c, name, []byte{byte(i)})
		if errno(err) == uint32(syscall.ENOSPC) {
			break
		}
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		want[name] = []byte{byte(i)}
	}
	check := func() {
		t.Helper()
		for name, data := range want {
			if got := readFile(t, c, name); !bytes.Equal(got, data) {
				t.Fatalf("%s: %d bytes that differ from what was written", name, len(got))
			}
		}
	}
	check()
	syncStore(t)

	// Nothing is reported as available; and as free the reserve, with
	// what a commit may lose of the free blocks, of which a segment
	// has a few.
	lost := uint64(testDiskSize/testConfig.Segmentsz) * 8 * uint64(testConfig.Maxdatablocksz) / blockSize
	if st, err := c.Statfs(c.Root); err != nil || st.Bavail != 0 || st.Bfree == 0 || st.Bfree > testConfig.Reserve/blockSize+lost {
		t.Errorf("statfs on the full disk: %+v, %v", st, err)
	}

	// The extents of the files can still be measured.
	if e, err := extents(""); err != nil || e.All.Files < uint64(len(want)) {
		t.Errorf("the extents on the full disk: %+v, %v", e, err)
	}

	// What needs more room is refused, and changes nothing.
	if err := tryWriteFile(c, "/new", []byte("x")); errno(err) != uint32(syscall.ENOSPC) {
		t.Errorf("a new file on the full disk: %v", err)
	}
	if err := c.Renameat(c.Root, names[0][1:], c.Root, "renamed"); errno(err) != uint32(syscall.ENOSPC) {
		t.Errorf("a new name on the full disk: %v", err)
	}
	f, err := c.FOpen(names[1], ninep.OWRITE)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt([]byte("longer"), filesz); errno(err) != uint32(syscall.ENOSPC) {
		t.Errorf("a longer file on the full disk: %v", err)
	}

	// What needs none goes on: a change in place, over and over.
	for i := 0; i < 40; i++ {
		chunk := bytes.Repeat([]byte{byte(i)}, 64*1024)
		off := uint64(i%8) * 200000
		if _, err := f.Writen(chunk, off); err != nil {
			t.Fatalf("change %d in place on the full disk: %v", i, err)
		}
		copy(want[names[1]][off:], chunk)
		if i%4 == 0 {
			syncStore(t)
		}
	}
	f.Close()
	check()

	// A file replaces another under its name, two are removed, and a
	// new one fits. It is smaller than those: the changes in place
	// left old versions in the segment that the store is writing into,
	// which the collector does not sweep.
	if err := c.Renameat(c.Root, names[2][1:], c.Root, names[3][1:]); err != nil {
		t.Fatalf("a rename over a file on the full disk: %v", err)
	}
	want[names[3]] = want[names[2]]
	delete(want, names[2])
	for _, name := range names[4:6] {
		if err := c.FRemove(name); err != nil {
			t.Fatalf("removing %s on the full disk: %v", name, err)
		}
		delete(want, name)
	}
	syncStore(t)
	data := make([]byte, filesz/2)
	rnd.Read(data)
	writeFile(t, c, "/new", data)
	want["/new"] = data
	syncStore(t)
	check()

	c = tf.restart()
	check()
	for _, name := range []string{names[2], names[4], names[5], "/renamed"} {
		if _, err := c.FStat(name); err == nil {
			t.Errorf("%s is there after the restart", name)
		}
	}
}

// The disk is filled and its files are removed. Removing them needs no
// pass of the collector, and without one the store counts their space as
// taken: statfs has the store look for it, and reports the space.
func TestStatfsAfterRemoval(t *testing.T) {
	const filesz = 2 << 20

	tf := newTestFs(t, "9P2000.L")
	c := tf.mount()
	data := make([]byte, filesz)
	var names []string
	for i := 0; ; i++ {
		if i > testDiskSize/filesz {
			t.Fatal("the disk does not fill")
		}
		name := fmt.Sprintf("/f%d", i)
		err := tryWriteFile(c, name, data)
		if err == nil {
			err = syncFs()
		}
		if errno(err) == uint32(syscall.ENOSPC) || err == syscall.ENOSPC {
			// What was written of the file that did not fit stays.
			names = append(names, name)
			break
		}
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		names = append(names, name)
	}
	full, err := c.Statfs(c.Root)
	if err != nil || full.Bavail >= filesz/blockSize {
		t.Fatalf("statfs on the full disk: %+v, %v", full, err)
	}

	for _, name := range names {
		if err := c.FRemove(name); err != nil {
			t.Fatalf("removing %s: %v", name, err)
		}
	}

	// A pass does not sweep the segment that the store is writing
	// into, which is one of the four here; and the reserve, as large,
	// is not available.
	if st, err := c.Statfs(c.Root); err != nil || st.Bfree < st.Blocks*5/8 || st.Bavail < st.Blocks*3/8 {
		t.Errorf("statfs after the %d files that filled the disk were removed: %+v, %v", len(names), st, err)
	}
}

// Clients of both dialects work on the tree at once, while the store
// commits. Run it with -race.
func TestConcurrent(t *testing.T) {
	tf := newTestFs(t, "9P2000.L")
	mkdir(t, tf.mount(), "/shared")
	const workers, rounds = 4, 30

	var wg sync.WaitGroup
	stop, stopped := make(chan bool), make(chan bool)
	go func() {
		defer close(stopped)
		for {
			select {
			case <-stop:
				return
			default:
				if err := syncFs(); err != nil {
					t.Error(err)
					return
				}
				time.Sleep(time.Millisecond)
			}
		}
	}()

	for w := 0; w < workers; w++ {
		tf.version = dialects[w%2]
		c := tf.mount()
		wg.Add(1)
		go func(w int, c *clnt.Clnt) {
			defer wg.Done()
			dir := fmt.Sprintf("/w%d", w)
			f, err := c.FCreate(dir, ninep.DMDIR|0755, ninep.OREAD)
			if err != nil {
				t.Error(err)
				return
			}
			f.Close()
			for i := 0; i < rounds; i++ {
				name := fmt.Sprintf("%s/f%d", dir, i)
				data := []byte(strings.Repeat(name, 100))
				if err := tryWriteFile(c, name, data); err != nil {
					t.Error(err)
					return
				}
				if got, err := tryReadFile(c, name); err != nil || !bytes.Equal(got, data) {
					t.Errorf("%s: read %d bytes, %v", name, len(got), err)
					return
				}
				if _, err := tryList(c, "/shared"); err != nil {
					t.Error(err)
					return
				}
				if i%2 == 0 {
					if err := renameFile(c, dir, fmt.Sprintf("f%d", i), fmt.Sprintf("g%d", i)); err != nil {
						t.Error(err)
						return
					}
				}
				if i%3 == 0 {
					if err := tryWriteFile(c, fmt.Sprintf("/shared/w%d-%d", w, i), data); err != nil {
						t.Error(err)
						return
					}
				}
			}
		}(w, c)
	}
	wg.Wait()
	close(stop)
	<-stopped
	if t.Failed() {
		return
	}

	tf.version = "9P2000.L"
	c := tf.restart()
	for w := 0; w < workers; w++ {
		got := list(t, c, fmt.Sprintf("/w%d", w))
		if len(got) != rounds {
			t.Fatalf("/w%d holds %d files: %q", w, len(got), got)
		}
	}
	if got := list(t, c, "/shared"); len(got) != workers*((rounds+2)/3) {
		t.Fatalf("/shared holds %d files", len(got))
	}
}

// renameFile renames the file old in the directory dir to new, as the
// client's dialect does.
func renameFile(c *clnt.Clnt, dir, old, new string) error {
	fid, err := c.FWalk(dir + "/" + old)
	if err != nil {
		return err
	}
	defer c.Clunk(fid)
	if !c.Dotl {
		return c.Rename(fid, new)
	}

	dfid, err := c.FWalk(dir)
	if err != nil {
		return err
	}
	defer c.Clunk(dfid)
	return c.Lrename(fid, dfid, new)
}

// Writes, reads and changes of the mode of one file run at once. Run it
// with -race.
func TestConcurrentSameFile(t *testing.T) {
	tf := newTestFs(t, "9P2000.L")
	cw, cr, cm := tf.mount(), tf.mount(), tf.mount()
	writeFile(t, cw, "/a", nil)
	const rounds = 100

	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		f, err := cw.FOpen("/a", ninep.OWRITE|ninep.OAPPEND)
		if err != nil {
			t.Error(err)
			return
		}
		defer f.Close()
		for i := 0; i < rounds; i++ {
			if _, err := f.Writen([]byte("x"), 0); err != nil {
				t.Error(err)
				return
			}
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < rounds; i++ {
			if _, err := tryReadFile(cr, "/a"); err != nil {
				t.Error(err)
				return
			}
		}
	}()
	go func() {
		defer wg.Done()
		fid, err := cm.FWalk("/a")
		if err != nil {
			t.Error(err)
			return
		}
		defer cm.Clunk(fid)
		for i := 0; i < rounds; i++ {
			if err := cm.Setattr(fid, &ninep.SetAttr{Valid: ninep.SAMODE, Mode: uint32(0600 + i%2)}); err != nil {
				t.Error(err)
				return
			}
		}
	}()
	wg.Wait()
	if got := readFile(t, cr, "/a"); len(got) != rounds {
		t.Fatalf("read %d bytes, want %d", len(got), rounds)
	}
}

// A file's entries decode to what was encoded, whatever bytes its fields
// hold and however long its name and extension are. The head begins with
// the root and each continuation with navawi.IDInval, which is where the
// store looks for IDs.
func TestEntryEncoding(t *testing.T) {
	for _, c := range []struct {
		name, ext string
		mode      uint32
		entries   int
	}{
		{"", "", ninep.DMDIR | 0755, 1},
		{"n", "", 0644, 1},
		{strings.Repeat("n", headTail), "", 0644, 1},
		{strings.Repeat("n", headTail+1), "", 0644, 2},
		{strings.Repeat("n", headTail+contTail), "", 0644, 2},
		{strings.Repeat("n", headTail+contTail+1), "", 0644, 3},
		{strings.Repeat("\xff", 255), "", 0644, 6},
		{"link", "", ninep.DMSYMLINK | 0777, 1},
		{"link", strings.Repeat("t", headTail-6), ninep.DMSYMLINK | 0777, 1},
		{"link", strings.Repeat("t", headTail-5), ninep.DMSYMLINK | 0777, 2},
		{strings.Repeat("n", headTail-1), "", ninep.DMSYMLINK | 0777, 2}, // the length of the extension lies across two entries
		{"link", strings.Repeat("t", 4095), ninep.DMSYMLINK | 0777, 1 + (6+4095-headTail+contTail-1)/contTail},
		{"null", "c 1 3", ninep.DMDEVICE | 0666, 1},
		{"plain", "an extension that a plain file does not keep", 0644, 1},
	} {
		var fi FileInfo
		fi.Mode = c.mode
		fi.Qid = ninep.Qid{Type: uint8(c.mode >> 24), Version: 0xFFFFFFFF, Path: 0xFFFEFFFFFFFFFFFE}
		fi.Mtime = 0xFFFFFFFE
		fi.Length = 0xFEFFFFFFFFFFFFFF
		fi.Name, fi.Ext = c.name, c.ext
		fi.Uidnum, fi.Gidnum = 0xFFFFFFFE, 0xFFFFFFFF
		fi.Root = 0xFFFE01FF

		entries := encodeFileInfo(&fi)
		if len(entries) != c.entries*DirEntrySize {
			t.Fatalf("%q: %d bytes of entries, want %d entries", c.name, len(entries), c.entries)
		}
		for off := 0; off < len(entries); off += DirEntrySize {
			want := uint64(navawi.IDInval)
			if off == 0 {
				want = fi.Root
			}
			if id, _ := gint64(entries[off:]); id != want {
				t.Fatalf("%q: the entry at %d begins with the ID %#x, want %#x", c.name, off, id, want)
			}
		}

		// The entries of the next file follow, as in a directory.
		var got FileInfo
		n, err := decodeFileInfo(append(append([]byte(nil), entries...), entries...), &got)
		if err != nil || n != len(entries) {
			t.Fatalf("%q: decoded %d bytes of %d, error %v", c.name, n, len(entries), err)
		}
		want := fi
		if c.mode&extModes == 0 {
			want.Ext = ""
		}
		if got.Dir != want.Dir || got.Root != want.Root {
			t.Fatalf("decoded %+v, encoded %+v", got, want)
		}

		// A file's entries are neither fewer nor more than it needs.
		if _, err := decodeFileInfo(append(append([]byte(nil), entries...), entries[len(entries)-DirEntrySize:]...), &got); c.entries > 1 && err != errBadEntry {
			t.Fatalf("%q: decoding with a continuation too many: %v", c.name, err)
		}
		if _, err := decodeFileInfo(entries[:len(entries)-DirEntrySize], &got); err != errBadEntry {
			t.Fatalf("%q: decoding with an entry too few: %v", c.name, err)
		}
		if c.entries > 1 {
			if _, err := decodeFileInfo(entries[DirEntrySize:], &got); err != errBadEntry {
				t.Fatalf("%q: decoding from a continuation: %v", c.name, err)
			}
		}
	}

	// A continuation after a file that needs none.
	var fi FileInfo
	fi.Name = "name"
	cont := make([]byte, DirEntrySize)
	pint64(navawi.IDInval, cont)
	if _, err := decodeFileInfo(append(encodeFileInfo(&fi), cont...), &fi); err != errBadEntry {
		t.Fatalf("decoding with a continuation that nothing needs: %v", err)
	}
}

// A directory that does not start with a head entry, or is not whole
// entries long, is refused, not misread.
func TestBadDirectory(t *testing.T) {
	newTestFs(t, "9P2000.L")
	var fi FileInfo
	fi.Name = strings.Repeat("n", 100)
	entries := encodeFileInfo(&fi)
	dir, err := store.Write(0, 0, 0, len(entries)-DirEntrySize, entries[DirEntrySize:], btDir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Forget(dir)
	if _, err := FindEntry(dir, fi.Name); err != errBadEntry {
		t.Errorf("lookup in a directory of continuations: %v", err)
	}
	if _, err := readDir(dir); err != errBadEntry {
		t.Errorf("listing of a directory of continuations: %v", err)
	}

	plain, err := store.Write(0, 0, 0, 10, make([]byte, 10), navawi.BTData)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Forget(plain)
	if _, err := FindEntry(plain, fi.Name); err != errBadEntry {
		t.Errorf("lookup in a directory of 10 bytes: %v", err)
	}
	if _, err := readDir(plain); err != errBadEntry {
		t.Errorf("listing of a directory of 10 bytes: %v", err)
	}
}

// A toldDisk is a disk file that can be told of free space, and forgets
// nothing.
type toldDisk struct {
	*os.File
}

func (toldDisk) Discard(off, n int64) error {
	return nil
}

// The settings that the statistics give say whether the collector tells
// the disk of free space: with the setting it does if the disk can be
// told, and the server starts all the same if it cannot.
func TestDiscardSetting(t *testing.T) {
	conf := testConfig
	conf.Discard = true
	// The disk of a testFs is a file behind a type with no Discard.
	tf := newTestFsConf(t, "9P2000.L", conf)
	st, err := stats()
	if err != nil {
		t.Fatal(err)
	}
	if st.Config != testConfig {
		t.Errorf("on a disk that cannot be told, the settings: %+v", st.Config)
	}

	tf.stop()
	f, err := os.OpenFile(tf.path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := setup(toldDisk{f}, conf); err != nil {
		t.Fatal(err)
	}
	if st, err = stats(); err != nil {
		t.Fatal(err)
	}
	if st.Config != conf {
		t.Errorf("on a disk that can be told, the settings: %+v", st.Config)
	}
}

// The statistics count what the clients write, read and sync, and give
// the store's counters with them, so that the bytes the store wrote can
// be set against the bytes it was given. The server reports them as JSON.
func TestStats(t *testing.T) {
	tf := newTestFs(t, "9P2000.L")
	c := tf.mount()
	st, err := stats()
	if err != nil {
		t.Fatal(err)
	}
	if st.Writes != 0 || st.WrittenBytes != 0 || st.Reads != 0 || st.Syncs != 0 || st.Config != testConfig {
		t.Fatalf("a server just started: %+v", st)
	}

	const size = 300000
	data := make([]byte, size)
	rand.New(rand.NewSource(11)).Read(data)
	for i := 0; i < 4; i++ {
		writeFile(t, c, fmt.Sprintf("/f%d", i), data)
	}
	if got := readFile(t, c, "/f2"); !bytes.Equal(got, data) {
		t.Fatal("the file read differs from the file written")
	}
	syncStore(t)

	st, err = stats()
	if err != nil {
		t.Fatal(err)
	}
	if st.WrittenBytes != 4*size || st.Writes < 4 || st.ReadBytes != size || st.Reads == 0 || st.Syncs != 2 {
		t.Errorf("after 4 files of %d bytes, one read back, and 2 syncs: %d bytes in %d writes, %d bytes in %d reads, %d syncs", size, st.WrittenBytes, st.Writes, st.ReadBytes, st.Reads, st.Syncs)
	}

	// The store wrote the data, in blocks no longer than its leaves,
	// and little else.
	sc := st.Store
	if sc.DataBytes < 4*size || sc.DataBytes > 4*size+4*size/100 || sc.FragmentBytes < sc.DataBytes || sc.FragmentBytes > sc.DataBytes+sc.DataBytes/10 || sc.NodeBytes == 0 || sc.EntryBytes == 0 {
		t.Errorf("the store wrote %d bytes in fragments: %d of data, %d of entries, %d of index nodes", sc.FragmentBytes, sc.DataBytes, sc.EntryBytes, sc.NodeBytes)
	}
	if st.Space.Total == 0 || st.Space.Free+sc.FragmentBytes > st.Space.Total {
		t.Errorf("the space: %+v, with %d bytes written", st.Space, sc.FragmentBytes)
	}

	rec := httptest.NewRecorder()
	serveStats(rec, httptest.NewRequest(http.MethodGet, "/navafs/stats", nil))
	var got Stats
	if rec.Code != http.StatusOK {
		t.Fatalf("the statistics over HTTP: status %d: %s", rec.Code, rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("the statistics over HTTP: %v: %s", err, rec.Body)
	}
	if got.WrittenBytes != st.WrittenBytes || got.Store.FragmentBytes != sc.FragmentBytes || got.Config != testConfig || got.Space.Total != st.Space.Total {
		t.Errorf("the statistics over HTTP: %+v, want %+v", got, *st)
	}
}

// A countConn counts the bytes that pass through a connection.
type countConn struct {
	net.Conn
	read, written atomic.Uint64
}

func (c *countConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	c.read.Add(uint64(n))
	return n, err
}

func (c *countConn) Write(b []byte) (int, error) {
	n, err := c.Conn.Write(b)
	c.written.Add(uint64(n))
	return n, err
}

// The server counts the requests that it begins and those that it
// answers, with their bytes. Once the client has its answers, as many are
// answered as were begun, and the bytes are those that passed through the
// connection, whether a request succeeded or failed.
func TestRequestCounters(t *testing.T) {
	tf := newTestFs(t, "9P2000.L")
	sc, cc := net.Pipe()
	fs.NewConn(sc)
	conn := &countConn{Conn: cc}
	c, err := clnt.MountConnVersion(conn, "", 8192, ninep.OsUsers.Uid2User(os.Geteuid()), tf.version)
	if err != nil {
		t.Fatal(err)
	}
	tf.clients = append(tf.clients, c)

	data := make([]byte, 100000)
	rand.New(rand.NewSource(12)).Read(data)
	writeFile(t, c, "/f", data)
	if got := readFile(t, c, "/f"); !bytes.Equal(got, data) {
		t.Fatal("the file read differs from the file written")
	}
	if _, err := c.FWalk("/missing"); err == nil {
		t.Fatal("a walk to a file that does not exist succeeded")
	}

	st, err := stats()
	if err != nil {
		t.Fatal(err)
	}
	if st.Requests < 4 || st.Answered != st.Requests || st.RequestBytes != conn.written.Load() || st.ReplyBytes != conn.read.Load() {
		t.Errorf("%d requests begun and %d answered, %d bytes of requests and %d of answers; the client sent %d bytes and received %d",
			st.Requests, st.Answered, st.RequestBytes, st.ReplyBytes, conn.written.Load(), conn.read.Load())
	}
}

// The server writes the stacks of its goroutines: the one that asks is
// among them.
func TestGoroutines(t *testing.T) {
	rec := httptest.NewRecorder()
	serveGoroutines(rec, httptest.NewRequest(http.MethodGet, "/navafs/goroutines", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "TestGoroutines") {
		t.Errorf("the goroutines over HTTP: status %d: %s", rec.Code, rec.Body)
	}
}

// The server reports how the files under a path lie on the disk: a file
// written alone is in one piece, and two written in turns are not.
func TestExtents(t *testing.T) {
	conf := testConfig
	conf.Maxdatablocksz = minLeaf
	tf := newTestFsConf(t, "9P2000.L", conf)
	c := tf.mount()
	get := func(path string) (*navawi.Extents, int) {
		t.Helper()
		rec := httptest.NewRecorder()
		serveExtents(rec, httptest.NewRequest(http.MethodGet, "/navafs/extents?path="+path, nil))
		if rec.Code != http.StatusOK {
			return nil, rec.Code
		}
		e := new(navawi.Extents)
		if err := json.Unmarshal(rec.Body.Bytes(), e); err != nil {
			t.Fatalf("the extents of %q: %v: %s", path, err, rec.Body)
		}
		return e, rec.Code
	}

	const leaves = 20
	mkdir(t, c, "/a")
	mkdir(t, c, "/b")
	writeFile(t, c, "/a/one", []byte("a file of one leaf"))
	writeFile(t, c, "/a/big", bytes.Repeat([]byte{1}, leaves*minLeaf))
	var turns [2]*clnt.File
	for i := range turns {
		f, err := c.FCreate(fmt.Sprintf("/b/turn%d", i), 0644, ninep.OWRITE)
		if err != nil {
			t.Fatal(err)
		}
		turns[i] = f
	}
	for off := 0; off < leaves; off++ {
		for i, f := range turns {
			if _, err := f.Writen(bytes.Repeat([]byte{byte(2 + i)}, minLeaf), uint64(off*minLeaf)); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, f := range turns {
		f.Close()
	}

	e, _ := get("/a")
	if e == nil || e.All.Files != 2 || e.All.Leaves != leaves+1 || e.All.Extents != 2 || e.All.Bytes < leaves*minLeaf ||
		e.Long.Files != 1 || e.Long.Leaves != leaves || e.Long.Extents != 1 {
		t.Errorf("two files written one after the other: %+v", e)
	}
	e, _ = get("/b")
	if e == nil || e.All.Files != 2 || e.All.Leaves != 2*leaves || e.All.Extents < leaves || e.Long != e.All {
		t.Errorf("two files written in turns: %+v", e)
	} else {
		// a gap for each extent that another of its file follows
		gaps := e.Back
		for _, n := range e.Gaps {
			gaps += n
		}
		if gaps != e.All.Extents-e.All.Files {
			t.Errorf("two files written in turns: %d gaps, %+v", gaps, e)
		}
	}
	if e, _ = get("/a/big"); e == nil || e.All.Files != 1 || e.All.Extents != 1 {
		t.Errorf("a file by its path: %+v", e)
	}
	for _, path := range []string{"", "/"} {
		if e, _ = get(path); e == nil || e.All.Files != 4 || e.Long.Files != 3 {
			t.Errorf("the file system, by the path %q: %+v", path, e)
		}
	}
	for _, path := range []string{"/none", "/a/none", "/a/one/under"} {
		if e, code := get(path); code != http.StatusNotFound {
			t.Errorf("the extents of %q: status %d, %+v", path, code, e)
		}
	}

	// The measurement committed the file system.
	c = tf.crash()
	if got, err := tryReadFile(c, "/b/turn1"); err != nil || !bytes.Equal(got, bytes.Repeat([]byte{3}, leaves*minLeaf)) {
		t.Errorf("a file that was measured, after a crash: %d bytes, %v", len(got), err)
	}
}

// The file system works with index nodes of the sizes that the -node flag
// allows, the store writes no node longer than the flag says, and a disk
// written with one size is served with another.
func TestNodeSizes(t *testing.T) {
	const leaves = 300
	sizes := []int{minNode, 1024, maxNode}
	for i, node := range sizes {
		t.Run(fmt.Sprint(node), func(t *testing.T) {
			conf := testConfig
			conf.Maxdatablocksz = minLeaf
			conf.Maxblocksz = node
			tf := newTestFsConf(t, "9P2000.L", conf)
			c := tf.mount()
			rnd := rand.New(rand.NewSource(int64(node)))
			want := map[string][]byte{}
			mkdir(t, c, "/d")
			big := make([]byte, leaves*minLeaf)
			rnd.Read(big)
			writeFile(t, c, "/d/big", big)
			want["/d/big"] = big

			// A directory of many entries.
			for i := 0; i < 300; i++ {
				name := fmt.Sprintf("/d/a name long enough to need a continuation, number %d", i)
				writeFile(t, c, name, []byte{byte(i)})
				want[name] = []byte{byte(i)}
			}
			syncStore(t)

			// change writes pages of the large file in place, each made
			// durable by itself.
			change := func() {
				t.Helper()
				f, err := c.FOpen("/d/big", ninep.OWRITE)
				if err != nil {
					t.Fatal(err)
				}
				defer f.Close()
				for i := 0; i < 20; i++ {
					page := make([]byte, minLeaf)
					rnd.Read(page)
					off := rnd.Intn(leaves) * minLeaf
					if _, err := f.Writen(page, uint64(off)); err != nil {
						t.Fatal(err)
					}
					copy(want["/d/big"][off:], page)
					syncStore(t)
				}
			}
			check := func(when string) {
				t.Helper()
				for name, data := range want {
					if got := readFile(t, c, name); !bytes.Equal(got, data) {
						t.Fatalf("%s: %s: %d bytes that differ from the %d written", when, name, len(got), len(data))
					}
				}
			}
			change()
			check("before a restart")

			st, err := stats()
			if err != nil {
				t.Fatal(err)
			}
			if st.Config.Maxblocksz != node {
				t.Errorf("the store has index nodes of %d bytes", st.Config.Maxblocksz)
			}

			// The nodes above the leaves of the large file hold no more
			// entries than a node may: were they any longer, the blocks
			// would be fewer than the counters show.
			if most := node / navawi.BTEntrySize; st.Store.Blocks < uint64(leaves+leaves/most) {
				t.Errorf("the store wrote %d blocks", st.Store.Blocks)
			}

			// A page made durable costs its node above it, which is no
			// longer than the flag says, and the nodes above that.
			before := st.Store.NodeBytes
			change()
			if st, err = stats(); err != nil {
				t.Fatal(err)
			}
			if perPage := (st.Store.NodeBytes - before) / 20; perPage > 2*uint64(node)+1024 {
				t.Errorf("a durable page cost %d bytes of index nodes", perPage)
			}

			// served with the next of the sizes
			tf.stop()
			tf.conf.Maxblocksz = sizes[(i+1)%len(sizes)]
			tf.start()
			c = tf.mount()
			check("after a restart with nodes of another size")
			change()
			check("after changes with nodes of another size")
			c = tf.restart()
			check("after a second restart")
		})
	}
}

// The file system works with leaves of the sizes that the -leaf flag
// allows, and the store writes no data block longer than a leaf.
func TestLeafSizes(t *testing.T) {
	for _, leaf := range []int{minLeaf, 16384, maxLeaf} {
		t.Run(fmt.Sprint(leaf), func(t *testing.T) {
			conf := testConfig
			conf.Maxdatablocksz = leaf
			tf := newTestFsConf(t, "9P2000.L", conf)
			c := tf.mount()
			rnd := rand.New(rand.NewSource(int64(leaf)))
			want := map[string][]byte{}
			mkdir(t, c, "/d")
			for i, size := range []int{0, 1, leaf - 1, leaf, leaf + 1, 3*leaf + 17, 20 * leaf} {
				data := make([]byte, size)
				rnd.Read(data)
				name := fmt.Sprintf("/d/file%d", i)
				writeFile(t, c, name, data)
				want[name] = data
			}

			// Changes in place, across the boundaries of leaves.
			f, err := c.FOpen("/d/file6", ninep.OWRITE)
			if err != nil {
				t.Fatal(err)
			}
			for i := 0; i < 20; i++ {
				chunk := make([]byte, 1+rnd.Intn(2*leaf))
				rnd.Read(chunk)
				off := rnd.Intn(20*leaf - len(chunk))
				if _, err := f.Writen(chunk, uint64(off)); err != nil {
					t.Fatal(err)
				}
				copy(want["/d/file6"][off:], chunk)
			}
			f.Close()

			// A directory of many entries.
			for i := 0; i < 300; i++ {
				name := fmt.Sprintf("/d/a name long enough to need a continuation, number %d", i)
				writeFile(t, c, name, []byte{byte(i)})
				want[name] = []byte{byte(i)}
			}
			syncStore(t)
			check := func(when string) {
				t.Helper()
				for name, data := range want {
					if got := readFile(t, c, name); !bytes.Equal(got, data) {
						t.Fatalf("%s: %s: %d bytes that differ from the %d written", when, name, len(got), len(data))
					}
				}
			}
			check("before a restart")

			st, err := stats()
			if err != nil {
				t.Fatal(err)
			}
			if st.Config.Maxdatablocksz != leaf {
				t.Errorf("the store has leaves of %d bytes", st.Config.Maxdatablocksz)
			}

			// The largest file has 20 full leaves at the least: were
			// its blocks any longer, they would be fewer than the
			// counters show.
			if st.Store.Blocks < 20+300 {
				t.Errorf("the store wrote %d blocks", st.Store.Blocks)
			}
			c = tf.restart()
			check("after a restart")
		})
	}
}
