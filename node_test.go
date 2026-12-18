package navawi

import (
	"bytes"
	"fmt"
	"math/rand"
	"testing"
)

// mostEntries returns the number of entries in the largest index node
// above the leaves of the file.
func mostEntries(t *testing.T, st *Store, root uint64) int {
	t.Helper()
	most := 0
	for _, n := range nodeEntries(t, st, root) {
		most = max(most, n)
	}
	return most
}

// A disk can be opened with another limit on its index nodes than the one
// it was written with. The store reads the nodes that are larger than the
// limit as they are, the collector's mark reads them, and a write puts
// what it changes into nodes within the limit. The disk can go back to
// the first limit afterwards.
func TestNodeLimitChanged(t *testing.T) {
	const minsize, maxsize = 64 * 1024, 128 * 1024

	for _, c := range []struct{ written, opened int }{{1024, 256}, {256, 1024}} {
		t.Run(fmt.Sprintf("%d to %d", c.written, c.opened), func(t *testing.T) {
			conf := testConfig
			conf.Maxblocksz = c.written
			st, d := newTestStore(t, 8*1024*1024, conf)
			rnd := rand.New(rand.NewSource(int64(c.written)))
			model := make([]byte, 96*1024)
			rnd.Read(model)
			root, err := st.Write(0, 0, 0, len(model), model, BTData)
			if err == nil {
				err = st.Sync(root)
			}
			if err != nil {
				t.Fatal(err)
			}
			if most := mostEntries(t, st, root); most != c.written/BTEntrySize {
				t.Fatalf("written with nodes of %d bytes, the largest node has %d entries", c.written, most)
			}

			// reopen closes the store and opens the disk with nodes of
			// the given size; the file must be what it was.
			reopen := func(node int) {
				t.Helper()
				err := st.SetRoot("file", root)
				if err == nil {
					err = st.Forget(root)
				}
				if err == nil {
					err = st.Close()
				}
				if err != nil {
					t.Fatal(err)
				}
				conf.Maxblocksz = node
				if st, err = OpenDisk(d, conf); err != nil {
					t.Fatal(err)
				}
				if root, err = st.Root("file"); err != nil {
					t.Fatal(err)
				}
				if got, err := readFile(st, root); err != nil || !bytes.Equal(got, model) {
					t.Fatalf("opened with nodes of %d bytes, the file of %d bytes is not the model of %d (%v)",
						node, len(got), len(model), err)
				}
			}
			collect := func() {
				t.Helper()
				if _, err := st.Collect(); err != nil {
					t.Fatalf("a pass of the collector: %v", err)
				}
				if got, err := readFile(st, root); err != nil || !bytes.Equal(got, model) {
					t.Fatalf("after a pass of the collector the file is not the model (%v)", err)
				}
			}

			reopen(c.opened)
			if most := mostEntries(t, st, root); most != c.written/BTEntrySize {
				t.Fatalf("opened with nodes of %d bytes, the largest node has %d entries; nothing was written", c.opened, most)
			}
			collect()

			for i := 0; i < 1500; i++ {
				size := len(model)
				start := rnd.Intn(size)
				count := 1 + rnd.Intn(3000)
				end := start + count
				data := make([]byte, count)
				rnd.Read(data)
				switch op := rnd.Intn(20); {
				case size > maxsize || op == 0 && size > minsize:
					// remove
					data, count = nil, 0
					end = start + rnd.Intn(4096)
				case op == 1:
					// insert
					end = start
				case op == 2:
					// a hole
					data, end = nil, start
				}

				nroot, err := st.Write(root, uint64(start), uint64(end), count, data, BTData)
				if err != nil {
					t.Fatalf("write %d: %v", i, err)
				}
				model = splice(model, uint64(start), uint64(end), count, data)
				if err = st.Forget(root); err != nil {
					t.Fatalf("write %d: Forget: %v", i, err)
				}
				root = nroot
				if rnd.Intn(3) == 0 {
					if err = st.Sync(root); err != nil {
						t.Fatalf("write %d: Sync: %v", i, err)
					}
				}
				if got, err := readFile(st, root); err != nil || !bytes.Equal(got, model) {
					t.Fatalf("write %d, of %d bytes in place of %d to %d: the file of %d bytes is not the model of %d (%v)",
						i, count, start, end, len(got), len(model), err)
				}
			}
			collect()

			// The whole file written again: every node is then one that
			// this store wrote.
			rnd.Read(model)
			nroot, err := st.Write(root, 0, uint64(len(model)), len(model), model, BTData)
			if err == nil {
				err = st.Forget(root)
			}
			if err == nil {
				err = st.Sync(nroot)
			}
			if err != nil {
				t.Fatal(err)
			}
			root = nroot
			if most := mostEntries(t, st, root); most != c.opened/BTEntrySize {
				t.Fatalf("written again with nodes of %d bytes, the largest node has %d entries", c.opened, most)
			}
			collect()

			reopen(c.opened)
			reopen(c.written)
			collect()
			if err := st.Forget(root); err != nil {
				t.Fatal(err)
			}
			if err := st.Close(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
