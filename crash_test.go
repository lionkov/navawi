package navawi

import (
	"bytes"
	"flag"
	"fmt"
	"math/rand"
	"syscall"
	"testing"
)

// The super file is one entry that names the current version of a table
// file: table[8] generation[8]. The store's root table names it, under
// superName, which is how an application finds it after a crash.
const (
	btTestSuper = BTEntry1
	superName   = "crash test"
)

var crashSeed = flag.Int64("crashseed", 1, "seed for the workload of TestCrash")

// The table file names the data file in each of its entries. The file is
// four leaves long, so that a crash can find some of its leaves on the
// disk and not the others.
const (
	tableEntry = 48
	tableLen   = 1536
)

var btTestTable = EntryType(tableEntry)

// tableData returns the content of a table file that names root.
func tableData(root uint64) []byte {
	buf := bytes.Repeat([]byte{0xee}, tableLen)
	for off := 0; off < tableLen; off += tableEntry {
		pint64(root, buf[off:])
	}
	return buf
}

// tableRoot returns the data file that the table file content names, or
// an error if its entries differ.
func tableRoot(content []byte) (uint64, error) {
	if len(content) != tableLen {
		return 0, fmt.Errorf("table file of %d bytes", len(content))
	}

	root, _ := gint64(content)
	for off := 0; off < tableLen; off += tableEntry {
		if id, _ := gint64(content[off:]); id != root {
			return 0, fmt.Errorf("table file names %d at 0 and %d at %d", root, id, off)
		}
	}
	return root, nil
}

// splice is the model of Store.Write: it returns f with the bytes from
// start to end replaced by count bytes, which are data followed by zeros.
func splice(f []byte, start, end uint64, count int, data []byte) []byte {
	var nf []byte

	if start < uint64(len(f)) {
		nf = append(nf, f[:start]...)
	} else {
		nf = append(nf, f...)
		nf = append(nf, make([]byte, start-uint64(len(f)))...)
	}

	nf = append(nf, data...)
	nf = append(nf, make([]byte, count-len(data))...)
	if end < uint64(len(f)) {
		nf = append(nf, f[end:]...)
	}

	return nf
}

// crashFile is a data file, the table file that names it, and the super
// file that names the table file.
type crashFile struct {
	st      *Store
	gen     uint64
	root    uint64 // data file
	table   uint64 // table file
	super   uint64 // super file
	supersz uint64
	content []byte
}

// update replaces a range of the data file and writes a table file and a
// super file for the new generation.
func (f *crashFile) update(start, end uint64, count int, data []byte) error {
	var buf [16]byte

	st := f.st
	root, err := st.Write(f.root, start, end, count, data, BTData)
	if err != nil {
		return err
	}

	tablesz := uint64(0)
	if f.table != 0 {
		tablesz = tableLen
	}

	tbuf := tableData(root)
	table, err := st.Write(f.table, 0, tablesz, len(tbuf), tbuf, btTestTable)
	if err != nil {
		return err
	}

	f.gen++
	p := pint64(table, buf[:])
	pint64(f.gen, p)
	super, err := st.Write(f.super, 0, f.supersz, len(buf), buf[:], btTestSuper)
	if err != nil {
		return err
	}

	if err = st.SetRoot(superName, super); err != nil {
		return err
	}

	// The new super file keeps the new table file, which keeps the new
	// data file. Each old file stays live until here, because its ID was
	// in use.
	for _, old := range []uint64{f.root, f.table, f.super} {
		if old != 0 {
			if err = st.Forget(old); err != nil {
				return err
			}
		}
	}

	f.root = root
	f.table = table
	f.super = super
	f.supersz = uint64(len(buf))
	f.content = splice(f.content, start, end, count, data)
	return nil
}

// randomUpdate makes a random change that keeps the file under maxsize.
func (f *crashFile) randomUpdate(rnd *rand.Rand, maxsize int) error {
	const maxop = 2048

	start := uint64(rnd.Intn(len(f.content) + maxop/2))
	end := start + uint64(rnd.Intn(maxop))
	count := rnd.Intn(maxop)
	if len(f.content) > maxsize {
		count = 0
	}

	// data shorter than count leaves a hole
	data := make([]byte, rnd.Intn(count+1))
	rnd.Read(data)
	if rnd.Intn(8) == 0 {
		data = nil
	}

	return f.update(start, end, count, data)
}

// randomAppend adds up to 300 bytes at the end of the file.
func (f *crashFile) randomAppend(rnd *rand.Rand) error {
	data := make([]byte, 1+rnd.Intn(300))
	rnd.Read(data)
	end := uint64(len(f.content))
	return f.update(end, end+uint64(len(data)), len(data), data)
}

// Small files beside the data file, each under its own name, are written
// and removed as the workload goes. Those written together lie together
// on the disk, and the removal of one among the others leaves a small
// free block, which later commits write into: a pebble is two leaves and
// a node, more than a full leaf and less than a large free block. A
// pebble has the content that its number gives, so that a store which
// recovers can be checked: each pebble is there whole, or not at all.
const npebbles = 48

func pebbleName(i int) string { return fmt.Sprintf("pebble %d", i) }

func pebbleData(i int) []byte {
	return bytes.Repeat([]byte{byte(i + 1)}, 520+i*53%380)
}

// togglePebble writes pebble i if it is not there, and removes it if it
// is. there tells which are.
func togglePebble(st *Store, i int, there []bool) error {
	if there[i] {
		if err := st.SetRoot(pebbleName(i), IDNull); err != nil {
			return err
		}
	} else {
		data := pebbleData(i)
		root, err := st.Write(0, 0, 0, len(data), data, BTData)
		if err != nil {
			return err
		}

		err = st.SetRoot(pebbleName(i), root)
		if ferr := st.Forget(root); err == nil {
			err = ferr
		}
		if err != nil {
			return err
		}
	}

	there[i] = !there[i]
	return nil
}

// layPebbles writes every pebble and makes them durable, and then a file
// that leads the chain out of their segment, which the collector does
// not sweep while the chain ends there. It removes that file and every
// second pebble, and has the collector list the small free blocks that
// those leave among the others. A second file then takes most of the
// large free blocks that the allocator comes to before those of the
// pebbles' segment, so that the workload soon writes among the pebbles.
func layPebbles(st *Store, there []bool) error {
	filler := func() error {
		data := make([]byte, testConfig.Segmentsz)
		root, err := st.Write(0, 0, 0, len(data), data, BTData)
		if err == nil {
			err = st.Sync(root)
		}
		if err == nil {
			err = st.Forget(root)
		}
		return err
	}

	for i := range there {
		if err := togglePebble(st, i, there); err != nil {
			return err
		}
	}
	if err := st.bc.Commit(1); err != nil {
		return err
	}
	if err := filler(); err != nil {
		return err
	}

	for i := 0; i < len(there); i += 2 {
		if err := togglePebble(st, i, there); err != nil {
			return err
		}
	}
	if err := st.bc.Commit(1); err != nil {
		return err
	}
	if _, err := st.Collect(); err != nil {
		return err
	}
	return filler()
}

// checkPebbles checks that every pebble the store names has its content.
func checkPebbles(st *Store) error {
	for i := 0; i < npebbles; i++ {
		root, err := st.Root(pebbleName(i))
		if err == syscall.ENOENT {
			continue
		} else if err != nil {
			return fmt.Errorf("pebble %d: Root: %v", i, err)
		}

		got, err := readFile(st, root)
		if ferr := st.Forget(root); err == nil {
			err = ferr
		}
		if err != nil || !bytes.Equal(got, pebbleData(i)) {
			return fmt.Errorf("pebble %d: %d bytes, error %v", i, len(got), err)
		}
	}
	return nil
}

// openCrashFile finds the super file that the store's root table names and
// checks the data file that it names. The file has generation 0 if the
// store has no super file.
func openCrashFile(st *Store) (*crashFile, error) {
	var buf [16]byte

	f := &crashFile{st: st}
	super, err := st.Root(superName)
	if err == syscall.ENOENT {
		return f, nil
	} else if err != nil {
		return nil, fmt.Errorf("Root: %v", err)
	}

	n, err, _ := st.Read(super, 0, buf[:], true)
	if err != nil || n != len(buf) {
		return nil, fmt.Errorf("super file %d: read %d bytes, error %v", super, n, err)
	}

	// The store holds a file for whoever takes its ID out of an entry.
	f.super = super
	f.supersz = uint64(len(buf))
	f.gen, _ = gint64(buf[8:])
	if f.table, err = st.Ref(super, 0); err != nil {
		return nil, fmt.Errorf("generation %d: Ref: %v", f.gen, err)
	}

	table, err := readFile(st, f.table)
	if err != nil {
		return nil, fmt.Errorf("generation %d, table file %d: %v", f.gen, f.table, err)
	}

	if _, err = tableRoot(table); err != nil {
		return nil, fmt.Errorf("generation %d: %v", f.gen, err)
	}

	if f.root, err = st.Ref(f.table, 0); err != nil {
		return nil, fmt.Errorf("generation %d: Ref: %v", f.gen, err)
	}

	f.content, err = readFile(st, f.root)
	if err != nil {
		return nil, fmt.Errorf("generation %d, data file %d: %v", f.gen, f.root, err)
	}
	return f, nil
}

// A syncPoint records that Sync had reported the generation durable by the
// time the disk had taken nwrites writes.
type syncPoint struct {
	nwrites int
	gen     uint64
}

// crashStates builds the states in which a crash could leave a disk that
// had the content initial and then took the writes, and calls check with
// each. dsyncs has the number of writes that each sync of the disk made
// durable. The argument n of check is the number of writes that had
// started before the crash; what describes the state.
//
// For a crash during each write, the states are: the earlier writes
// complete; the write cut after a few bytes, or torn at random; and every
// combination of the writes that were not yet durable, each of them lost,
// torn, or complete. The torn states are left out unless torn is set.
func crashStates(initial []byte, writes []diskWrite, dsyncs []int, torn bool, rnd *rand.Rand, check func(what string, n int, state []byte) bool) {
	// base holds the first i writes.
	base := append([]byte(nil), initial...)
	state := make([]byte, len(initial))
	nsynced := 0 // number of the first i writes that are durable
	for i := 0; i <= len(writes); i++ {
		for len(dsyncs) > 0 && dsyncs[0] <= i {
			nsynced = dsyncs[0]
			dsyncs = dsyncs[1:]
		}

		copy(state, base)
		if !check("writes complete", i, state) || i == len(writes) {
			return
		}

		w := writes[i]
		if torn {
			// the short cuts go through the header of a fragment
			for _, n := range []int{4, 8, 12, len(w.data) - 1} {
				if n >= len(w.data) {
					continue
				}

				copy(state, base)
				copy(state[w.off:], w.data[:n])
				if !check(fmt.Sprintf("%d bytes of %d written", n, len(w.data)), i, state) {
					return
				}
			}

			copy(state, base)
			tear(state, w, rnd)
			if !check("write torn", i, state) {
				return
			}
		}

		// Digit j of set, in base 3, tells what became of unsynced
		// write j: 0 lost, 1 complete, 2 torn. Every set is tried if
		// the writes are few. A sweep of the collector makes many
		// writes before it syncs; of their sets, a sample.
		const sample = 12
		unsynced := writes[nsynced : i+1]
		nsets := 1
		for range unsynced {
			nsets *= 3
		}

		if len(unsynced) > 3 {
			nsets = sample
		}

		pick := rnd
		if pick == nil {
			pick = rand.New(rand.NewSource(int64(i)))
		}

	sets:
		for set := 0; set < nsets; set++ {
			copy(state, initial)
			for _, w := range writes[:nsynced] {
				copy(state[w.off:], w.data)
			}

			what := ""
			for j, n := 0, set; j < len(unsynced); j, n = j+1, n/3 {
				w := unsynced[j]
				if len(unsynced) > 3 {
					n = pick.Intn(3)
				}

				switch n % 3 {
				case 0:
					what += " lost"
				case 1:
					what += " complete"
					copy(state[w.off:], w.data)
				case 2:
					if !torn {
						continue sets
					}

					what += " torn"
					tear(state, w, rnd)
				}
			}

			if !check("unsynced writes:"+what, i, state) {
				return
			}
		}

		copy(base[w.off:], w.data)
	}
}

// mingen returns the last generation that Sync had reported durable
// before write n started.
func mingen(syncs []syncPoint, n int) uint64 {
	gen := uint64(0)
	for _, s := range syncs {
		if s.nwrites <= n {
			gen = s.gen
		}
	}

	return gen
}

// checkCrash opens a store on a disk with the specified content, as after
// a crash, and checks that
//   - the store opens;
//   - it has a generation of the file not older than min, the last one
//     that Sync reported durable;
//   - the file has the content that it had in that generation.
//
// If again is set, checkCrash goes on to check that the store takes new
// writes, enough to fill the active segment; that the newest generation
// survives closing the store; and that the store recovers from a crash
// at any of the writes made here, recovery's own among them.
func checkCrash(data []byte, min uint64, contents [][]byte, again bool) error {
	var initial []byte

	if again {
		initial = append([]byte(nil), data...)
	}

	d := &memDisk{data: data}
	st, err := OpenDisk(d, testConfig)
	if err != nil {
		return fmt.Errorf("open: %v", err)
	}

	f, err := openCrashFile(st)
	if err != nil {
		st.Close()
		return err
	}

	if f.gen < min || f.gen >= uint64(len(contents)) {
		st.Close()
		return fmt.Errorf("generation %d, expected %d to %d", f.gen, min, len(contents)-1)
	}

	// Whatever the crash left of a sweep, of a taken segment or of a
	// fragment, no free block covers a block of the files.
	if _, err = checkFree(st, true); err != nil {
		st.Close()
		return fmt.Errorf("generation %d: %v", f.gen, err)
	}

	if !bytes.Equal(f.content, contents[f.gen]) {
		st.Close()
		return fmt.Errorf("generation %d: wrong content", f.gen)
	}

	if err = checkPebbles(st); err != nil {
		st.Close()
		return fmt.Errorf("generation %d: %v", f.gen, err)
	}

	if !again {
		return st.Close()
	}

	syncs := []syncPoint{{0, f.gen}}
	err = f.update(100, 200, 300, bytes.Repeat([]byte{0xa5}, 250))
	if err == nil {
		err = st.Sync(f.super)
	}

	// Move the log to the next segment. If the crash left a fragment
	// there, the fragment must not come back as the newest data.
	if err == nil {
		var fill uint64

		syncs = append(syncs, syncPoint{len(d.writes), f.gen})
		data := make([]byte, testConfig.Segmentsz)
		fill, err = st.Write(0, 0, 0, len(data), data, BTData)
		if err == nil {
			err = st.Sync(fill)
		}
	}

	if err != nil {
		st.Close()
		return fmt.Errorf("write after recovery: %v", err)
	}

	if err = st.Close(); err != nil {
		return fmt.Errorf("close after recovery: %v", err)
	}

	// The generations after f.gen-1 were lost in the crash; f.gen is new.
	contents = append(contents[:f.gen:f.gen], f.content)
	err = checkCrash(append([]byte(nil), d.data...), f.gen, contents, false)
	if err != nil {
		return fmt.Errorf("second open: %v", err)
	}

	crashStates(initial, d.writes, d.syncs, false, nil, func(what string, n int, state []byte) bool {
		err = checkCrash(state, mingen(syncs, n), contents, false)
		if err != nil {
			err = fmt.Errorf("second crash at write %d of %d, %s: %v", n, len(d.writes), what, err)
		}

		return err == nil
	})

	return err
}

// TestCrash runs a workload, then crashes it at every write and checks
// the store that recovers.
func TestCrash(t *testing.T) {
	gens := 500
	if testing.Short() {
		gens = 50
	}
	crashTest(t, gens, 5, false, false, testConfig)
}

// TestCrashCut is TestCrash with a shorter workload whose writes cut the
// leaves of the data file: pieces of leaves are left as leaves of their
// own, and committed leaves beside the data stay where they are, with
// their entries in index nodes that are written again.
func TestCrashCut(t *testing.T) {
	gens := 200
	if testing.Short() {
		gens = 30
	}
	conf := testConfig
	conf.Mincutsz = conf.Maxdatablocksz / 4
	crashTest(t, gens, 5, false, false, conf)
}

// TestCrashAppend is TestCrashCut with a workload in which half of the
// changes to the data file add bytes at its end: a committed last leaf
// stays where it is, with its entry in an index node that is written
// again, and the bytes go into a leaf after it.
func TestCrashAppend(t *testing.T) {
	gens := 200
	if testing.Short() {
		gens = 60
	}
	conf := testConfig
	conf.Mincutsz = conf.Maxdatablocksz / 4
	crashTest(t, gens, 5, false, true, conf)
}

// TestCrashDiscard is TestCrash with a shorter workload and a store that
// tells the disk of the free blocks its passes list. The disk makes
// garbage of what it is told of, and a crash keeps a discard, loses it or
// tears it, as it does a write.
func TestCrashDiscard(t *testing.T) {
	gens := 200
	if testing.Short() {
		gens = 100
	}
	conf := testConfig
	conf.Discard = true
	crashTest(t, gens, 5, false, false, conf)
}

// TestCrashFitted is TestCrash with a shorter workload that writes and
// removes small files beside the data file, so that commits write into
// small free blocks: the chain leads into them and out of them, the
// lists hold them, and the allocator holds and lets go of them.
func TestCrashFitted(t *testing.T) {
	gens := 100
	if testing.Short() {
		gens = 20
	}
	crashTest(t, gens, 3, true, false, testConfig)
}

// TestCrashKeptEnd crashes, at every write, an allocator whose chain goes
// into what it kept of a free block, from there into what it kept of
// another, and on to a large one, as in TestFitKeepsEnd. What the
// allocator kept is on no list. The allocator that opens the disk finds
// the end of the chain no earlier than the last fragment that was
// durable, at the place that the fragment before it named; no list has a
// free block that a fragment was written into; and the chain goes on.
func TestCrashKeptEnd(t *testing.T) {
	d := fitDisk(t, 3, fitLists())
	initial := append([]byte(nil), d.data...)
	nformat := len(d.writes)
	sm := fitManager(t, d)

	// Where each fragment goes, by its number; and the number of the
	// fragment to come after each step, with the writes made by then.
	// A step returns when its fragment is durable.
	type step struct {
		nwrites int
		number  uint64
	}
	tips := map[uint64]uint64{sm.number: sm.tip}
	var steps []step
	alloc := func(size uint32, want uint64, number uint64) *Fragment {
		t.Helper()
		frag := fitAlloc(t, sm, size, want, number)
		tips[sm.number] = sm.tip
		steps = append(steps, step{len(d.writes) - nformat, sm.number})
		return frag
	}
	commit := func(frag *Fragment, size, next uint32) {
		t.Helper()
		fitCommit(t, sm, frag, size, next)
		tips[sm.number] = sm.tip
		steps = append(steps, step{len(d.writes) - nformat, sm.number})
	}

	endC := fitC.start + uint64(fragmentSize(300))
	endH := fitH.start + uint64(fragmentSize(600))
	frag := alloc(100, fitA.start, 2)
	commit(frag, 100, 500)
	frag = alloc(500, fitB.start, 3)
	commit(frag, 500, 300)
	frag = alloc(300, fitC.start, 4)
	commit(frag, 300, 600)
	frag = alloc(600, fitH.start, 5)
	commit(frag, 600, 500)
	frag = alloc(500, endC, 6)
	commit(frag, 500, 200)
	frag = alloc(200, endH, 7)
	commit(frag, 200, 0)
	if sm.tip != fitE.start {
		t.Fatalf("the chain ends at %d; want it in the largest free block, at %d", sm.tip, fitE.start)
	}
	last := sm.number

	writes := d.writes[nformat:]
	var dsyncs []int
	for _, n := range d.syncs {
		if n >= nformat {
			dsyncs = append(dsyncs, n-nformat)
		}
	}

	ncrashes := 0
	rnd := rand.New(rand.NewSource(*crashSeed))
	crashStates(initial, writes, dsyncs, true, rnd, func(what string, n int, state []byte) bool {
		ncrashes++
		cd := &memDisk{data: append([]byte(nil), state...)}
		fail := func(format string, args ...interface{}) bool {
			t.Errorf("crash at write %d of %d, %s: %s", n, len(writes), what, fmt.Sprintf(format, args...))
			return false
		}

		csm, err := NewSegmentManager(NewDiskCache(cd, 4096, 16), cd, fitGap, fitFloor)
		if err != nil {
			return fail("%v", err)
		}

		min := uint64(1)
		for _, s := range steps {
			if s.nwrites <= n {
				min = s.number
			}
		}
		if csm.number < min || csm.number > last || csm.tip != tips[csm.number] {
			return fail("the chain ends at %d with fragment %d; fragment %d was durable, and that one goes at %d", csm.tip, csm.number, min-1, tips[csm.number])
		}

		// The fragments whose writes had begun, whole or torn.
		var frags []extent
		for i, w := range writes {
			if magic, _ := gint32(w.data); i <= n && magic == FGMagic {
				frags = append(frags, extent{uint64(w.off), uint64(w.off) + uint64(len(w.data))})
			}
		}
		for seg := uint64(0); seg < 3; seg++ {
			first, _, _, err := readList(csm.dc, seg*fitSeg)
			if err != nil {
				return fail("%v", err)
			}
			blocks, err := csm.readFreeBlocks(seg*fitSeg, first)
			if err != nil {
				return fail("%v", err)
			}
			for _, e := range blocks {
				for _, f := range frags {
					if f.start < e.end && e.start < f.end {
						return fail("the list of segment %d has the free block %v, and a fragment was written at %v", seg, e, f)
					}
				}
			}
		}

		// The chain goes on, and a mount follows it.
		cfrag, err := csm.AllocFragment(100, 100)
		if err == nil {
			err = csm.CommitFragment(cfrag, 100, IDNull, 0)
		}
		if err != nil {
			return fail("a fragment after the crash: %v", err)
		}
		again, err := NewSegmentManager(NewDiskCache(cd, 4096, 16), cd, fitGap, fitFloor)
		if err != nil || again.number != csm.number || again.tip != csm.tip {
			return fail("after a fragment more and a mount the chain ends at %d with fragment %d, error %v; it ended at %d with %d", again.tip, again.number, err, csm.tip, csm.number)
		}
		return true
	})

	t.Logf("%d disk writes, %d crashes", len(writes), ncrashes)
}

// crashTest runs a workload of gens generations of the data file on a
// disk of nseg segments, in a store of the configuration conf, with the
// pebbles beside it if pebbled is set, and with half of the changes to
// the file made at its end if appends is set, then crashes it at every
// write and checks the store that recovers.
func crashTest(t *testing.T, gens, nseg int, pebbled, appends bool, conf Config) {
	// The disk is small enough for the workload to write over it more
	// than once, into the space that the collector finds.
	const maxsize = 12 * 1024
	disksz := nseg * 64 * 1024

	rnd := rand.New(rand.NewSource(*crashSeed))
	st, d := newTestStore(t, disksz, conf)
	initial := append([]byte(nil), d.data...)
	nformat := len(d.writes)

	var syncs []syncPoint
	f, err := openCrashFile(st)
	if err != nil {
		t.Fatal(err)
	}

	contents := [][]byte{nil}

	// commitInPass makes the next pass of the collector meet a commit
	// in the middle of its sweep: after the pass has written the
	// header of its nth free block, the file is updated and synced,
	// if there is room for that without the collector, which the
	// commit would otherwise wait for. The sync makes durable the
	// free headers written so far, and not the rest of the sweep.
	inPass := 0
	commitInPass := func(n int) {
		d.Lock()
		defer d.Unlock()
		d.wrote = func(p []byte) {
			if magic, _ := gint32(p); len(p) != FBHeaderSize || magic != FBMagic {
				return
			}
			if n--; n != 0 {
				return
			}

			st.bc.Lock()
			room, ucsize := st.bc.room(), uint64(st.bc.ucsize)
			st.bc.Unlock()
			st.sm.Lock()
			held := uint64(0)
			for _, e := range heldBlocks(st.sm) {
				if size := e.end - e.start; size > 1024 {
					held += size - 1024
				}
			}
			st.sm.Unlock()
			if room < 4*maxsize || held < ucsize+4*maxsize {
				return
			}

			if err := f.randomUpdate(rnd, maxsize); err != nil {
				t.Fatalf("generation %d, in a pass: %v", f.gen, err)
			}
			contents = append(contents, f.content)
			if err := st.Sync(f.super); err != nil {
				t.Fatalf("generation %d, in a pass: Sync: %v", f.gen, err)
			}
			syncs = append(syncs, syncPoint{len(d.writes) - nformat, f.gen})
			inPass++
		}
	}

	pebbles := make([]bool, npebbles)
	if pebbled {
		if err = layPebbles(st, pebbles); err != nil {
			t.Fatalf("pebbles: %v", err)
		}
	}

	for i := 0; i < gens; i++ {
		if appends && len(f.content) <= maxsize && rnd.Intn(2) == 0 {
			err = f.randomAppend(rnd)
		} else {
			err = f.randomUpdate(rnd, maxsize)
		}
		if err != nil {
			t.Fatalf("generation %d: %v", f.gen, err)
		}

		contents = append(contents, f.content)
		if pebbled && rnd.Intn(2) == 0 {
			if err = togglePebble(st, rnd.Intn(npebbles), pebbles); err != nil {
				t.Fatalf("generation %d: pebbles: %v", f.gen, err)
			}
		}
		if rnd.Intn(4) == 0 {
			if err = st.Sync(f.super); err != nil {
				t.Fatalf("generation %d: Sync: %v", f.gen, err)
			}

			syncs = append(syncs, syncPoint{len(d.writes) - nformat, f.gen})
		}

		// A pass of the collector now and then, besides those that
		// a commit asks for when it finds no free block.
		if rnd.Intn(40) == 0 {
			commitInPass(1 + rnd.Intn(3))
			if _, err = st.Collect(); err != nil {
				t.Fatalf("generation %d: Collect: %v", f.gen, err)
			}

			d.Lock()
			d.wrote = nil
			d.Unlock()
		}
	}

	st.gc.Lock()
	passes := st.passes
	st.gc.Unlock()
	if err = st.Close(); err != nil {
		t.Fatal(err)
	}

	writes := d.writes[nformat:]
	dsyncs := make([]int, 0, len(d.syncs))
	for _, n := range d.syncs {
		if n >= nformat {
			dsyncs = append(dsyncs, n-nformat)
		}
	}

	t.Logf("%d generations, %d Syncs, %d disk writes, %d disk syncs, %d fragments, %d of them in small free blocks, %d passes of the collector, %d of them with a commit in the sweep",
		gens, len(syncs), len(writes), len(dsyncs), st.sm.number, st.sm.nfitted, passes, inPass)

	// With the pebbles the disk is fuller, and what checkCrash writes
	// to a store that recovered makes passes of the collector and many
	// states of its own. It writes only where the crash tore nothing.
	ncrashes := 0
	crashStates(initial, writes, dsyncs, true, rnd, func(what string, n int, state []byte) bool {
		ncrashes++
		err := checkCrash(state, mingen(syncs, n), contents, !pebbled || what == "writes complete")
		if err != nil {
			t.Errorf("crash at write %d of %d, %s: %v", n, len(writes), what, err)
		}

		return err == nil
	})

	t.Logf("%d crashes", ncrashes)
	if conf.Discard {
		t.Logf("%d discards", len(d.discards))
		if len(d.discards) == 0 && !testing.Short() {
			t.Errorf("no free block was discarded; the test is of those that are")
		}
	}
	if pebbled && st.sm.nfitted == 0 && !testing.Short() {
		t.Errorf("no fragment went into a small free block; the test is of those that do")
	}
}
