# The way forward

This note holds what is needed to continue the work of turning navawi
from a research prototype into a storage system fit for real use. It
records how the store works today, what has been built, what has been
decided, what was measured and learned, and what remains open.

It was last revised on 2026-12-09, after the work moved from a Mac to a
Linux machine.

Contents:

1. State of the repository
2. How the store works today
3. Roadmap
4. Constraints and decisions
5. Steps 1 and 4, and navafs, as built
6. The cleaner: question, measurements, what other systems do
7. The design so far
8. Open questions
9. Evidence required before deciding
10. Next steps
11. Files and sources

## 1. State of the repository

- `main` (08a48a3) is the revived prototype: it builds with current Go,
  and the package and tools are renamed from gostor to navawi.
- `forward-notes` adds the first version of this note (ceecf05) and is
  pushed. After it, not pushed: steps 1 and 4 of the roadmap (6933fe1),
  and navafs rebuilt on `github.com/lionkov/ninep` with 9P2000.L, its
  faults fixed, and the change to the store it needed: applications'
  data types no longer see blocks (afc06d9); and entry leaves, the
  block format with its version, and navafs rebuilt on them (e7a593e).
  Section 5 describes them. This revision of the note follows as its
  own commit.
- Since then: two fixes to the store (9b58f5f) and the read-only mark
  (958049a; "The mark, as built", section 5).
- The chain of fragments, the checkpoint, the root table and the hold
  rule (a4a614d; "The chain, the root table and the hold rule, as
  built", section 5).
- The free lists, the sweep and the allocator (fbca6a0; "The free
  list, the sweep and the allocator, as built", section 5). The disk
  format is version 3.
- A full disk no longer stops the store (823371d; "A full disk, as
  built", section 5). No change to the format.
- The limit on the mark's memory, and the sizes in navafs's statfs
  (1469600; "The mark's memory limit and the sizes, as built",
  section 5). No change to the format.
- Committed with this revision of the note: the pass of the
  collector that begins in the background when room runs low ("The
  pass in the background, as built", section 5). No change to the
  format.
- **Uncommitted:** `CLAUDE.md`, the two experiment
  programs
  (`gcmap_test.go`, `experiments/gcsim/`), and the research report and
  notes (`reports/`, `research_notes/`).

To check a copy of the tree:

```
go build ./... && go vet ./...
go test .             # about 8 s; TestCrash runs 500 generations
go test -short .      # under 1 s
go test -race .       # about 2 minutes
```

The module needs `github.com/lionkov/ninep`, so a fresh machine needs
the network once, or a copied module cache. `go.mod` says Go 1.24.0, the
least that ninep accepts. Steps 1 and 4 were done with Go 1.27.4; the
switch to ninep was built and tested with Go 1.24.5.

## 2. How the store works today

### Files and blocks

A file is a copy-on-write B-tree. It has no name and no stable identity:
it is known by the ID of its root block, and every change yields a new
root.

- **Block.** A 16-byte header (magic, 16-bit length, 16-bit type,
  CRC-32C, 4 reserved bytes) followed by the data, padded to a multiple
  of 8 bytes. Every block is variable-length; only the maximum is fixed.
- **Leaf.** Holds file data, at most `Maxdatablocksz` bytes (57,344 by
  default). Its type comes from the caller: plain data, or one of the
  64 types of entries.
- **Index node.** A sequence of 16-byte entries, each a child ID and the
  size of the data beneath that child. At most `Maxblocksz` bytes (8,192
  by default), which is 512 entries. A child ID of 0 is a hole of the
  given size.
- **No keys.** A node stores sizes, not offsets. A lookup sums sizes to
  find the child that covers a byte offset. A splice in the middle of a
  file therefore renumbers nothing.
- **No minimum fill.** `Write` gathers the pieces it must rewrite at each
  level (the parts of the first and last touched blocks that survive,
  the new data, and a neighbour on either side if it is below the
  maximum) and packs them into blocks of the maximum size, with the
  remainder in a last, shorter block. A file smaller than one leaf is a
  single block that is also the root.

The one write operation is a splice:
`Write(root, start, end, count, data, type)` replaces the bytes from
`start` to `end` with `count` bytes and returns the new root. It copies
the path from the changed leaves to the root; everything else is shared
with the old version.

### IDs

- A committed block's ID is the disk offset of its header, a multiple
  of 8, with a flag in bit 1 that says the block holds no IDs (section
  7). IDs are even. Applications treat them as opaque; only `readBlock`
  takes one for an offset, and it fails unless the type in the header
  there agrees with the flag.
- A block not yet on disk has an odd ID drawn from a counter. A commit
  gives the block its disk offset. A map from odd IDs to disk offsets
  resolves the odd ID until the caller forgets it.
- A root is usable only while it is held. `Write`, `Root` and `Ref`
  return a root with a hold, and `Forget` gives one hold up. Every call
  that takes a root refuses one that nobody holds, with `ErrNotHeld`,
  and `Write` refuses an entry that names one. The ID that a caller was
  given stays good, whatever commits do to the block, until the caller
  gives up its last hold of it.
- Two IDs name no block. `IDNull` (0) is the empty file. `IDInval` (2)
  is never a file: an entry may hold it, and every call that takes a
  root refuses it.

### Entry leaves

Data that holds the IDs of other files is written as entries. The
application never sees how its data is cut into blocks, and the store
needs no code of the application's to find the IDs.

- A leaf of the type `BTEntry1` + N − 1, for N from 1 to 64, holds
  entries of 16×N bytes. `EntryType(size)` gives the type for a size.
- The first 8 bytes of an entry are an ID, as an index node writes it:
  the root of a file, `IDNull` or `IDInval`. The rest of the entry is
  the application's.
- A leaf of entries holds whole entries. The store rounds the leaf limit
  down to a multiple of the entry size, and `Write` refuses data that
  is not whole entries, an entry that names a root the caller does not
  hold, and a splice that would cut a leaf of entries inside an entry.
- The mark follows the IDs of entries as it follows those of index
  nodes. The commit replaces each uncommitted ID with the disk offset
  of its file, in place; a read of such a leaf takes the block's lock.
- A leaf that holds an uncommitted ID keeps the ID resolvable until the
  leaf is committed, even after the application forgets the file.

navafs writes two types: its directories (64-byte entries) and its
super file (one 128-byte entry). Section 7 gives the layouts.

### The block cache and commits

- Uncommitted blocks sit in a list, in the order they were stored.
  `Write` stores a file's leaves first and its root last, so a block
  refers only to blocks earlier in the list.
- Before each commit, a mark from the held roots drops uncommitted
  blocks that nothing refers to. Versions superseded between two commits
  never reach the disk. This is why few index nodes are written.
- A commit takes blocks from the head of the list, assigns their disk
  offsets, replaces the uncommitted IDs they hold with disk offsets,
  writes them as one fragment and fsyncs. A commit starts when the uncommitted data exceeds
  `Maxuncommitted` (64 MB), every `Committime` (30 s), or when `Sync` is
  called.
- `Sync(root)` returns when the root is durable. It flushes everything
  that was dirty, not only that file. It returns no ID: the caller goes
  on with the one it holds.

### The disk

```
disk:      | segment 0 | segment 1 | segment 2 | ... | segment N |

segment:   | header 48 | body: fragments and free blocks |

segment 0: | header 48 | ... | checkpoint at 4096 | checkpoint at 8192 | body from 12288 |

fragment:  | header 40 | block | block | ... | padding to 8 bytes |

free block: | header 16 | ... |
```

- **Segment.** 16 MB by default. Its header holds its size, the
  addresses of the previous and next segments, the version of the disk
  format (3), and the record of its free list. A disk of another
  version does not open. `navafmt` writes every header when it formats
  the disk.
- **Free space** is a list in each segment. The record in the segment
  header holds the offset of the first free block and the bytes on the
  list. Each free block begins with a header: its length and the offset
  of the next free block, in the order of their addresses. A formatted
  segment's body is one free block. No ID and no entry holds a block's
  length.
- **The allocator** takes the list of the segment with the most free
  space: it empties the record on the disk, syncs, and then holds the
  free blocks in memory. Commits write into them in order. `Close` puts
  what is left back on the lists.
- **Fragment.** What one commit writes at the start of what is left of
  a free block: a header, then blocks. The header holds the fragment's
  size, its number, the address of the next fragment, the ID of the
  root table as of the commit, and a CRC-32C of the fragment.
- **The chain.** Each fragment has a number one more than the last and
  names where the next goes: right after itself, or the start of the
  next free block when less than a fragment header of room is left.
  When a commit's first block does not fit in the room that is left, an
  empty fragment leads the chain to the next free block. The chain ends
  at the first address that does not hold the whole fragment with the
  next number.
- **Checkpoint.** A record of a fragment number, the address of that
  fragment, and the root table before it. Two places in segment 0 hold
  records, written by turns, 4 KB apart so that the write of one cannot
  tear the other. The store writes one when the chain enters another
  segment, when a pass of the collector begins, and at `Close`.
- **Mount.** The store takes the newer valid checkpoint record and
  follows the chain from it. That is at most the fragments of one
  segment, and none after a `Close`. It reads no free list until it
  first writes.
- **The root table.** A file of 64-byte entries, each a root's ID and
  its name. `SetRoot(name, root)` names a root and `Root(name)` finds
  it. The table is how an application finds its data after a restart;
  navafs names its super so. An entry stays once made: a name taken
  away keeps its entry with `IDNull`.
- **The collector.** `Collect` marks the blocks that the held roots and
  the last commit's root table reach, and puts on each segment's list
  the gaps between them. The mark keeps four bytes for each live
  block. Past `Config.Markmem` (64 MB by default) it keeps only a
  count for the segments with the most live blocks, and the pass
  leaves those as they are. A pass begins in the background when a
  commit leaves less room than `Config.Lowwater` (128 MB by default)
  and there may be space to find.
- **A full disk.** A write that finds no room fails with `ErrFull` and
  changes nothing; the store goes on working. A write that makes its
  file longer must leave the reserve (`Config.Reserve`, 16 MB by
  default) free. A write that does not may use it, since removing a
  file, cutting one short and changing one in place all need room for
  new blocks. Before it refuses a write the store commits, and runs a
  pass of the collector if one may find room. `Space` reports the
  size of the disk, what is free, and what is free to longer files.
- **Offset order is no longer time order.** A block's address says
  nothing of its age once space is reused. The fragment number is the
  order of writing.

### What a crash can and cannot do

The store does not make a commit succeed or fail as a whole. It
guarantees an order:

- A fragment is all or nothing: its CRC covers it.
- Fragments become durable in order: each is fsynced before the next
  starts.
- References point to blocks written earlier, so any durable leading
  part of the chain is closed. If a block is on disk, everything it
  refers to is on disk.
- A commit that does not fit in what is left of a free block is two
  fragments with an fsync between them. A crash can keep the first and
  lose the second.

An application that needs several changes to happen together does it
through a root. navafs's super file names one consistent tree, and that
root is a single block in a single fragment. The root table is such a
root for the store as a whole: the fragment that holds its new root
records it, and a fragment that does not holds the one before.

### The tools

| Tool | Purpose |
|---|---|
| `cmd/navafmt` | Format a disk |
| `cmd/navafs` | A 9P2000.L and 9P2000.u file server on a navawi disk (`-disk`, `-addr`, default `:5640`); block and disk cache statistics on `:6060` |
| `cmd/navafsx` | Random-operation stress test against a model |
| `cmd/navatest` | A small test of reads and writes |
| `cmd/navadump` | Print the tree of a named root (`-n`, default `navafs`) |

## 3. Roadmap

| Step | Subject | State |
|---|---|---|
| 1 | Crash safety, with a crash-replay test harness | Done (6933fe1) |
| 2 | Checkpoint record with named roots | Not started; prerequisite of step 3 |
| 3 | Cleaner (space reclamation) | In design; sections 6–9 |
| 4 | `Store` handle in place of package globals | Done (6933fe1) |
| 5 | Splice between files, snapshots, diff, send and receive | Not started |
| 6 | Front ends: S3 gateway, NBD, 9P or FUSE | Not started |

## 4. Constraints and decisions

### Standing constraints

- **A committed block's ID is its disk offset.** A read resolves a block
  with no map lookup. No design may put an ID-to-location table, on disk
  or in memory, on the read path. Tag bits inside an ID are acceptable,
  since masking them is not a lookup.
- **Hot-path cost outweighs convenience.** Synchronization or lookups
  added to reads and writes need a strong reason. A proposal to make
  certain word-sized reads atomic was rejected for its cost; the code's
  invariants already make those reads safe.
- **Decisions rest on realistic evidence.** Small synthetic tests show
  which mechanisms exist. Thresholds, and the choice of how much
  machinery to build, wait for realistic workloads, a real file system
  above all.

### Decided

| Decision | Date |
|---|---|
| Block IDs stay disk offsets; no remap table or logical addresses | 2026-11-22 |
| No separate regions for index blocks and leaf blocks | 2026-12-08 |
| A fixed, configurable number of simultaneous logs, not a log or region per file | 2026-12-08 |
| A "holds no references" flag in the low bits of the ID | 2026-12-08 |
| ~~The block's length in the high bits of the ID~~ Withdrawn 2026-12-10: it capped the disk at 1 PiB | 2026-12-08 |
| A table of moved blocks kept in memory for the duration of an evacuation pass is acceptable | 2026-12-08 |
| Applications see their data, never blocks; the store finds, keeps and rewrites the IDs in it | 2026-12-09 |
| Flash comes first; what only hard disks need (long write runs, evacuation for them) waits | 2026-12-09 |
| navawi is for general-purpose desktop and server workloads | 2026-12-09 |
| An extent is reused only when nothing can point to it, and the store enforces that; references carry no checksums, and child checksums leave the roadmap | 2026-12-09 |
| The order of the next steps in section 10 | 2026-12-09 |
| IDs lie only where the store itself can find them: in index nodes and in entry leaves, whose fixed-size entries each begin with an 8-byte ID. The cleaner needs no application code | 2026-12-10 |
| The entry size follows from the block type: `BTEntryN`, N from 1 to 64, holds entries of 16×N bytes | 2026-12-10 |
| Two reserved IDs that the store skips in an entry: `IDNull` (0), the empty file, and `IDInval` (2), which names no file | 2026-12-10 |
| The store cuts entry leaves only between entries, and refuses a splice that would break an entry | 2026-12-10 |
| Free space is a list in each segment: the segment header points to the first free block, and each free block to the next. No ID and no entry carries a block's length | 2026-12-10 |
| The cleaner is the garbage collector: a mark from the roots. No reference counts | 2026-12-10 |
| A root is usable only while held. `Write`, `Root` and `Ref` grant holds, which are counted; `Sync` returns no ID; `Mark` takes no roots | 2026-12-10 |

### Proposed and not yet confirmed

- The design of the garbage collector (section 7), apart from what the
  table above lists as decided.
- The rule that assigns writes to logs (section 7).
- A commit record for commits that span several logs (section 7).

## 5. Steps 1 and 4, and navafs, as built

Steps 1 and 4 are commit 6933fe1; navafs and the change to data types
are commit afc06d9.

### Step 4: the `Store` handle

- `navawi.Open(name, conf)` or `OpenDisk(disk, conf)` returns a `*Store`.
  `Write`, `Read`, `Sync`, `Forget`, `Find`, `Size`, `Id`, `Dump` and
  `Stats` are its methods. The package globals
  and `Init` are gone. (`Find` has since given way to the root table.)
- `Config` replaces `Conf` and also holds the commit threshold and the
  commit interval. `DefaultConfig` has the old values.
- A `Disk` interface (`ReadAt`, `WriteAt`, `Sync`, `Close`) sits under
  the store, so a test can supply a disk that records writes.
- `Close` commits the live files and stops the commit goroutine. A
  second call returns `ErrClosed`.
- The statistics pages are no longer registered on the default HTTP mux;
  a caller asks for them with `HandleStats`.
- All five tools are converted. navafs closes the store on SIGINT and
  SIGTERM.

### Step 1: durability

- Every fragment is fsynced, so `Sync` means durable.
- Each fragment carries a CRC-32C (Castagnoli), verified at mount and by
  `Find`. Each block carries one in its header, verified when the block
  is read from disk.
- The log ends at the first position that holds no valid fragment. The
  next write replaces a torn tail. `Open` never writes.
- Fragments are aligned to 8 bytes, so the trailer that follows the last
  fragment cannot overlap the trailer at the end of the segment.
- A segment counts as sealed only if its end trailer is the complete
  seal value. The seal is written in two steps with an fsync between
  them: a marker after the last fragment, then the end trailer. The seal
  is durable before anything is written to the next segment.
- A bad ID and a broken reference return errors where the old code
  panicked. A commit that cannot resolve an ID fails; it does not write
  that ID to disk.

### Bugs found and fixed on the way

All were in the original code.

- A fragment that ended 2–6 bytes before a segment's end trailer wrote
  its end marker over the trailer.
- A torn seal trailer made a segment look both sealed and damaged.
- `Find` always scanned segment 0, and it stopped at the first segment
  that lacked the block.
- After a commit error the commit goroutine exited, and every later
  `Sync` blocked forever.
- `Sync` on a forgotten root looped forever.
- `Sync` on an already renumbered root returned before the write
  finished.
- The 30-second timer never committed anything below the 64 MB
  threshold. It now forces a commit.
- A read racing with a write could leave stale data in the disk cache.
- A full disk could not be reopened, because the last segment was
  sealed.
- navafs lost everything on exit.

### How it was verified

- `TestCrash` (`crash_test.go`) runs 500 random splices against a model
  on a memory disk that records writes and sync points. It reopens the
  store from every state a crash could leave: earlier writes complete;
  the write cut short or torn by sector; and every lost, torn or
  complete combination of unsynced writes. Each recovered store must
  hold a generation no older than the last one `Sync` acknowledged, with
  the model's content. It then takes new writes across a segment
  boundary and is crashed again. That is about 1,400 first-level crashes
  in 4 s. `-crashseed` selects the workload; seeds 1–60 passed.
- Mutation checks: each of eleven safeguards was removed in a scratch
  copy, and a test failed for each. Two were caught only by rare timing
  and have deterministic tests of their own (`TestTornSeal`,
  `TestDiskCacheDiscard`). `TestChecksum` covers the block checksum.
- The whole suite passed twice under the race detector.
- On a real 2 GB file: `navafsx` ran 20,000 operations with 1 and with 4
  threads, and `navatest` passed. A 300 KB file written through navafs
  survived SIGTERM and restart byte for byte.

### Limits left for later steps

- Disks written before the format had a version number are refused as
  version 0.
- A damaged fragment after the last checkpoint looks like a torn tail
  and silently ends the chain there. The checkpoint, written at each
  new segment and at `Close`, bounds that to the last segment of a
  store that was not closed.
- A write error poisons the store, reads included.
- The crash test runs one writer. Concurrent writers are tested without
  crashes.
- The cost of an fsync per commit is unmeasured under a sync-heavy load.
  On macOS, Go's `Sync` is a full flush (`F_FULLFSYNC`); on Linux it is
  `fsync`. The numbers will differ.
- The old source files are not gofmt-formatted and keep their style. New
  files are gofmt-clean.

### navafs: ninep and 9P2000.L

- navafs uses ninep and speaks 9P2000, 9P2000.u and 9P2000.L. Under
  9P2000.L it refuses hard links (EPERM) and extended attributes
  (EOPNOTSUPP). It keeps what a 9P2000.u stat holds and no more: one
  time, the mtime, which stands for the atime and the ctime; no sticky
  bit. Record locks live in memory and go with the owner's connection.
- A client's sync (Tfsync, or the 9P2000.u Twstat that changes nothing)
  commits the store and returns when the commit is durable.
- Locking: one lock over the tree's metadata, shared by lookups and
  stats and taken alone by changes; a lock per file, so that a data write
  splices the file's tree outside the first; and a hold on the root a
  read uses, so that a concurrent write cannot have the store drop it.
  A file stays in memory until it is removed, and keeps its uncommitted
  root live.
- The `mkdir` fault of the earlier note was in ninep's example client
  `cl`, which creates a directory open for writing; the server package
  refuses that. navafs's mkdir worked.
- Faults fixed, all in the code before this work: a directory listing
  larger than one read crashed the server; a lookup misread entries
  longer than 140 bytes; a rename lost entries; a non-empty directory
  could be removed; a file reopened after the commits that followed its
  last close could not be read; the super and directory blocks misread a
  root ID that held a `0xFF` byte, which would fail a commit; reading a
  directory block raced with the commit's rewrite of it; truncating opens
  did not truncate; writes left the mtime alone; a chmod changed the
  group; walks leaked references; and `UpdateSuper` dropped its errors.
- The store changes. Under the old contract a data type saw one leaf at
  a time, and the store cut leaves wherever the size limit fell. A
  directory larger than a leaf split its entries across leaves, which
  made the commit fail and stopped the store. Data types now see only
  their data (section 2), and a directory has no limit. Also,
  `Store.Read` holds a leaf's read lock while it copies a leaf of an
  application's type, which a commit rewrites in place; plain data
  blocks take no lock.
- Entry leaves have since replaced that contract and the format of the
  next item (see "Entry leaves, as built" below).
- The format: an entry holds its root ID in ten bytes of seven bits,
  where it held eight raw bytes, so navafs disks written before do not
  open. (The old code also wrote the super's root ID raw into an
  encoded entry, and read the entry without decoding it.)
- Verified by the tests in `cmd/navafs/navafs_test.go`, most in both
  dialects, and by `refs_test.go` for the store, all of which pass under
  the race detector. Each of 20 safeguards in navafs and 8 in the store
  was removed in a scratch copy, and a test failed for each. `TestCrash`
  gained a table file whose IDs lie across leaves; seeds 1–40 pass, 1,600
  crash states for seed 1. A copy of Go's source tree (10,703 files in
  1,219 directories, the largest of 868 entries) read back intact after
  a restart, and again after a directory was moved and another tree of
  4,796 names removed as `rm -rf` does. The Linux kernel's client has
  not mounted navafs: that needs root.
- Limits: navafs keeps every file it has looked up in memory until it is
  removed or the server restarts; it checks no permissions, which the
  Linux client's default `access=client` checks itself. Its statfs
  reported no sizes; it does now ("The mark's memory limit and the
  sizes, as built").

### Entry leaves, as built

Commit e7a593e. Section 7 has the design and the layouts.

- The store: the entry types, `IDNull` and `IDInval`, and the rule
  that a leaf of entries is cut only between entries (section 2).
  `RegisterDataType`, the `DataType` interface and the record of ID
  parts in each uncommitted leaf are gone. The block format is
  unchanged but for the new type numbers; the types that applications
  registered no longer exist.
- navafs: the 64-byte entry with continuations, the binary search over
  entry numbers, and the 128-byte super. An entry keeps the owner and
  the group by number; a 9P2000 stat takes their names from the user
  table and gives the owner as the last to change the file. An
  extension is kept only for a symbolic link or a device. navafs disks
  written before do not open, and the format still has no version
  number.
- Faults fixed, both in the original code and both reachable only in a
  file that mixes types. `Write` merged the new data with a small
  neighbouring leaf of its type across a fragment of another type,
  which put the fragment before the neighbour and gave it the
  neighbour's type. `Read` at an offset where one leaf ends and the
  next begins reported the type of the leaf that ends, and read on
  across the next change of type.
- The block format: the ID of section 7, blocks aligned to 8 bytes
  where they were aligned to 2, and the format version in the four
  bytes of the segment header that were reserved first. No disk
  written before opens.
- Built and then removed on 2026-12-10, on the author's objections: the
  block's length in the ID, which capped the disk at 1 PiB, and then
  the size of the file beside the ID in each entry. Neither is in the
  code.
- Not built: a commit number in the block header (section 10).
- Not done: the struct `BTEntry` and the constant `BTEntrySize`, which
  describe an index node's entry, keep their names beside the new
  `BTEntry1` to `BTEntry64`. `gcmap_test.go` uses the constant.
- Verified by `entries_test.go`, by the tests of navafs, and by
  `TestCrash`, whose table file is now four leaves of 48-byte entries
  that all name the data file; seeds 1–40 pass, 1,535 crash states for
  seed 1. `format_test.go` covers the ID, the alignment and the
  version. All pass under the race detector. Each of 26 safeguards in
  the store and 29 in navafs was removed in a scratch copy, and a test
  failed for each. The copy of Go's source tree passed as before, with
  the same counts, also under the race detector.

### The mark, as built

It is the first part of the garbage collector of section 7, built
read-only; nothing uses its result yet. The two fixes below are commit
9b58f5f.

- `Store.Mark()` in `mark.go`. Its roots are the roots that are held,
  the root table among them. For an uncommitted root it
  starts from the committed blocks that the uncommitted ones refer to,
  which it collects under the block cache's lock; it first waits out a
  commit that is under way, whose blocks have IDs and may not be on
  the disk.
- It follows index nodes and entry leaves and reads no plain data. It
  reads the disk itself, one read for a block no longer than an index
  node, and leaves the block cache and the disk cache as they are.
- The result gives, for each segment, the offsets at which live blocks
  start, in order, and the counts of blocks found and read.
- The limit on the mark's memory came later ("The mark's memory limit
  and the sizes, as built").
- Measured on the copy of Go's source tree in navafs (10,703 files in
  1,219 directories, 113 MB): 13,119 live blocks in 7 segments; 1,518
  blocks read, 0.99 MB, which is 0.9% of the data; 2.7 ms with the disk
  in the page cache. The lists take 4 bytes for each live block, 52 KB;
  the whole pass allocated 381 KB, which includes the set of blocks
  read and the growth of the lists.
- When it was built the mark also took roots from its caller, because
  navafs held none after a restart. The hold rule (below) ended that:
  the store holds the root table, which names navafs's super.
- Two faults in the store came to light when the mark was tested
  beside several writers. Both were present in 6933fe1; neither
  involves the mark.
  - A descent reads an uncommitted ID in an index node and then looks
    the block up. A commit between the two could give the block its
    disk ID, replace the ID in the node, and drop the means of
    resolving the old ID, so the lookup failed. The descent now reads
    the ID in the node again in that case (`getChild`). The path that
    does not fail is unchanged.
  - The store took the last ID committed as the bound below which no
    uncommitted block holds an uncommitted ID, and dropped the means
    of resolving older ones. Blocks are committed in the order they
    were stored, which is not the order of their IDs when writers
    interleave, so it dropped IDs that uncommitted index nodes still
    held, and the next commit failed and stopped the store. The bound
    is now the oldest block that is made and not yet stored.
- Verified by `mark_test.go` and by `TestWritersForget`, which fails
  without either fix. All tests pass under the race detector; crash
  seeds 1–40 pass. Each of 15 safeguards of the mark and the two fixes
  was removed in a scratch copy, and a test failed for each.

### The chain, the root table and the hold rule, as built

Item 2 of the collector's order of building (section 7). It changes the
disk format, which is now version 2; a disk of version 1 is refused.
Section 2 describes the disk as it is now.

**The chain and the checkpoint** (`segment.go`).

- A fragment header is 40 bytes: magic, size, the fragment's number,
  the address of the next fragment, the root table's ID, and the
  checksum. The next address is the place after the fragment, or the
  head of the next segment when less than a header's room is left, or 0
  when the disk has no room.
- When a commit's first block does not fit in what is left of a
  segment, an empty fragment is written there to lead the chain on.
- Two checkpoint records lie at 4096 and 8192 in segment 0, whose
  fragments start at 12288. A record holds a fragment number, that
  fragment's address, and the root table before it. The store writes
  the records by turns: when the chain enters a segment, after the
  fragment that leads there is durable, and at `Close`.
- Mount takes the record with the higher number and follows the chain
  to the first address that does not hold the whole fragment with the
  next number. It reads the headers of the segments the chain passes,
  and no others.
- Gone: the segment trailers and their seal, `FindActiveSegment`, the
  scan of a segment at mount, `FindBlock`, and `Store.Find`.
  `TestTornSeal` went with the trailers.
- When the last segment has no room for a commit's first block, the
  write fails with `ErrFull` and the chain is left as it is, so the
  disk mounts, as it did before.

**The root table** (`roots.go`).

- `SetRoot(name, root)` names a root; `Root(name)` returns it, held.
  A name is 1 to 56 bytes. `SetRoot` with `IDNull` takes a name away.
- The table is a file of 64-byte entries, an ID and a name, in the
  order of the names. `SetRoot` writes one entry. The store keeps the
  names in memory, read at mount, and searches them there.
- The commit that writes a new root of the table records its ID in the
  fragment, and every later fragment repeats it. A naming is durable
  when a commit has written it; a crash before that leaves the names as
  the last commit had them.
- An entry stays once it is made. A name taken away keeps its entry,
  with `IDNull`.

**The hold rule.**

- The store counts holds for each ID it has given out. `Write`, `Root`
  and `Ref` each add one; `Forget` takes one away, and fails for a root
  that is not held.
- `Ref(root, offset)` returns the ID at the start of the entry at
  offset in a held file of entries, and holds the file it names. It
  reads the ID and takes the hold under the leaf's lock, so that a
  commit cannot replace the ID in the leaf, and drop the means of
  resolving the old one, in between.
- `Read`, `Write`, `Size`, `Sync`, `Id`, `Ref`, `SetRoot` and `Dump`
  refuse a root that is not held, with `ErrNotHeld`. `Write` also
  refuses data whose entries name a root that is not held. That check
  took the place of the check that an entry's ID could name a block:
  no such number is held. `IDNull` needs no hold.
- A hold is on the ID as it was given. A caller that holds the ID that
  `Write` returned does not hold the file's disk ID, and the store
  refuses that one. `Id` still returns the disk ID, for reports.
- `Sync` returns only an error. `Mark` takes no roots.
- Cost. A call that takes a root makes one map lookup more, under the
  lock that the lookup of the root's block takes already. `Write` of
  entries takes that lock once more, for a lookup for each ID in the
  data. `Sync` and `Forget` take it once, and no longer read the root's
  block.
- navafs. A `File` holds its root once. A lookup takes the root from
  the directory with `Ref`; the root directory takes its own from the
  super, which navafs finds as the root named `navafs`. The table that
  keeps a root while a read uses it now covers committed roots too,
  since the store refuses a root once it is forgotten: a read of a file
  takes navafs's own mutex twice, where it took none for a committed
  root before. navafs panics if it gives up a hold that it does not
  have.
- `navadump` takes the name of a root (`-n`), since a number from the
  command line is not a held root. `navatest` lost its `-r` option for
  the same reason, and read one root after forgetting it, which is
  corrected.

**Limits.**

- Nothing reclaims space yet, so the hold rule guards nothing yet. It
  is in place before the sweep, which depends on it.
- The chain leads only to the place after a fragment or to the next
  segment in order. The allocator of item 3 will lead it to free
  blocks.
- The checkpoint is written at each new segment and at `Close`, so a
  mount after a crash reads the fragments of at most one segment. No
  interval is set within a segment.
- The root table only grows: an entry of a name taken away is reused
  when the name is given again, and not otherwise.
- The crash test still runs one writer.

**Verified.**

- `chain_test.go`: the chain across segments and to a full disk, a
  mount after each fragment, a stale fragment at the end of the chain,
  and `TestChainCrash`, which mounts every state that a crash can
  leave of the writes of 40 fragments and three checkpoints, torn
  writes among them. `roots_test.go`: names across leaves, commits and
  restarts; a naming lost by a crash; `Ref`. `hold_test.go`: every
  call against roots that are not held, and `Ref` beside commits.
- `TestCrash` finds its super through the root table and takes the
  files under it with `Ref`. Seeds 1–40 pass; seed 1 gives 1,621 crash
  states.
- All tests pass under the race detector.
- Each safeguard in these lists was removed in a scratch copy, and a
  test failed for each: 19 of the chain, the checkpoint and the root
  table; 17 of the hold rule; 14 of the mark; 13 of entry leaves; 9 of
  the format; 33 of navafs. The count of 15 for the mark, above,
  included two removals that did not compile, which proved nothing.
  They were rewritten, and the scripts now tell a failure to build
  from a failed test.
- The copy of Go's source tree reads back intact after a restart, and
  after the move and the removals, also under the race detector. The
  mark there finds 13,120 blocks, one more than before: the root
  table's. It starts from every held root, and navafs then held one
  for each file the test had read, so the pass allocated 973 KB where
  it allocated 381 KB from the super alone.
- `gcmap_test.go` runs on the new format (`TestExpAppend`,
  `TestExpDB64`). It reads the end of the log from the chain, and holds
  the disk IDs it goes on with, which only a test can do.
- `navafsx` ran 3,000 operations in each of two threads on a 1 GB
  file, and `navatest` passed.

### The free list, the sweep and the allocator, as built

Item 3 of the collector's order of building (section 7). The disk
format is now version 3; a disk of version 2 is refused. Section 2
describes the disk as it is now.

**On the disk** (`segment.go`).

- The segment header is 48 bytes. Its last 16 are the record of the
  free list: the offset of the first free block, the bytes on the list,
  and a checksum. The record is written by itself. One that is not
  whole reads as an empty list.
- A free block begins with a 16-byte header: magic, length, the offset
  of the next free block, checksum.
- The checksum of a record or of a free header covers its own address,
  so that the same bytes elsewhere, in a file that holds a copy of a
  disk, are neither.
- `FormatDisk` makes each segment's body one free block.

**The allocator** (`segment.go`).

- It reads the record of every segment at the first write after a
  mount, not at the mount, and keeps the totals in memory.
- It takes the segment with the most bytes on its list: it writes an
  empty record, syncs, follows the list, and holds the free blocks. A
  header that is not whole, or that does not continue the list in the
  order of addresses, ends the list.
- A commit writes a fragment at the start of what is left of the
  current free block. The fragment names the place after itself, or
  the start of the next free block if less than a fragment header of
  room would be left. When the commit's first block does not fit, an
  empty fragment leads the chain to the next free block.
- It takes another segment only when a fragment does not fit in what it
  holds.
- After a mount it holds nothing. If the store was closed, the list of
  the segment in which the chain ends starts at the end of the chain,
  and the allocator takes it. Otherwise it takes another segment and
  leads the chain there with an empty fragment.
- `Close` writes the free blocks still held back on their lists, by the
  sweep's two steps, and then a checkpoint. A store that wrote nothing
  writes nothing at `Close`.

**The pass** (`sweep.go`): `Store.Collect()`.

- The mark begins a pass. Under the block cache's lock, with no commit
  under way, the allocator notes the segments it holds blocks of; one
  it takes later is noted then. A block written after the freeze lies
  in one of those.
- The mark's roots are the held roots and the root table of the last
  commit.
- The pass writes a checkpoint of the present end of the chain. A mount
  follows the chain from the newest checkpoint through fragments that
  hold no live block, and the sweep writes over such fragments.
- For each segment that is not noted, and in which the chain does not
  end, the sweep reads the header of each live block for its length
  and takes the gaps. It lists a gap that is at least the smallest
  free block (below). A list that would not change is not written.
- Before the lists are written, the block cache drops the blocks that
  lie in the listed gaps, and the uncommitted IDs that resolve to them.
- Then the free headers of all the segments, a sync, the records, and
  a sync.
- A commit that finds no free block runs a pass and tries once more.
- One pass runs at a time. `Close` waits for it.

**Where the build departs from the design of section 7.**

- *The smallest free block* is not 65,552 bytes but follows from the
  configuration: two fragment headers and the largest block the store
  writes, 57,440 bytes by default. Such a block always holds a
  fragment with any block and the header of the next fragment, which
  is what the allocator needs. An allocator ignores a listed block
  smaller than its own minimum, so a disk written under another
  configuration is safe to open.
- *After a crash* the chain is led to a new place by an empty fragment
  at its end, not by a checkpoint that names the new place. Whoever
  named the end of the chain left room there for a fragment header. A
  second checkpoint with the same fragment number as the first could
  not be told from it.
- *No fragment names "no next address".* When the allocator holds one
  free block and can take no other, a fragment may fill it only up to
  the room for a fragment header. The chain can then go on from there
  when a pass finds space.
- *The sweep takes every segment it may*, not only enough to reach an
  amount asked for.
- The pass that starts when free space falls below a mark, the
  reserve and the limit on the mark's memory came later ("The pass
  in the background", "A full disk" and "The mark's memory limit and
  the sizes", as built).

**Two steps of the design that turned out not to carry safety.** The
fault injections showed it: with either one removed, no crash state
lost data.

- *The sync between the free headers and the records.* A record that
  names a block whose header is not on the disk ends the list there,
  because the header's checksum fails; a header left from an older
  list describes space that has not been written since. The order
  costs one sync a pass and gives whole lists after a crash, so it
  stays, and a test checks the order itself.
- *Dropping the cached blocks of a listed gap.* A commit that gives a
  new block the ID of a cached dead one replaces the cache's entry.
  Without the drop the cache would hold two blocks under one ID for a
  time, and evicting the older would drop the entry of the newer,
  which costs a read. The drop keeps one block for one ID, and a test
  checks that.

**A fault that the crash test found in the first build.** The mark
started from the held roots alone. A crash returns the store to its
last commit, whose root table may name files that the tables in memory
have since replaced; the sweep had put their blocks on a free list.
Section 7 says that the mark starts from the durable root table. It
now does.

**Cost.**

- Reads: nothing added.
- A commit: one more sync when the allocator takes a segment.
- A pass: the mark; then 16 bytes read for each live block in every
  segment it may sweep, whether or not the segment has new garbage;
  one pass over the block cache under its lock; 16 bytes written for
  each listed gap and for each segment whose list changes; three
  syncs.

**Limits.**

- When this part was built, a commit that found no room stopped the
  store, as any failed commit does. "A full disk, as built" (below)
  ended that.
- A pass that a commit runs holds up every other commit until it ends.
- Space in gaps smaller than the smallest free block is not reused
  until neighbours die. `Collect` reports how much. It is unmeasured
  on real workloads.
- After a crash, the rest of the segment that the allocator was
  writing into stays off the lists until the next pass.
- The first write after a mount reads every segment header.
- The simulator and the liveness experiment take the address of a
  block for its age. That holds on a disk where no pass has run.

**Verified.**

- `sweep_test.go`. `TestCollect`: a pass lists exactly the gaps that
  the live blocks call for, the files read the same from the disk and
  after a restart, and a second pass writes nothing. `TestReuse`: 24
  files on a 1 MB disk are rewritten until 25 MB has been written, in
  35 passes; every file keeps its content; a store with larger blocks
  then opens the disk and rewrites the files. `TestFull`: a disk full
  of named files fails with `ErrFull` after a pass and mounts with
  every file. `TestCollectConcurrent`: passes beside four writers.
  `TestCollectCheckpoint`: a crash right after a pass on a disk whose
  only checkpoint is the format's. `TestFreeList`: damaged headers
  and records. Two tests of what the collector may sweep while the
  allocator holds or takes segments.
- `TestCrash` runs on a disk of 320 KB, which the workload writes over
  more than once, with passes at random and when the disk fills. Each
  recovered store is also checked for a free block that covers a live
  one. A sweep makes many writes before it syncs; of the ways a crash
  can keep, lose or tear them the test tries a sample of 12 for each
  write, and all 27 when the writes are three or fewer. Seeds 1–40
  pass; seed 1 gives 2,338 crash states and 9 passes.
- A test reads the order of the disk's writes and syncs: an emptied
  list is durable before the next write, and a record names a list
  only when its headers are durable.
- navafs: `TestSpaceReuse` replaces a 5 MB file 38 times on a 64 MB
  disk. The copy of Go's source tree passes as before.
- All tests pass under the race detector.
- Each safeguard in these lists was removed in a scratch copy, and a
  test failed for each: 28 of the sweep and the allocator; 18 of the
  chain, the checkpoint and the root table; 17 of the hold rule; 14 of
  the mark; 13 of entry leaves; 9 of the format; 33 of navafs. The
  first run of the sweep's list caught 18 of 27; the tests named above
  for the order of syncs, for the segments the collector must leave,
  for the cache, and for a disk opened with larger blocks were written
  for the rest.
- `gcmap_test.go` runs unchanged (`TestExpAppend`, `TestExpDB64`): no
  pass runs in it.
- `go test .` now takes about 8 s, and `go test -race .` about two
  minutes, most of it the crash test.

### A full disk, as built

Until this part, a commit that found no free block failed and stopped
the store, so a disk full of live data could not have a file removed.
The format does not change.

**What a writer sees.**

- `Write` fails with `ErrFull`, and changes nothing, in two cases. A
  write that makes its file longer is refused if the free space would
  fall below the reserve. Any write is refused if its blocks would not
  fit in the free space together with the blocks that are not yet
  committed; so the store takes into memory no more than it can write.
- A write makes its file longer if it puts in more bytes than the
  range it replaces holds, counting the part of the range past the end
  of the file as empty and a start past the end as a hole added.
- `Sync` fails with `ErrFull` if the commit finds no free block. The
  blocks stay uncommitted until room appears or their roots are let
  go, and the store goes on working. That happens when the headers of
  fragments, or the ends of free blocks that no block fits, take the
  last of the room: the count of free bytes does not allow for them.
- `Config.Reserve` is the reserve, 16 MB in `DefaultConfig`: one
  segment. The size is a guess; see the limits.

**How the store finds room** before it refuses a write.

- It commits. That drops the uncommitted blocks that nothing holds any
  longer, which the count of uncommitted bytes includes until then,
  and it brings the count of free bytes up to date.
- It runs a pass of the collector, if a pass may find space that the
  last one did not. That is so when, since the last pass began, a root
  that is on the disk was let go; or a commit dropped an uncommitted
  block that named a block on the disk; or the root table of the last
  commit changed; or the allocator went on to another segment. A store
  whose disk is full of live data therefore does not run a mark for
  every write it refuses.
- The count of free bytes that a write is checked against is the one
  taken at the last commit or pass: the lists and what the allocator
  holds. The first write after a mount takes it, by reading the record
  in every segment header. While a commit writes, its blocks are taken
  off the count as well as off the uncommitted bytes.

**Cost.** Two comparisons in each `Write`, under the lock that it takes
already to store its blocks. One lookup in `Forget` when a root's last
hold is given up. Nothing in a read.

**navafs.**

- A full disk is ENOSPC. A new file, a longer file and a new name are
  refused; reading, changing a file in place, cutting one short and
  removing one go on.
- A rename now writes the entry under the new name first, in place of
  the target's entry if there is one. Of its steps that one alone can
  be refused for want of room, and then nothing has changed. Before, a
  rename removed the old entry first and could have lost the file.
- A rename to a name that is not there is refused on a full disk. A
  rename over an existing file is not, unless the new entry is longer.

**Four faults of my own that the tests found.**

- The rule for "longer" first took the end of the file from the path
  to the end of the range, which holds none for a file of one leaf.
  The rewrite of navafs's super, 128 bytes for 128, counted as longer
  and was refused on a full disk. `TestGrowth` now checks the rule
  against a model over files of every shape.
- Every root let go promised room, so files written and dropped before
  any commit set off a pass each time the uncommitted bytes ran into
  the free space: 39 passes for 400 such files. The conditions above
  are the correction.
- The free bytes were first counted at the first commit after a mount,
  and until that commit ended every write was let in. A test that
  wrote versions of a file as fast as it could failed once in 60
  runs, with 85 writes let in so and more bytes in memory than the
  disk holds. The first write now counts the free bytes itself.
- While a commit wrote its blocks they had left the uncommitted bytes
  and not yet the free bytes, so other writes were let in for the same
  room. `TestRoomDuringCommit` holds a commit in its sync to show it.

**Limits.**

- The collector does not sweep the segment that the store is writing
  into. Old versions that changes in place leave there are not
  reclaimed until the allocator moves on, and until then they count
  against the reserve. On a disk of four segments, with a reserve of
  one, 40 changes in place of a 2 MB file took 5.5 MB of the reserve.
- The reserve's size is not measured. It must cover the largest burst
  of writes that do not lengthen a file between two passes that can
  reclaim what they replace.
- A write that names a range far past the end of its file, to replace
  the whole of it, is judged by the bytes the file holds. A caller
  cannot get into the reserve by naming a long range.
- navafs did not report sizes in statfs. It does now (below).

**Verified.**

- `full_test.go`. `TestFullStore`: a disk is filled; the store then
  refuses a longer file however the write names its range, rewrites a
  file in place 60 times, takes names away, takes new files in the
  room that makes, and has it all after a restart. `TestFullOfVersions`:
  versions of a file that stay held fill the disk; the store takes no
  more into memory than fits, and goes on when they are let go.
  `TestCommitFull`: a commit that finds no room. `TestRoomAfterLettingGo`
  and `TestRoomAfterSegment`: each of the four conditions for a pass,
  and none for files dropped before a commit. `TestRoomDuringCommit`,
  `TestFirstWrite`, and `TestGrowth` for the rule of "longer".
- The tests of a full disk passed 300 runs in a row after the last two
  faults were corrected; before, one failed about once in 60.
- navafs: `TestDiskFull` fills a 64 MB disk through 9P, checks what is
  refused and what goes on, and restarts. `TestDotlRename` now writes
  the files it renamed within a directory, forward and back.
- All tests pass under the race detector. `TestCrash` seeds 1–40 pass.
  The copy of Go's source tree, the two experiments, `navafsx` and
  `navatest` pass as before.
- Each safeguard in these lists was removed in a scratch copy, and a
  test failed for each: 25 of the full disk; 28 of the sweep and the
  allocator; 18 of the chain; 17 of the hold rule; 14 of the mark; 13
  of entry leaves; 9 of the format; 36 of navafs. Four of the full
  disk's were missed at first, and the tests named above for the room
  during a commit, the dropped block, the first write and the count of
  uncommitted bytes were written for them.

### The mark's memory limit and the sizes, as built

The disk format does not change.

**The limit** (`mark.go`).

- `Config.Markmem` is the most that the mark's lists of live blocks
  may take, in bytes. `DefaultConfig` has 64 MB, which is the lists
  of 16 million live blocks. Zero is no limit.
- The mark keeps one list for each segment and grows it itself, by
  the steps that `append` would take, so it knows what the lists
  take. When a list must grow and the limit has no room for the
  step, the mark drops the longest list it has at that moment, which
  is the growing one if none is longer. It keeps the length as the
  segment's count, and from then on counts the blocks it meets in
  that segment without listing them.
- That is the rule of section 7: the segments with the most live
  blocks are the ones least worth sweeping.
- The sweep leaves a segment without a list as it is. `Starts`
  returns false for one, so that no caller takes a missing list for
  an empty one, and `IsLive` calls every block of it live.
- The count of a segment without a list is of IDs met, not of
  blocks: a block that two blocks name is counted twice, there and
  in `Mark.Blocks`.
- `Mark.Memory` is the most that the lists took, and `Mark.Dropped`
  the number of lists dropped.
- The mark now refuses an ID past the end of the disk. Before, it
  recorded one that named plain data without looking.

**Limits of the limit.**

- It covers the lists only. The mark also keeps the set of the
  blocks it has read, one entry for each index node and entry leaf,
  and 40 bytes for each segment, which is 2.6 MB for a terabyte.
  When a list grows, the array it leaves is Go's garbage until the
  collector of the Go runtime takes it.
- "Longest at that moment" depends on the order of the walk. A
  segment that ends with the most live blocks keeps its list if the
  mark meets its blocks late, after it has dropped others.
- The count is of blocks, not of bytes. A segment of many small live
  blocks with large gaps between them loses its list before a
  segment of a few large blocks and no gap. On a store whose live
  blocks need more than the limit, such a segment is never swept.
  No workload has been measured for it.
- The default is a guess.
- The lists take more than four bytes for each live block. A list
  holds a block once for each ID met that names it, until the mark
  ends and sorts it; and a list's capacity runs ahead of its length
  by up to a quarter. On the copy of Go's source tree, read back
  through navafs, the lists took 104 KB for 13,120 live blocks, eight
  bytes each: navafs holds every file it has looked up, so the mark
  meets each file's root twice, as a held root and in its directory.
  After the removal of 4,796 names the figures were 65 KB for 7,823
  blocks. No list was dropped in either.

**The sizes** (`Store.Space`, and `Statfs` in navafs).

- `Space` returns three numbers of bytes. `Total` is the segments
  less their headers. `Free` is what lies in free blocks less the
  blocks not yet committed, which is the figure that a write is
  checked against. `Avail` is `Free` less the reserve: what a write
  that makes its file longer may use.
- A store that has not counted its free space does so for the first
  call, as it does for the first write.
- navafs reports them in blocks of 4,096 bytes as the blocks of the
  file system, those free, and those available. It reports no count
  of files: it has no limit on them.

**What the sizes leave out.**

- Space that files on the disk gave up is not free until a pass of
  the collector lists it, and a pass runs only when a write finds no
  room. After files are removed, `df` shows the room they left only
  after the next pass. A program that asks before it writes may be
  told of less room than a write would find. The pass in the
  background (below) narrows this only in part.
- Until the next commit, the uncommitted blocks that later writes
  replaced count as taken. In the test, a 1 MB file written through
  9P took 5 MB from the free figure until the commit, and 1 MB after
  it. The same count decides whether a write is let in; there the
  store commits before it refuses.

**Verified.**

- `mark_test.go`. `TestMarkLimit`: on a store of eight segments with
  6 to 48 live blocks each among garbage, marks with six limits,
  from one that every list fits to one that none does. Each keeps
  within its limit, reads the same blocks as a mark with no limit,
  has the same lists for the segments it kept, and has a count no
  less than the live blocks for the others. `TestMarkDrop` drives the
  lists directly: the longest is the one dropped; the growing one,
  when it is the longest; the blocks met afterwards are counted; an
  ID past the last segment is refused.
- `sweep_test.go`. `TestCollectLimit`: a pass with half the memory
  that the lists need sweeps the segments whose lists it kept and
  leaves the free lists of the others as they were. A second pass
  with no limit sweeps those. The blocks read the same after a
  restart.
- `full_test.go`. `TestSpace`: a new disk is all free; a file takes
  its room when it is written; when a longer file is refused, less
  than it needs is available and the reserve is free; what is let go
  is free after a pass; a store that was just opened reads the lists
  to answer.
- navafs. `TestDotlMisc` checks the three figures of statfs on an
  empty disk, after a 1 MB file is written, and after it is
  committed. `TestDiskFull` checks that the full disk reports nothing
  available and no more than the reserve free.
- The four new tests of the store passed 200 runs in a row.
- All tests pass under the race detector. `TestCrash` seeds 1–40
  pass. The copy of Go's source tree, the two experiments, `navafsx`
  and `navatest` pass as before.
- Each safeguard in these lists was removed in a scratch copy, and a
  test failed for each: 27 of the mark, 13 of them for the limit; 29
  of the full disk, 4 of them for `Space`; 40 of navafs, 4 of them
  for statfs; and as before 28 of the sweep and the allocator, 18 of
  the chain, 17 of the hold rule, 13 of entry leaves, 9 of the
  format.

### The pass in the background, as built

The disk format does not change.

Until now the collector ran only when a write or a commit found no
room, and the writer waited for the whole pass.

**When a pass begins.**

- `Config.Lowwater` is the mark, 128 MB in `DefaultConfig`. Zero is
  no pass in the background.
- After each commit the commit's goroutine compares the room with
  the mark: the free bytes less the uncommitted blocks, the figure
  that writes are checked against. If the room is lower, a pass may
  find space that the last did not (the four conditions of "A full
  disk"), and no pass is under way, it asks the collector's
  goroutine for a pass and does not wait.
- The check is made once for each commit, in the commit's goroutine.
  Reads and writes pay nothing for it.
- The store has one more goroutine, which runs these passes one at
  a time.

**When the next begins.** This rule is mine; section 7 has none.

- After any pass, the next in the background begins when the room
  is below half of what that pass left, or below the mark if that
  is less.
- Without such a rule, a store that stays below the mark would run
  a pass after every commit, and each pass is a whole mark. With
  it, a pass begins only after writes have taken half the room that
  the last one left.
- A pass that leaves more than twice the mark sets the mark again.

**Who waits.**

- A pass takes the promise of room when it begins, before it has
  found anything. A write or a commit that finds no room while a
  pass is under way therefore waits for it, and then runs a pass
  of its own only if there is something new to find. Without the
  wait, the write would have been refused while the room it needed
  was being listed.
- Nothing else waits. Reads, writes with room, and commits go on
  beside the pass, as they did beside `Collect`.

**Close.** `Close` stops a pass in the background. The mark looks
before it reads each block, and the sweep before it takes each
segment. A pass that has begun to write its lists finishes: two
syncs. A pass that was stopped has written no list.

**Failure.** A pass in the background that fails leaves the store
working and the space still to be found. `Stats` shows the error.
A write that comes to need the room runs its own pass and is given
the error.

**Limits.**

- The mark is a guess: the reserve, 16 MB; the uncommitted data
  that starts a commit, 64 MB, because the check is made only at a
  commit; and 48 MB for what is written while the pass runs. If a
  pass takes longer than the room lasts, the writer waits for it as
  before.
- The rule of the half delays what `df` shows. On a disk kept
  nearly full, the room of removed files is not listed until writes
  have taken half of what the last pass left, or a write is refused.
  Above the mark no pass runs at all, and the room of removed files
  is not reported until the store comes below it.
- Each pass in the background is a whole mark, with its reads. No
  workload has been run to see what they cost a store under load.

**Verified.**

- `background_test.go`, on a disk of eight segments. `TestLowWater`
  counts the commits that ask for a pass: none above the mark; each
  one below it until a pass runs; none when there is nothing to
  find, even with the room below where a pass begins; with something
  to find, none until half the room is gone; none while a pass is
  under way. `TestBackgroundPass`: files are let go, a commit leaves
  little room, and the pass that it starts lists their space; no
  write waits or is refused, and `Close` leaves no goroutine.
  `TestWriteWaitsForPass` and `TestCommitWaitsForPass` hold a pass
  in its mark: a write with no room, and a commit with no free
  block, wait and then succeed, and one pass has run.
  `TestCloseStopsPass` stops a pass in its mark and after it: it
  reads nothing more and lists nothing. `TestBackgroundPassFails`
  damages a block that the mark must read.
- The crash test. A pass that `TestCrash` runs now meets a commit in
  the middle of its sweep, after the header of its first, second or
  third free block, when there is room for the commit without the
  collector: 72 such passes over seeds 1–40, all of which pass.
- navafs runs with the default configuration, and its disks of 64
  MB are below the mark from the first commit, so every test of
  navafs runs beside these passes. They passed 12 runs in a row
  under the race detector.
- The six tests of the store passed 400 runs in a row under the race
  detector, before `TestBackgroundPassFails` was added.
- All tests pass under the race detector. The copy of Go's source
  tree, the two experiments, `navafsx` and `navatest` pass as
  before.
- Each safeguard in these lists was removed in a scratch copy, and a
  test failed for each: 49 of the full disk, 20 of them for the pass
  in the background; and as before 28 of the sweep and the
  allocator, 27 of the mark, 18 of the chain, 17 of the hold rule,
  13 of entry leaves, 9 of the format, 40 of navafs.
- One of the 20 was missed at first: with the test for something to
  find taken out of the rule, no test failed, because the test of
  it never brought the room below where a pass begins.
- Two older safeguards turned out to be caught by chance only. With
  the allocator taking free blocks too small for it, `TestReuse`
  passed in 1 run of 60; with a segment taken during a pass left
  open to the sweep, `TestCollectConcurrent` passed in 11 of 100.
  `TestReuse` now has the allocator take every list of a copy of
  the disk, and `TestSweepLeavesTaken` holds a pass in its mark
  while commits fill two segments. Each now fails every time.

## 6. The cleaner

### The question

The log only grows: `ErrFull` is final. Step 3 must reclaim dead blocks.

The working intuition was this: because the log keeps related blocks
close, dead space will form adjacent regions, and fragmentation will be
slight. The discussion tested that intuition by measurement and against
the literature on garbage collection, in memory and on disk.

The constraint on block IDs makes moving a live block expensive. The
cleaner must rewrite every parent that points to the block; a parent is
immutable, so the rewrite copies the path to a root; and a block shared
with a retained snapshot has several such paths.

In the current code, subtrees are shared only among versions of one file
and through application blocks that hold root IDs. Step 5's splice
between files would add a third kind of sharing.

### What was measured

**Liveness maps of the real store** (`gcmap_test.go`). The store ran with
default settings on a 1 GB memory disk. The log was written once to the
end. A trace from the live roots then classified every block on disk.

| Workload | Segments wholly dead | Segments at most 10% live | Dead bytes in runs of 1 MB or more |
|---|---|---|---|
| 128 MB file, random 1–64 KB overwrites, sync every 64 writes | 7 of 58 | 39 | 73% |
| Same, sync every write | 6 | 40 | 71% |
| Same, 90% of writes to 10% of the file | 0 | 44 | 66% |
| Same, four snapshots retained | 0 | 25 | 58% |
| Whole files of 1 KB–4 MB created and deleted | 24 | 39 | 96% |
| Same, deletes favour young files | 3 | 32 | 95% |
| Eight files appended in records of 0.1–4 KB | 0 | 58 | 41% |

Findings:

- The intuition holds for adjacency. Most dead bytes lie in runs of 1 MB
  or more, and at most 5% lie in runs under 64 KB.
- It fails at the segment grain. A residue of live leaves, 1–10% of a
  segment, pins most old segments. Freeing only whole segments recovers
  41% of them at best and none in three workloads.
- The survivors are scattered. In the append workload, 97% of live bytes
  sit in runs of a single leaf.
- Index nodes are a small share of what is written: 0.6% of bytes when
  commits are batched, 7.8% when every write is synced. The test file
  was 128 MB, so its root was a few entries. A much larger file synced
  on every write rewrites two full nodes per write, which by arithmetic
  roughly doubles the share.
- The live index of a 128 MB file is 0.04 MB, about 1/3500 of the data.
- Leaf rewriting dominates some workloads. Appending 2 KB records
  rewrote the 57 KB tail leaf at every sync: 881 MB written for 92 MB of
  data.

**Steady-state simulation** (`experiments/gcsim`). One pass of the log
flatters the result, because no space has yet been reused. A block-level
simulator modelled a 2 GB disk with the same block sizes, warmed it with
three capacities of writes, and measured three more. It compared two
mechanisms. *Cleaning* evacuates the live blocks of a victim segment, as
Sprite LFS does. *Threading* writes new fragments into existing holes of
at least a given size and moves nothing. Each cell gives write
amplification, then megabytes per second of user writes on a hard disk
(150 MB/s, 8 ms per seek).

| Workload, policy | 50% full | 70% | 80% | 90% |
|---|---|---|---|---|
| Random leaf overwrites, cleaning (greedy) | 1.27, 55 | 1.94, 36 | 2.84, 25 | 5.83, 12 |
| Random leaf overwrites, threading (holes ≥ 64 KB) | 1.00, 26 | 1.00, 13 | 1.53, 13 | 4.59, 11 |
| 90/10 skew, cleaning (cost-benefit, separate log for survivors) | 1.24, 56 | 1.47, 48 | 1.99, 35 | 3.57, 20 |
| 90/10 skew, threading (holes ≥ 64 KB) | 1.00, 18 | 1.00, 12 | 1.27, 12 | 3.03, 12 |
| Whole files, cleaning (greedy) | 1.24, 62 | 1.90, 37 | 2.86, 24 | 6.77, 10 |
| Whole files, threading (holes ≥ 256 KB) | 1.00, 84 | 1.00, 58 | 1.01, 46 | 2.89, 21 |

Findings:

- For whole-file workloads, threading copies nothing up to 80% full and
  is faster than cleaning at every fill level, on a hard disk as well.
- For random overwrites inside large files, the holes shrink to one to
  four leaves. Threading still copies nothing up to 70% full, which is
  what matters on flash. On a hard disk the short write runs
  (121–261 KB) make it about half as fast as cleaning.
- Under skew, cleaning with cost-benefit selection and a separate log
  for survivors is the best hard-disk policy.
- At 90% full every policy is slow.
- Threading scatters file data: the mean file extent fell from about
  300 KB under cleaning to 150–270 KB.

**Limits of this evidence.** The workloads are synthetic. The liveness
maps come from one pass over a 1 GB store. The steady-state figures come
from a simulator, not from navawi's code, and the simulator ignores the
cost of finding and rewriting parents when a block moves. It models one
log, and no workload has concurrent writers. Its greedy figures agree
with the analytic values of Lomet and Luo (1.9, 2.7 and 5.3 at 70, 80
and 90% full), which lends it some credit and no more.

### What other systems do

**No surveyed system relocates shared blocks with physical pointers
unless it keeps a reverse map or an indirection.**

- ZFS has physical pointers and never delivered block-pointer rewrite.
  A block reached from many snapshots and clones needs a table from old
  locations to new for the whole pass. For device removal ZFS added an
  indirection confined to the removed device's address range.
- HAMMER2 is the closest relative of navawi: physical references, shared
  subtrees, no reference counts and no back pointers. It frees space by
  tracing all metadata from every root, and it never relocates.
- btrfs keeps a reference count and back references for every extent,
  updates them at every copy-on-write, and relocates through them. An
  experimental remap tree now replaces pointer correction with an
  indirection for relocated block groups.
- Backlog (Macko et al.) shows that a log-structured reverse map can be
  cheap: about 0.01 extra block writes per block operation, and 2.5–6.3%
  of the data size.
- WAFL stores a physical and a virtual address in each pointer.
  bcachefs gives every extent one owner, found through a backpointer,
  and represents snapshots as versions of keys in one tree.
- Sprite LFS, F2FS, NILFS2 and RAMCloud relocate through an inode map,
  a node address table, a block address table and a hash table.

**Liveness.** Four methods exist: trace from the roots; account for
deaths as they happen; ask a block's owner whether it still points to
the block; and consult an indirection table. Two matter here.

- The trace is cheap in navawi, because a mark reads index nodes only.
- ZFS accounts for deaths by birth time. A superseded block born after
  the latest snapshot is free at once; an older one goes on a dead list
  for the snapshot's deletion. The rule requires a linear history of
  versions; arbitrary sharing defeats it in every system surveyed.

**Policy.**

- Sprite's write cost is 2/(1−u) for a victim with live fraction u.
  Greedy selection is optimal only when all data is alike; under skew it
  leaves cold segments to hold free space captive.
- The Sprite cost-benefit formula as published could not be reproduced
  by Rumble. Using the age of the segment, (1−u)·segmentAge/(1+u),
  repairs it. The simulator used the published form.
- Placement matters more than selection. On the Alibaba block traces,
  separating blocks rewritten by the cleaner from new writes captured
  most of what the elaborate lifetime predictors achieve (SepBIT). The
  best predictor of a block's lifetime was the lifetime of the block it
  replaced.
- F2FS with only two logs left more than 75% of dirty segments over half
  valid; six logs were needed before empty and full segments became
  common. Published schemes use two to eight streams.
- Matthews et al. found cleaning cheaper than hole-plugging up to about
  85% full for random updates, and the reverse beyond. F2FS writes into
  holes only when fewer than 5% of its sections are free, and reuses
  freed space only after the next checkpoint.
- The systems surveyed reserve space for the cleaner: 5% in F2FS, 8% in
  bcachefs.
- Blackwell et al. found that a two-second idle rule put about 97% of
  cleaning in the background on NFS servers.

**In-memory collectors.**

- What transfers: choosing regions by the liveness totals of the last
  mark (G1, C4, Immix); mark state kept in side tables; refusing to move
  objects with many referrers; and the incoming-reference lists of the
  persistent-object-store collectors (Maheshwari and Liskov, PMOS),
  which are logged and never updated in place.
- What does not: forwarding pointers written into the old copy (Cheney,
  Shenandoah), since blocks are immutable; load barriers; and the quick
  release of C4 and ZGC, which depends on separating an address from its
  storage.
- Generational collection transfers in the wrong direction. Immutable
  blocks point only to older blocks, so the youngest part of the log can
  be collected exactly with no remembered set. The youngest segments
  are the fullest; the garbage that pins segments is old.

## 7. The design so far

The cleaner moves almost nothing. Each part below is marked as decided
or proposed.

### Block IDs (decided; built, section 5)

A committed block's ID is its disk offset. Blocks are aligned to 8
bytes, and the three bits that leaves free are tags.

| Bits | Meaning |
|---|---|
| 63–3 | Disk offset, with bits 2–0 taken as zero |
| 2 | Spare; zero |
| 1 | The block holds no references |
| 0 | Uncommitted; the other bits are then a counter |

- ID 0 still means a hole. Offset 0 is a segment header, never a block.
- The flag means "holds no references", not "level 0". A navafs
  directory block is a leaf of its file's tree, but it holds root IDs.
  Plain data blocks have the flag set; index nodes and entry leaves
  (below) have it clear.
- The flag follows from the block's type, so a block still has exactly
  one ID. The store builds the ID at commit. Everything that hands out
  a committed ID returns the full one: `Id`, `Ref`, and the
  map from odd IDs. Applications treat IDs as opaque, as they do now.
- The ID becomes a disk offset in one place, `readBlock`, which checks
  the header against the ID: the magic, the type against the flag, and
  the checksum.
- Purpose of the flag: a pointer tells the marker whether to read the
  block.
- The length of the block was in bits 63–50 from 2026-12-08 until
  2026-12-10, and was built so. Its purpose was to let the marker work
  out the free extents from the ends of the live blocks. It capped the
  disk at 1 PiB, which the author rejected. The free list (below, in
  the garbage collector)
  removes the need: free blocks point to one another, and no length of
  a live block is ever wanted.

### Entry leaves (decided)

The author's design of 2026-12-10, since built (section 5). It replaced
the `DataType` contract, under which the store could not find the IDs
in a committed leaf.

- An entry leaf holds fixed-size entries. The first 8 bytes of each
  entry are an ID, stored as the store stores it in an index node; the
  rest belongs to the application. An index node already has this
  shape, with 16-byte entries.
- The block type gives the entry size: `BTEntryN`, for N from 1 to 64,
  holds entries of 16×N bytes. The header does not change. An
  application no longer has a type number of its own.
- The mark, the commit and the cleaner find every ID from the block
  alone. `RegisterDataType` and the `DataType` interface go.
- Two ID values are reserved, and the mark skips both. `IDNull` (0) is
  the empty file, as it is throughout the store's interface: a `Write`
  on it makes a file. A hole reads as zeros, so a hole in a file of
  entries is a run of entries that name the empty file. `IDInval` (2)
  can never be a valid ID: an entry may hold it, and every call that
  takes a root refuses it. What an entry with `IDInval` signifies is
  the application's affair. Both have a zero offset field, which no
  block can have; `Write` refuses any other such value.
- The store cuts entry leaves only between entries. It rounds the leaf
  limit down to a multiple of the entry size, and refuses a splice
  whose start, end or length is not a multiple. No ID then lies across
  two leaves, the commit patches an entry leaf as it patches an index
  node, and the bookkeeping of ID parts in `Write` goes (`blockRef`,
  `placeRefs`, `copyFrom`, `clipRefs`). Without the rule the mark could still join neighbouring
  leaves, since it knows each leaf's offset in its file, but the commit
  walks a list of blocks and would need that bookkeeping.
- navafs: a directory stays one file of entries sorted by name, found
  by binary search over entry numbers. The 0xFF marker, the fixup bits
  and the seven-bit root go.
- The navafs entry is 64 bytes (`BTEntry4`). Measured on 2.5 million
  names (a Go tree, `/usr`, a home directory): median 13 to 14 bytes,
  65 to 81% of files in one entry, 76 to 87 bytes per file against 79
  to 84 in the old format.

  | Offset | Head entry | Bytes |
  |---|---|---|
  | 0 | Root, or `IDNull` for an empty file | 8 |
  | 8 | Qid path | 8 |
  | 16 | Length | 8 |
  | 24 | Mode | 4 |
  | 28 | Mtime | 4 |
  | 32 | Qid version | 4 |
  | 36 | Uid number | 4 |
  | 40 | Gid number | 4 |
  | 44 | Name length | 2 |
  | 46 | First 18 bytes of the tail | 18 |

  A continuation entry is `IDInval` and the next 56 bytes of the tail.
  The tail is the name; for a symlink or a device, a 2-byte length and
  the target or device string follow it. Zeros pad the last entry. A
  file's entries are its head and every entry after it that carries
  `IDInval`; a search that lands on a continuation steps back to the
  head.
- Dropped from the navafs entry: the Qid type (the mode gives it), the
  uid and gid names (the user table gives them from the numbers), and
  the muid. A 9P2000 stat reports the owner as the last modifier.
- The super is one 128-byte entry (`BTEntry8`): the root directory's
  fields and the next path number. The root table names it.
- Cost: the mark reads whole directory leaves to use an eighth of them.

### The garbage collector (design for review, 2026-12-10)

This part replaces the earlier outlines of the mark, the free list and
the reuse of holes. It is written to be corrected. What the author has
decided is marked so; everything else is proposed.

Decided, and taken as given:

- The cleaner is a garbage collector: a mark from the roots. Nothing
  counts references.
- Live blocks stay where they are. An ID is a disk offset.
- Free space is a list in each segment. The segment header points to
  the first free block, and each free block to the next.
- No ID and no entry carries a block's length.
- An extent is reused only when nothing can point to it.

The collector has three parts. The **mark** finds the live blocks. The
**sweep** turns the space between them into free blocks on the lists.
The **allocator** writes new fragments into free blocks. A fourth part,
the **commit chain**, is what lets a commit write into scattered free
blocks and still survive a crash; it is also the checkpoint of step 4.

Terms. The *body* of a segment is the segment without its header. A
*gap* is a maximal run of bytes in a body that no live block covers. A
*free block* is a gap that is on its segment's list.

#### 1. The roots

- **Durable roots.** The store keeps one file of entries, the root
  table, which names every root an application wants kept. Each commit
  records the root table's ID (below). The mark starts from the root
  table of the last durable commit and of the last checkpoint.
- **Roots in memory.** Every root that a program holds: one returned by
  `Write` and not yet forgotten, or one taken from a held file under the
  rule of "No pointer to a reused extent".
- **The freeze.** The mark begins by fixing its root set under the block
  cache's lock, in one pass over the uncommitted blocks like the pass
  that precedes every commit. It collects each held root that is
  committed, and each committed ID that an uncommitted block reachable
  from a held root refers to. The lock is held for that pass only.
- **Why this is enough.** A committed block never changes. A new block
  can refer only to blocks that a held root reaches or to blocks born
  after the freeze. So a block that the frozen set does not reach, and
  that was on the disk at the freeze, is garbage for good, whatever
  programs do while the mark runs and whatever a crash undoes.
- Until the root table exists, the mark takes its durable roots from
  its caller. navafs would pass its super.

#### 2. The mark

- It walks down from the frozen roots. For each ID it meets, it records
  where the block starts. If the ID's flag says the block holds IDs and
  the block has not been visited, it reads the block, checks its
  checksum, and follows the IDs in it: the entries of an index node, or
  the entries of an entry leaf, skipping `IDNull` and `IDInval`.
- It reads no plain data. It reads through its own buffer, not the
  block cache, and takes no lock while it reads.
- If it cannot read a block that it must follow, the pass ends and frees
  nothing.
- **What it keeps.** For each segment, the list of the offsets in it at
  which live blocks start, four bytes each, and so also their count.
  Besides that, a set of the blocks it has read, so that a subtree
  shared by two versions is walked once.
- **Memory.** Four bytes for each live block. A terabyte of large files
  is 18 million leaves: 72 MB. A hundred million small files: 400 MB.
  If a configured limit is reached, the mark drops the lists of the
  segments with the most live blocks, which are the ones least worth
  sweeping, and keeps only their counts.
- **Reads.** The index nodes and the directories. A terabyte of large
  files has about 35,000 nodes, 280 MB. A hundred million files have 8
  to 13 GB of directories.

#### 3. The sweep

The sweep works on one segment at a time and needs no walk through the
dead blocks.

- **Which segments.** Only a segment that has not been written to since
  the freeze: every block in it was on the disk at the freeze, so the
  mark's list for it is complete. Among those, the segments with the
  fewest live blocks come first. A segment with n live blocks has at
  least its body less n blocks of the largest size in garbage, so the
  count alone gives a safe estimate.
- **The gaps.** The sweep reads the 16-byte header of each live block in
  the segment for its length. That is the only place a block's length
  comes from: its own header. The gaps are the body less the live
  blocks. In a segment worth sweeping the live blocks are few, and in a
  segment with none the sweep reads nothing.
- **Which gaps are listed.** Those at least as large as the largest
  block, 65,552 bytes, so that any block fits any free block. In the
  maps of section 6 at most 5% of dead bytes lay in runs under 64 KB.
  A smaller gap is left alone; it grows when its neighbours die.
- **The caches.** Before a gap is listed, the block cache, the disk
  cache and the map from uncommitted IDs give up whatever they hold of
  it.
- **Writing the list.** The sweep writes a free header at the start of
  each listed gap: a magic number, the gap's length, the offset of the
  next free block in the segment, and a checksum, 16 bytes. The list
  runs in order of address. It syncs, writes the segment header with
  the offset of the first free block and the total free, and syncs
  again. These are the author's two steps, done once for a segment.
  Many segments share the two syncs.
- **Why address order.** If a crash keeps the new free headers and the
  old segment header, a walk from the old head passes from old free
  blocks onto new ones. Both lists ascend, so the walk never meets the
  same bytes twice. The space below the old head is unlisted until the
  next sweep, and nothing is damaged.
- **When it stops.** When the lists hold the amount of free space asked
  for, or when no remaining segment promises a listed gap.

#### 4. The allocator

- A disk that was just formatted has every body on its segment's list
  as one free block. There is then one way of writing, into free
  blocks, and no separate log tip.
- **Taking a segment.** The allocator takes the segment with the most
  listed space. It writes the segment header with an empty list and
  syncs, before it writes anything into the free blocks. Otherwise a
  crash could leave on the list a block that now holds live data. It
  then follows the list, one small read for each free block, stopping
  at a header whose checksum fails, and holds the free blocks in
  memory, in order of address.
- **Writing.** A commit puts a fragment at the start of what is left of
  the current free block: the blocks that fit, in the order of the
  uncommitted list. When the next block does not fit, the commit goes
  on in the next free block with another fragment. What was left over
  is unlisted until the next sweep.
- **A segment in use** is marked as written to since the freeze, so the
  sweep of the pass in progress leaves it alone.
- **Close** writes the free blocks it still holds back to their
  segment's list, by the sweep's two steps.
- **Running low.** When the listed space falls below a mark, a pass
  starts. When none is left, writers wait for the pass. A reserve that
  only the collector's own writes may use keeps that from deadlock.

#### 5. Commits and recovery

A commit that writes into several free blocks cannot rely on one
fragment with one checksum, and the log no longer ends at one place
that a scan can find.

- **The chain.** Each fragment's header holds the fragment's number,
  one more than the last; the address where the next fragment will go;
  and the ID of the root table as of that fragment. The allocator knows
  the next address because it holds the free blocks in memory, and it
  takes the next segment before it fills the last free block of the
  current one.
- **A commit** writes its fragments and then syncs once. Blocks refer
  only to blocks earlier in the uncommitted list, so any leading part
  of the chain is a consistent state, as it is today.
- **The checkpoint** is a small record in one of two fixed places at
  the start of the disk, written by turns: a fragment number, the root
  table's ID, and the address of the next fragment. It is written at
  intervals, so that recovery has a bounded chain to follow, and at
  `Close`.
- **Recovery** takes the newer valid checkpoint and follows the chain.
  It accepts a fragment whose checksum holds and whose number is the
  next. The last one accepted gives the root table. The free blocks
  the allocator held are not known after a crash, so recovery takes a
  new segment and writes a checkpoint that names the new place.
- **What goes.** `Find`, the segment trailers and their sealed mark,
  and the walk that mount makes to find the active segment. Mount
  reads the checkpoint and the segment headers.
- The fragment number is also the birth time that offsets cease to be.

#### 6. What a crash leaves

| Crash during | State after recovery |
|---|---|
| The mark | Nothing was written |
| The free headers of a sweep | The old list, which may run onto new free blocks; all of it is free |
| The segment header of a sweep | The old header or the new, by the atomic write of one sector |
| Taking a segment, before the sync | The list as it was; nothing was written into it |
| Taking a segment, after the sync | The segment's free space is unlisted until the next sweep |
| A commit's fragments | The chain ends at the last whole fragment; later ones are garbage in space that is unlisted |
| A checkpoint | The other place holds the one before |

Nothing in the table damages a live block. The worst is space that
stays unlisted until the next pass. The design assumes that a device
never leaves a sector half written: a free header or a segment header
shares its sector with live bytes of a neighbour.

#### 7. Beside normal work

- The mark runs while programs read and write. It needs the block
  cache's lock only for the freeze.
- The allocator writes only into free blocks, which no root has reached
  since before they were listed, so it cannot disturb the mark.
- The sweep and the allocator never work on the same segment: the
  sweep skips a segment written to since the freeze, and the allocator
  does not take a segment that the sweep is writing.
- Reads are untouched. A commit differs from today's only in where its
  fragments go.

#### 8. Cost

| Work | Reads | Writes | Memory |
|---|---|---|---|
| Mark | Index nodes and directories, once each | None | 4 bytes for each live block, and the set of blocks read |
| Sweep of a segment | 16 bytes for each live block in it | 16 bytes for each listed gap, and the header | The segment's gaps |
| Taking a segment | 16 bytes for each free block | The header | The segment's free blocks |
| A commit | None | Its fragments, as today | As today |

No block is copied, so the collector adds nothing to the bytes written
for each byte of data. What it does not cure is space in gaps smaller
than a block, and the scattering of a file's blocks; evacuation (below)
remains the remedy if measurements call for one.

#### What this changes on the disk

A new format version, with:

- the segment header: the offset of the first free block, the total
  free, and a checksum; the trailers go;
- the free header, 16 bytes, at the start of each free block;
- the fragment header: the number, the next address, the root table;
- the checkpoint record, in two places at the start of the disk.

The block header and the ID do not change.

#### What is not settled

- **The smallest listed gap.** One largest block is simple and fits the
  maps of section 6. A store of small files may strand more space in
  smaller gaps. The file-system workloads must be measured for it.
- **The mark's memory limit** is built (section 5); its default, 64
  MB, is a guess. What a pass costs on a hundred million files is
  arithmetic so far.
- **When a pass begins in the background.** The mark, 128 MB, is a
  guess, and so is the rule that the next pass waits until half the
  room is gone (section 5). Both want a workload that keeps a disk
  nearly full.
- **The interval between checkpoints**, which bounds the chain that
  recovery follows.
- **Reading every segment header at mount**: 65,536 small reads for a
  terabyte. The checkpoint could hold the totals.
- **Several logs.** Each would hold its own segment and its own chain,
  as "Commits across several logs" describes. The design above is for
  one.

#### The order of building

1. The mark, read-only, with roots from its caller. It needs nothing
   else, checks a disk, and gives the pass's cost in reads and memory.
   **Built (section 5).**
2. The root table, the chain, the checkpoint and the hold rule.
   **Built (section 5).**
3. The free list, the sweep and the allocator. **Built (section 5)**,
   with the pass that starts when free space runs low. Section 5
   lists where the build departs from the text above.

### No pointer to a reused extent (decided; the hold rule is built, section 5)

Decided: the store reuses an extent only when nothing can point to it.
It does not guard against such pointers after the fact: references
carry no checksums. A pointer can sit in four places, and each is
closed by construction.

- **On disk, in a block that a root reaches.** The mark frees an extent
  only if no root in the frozen set reaches it, and a block that no
  root reaches is never read again.
- **In an uncommitted block.** The frozen set includes the roots held
  in memory, and the mark follows them through uncommitted blocks into
  committed ones. Entry leaves (above) give it every ID in a leaf,
  committed or not.
- **In the caches.** The entries of the block cache, the disk cache and
  the map from uncommitted IDs that fall in a freed extent are dropped
  before the extent is reused.
- **In an application's hands.** A root is usable only while it is held,
  and only the store grants a hold: `Write` for the root it returns; the
  root table of the checkpoint for a named root; and a call that takes
  the ID at a given offset in the data of a held file, which the store
  reads itself. Each held root thus derives from a held root, so the
  frozen set reaches it or holds it. Every call that takes a root
  refuses one that is not held, and `Write` refuses an entry that names
  one. The check is made once a call, on the root, under the lock that
  the root's lookup takes already; no block below the root is checked.
  An application cannot make a root from a number it kept or decoded.

`Find` went with the root table. navafs takes each root through the
call above (`Ref`), from the directory's held root.

What this does not cover is a device that reports a write durable and
drops it. That is not a pointer to a reused extent, and nothing here
detects it.

### Several logs (decided in outline; the assignment rule is proposed)

Decided: a fixed, configurable number N of simultaneous logs. A log or
region per file is too fine: it leaves too many segments half empty.
There is no separate log for index blocks; an index node travels with
its file's leaves.

N bounds the costs: at most N partly filled segments (128 MB for N = 8),
and at most N seeks per commit on a hard disk. N must be configurable
down to 1.

Proposed assignment rule:

1. A write goes to the log that holds the block it supersedes. A file
   then stays in its log with no file identity; the lookup is one index
   into a per-segment table.
2. A new file goes to the log with the fewest files currently being
   written. That keeps concurrent writers apart.
3. One log is reserved for cleaner survivors, once evacuation exists.
4. Within a fragment, blocks are ordered by file. A fragment is all or
   nothing, so the order within it does not affect crash safety.

What balancing by load alone would and would not give: it reduces
interleaving among concurrent writers, and it narrows the cleaner's
search to the files of one log. It does not separate lifetimes, since a
random share of the files has the same mix of hot and cold as the whole.
Nor does it keep a rewrite close to the rest of its file once a log
holds many files; that needs holes near the file's blocks to be reused.

A later refinement is to move a block to a hotter or colder log by the
lifetime of the block it replaced (SepBIT's predictor). It handles skew
inside one file, and it pulls a file's blocks apart. It waits for
traces.

### Commits across several logs (proposed)

Write order alone cannot keep references pointing at durable blocks once
a commit writes to several logs. A directory block in one log can name a
file root in a second, while a directory in the second names a root in
the first; neither fragment can safely go first.

So a commit needs a record. Each fragment of a commit carries the
commit's number and the count of its fragments. One fsync follows them
all. Recovery discards the last commit if any of its fragments is
missing or damaged. Only the unsynced tail needs the check.

The checkpoint records each log's tip. Each fragment names where its
log's next fragment goes, and recovery follows those chains from the
checkpoint. This replaces the rule that the log ends at the first
invalid fragment.

A later possibility: `Sync(root)` could write only the blocks that root
needs. Nothing requires it now.

### Evacuation (the table is decided; the rest is proposed)

- Evacuate a region only where that is cheap (at most about 10% live),
  or where a hard disk under random overwrites needs long runs.
- Walk down from the roots and rewrite each victim block and its
  ancestors as an ordinary commit does.
- A table from old IDs to new lets a shared block move once. It exists
  in memory for the duration of the pass, never reaches the disk, and no
  read consults it. This is accepted.
- Survivors go to their own log.
- The victim's space is free once the commit that replaced the roots is
  durable.
- For each candidate region, compare the seeks that threading would cost
  with the copying that evacuation would cost, and take the cheaper
  (Matthews's adaptive method).

### Running beside normal work (proposed)

- **The mark** runs fully in parallel, for the reasons given above.
- **Hole reuse** is the commit path itself and adds no concurrency.
- **Evacuation** never makes a read wait: the old copy of a moved block
  stays valid until its region is released. Writes are the difficulty,
  because the application holds the root, not the store. If the cleaner
  and the application both derive a new root from the old one, one is
  lost. A relocation must therefore be serialized with the owner's
  writes to that file. Two forms:
  - *Through the owner.* The cleaner tells the owner that a byte range
    of a file should move, and the owner rewrites it in its own write
    path, as F2FS marks pages dirty and lets writeback move them. For a
    hierarchy such as navafs, the data type must map a reference in a
    directory block back to the file it names.
  - *Through the root table.* Where a root is a named root with no other
    holder, the cleaner rewrites the path and replaces the name's root
    by compare-and-swap, retrying if a writer got there first. Retained
    snapshots are the easy case.
- **Holding roots.** The frozen root set must include roots that
  programs hold in memory. Today only a root returned by `Write` stays
  live until `Forget`, and navafs uses roots it decoded from directory
  entries; if such a file were removed while open, the cleaner could
  free its blocks under the reader. The part "No pointer to a reused
  extent" above gives the rule that closes this.
- **Contention.** The cleaner must be throttled. A mark that reads
  through the block cache would evict hot blocks and contend for the
  cache's lock; it should read through its own small buffer. When free
  space runs low, writers must wait for the cleaner, and a reserve that
  only the cleaner may use keeps that from becoming a deadlock.

### Not pursued

- Separate regions for index and leaf blocks (dropped, 2026-12-08). The
  costs of dropping them are recorded above: the mark reads scattered
  nodes, and the index fragment cannot serve as the commit record.
- A log or region per file (rejected, 2026-12-08).
- A reverse map in the manner of Backlog. It remains possible and is
  hard to justify while a full mark reads so little.
- Any ID-to-location map.
- Reference counts, or birth times with lists of dead blocks. The
  cleaner is a garbage collector, so that nothing has to count
  (2026-12-10).
- A block's length in its ID, or a file's size beside the ID in an
  entry (both built and removed, 2026-12-10).

## 8. Open questions

- **What flash first implies** (decided, section 4). The mark and hole
  reuse are nearly the whole cleaner; the figure of merit is write
  amplification, not seeks; evacuation and several logs wait for
  measurements. The store should tell the device which extents are
  free (discard), which the `Disk` interface cannot yet do.
- **The mark on many small files.** The mark reads every leaf that
  holds IDs. For 100 million files at about 80 bytes an entry that is
  8 GB of directories. The estimate in section 7 covers large files
  only.
- **May the cleaner give a retained snapshot a new root ID,** the name
  in the root table staying fixed? If not, blocks pinned by snapshots
  stay where they are, as in ZFS.
- **Confirmation of the proposals** in section 7: the mark, hole reuse,
  the assignment rule, the commit record, the call to hold a root.
- **Leaf rewriting.** No cleaner removes the cost of rewriting a 57 KB
  leaf for a small change. Reducing it would lower the cleaner's load
  more than any policy.
- **Read locality** under hole reuse, on hard disks above all.
- **The checkpoint** of step 2 is undesigned. It must hold the format
  version, the named roots, each log's tip, the commit number and the
  free-extent map.
- **Step 5's splice between files** would let files share subtrees. It
  would weaken the rule that a file stays in one log, and any rule that
  assumes one parent per block.

## 9. Evidence required before deciding

Candidate workloads, most realistic first:

1. **A real file system on navawi.** Either navafs over 9P driven by
   real programs (unpack and build a source tree, git operations,
   SQLite); or navawi as a block device under ext4 or XFS, which needs
   the NBD front end of step 6. Both are practical on Linux: the
   kernel's 9P client can mount navafs over 9P2000.L. No such mount has
   been tried.
2. **Git-history replay.** Checking out successive commits of a large
   repository reproduces years of real create, rewrite and delete
   activity; Conway et al. aged file systems this way. A harness can
   apply the same operations to navawi directly, with no mount.
3. **Published block traces** replayed against one large navawi file as
   if it were a disk image: the MSR Cambridge server traces and the
   Alibaba Cloud traces that SepBIT used. Their availability and size
   have not been checked.
4. **Application workloads** with real fsync patterns, such as SQLite or
   a page store. This is the case where threading and cleaning diverge
   most.

Workloads from the systems navawi is meant for outrank any public trace.
Those are general-purpose desktop and server workloads (decided,
section 4): many small files, source trees, package installs, SQLite
and other databases with frequent syncs, and several writers at once.
Candidate 1 is the nearest to them.

Two methods of measurement:

- **Record and replay.** Run the real store on a large disk under a real
  workload, log each block's birth, size and death, and feed the log to
  the simulator in place of its synthetic generators. This tests
  policies against real block lifetimes before any cleaner code exists.
- **Build the mark and hole reuse, then measure the real code** at
  steady state. This is slower, and it also measures mark cost and
  recovery.

Numbers to compare: write amplification, mean write run, mean file
extent, segments that die whole, tips per commit, the index share of
bytes written, and the time of a mark.

The workloads so far cannot test the several-logs design. They have one
large file, or files written whole and one at a time. That design needs
traces with concurrent writers.

## 10. Next steps

The order, revised after a review of this note and confirmed by the
author on 2026-12-09.

1. Mount navafs with the Linux kernel's client and drive it with real
   programs. Run each workload at several leaf sizes
   (`Maxdatablocksz`): rewriting a 57 KB leaf for a small change may
   cost more than any cleaner (section 6).
2. Design the format in one piece, since each change breaks old disks:
   the ID format of section 7, 8-byte block alignment, the entry leaves
   of section 7, a commit number in the block header, and a format
   version. The version fits in the segment
   header's reserved bytes and need not wait for the checkpoint.
   **Done, but for the commit number.** Nothing needs it until extents
   are reused and offsets cease to be birth times (step 5), and a
   number for each fragment may serve as well as one for each block.
   With a version in the format, adding it later is a change of
   version, not a silent break.
3. Build that format and a read-only mark. **The format and the mark
   are built (section 5); the births and deaths, and the replay in the
   simulator, are not.** The mark records when blocks
   die, which nothing else in the store can tell; with births from the
   commit, the simulator can replay real lifetimes. The mark also
   checks a disk's consistency and gives its own cost.
4. Design and build the checkpoint of step 2: the named roots, the
   commit record, the chained fragments, and the rule that a root is
   usable only while held (section 7), with a crash test that covers
   them. It depends on
   no workload evidence, and hole reuse needs it even with one log.
   **Built (section 5)**, but for the commit record, which only
   commits across several logs need.
5. Build hole reuse with one log. Measure at steady state on flash.
   **Built (section 5); not measured.**
6. Decide, from those measurements, whether to build several logs and
   how much of evacuation.

## 11. Files and sources

### In this tree

| Path | Content |
|---|---|
| `crash_test.go`, `disk_test.go`, `navawi_test.go` | The tests of steps 1 and 4 |
| `entries_test.go` | The tests of entry leaves |
| `format_test.go` | The tests of the block ID, the alignment and the format version |
| `mark.go`, `mark_test.go` | The mark, with the limit on its memory, and its tests |
| `segment.go`, `chain_test.go` | The segments, their free lists, the allocator, the chain of fragments and the checkpoint; the tests of the chain |
| `roots.go`, `roots_test.go` | The root table and `Ref`, and their tests |
| `hold_test.go` | The tests of the hold rule |
| `sweep.go`, `sweep_test.go` | The collector's pass and sweep, and the tests of the free lists, the allocator and the reuse of space |
| `full_test.go` | The tests of a full disk: what is refused, what goes on, when the store looks for room, and what `Space` reports |
| `background_test.go` | The tests of the pass in the background: when it begins, who waits for it, how it stops and fails |
| `cmd/navafs/navafs_test.go` | The tests of navafs: an in-process server and ninep's client, in both dialects |
| `gcmap_test.go` | The liveness-map experiment. `go test -tags experiment -run TestExp -v .` It needs about 1 GB of memory per workload. |
| `experiments/gcsim/` | The policy simulator. `go run ./experiments/gcsim -nseg 128 -passes 3` reproduces the table above in about three minutes. |
| `reports/Navawi cleaner design research.md` | The full research report, with links to every source |
| `research_notes/Navawi cleaner design research/` | The notes behind the report, one file per subject; `navawi_measurements.md` and `experiments/` hold the raw output of the two experiments |
| `paper/`, `slides/` | The original paper and talk on the prototype |

The report was written before the decisions of 2026-12-08. Where it and
this note differ, this note is current. In particular the report does not consider several
logs, and one of its research notes estimated the index share at 20–30%
of bytes, which the measurements above refute.

### Papers and code

- Rosenblum and Ousterhout, "The Design and Implementation of a
  Log-Structured File System", 1992.
- Rumble, Kejriwal and Ousterhout, "Log-structured Memory for DRAM-based
  Storage", FAST 2014; Rumble's thesis, 2014.
- Matthews et al., "Improving the Performance of Log-Structured File
  Systems with Adaptive Methods", SOSP 1997.
- Blackwell, Harris and Seltzer, "Heuristic Cleaning Algorithms in
  Log-Structured File Systems", 1995.
- Lee et al., "F2FS: A New File System for Flash Storage", FAST 2015.
- Wang et al., "Separating Data via Block Invalidation Time Inference
  for Write Amplification Reduction in Log-Structured Storage" (SepBIT),
  FAST 2022.
- Lomet and Luo, "Efficiently Reclaiming Space in a Log Structured
  Store", 2020.
- Macko, Seltzer and Smith, "Tracking Back References in a
  Write-Anywhere File System" (Backlog), FAST 2010.
- Rodeh, "B-trees, Shadowing, and Clones", ACM TOS 2008.
- Conway et al., "File Systems Fated for Senescence? Nonsense, Says
  Science!", FAST 2017.
- Kesavan et al., "Efficient Free Space Reclamation in WAFL", FAST 2017.
- Maheshwari and Liskov, "Partitioned Garbage Collection of a Large
  Object Store", SIGMOD 1997.
- Tene, Iyengar and Wolf, "C4: The Continuously Concurrent Compacting
  Collector", ISMM 2011.
- Detlefs et al., "Garbage-First Garbage Collection", ISMM 2004.
- Johnstone and Wilson, "The Memory Fragmentation Problem: Solved?",
  ISMM 1998.
- OpenZFS sources and issue 3582 (block-pointer rewrite); the HAMMER2
  design and freemap notes; the btrfs relocation sources; the bcachefs
  "Principles of Operation".
