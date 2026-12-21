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
- The pass of the collector that begins in the background when room
  runs low (8074499; "The pass in the background, as built", section
  5). No change to the format.
- What the kernel mount needs (9ef1bb7; "Preparation for the mount,
  as built", section 5). No change to the format. On the author's
  mount the seven phases have passed at three leaf sizes ("The whole
  run", section 5). The kernel's write-back cache returns wrong
  data, and the script does not use it ("The first runs", section
  5).
- In 65cb151: the measurement of the files' extents, and a phase that
  reads back ("The extents of files and the read phase, as built",
  section 5). No change to the format. Both have run on the author's
  mount ("The second run", section 5): one log cuts the files of
  writers at once into pieces of a write or a leaf, and space that the
  collector freed cuts them little.
- In 65cb151: the gaps between the extents of a file, the store's
  counts of what it reads, and a file large enough to time for the
  `read` phase ("The gaps between extents and the reads of the disk,
  as built", section 5). No change to the format. They have run on the
  author's mount, on a disk of 8 GB ("The long run", section 5): at
  leaves of 4,096 bytes nearly every break in a file written beside
  others has another writer's data in it; a small leaf costs a reader
  nothing that shows; a pass costs in proportion to the live blocks.
- In 65cb151: a commit that no longer visits every root that is held
  ("The commit beside held roots, as built", section 5), and, for the
  workloads, a phase that fills a disk whose free space is in small
  holes and a reading of files that lie in pieces ("The holes phase
  and the third reading, as built"). No change to the format. All of
  it has run on the author's mount ("The run with the holes phase"): a
  refused write is cheap again; files in pieces take 3 to 12 % longer
  to read on NVMe; a disk of small holes gives back a fifth to two
  thirds of what was removed; and the store came to refuse every
  write, removals among them, until it was restarted.
- In 65cb151: the correction of that last fault ("The room in free
  blocks, as built"). A write is let in only for room that the free
  blocks are sure to have. **The disk format is version 4:** the
  record of a free list holds the number of its free blocks. It has
  run on the author's mount ("The run of the corrected store"): the
  store did not stick at any of the three leaf sizes, and a full disk
  of small holes gave up its copies.
- In c486656: a write that a commit
  makes room for no longer runs a pass of the collector ("The pass
  that a commit makes needless, as built", section 5). No change to
  the format. On the author's mount the `full` phase ran a third of
  the passes it had run, and a refused write waited a third as long.
  An emptied disk then reported 16 MB free and none available: the
  free space after a removal on a full disk was counted later than
  before.
- In c486656: statfs has the store
  look for the space of what was removed, where the room is below
  the low-water mark ("The space after a removal, as built",
  section 5). No change to the format. On the author's mount an
  emptied disk of 2 GB then reported 2,033 to 2,040 MB free.
- In 5ba14cd: blocks fitted to gaps,
  steps 1 to 3 ("Blocks fitted to gaps, as built", section 5). The sweep
  lists free blocks down to 4,152 bytes and the allocator puts each
  block into the smallest that holds it; the room that is promised
  is counted as before. The format stays version 4. In a trial on
  1 GB a disk of small holes takes a sixth to three quarters more
  than it did, no slower. On the author's mount, 2 GB, it wrote
  70 %, 43 % and 21 % of what had been removed at the three leaf
  sizes, where 60 %, 39 % and 16 % were written before; and the
  pieces of a file there now lie far apart.
- In 1e397c9: the allocator takes the
  nearest free block that holds a block, a small one before a large
  ("The nearest free block, as built", section 5). In the trial on
  1 GB it writes as much as the choice by size and puts the pieces
  of a file about where they lay before fitting. On the author's
  mount it wrote 70 %, 44 % and 23 % of what had been removed, and
  the next extent of a file lay within 64 KB of the last for 82 %,
  70 % and 7 % of the extents, where 35 %, 16 % and 1 % did with
  the choice by size.
- In eb86b64: the default leaf is 16,384
  bytes, where it was 57,344 ("The default leaf, as built", section
  5). The format stays version 4, and a disk written with another
  leaf opens as before.
- In ed83fde: the `holes` phase of
  the workloads has rounds ("The rounds of the holes phase, as built",
  section 5). After the first filling, each round removes every
  other copy on the disk and fills it again. In a trial on 1 GB the
  space that the first round left unused came back as its
  neighbours died, and on the mount (2 GB) the same: after five
  rounds the full disk holds 1,900, 1,881 and 1,816 MB of files at
  leaves of 4,096, 16,384 and 57,344 bytes, where after the first
  it held 1,712, 1,422 and 1,240. The first round at the largest
  leaf made 334 passes of the collector, where earlier runs of the
  same sequence made 33 and 12. The cause is found ("The passes
  of a full disk that takes small changes", section 5): on a full
  disk each small change that gets in costs the next refused write
  a pass that finds nothing. The author has decided to leave it.
- In cc6c6b8: a phase `thin` of the
  workloads, in which single files die among files that stay ("The
  thin phase, as built", section 5). Each round removes half of the
  files on a full disk, chosen at random, and fills the disk again.
  In a trial on 1 GB the full disk holds less with each round, by
  less each time: after five rounds 907, 869 and 778 MB of files at
  leaves of 4,096, 16,384 and 57,344 bytes, where the rounds of
  `holes` ended at 935, 919 and 894, and a long file lies in about
  two pieces. On the mount, on 2 GB, the full disk held 94, 90 and
  83 % of its size in files after five rounds, where the rounds of
  `holes` ended at 93, 92 and 89 %. At 57,344 bytes it had not
  settled.
- In ec33447: navafs counts the 9P requests
  that it begins and answers, with their bytes, and serves the
  stacks of its goroutines ("The request that had no answer",
  section 5). The run of `thin` on the mount hung in its fifth
  round: tar waited for an answer, and the server had no request in
  hand. The cause is not found. The counters and the stacks are to
  tell, the next time, whether the kernel, ninep or navafs lost the
  request. The three runs after it, with the counters, did not
  hang.
- In 5c50cc2: `Space` reports the bytes in
  the small free blocks that the store knows of, and the report of
  the workloads prints them for each round ("The small free blocks
  of a full disk", section 5). On the mount, after five rounds of
  `thin` on 2 GB, the small free blocks of the full disk, which
  took nothing, hold 2, 128 and 282 MB at leaves of 4,096, 16,384
  and 57,344 bytes: 0.1, 6 and 14 % of the disk. What the full disk
  loses in files from round to round, it gains in them.
- In b857d59, a finding with no change
  of code: why those small free blocks take nothing ("Why the small
  free blocks take nothing", section 5). In a trial, three fifths of
  them at the default leaf are the ends of free blocks that the
  chain left when the next block did not fit, which the allocator
  does not keep; a quarter were held by the allocator and passed
  over some 2,000 times each; a tenth lay in segments that it had
  not come to when the disk was full. Next to none lay where it
  could not take them.
- In 52e964e: the allocator keeps what the chain leaves of a free
  block, if that is at least the floor, and offers it to later
  blocks ("The ends that the chain leaves, as built", section 5).
  No change to the format or to the room that is promised. In a
  trial on 1 GB the full disk of `thin` then holds 13 MB more in
  files at leaves of 16,384 bytes and 14 MB more at 57,344, and
  nothing more at 4,096. On the mount, in one run on 2 GB
  (`20261215-175546`), it holds 10 to 12 MB and 18 to 19 MB more:
  0.5 and 0.9 % of the disk.
- In bcee80f, a finding: fifteen rounds of `thin` at the default leaf (`20261216-090202`; "Fifteen
  rounds of the thin phase", section 5). The full disk does not
  settle: after the fifth round it loses 3 MB a round, and it holds
  89.3 % of its size in files after the fifteenth. The phase
  removed files and left their directories, which accumulated, so
  the run measured that as well as single deaths.
- In bcee80f: a round of `thin` removes the directories that it
  leaves empty (`workloads/run.sh`). In a trial on 1 GB the full disk then
  settles after three rounds at 85 to 86 % of its size in files; as
  the phase was, it goes on losing. On the mount
  (`20261216-125316`) it settles at 90 %: 1,848 to 1,852 MB of
  2,048 from the seventh round to the fifteenth.
- In 82163ca, a fault of the original code: `FormatDisk` made a
  segment that ran past the end of a disk whose size is not a whole
  number of segments. It now makes whole segments only.
- In 58dd6b1, a fault of the original
  code: a write that began where a leaf ended wrote that leaf
  again, unchanged ("The leaf before a write, as built, and the
  trial of the cut", section 5). The leaf now stays. No change to
  the format. In a replay of the `sqlite` phase the write
  amplification falls from 3.20 to 2.73 at leaves of 16,384 bytes
  and from 1.95 to 1.56 at 4,096. Tried in a scratch copy and not
  built: an overwrite that cuts the leaves at its bounds, which
  brings the default leaf to 1.63.
- In 260821b: the `sqlite` phase on
  the mount with the leaf that stays (`20261217-055852`). It gives
  the replay's figures, 2.73 and 1.56, and 6.85 at leaves of
  57,344 bytes, where it was 7.06.
- In 96da33b: a write of 4,096
  bytes or more that replaces bytes of a file cuts the leaves at
  its bounds, and a file changed in pages comes to have leaves of
  a page ("The cut, tried again" and "The cut, as built",
  section 5). `Config.Mincutsz` is the size, and zero is no cut.
  The rule is the one of three that a second trial chose: the
  pieces of a cut leaf are apart, and whole leaves that are not
  yet committed are joined. No change to the format. In replays
  SQLite comes to 1.64 with a journal, from 2.73, and to 1.40 with
  a write-ahead log, from 1.63; a file rewritten without syncs
  keeps its full leaves. With it, a fault of
  the original code that the cut would have met: a path that
  stepped back into another index node kept the count of entries
  of the node it left.
- In bd5d8bc: the whole run on the
  mount with the cut (`20261217-155636`; "The cut, as built",
  section 5). The `sqlite` phase gives the replay's figures: 1.65
  at leaves of 16,384 bytes, 2.09 at 57,344 and 1.57 at 4,096.
  `writers`, which has the same database among its four writers,
  is at 1.41, 1.67 and 1.33. No other file has other leaves than
  it had, and no other phase another write amplification.
- In ce6392a: a measurement of what
  SQLite still costs above its own bytes, and a trial of smaller
  index nodes ("What SQLite still costs, and the size of the index
  node", section 5). No change to the code. At the default leaf
  the index nodes are two fifths of what the store writes above
  SQLite's bytes, the journal's header a third, and leaves cut for
  the first time a fifth. In replays, index nodes of 1,024 bytes
  in place of 8,192 bring SQLite with a journal from 1.64 to 1.46
  and a durable write of a page in a file of 64 MB from 3.24 to
  1.64; reads and writes of pages in memory take no longer.
  Proposed: a smaller index node, its size chosen on the mount.
  For that, navafs has the option `-node` (`Maxblocksz`, 256 to
  8,192 bytes), with tests that a disk written with one size of
  node is served with another (`node_test.go`, and a case in
  navafs's tests). The default is unchanged, and so is the format.
  `report.py` prints the node size at the head of each table.
- In 680af4d: the whole run on the
  mount with index nodes of 1,024 bytes (`20261218-020648`; the
  same part of section 5). No change to the code. The `sqlite`
  phase is at 1.47 at the default leaf, where it was at 1.65; at
  1.97 at 57,344 bytes, where 2.09; and at 1.21 at 4,096, where
  1.57. `writers` is at 1.35, 1.63 and 1.21. Every file has the
  leaves it had, and no other phase another write amplification.
  A pass of the collector takes what it took; its mark makes 4 to
  14 % more reads at the two smaller leaves, of the same bytes.
  The read phase reads the disk as many times. Read again off the
  mount, a file of 230 MB that nothing has cached takes 5 to 9 %
  longer. At leaves of 4,096 bytes, where the node was the
  largest block, the first round of `holes` took twice as long.
- In e8cdb62: the default index
  node is 1,024 bytes, the author's choice of 2026-12-18
  (`DefaultConfig.Maxblocksz`; "The default node, as built", in
  the same part). navafs and the other commands take it;
  `-node 8192` gives navafs the nodes it had. The format is
  unchanged, and a disk written with nodes of 8,192 bytes is
  served as it is.
- In 10574f5: two faults of the
  original code corrected ("The path's offsets and the end of a
  file, as built", section 5; `path_test.go`). `next` and `prev`
  left the offsets that a path keeps above its leaves wrong; they
  are right now. `isEndOfFile` compared an entry's index with an
  offset in bytes, so that a file kept its index levels however
  much shorter it became, and a write inside a file of one leaf
  put a node above the leaf; a file now has the levels that its
  blocks need. The format is unchanged. The replays of SQLite
  write 0.05 to 0.1 % less: nodes of one entry above files of one
  leaf. And a decision, the author's of 2026-12-18: evacuation is
  not built now (section 10, step 6).
- In e0ba9f9: a rule for the append
  that follows a sync, tried in a scratch copy and then built
  ("The append after a sync, a trial" and "The append after a
  sync, as built", section 5; `cut_test.go`, and a case in
  `crash_test.go`). An append joined the last leaf though the leaf
  was committed, and the leaf was written again. A write that
  begins at the end of its file now leaves alone a committed leaf
  of 4,096 bytes or more (`Mincutsz`), and its bytes go into a
  leaf after it. The format is unchanged. Records of 0.1 to 4.1
  KB appended to eight files with a sync at every eighth are at
  1.68 at the default leaf, where they were at 3.83, and SQLite
  with a write-ahead log that is never checkpointed is at 1.04,
  where 1.22. SQLite's log as it is by default is written over,
  not appended, and gains 0.01. The appended files are in more
  leaves, and are read no more slowly. On the mount
  (`20261219-072811`), which also ran the two changes before it
  for the first time, SQLite with a journal is at 1.45 at the
  default leaf and 1.82 at 57,344 bytes, where 1.47 and 1.97, and
  the phase of four writers at 1.31 and 1.50, where 1.35 and
  1.63; trees written beside a program that syncs are in 2 and
  4.5 % more leaves; no phase failed.
  Also, the roadmap table of section 3 and the checkpoint in
  section 8 now say what section 10 says.
- In db115ab: three small faults corrected
  ("Three small faults, as built", section 5; `path_test.go`,
  `navawi_test.go`). `seek` left the end of the leaf at zero in a
  path to a file of one leaf; nothing read it, and no file was
  written wrong. `OpenDisk` took any configuration: an index node
  of a size that is no multiple of an entry's wrote a file that
  could not be read, a node or a leaf of no size or of more than
  65,535 bytes made `Write` panic, and a `Committime` of zero
  made the store panic when it was opened. `OpenDisk` now refuses
  these. The format is unchanged.
- In bf6cce6: discard ("Discard, as built",
  section 5; `discard_test.go`, `filedisk_linux_test.go`, and a
  case in `crash_test.go`). With `Config.Discard` a pass of the
  collector tells the disk of the free blocks on the lists it has
  written, once the lists are durable. A disk that can be told is
  a `Discarder`; a regular file on Linux is one, and comes to have
  holes. navafs has `-discard`. It is off by default, and the
  format is unchanged. In a replay of SQLite with a journal on a
  disk file of 256 MB, the file system holds 81 MB for the file on
  average where it held 186, and a pass takes 26 ms where it took
  9. A block device is not told yet, and the option has not run
  on the mount.
- In a6526bb: the scripts of the mount run
  record what the file system holds for the disk file ("Discard,
  as built", under "The record of a mount run"). `run.sh` reads it
  every second and at the end of each phase; `report.py` prints
  the mean, the most and the last of each phase, with the bytes
  discarded. Tried off the mount, with the script's own functions
  around three replays. The store is unchanged.
- In 9d8ddde: the record of two runs on the
  mount at the default leaf, one without `-discard` and one with
  it ("Discard, as built", under "On the mount"). With it the
  file system held 1,690 MB for the disk file of 2 GB on average
  where it held 2,005 MB, and 52 to 70 % as much in the phases
  that leave the disk room. A pass that frees a gigabyte took
  0.06 to 0.12 s longer. The two phases that sync 16,009 times
  took 2 s longer, of 45 and of 105, which one run does not
  prove; no other phase took longer than in both runs without
  the flag. No code is changed.
- Committed with this revision: discard does no harm where it
  cannot work ("Discard, as built", under "Where the disk cannot
  be told"). A store with `Config.Discard` opens on a disk that
  is no `Discarder`, and tells it nothing; before, it did not
  open. `FileDisk` asks the file system at the start whether it
  makes holes, and a file of one that makes none is no
  `Discarder`; before, the first pass failed. navafs says at its
  start that the disk cannot be told, and its statistics then
  give the setting as off. Discard is still off by default. The
  format is unchanged.
- **Uncommitted:** `CLAUDE.md`, the two experiment
  programs
  (`gcmap_test.go`, `experiments/gcsim/`), and the research report and
  notes (`reports/`, `research_notes/`).

To check a copy of the tree:

```
go build ./... && go vet ./...
go test .             # about 26 s; TestCrash runs 500 generations
go test -short .      # about 8 s
go test -race .       # 5 to 6 minutes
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
- **Leaf.** Holds file data, at most `Maxdatablocksz` bytes (16,384 by
  default). Its type comes from the caller: plain data, or one of the
  64 types of entries.
- **Index node.** A sequence of 16-byte entries, each a child ID and the
  size of the data beneath that child. At most `Maxblocksz` bytes (1,024
  by default), which is 64 entries. A child ID of 0 is a hole of the
  given size. The limit is for the nodes that a store writes: it
  reads nodes of any size, and a disk can be opened with another
  limit than it was written with.
- **No keys.** A node stores sizes, not offsets. A lookup sums sizes to
  find the child that covers a byte offset. A splice in the middle of a
  file therefore renumbers nothing.
- **No minimum fill.** `Write` gathers the pieces it must rewrite at each
  level (the parts of the first and last touched blocks that survive,
  the new data, and a neighbour on either side if it is below the
  maximum) and packs them into blocks of the maximum size, with the
  remainder in a last, shorter block. A leaf that ends where the write
  begins, and to which the write joins nothing, stays as it is
  (section 5, "The leaf before a write, as built, and the trial of the
  cut"). A write of 4,096 bytes or more (`Mincutsz`) that replaces
  bytes of plain data does not gather what remains of a leaf that it
  cuts, if that has 4,096 bytes or more: the piece becomes a leaf of
  its own (section 5, "The cut, as built"). A write that begins at
  the end of the file does not gather a committed leaf of 4,096
  bytes or more: its bytes go into a leaf after that one (section 5,
  "The append after a sync, as built"). A file smaller than one
  leaf is a single block that is also the root.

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
  format (4), and the record of its free list. A disk of another
  version does not open. `navafmt` writes every header when it formats
  the disk.
- **Free space** is a list in each segment. A free block is large if
  it holds a fragment with the largest block of the store and the
  header of the next fragment, and small if it is less than that and
  at least 4,152 bytes. The record in the segment header holds the
  offset of the first free block, and the bytes and the number of
  the large ones. Each free block begins with a header: its length
  and the offset of the next free block, in the order of their
  addresses. A formatted segment's body is one free block. No ID and
  no entry holds a block's length.
- **The allocator** takes the list of the segment with the most in
  large free blocks: it empties the record on the disk, syncs, and
  then holds the free blocks in memory, by address. A commit writes
  on where the chain ends for as long as the next block fits, and
  puts a block that does not into the nearest free block held that
  has room for it: onward in the segment that the chain ends in,
  then from the start of that segment, then in the other segments
  held; in each place a small free block before a large one. What
  the chain leaves of a free block stays among the blocks held, if
  it is at least the floor.
  `Close` puts what is left back on the lists.
- **Fragment.** What one commit writes at the start of what is left of
  a free block: a header, then blocks. The header holds the fragment's
  size, its number, the address of the next fragment, the ID of the
  root table as of the commit, and a CRC-32C of the fragment.
- **The chain.** Each fragment has a number one more than the last and
  names where the next goes: right after itself, or the start of the
  free block chosen for the block to come, when that block does not
  fit after it. When a commit's first block does not fit where the
  last commit ended, an empty fragment leads the chain to its free
  block. The chain ends at the first address that does not hold the
  whole fragment with the next number.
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
  and there may be space to find. With `Config.Discard`, a pass
  then tells the disk of the free blocks on the lists it wrote
  (`Discarder`; section 5, "Discard, as built").
- **A full disk.** A write that finds no room fails with `ErrFull` and
  changes nothing; the store goes on working. A write that makes its
  file longer must leave the reserve (`Config.Reserve`, 16 MB by
  default) free. A write that does not may use it, since removing a
  file, cutting one short and changing one in place all need room for
  new blocks. Room is what the large free blocks are sure to hold:
  each counts for its size less the smallest large one, since a
  commit loses the end that the next block does not fit in; the
  small ones are promised to nobody. Before it
  refuses a write the store commits; if the write still finds no
  room, the store runs a pass of the collector, if one may find
  some. `Space` reports the size of the disk, the bytes that are
  free, the room for longer files, and the bytes in the small free
  blocks that the store knows of.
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
| `cmd/navafs` | A 9P2000.L and 9P2000.u file server on a navawi disk (`-disk`, `-addr`, default `:5640`). `-leaf`, `-node`, `-reserve`, `-lowwater`, `-markmem` and `-discard` set the store. Statistics over HTTP (`-stats`, default `:6060`): `/navafs/stats` gives the settings, the space, the store's counters, the clients' writes, reads and syncs, and the 9P requests begun and answered with their bytes, as JSON; `/navafs/extents?path=P` gives how the files under `P` lie on the disk; `/navafs/goroutines` gives the stack of every goroutine of the server |
| `cmd/navafsx` | Random-operation stress test against a model |
| `cmd/navatest` | A small test of reads and writes |
| `cmd/navadump` | Print the tree of a named root (`-n`, default `navafs`) |

## 3. Roadmap

| Step | Subject | State |
|---|---|---|
| 1 | Crash safety, with a crash-replay test harness | Done (6933fe1) |
| 2 | Checkpoint record with named roots | Built (a4a614d; section 5, "The chain, the root table and the hold rule, as built"), but for the commit record and the commit number (section 10, steps 2 and 4) |
| 3 | Cleaner (space reclamation) | The mark, the free lists, the sweep and hole reuse are built, and blocks are fitted to gaps (section 5). Evacuation is not built now (decided 2026-12-18); several logs are decided in outline and not built (section 7) |
| 4 | `Store` handle in place of package globals | Done (6933fe1) |
| 5 | Splice between files, snapshots, diff, send and receive | Not started |
| 6 | Front ends: S3 gateway, NBD, 9P or FUSE | 9P is built: navafs (afc06d9; section 5). The others are not started |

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
  4,796 names removed as `rm -rf` does. The Linux kernel's client had
  not mounted navafs then: that needs root.
- Limits: navafs keeps every file it has looked up in memory until it is
  removed or the server restarts; it checks no permissions. An
  earlier revision of this note said that the Linux client's default,
  `access=client`, makes the checks itself. That was wrong: by the
  kernel's documentation the default is `access=user`, an attach for
  each user, and `access=client` is a mode to ask for. The first run
  on a mount ("Preparation for the mount, as built") is consistent
  with the kernel's checking the owner and the mode that navafs
  reports. Its statfs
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
  writes, 16,480 bytes by default (57,440 when this was built).
  Such a block always holds a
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
- The reserve was a count of bytes, and a commit cannot use all the
  bytes of small free blocks. On a disk whose free space is in small
  holes the commit of writes that were let in used up the reserve
  and then found no block, and the store refused every write until it
  restarted ("The trial of the holes phase", below). "The room in
  free blocks, as built" corrects it.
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
  background (below) narrows this only in part. Where the room is
  below the low-water mark, statfs now has the store look for the
  space ("The space after a removal, as built").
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

### Preparation for the mount, as built

The disk format does not change. The author ran the script several
times on a mount, which needs root. The kernel's write-back cache had
to be given up ("The first runs", below); without it the seven phases
passed at three leaf sizes ("The whole run", below).

**navafs.**

- Flags for what the runs vary: `-leaf` (`Maxdatablocksz`, 4,096 to
  65,535), `-reserve`, `-lowwater` and `-markmem`, in bytes; and
  `-stats` for the address of the statistics.
- `/navafs/stats` gives, as JSON, the settings, `Space`, the store's
  counters, and what the clients have done: writes and their bytes,
  reads and theirs, and syncs. navafs counts these with three atomic
  additions for a write and two for a read.

**The store's counters** (`counters.go`, `Store.Counters`), since the
store was opened.

- What the commits wrote: fragments, their bytes, and the fragments
  that the next did not follow on the disk, which gives the mean run
  of a write; the blocks, and the space of the plain data, of the
  leaves of entries and of the index nodes.
- The passes: how many, how many began in the background, their
  time, what the marks read, the bytes gained, and the last pass in
  full, with the segments that hold no live block and the bytes in
  gaps too small to list.
- Writes that found no room and looked for it, and for how long;
  writes refused; commits that found no free block and waited.
- Reads and writes pay nothing for them. The commit counts blocks in
  the loop that copies them, a pass counts once at its end, and the
  waits and refusals are counted where a write already waits or
  fails.

**The scripts** (`workloads/`; its `README.md` has the particulars).

- `run.sh` formats a disk, starts navafs, mounts it, runs the phases
  and saves the statistics after each, for each leaf size. The
  phases: unpack a source tree; build Go's standard library on the
  mount; clone a git repository and check out its history; SQLite
  with a sync at every commit; unpack and remove the tree in rounds;
  four writers at once; fill the disk, remove half, fill it again.
- `report.py` gives, for each phase and leaf size, the write
  amplification, the mean run of a write, the shares of index nodes
  and entries, the passes and what they gained, and the writes that
  waited or were refused.
- Of the numbers that section 9 asks for, these cover the write
  amplification, the mean write run, the index share, the time of a
  mark, and the segments with no live block. They do not cover the
  mean file extent, which needs a walk of every file's leaves and
  was built afterwards ("The extents of files and the read phase, as
  built", below), or the tips per commit, which is one while there
  is one log.

**A fault in the original code**, found by running navafs with the
largest leaf. A block's length is 16 bits, and `NewBlock` added the
header's 16 bytes to it in 16 bits: a block longer than 65,519 bytes
got a buffer of a few bytes, and the store stopped with a panic. The
default leaf then, 57,344 bytes, was below that. `TestLargestBlock` writes,
changes, collects and reads back a file with leaves of 65,535 bytes.

**Limits.**

- The mount options in `run.sh` are composed from the kernel's
  documentation. Those of the first run were wrong; those that
  replace them have carried the whole run. `README.md` lists what
  else may go wrong: the client's cache mode and its message size.
- navafs finds the user of an attach in the password file of its own
  machine and refuses a number that is not there, so a client on
  another machine must have the same users.
- The script mounts with `cache=none`: each write reaches the store
  as the program makes it, cut at the client's message size. The
  kernel's write-back cache (`cache=mmap`, `cache=loose`) returned
  wrong data ("The first runs", below), so what the store would see
  through it is not measured.
- The write amplification counts the fragments. The checkpoints and
  the headers of free blocks, a few kilobytes for each pass and each
  segment entered, are left out.
- The counters start at zero when the store is opened.

**Verified.**

- `counters_test.go`. `TestCounters` compares the fragments, their
  bytes and the jumps with what the disk received, the bytes of the
  blocks with the bytes of the fragments less their headers, and the
  counters of a pass with what `Collect` returned. `TestCountersFull`
  fills a disk and checks the waits, the refusals and the pass in
  the background. Two tests of the background pass now also check
  the wait of a commit and the wait of a write.
- navafs. `TestStats` reads `/navafs/stats` after writes, reads and
  a sync, and `TestLeafSizes` writes and reads back files with
  leaves of 4,096, 16,384 and 65,535 bytes.
- `TestLargestBlock` fails without the change to `NewBlock`.
- All tests pass, also under the race detector. The crash test
  passes for seeds 1–40, and the short suite passed 40 runs in a
  row. The copy of Go's source tree, the two experiments, `navafsx`
  and `navatest` pass as before.
- Each safeguard in these lists was removed in a scratch copy, and a
  test failed for each: 17 of the counters, and as before 49 of the
  full disk, 28 of the sweep and the allocator, 27 of the mark, 18
  of the chain, 17 of the hold rule, 13 of entry leaves, 9 of the
  format; 47 of navafs, 7 of them new.
- `run.sh` ran with `NOMOUNT=1`, which puts a plain directory in
  place of the mount: every phase but `full` passed, and a phase
  made to fail printed its log and stopped the run. This tries the
  scripts and the report, not navafs.

**The first runs.** The author ran `run.sh` on a mount. It mounted,
the sync of the mount point reached navafs, and `unpack` failed.

- The cause is on the disk that the run left: `src` and the tree's
  top directory, both owned by user 65534, `nobody`, and nothing
  inside. The script mounted with `access=any`, under which the
  kernel makes one attach, as `nobody`, for every user, and navafs
  makes a file the property of the user of its attach. tar made the
  top directory with mode 0755 and could not write into it. That the
  kernel refused tar is inferred: the run kept no output.
- The script now mounts with `access=user`: the kernel attaches once
  for each user, by number. `TestDotlAttachOwner` makes a directory
  and a file over each kind of attach and reads their owners. After
  mounting, the script makes a file and stops if it is not the
  user's.
- The run showed a second fault, which it had not reached. The
  author's `go` takes its toolchain from the module cache, where
  every directory is read-only; the tree was packed so, and the
  phases that remove their copies would have failed. The tree is now
  packed with its owner allowed to write. With `NOMOUNT=1` and that
  tree, `unpack`, `build`, `git`, `sqlite`, `churn` and `writers`
  pass; the tree as the first run packed it cannot be removed.
- The script now keeps what each phase prints, and `TRACE=1` has
  navafs log every 9P message.
- The second run, with the new options: `unpack` alone, at a leaf of
  4,096 bytes, passed in 11 s. The kernel sent 221 MB in 11,917
  writes, about one for each of the tree's 10,751 files, and the
  store wrote 224 MB in 27 fragments: a write amplification of 1.01,
  with the index nodes and the leaves of entries at 0.4 % each. No
  pass ran and no write waited. This shows that the mount works; one
  phase that only appends says nothing of the thresholds.
- The third run, all phases at a leaf of 4,096 bytes. `unpack` (12
  s), `build` (13 s; 156 MB sent, 158 MB written) and `git` (7 s; 20
  MB sent, 9 MB written, since what is replaced before a commit
  never reaches the disk) passed. `sqlite` failed at its second
  statement: "file is not a database".
- What is known of that failure. The disk the run left, served again,
  holds the database whole: two pages, the first with SQLite's
  header. A replay of the commit through ninep's client, with the
  two pages written together, in order and in reverse, reads back
  right before the sync, after it, and after the journal is removed.
- The fourth run, `sqlite` alone with `TRACE=1`, shows that navafs
  was never asked. SQLite's first commit arrives as one write of
  8,192 bytes and a sync, and navafs then reports the size as 8,192.
  For the second statement the kernel sends locks and getattrs and
  no read: it answers SQLite's reads itself, and SQLite finds no
  header. The fault is in the kernel's cache under `cache=mmap`, or
  in something navafs reports that misleads it; which, is not found.
- What the kernel's source says (mainline v7.0; the author's kernel
  is 7.0.0-1025-nvidia). On taking a lock, as SQLite does at every
  statement, the client writes back and drops the file's cached
  pages (`v9fs_file_lock_dotl`). A read at or above the inode's
  `zero_point` is filled with zeros without a message to the server
  (`netfs_read_to_pagecache`), and for a file created empty that
  point starts at 0. Dropping a page should raise it
  (`netfs_release_folio`). That it was not raised here is an
  inference from the missing read, and why is not found.
- A report of December 2025 on the kernel's list describes corrupt
  data under `cache=mmap` with PostgreSQL on 6.18.1, by another
  sequence.
- `sqlite` under each cache mode, at a leaf of 4,096 bytes. It
  passes with `cache=none` (47 s) and `cache=readahead` (43 s), and
  fails as before with `cache=mmap`. The two modes that pass send
  writes straight to the server; the two that add the write-back
  cache are `mmap` and `loose`. `loose` failed too, but its output
  was overwritten by the next run, which began in the same second
  and so in the same directory; the script now gives each run its
  own. The default is now `cache=none`.
- The first figures that bear on a threshold, from `sqlite` at a
  leaf of 4,096 bytes; they are the same under `none` and
  `readahead`. SQLite made 144,102 writes, 281 MB, and 16,009 syncs.
  The store wrote 547 MB in 12,074 fragments: a write amplification
  of 1.95, with index nodes 24.8 % of the bytes and leaves of
  entries 0.9 %. No pass ran. One leaf size gives no comparison.

**The whole run** (2026-12-11; its files are in
`navafs-runs/20261211-124338`, outside the repository). All seven
phases passed at leaves of 4,096, 16,384 and 57,344 bytes, with
`cache=none`, on a disk of 2 GB in a file on an NVMe drive, the
reserve at 16 MB and the collector's mark at 128 MB. The tree is the
toolchain of Go 1.24.0, 221 MB in 10,751 files. The repository for
`git` is one of the author's, of 3,555 commits, cloned whole, with
its last 200 commits checked out in turn. A leaf size took 18 to 20
minutes.

Write amplification: the bytes of the fragments over the bytes that
the clients wrote.

| Phase | Clients wrote | 4,096 | 16,384 | 57,344 |
|---|---|---|---|---|
| `unpack` | 221 MB | 1.01 | 1.01 | 1.01 |
| `build` | 156 MB | 1.01 | 1.00 | 1.00 |
| `git` | 552 MB | 0.60 | 0.58 | 0.58 |
| `sqlite` | 281 MB | 1.96 | 3.21 | 7.06 |
| `churn` | 1,324 MB | 1.01 | 1.01 | 1.01 |
| `writers` | 850 MB | 1.47 | 1.94 | 3.34 |
| `full` | about 2,000 MB | 1.01 | 1.01 | 1.01 |
| all | about 5,390 MB | 1.09 | 1.23 | 1.65 |

- Where files are written whole, the leaf size costs nothing:
  `unpack`, `build`, `churn` and `full` are at 1.00 or 1.01 at each
  size. `git` is below 1, since what is replaced or removed before a
  commit never reaches the disk.
- The leaf size decides the cost of small changes made durable one
  at a time. SQLite synced 16,009 times, having written 18 KB before
  each on average, and for each sync the store wrote 35 KB, 58 KB
  and 127 KB at the three sizes. At 4,096 bytes a quarter of that is
  index nodes (24.7 % of the bytes, 8.7 KB a sync). At 57,344 bytes
  the index is 1.1 %, and nearly all the rest is leaves rewritten
  whole: 1,983 MB written for 281 MB, on a disk of 2 GB, which a
  pass had to free once on the way. No pass copies a block, so the
  whole of this is the cost that step 1 of section 10 asked about.
- Several writers at once cost 11 to 12 % more than the same work
  done in turn. `writers` wrote 124, 177 and 280 MB more than two
  `unpack`, one `sqlite` and its copies, counted at 1.01, would have
  written alone. The leaves of entries are most of the difference:
  111, 151 and 194 MB, against about 10 MB for the parts. A sync
  commits the whole file system, so each sync of SQLite's wrote
  again the leaves of the directories that the other writers had
  changed since the last.
- Outside `full`, every pass began in the background: one or two in
  `churn`, one to six in `writers`, one in `sqlite` at the largest
  leaf. Each took 0.04 to 0.19 s, and no write and no commit waited:
  on this disk the mark of 128 MB was enough.
- The cost of a pass. In `full`, with the disk nearly all live, a
  pass took 0.09 to 0.30 s and its mark read 17,000 to 40,000
  blocks, 8 to 15 MB. The last pass found 125,000 live blocks at the
  largest leaf and 576,000 at the smallest, and its lists took 0.9
  and 2.7 MB of the 64 MB allowed. Nothing was dropped.
- A full disk. The disk took five or six copies of the tree and part
  of another; three whole copies were removed; and three went back.
  tar goes on to its next file after a refusal, so 12,616 to 23,900
  writes were refused. Each of them commits before it gives up
  (`makeRoom`), which took 5 to 8 ms: 72 to 139 s of the phase's 354
  to 468 s. The passes took 5 to 12 s of it.
- The free space under reuse. At the last pass 7, 3 and 6 of the 128
  segments held no live block. The gaps too small to list held 8.7,
  21.6 and 35.5 MB, which is 0.4, 1.1 and 1.7 % of the disk; they
  grow with the leaf, since the smallest free block must hold the
  largest block. The mean run of a write was 16 MB on the empty
  disk, 1.1 to 5.1 MB in `churn`, and 170 to 480 KB in `full`.
- The times of a phase differ among the leaf sizes by a third at
  most, from one run each. That is no evidence of an effect of the
  leaf size.
- The run stopped three times for the password, for 31, 30 and 13
  minutes: sudo had forgotten it by the time each leaf size came to
  its umount, and sudo's log puts the umount at the end of each
  pause. No measurement includes the pauses. The script now asks
  once and renews sudo's record each minute; the renewal was tried
  with a stand-in for sudo, not with sudo.
- Not measured: the extent of a file on the disk, and so the
  locality of reads; the speed of reading; a disk larger than 2 GB,
  or one in use for longer than twenty minutes; a hard disk; the
  cache modes that write back; other leaf sizes; other values of
  the reserve, the collector's mark and the mark's memory.

### The extents of files and the read phase, as built

Committed in 65cb151. The disk format does not change.
The whole run left two things unmeasured that the next decisions need:
how the files lie on the disk, for the question of several logs and
of reads under hole reuse; and what a small leaf costs a reader, for
the choice of the leaf size. This builds the means to measure both.
"The second run", below, is their first use on a mount.

**The store** (`extents.go`, `Store.Extents`).

- `Extents(root)` reports how the files that a root leads to lie on
  the disk: the root's own file and every file that an entry of one
  of them names, each once. It gives the files that hold plain data,
  their leaves, the space of the leaves, and their extents; and the
  same for the files of two leaves or more.
- An extent is a run of a file's leaves, in the order of the file,
  with nothing between them on the disk but index nodes of the same
  file. A commit writes a file's nodes after the leaves that the
  last write made, so a file written in two writes has nodes between
  the leaves of the two; they do not end the extent. The header of a
  fragment does: no extent is longer than a fragment.
- The space over the extents is the mean extent. The space over the
  files is what the mean extent would be with every file in one
  piece, at any leaf size, so the two can be compared across leaf
  sizes.
- It commits first, and then reads the disk itself, as the mark
  does: the index nodes, the leaves of entries, and the header of
  each file that is a single leaf, whose length nothing else
  records. It reads no plain data. A leaf under a node is as long as
  the node's entry says.
- The caller's hold of the root keeps every block that the walk
  reads, by the hold rule, so files may be written and the collector
  may run meanwhile. Reads and writes pay nothing for it.
- For the file it is on, the walk keeps twelve bytes a leaf: 225 MB
  for a file of 1 TB with leaves of 57,344 bytes, the default then. It is a tool of
  measurement, not a part of normal work.
- `readBlock`'s reading and checking of a block's header is now a
  function of its own, `readHeader`, which the walk shares.

**navafs.** `/navafs/extents?path=P` gives, as JSON, the extents of
the file or directory `P` and of all under it; no path is the whole
file system. A path that names nothing is answered with status 404.

**The scripts.**

- The phases ask for the extents of what they wrote, before they
  remove it. The same tree is measured in five places: unpacked
  alone on an empty disk; into space that the collector freed;
  twice beside three other writers; and on a disk that was filled
  once already. `report.py` prints the mean file, the mean extent
  and the extents for each file.
- A phase `read`, after `git`, reads the tree back file by file and
  the largest file of the repository in one piece. Before it the
  script unmounts and starts navafs anew, so that the server's
  caches hold none of it. The store's counters start at zero there;
  the report takes the statistics saved after the restart as the
  start of the phase.
- The disk file may be in the memory of the machine, so the times
  of `read` are those of navafs and the mount, not of a device.

**A first measurement, not through the kernel.** Go's source tree
(Go 1.24.5: 10,692 files, 108 MB) was copied into navafs by ninep's
own client, in writes of 10 KB as tar makes them: once alone, then
twice at the same time over two connections.

| Leaf | Copy | Files of two leaves or more | Their extents | Mean extent | Mean file |
|---|---|---|---|---|---|
| 4,096 | alone | 3,446 | 3,450 | 30 KB | 30 KB |
| 4,096 | two at once | 3,446 | 7,563 and 7,578 | 13.5 KB | 30 KB |
| 57,344 | alone | 294 | 297 | 195 KB | 197 KB |
| 57,344 | two at once | 294 | 961 and 975 | 60 KB | 197 KB |

- Alone, every file is in one piece but for three or four that a
  fragment's end divides. Two writers at once cut the files of
  several leaves into 2.2 pieces each at 4,096 bytes and 3.3 at
  57,344.
- A file of one leaf cannot be divided, and most files of a source
  tree are such: over all the files the extents for each file rise
  from 1.00 to 1.39 at 4,096 bytes and to 1.06 at 57,344.
- A walk of one tree took 8 to 13 ms, and of the three 28 to 39 ms.
- This is one tree, two writers, and not the kernel's client. It
  shows that the measurement tells the two cases apart, and that
  one log does interleave the files of writers at once.

**Verified.**

- `extents_test.go`. `TestExtents` compares the walk with a count
  made through the block cache, for a file written at once, one made
  longer before its commit, two written in turns, one changed in the
  middle after its commit, a file with a hole, and a directory whose
  entries name a file twice, name no file, and name another
  directory. `TestExtentsHeader` checks the length of a file of one
  leaf and that a damaged header is an error. `TestExtentsBesideWrites`
  walks while another goroutine remakes the files and the collector
  runs, and requires twelve files of every walk.
- navafs. `TestExtents` asks for a file, a directory and the whole
  file system, for paths that name nothing, and checks after a crash
  that the measurement committed. `TestDiskFull` asks on a full disk.
- All tests pass, also under the race detector. The crash test
  passes for seeds 1–40, and the short suite passed 40 runs in a
  row.
- Each safeguard in these lists was removed in a scratch copy, and a
  test failed for each: 14 of the extents, and as before 17 of the
  counters, 49 of the full disk, 28 of the sweep and the allocator,
  27 of the mark, 18 of the chain, 17 of the hold rule, 13 of entry
  leaves, 9 of the format; 51 of navafs, 4 of them new.
- `run.sh` ran with `NOMOUNT=1` through `unpack`, `git`, `read` and
  `churn`. Its function that asks for the extents was tried against
  a running navafs: a path that names nothing printed a line and
  left no file, and the run went on.

**Limits.**

- The extents say where a file's data lies, not how far apart the
  pieces are, nor how the files of one directory lie to one another.
- An extent ends at a fragment's header, so a large file written in
  one piece counts one extent for each fragment, of 16 MB at most.
- A commit while a file is being written ends its extent as well:
  the header of the next fragment follows, and the blocks of the
  directories that the commit wrote. Such a gap may be of a few
  hundred bytes, and the count does not tell it from one of
  megabytes.
- A file that several directories name is counted once, under the
  first that the walk reaches.

### The second run

The author ran `workloads/run.sh` again on 2026-12-11, with the
extents and the phase `read`, under the conditions of the whole run:
three leaf sizes, `cache=none`, a disk of 2 GB in a file. All eight
phases passed at each size, in 17 to 20 minutes a size. The server
was stopped and started before `read` and found its file system.
The run did not stop at an unmount, as the first did three times:
the script now renews sudo's record.

The write amplification of every phase is that of the whole run to
within 0.01.

The extents of the files of two leaves or more. The tree has 3,468
such files at 4,096 bytes, 1,188 at 16,384 and 316 at 57,344.

| Files | Written | Extents for each file | Mean extent, KB |
|---|---|---|---|
| The tree | alone, on an empty disk | 1.00, 1.01, 1.03 | 63, 166, 533 |
| The checked-out repository | alone | 1.01, 1.01, 1.02 | 80, 125, 318 |
| The tree, after `churn` | into space that the collector freed | 1.22, 1.29, 1.10 | 52, 129, 500 |
| The tree, after `full` | on a disk filled once before | 1.01, 1.48, 1.28 | 63, 113, 428 |
| Go's build cache | by the compiler's processes at once | 7.30, 7.87, 6.11 | 59, 68, 105 |
| The tree, in `writers` | by two tars, a copy and SQLite at once | 5.72, 8.46, 9.65 | 11, 20, 57 |
| The copy, in `writers` | the same | 1.12, 1.85, 2.40 | 29, 37, 71 |
| SQLite's database, 25 MB | pages rewritten, a sync at each commit | 3,375, 1,393, 440 | 8, 19, 59 |

- A file written alone lies in one piece. The few extents more are
  the ends of fragments.
- **One log cuts the files of writers at once into pieces of one
  write.** In `build` no program synced, the fragments were of
  16 MB, and still a file of the cache is in 6 to 8 pieces, of 59 to
  105 KB whatever the leaf. In `writers` a piece of the tree is
  11 KB at leaves of 4,096 bytes, and tar writes 10 KB at a time; at
  the larger sizes a piece is little more than one leaf (1.3 and
  1.1 leaves).
- In `writers` SQLite's 16,009 syncs also cut the other writers'
  files, since a sync commits the whole store: the fragments were of
  63 to 67 KB on average. At 57,344 bytes a piece, a leaf and a
  fragment are of one size, and the count cannot say which of the
  two causes did the cutting. At 4,096 bytes a piece is a sixth of a
  fragment, so there it is the other writers.
- **Space that the collector freed cuts files little.** After
  `churn` the files of several leaves are in 1.10 to 1.29 pieces,
  and after `full` in 1.01 to 1.48, though the last pass left 8.9 to
  35 MB in gaps too small to list.
- A database that rewrites its pages lies leaf by leaf: 1.9 leaves
  to an extent at 4,096 bytes, 1.2 and 1.05 at the larger sizes.
  Copy-on-write does this with any number of logs.
- A walk of the tree took 6 to 18 ms.

Reading back, from a server just started:

| | 4,096 | 16,384 | 57,344 |
|---|---|---|---|
| The tree, 221 MB in 10,740 files | 15.3 s | 13.5 s | 14.7 s |
| One file of 27 MB | 0.072 s | 0.069 s | 0.080 s |

- The leaf size made no difference that this run can show. Reading
  the tree took as long as writing it (14 to 16 s): 1.3 ms a file,
  which is the cost of the requests for each file, not of the data.
- The one large file is too small: 70 ms is no measurement.
- The store counts the requests it serves and not the blocks it
  reads from the disk, so the phase has only the clock.

Limits of this run, beside those of the whole run:

- The author's machine was not idle. The tests of the working tree
  ran on it through the first two leaf sizes, and a trial of the
  script during `read` at the third; the load was about 4 on 20
  processors. The counts do not depend on it; the times may.
- The disk file was in the machine's memory, so no time here is
  that of a device.
- The extents do not tell a file cut by a commit, with little
  between the pieces, from one cut by another writer's data. Several
  logs would remove the second and leave the first, so a comparison
  of one log with several needs the distance between the pieces. The
  next part builds it.

### The gaps between extents and the reads of the disk, as built

Committed in 65cb151. The disk format does not change.
The second run could not say what ended an extent, nor what the store
read for a reader, and its one large file was too small to time.

**The store.**

- `Extents` now tells how far apart the extents of a file lie. For
  each extent that another of its file follows, it takes the bytes
  from the end of the extent, past the index nodes of the file that
  follow its last leaf, to the next leaf. `Gaps[n]` counts the gaps
  of n bits, those of 2^(n-1) bytes or more and fewer than 2^n;
  `Back` counts the extents whose next leaf lies before them.
- The header of a fragment alone is a gap of 40 bytes. A commit
  while the file was being written adds the blocks of the
  directories that it wrote. Another writer's data is a gap as large
  as that writer's writes. A leaf rewritten, or a hole filled, puts
  the next leaf far off or before.
- The gaps are counted by size, and not passed over below some
  size, because the size at which a gap ceases to be a commit's and
  becomes another writer's is what the measurement is to show.
- `Counters` has three more figures: the committed blocks that were
  asked of the block cache and were in it, those that were not and
  were read, and the reads that the disk cache made of the disk,
  each of `Dcacheblksz` bytes (16 KB by default). The two caches
  kept these counts already, under the locks that a read takes in
  any case, and showed them on their own pages; reads pay nothing
  more. The reads of opening the store are among the disk's. The
  mark and `Extents` read past both caches and are not counted.

**The scripts.**

- Before the server starts anew for `read`, the script copies the
  packed tree onto the mount as one file, of some 240 MB, and asks
  for its extents (`big`): written alone, it shows the ends of
  fragments and nothing else. `read` reads it in place of the
  repository's largest file, and removes it.
- The writes of that file are in the statistics of no phase, since
  the counters start at zero with the server. The file is 240 MB
  more for the collector to free in the later phases, so their
  passes cannot be compared with those of the two runs before; the
  bytes written can.
- `report.py` prints, for each measurement of extents, the share of
  the gaps under 64 bytes, 1 KB, 8 KB, 64 KB and 1 MB, of those
  farther, and of those that go back; and for `read`, the blocks
  that the cache did not have and the megabytes read from the disk.

**A first measurement, not through the kernel.** Go's source tree was
again copied into navafs twice at the same time by ninep's client, in
writes of 10 KB, at leaves of 4,096 bytes. Of the 3,663 extents of
one copy that another follows, 9 have a fragment's header and
nothing else before the next; 358, a tenth, have less than 1 KB;
735, a fifth, have 1 to 8 KB; 2,117, or 58 %, have 8 to 16 KB, which
is one write of the other copy; 453 have more. None goes back.

**Verified.**

- `TestExtents` now compares the gaps with a count made through the
  block cache, and requires a gap for each extent that another
  follows. Its new cases: a file made longer after another file was
  written, whose one gap is that file's leaf, counted from the end
  of the nodes; files written in turns, with a leaf of the other in
  each gap; and a file changed in the middle, whose last part lies
  before the new leaf. navafs's `TestExtents` checks the gaps
  through the server.
- `TestCountersReads` reads a file from a store just opened: the
  cache misses once for each block of the file, and the reads
  counted are those the disk saw; read again, the file misses none
  and reads nothing. `TestCounters` checks the reads of opening.
- All tests pass, also under the race detector. The crash test
  passes for seeds 1–40, and the short suite passed 40 runs in a
  row.
- Each safeguard in these lists was removed in a scratch copy, and a
  test failed for each: 18 of the extents, 4 of them new; 20 of the
  counters, 3 of them new; and as before 49 of the full disk, 28 of
  the sweep and the allocator, 27 of the mark, 18 of the chain, 17
  of the hold rule, 13 of entry leaves, 9 of the format, 51 of
  navafs.
- `run.sh` ran with `NOMOUNT=1` through `unpack`, `git`, `read` and
  `churn`: the large file was written, read (248 MB) and removed.
  `report.py` printed the table of gaps and the counts of reads from
  a copy of the second run with made-up figures put in, and still
  prints the two earlier runs, which have neither.

**Limits.**

- A gap is a distance, and does not say what lies in it. A leaf of
  the same file that was written and then replaced lies in a gap as
  another writer's data does.
- "The long run", below, is the first use of the gaps, the counts
  of reads and the large file on a mount.

### The long run

The author ran `workloads/run.sh` on 2026-12-11 with a disk of 8 GB,
40 rounds of `churn` and 1,000 commits of the repository, and
otherwise as before: three leaf sizes, `cache=none`, the reserve at
16 MB and the collector's mark at 128 MB. All phases passed, in 68
to 71 minutes a leaf size, on a machine that did nothing else.

Write amplification:

| Phase | Clients wrote | 4,096 | 16,384 | 57,344 |
|---|---|---|---|---|
| `unpack` | 221 MB | 1.01 | 1.01 | 1.01 |
| `build` | 156 MB | 1.01 | 1.00 | 1.00 |
| `git` | 2,238 MB | 0.30 | 0.28 | 0.30 |
| `sqlite` | 281 MB | 1.96 | 3.21 | 7.06 |
| `churn` | 8,828 MB | 1.01 | 1.01 | 1.01 |
| `writers` | 850 MB | 1.46 | 1.93 | 3.32 |
| `full` | about 11,200 MB | 1.01 | 1.01 | 1.01 |
| all | about 23,750 MB | 0.97 | 1.00 | 1.09 |

Each phase is where the two runs on 2 GB had it, but for `git`,
which wrote more that it replaced before a commit.

**How the files lie.** Extents for each file of two leaves or more,
at the three leaf sizes:

| Files | 4,096 | 16,384 | 57,344 |
|---|---|---|---|
| The tree, alone | 1.00 | 1.01 | 1.03 |
| The tree, after 40 rounds of `churn` | 1.00 | 1.01 | 1.03 |
| The tree, after `full` | 1.00 | 1.01 | 1.05 |
| Go's build cache | 6.47 | 7.83 | 5.46 |
| The tree, in `writers` | 5.74 | 8.47 | 9.63 |
| SQLite's database | 3,375 | 1,391 | 440 |

The gaps, by what lies between an extent and the next of its file:

- **The end of a fragment.** The large file, written alone, has 14
  or 15 gaps, one for each fragment. At 4,096 bytes 13 of the 14
  are of 256 to 512 bytes. At the two larger leaf sizes all but one
  are of 16 to 32 KB: a commit in the middle of a file leaves there
  blocks of the file that are replaced after it. Which blocks was
  not looked into. The tree written alone has 10 to 13 gaps: under
  4 KB at 4,096 bytes, under 16 KB at 16,384, of 8 to 64 KB at
  57,344.
- **Writers at once.** In `writers` a copy of the tree has 16,400
  gaps at 4,096 bytes. 46 % are of 8 to 16 KB, which is one write of
  the other tar, and 33 % of 16 to 32 KB, which is two; 4 % are
  under 4 KB, the size that a commit alone leaves. At 16,384 bytes
  13 % are of the size that a commit alone leaves, and at 57,344
  bytes 40 %. So at the small leaf nearly every break has another
  writer's data in it, which several logs would remove. At the large
  leaf the gaps cannot tell.
- **The compiler's processes** cut the files of the build cache
  likewise, with no sync at all: half the gaps are of 8 to 64 KB and
  a third of 64 KB to 1 MB.
- **The database.** At 4,096 bytes 38 % of its extents have the next
  one behind them and 38 % have it more than 1 MB ahead; at the
  larger sizes half and half. A file whose pages are rewritten lies
  over all that it has written.
- **Freed space.** After `churn` and after `full` the tree has 9 to
  15 gaps, as when written alone, and 2 to 5 of those after `full`
  are of 32 MB or more: a file that begins in one free block and
  ends in another. The files were not cut. But see the limits.

**Reading back**, from a server just started:

| | 4,096 | 16,384 | 57,344 |
|---|---|---|---|
| The tree, 221 MB in 10,740 files | 13.6 s | 16.7 s | 15.7 s |
| The large file, 230 MB | 0.76 s | 0.77 s | 0.97 s |
| Blocks that the cache did not have | 128,725 | 40,559 | 20,182 |
| Blocks that it had | 219,711 | 211,501 | 209,001 |
| Read from the disk | 456 MB | 453 MB | 452 MB |

- A leaf of 4,096 bytes makes six times the blocks of one of 57,344
  and costs the reader nothing that shows: the same bytes are read
  from the disk, in 29,000 reads at each size, and the tree takes
  the same time, which is that of the requests for each file.
- The large file was read at 303, 298 and 238 MB a second: a fifth
  slower at the largest leaf. It is one reading at each size, and
  the cause was not looked for.

**The collector on 8 GB.**

- `churn` needed one pass in 40 rounds, begun in the background:
  0.04 to 0.18 s, and 7 GB gained. Nothing waited.
- `full` took 33 copies, and 16 more after 17 were removed. It ran
  51 to 59 passes, of 1.25 s, 0.58 s and 0.40 s each at the three
  leaf sizes. The last pass at 4,096 bytes took 1.23 s, 0.32 s of
  it the mark, for 2.47 million live blocks, with lists of 11.8 MB;
  on 2 GB it took 0.32 s for 576,000 blocks, with lists of 2.7 MB.
  A pass costs in proportion to the live blocks: 0.5 to 0.7 s and
  about 4.8 MB for each million.
- A write that was refused cost 21 to 28 ms, the passes left out,
  against 4 to 7 ms on 2 GB: 220 to 300 s of the phase. Each is a
  commit. Why a commit there costs four times as much on a disk
  four times as large is not known.
- At the end 6 or 7 of the 512 segments held no live block, and
  11 to 34 MB lay in gaps too small to list.

**Limits.**

- No phase leaves small holes among live data. `churn` and `full`
  remove whole copies of the tree, of 14 segments each, and the
  space comes back in large free blocks: the last pass listed
  133 MB in 27 of them. That files written into freed space are
  whole says little about a disk whose free space is in pieces, and
  nothing about the need for evacuation.
- `churn` turned the free space of the 8 GB over little more than
  once. The run is longer than the others and the disk no older.
- `read` reads the tree that was written alone. What the pieces of
  `writers` cost a reader is not measured.
- The disk file was in the machine's memory.

### The commit beside held roots, as built

"The long run" left a question: a write that was refused cost 21 to
28 ms on a disk of 8 GB and 4 to 7 ms on one of 2 GB. Each is a
commit, and the cause was in the commit. The format does not change.

**The cause.** A commit visited every root that a caller holds, twice.

- `gc`, which drops the uncommitted blocks that nothing reaches,
  began its mark at each held root. Only a held root that is itself
  not yet committed leads to an uncommitted block.
- `removeUncommitted`, which drops the uncommitted IDs that no block
  can name any longer, walked the whole map of them. The map keeps
  the ID of every held root that was written since the mount, for as
  long as the root is held.
- navafs holds a root for every file it has looked up ("navafs:
  ninep and 9P2000.L", limits). `full` on 8 GB leaves it with 33
  copies of a tree of 10,740 files, and on 2 GB with a quarter of
  that.
- In the store alone, on a disk in memory, a commit of one small
  file took 5 ms beside 120,000 held roots and 47 ms beside 480,000,
  nearly all of it in the two walks.
- Every commit paid it, not only that of a refused write: each sync
  of SQLite, and each fragment of a commit that needs several.

**The change** (`bcache.go`).

- `gc` walks the list of uncommitted blocks and marks from those
  that are held. An uncommitted block is in the cache under its
  uncommitted ID exactly while it is on that list, so the marks are
  the same.
- `ucpending` lists the IDs in the map that are not known to be
  held: those of the blocks committed since `removeUncommitted` last
  ran, those it kept then, and those let go since. It looks at these
  alone. An ID that it finds held leaves the list, and
  `RemoveLiveBlock` returns it when the last hold is given up.
- The bound below which an ID may be dropped can fall from one
  commit to the next, when a new block names an old ID that is held.
  An ID is therefore compared with the bound of each commit, as
  before, and is not dropped at the moment it is let go.
- After each commit the map holds the IDs that it held before the
  change.

**Cost.** A commit looks up each uncommitted block among the held
roots, where it visited each held root; 8 bytes for an ID on the
list. Nothing in a read or a write.

**Verified.**

- `hold_test.go`. `TestUncommittedIDs`: the ID of a committed root
  resolves while the root is held, a commit looks at it once, and
  the commit after the root is let go drops it; the IDs of a file's
  leaves and index nodes go with the commit after their own.
  `TestCommitManyHeld`: 400 commits take 0.9 ms beside 200,000 held
  roots and 1.2 ms beside none. Without the change they took 3.0 s.
  The test allows twenty times the second figure and 0.2 s.
- Each part of the change was removed in a scratch copy, and a test
  failed for each: 7 of 7. The first run caught 6; the check of the
  leaves' IDs was written for the seventh.
- A server that ran the old walks after the new ones, and reported
  what they still found, reported nothing in a whole trial of the
  holes phase (below): 40,000 fragments beside more than 50,000
  held roots.
- All tests pass, and under the race detector. `TestCrash` seeds
  1–40 pass, and the short suite 40 times in a row.
- Each safeguard in the earlier lists was removed again in a scratch
  copy, and a test failed for each: 49 of the full disk, 28 of the
  sweep and the allocator, 18 of the chain, 17 of the hold rule, 27
  of the mark, 13 of entry leaves, 9 of the format, 18 of the
  extents, 20 of the counters, 51 of navafs.
- In the same trial, 300 MB written into small holes took 120 to
  123 s with the change and 201 to 246 s without it.

**Limits.**

- It has run on the mount, on 2 GB: a refused write costs 0.3 to
  0.5 ms where it cost 4 to 7.5 ("The run with the holes phase").
  The disk of 8 GB was not run again.
- navafs still holds every file it has looked up. That costs memory,
  and the mark a root for each.

### The holes phase and the third reading, as built

Two measurements that "The long run" lacked: a reading of files that
lie in pieces, and a disk whose free space is in small holes among
live data. Scripts only. Both have since run on the mount ("The run
with the holes phase").

**The third reading** (`workloads/run.sh`).

- Before the `read` phase the script now also writes a copy of the
  tree beside three other writers, as the `writers` phase does
  (`/beside`), and measures its extents (`beside`).
- Between stopping the server and starting it anew, the script has
  the kernel drop the disk file from the machine's memory (`sync`,
  then `dd iflag=nocache`), so that the phase reads the device. The
  limit of "The long run", that the disk file was in memory, ends
  with it. Checked on a file of 64 MB: all its 16,384 pages were in
  memory before, and none after.
- The phase reads the tree written alone, the large file, and the
  tree written beside the others, and saves the statistics after
  each. The report gives for each reading its speed, the blocks that
  the cache did not have, and what the store read from the disk. The
  first and the third are the same files: the difference is what the
  pieces cost a reader.

**The `holes` phase.**

- Before it, the script fills the disk with copies of the tree
  written two at once, until a write is refused, and removes one of
  each two. The blocks of the two lie among each other, so what is
  freed is in pieces between live blocks. The statistics of this are
  saved under the name `pairs`.
- The phase fills the disk again, with one copy at a time, measures
  the extents of the first (`holes`), and saves the statistics of the
  full disk before it removes the copies.
- The report gives the phase its row, and under the table: how much
  was written where so much had been removed, the free space of the
  full disk, and what its last pass found in gaps too small to list.
- The phase is the last. It can leave the store stuck ("The trial of
  the holes phase", below): the script then notes it, does not ask
  for the commit that would fail, and goes on to the next leaf size.

**Verified.**

- With `NOMOUNT=1`, in a plain directory: `unpack`, `read` and
  `holes` pass; the three readings are timed; `holes` is skipped, as
  `full` is, because it would fill the disk that holds the directory.
- The loops of `holes`, with a stub in place of tar that fails when
  the directory has more than six entries: 3 pairs and part of
  another, then 2 copies and part of another.
- `report.py` on a copy of the long run with made-up readings and
  figures for `holes`; and on the three runs of the author's, which
  print as before.
- With a stub in place of `rm` that refuses, the script says that
  the store is stuck and goes on to the next leaf size. On the mount
  it did so at two leaf sizes.

### The trial of the holes phase

What the `holes` phase does, without a mount: through ninep's client,
in writes of 10 KB, on a disk of 1 GB, with the source of Go 1.24.5
as the tree (108 MB in 10,700 files). The disk took four pairs of
copies and part of a fifth, 990 MB. One copy of each pair was then
removed, about 495 MB, and the disk filled again. One to seven runs at
each leaf size; the server has the change to the commit described
above.

| Leaf, bytes | 4,096 | 16,384 | 57,344 |
|---|---|---|---|
| Smallest free block, bytes | 8,288 | 16,480 | 57,440 |
| Written again, MB | 297 to 303 | 123, 214 | 79 |
| Of what was removed | 60 % | 25 %, 43 % | 16 % |
| In gaps too small to list, MB | 193 to 198 | 142, 313 | 418 |
| Mean fragment written, KB | 8.0 to 8.3 | 14.2, 12.6 | 41.7 |
| Extents for each file of several leaves | 2.25 to 2.36 | not measured | 2.78 |
| Runs that left the store stuck | 1 of 7 | 2 of 2 | 0 of 1 |

The figures at 4,096 bytes are of the six runs that did not stick,
and the extents at 57,344 are of a copy that was not finished.

**What comes back.**

- At leaves of 4,096 bytes, three fifths of the space removed could
  be written again; at 57,344, a sixth. The rest lay in gaps smaller
  than the smallest free block, which the sweep does not list: a
  fifth of the whole disk at the small leaf and two fifths at the
  large. It stays out of use until the blocks beside it die.
- The smallest free block grows with the leaf, and the pieces that
  two writers leave do not: both write 10 KB at a time.

**What writing into holes costs.**

- A fragment fills one hole, so the fragments are small: 8 KB at
  leaves of 4,096 bytes, where the pairs were written in fragments
  of megabytes. Each fragment is a write and a sync. The 300 MB took
  121 s, 2.5 MB a second; the pairs were written at 20 to 27 MB a
  second.
- Write amplification stays at 1.02: the header of a fragment is 40
  bytes.
- A file of several leaves written into the holes lies in 2.3
  pieces at leaves of 4,096 bytes, of 13 KB each, with 4 to 128 KB
  between nine in ten of them. Written alone it is in one.

**The store can stick.** In three of the ten runs it came to refuse
every write, the removal of a file among them.

- What was seen. The count of free bytes was 0; a commit had found
  no free block (`CommitWaits`); every write was answered "no space
  left on device"; a pass found nothing to list. In the runs at
  16,384 bytes the client then tried to remove every copy, and to
  make a directory, and both failed the same way; the run at 4,096
  bytes did not try. Twice the last pass still counted as live more
  than half the blocks of the copies removed before the disk was
  filled again.
- A restart ends it. The server stops with "storage full"; started
  anew on the same disk it removed the copies and a pass gained
  610 MB. What had been written and not committed is lost with the
  restart.
- The cause, as I read the code; no test shows it yet. A write is
  let in by a count of bytes: the free bytes, less the uncommitted
  blocks, less the reserve for a write that makes its file longer.
  A commit puts fragments into free blocks, and each free block
  loses its end, which is smaller than the next block, and 40 bytes
  for a header. "A full disk, as built" says that the count does not
  allow for them. Among holes of 8 to 17 KB and blocks of 4 to 16 KB
  that loss is a large part of the room, so the commit of what was
  let in takes more than was counted, uses up the reserve, and then
  finds no block. After that nothing can be written, and a removal
  writes its directory. The uncommitted blocks may come to 64 MB
  (`Maxuncommitted`); a commit of them that loses a quarter takes
  the whole reserve of 16 MB. The counts agree with this: in the
  runs at 4,096 bytes where one refused write waited 43 to 48 s for
  such a commit, 5 to 7 MB of the reserve were left, and where the
  commits were many and small, 15 or 16.
- Why the removed copies stayed live in two runs. The removal was in
  memory, and a pass frees only what the root table of the last
  commit no longer names. The root of the root table is the newest
  block, and a commit writes the blocks in the order in which they
  were stored, so a commit that runs out of room part of the way
  never reaches it.
- When. The commit that the timer forces every 30 s writes the
  removal while little else is uncommitted, and a run in which it
  falls well does not stick. With the timer off, the store stuck at
  16,384 and 57,344 bytes and not at 4,096, one run each. Of twelve
  runs at 4,096 bytes, with this server and three variants of it,
  one ended with no free bytes and four with 5 to 7 MB, of a reserve
  of 16 MB.
- It is a fault of "A full disk, as built", not of the change to the
  commit: a server without that change ended two of its three runs
  with 6 MB of the reserve left. "The room in free blocks, as
  built" corrects it.

**Limits.**

- It is not the mount: ninep's client, 9P2000, one tree of 108 MB,
  writes of 10 KB, a disk of 1 GB.
- Few runs, and what a run does depends on when the timer's commit
  falls.
- The disk was half dead when it was filled again, which is the
  hardest case for a store that does not evacuate, and not a steady
  state.

### The run with the holes phase

The author ran `PHASES="read full holes" workloads/run.sh` on
2026-12-12, on the default disk of 2 GB, at the three leaf sizes
(`navafs-runs/20261212-093359`). The server had the change to the
commit ("The commit beside held roots, as built") and not yet the
count of the next part. It is the first run of the third reading and
of `holes` on the mount.

**A refused write is cheap again.** In `full`, against the second
run, on the same disk:

| Leaf, bytes | 4,096 | 16,384 | 57,344 |
|---|---|---|---|
| Writes refused, the second run | 23,900 | 13,286 | 15,104 |
| Each waited, ms | 5.2 | 7.5 | 4.0 |
| Writes refused, this run | 23,900 | 15,573 | 15,348 |
| Each waited, ms | 0.50 | 0.28 | 0.37 |

The disk of 8 GB, where a refused write cost 21 to 28 ms, was not run
again.

**Reading files that lie in pieces.** The tree written alone, the
file of 230 MB, and the tree written beside three other writers; the
disk file was dropped from the machine's memory before the phase.

| Leaf, bytes | 4,096 | 16,384 | 57,344 |
|---|---|---|---|
| Tree written alone, s | 16.0 | 16.2 | 14.3 |
| Tree written beside others, s | 18.0 | 16.7 | 15.8 |
| The file, s | 0.88 | 0.86 | 0.92 |
| Read from the disk, alone, MB | 224 | 223 | 222 |
| Read from the disk, beside others, MB | 546 | 485 | 378 |
| Extents for each long file, beside others | 5.64 | 8.40 | 9.58 |

- The tree in pieces takes 3 to 12 % longer to read, and the store
  reads 1.7 to 2.4 times the bytes for it. It reads the disk 16 KB
  at a time (`Dcacheblksz`), and where four writers wrote at once
  three quarters of such a piece may be the others' blocks.
- The device does not show. With the disk file in memory, the second
  run read the tree in 13.5 to 15.3 s. A tree of 10,740 files costs
  1.5 ms a file whatever the store does, and the file of 230 MB is
  read at 250 to 270 MB a second.
- So on this device a reader pays little for one log. Where a read
  costs more than it does on NVMe, twice the reads would cost more.

**The `holes` phase.** The disk took four pairs of copies and part of
a fifth; one copy of each pair was removed; it was filled again.

| Leaf, bytes | 4,096 | 16,384 | 57,344 |
|---|---|---|---|
| Removed, MB | 893 | 898 | 898 |
| Written again, MB | 612 | 362 | 173 |
| Of what was removed | 69 % | 40 % | 19 % |
| Written again at, MB a second | 2.4 | 4.8 | 7.9 |
| Mean fragment, KB | 8.5 | 13.7 | 38.6 |
| In gaps too small to list, MB | 331 | 573 | 726 |
| The store stuck | yes | yes | no |

- It agrees with the trial. At leaves of 4,096 bytes the trial had
  60 % written again, at 2.5 MB a second, in fragments of 8.0 to
  8.3 KB.
- A sixth of the disk at the small leaf, and a third at the large,
  ended in gaps too small to list.
- At 57,344 bytes the copy written into the holes has its long files
  in 10.1 extents each, of 73 KB: as the copy written beside three
  writers has them, and not as one written alone, which has 1.03.
  At the other two sizes the extents could not be measured: the store
  was stuck.

**The store stuck on the mount**, at 4,096 and at 16,384 bytes.

- Every removal was refused with "no space left on device": 70,524
  files at the small leaf and 55,533 at the middle one.
- The server then ended with "storage full", and with it went what
  it had accepted and not written: 21 MB and 15 MB.
- The stuck store is slow to say no. The removals took 1,108 s and
  371 s, 16 ms and 7 ms each: every refusal tried the commit, and
  one in 23 ran a pass of the collector, 3,060 and 2,517 passes
  that found nothing.
- At 57,344 bytes it did not stick. The full disk had 38,920 bytes
  less than the reserve free.

**Limits.**

- One run, on NVMe, of one tree.
- The times of `read` include the device, and those of earlier runs
  do not.

### The room in free blocks, as built

The correction of the stuck store ("The trial of the holes phase",
"The run with the holes phase"). Committed in 65cb151. **The disk
format is now version 4;** a disk of version 3 is refused.

**The fault, in the store alone.** `TestFullOfHoles` (`full_test.go`)
fills a disk of 2 MB with files written in turn, removes every second
one, and fills the disk again with files of another size. Before the
change the commit of what had been let in found no free block with
blocks still to write, and the store then refused to take a name
away. That is the cause as the trial read it: a write was let in by
the bytes in the free blocks, and a commit cannot use all of them.

**The change.**

- **What a free block is sure to hold.** A commit writes one
  fragment into a free block, and goes on to the next free block
  when the fragment does not hold the next block; in the last free
  block the fragment also leaves room for the header of the one to
  come. So the blocks put into a free block take all of it but two
  fragment headers and less than the space of the largest block the
  store writes: all but the smallest free block, 8,288 to 57,440
  bytes at the three leaf sizes. Blocks whose space comes to no more
  than the bytes of the free blocks, less that much for each, find
  room, whatever their sizes.
- **A write is let in for that room.** `StoreBlocks` checks the
  blocks of a write, with those not yet committed, against the room
  so counted, less the reserve if the write makes its file longer.
  What is let in can therefore be committed, and the reserve is room
  that a commit can use.
- **The count is taken anew** after every commit and every pass, as
  before, from the free blocks as they then are. So the caution
  bears on the blocks that wait for a commit and not on the disk: a
  writer on a disk of holes is let in for less at a time, commits
  when it is refused, and goes on. When a pass joins free blocks
  the room rises by more than the bytes it frees.
- **The record of a free list** in the segment header now holds the
  number of free blocks on the list, in four bytes that were
  reserved. The count needs it for the segments whose lists the
  allocator has not read. Hence the new version.
- **While a commit writes,** its blocks and the header of their
  fragment are out of both counts, and the allocator leaves out the
  place of a fragment that is allocated and not yet written. A pass
  that ends meanwhile counts no room twice.
- **`Space`,** and so statfs. `Free` is the bytes in free blocks,
  as before. `Avail` is the room that longer files may use: less
  than `Free` less the reserve by one smallest free block for each
  free block. On an empty disk of 2 GB that is 1 MB at leaves of
  4,096 bytes and 7 MB at 57,344.

**Cost.** Nothing new in a read or a write: the two comparisons of a
write are against another number. Four bytes of memory for each
segment.

**The trial again,** with the change: the sequence of "The trial of
the holes phase", one run at each leaf size, on a disk of 1 GB.

| Leaf, bytes | 4,096 | 16,384 | 57,344 |
|---|---|---|---|
| Written again, MB | 294 | 194 | 60 |
| Before the change, MB | 297 to 303 | 123, 214 | 79 |
| Free on the full disk, MB | 30 | 35 | 47 |
| In gaps too small to list, MB | 187 | 283 | 407 |
| Mean fragment written, KB | 8.2 | 13.4 | 46.1 |
| Extents for each file of several leaves | 2.39 | 3.02 | 2.51 |
| The store stuck | no | no | no |

- At each leaf size the full disk then gave up every copy and took
  a new one, and the server ended without an error. Before the
  change both runs at 16,384 bytes stuck, and one of seven at 4,096.
- What the count costs. The full disk keeps 14 to 31 MB free beyond
  the reserve of 16: room that the store will not promise. At 57,344
  bytes a quarter less is written again; at 4,096 bytes the same as
  before.
- The space of the copies removed last is not reported free until a
  pass finds it, and a pass begins when room is short or a write is
  refused. That is as it was.

**A smaller index node.** At leaves of 4,096 bytes the smallest free
block is 8,288 bytes, because navafs lets an index node be 8,192
(`Maxblocksz`). One run more at that leaf size, with a server changed
for the trial alone so that an index node is no larger than a leaf,
and the smallest free block 4,192 bytes:

| Index node, bytes | 8,192 | 4,096 |
|---|---|---|
| Written again, MB | 294 | 366 |
| Of what was removed | 59 % | 74 % |
| In gaps too small to list, MB | 187 | 122 |
| Mean fragment written, KB | 8.2 | 5.7 |
| Written again in, s | 104 | 186 |
| Extents for each file of several leaves | 2.39 | 3.10 |

A quarter more comes back, in smaller pieces and more slowly. The
choice is the author's; nothing in the tree is changed for it.

**Limits.**

- The room is a lower bound, and a low one where the free blocks are
  near the smallest size: one of exactly that size counts for
  nothing, though it holds a block. A disk whose free blocks are all
  small is full for longer files while megabytes lie in them. What
  that leaves unused is in the table above.
- The bound takes the largest block that the store may write. One
  that took the largest block among those waiting for a commit would
  be tighter only while no large block waits, and a file as long as
  a leaf has one. Not built.
- The trial is of one tree, through ninep's client. The run on the
  mount is in the next part.
- A crash can tear the header of a free block that a sweep or a
  `Close` was writing. The list then ends there, and its record
  promises more than it holds, by what the list lost: one segment's
  list at the most. The count is right again when the allocator
  takes the segment or a pass sweeps it. Until then the reserve
  stands for it. The bytes counted free had the same fault before.
- A commit can still find no free block while a pass holds the
  segments that it sweeps. It waits for the pass, as before.
- A disk of version 3 does not open. The store has no tool to
  convert one.

**Verified.**

- `full_test.go`. `TestFullOfHoles`, above, with six seeds: what is
  let in is committed, the full disk has no room for longer files,
  it gives up names, takes a file in the room that makes, and has it
  all after a restart. With the count of bytes it fails: after 842 KB
  were let in where 846 KB had been removed, a commit finds the disk
  full. `TestRoomOfFreeBlocks`: the allocator's count for
  lists of large and of small free blocks, with a fragment allocated
  and then written, after a release, and for a store whose smallest
  free block is larger than a list's. `TestRoomDuringCommit` now
  also checks that both counts are less by the blocks and the header
  while a commit writes. `TestSpace` checks `Avail` against the
  room.
- `TestCommitFull` and `TestCommitWaitsForPass` are of a commit that
  finds no free block. The store no longer lets in a file that
  brings one about, so each test lets its file in by setting the
  count.
- `sweep_test.go`: the check of the free lists, which the crash test
  runs after every crash, compares the count in each record with
  the allocator's, and with the list where no crash came between.
  navafs: two checks of statfs allow for the room.
- Each part of the change was removed in a scratch copy, and a test
  failed for each: 21 of 21. The first run caught 14; three removals
  did not compile, and four were missed. The tests of the fragment
  being written, of a release, and of the larger smallest block were
  written for those.
- Two faults of the tests that the change brought out. One of the 49
  removals of "A full disk, as built", the count after a commit, was
  no longer caught: a commit now takes the header of its fragment
  off the counts, which leaves them right without the new count
  where it loses nothing else. `TestFullOfHoles` now compares the
  counts with the allocator's after a commit through many holes.
  And `TestFullStore` took a disk that was full for the file `fill`
  could not write to be full for one byte more. A pass that joins
  free blocks adds to the room they are sure to have, and the test
  failed in 6 of 400 runs, and in 10 of 30 under the race detector.
  It now fills what room is left with small files first; 1,000 runs
  pass, and 60 under the race detector.
- All tests pass, and under the race detector. `TestCrash` seeds
  1–40 pass, the short suite 40 times in a row, and the tests of a
  full disk 300 times in a row.
- Each safeguard in the earlier lists was removed again in a scratch
  copy, and a test failed for each: 7 of the commit beside held
  roots, 49 of the full disk, 28 of the sweep and the allocator, 18
  of the chain, 17 of the hold rule, 27 of the mark, 13 of entry
  leaves, 9 of the format, 18 of the extents, 20 of the counters, 51
  of navafs. Ten of them were rewritten for the new text of the code.
  The lists were run twice: in the first run `TestFullStore` could
  fail by chance and count as a catch.

### The run of the corrected store

The author ran `PHASES="full holes" workloads/run.sh` on 2026-12-12,
on the default disk of 2 GB, at the three leaf sizes
(`navafs-runs/20261212-145933`). The server had the count of "The
room in free blocks, as built", and its disks were of version 4. It
is the first run of that change on the mount.

**The store did not stick.** At each leaf size the full disk gave up
every copy without a refusal, and the server ended without an error.

**The `holes` phase.**

| Leaf, bytes | 4,096 | 16,384 | 57,344 |
|---|---|---|---|
| Removed, MB | 1,003 | 1,009 | 1,007 |
| Written again, MB | 603 | 394 | 161 |
| Of what was removed | 60 % | 39 % | 16 % |
| The run before | 69 % | 40 % | 19 % |
| Written again at, MB a second | 2.6 | 5.9 | 8.5 |
| Mean fragment, KB | 8.0 | 15.0 | 38.3 |
| In gaps too small to list, MB | 386 | 600 | 825 |
| Free on the full disk, MB | 32 | 31 | 39 |
| Extents for each long file | 3.25 | 5.08 | 11.25 |
| The store stuck | no | no | no |

- More was removed than in the run before, because the disk held
  less: that run kept the tree of its `read` phase, 222 MB, through
  the phases that followed.
- Of what was removed, 1 to 9 points less came back. The full disk
  keeps 15 to 23 MB free beyond the reserve of 16, room that the
  store will not promise. The figures of the run before, at the two
  sizes where it stuck, count the reserve, which that store spent,
  and the 21 MB and 15 MB that it accepted and never wrote.
- The extents of the copy written into the holes are measured at
  the two smaller sizes for the first time on the mount: its long
  files lie in 3.25 and 5.08 extents, of 19 KB and 33 KB. At 57,344
  bytes they lie in 11.25, of 73 KB, as before; that copy is a part
  of the tree, 3,326 files.
- The writers now wait for commits. At 4,096 bytes the writes of the
  second filling waited 76 s of its 232 s, against 9 s in the run
  before: a write that is refused commits what waits, and a commit
  into holes of 8 KB is slow. The filling took no longer; it took
  252 s before. At the other two sizes the writes waited 9 s and
  5 s, against 11 s and 4 s.
- A fifth of the disk at the small leaf, and two fifths at the
  large, ended in gaps too small to list.

**A refused write in `full`** cost more than in the run before. The
count is not the cause.

| Leaf, bytes | 4,096 | 16,384 | 57,344 |
|---|---|---|---|
| Writes refused | 11,961 | 11,971 | 12,089 |
| Each waited, ms | 1.51 | 0.80 | 0.69 |
| The run before, ms | 0.50 | 0.28 | 0.37 |
| Passes of the collector | 60 | 67 | 82 |
| The run before | 37 | 18 | 38 |

- The waiting is the passes: the writes waited 18.1, 9.6 and 8.4 s,
  and the passes took 19.2, 9.8 and 8.4 s. A refused write costs
  what the passes cost, divided among the refusals, and tar's
  refusals number as many as the files left in its tree when the
  disk fills.
- A trial of the `full` sequence, through ninep's client, on a disk
  of 1 GB, with the server of each run as the script built it
  (`bin` in each run's directory) and a client that goes on after a
  refused file as tar does. With the count of bytes and with the
  new count the passes are as many, and the waiting as long:

  | Leaf, bytes | 4,096 | 4,096 | 57,344 | 57,344 |
  |---|---|---|---|---|
  | Count | bytes | room | bytes | room |
  | First filling: passes | 38 | 36 | 34 | 35 |
  | They gained, MB | 0 | 0 | 0 | 0 |
  | Writes refused | 2,977 | 2,978 | 2,046 | 2,074 |
  | The writes waited, s | 8.0 | 7.5 | 2.9 | 3.1 |
  | Second filling: passes | 13 | 12 | 35 | 34 |
  | They gained, MB | 485 | 485 | 490 | 490 |

- The passes of a first filling gain nothing: nothing has been
  removed. Each marks the whole disk: 0.32 s at leaves of 4,096
  bytes on 2 GB, 0.10 s at 57,344. Why the store runs them, and the
  change that removes them, are in the next part.
- Why the run before had fewer passes is not tested. Its `full`
  began on a disk from which `read` had removed a file of 230 MB
  and what four writers wrote, so that its first filling was into
  freed space, as a second filling is.

**Limits.**

- One run, on NVMe, of one tree.
- The two runs differ in what the disk held as well as in the
  count, so that their figures compare only roughly. The trial
  compares the counts alone, and not through the mount.

### The pass that a commit makes needless, as built

Committed in c486656. The disk format does not
change.

"The run of the corrected store" left passes of the collector that
gained nothing: 34 to 38 of them as a disk of 1 GB filled, each a mark
of the whole disk, and all of the time that a refused write waited.

**The fault.** A server that printed each refusal, commit and pass, in
the trial of the part before, shows it.

- A write that makes its file longer is refused when the blocks not
  yet committed, its own blocks and the reserve come to more than the
  room. The blocks not yet committed include those that later writes
  replaced: making a file rewrites its directory, and every version
  of the directory since the last commit counts until a commit drops
  it. So the count runs into the room long before the disk is full.
  At leaves of 57,344 bytes, 19.5 MB waited at the first such
  refusal, and the commit wrote 4.0 MB of them.
- The store then committed, which made the room, and ran a pass all
  the same before it tried the write again. A pass "may find space"
  once a root on the disk is let go, and every commit of a directory
  brings that about: the version that the commit before wrote dies.
  What dies is a few blocks, in gaps too small to list, and the pass
  finds nothing.
- The room that the commit made is a fraction of what waited, so the
  next refusal is near, and so on down: a pass for each.

The reading of "The run of the corrected store" as it was first
written, that a file made on the full disk set the passes off, was
wrong; the passes come before the disk is full.

**The change.** `makeRoom` now stores the blocks of the write itself.
After the commit it tries the write again, and only a write that
still finds no room waits for a pass, or runs one, and is tried once
more. The cost is one more attempt for a write that has already
waited for a commit; a write that finds room pays nothing.

**The trial again:** the `full` sequence, on a disk of 1 GB.

| Leaf, bytes | 4,096 | 4,096 | 57,344 | 57,344 |
|---|---|---|---|---|
| | before | after | before | after |
| First filling: passes | 36 | 5 | 35 | 4 |
| Of them in the background | 1 | 3 | 2 | 3 |
| The writes waited, s | 7.5 | 0.60 | 3.1 | 0.22 |
| For each refused write, ms | 2.49 | 0.20 | 1.47 | 0.10 |
| Second filling: passes | 12 | 6 | 34 | 7 |
| The writes waited, s | 1.9 | 0.65 | 3.0 | 0.43 |

- As many bytes were written: 990 and 995 MB, then 538 and 537.
- Removing the copies between the two fillings ran no pass, where it
  ran 2 and 3. The writes of the removal that waited, 23 and 58 of
  them, found room after a commit. The space removed was found by
  the second filling, whose passes gained 548 and 547 MB.
- So the free space that `Space` reports after a removal on a full
  disk rises later than it did: 5 and 11 MB right after the removal,
  where it was 35 and 49. A write that needs the room still finds
  it.

**On the mount:** the `full` phase by itself, on a disk of 2 GB
(`navafs-runs/20261212-193014`), beside the same phase of "The run
of the corrected store". Both began on an empty disk. The figures
are of the whole phase: two fillings, the removal between them, and
the removal of everything at the end.

| Leaf, bytes | 4,096 | 16,384 | 57,344 |
|---|---|---|---|
| Passes, before | 60 | 67 | 82 |
| Passes, after | 20 | 21 | 19 |
| Of them in the background, after | 6 | 6 | 6 |
| The passes took, s: before | 19.2 | 9.8 | 8.4 |
| The passes took, s: after | 6.2 | 3.0 | 2.0 |
| Blocks the marks read, thousands: before | 2,975 | 1,870 | 1,639 |
| Blocks the marks read, thousands: after | 963 | 568 | 366 |
| Writes refused, after | 11,965 | 11,964 | 11,993 |
| The writes waited, s: before | 18.1 | 9.6 | 8.4 |
| The writes waited, s: after | 5.3 | 3.0 | 2.3 |
| For each refused write, ms: before | 1.51 | 0.80 | 0.69 |
| For each refused write, ms: after | 0.44 | 0.25 | 0.19 |
| The phase took, s: before | 325 | 298 | 293 |
| The phase took, s: after | 310 | 299 | 281 |
| Free once all is removed, MB: before | 150 | 150 | 150 |
| Free once all is removed, MB: after | 16 | 15 | 12 |
| Available then, MB: before | 134 | 133 | 132 |
| Available then, MB: after | 0 | 0 | 0 |

- The disk took as much: nine copies and part of a tenth, then four
  and part of a fifth, and 3,109 to 3,120 MB written, in both runs.
  The server's log is clean.
- A third of the passes are left, and a refused write waits a third
  as long. That is more than the trial's 0.1 to 0.2 ms: 13 to 15
  passes still ran for a write or a commit that waited, where the
  trial ran 2 or 3 for each filling. The run does not tell which
  writes those were.
  That they are the changes that tar makes on the full disk, each
  followed by a refused write (the second limit below), is a guess.
- **The free space of the emptied disk is wrong by more than it
  was.** After the phase removed everything, a disk of 2 GB reported
  12 to 16 MB free and nothing available; before the change it
  reported 150 and 133, which was wrong as well. The cause is not
  new ("What the sizes leave out", above): space that files gave up
  is free only after a pass lists it. Before the change the removal
  ran passes, because its writes waited and each wait ran one; now
  those writes find room after a commit. No pass begins in the
  background either: one begins when the room falls below half of
  what the last pass left, and on a full disk the last pass left
  none. The next write that finds no room runs the pass and has the
  space, as the second filling did. What is wrong is the figure
  that `df` shows, and what a program that asks before it writes is
  told. The remedy is in the part that follows.

**Limits.**

- A pass that finds nothing can still run: when a commit makes no
  room and something was let go since the last pass. That is once as
  a disk fills, and once more for each change made on the full disk
  that is followed by a refused write.
- The blocks that later writes replaced still count against the
  room until a commit, so a write can wait for a commit that it
  would not need if they did not count: 60 times as the test's disk
  fills. Each such wait is a commit and its sync.

**Verified.**

- `TestRoomAfterCommit` (`full_test.go`) rewrites a file of 600 bytes
  six times for every new file until the disk is full. Without the
  change 60 passes run, one for each write that waited; with it one
  pass, for the write that the commit made no room for. The disk
  takes the same 2,990 files.
- All tests pass, also under the race detector. The crash test
  passes for seeds 1–40, and the short suite passed 40 runs in a
  row.
- Each safeguard in these lists was removed in a scratch copy, and a
  test failed for each: 51 of the full disk, 4 of them for this
  change (the commit before a write is refused; the write tried
  after the commit and before a pass; the pass when the commit made
  no room; the write tried again after the pass); 21 of the holes;
  20 of the counters; 28 of the sweep; 27 of the mark; 18 each of
  the extents and the chain; 17 of the hold; 13 of the entries; 9 of
  the format; 7 of the commit; and 51 of navafs.

### The space after a removal, as built

Committed in c486656. The disk format does not
change.

**The fault** is the last finding of the part before: a full disk
whose files are removed goes on reporting itself full. The removal
needs no pass of the collector, and none begins in the background,
so the space is counted only when a write next finds no room. On the
mount an emptied disk of 2 GB reported 12 to 16 MB free and none
available.

**The change.**

- `Store.Reclaim` looks for the space, for a caller about to report
  what is free. Where the room is below the low-water mark
  (`Config.Lowwater`) and a pass may find space that the last did
  not, it commits, and then runs a pass or waits for the one under
  way. Otherwise it does nothing: with more room than the mark, or
  with nothing let go since the last pass.
- The commit comes first because the table of the last commit names
  what was removed since, and a pass keeps what it names. Without it
  `rm` followed by `df` would show nothing of what was removed.
- navafs calls it in statfs, before `Space`. Its page of statistics
  does not: reading the counters runs no pass, so a measurement does
  not change what it measures.
- `Space` itself is as it was.

**Cost.** Nothing in a read or a write. A statfs on a disk with room
above the mark looks at two numbers more. On a low disk where
something was let go, it costs a commit and a pass: whoever asks pays
for the answer.

**The trial:** the `full` sequence through ninep's client on a disk
of 1 GB, with a statfs after each removal.

| Leaf, bytes | 4,096 | 57,344 |
|---|---|---|
| Half removed: free and available before statfs, MB | 4, 0 | 3, 0 |
| What statfs reports, MB | 563, 547 | 558, 539 |
| It took, ms | 128 | 49 |
| Its pass gained, MB | 548 | 544 |
| Asked again: passes | 0 | 0 |
| All removed: free and available before statfs, MB | 1, 0 | 12, 0 |
| What statfs reports, of 1,023 MB | 1,011, 994 | 1,011, 991 |
| It took, ms | 16 | 5 |

- The fillings wrote what they wrote before the change: 990 and
  995 MB, then 538 and 537.
- The passes of the second filling gained 0 and 2 MB: statfs had
  found the space already.

**On the mount:** the `full` phase by itself, on a disk of 2 GB
(`navafs-runs/20261213-062959`). The phase now asks statfs after its
last removal and prints the answer.

| Leaf, bytes | 4,096 | 16,384 | 57,344 |
|---|---|---|---|
| With all removed, statfs: free, MB | 2,040 | 2,037 | 2,033 |
| Available, MB | 2,023 | 2,019 | 2,010 |
| Its pass took, ms | 9 | 8 | 5 |
| Its pass gained, MB | 2,024 | 2,022 | 2,021 |
| Passes in the phase | 22 | 25 | 21 |
| In the run before | 20 | 21 | 19 |
| The writes waited, s | 5.9 | 3.5 | 2.3 |
| In the run before, s | 5.3 | 3.0 | 2.3 |
| For each refused write, ms | 0.49 | 0.29 | 0.19 |

- The emptied disk reports itself empty: all but 8 to 15 MB of
  2,048 free, where it reported 12 to 16 MB free and none available.
  The pass that found the space had two live blocks to mark.
- The disk took as much as before, as many writes were refused, and
  the server's log is clean.
- One pass more than in the run before is the pass of statfs. The
  phase ran 1, 3 and 1 passes beyond that, for writes that waited,
  and the writes waited 0.6 and 0.5 s longer at the two smaller leaf
  sizes. Nothing in the change accounts for them: the phase asks
  statfs once, at its end. Two trials of the same code on 1 GB
  differed by a pass in one filling, so it may be the difference
  between two runs; no two runs of the same code on the mount tell.

**Limits.**

- On a low disk under change, each statfs runs a commit and a pass:
  every commit of a directory lets go a root on the disk, so
  something is nearly always let go. A pass took 0.1 to 0.3 s on the
  mount's full disk of 2 GB, and reads the index of every file. A
  program that asks every few seconds would keep the collector at
  work. No workload has measured that, and nothing limits it.
- Above the low-water mark the figure is as late as it was ("What
  the sizes leave out"): 128 MB as navafs is set, whatever the size
  of the disk. With `-lowwater 0` statfs looks for nothing.
- A statfs can now commit. The commit is the one that a write which
  finds no room asks for; the crash test has no case for it.
- `Reclaim` goes on when its commit finds no room, as `makeRoom`
  does, so that statfs still answers on such a disk. No test reaches
  that: in each state tried, the pass that the commit runs found the
  room.

**Verified.**

- `TestReclaim` (`full_test.go`): on a disk with room, a name taken
  away brings neither a commit nor a pass. Filled, with half of its
  files removed and the removal committed, the disk reports nothing
  available; `Reclaim` runs one pass, and nearly half the disk is. A
  new file then brings neither a commit nor a pass. The rest is removed
  and not committed, and `Reclaim` finds it. Opened again, the store
  reads its lists and runs no pass.
- `TestStatfsAfterRemoval` (navafs): files fill the disk through the
  server and are removed; statfs reports 48 MB of 64 free and 32
  available: a pass does not sweep the segment that the store is
  writing into, one of four here, and the reserve is a segment's
  size. Without the call it reports 16 MB free and none available.
- All tests pass, also under the race detector. The crash test
  passes for seeds 1–40. The short suite failed 2 of 40 runs in
  `TestReclaim` as first written: a pass in the background at times
  found the space before `Reclaim` did. The test now lets no pass
  begin in the background; it then passed 300 runs, and the short
  suite 60 in a row.
- Each safeguard in these lists was removed in a scratch copy, and a
  test failed for each: 57 of the full disk, 6 of them of `Reclaim`
  (the lists read by a store just opened; the low-water mark;
  nothing let go; the whole of it; the commit; the pass); 52 of
  navafs, one of them the call in statfs; and as before 21 of the
  holes, 20 of the counters, 28 of the sweep, 27 of the mark, 18
  each of the extents and the chain, 17 of the hold, 13 of the
  entries, 9 of the format and 7 of the commit.

### The sizes of the gaps

Step 6 asks how much of evacuation to build. The `holes` runs tell how
much space is left in gaps too small to list, and not what those gaps
are. A trial measured that: the `holes` sequence through ninep's
client, on a disk of 1 GB, against a server changed for the trial
alone, which reports the size of every gap after the removal and the
space of every block that the second filling commits. Nothing in the
tree is changed for it.

**What the removal leaves.**

| Leaf, bytes | 4,096 | 16,384 | 57,344 |
|---|---|---|---|
| Free after the removal, MB | 504 | 504 | 505 |
| In gaps large enough to list, MB | 353 | 258 | 99 |
| In smaller gaps, MB | 151 | 246 | 406 |
| Of those, in gaps of one full leaf exactly, MB | 0 | 118 | 151 |
| In gaps under 4 KB, MB | 35 | 34 | 32 |
| Gaps | 65,018 | 54,640 | 44,899 |
| The second filling then wrote, MB | 292 | 184 | 56 |

- Half of the disk is free and half live, evenly mixed: two writers
  laid their blocks by turns, and what one of them wrote is gone.
- At the larger leaves most of the free space lies in gaps that are
  too small by a little. Where two long files were written at once
  their leaves alternate, and the hole that one leaf leaves is 80
  bytes short of the smallest free block, which is a leaf and the
  headers of two fragments. At 4,096 bytes there is no such hole:
  the client writes 10 KB at a time, as tar does, and the two or
  three leaves of one write lie together.
- Gaps under 4 KB hold 32 to 35 MB at every leaf size, 6 to 7 % of
  what is free: what small files and the versions of directories
  leave.

**What an allocator could put there.** A model, over the gaps and the
blocks above, the blocks taken in the order they were committed and
again from the start when they run out. *As built*: the gaps of the
smallest free block and more, one fragment in each, until the room
that is sure falls to the reserve. *Fitted*: the next block goes on in
the gap of the fragment being written if it fits there, and otherwise
into the smallest gap that holds it and a fragment's header; the rest
of a gap is lost, as now, and the large gaps are kept for the reserve,
as now.

| Leaf, bytes | 4,096 | 16,384 | 57,344 |
|---|---|---|---|
| As built, measured: of the free space, written | 58 % | 37 % | 11 % |
| As built, in the model | 55 % | 33 % | 7 % |
| Fitted to gaps of 4,152 bytes and more, until a block finds none | 70 % | 45 % | 22 % |
| The same, the blocks that need no large gap going on | 70 % | 67 % | 73 % |
| Fitted to gaps of 256 bytes and more, those blocks going on | 76 % | 76 % | 83 % |
| Fragments, as built in the model | 18,672 | 7,297 | 568 |
| Fragments, the last row | 62,363 | 51,928 | 42,342 |

- The model is 3 to 4 points under the measurement, so its figures
  are rough. They are far enough apart to tell: two thirds to four
  fifths of the free space would take the blocks of this workload
  without a block being moved, at every leaf size.
- "Going on" is what tar does: a file too large for what is left is
  refused, and the smaller ones after it are written. Without it the
  first long file that finds the large gaps gone ends the filling.
- The price is fragments: 3 to 75 times as many, of 6 to 10 KB
  each.

**What evacuation would cost here.** The segments are half live. To
empty one the collector copies its live half, a byte for each byte
freed, and the rule of section 7, to evacuate only where a tenth or
less is live, would choose no segment at all.

**Limits.**

- One tree, one client, one write size, a disk of 1 GB, and not the
  mount.
- The model places blocks one by one, and the store takes the blocks
  of a write together. It ignores where the gaps lie, and so what
  taking a segment costs and how far apart a file's pieces end.

### Blocks fitted to gaps, as built

Committed in 5ba14cd. The layout of the disk does
not change and the format stays version 4; what a free list may hold
does (below).

Steps 1 to 3 of section 7, "Blocks fitted to gaps".

**What is built.**

- **Two kinds of free block.** A large one holds a fragment with the
  largest block of the store and the header of the next fragment:
  8,288, 16,480 or 57,440 bytes at the three leaf sizes. It was the
  smallest free block, and any block fits it. A small one is
  smaller, down to 4,152 bytes: a leaf of 4,096 bytes and the header
  of its fragment. It holds some blocks and not others.
- **The sweep lists both.** A gap under 4,152 bytes is left, as a
  gap under the large size was.
- **The record of a list counts its large blocks alone,** their
  bytes and their number, as it did when a list held nothing else.
  So the room that the store promises is counted as before, from the
  records. A store built before this change reads such a disk: it
  takes the large blocks and leaves the small. The other way, this
  store reads an older disk as it is.
- **The allocator holds the free blocks of the segments that it has
  taken, by size.** A block goes on where the chain ends for as long
  as it fits. One that does not goes to the smallest free block held
  that has room for it and the header of a fragment: of the segment
  that the chain ends in, if that has one, so that no checkpoint is
  written, and otherwise of another. If none held has room, the
  allocator takes the list of another segment, the one with the most
  in large blocks, as before. What was left of the block that the
  chain leaves is lost until the collector sweeps its segment, as
  before. (The choice was changed after the run on the mount, from
  the smallest block to the nearest: "The nearest free block, as
  built", below.)
- **A fragment names the place of the block to come.** The commit
  tells the allocator the size of the block that its next fragment
  begins with. Before, a fragment named the place after itself, and
  a fragment of a header alone, with a sync of its own, led the
  chain to the next free block. That fragment is now written only
  when a commit begins with a block that does not fit where the last
  commit ended, or when a segment must be taken first.
- **The room that is promised** is what it was: the large blocks,
  each less the size of a large one. The argument holds for any
  order of use. A block is turned away from what is left of a free
  block only when that is less than a large block, so no room that
  was counted is left behind; and what goes into a small block
  takes none.
- **When a pass begins,** the allocator lets go of the small blocks
  that it holds in segments where it holds no large one and the
  chain does not end. The pass sweeps those segments and lists the
  blocks again. Held, they would keep their segments from every
  pass.
- **A limit.** Beside the blocks of the segment taken last the
  allocator holds 65,536 at the most, a megabyte of memory. Past
  that it lets go of the segments taken first. No large block is
  among what it lets go of, here or at the start of a pass: a
  segment is taken only when no block held has room for the block
  to be written, and a large one has room for any.
- **`Close`** puts every block held back on its list. The store that
  opens the disk finds the free block that the chain ends in
  wherever it is on its list; it was the first.
- **`Space`** is as it was: free and available are of the large
  blocks.
- **Counters.** `Fitted` and `FittedBytes`: the fragments with
  blocks that went into small free blocks, and their bytes.
  `LastPass.Small`: the bytes that the pass listed in small blocks.
  `report.py` has a column for the first and names both under the
  table.

**The trial:** the `holes` sequence through ninep's client on a disk
of 1 GB, the store as committed (c486656) beside this one. About
504 MB are free after the removal.

| Leaf, bytes | 4,096 | 16,384 | 57,344 |
|---|---|---|---|
| Written after the removal, MB: before | 307 | 187 | 57 |
| After | 359 | 230 | 101 |
| Of the free space: before | 61 % | 37 % | 11 % |
| After | 71 % | 46 % | 20 % |
| The model of "The sizes of the gaps" | 70 % | 45 % | 22 % |
| Of it in fragments in small free blocks, MB | 60 | 52 | 52 |
| The filling took, s: before | 101 | 38 | 6 |
| After | 121 | 40 | 10 |
| MB/s: before | 3.0 | 4.9 | 9.5 |
| After | 3.0 | 5.8 | 10 |
| Fragments: before | 36,411 | 14,838 | 1,336 |
| After | 32,682 | 14,343 | 3,787 |
| Of them not followed by the next: before | 18,281 | 7,429 | 649 |
| After | 32,646 | 14,217 | 3,570 |
| The writes waited, s: before | 18.5 | 7.3 | 1.1 |
| After | 26.1 | 7.9 | 2.4 |
| Extents of a long file of the copy: before | 2.23 | 3.00 | 2.34 |
| After | 2.82 | 3.06 | 2.89 |
| Its mean extent, KB: before | 13.3 | 23.7 | 79.1 |
| After | 10.5 | 23.2 | 65.5 |
| The last pass left in gaps too small to list, MB: before | 175 | 291 | 407 |
| After | 117 | 44 | 35 |

- The store writes what the model said it would, a sixth to three
  quarters more than before: the model's third row.
- It writes no slower. Before, half of the fragments were headers
  alone, each with a sync, that led the chain from one free block to
  the next; they are gone. At 4,096 and 16,384 bytes the store uses
  more free blocks with fewer fragments.
- The files written there are in more pieces: a quarter more for a
  long file at 4,096 and 57,344 bytes, and the same at 16,384.
- The writes waited longer at 4,096 bytes, 26 s where 18. The
  filling is longer, and the trial does not tell what else is in
  it.
- The "before" of this trial wrote 307 MB at 4,096 bytes where the
  trial of "The sizes of the gaps" wrote 292 with the same store:
  two runs differ by that much.

**On the mount:** the author's run of `full` and `holes` on 2 GB (`navafs-runs/20261213-103522`), beside the phase `holes` of
"The run of the corrected store" (`navafs-runs/20261212-145933`).
That run was of the store before "The pass that a commit makes
needless" too, so its passes and waits are not the measure of this
change alone. About 1,005 MB are removed.

| Leaf, bytes | 4,096 | 16,384 | 57,344 |
|---|---|---|---|
| Written after the removal, MB: before | 603 | 394 | 161 |
| After | 703 | 437 | 211 |
| Of what was removed: before | 60 % | 39 % | 16 % |
| After | 70 % | 43 % | 21 % |
| The model | 70 % | 45 % | 22 % |
| Of it in fragments in small free blocks, MB | 123 | 47 | 62 |
| The phase took, s: before | 266 | 96 | 39 |
| After | 254 | 100 | 53 |
| MB/s over the phase: before | 2.3 | 4.1 | 4.1 |
| After | 2.8 | 4.4 | 4.0 |
| Fragments: before | 78,868 | 27,295 | 4,352 |
| After | 69,206 | 20,294 | 6,016 |
| Of them not followed by the next: before | 39,507 | 13,647 | 2,156 |
| After | 69,114 | 19,774 | 5,185 |
| The writes waited, s: before | 76.0 | 8.8 | 5.0 |
| After | 71.5 | 17.2 | 8.2 |
| Passes: before | 60 | 52 | 61 |
| After | 16 | 55 | 12 |
| Extents of a long file of the copy: before | 3.25 | 5.08 | 11.25 |
| After | 4.38 | 5.43 | 7.82 |
| The next extent of a file lies more than 1 MB on, or back: before | 0.4 % | 1.4 % | 16.8 % |
| After | 39.8 % | 50.1 % | 54.6 % |
| The last pass left in gaps too small to list, MB: before | 386 | 600 | 825 |
| After | 259 | 39 | 31 |

- The mount writes what the model said, as the trial did.
- It writes no slower at 4,096 and 16,384 bytes. At 57,344 the phase
  is a third longer for a third more written.
- **The pieces of a file now lie far apart.** Before, the next
  extent of a file lay within 64 KB of the last for 91 %, 74 % and
  8 % of the extents; now for 35 %, 16 % and 1 %. Two fifths to a
  half lie more than a megabyte on or behind. My reading, not
  measured apart: the allocator takes the free blocks that it holds
  by size, where it took them by address, so a file that is written
  through holes goes back and forth in its segment and among the
  segments held. This is the cost of the change to reading, and it
  is new.
- At 57,344 bytes the two runs wrote different files, 300 long ones
  where 176, so the extents of a long file do not compare.
- At 16,384 bytes the phase ran 55 passes where the other sizes ran
  16 and 12, 6.8 s of its 100. A pass begins when a write is refused
  after something was let go, and a write that goes through lets an
  index node go. Why this size had so many more such turns is not
  explained.
- What is still not written lies, by subtraction, in free blocks:
  about 510 MB at 16,384 bytes and 720 MB at 57,344 are in small
  ones, where the leaves do not fit and the room is not promised;
  at 4,096 bytes nearly nothing. There 259 MB are in gaps under
  4,152 bytes, most of them the holes of single leaves.
- `full`, in both its parts, put nothing into small free blocks: it
  frees whole segments. After `full`, statfs reported 2,034 to 2,040 MB
  free, as before.

**Limits.**

- One tree, one client; one run on the mount.
- Step 4 is not built. A filling ends when the large blocks are
  down to the reserve, whatever is left in small ones: at 57,344
  bytes four fifths of the freed space is still not written.
- A segment whose list has only small free blocks is never taken:
  the allocator takes a segment for its large blocks. What its
  small blocks hold waits for a neighbour to die.
- The hole that one full leaf leaves holds no full leaf, for want of
  40 bytes ("The sizes of the gaps"). Smaller blocks now go there.
- A list read from the disk does not tell how much it has in small
  blocks, so the first pass after a mount writes again every list
  that has some: a header for each of its free blocks.
- A sync for each fragment, as before. On a disk of small holes
  that is what the speed of writing is.
- What was left of a free block that the chain leaves is lost until
  a sweep, as before; the model's figures were for that.

**Verified.**

- The tests now run as a store of the default configuration does,
  with free blocks used from a quarter of the large size: 256 bytes
  under 1,120. Three tests assumed that nothing smaller than a
  large block was free, and say so now.
- `fit_test.go`, on lists written by hand: the smallest block that
  holds the block; the chain's own segment before another; the
  place named by the fragment before, with no fragment that only
  leads the chain; the largest block for a fragment that fills its
  own; room and free bytes untouched by what goes into small
  blocks; the chain followed through them by a mount; the lists
  after `Close`, and the mount that goes on from the middle of one;
  what the start of a pass lets go of; the limit. And on a store:
  holes among small files are listed, later files go into them, the
  files read back, no free block covers a live one, and the lists
  survive a restart.
- `TestCrashFitted` (`crash_test.go`): the crash test with small
  files beside the data file, written together and half of them
  removed, so that commits write into the holes: 19 to 37 fragments
  in small free blocks for each of ten seeds. The plain crash test
  leaves almost no small free block, and is as it was.
- Each part of the change was removed in a scratch copy, and a test
  failed for each: 36 of 36. The first run caught 32; three removals
  did not compile, and one was missed: of the segments that the
  chain does not end in, the allocator took the first that had a
  block large enough, not the smallest such block. The lists of
  `fit_test.go` now put the smallest in a segment taken later.
- A fault of a test that the change brought out. `TestReuse` ends by
  mounting its disk as a store with larger blocks, and compared the
  records with the lists by the other store's size of a large block.
  It failed when the commits, which run beside the test, left a
  block between the two sizes: seen in 40 runs in a row, not in one.
  The check now takes the size from the store that reads; 60 runs
  pass.
- All tests pass, and under the race detector. `TestCrash` and
  `TestCrashFitted` pass for seeds 1–40, and the short suite 40
  times in a row.
- Each safeguard in the earlier lists was removed again in a scratch
  copy, and a test failed for each: 7 of the commit beside held
  roots, 21 of the holes, 57 of the full disk, 28 of the sweep and
  the allocator, 18 of the chain, 17 of the hold rule, 27 of the
  mark, 13 of entry leaves, 9 of the format, 18 of the extents, 20
  of the counters, 52 of navafs. Fourteen of them were rewritten for
  the new text of the allocator and run again by themselves.

### The nearest free block, as built

Committed in 1e397c9. Nothing on the disk changes, and
the format stays version 4.

**Why.** On the mount the allocator of "Blocks fitted to gaps" wrote
what the model said, and scattered the files that it wrote: it took
the smallest free block that held a block, wherever in the segments
held that block lay. Before, the next extent of a file lay within
64 KB of the last for 91 %, 74 % and 8 % of the extents at the three
leaf sizes; then for 35 %, 16 % and 1 %, and two fifths to a half lay
more than a megabyte on, or behind.

**Three choices tried,** in the trial on 1 GB, each in a copy of the
store as committed (5ba14cd), one run of each.

- *By size:* the smallest free block that holds the block, as
  committed.
- *By address:* the first that holds it, onward from the end of the
  chain in its segment, then from the start of that segment, then in
  the other segments held.
- *Nearest small, then nearest large:* in the same places and the
  same order, the first small free block that holds it, and a large
  one only where no small one does.

| Leaf, bytes | 4,096 | 16,384 | 57,344 |
|---|---|---|---|
| Written after the removal, MB: before fitting | 307 | 187 | 57 |
| By size | 353 | 236 | 101 |
| By address | 356 | 196 | 75 |
| Nearest small, then large | 357 | 235 | 103 |
| Of it in small free blocks, MB: by size | 61 | 53 | 54 |
| By address | 60 | 19 | 26 |
| Nearest small, then large | 58 | 49 | 48 |
| The next extent within 64 KB: before fitting | 90 % | 54 % | 10 % |
| By size | 31 % | 10 % | 1 % |
| By address | 96 % | 53 % | 11 % |
| Nearest small, then large | 79 % | 54 % | 8 % |
| The next extent 1 MB or more on, or back: before fitting | 0.3 % | 0.9 % | 24 % |
| By size | 35 % | 59 % | 74 % |
| By address | 0.2 % | 0.8 % | 20 % |
| Nearest small, then large | 0.4 % | 3.9 % | 26 % |
| The filling, MB/s: by size | 2.6 | 5.5 | 5.9 |
| By address | 3.0 | 5.8 | 8.3 |
| Nearest small, then large | 3.0 | 6.7 | 8.5 |
| The writes waited, s: by size | 26.9 | 6.8 | 6.6 |
| By address | 27.4 | 3.2 | 1.6 |
| Nearest small, then large | 22.6 | 4.1 | 2.8 |
| Extents of a long file: by size | 2.9 | 3.0 | 3.1 |
| By address | 2.8 | 3.1 | 2.8 |
| Nearest small, then large | 2.8 | 2.9 | 2.9 |

- The trial shows what the mount showed: by size, a fifth to two
  fifths of the extents lie behind the one before, and the distances
  reach the size of a segment.
- By address puts the files together again, and at the two larger
  leaf sizes gives up most of what fitting gained. The first free
  block onward is often a large one, and a small block that goes
  there takes room that the store promises: 19 and 26 MB went into
  small free blocks where 53 and 54 did.
- The third choice writes what the choice by size writes, with the
  files about where they lay before fitting, and no slower.

**What is built:** the third choice, decided by the author on these
figures.

- The allocator holds the free blocks of a segment in the order of
  their addresses.
- For a block that does not fit where the chain ends, it looks in
  three kinds of place, in this order: onward from the end of the
  chain in its segment; that segment from its start; and each of
  the other segments held, in the order in which they were taken.
  In each place it takes the first small free block that holds the
  block and the header of a fragment, and a large one only if the
  place has no such small one.
- The rest is as it was: a fragment that fills its free block, and
  knows nothing of the block to come, names the largest block held;
  the start of a pass lets go of the small blocks of segments where
  no large one is held; the room that is promised is counted in the
  large blocks, and the argument for it does not depend on the
  order in which free blocks are used.
- A difference from the copy that was tried: among the other
  segments, the copy took a small block of any before a large one
  of any, and the store looks segment by segment. The two differ
  only where a segment that the chain has left still holds a large
  block. The trial was run again with the store as built: 356, 241
  and 99 MB written; 59, 53 and 54 MB of it in small free blocks;
  the next extent within 64 KB for 79 %, 55 % and 7 %, and 1 MB or
  more on, or back, for 0.4 %, 4.8 % and 25 %; 3.0, 5.6 and 8.2
  MB/s. That is the copy's row, within what two runs differ by.

**On the mount:** the author's run of `full` and `holes` on 2 GB
(`navafs-runs/20261213-182700`), beside the run of the choice by
size (`navafs-runs/20261213-103522`) and, for where the files lie,
the run before fitting (`navafs-runs/20261212-145933`). The phase
`holes`; about 1,005 MB are removed.

| Leaf, bytes | 4,096 | 16,384 | 57,344 |
|---|---|---|---|
| Written after the removal, MB: by size | 703 | 437 | 211 |
| Nearest | 703 | 442 | 230 |
| Of what was removed: by size | 70 % | 43 % | 21 % |
| Nearest | 70 % | 44 % | 23 % |
| Of it in fragments in small free blocks, MB: by size | 123 | 47 | 62 |
| Nearest | 124 | 40 | 55 |
| The phase took, s: by size | 254 | 100 | 53 |
| Nearest | 258 | 84 | 58 |
| MB/s over the phase: by size | 2.8 | 4.4 | 4.0 |
| Nearest | 2.7 | 5.3 | 4.0 |
| Fragments: by size | 69,206 | 20,294 | 6,016 |
| Nearest | 69,954 | 18,006 | 4,500 |
| Of them not followed by the next: by size | 69,114 | 19,774 | 5,185 |
| Nearest | 69,871 | 17,773 | 4,169 |
| The writes waited, s: by size | 71.5 | 17.2 | 8.2 |
| Nearest | 69.7 | 5.5 | 5.3 |
| Passes: by size | 16 | 55 | 12 |
| Nearest | 10 | 23 | 33 |
| Extents of a long file of the copy: by size | 4.38 | 5.43 | 7.82 |
| Nearest | 4.81 | 4.96 | 7.68 |
| The next extent of a file lies within 64 KB: before fitting | 91 % | 74 % | 8 % |
| By size | 35 % | 16 % | 1 % |
| Nearest | 82 % | 70 % | 7 % |
| It lies more than 1 MB on, or back: before fitting | 0.4 % | 1.4 % | 16.8 % |
| By size | 39.8 % | 50.1 % | 54.6 % |
| Nearest | 0.6 % | 2.6 % | 16.7 % |
| The last pass left in gaps too small to list, MB: by size | 259 | 39 | 31 |
| Nearest | 261 | 39 | 30 |

- **The pieces of a file lie together again**, nearly as before
  fitting: within 64 KB for 82 %, 70 % and 7 % of the extents, and
  more than a megabyte away for 0.6 %, 2.6 % and 16.7 %.
- **The space written is that of the choice by size**, or a little
  more: 70 %, 44 % and 23 % of what was removed. The mount agrees
  with the trial on 1 GB.
- It writes no slower: the same at 4,096 and 57,344 bytes, a fifth
  faster at 16,384, in one run of each.
- A file has as many extents as with the choice by size. The choice
  by place moves the pieces nearer; it does not make them fewer.
- The passes of the phase vary from run to run: 16, 55 and 12 by
  size; 10, 23 and 33 here, 2.4 s of the 58 at 57,344. The cause
  was found later ("The passes of a full disk that takes small
  changes").
- The counts of writes that waited and were refused do not compare
  between the two runs at the two larger sizes. tar goes on through
  the tree after the first refusal, so the counts follow the place
  in a copy where the disk filled: here just after a copy ended, at
  both sizes, and some 12,000 writes of the next were refused;
  there near the end of a copy, and 371 and 856 were. The time the
  writes waited does compare.
- `full`, in both its parts, is as it was: nothing into small free
  blocks, write amplification 1.01, and 2,035 to 2,040 MB free
  after all is removed.

**Limits.**

- One run on the mount, of one tree, with one client.
- The trial: one run of each choice, one tree, one client, 1 GB.
- The search goes through the free blocks held of a segment one by
  one, for each block that does not fit where the chain ends: at
  the most some 4,000 in a segment of 16 MB. The filling was no
  slower for it; the cost was not measured apart.
- A large free block that is passed over for a small one further on
  lies behind the chain from then on, and is used when nothing
  onward holds a block.
- After a mount the bytes in the small free blocks of one list stay
  unknown beyond the first pass: the list of the segment that the
  chain ends in, which no pass sweeps and the allocator takes when
  it next writes. A test written for this change found it; nothing
  depends on it.

**Verified.**

- `TestFitNearest` (`fit_test.go`) replaces `TestFitSmallest`: with
  lists made for it, a block goes into the first small free block
  onward from the end of the chain, past a large one that lies
  nearer and though a small one behind would hold it; then into the
  segment from its start; then into a large block; and a mount
  follows the chain. `TestFitSameSegment` now expects the segment
  taken earliest, and `TestFitRelease` a list with the new block.
- `TestCrashFitted` passes as it did, with 18 to 23 fragments in
  small free blocks for seeds 1–6.
- Each part of the allocator's choice was removed in a scratch copy,
  and a test failed for each: 38 of 38, six of them new. The first
  run caught 36. Missed: an allocator that looks from the start of
  the segment, not from the end of the chain, because no block
  behind the chain would have held the test's block; and a sweep
  that does not write a list again for its small free blocks alone.
  `TestFitNearest` now has a block behind that fits, and
  `TestFitHoles` compares, after the first pass that follows a
  mount, the allocator's count of the bytes in small free blocks
  with each list on the disk.
- The tests that hold a call of the disk's (`background_test.go`,
  and `TestSweepLeavesTaken`) waited without a deadline when the
  store did not do what they waited for, and a test that failed
  while a call of the collector's was held then waited in `Close`
  for the collector, which hid its message. The waits now end in
  ten seconds (`await`), and those tests free the disk before
  `Close` runs. With a fault put in, 13 runs of the suite ended by a
  timeout; ten of them now fail at once with the test's message.
  The other three loop in the store, where the fault removes the
  guard that ends a loop: a free list that goes back, a chain that
  takes a fragment of any number, a mark that reads every block as
  IDs.
- All tests pass, and under the race detector. `TestCrash` and
  `TestCrashFitted` pass for seeds 1–40, and the short suite 40
  times in a row.
- Each safeguard in the earlier lists was removed again in a scratch
  copy, and a test failed for each: 7 of the commit beside held
  roots, 21 of the holes, 57 of the full disk, 28 of the sweep and
  the allocator, 18 of the chain, 17 of the hold rule, 27 of the
  mark, 13 of entry leaves, 9 of the format, 18 of the extents, 20
  of the counters, 52 of navafs.

### The default leaf, as built

Committed in eb86b64. `DefaultConfig.Maxdatablocksz` is
16,384 bytes, where it was 57,344, and with it the default of
navafs's `-leaf`. The format stays version 4: the leaf size is not on
the disk, and a store reads blocks of any size, so a disk written
with another leaf opens as before and takes leaves of the new size
from then on. A large free block is then one of 16,480 bytes.

A disk written with leaves of 57,344 bytes, opened with the new
default:

- Its old leaves are read as they are. A write that changes part of
  one writes the whole of it again in leaves of the new size.
- The records of its free lists count the blocks that were large for
  the store that wrote them, of 57,440 bytes and more. The store
  with smaller leaves therefore promises less room than its free
  blocks have, never more, until a pass sweeps a segment or the
  allocator takes its list; either writes the record anew.

**Why.** The author's choice among the three sizes that every run
measured, from these figures of the runs on the mount:

| Leaf, bytes | 4,096 | 16,384 | 57,344 |
|---|---|---|---|
| SQLite, a sync at each commit: write amplification | 1.96 | 3.21 | 7.06 |
| Writers at once: write amplification | 1.47 | 1.94 | 3.34 |
| All seven phases: write amplification | 1.09 | 1.23 | 1.65 |
| Files written whole: write amplification | 1.01 | 1.01 | 1.01 |
| A disk of small holes: written of what was removed | 70 % | 44 % | 23 % |
| Filling those holes, MB/s | 2.7 | 5.3 | 4.0 |
| The writes waited there, s | 69.7 | 5.5 | 5.3 |
| The last pass on the full disk of 2 GB, s | 0.28 | 0.11 | 0.08 |
| Reading the tree back, s | 15.3 | 13.5 | 14.7 |

The first four rows are of "The whole run", the next four of "The
nearest free block, as built", the last of "The second run". At
16,384 bytes a small change made durable costs half of what it does
at 57,344, and a disk of small holes gives back twice as much; the
writes on such a disk do not wait as they do at 4,096, where a pass
and its lists also cost three times as much on a full disk of 8 GB
("The long run").

**Limits.** The filling of holes and the waits are of one run at
each size. No run was of a disk larger than 8 GB, nor of a hard disk.

**Verified.**

- `TestSmallerLeaf` (`format_test.go`): a disk is written with
  leaves three and a half times those of the store that then opens
  it, as 57,344 bytes to 16,384, with two files written by turns
  and one of them removed. The old file reads back; 40 changes to
  parts of its leaves, each made durable, read back; after a change
  to every leaf none is longer than the new size; the disk fills,
  gives back what is let go, and restarts; and no free block covers
  a live one. The test found what is said above of the records: a
  check of the records against the lists, made before any pass,
  failed, and is left out.
- All tests pass with the new default, and under the race detector.
  `TestCrash` and `TestCrashFitted` pass for seeds 1–40, and the
  short suite 40 times in a row.
- Each safeguard in the earlier lists was removed again in a scratch
  copy, with the tests that use the default configuration now at
  the new leaf, and a test failed for each: 7 of the commit beside
  held roots, 38 of the allocator's choice, 21 of the holes, 57 of
  the full disk, 28 of the sweep and the allocator, 18 of the
  chain, 17 of the hold rule, 27 of the mark, 13 of entry leaves, 9
  of the format, 18 of the extents, 20 of the counters, 52 of
  navafs.

### The rounds of the holes phase, as built

Committed in ed83fde. Only the workloads
change: `run.sh`, `report.py` and their README.

**Why.** The `holes` phase removed once and filled once. It told how
much of what was removed could be written again, 44 % at the default
leaf, and not what becomes of the rest as the disk goes on being
used: whether it comes back when its neighbours die, or more is lost
with each removal. The decision on evacuation (section 10, step 6)
wants that.

**What is built.**

- The phase has `CYCLES` rounds, 5 if not set. The first is the
  phase as it was: the disk full of pairs of copies written two at
  once, one of each pair removed, the disk filled with single copies.
- Each round after it removes every other copy on the disk, taken
  in the order in which the copies were written, and fills the disk
  again. Half of what the disk holds dies in each round, old and
  new alike; the first copy of all stays to the end.
- For each round the script saves the statistics before the filling
  and on the full disk, the bytes of the files removed, the seconds
  of the filling, and the bytes of the files on the full disk; and
  it measures how the first copy that the round wrote lies.
- `report.py` prints a row for each round under the table of the
  phases. It reads the runs from before the rounds as one round.

**A trial** of the same sequence through ninep's client, without a
mount: a disk of 1 GB, a tree of 108 MB, five rounds, one run at
each leaf size, with the store of eb86b64.

| Leaf, bytes | 4,096 | 16,384 | 57,344 |
|---|---|---|---|
| Round 1: removed, MB | 495 | 497 | 498 |
| Written, MB | 358 | 235 | 95 |
| Written of what was removed, rounds 1 to 5 | 72, 110, 105, 102, 101 % | 47, 126, 113, 109, 100 % | 19, 146, 127, 116, 101 % |
| Files on the full disk, MB, rounds 1 to 5 | 853, 895, 921, 932, 935 | 732, 822, 879, 917, 919 | 593, 735, 827, 889, 894 |
| In fragments in small free blocks, MB | 60, 21, 14, 9, 12 | 49, 21, 14, 5, 5 | 47, 12, 0, 3, 2 |
| In gaps too small to list, MB | 116, 75, 47, 38, 40 | 44, 27, 16, 9, 9 | 34, 19, 11, 7, 7 |
| MB/s of the filling | 3.1, 5.0, 6.3, 8.3, 6.2 | 6.0, 6.6, 9.6, 9.5, 9.7 | 8.7, 9.4, 9.9, 9.8, 9.3 |
| The writes waited, s | 20.4, 5.3, 4.5, 4.5, 22.2 | 6.3, 11.8, 5.8, 2.8, 1.2 | 1.9, 0.9, 0.2, 0.4, 0.5 |
| Extents of a long file of the round's first copy | 2.82, 1.06, 1.02, 1.05, 1.04 | 2.97, 1.04, 1.00, 1.03, 1.02 | 3.06, 1.06, 1.01, 1.02, 1.01 |

- No fault: every removal on the full disk went through, at each
  size, and the server ended as it should.
- **What the first round left unused came back.** After the first
  round more is written than was removed, and by the fifth as much:
  the full disk then holds 935, 919 and 894 MB of files, where
  after the first round it held 853, 732 and 593.
- The gaps too small to list shrink with it, to 40, 9 and 7 MB, and
  little goes into small free blocks after the second round.
- The first copy of a later round lies in one piece, or nearly:
  1.00 to 1.06 extents for a long file, where that of the first
  round has about 3.
- The leaf sizes end within 41 MB of each other. What a large leaf
  loses on a disk of small holes it loses in the first round.

**On the mount.** Run `20261214-050717`: `PHASES=holes`, a disk of
2 GB, a tree of 222 MB in 10,740 files, five rounds, the store of
eb86b64. The whole phase took 1,114, 644 and 550 s.

| Leaf, bytes | 4,096 | 16,384 | 57,344 |
|---|---|---|---|
| Round 1: removed, MB | 1,003 | 1,009 | 1,009 |
| Written, MB | 709 | 413 | 231 |
| Written of what was removed, rounds 1 to 5 | 71, 108, 108, 103, 101 % | 41, 134, 115, 112, 100 % | 23, 146, 126, 112, 100 % |
| Files on the full disk, MB, rounds 1 to 5 | 1,712, 1,783, 1,862, 1,894, 1,900 | 1,422, 1,647, 1,776, 1,881, 1,881 | 1,240, 1,546, 1,723, 1,818, 1,816 |
| In fragments in small free blocks, MB | 120, 49, 26, 16, 28 | 40, 14, 10, 1, 1 | 56, 5, 3, 0, 0 |
| In gaps too small to list, MB | 257, 186, 113, 95, 100 | 38, 22, 11, 10, 10 | 30, 14, 8, 7, 7 |
| MB/s of the filling | 2.8, 4.1, 5.9, 9.5, 8.3 | 7.0, 10.3, 10.7, 12.6, 12.1 | 4.2, 12.9, 13.9, 12.8, 14.2 |
| The writes waited, s | 74.8, 27.7, 24.0, 13.9, 37.6 | 12.9, 5.1, 13.9, 5.9, 4.4 | 27.6, 3.2, 0.6, 1.3, 0.8 |
| Passes of the collector | 11, 12, 11, 10, 13 | 38, 31, 8, 9, 9 | 334, 21, 8, 14, 11 |
| Extents of a long file of the round's first copy | 4.58, 1.04, 1.07, 1.05, 1.01 | 5.27, 1.02, 1.07, 1.01, 1.09 | 7.64, 1.03, 1.07, 1.03, 1.03 |

- No fault: no removal stuck, at any size or in any round, and the
  logs of the server and of the phase hold no error.
- **The mount agrees with the trial.** After the first round more
  is written than was removed, and by the fifth as much. The full
  disk then holds 93, 92 and 89 % of its 2,048 MB in files, where
  after the first round it held 84, 69 and 61 %.
- The gaps too small to list shrink to 100, 10 and 7 MB. At 4,096
  bytes they stay at 5 % of the disk; at the default leaf they are
  half of one percent.
- A long file of a later round's first copy lies in 1.01 to 1.09
  extents, where that of the first round has 4.6 to 7.6.
- The filling of a later round is faster than that of the first:
  at the default leaf 10 to 13 MB/s, where the first made 7.0.
- The first round at the default leaf wrote 413 MB, 41 % of what
  was removed, where the run before this one wrote 442 MB, 44 %,
  with the same store and sequence. The first round varies by that
  much from run to run.
- **The first round at 57,344 bytes made 334 passes**, which took
  22.7 s of the 55 s of its filling; the two earlier runs of the
  same sequence made 33 and 12, and the last of them had the same
  store but for its default leaf, which the script sets itself.
  The part that follows has the cause. Nothing was lost or refused
  that should not have been.

**Limits.**

- **Copies die whole.** A copy that is removed lay among others in
  pieces, and its neighbours are as likely to die in the same round
  or the next: free space joins again. Where single files die among
  files that stay, the holes are of one file and their neighbours
  live on. The phase does not make such a disk, and says nothing of
  it.
- One run at each size and one tree, on the mount as in the
  trial. The client of the trial does not sync after a removal, as
  the script does.

### The passes of a full disk that takes small changes

Found with the store of ed83fde; nothing is changed.

**The sequence again, without a mount.** The first round of the
`holes` phase through ninep's client, on a disk of 2 GB with the
tree of the mount's run and leaves of 57,344 bytes. The client goes
on after a refusal as tar does: it makes the directories again,
tries each file, leaves short a file whose write is refused, and
sets the time of each file it made. The server printed each pass
with what had set it off, and each write that was refused or let in
with little room to spare. Two runs: 96 passes in the filling, then
36. The number varies here as on the mount.

**What the server shows.**

- In the first run 92 of the 96 passes listed nothing: they wrote
  the list of no segment and gained no room, at 51 ms each. All 92
  were set off by a commit alone: its new table of roots, and the
  roots of the directories that the commit replaced, let go by the
  server. No file had been removed, and the allocator had not gone
  on to another segment.
- In the second run the pass that found the space of the copies
  removed left the room 20,808 bytes above the reserve, and there
  it stayed through the 30 passes that followed. In that time
  1,594 changes were let in: files made, and writes that needed no
  more than 20,496 bytes, the leaf of a file after its second write
  of 10 KB. Their blocks went into small free blocks, which do not
  count toward the room, so the room did not fall.
- Each of the 30 passes was run by a write that needed more, most
  often 30,736 bytes, the leaf after the third write of 10 KB. The
  write was refused; `makeRoom` committed the changes let in before
  it; the commit said that a pass might find space; the pass found
  none; and the write was refused for good. The next file of the
  tree began the same again.
- Then the room fell below the reserve. Of the 30,055 attempts that
  followed, none had anything to commit and none ran a pass.

**So** a full disk has a margin of room above the reserve that is
smaller than the largest write, and while it lasts every change
smaller than the margin gets in, and every write larger than it
commits those changes and runs a pass that finds nothing. The
number of passes is the number of such writes before the margin is
gone, and the margin is what the last large free block happened to
leave. That is the variation between runs: 12, 33 and 334 on the
mount, 36 and 96 here. Whether the margin of the mount's run was
large is not known; the room is not in what the script saves.

This is the second limit of "The pass that a commit makes needless,
as built": a pass for each change made on the full disk that is
followed by a refused write. tar makes thousands of such changes.

**What it costs.** One mark of the whole disk for each: 68 ms on
the mount's 2 GB, 22.7 s in all. The mark grows with the disk
(1.25 s for a pass on a full disk of 8 GB with leaves of 4,096
bytes), so on a large disk a program that goes on writing to a full
disk would wait that long for each refusal.

**Why no rule is at hand.** `garbage` is one bit: something on the
disk may have been let go since the last pass began. To skip the
pass the store must know that what was let go cannot make room for
the write.

- The store cannot tell a root that a write replaced from the root
  of a file that was removed: navafs lets both go with `Forget`.
  The first frees a few blocks, the second a whole file.
- Were the bytes let go counted, the count would not bound the room
  gained. The room is counted in large free blocks, and a block of
  a few bytes that dies between two small free blocks makes a large
  one of them.
- The passes of this sequence wrote no list. What the commits let
  go was either too small to list or in a segment that the
  allocator holds, which a pass leaves for a later one; the trial
  does not tell which, and the store does not know where a block
  that a write replaced lies.

A rule that skips the pass would therefore refuse, now and then, a
write that a pass would have let in. **The author has decided to
leave the store as it is** (section 8, "The cost of a refused
write"): the cost is the wait of a program that writes to a full
disk, and no write is refused wrongly.

### The thin phase, as built

Committed in cc6c6b8. Only the workloads change:
`run.sh`, `report.py` and their README. On the mount the phase has
run its five rounds three times at each leaf size, in five runs:
the first hung in its fifth round ("The request that had no
answer", below), and the last was of the allocator that keeps the
ends of free blocks ("The ends that the chain leaves, as built",
below). Two more runs made fifteen rounds at the default leaf,
the second with the directories that a round empties removed
("Fifteen rounds of the thin phase", below).

**Why.** In the rounds of the `holes` phase copies die whole: the
neighbours of a hole die in the same round or the next, and free
space joins again. That is the first limit of those rounds. The
decision on evacuation (section 10, step 6) wants the other disk as
well, where single files die among files that stay: a hole is then
as wide as one file, and its neighbours live on.

**What is built.**

- A phase `thin`, the last of the script's. Before it the script
  fills the disk with copies of the tree written one after another,
  so that each file lies whole; those writes are in the statistics
  as `copies`.
- Each of `CYCLES` rounds, 5 if not set, removes half of the files
  on the disk and fills the disk again with whole copies. The files
  are chosen one by one, each with a chance of one half, among all
  the copies, old and new alike.
- The choice is awk's `rand`, seeded with the number of the round,
  over the sorted names: the same list of files gives the same
  choice.
- For each round the script saves what a round of `holes` saves:
  the statistics before the filling and on the full disk, the bytes
  of the files removed, the seconds of the filling, and the bytes of
  the files on the full disk; and it measures how the first copy
  that the round wrote lies.
- If the store refuses a removal the phase stops and marks the
  store stuck, as `holes` does; and `thin` does not run if `holes`
  left the store stuck.
- `report.py` prints the rounds of `thin` in a table like that of
  `holes`.

**A trial** of the same sequence through ninep's client, without a
mount: a disk of 1 GB, a tree of 108 MB, five rounds, one run at
each leaf size, with the store of eb86b64. The disk full of copies
written one after another held about 990 MB of files at each size.
Each round removed half of the 80,000 to 100,000 files on the disk.

| Leaf, bytes | 4,096 | 16,384 | 57,344 |
|---|---|---|---|
| Removed, MB, rounds 1 to 5 | 488, 489, 475, 463, 463 | 491, 458, 434, 425, 445 | 491, 437, 412, 399, 394 |
| Written of what was removed | 91, 97, 98, 99, 99 % | 82, 94, 98, 99, 100 % | 68, 93, 96, 98, 99 % |
| Files on the full disk, MB | 945, 928, 917, 912, 907 | 909, 884, 873, 870, 869 | 836, 805, 790, 782, 778 |
| In fragments in small free blocks, MB | 14, 19, 22, 24, 25 | 27, 38, 43, 46, 45 | 64, 100, 114, 115, 112 |
| In gaps too small to list, MB | 39, 55, 61, 67, 70 | 28, 34, 36, 37, 39 | 23, 27, 27, 28, 28 |
| MB/s of the filling | 4.4, 4.5, 4.3, 4.2, 4.2 | 7.5, 6.0, 5.9, 6.1, 5.6 | 7.4, 6.5, 6.7, 6.6, 7.0 |
| The writes waited, s | 1.9, 5.4, 2.8, 3.2, 4.1 | 3.0, 4.5, 3.8, 5.2, 6.5 | 1.3, 3.1, 4.4, 2.2, 3.0 |
| Passes of the collector | 5, 6, 5, 5, 6 | 6, 6, 6, 6, 6 | 5, 5, 6, 6, 6 |
| Extents of a long file of the round's first copy | 1.42, 1.58, 1.67, 1.81, 1.89 | 1.53, 1.66, 1.97, 2.07, 2.01 | 1.58, 1.85, 2.20, 2.09, 2.16 |
| Next extent within 64 KB of the last | 68, 76, 76, 79, 78 % | 50, 62, 68, 71, 71 % | 13, 31, 29, 25, 31 % |

- No fault: every removal on the full disk went through, at each
  size and in each round; the removal of everything at the end went
  through; and the server ended as it should.
- **Each round the full disk holds less, and the loss slows.** From
  one round to the next the files on the full disk fall by 17, 11,
  5 and 5 MB at 4,096 bytes; by 25, 11, 3 and 1 MB at the default
  leaf; by 31, 15, 8 and 4 MB at 57,344. At the default leaf the
  disk has all but settled after five rounds. At the other two it
  still loses 4 or 5 MB a round.
- **After five rounds the full disk holds 907, 869 and 778 MB of
  files**, 89, 85 and 76 % of its 1,024 MB. The disk of whole
  copies held 97 %, and the trial of the `holes` rounds ended at
  935, 919 and 894 MB. Files that die singly cost 28, 50 and 116 MB
  more than copies that die whole.
- The gaps too small to list grow at 4,096 bytes, from 39 to 70 MB,
  and have not stopped. At the other sizes they settle at 39 and
  28 MB.
- A long file of a round's first copy lies in about two pieces
  after five rounds, where that of a later round of `holes` lies in
  one. At 4,096 and 16,384 bytes most of the pieces lie within
  64 KB of the one before; at 57,344 three in ten do.
- The filling makes 4.2, 6 and 7 MB/s. The later rounds of the
  `holes` trial made 5.0 to 8.3, 6.6 to 9.7 and 9.3 to 9.9.
- **Not all of the room is counted.** Beside the files, the free
  blocks that the store counts and the gaps too small to list, the
  full disk of the fifth round has 24, 91 and 182 MB; that of the
  first has 20, 64 and 138. That is the directories and trees,
  which should not grow with the leaf, and the small free blocks that
  took nothing, which no statistic counted then: `Space.Free` has
  the large free blocks alone, and the pass counts the small ones
  only of the lists that it writes. They are counted now ("The
  small free blocks of a full disk", below).

**On the mount.** Three runs of `PHASES=thin`, on a disk of 2 GB
with a tree of 222 MB in 10,740 files, all with the store of
eb86b64. Run `20261214-135158` ran four rounds at leaves of 4,096
bytes and hung in the fifth, for a cause that is not the phase's as
far as is known (the part that follows). Run `20261214-150252`,
with the server of the part that follows, ran the five rounds at
16,384 and at 57,344 bytes, in 29 and 27 minutes. Run
`20261214-165948`, with the same server, ran the five at 4,096
bytes, in 34 minutes; the table has that run for 4,096. The disk
full of copies held 2,006 MB of files at 4,096 bytes and 2,017 at
the other two.

| Leaf, bytes | 4,096 | 16,384 | 57,344 |
|---|---|---|---|
| Removed, MB | 1,023, 943, 982, 962, 988 | 1,031, 928, 937, 966, 956 | 1,023, 877, 854, 930, 885 |
| Written of what was removed | 96, 98, 99, 100, 100 % | 91, 96, 98, 99, 100 % | 82, 88, 100, 98, 98 % |
| Files on the full disk, MB | 1,964, 1,947, 1,936, 1,931, 1,930 | 1,921, 1,881, 1,862, 1,852, 1,848 | 1,837, 1,731, 1,733, 1,718, 1,699 |
| In fragments in small free blocks, MB | 14, 19, 22, 23, 23 | 14, 23, 23, 24, 24 | 45, 39, 66, 66, 68 |
| In gaps too small to list, MB | 41, 57, 64, 69, 72 | 25, 31, 33, 34, 34 | 22, 23, 22, 22, 24 |
| MB/s of the filling | 7.6, 7.0, 7.4, 6.3, 6.1 | 10.2, 9.4, 9.5, 8.5, 7.6 | 11.2, 12.4, 10.3, 9.7, 10.1 |
| The writes waited, s | 4.5, 8.7, 7.7, 6.6, 10.8 | 3.8, 3.8, 2.2, 3.3, 2.9 | 3.0, 1.0, 2.4, 8.5, 2.9 |
| Passes of the collector | 7, 10, 10, 9, 8 | 9, 10, 9, 12, 10 | 14, 7, 11, 50, 10 |
| Extents of a long file of the round's first copy | 1.00, 1.09, 1.41, 1.60, 1.52 | 1.04, 1.20, 1.44, 1.72, 1.82 | 1.03, 1.28, 1.95, 1.89, 2.22 |

- No fault in the two runs that ended: every removal went through,
  no store stuck, and the script ended as it should.
- **The run repeats.** The four rounds of the run that hung left
  1,965, 1,947, 1,937 and 1,932 MB of files on the full disk: within
  1 MB of the same rounds of the run in the table. A fourth run,
  `20261214-191521`, of all three sizes with the count of small
  free blocks ("The small free blocks of a full disk", below),
  ended at 1,929, 1,850 and 1,700 MB: within 2 MB of the table. Its
  rounds at 57,344 bytes differ from the table's by as much as
  10 MB.
- **The full disk holds 94, 90 and 83 % of its 2,048 MB in files**
  after five rounds: 1,930, 1,848 and 1,699 MB. The trial on 1 GB
  held 89, 85 and 76 %. The mount holds more than the trial at
  every size; the order of the sizes and the shape of the rounds
  are the same.
- **Against copies that die whole.** The five rounds of `holes` on
  the mount ended at 1,900, 1,881 and 1,816 MB. Files that die
  singly cost 33 MB more at the default leaf and 117 MB more at
  57,344 bytes. At 4,096 bytes they cost nothing: the disk of
  `thin` held 30 MB more than that of `holes`.
- **The two smaller sizes have all but settled; 57,344 has not.**
  From one round to the next the files on the full disk fall by 17,
  11, 5 and 1 MB at 4,096 bytes; by 40, 19, 10 and 4 MB at 16,384;
  at 57,344 by 106 MB, then rise by 2, then fall by 15 and 19.
- The gaps too small to list grow at 4,096 bytes, as in the trial,
  from 41 to 72 MB, by 3 MB in the last round. At the other sizes
  they stand at 34 and 24 MB.
- **The room that is not counted grows with the leaf and with the
  rounds.** Beside the files, the free blocks that the store counts
  and the gaps too small to list, the full disk has 27 MB in the
  first round and in the fifth at 4,096 bytes; 85 MB in the
  first and 143 in the fifth at 16,384; 167 and 294 MB at 57,344,
  a seventh of the disk. That is the directories and trees, and the
  small free blocks that took nothing. No statistic tells the two
  apart in these runs, so that the small free blocks hold most of
  it at the two larger sizes is an inference. The run with the
  count bears it out ("The small free blocks of a full disk",
  below).
- A long file of a round's first copy lies in 1.5, 1.8 and 2.2
  pieces after five rounds. In the rounds after the first, 67 to
  83 % of its next extents lie within 64 KB of the last at 4,096
  bytes, 74 to 77 % at 16,384, and 25 to 53 % at 57,344.
- The filling makes 6.1 to 7.6 MB/s at 4,096 bytes; 10.2 falling
  to 7.6 at 16,384; and 10 to 12 at 57,344. The last two rounds of
  `holes` made 9.5 and 8.3, 12.6 and 12.1, and 12.8 and 14.2.
- The fourth round at 57,344 bytes made 50 passes of the collector,
  where the others made 7 to 14, and its writes waited 8.5 s. That
  is what "The passes of a full disk that takes small changes"
  describes; the count of passes that found nothing was not taken.

**Limits.**

- On the mount each size has run its five rounds twice, with one
  tree, on a disk of 2 GB.
- The trial makes the sequence with another client, which does not
  sync after a removal and which ends a copy at the first write
  that is refused. tar goes on to the files that follow, and the
  small ones among them may fit the small free blocks that the
  trial left empty. The trial's tree is also another: its files
  are half as long in the mean. Either may be why the mount held
  more; which, is not found.
- The trial is one run at each size, one tree, a disk of 1 GB.
- Five rounds do not show where the disk settles at 57,344 bytes.
- A half chosen at random is one extreme, as copies that die whole
  are the other. The files of a real disk die in groups: a
  directory, a build, the files of one day.

### The request that had no answer

Committed in ec33447: `cmd/navafs` and its test. The
store and the format are untouched.

**What happened.** Run `20261214-135158` hung in the fifth round of
`thin` at leaves of 4,096 bytes, while tar wrote the fourth copy of
the filling. It is the one hang of its kind in the 22 runs under
`navafs-runs`. What was seen before the server was stopped:

- tar waited in the kernel's 9P client for an answer, for 17
  minutes in the end. It held no file open: it had written two
  files of a directory and was about to make the third.
- The server used no processor. It answered its statistics page and
  reported 124 MB available: the disk was not full.
- A second client, over a connection of its own, listed the same
  directory, made a file at the root and made a directory beside
  tar's files, each at once. The tree and the store were free.
- On the kernel's connection every byte sent had been received, in
  both directions, and nothing had passed since the hang began. The
  connection had carried 27.6 million messages each way.
- The kernel's log has no line about 9P.

**The stacks.** The server was then killed with SIGQUIT, which
prints the stack of every goroutine (`leaf-4096/navafs.log` of the
run). None had a request in hand. The reader of the kernel's
connection waited on the socket and the sender waited for an answer
to send, both for 17 minutes. No handler of navafs ran; the
collector and the commit process were idle.

**So** the server had answered, as far as it knew, every request
that it had begun, and tar waited. Three causes fit, and what is
left of the run does not tell them apart:

1. The kernel's client did not send tar's request, or lost the
   wake-up for its answer. This kernel (7.0.0-1025-nvidia) has
   failed in its 9P client before, with `cache=mmap`
   (`workloads/README.md`, "What to look out for"); the run used
   `cache=none`.
2. The server received the request and never began it, or began it
   and returned without an answer: ninep's handling of a tag that
   is used again, or a handler of navafs. Reading the handlers of
   navafs found none that returns without an answer; the reading
   was not thorough.
3. An answer was sent shorter than its header says, and the kernel
   waits for the rest.

Nothing ties the hang to the phase, which makes, removes and writes
files as the other phases do.

**What is built,** so that the next hang tells which:

- `/navafs/stats` has four more numbers, for all the connections
  together: `Requests`, the 9P requests that the server began to
  serve; `Answered`, those that it answered; `RequestBytes` and
  `ReplyBytes`, the bytes of the requests and of the answers.
  navafs counts them in ninep's hooks around a request, with four
  atomic additions for each request and no lock.
- `/navafs/goroutines` gives the stack of every goroutine, as
  SIGQUIT does, without ending the server.

**How to read them** when a client waits and the server is idle.
`ss -ti` shows the bytes that the server's socket received and
sent; a mount has one connection, so the numbers of navafs are that
connection's as long as no other 9P client has connected.

- A handler in the stacks: the request waits in the server, and the
  stack says for what.
- No handler, and more requests begun than answered: a handler
  returned without an answer.
- The socket received more than `RequestBytes`: ninep holds a
  request that it never began.
- `ReplyBytes` is more than the socket sent: an answer was not
  sent, or not whole.
- All equal: the server answered everything, and the fault is the
  kernel's.

**How it was verified.** `TestRequestCounters` writes and reads a
file and makes a request that fails, over a connection that counts
its bytes: as many requests are answered as begun, and the two
byte counts are those of the connection. `TestGoroutines` finds its
own stack in the page. `go build ./... && go vet ./...`; `go test
./...`; `go test -race ./cmd/navafs`. On a scratch server a copy of
a directory made 79 requests, all answered, and the page listed the
server's goroutines. On the mount, the three runs after the hang
made 28 to 30 million requests a leaf size; at each of the 78 times
that the script saved the statistics, as many were answered as
begun. None of them hung.

**Limits.**

- The cause of the hang is not found, and nothing is fixed. The
  numbers tell only at the next hang, and it took 19 runs to see
  the first.
- On the mount the byte counts were not compared with the socket's.
- A flush disturbs the counts: a request that was flushed is
  counted as answered, with the bytes of an answer that is not
  sent, and one flushed before it began is not counted as begun.
  The kernel flushes a request when a signal interrupts the program
  that waits for it.
- The numbers are of all the connections together. A second client
  that connects makes them unequal to one socket's.

**Seen on the way.** ninep does not close the socket of a
connection whose client has hung up: the reader returns, and the
socket stays half closed until the Go runtime collects it. Four
connections of the second client stood so for minutes. It keeps a
descriptor for a while, and is not the cause of the hang.

### The small free blocks of a full disk

Committed in 5c50cc2. The disk format is unchanged.

**Why.** On the full disks of `thin` the files, the free blocks that
the store counted and the gaps too small to list left room that
nothing counted: 143 and 294 MB of 2,048 on the mount at leaves of
16,384 and 57,344 bytes. That it lay in small free blocks which took
nothing was an inference, and the decision on evacuation needs the
number.

**What is built.**

- `Space` has a fourth number, `Small`: the bytes in the small free
  blocks that the store knows of. Those are the small free blocks on
  the lists that a pass or `Close` wrote since the store was opened,
  those that the allocator holds, and what is left of a small one
  that the chain ends in. It is not in `Free`, and no room is
  promised for it.
- navafs gives it with the rest of `Space` in `/navafs/stats`.
  statfs is as it was.
- `report.py` prints it for each round of `holes` and `thin`, in the
  column `small free MB`; for a run made before the server reported
  it, the column has a dash.

**Cost.** Nothing in a read, a write or a commit. `Space` adds up a
number for each segment and looks at the blocks that the allocator
holds, under the segment manager's lock, when the statistics or
statfs are asked for.

**What it does not count.**

- The small free blocks of a list read from the disk: the record of
  a list counts its large blocks alone. After a mount the number is
  low until a pass has written the lists again.
- The small free blocks that the allocator took and let go of, and
  what a fragment left of a free block, until a pass sweeps their
  segments.
- Gaps below the smallest free block that is listed, 4,152 bytes;
  the pass counts those.

**How it was verified.** `TestFitNearest` follows the count through
an allocation in a small free block, its commit and the next.
`TestFullOfHoles` checks, on a disk of holes and again when that
disk is full, that the bytes counted in large free blocks and in
small ones are together all that the lists and the allocator have.
`go build ./... && go vet ./...`; `go test ./...`; `go test -race .`.

**A trial** of the `thin` sequence through ninep's client, as before:
1 GB, a tree of 108 MB, five rounds, one run at each leaf size. The
full disk of each round:

| Leaf, bytes | 4,096 | 16,384 | 57,344 |
|---|---|---|---|
| Files, MB | 945, 928, 918, 914, 909 | 910, 881, 875, 871, 871 | 837, 802, 783, 787, 783 |
| In large free blocks, MB | 20, 21, 22, 21, 23 | 23, 25, 25, 26, 25 | 28, 30, 33, 33, 36 |
| In small free blocks, MB | 1, 1, 2, 2, 2 | 51, 72, 74, 75, 75 | 125, 155, 170, 164, 166 |
| In gaps too small to list, MB | 39, 54, 62, 68, 70 | 28, 34, 37, 38, 40 | 24, 27, 26, 26, 27 |
| The rest of the 1,024 MB | 19, 20, 20, 19, 20 | 12, 12, 13, 14, 13 | 10, 10, 12, 14, 12 |

- **The count accounts for the room.** What is left over is 10 to
  20 MB at every size and does not grow with the rounds: the
  directories, the trees and the headers.
- **A full disk of single deaths keeps 0.2, 7 and 16 % of itself in
  small free blocks that took nothing**: 2, 75 and 166 MB after five
  rounds. Each such block has 4,152 bytes or more and less than a
  large one, which is 8,288, 16,480 and 57,440 bytes at the three
  sizes. The disk is full when the large ones are used, because room
  is promised in those alone.
- With the gaps too small to list, that is 72, 115 and 193 MB that
  lie between live blocks: 7, 11 and 19 % of the disk. At 4,096
  bytes nearly all of it is in gaps too small to list; at the two
  larger sizes most of it is in blocks that are listed.
- The files held agree with the first trial to within 5 MB: 909, 871
  and 783 MB against 907, 869 and 778.
- No fault: every removal went through, the removal of everything
  went through, and the server ended as it should.

**On the mount.** Run `20261214-191521`: `PHASES=thin`, a disk of
2 GB, a tree of 222 MB in 10,740 files, five rounds at each leaf
size, in 34, 30 and 26 minutes. The full disk of each round:

| Leaf, bytes | 4,096 | 16,384 | 57,344 |
|---|---|---|---|
| Files, MB | 1,965, 1,947, 1,937, 1,935, 1,929 | 1,920, 1,878, 1,865, 1,853, 1,850 | 1,829, 1,735, 1,732, 1,728, 1,700 |
| In large free blocks, MB | 16, 17, 20, 18, 20 | 17, 21, 21, 23, 20 | 22, 26, 26, 26, 31 |
| In small free blocks, MB | 0, 1, 2, 1, 2 | 71, 104, 114, 123, 128 | 164, 254, 257, 260, 282 |
| In gaps too small to list, MB | 41, 57, 64, 67, 70 | 25, 31, 33, 34, 35 | 21, 23, 22, 23, 23 |
| The rest of the 2,048 MB | 26, 26, 25, 27, 27 | 15, 14, 15, 15, 15 | 12, 10, 11, 11, 12 |

- **The count accounts for the room on the mount as well.** The
  rest is 10 to 27 MB and does not grow. The 143 and 294 MB that
  nothing counted in the run before lay in small free blocks.
- **After five rounds the small free blocks that took nothing hold
  2, 128 and 282 MB: 0.1, 6 and 14 % of the disk.** The trial had
  0.2, 7 and 16 %.
- **What the full disk loses in files, it gains in small free
  blocks.** At the default leaf the files fall by 42, 13, 12 and
  3 MB from round to round and the small free blocks grow by 33,
  10, 9 and 5; at 57,344 bytes the files fall by 94, 3, 4 and 28
  and the small free blocks grow by 90, 3, 3 and 22.
- The gaps too small to list hold 70, 35 and 23 MB: 3, 2 and 1 % of
  the disk. The trial, whose files are half as long, had about
  twice those shares. With the gaps, 72, 163 and 305 MB lie between
  live blocks: 4, 8 and 15 % of the disk.
- No fault and no hang: every removal went through, and as many
  requests were answered as begun.

**Limits.**

- One run on the mount and one trial, each with one tree; disks of
  2 GB and 1 GB.
- The number is of the store's knowledge, not of the disk: it is low
  after a mount, and it leaves out what the allocator let go of. On
  these full disks a pass had just swept, and the rest that the
  tables show is small.
- It does not say why a small free block took nothing; the part
  that follows does.

### Why the small free blocks take nothing

Committed in b857d59. Found with the store of 5c50cc2; nothing is
changed. Only the note changes.

**The question.** A full disk of single deaths keeps 6 % of itself
in small free blocks at the default leaf and 14 % at 57,344 bytes.
The allocator takes the list of a segment only for a large free
block on it (`more`), so one guess was that those blocks lay in
segments that it never took. Whether evacuation alone can regain
the room depends on why they took nothing.

**The measurement.** The `thin` sequence through ninep's client:
1 GB, a tree of 108 MB, five rounds, at each leaf size, twice. A
copy of the store, outside the tree, recorded for each filling the
small free blocks that the allocator took with a segment's list,
those that it let go of with the number of its searches (`fit`)
while it held them, and the end of each free block that the chain
left. When a pass wrote a list, it sorted the small free blocks on
it by those records; the full disk was then read off the lists that
the allocator had not taken since. The classes add up to
`Space.Small` to the byte in every round. The second run also
recorded where the chain had stopped in a free block that it left,
and what each search asked for and got. The full disk of the fifth
round, second run:

| Leaf, bytes | 4,096 | 16,384 | 57,344 |
|---|---|---|---|
| In small free blocks, MB | 2.9 | 78.6 | 161.4 |
| Ends of free blocks that the chain left, MB | 0.0 | 47.8 | 62.0 |
| Their number, and their mean size | 3 | 5,626, 8.7 KB | 4,106, 15.5 KB |
| Of them in segments whose lists have no large free block, MB | 0.0 | 43.4 | 53.8 |
| Held by the allocator in the filling and let go of unused, MB | 0.0 | 20.7 | 51.3 |
| Their number, and the searches that passed each over | 0 | 2,993, 2,217 | 4,425, 1,511 |
| Not held in the filling, on a list with a large free block, MB | 2.9 | 8.2 | 44.0 |
| Not held in the filling, on a list with none, MB | 0.0 | 0.0 | 0.2 |
| Held when the disk was full, MB | 0.0 | 1.9 | 3.9 |
| Searches of the filling that gave a small free block, a large one, none | 6,033, 13,295, 0 | 6,195, 8,371, 116 | 6,601, 2,577, 103 |
| Searches for a block of the largest size | 5 | 7,327 | 1,973 |

- **The guess was wrong.** Next to nothing lies in segments that
  the allocator could not take: every small free block that was not
  held in the filling is on a list with a large free block, in a
  segment that the allocator had not come to when the disk was
  full. That is a tenth of the small free blocks at the default
  leaf and a quarter at 57,344 bytes, where the full disk still has
  35 MB in large free blocks that promise next to no room, each
  being little more than the smallest.
- **Most at the default leaf, three fifths, is what the chain
  leaves.** When the next block does not fit the rest of a free
  block the chain goes elsewhere, and the allocator does not keep
  the rest: it is lost until a pass lists it again. In a filling
  8,371 searches end in a large free block, and the chain leaves
  5,626 such ends of 4,152 bytes or more, of 8.7 KB in the mean;
  the ends below that are among the gaps too small to list. Over
  99 % of their bytes are what the chain itself left, not blocks
  beside it that died. Nine tenths of them are then in segments
  with no large free block, which the allocator does not take
  again.
- **A quarter at the default leaf, a third at 57,344, was held and
  passed over.** Each such block was in the allocator's hands
  through 1,500 to 2,200 searches, and none took it.
- **A small free block is offered a block only when the chain must
  move,** and half of those moments at the default leaf come from a
  block of the largest size, which no small free block holds. A
  filling makes 6,195 searches that end in a small free block, and
  some 9,600 small free blocks are left over when the disk is full.
- **At 4,096 bytes the question does not arise.** The smallest free
  block that is listed is the fragment of a block of 4,096 bytes:
  every small free block holds a whole leaf, and the fillings leave
  3 MB in them.
- The shares hold from round to round. At the default leaf the ends
  are 56 to 62 % of the small free blocks in every round and the
  blocks passed over 25 to 33 %; at 57,344 bytes the ends rise from
  30 to 38 % and the blocks passed over fall from 47 to 32 %.
- The first run agrees: at the fifth round 49.6, 19.7 and 5.4 MB in
  the three classes at the default leaf, and 64.3, 48.2 and 46.3 at
  57,344.

**What follows for step 6.** The blocks are not out of the
allocator's reach by where they lie. At the default leaf three
fifths are ends that it drops by rule, and a quarter are blocks that
it held and that the block in hand did not fit. That suggests that
part of this room is the allocator's to use without moving data.
How much, only a change would show: an end that is kept joins the
blocks that are passed over. The decision is the author's; nothing
is proposed here.

**Limits.**

- Two runs of a trial on 1 GB with one tree, through ninep's
  client. Not measured on the mount.
- A block is told by its bounds. One whose neighbour died since the
  allocator held it counts as not held; the classes of held and
  left blocks are so many at the least.
- The searches are counted, not what each passed over: whether the
  blocks passed over are the smallest is not measured.
- The instrumented store is not in the tree.

### The ends that the chain leaves, as built

Committed in 52e964e. The disk format is unchanged, and so is the
room that is promised.

**Why.** At the default leaf, three fifths of the bytes in the small
free blocks of a full disk of single deaths were the ends of free
blocks that the chain had left for another ("Why the small free
blocks take nothing", above). The allocator dropped such an end
until a pass listed it again, and then it lay, nine times in ten,
on a list with no large free block, which the allocator does not
take.

**What is built.**

- **The allocator keeps the end** (`keep`, in `segment.go`). When
  the chain leaves the free block that it ends in, what is left of
  that block goes among the free blocks that the allocator holds,
  with those of its segment, if it is at least the floor: 4,152
  bytes in a store of the default configuration. Less than that is
  lost as before. The two places that lead the chain away call it:
  `CommitFragment`, which names another free block for the block to
  come, keeps what follows its fragment; `AllocFragment`, which
  writes an empty fragment to lead the chain on, keeps what follows
  that fragment's header.
- **An end is a small free block.** No block is turned away from
  what is left of a free block while that is as large as a large
  one. So an end is counted in `Space.Small` and not in `Free`, the
  store promises no room for it, and `fit` takes it as it takes any
  small free block that it holds: the nearest that holds the block.
- **It is held in memory only,** as every free block held is.
  `Close` puts it on its segment's list. After a crash it is on no
  list until a pass sweeps its segment; the list was emptied, and
  that made durable, when the allocator took the segment. When a
  pass begins, the allocator lets go of it with the other small
  free blocks of segments where it holds no large one, and the pass
  lists it.
- **The allocator holds no more blocks for it.** Each end kept
  follows a block taken, the one that the chain goes to.

**The trial.** The `thin` sequence through ninep's client: 1 GB, a
tree of 108 MB, five rounds, at each leaf size. Megabytes in files
on the full disk; three runs without the change (those of "The small
free blocks of a full disk" and "Why the small free blocks take
nothing") and three with it, the last with the server of the tree:

| Leaf, bytes | Round | Without the change | Ends kept |
|---|---|---|---|
| 4,096 | 5 | 909, 910, 910 | 909, 909, 909 |
| 16,384 | 1 | 910, 912, 912 | 917, 917, 917 |
| | 2 | 881, 885, 883 | 893, 889, 890 |
| | 3 | 875, 875, 873 | 890, 884, 884 |
| | 4 | 871, 871, 872 | 881, 883, 884 |
| | 5 | 871, 870, 867 | 884, 882, 880 |
| 57,344 | 1 | 837, 841, 837 | 839, 856, 851 |
| | 2 | 802, 806, 790 | 818, 813, 814 |
| | 3 | 783, 792, 787 | 800, 798, 808 |
| | 4 | 787, 787, 789 | 804, 808, 795 |
| | 5 | 783, 789, 788 | 805, 800, 797 |

- **The full disk of the fifth round holds 9 to 17 MB more in files
  at the default leaf, and 8 to 22 MB more at 57,344 bytes:** 13 and
  14 MB in the mean, 1.3 and 1.4 % of the disk. At 4,096 bytes it
  holds what it held: there the chain leaves no end of the floor's
  size.
- **The small free blocks hold that much less:** 58 to 62 MB where
  they held 75 to 79 at the default leaf, 140 to 145 where they
  held 159 to 166 at 57,344 bytes.
- **A filling takes as long.** At the default leaf the fifth takes
  72 to 74 s, against 69 to 73; at 57,344 bytes 47 to 54 s, against
  48 to 51; at 4,096 bytes 100 to 113 s, against 97 to 115.
- **A file lies in as many pieces:** in the fifth round 1.95 to
  1.99 extents a file at the default leaf, against 1.93 to 2.05,
  and 2.15 to 2.28 at 57,344 bytes, against 2.11 to 2.22.

**What becomes of the ends.** The first two runs with the change
were of the copy of the store that classes the small free blocks
("Why the small free blocks take nothing"), with the change in it.
In the filling of the fifth round, in the two runs:

| Leaf, bytes | 16,384 | 57,344 |
|---|---|---|
| Ends kept, and their megabytes | 5,993 and 5,974; 49.7 and 49.6 | 4,868 and 4,460; 71.3 and 64.3 |
| Taken for a later block, and their megabytes | 2,453 and 2,396; 21.8 and 21.1 | 1,795 and 1,705; 34.5 and 30.5 |
| Let go of unused and on a list when the disk was full, and their megabytes | 3,465 and 3,495; 27.3 and 27.9 | 2,970 and 2,600; 35.3 and 32.1 |
| Searches that passed each of those over | 2,698 and 3,158 | 1,761 and 1,813 |
| Of their megabytes, on lists with no large free block | 25.9 and 24.7 | 31.6 and 29.9 |

Two ends in five take a later block. The others are in the
allocator's hands through some 1,800 to 3,200 searches, none of
which they fit, until a pass begins and it lets go of them; a
filling of the trial makes five or six passes. They are then where
the dropped ends were: on lists with no large free block. The gain
is a quarter to a third of the 48 MB that the ends held at the
default leaf.

**On the mount.** Run `20261215-175546`: `PHASES=thin` with the
server of the working tree, a disk of 2 GB, a tree of 222 MB in
10,740 files, five rounds at each leaf size, in 33, 30 and 27
minutes. Megabytes in files on the full disk, beside the two runs
of each size without the change: that of the table in "The thin
phase, as built", and `20261214-191521`.

| Leaf, bytes | Round | Without the change | Ends kept |
|---|---|---|---|
| 4,096 | 5 | 1,930, 1,929 | 1,929 |
| 16,384 | 1 | 1,921, 1,920 | 1,923 |
| | 2 | 1,881, 1,878 | 1,887 |
| | 3 | 1,862, 1,865 | 1,874 |
| | 4 | 1,852, 1,853 | 1,866 |
| | 5 | 1,848, 1,850 | 1,860 |
| 57,344 | 1 | 1,837, 1,829 | 1,833 |
| | 2 | 1,731, 1,735 | 1,752 |
| | 3 | 1,733, 1,732 | 1,742 |
| | 4 | 1,718, 1,728 | 1,733 |
| | 5 | 1,699, 1,700 | 1,718 |

- **The full disk of the fifth round holds 10 to 12 MB more in
  files at the default leaf, and 18 to 19 MB more at 57,344 bytes:
  0.5 and 0.9 % of the disk.** The two runs without the change end
  within 2 MB of each other. From the second round on, the disk
  holds more in every round: 6 to 14 MB at the default leaf, 5 to
  21 MB at 57,344 bytes. At 4,096 bytes it holds what it held, in
  every round, as in the trial.
- **In megabytes that is the trial's gain; as a share of the disk
  it is less:** the trial gained 13 and 14 MB on half the disk,
  1.3 and 1.4 %.
- **The small free blocks hold 15 and 16 MB less:** 113 MB where
  they held 128 at the default leaf, 266 where they held 282 at
  57,344 bytes; 5.5 and 13 % of the disk. The fifth filling wrote
  33 MB into small free blocks at the default leaf, where it wrote
  23 and 24, and 74 MB at 57,344 bytes, where it wrote 65 and 68.
- The gaps too small to list hold 2 to 3 MB more: 37 MB against 34
  and 35, and 26 MB against 23 and 24. An end that takes a block
  leaves less than the floor behind it.
- **A filling is as fast:** 8.0 to 10.1 MB/s at the default leaf,
  against 7.6 to 10.2 in the two runs before; 9.5 to 11.4 at
  57,344 bytes, against 9.0 to 12.4; 6.0 to 7.1 at 4,096 bytes,
  against 5.7 to 7.7. It makes as many passes: 8 to 13 at the two
  larger sizes.
- The writes of the five fillings at the default leaf waited 20 s
  in all, against 15 and 16 s. At 57,344 bytes they waited 15 s,
  against 14 and 18; at 4,096 bytes 36 s, against 38 and 43. One
  run does not tell whether the 20 s is the change.
- **A file lies in as many pieces.** A long file of the fifth
  round's first copy has 1.87 extents at the default leaf, where it
  had 1.82 and 1.61; 2.11 at 57,344 bytes, where it had 2.22 and
  2.60; 1.63 at 4,096 bytes, where it had 1.52 and 1.58.
- **The first filling of an empty disk goes back to the ends of
  segments.** In `copies`, 67 fragments at the default leaf and
  127 at 57,344 bytes, 0.5 and 2.0 MB of 2,017, went into what the
  chain had left at the end of a segment; before, none did. At
  4,096 bytes none does.
- No fault and no hang: every removal went through, as many
  requests were answered as begun, and the script ended as it
  should.

**Tests.**

- `TestFitKeepsEnd` (`fit_test.go`): the chain leaves a small free
  block whose end holds the block after the next; the end is
  counted as a small free block, the later block goes there and not
  to a large free block, the room that is promised does not change,
  `Close` lists the end that is still held, and a mount follows the
  chain. `TestFitNearest` checks the end that the chain leaves
  behind an empty fragment.
- `TestCrashKeptEnd` (`crash_test.go`): the chain goes into an end
  that was kept, from there into another, and on to a large free
  block; the test crashes it at each of the 9 writes, 82 states.
  The allocator that opens the disk finds the end of the chain no
  earlier than the last fragment that was durable, where the
  fragment before it named; no list has a free block that a
  fragment was written into; and the chain goes on.
- The three fail with the allocator of b857d59.
- Three tests assumed what no longer holds, and are changed.
  `TestCollect` and `TestCloseStopsPass` compared all the free
  bytes before a pass and after it. A pass that begins lets go of
  ends, and one that ends lists them as parts of large free blocks
  where their neighbours died; the tests now compare the bytes in
  large free blocks, which is what `Gained` counts, and still check
  that no free block covers a live one. `TestMarkLimit` had a
  segment of few live blocks that the mark met last, whose list a
  limit of 64 bytes kept. With blocks in the ends no segment is
  such, and the test now lets that limit drop every list;
  `TestMarkDrop` has the case of a list kept at the limit.
- `TestCrash` and `TestCrashFitted` pass; the second leads the
  chain into two to four kept ends in a run. That is not asserted:
  under load the workload varies with the timing of the pass in the
  background, and in 5 of 72 runs no fragment went into one.
- `go test ./...` passed 30 times in a row, the tests of the store
  72 times with six running at once, and `go test -race .` passes.

**Limits.**

- One run on the mount with the change, beside two without it, and
  three trials of each on 1 GB; one tree in each.
- Why the mount gains a smaller share of the disk than the trial
  is not found. A filling on the mount makes 8 to 13 passes, where
  one of the trial makes five or six, and each pass lets go of the
  ends; what became of the ends is counted in the trial only.
- More than half of the ends still take nothing. For those the
  finding stands: a small free block is offered a block only when
  the chain must move, and is taken only from a list with a large
  free block.
- `fit` looks through the blocks held one by one, and holds more of
  them for longer. The trial's fillings take no longer; a disk with
  many more small free blocks is not measured.
- A pass that is stopped, which only `Close` does, leaves the ends
  that the allocator let go of at its start on no list until the
  next pass. The same was true of every small free block held.

### Fifteen rounds of the thin phase

In bcee80f: the change to `run.sh`. The change to `FormatDisk`, for a fault found on the way, is in
82163ca. The disk format is unchanged.

**Why.** Five rounds of `thin` do not show where a disk of single
deaths settles, and the decision on evacuation wants to know. At
the default leaf the files on the full disk fell by 36, 13, 8 and
6 MB from round to round in the last run of five.

**The run.** `20261216-090202`: `PHASES=thin LEAVES=16384
CYCLES=15`, the store of 52e964e, a disk of 2 GB, the tree of
222 MB in 10,740 files; 94 minutes. Megabytes in files on the full
disk, by round:

| Rounds | Files, MB |
|---|---|
| 1 to 5 | 1,926, 1,888, 1,878, 1,864, 1,858 |
| 6 to 10 | 1,849, 1,850, 1,847, 1,840, 1,843 |
| 11 to 15 | 1,845, 1,836, 1,831, 1,833, 1,829 |

The full disk of three of the rounds:

| Round | 5 | 10 | 15 |
|---|---|---|---|
| Files, MB | 1,858 | 1,843 | 1,829 |
| In large free blocks, MB | 22 | 26 | 23 |
| In small free blocks, MB | 118 | 123 | 131 |
| In gaps too small to list, MB | 35 | 39 | 46 |
| The rest of the 2,048 MB | 15.0 | 16.3 | 18.5 |
| Live blocks | 234,241 | 240,975 | 254,847 |

- **The disk does not settle in fifteen rounds.** After the fifth
  it loses 15 MB in five rounds and 14 MB in the next five: 3 MB a
  round, 0.14 % of the disk, with rounds that gain 1 to 3 MB among
  them. It holds 89.3 % of its size in files after the fifteenth,
  where it held 90.7 % after the fifth.
- **What it loses lies in three places.** Of the 29 MB lost after
  the fifth round, 13 are in small free blocks, 11 in gaps too
  small to list, and 3.5 in the rest: what is neither in files nor
  free.
- **The first five rounds repeat:** 1,858 MB after the fifth, where
  the run before had 1,860.
- **A filling does not slow further.** 7.0 to 8.4 MB/s in rounds 6
  to 15, where the first five made 7.9 to 9.1.
- **A file does not go on breaking up.** A long file of a round's
  first copy has 1.63 extents in the fifth round, 1.70 to 2.28 in
  the ten after it, and 1.84 in the fifteenth, with no trend after
  the eighth.
- Round 13 made 56 passes of the collector and its writes waited
  12 s, where the other rounds made 8 to 28 passes and waited 2 to
  9 s ("The passes of a full disk that takes small changes").
- No fault and no hang: every removal went through, and the 92.6
  million requests that were begun were answered.

**A flaw of the phase, which this run shows.** A round removes
files only (`find -type f`, in `run.sh`); the directories of every
copy stay, emptied or not. A copy has 1,224 directories. `copies`
and the fifteen rounds wrote 82 trees, 16 of them in part, so the
disk of the fifteenth round carries 80,000 to 100,000 directories
beside some 89,000 files, and each round adds 4,000 to 6,000 that
never die. The live blocks rise by 11 % from the first round to
the fifteenth while the files fall by 5 %, and the rest rises from
13.8 to 18.5 MB.

So the phase cannot settle as it is written, and what this run
measures is two things at once: single deaths, and small blocks
that accumulate without end among them. Of the 29 MB, the 3.5 MB
by which the rest grew is probably the directories' own; that is
inferred from the count of live blocks, not measured. How much of
the 24 MB in small free blocks and in gaps they cause, by lying
between files that die, is not measured either. The runs of five
rounds have the same flaw to a smaller degree: 35 trees of
directories by the fifth round, beside the files of some eight.

**What is changed.** A round of `thin` now removes, after its
files, the directories that this leaves empty, and those that hold
nothing but such (`discard_files`, in `run.sh`). A directory goes
when its last file has gone.

**The trial.** The sequence through ninep's client, without a
mount: 1 GB, a tree of 108 MB, the default leaf, the store of
52e964e, fifteen rounds; once as the phase was and once with the
removal. Megabytes in files on the full disk, and the directories
on it:

| Rounds | Directories left | Directories removed |
|---|---|---|
| 1 to 5 | 917, 891, 884, 883, 886 | 917, 889, 882, 883, 883 |
| 6 to 10 | 881, 873, 876, 871, 868 | 880, 875, 878, 880, 877 |
| 11 to 15 | 868, 870, 870, 860, 861 | 876, 881, 880, 884, 884 |
| Directories, rounds 1, 5, 10, 15 | 16,249, 36,830, 61,750, 86,596 | 13,977, 19,072, 19,604, 19,499 |
| Live blocks, the same rounds | 161,352, 172,688, 181,698, 193,120 | 161,112, 168,091, 167,663, 166,446 |
| In small free blocks, MB, the same rounds | 43, 56, 65, 64 | 43, 59, 62, 56 |
| In gaps too small to list, MB, the same rounds | 29, 42, 47, 52 | 30, 41, 44, 45 |
| The rest of the 1,024 MB, the same rounds | 12.1, 14.0, 15.4, 17.7 | 12.1, 13.0, 13.1, 12.3 |

- **With the directories removed the disk settles.** From the
  third round to the fifteenth it holds 875 to 884 MB in files,
  85 to 86 % of its size, and 884 at the end. The directories stand
  at 19,100 to 19,600 from the fifth round, the live blocks do not
  grow, and the gaps too small to list stand at 43 to 45 MB from
  the sixth.
- **As the phase was, it loses 25 MB in the ten rounds after the
  fifth,** 0.24 % of the disk a round, where the mount lost 0.14 %;
  by the fifteenth round the disk has as many directories as
  files, 86,596 and 85,747. The gaps too small to list grow by 10 MB in
  those rounds and the rest by 3.7.
- **So in the trial the loss after the fifth round is the
  directories' doing:** files alone, dying singly, cost the disk
  nothing more after three rounds. Whether the mount agrees, the
  run of the changed phase will show.
- A filling keeps its pace with the directories removed, 5.7 to
  6.3 MB/s from the third round on; with them left it falls to
  4.8 in the fifteenth.
- A long file of a round's first copy lies in 1.9 to 2.2 pieces
  from the fourth round on, in both: 2.03 in the fourth and 2.18 in
  the fifteenth with the directories removed.
- No fault in either: every removal went through, the servers
  ended as they should, and as many requests were answered as
  begun.

**On the mount, the changed phase.** Run `20261216-125316`: as the
run above, with the removal of the directories; 88 minutes.
Megabytes on the full disk, beside the run of the phase as it was:

| Rounds | Files, as it was | Files, directories removed |
|---|---|---|
| 1 to 5 | 1,926, 1,888, 1,878, 1,864, 1,858 | 1,923, 1,889, 1,877, 1,862, 1,856 |
| 6 to 10 | 1,849, 1,850, 1,847, 1,840, 1,843 | 1,855, 1,851, 1,850, 1,849, 1,852 |
| 11 to 15 | 1,845, 1,836, 1,831, 1,833, 1,829 | 1,850, 1,848, 1,851, 1,849, 1,850 |

| Round, directories removed | 5 | 10 | 15 |
|---|---|---|---|
| Files, MB | 1,856 | 1,852 | 1,850 |
| In large free blocks, MB | 22 | 20 | 22 |
| In small free blocks, MB | 121 | 125 | 123 |
| In gaps too small to list, MB | 35 | 37 | 39 |
| The rest of the 2,048 MB | 13.6 | 14.3 | 14.1 |
| Live blocks | 229,210 | 230,593 | 229,682 |

- **The disk settles on the mount as well.** From the seventh
  round to the fifteenth it holds 1,848 to 1,852 MB in files,
  90.3 % of its size; it loses 5 MB after the fifth round, where
  the phase as it was lost 29. The live blocks and the rest do not
  grow.
- **A full disk of single deaths, at the default leaf, holds 90 %
  of its size in files, 6 % in small free blocks that take nothing
  and 2 % in gaps too small to list.** The small free blocks stand
  at 120 to 127 MB from the fifth round. The gaps too small to list
  rise from 35 to 39 MB in the ten rounds after it: 0.3 MB a round.
- **The runs of five rounds stand.** In its first five rounds the
  changed phase is within 3 MB of the phase as it was.
- A filling makes 6.8 to 8.9 MB/s in rounds 6 to 15, with no trend.
  A long file of a round's first copy lies in 1.7 to 2.1 pieces in
  those rounds, 1.77 in the fifteenth, with no trend.
- Rounds 4, 7, 9 and 14 made 59, 21, 28 and 35 passes of the
  collector, where the others make 8 to 11; in the fourth the
  writes waited 11 s.
- No fault and no hang: every removal went through, of files and
  of directories, and the 85.7 million requests that were begun
  were answered.

**A fault of the original code, found on the way.** `FormatDisk`
gave a disk whose size is not a whole number of segments one
segment more than lay in it: the last ran past the end of the disk.
The store counted room that the disk did not have; a read there
failed, and on a file the server then refused everything. A first
try of the trial on 300 MB met it. `FormatDisk` now makes the
segments that lie whole in the disk, leaves the remainder unused,
and refuses a disk smaller than one segment.
`TestFormatPartSegment` (`chain_test.go`) fails without the change.
The runs and trials of this note were all on disks of whole
segments.

**Limits.**

- One run of each kind on the mount and one trial of each on
  1 GB; one tree in each; the default leaf alone.
- The directories on the mount are not counted; that they went is
  read from the live blocks and the rest, which do not grow.
- The trial keeps the top directory of each copy, emptied or not:
  at most 82 directories.
- The runs of five rounds before this were of the phase as it was,
  at all three leaf sizes. That they stand is measured at the
  default leaf alone.
- Whether the disk settles at 57,344 bytes, where five rounds did
  not show it, is not measured.

### The leaf before a write, as built, and the trial of the cut

In 58dd6b1: the change to `Write`
(`btree.go`) and its tests (`leafend_test.go`). The disk format is
unchanged. The cut is tried in a scratch copy and is not built.

**Why.** A small change made durable is the largest cost that the
runs record: SQLite with a sync at each commit has a write
amplification of 3.21 at the default leaf (section 8, "Leaf
rewriting"). The `sqlite` phase of the whole run
(`20261211-200958`), taken apart: for each sync SQLite wrote
18.4 KB and the store wrote 59.1 KB, of which 54.4 KB were leaves
of plain data, 4.1 KB index nodes and 0.5 KB leaves of entries.
Nearly all of the cost is leaves written again whole.

**The fault.** `find` puts an offset at which a leaf ends in that
leaf, at its end, so that an append finds the last leaf and joins
it. `Write` took the whole of the leaf for the part of the first
block that the write leaves, and wrote it again: joined to the new
data and cut off from it unchanged, if the leaf was full; as a
block of its own, if a hole or data of another type followed it.
The code is of 2011. So:

- An overwrite that began where a full leaf ended wrote that leaf
  again. In a file of 16,384-byte leaves, 4 KB written at a leaf
  boundary cost 32,800 bytes of leaves where 16,400 would do. At
  leaves of 4,096 bytes every page written in its place cost two
  leaves.
- An append to a file whose last leaf was full and committed wrote
  that leaf again.
- A write past the end of a file, and a hole put after its last
  leaf, wrote the last leaf again, whatever its size.

**What is changed.** The leaf that ends where the write begins
stays as it is if the write joins nothing to it: if it is full, or
if a hole or data of another type follows it. Its entry stays in
the node above, which copies it with the entries before it, as it
copies the entries of the leaves that the write does not touch; an
uncommitted ID in it is kept resolvable by the same means. The new
blocks follow the leaf, and the neighbour before it is not joined.
Two cases are as they were. A short leaf with data of its own type
after it is joined to the data. A leaf that is the root of its
file has no node above it and is copied: a file of one full leaf,
once, when it grows.

**Tests.**

- `TestLeafBeforeWriteStays` counts the bytes of plain data blocks
  that five such writes make the store write, and reads the file
  back, the old version too, and again from the disk. Without the
  change it fails: 1,056 bytes for 528 in the two overwrites, 648
  for 120 in the append, 192 for 72 past the end, 120 for none
  before the entries.
- `TestWritesAtLeafEnds` makes 2,000 writes, holes, removals and
  truncations that begin where a leaf or a hole ends, and compares
  the file with a model after each, committed or not, and at the
  end from the disk. It passes with and without the change.
- Eight mutations of the change, each run against the whole suite:
  seven fail a test. The eighth removes the rule that new blocks
  after a leaf that stays are not the start of the file. No write
  reaches that rule today (Limits).

**The trial.** `strace` recorded the calls of `workloads/sqlite.py`
on a plain directory: 4,003 creations, 144,102 writes, 16,008
syncs and 4,002 removals, 294,335,568 bytes written, which are the
counts and the bytes of the phase on the mount. With `cache=none`
the kernel sends each write as the program makes it, so the same
sequence, sent through ninep's client to a navafs on a file of
4 GB, is what the mount sent. The bytes written were pseudo-random;
the client kept a copy of each file and compared the database with
it at the end. The store was a scratch copy of bcee80f with the
change, and with the cut described below, each chosen when the
server started.

Against the unchanged store the replay wrote 942.9 MB where the
mount wrote 945.6, and left the database in the same 1,618 leaves
and 1,391 extents. Per sync, in KB, with the write amplification
and how the database of 26.5 MB lies:

| Leaf, store | Written | WA | Plain data | Index | Leaves | Extents | Of them back |
|---|---|---|---|---|---|---|---|
| 16,384, the mount | 59.1 | 3.21 | 54.4 | 4.1 | 1,618 | 1,391 | 631 |
| 16,384, as it was | 58.9 | 3.20 | 54.4 | 4.1 | 1,618 | 1,391 | 631 |
| 16,384, the leaf stays | 50.2 | 2.73 | 45.7 | 4.1 | 1,618 | 1,545 | 697 |
| 16,384, the leaf stays, and the cut | 29.9 | 1.63 | 24.5 | 5.0 | 4,269 | 2,445 | 1,151 |
| 4,096, the mount | 36.0 | 1.96 | 26.6 | 8.9 | 6,470 | 3,375 | 1,278 |
| 4,096, as it was | 35.8 | 1.95 | 26.6 | 8.9 | 6,470 | 3,374 | 1,278 |
| 4,096, the leaf stays | 28.7 | 1.56 | 19.5 | 8.9 | 6,470 | 4,021 | 1,468 |

- **The fault cost 15 % of what the store wrote at the default
  leaf and 20 % at 4,096 bytes.** With the leaf that stays the
  database has the leaves it had. It lies in more extents: the
  leaf that stays lies where it lay, and the leaf written after it
  lies elsewhere, where before the two were written together.
- At 4,096 bytes the plain data written, 19.5 KB a sync, is then
  close to the 18.4 KB that SQLite wrote; the index is 31 % of
  what is written.
- In all five replays the database read back was what was
  written, and the server ended without a fault. The suite passes
  in the scratch copy under each variant.
- The store of 58dd6b1, replayed at both leaf sizes, writes what
  the scratch copy with the leaf that stays wrote, 803.7 and
  459.7 MB, and leaves the database in the same leaves and
  extents.

**On the mount.** The `sqlite` phase alone, with the store of
58dd6b1, on a new disk of 2 GB at each of the three leaf sizes
(`20261217-055852`); the whole run that it is compared with had a
disk of 8 GB and the other phases before this one. Per sync, in
KB:

| Leaf | Written | WA | Plain data | Index | Leaves | Extents | Of them back |
|---|---|---|---|---|---|---|---|
| 4,096, as it was | 36.0 | 1.96 | 26.6 | 8.9 | 6,470 | 3,375 | 1,278 |
| 4,096, the leaf stays | 28.7 | 1.56 | 19.5 | 8.9 | 6,470 | 4,021 | 1,468 |
| 16,384, as it was | 59.1 | 3.21 | 54.4 | 4.1 | 1,618 | 1,391 | 631 |
| 16,384, the leaf stays | 50.2 | 2.73 | 45.7 | 4.1 | 1,618 | 1,545 | 697 |
| 57,344, as it was | 129.9 | 7.06 | 128.0 | 1.4 | 463 | 440 | 216 |
| 57,344, the leaf stays | 125.9 | 6.85 | 124.2 | 1.4 | 463 | 457 | 225 |

- The mount gives what the replay gave. At 16,384 and 4,096 bytes
  it wrote 803.7 and 459.7 MB, within 600 bytes of the replay,
  and left the database in the replay's leaves and extents.
- At 57,344 bytes the fault cost 3 %. Where the leaves are full,
  one page in fourteen begins at the end of such a leaf; at 16,384
  bytes one in four does.
- At 57,344 bytes the store wrote 2,016 MB to a disk of 2,147 and
  made one pass, in the background: 7 ms, 1,976 MB gained, and no
  write waited. At the other two sizes it made none.
- The phase took 46, 49 and 45 s at 4,096, 16,384 and 57,344
  bytes.

**The cut, tried and not built.** The rule that was tried, for
leaves of plain data: a write that replaces bytes of the file, and
has 4,096 bytes or more, leaves what remains of a leaf that it
cuts as a leaf of its own, if that too has 4,096 bytes or more;
it joins no neighbour of 4,096 bytes or more; and a leaf of that
size that ends where it begins stays, full or not. Appends are as
they were. A database written in pages then comes to have leaves
of a page where it is overwritten: the first overwrite of a page
costs what it cost, since the rest of the leaf is written again in
its pieces, and each later one writes the page alone.

- The default leaf comes to 1.63, from 2.73. Of the 24.5 KB of
  plain data a sync, 18.4 are SQLite's. By the sizes in the trace,
  4.1 are the first leaf of the journal, written again whole for
  the twelve bytes that SQLite rewrites in its header after the
  journal's first sync. The 2 that are left are not taken apart:
  first cuts, and the pages that the database gains at its end,
  each of which is joined to the last leaf and cut from it later.
- The database lies in 4,269 leaves instead of 1,618, of 6.2 KB in
  the mean, and in 2,445 extents instead of 1,545. The index takes
  5.0 KB a sync instead of 4.1.
- Leaves of 4,096 bytes for every file, with the leaf that stays,
  come to 1.56, with the database in 6,470 leaves and the index at
  8.9 KB a sync. The cut gives nearly that to a file overwritten
  in pages and leaves the other files their leaves of 16,384
  bytes.

**Limits.**

- One workload, replayed once for each row and run once on the
  mount at each leaf size. The unchanged store and the store with
  the leaf that stays are each compared with the mount; the cut has
  no run there.
- The replays took 47 to 49 s whatever the store: the time is the
  requests', and says nothing of the store's speed.
- Of the cut, not measured: what the mark and the lists pay for
  the leaves it adds, and what a reader pays on a device. A file
  rewritten in place in writes of 4 KB, with no sync between them,
  would end in leaves of 4 KB under the rule as tried; a rule to
  build must say when leaves are joined again ("The cut, tried
  again", below, tries two such rules). The suite, at
  leaves of 512 bytes, hardly reaches the cut: the comparison of
  the database is its only check.
- `isEndOfFile` compares, at the levels above the leaves, the
  index of an entry with an offset in bytes, and the index is the
  smaller in any file but one of a few bytes. As the code reads,
  it therefore does not report the end at the leaves of a file
  that has index nodes: the rule that new blocks after a leaf that
  stays do not begin the file is not needed, which the eighth
  mutation confirms, and a file that shrinks keeps its index
  levels. It was left as it was here, and is corrected since ("The
  path's offsets and the end of a file, as built").
- A leaf that is the root is still copied when its file grows past
  it, and a short last leaf is still written again by an append
  that follows a sync: 2 KB records appended with a sync each
  write the last leaf again each time (section 6).

### The cut, tried again

A second trial in a scratch copy, of the store of 58dd6b1. Rule C
of it is built ("The cut, as built", below).

**Why.** The first trial left two things open: a rule for joining
leaves again, without which a file rewritten in place ends in
leaves of 4 KB, and figures from more than one workload.

**The rules.** All three are for leaves of plain data and for a
write that begins before the end of the file; 4,096 bytes is the
threshold of each.

- **A, the rule of the first trial.** A write of 4,096 bytes or
  more leaves what remains of a leaf that it cuts as a leaf of its
  own, if that has 4,096 bytes or more. It joins no neighbour of
  that size, and a leaf of that size that ends where it begins
  stays.
- **B, committed leaves only.** Rule A for a leaf that is
  committed. A leaf that is not is treated as the store treats it
  now.
- **C, pieces apart, whole leaves joined.** What remains of a cut
  leaf is a leaf of its own, as in A, whether the leaf is
  committed or not. A whole leaf that is not yet committed, and is
  short of the largest size, is joined to the data that follows
  it, as now. A committed leaf of 4,096 bytes or more is neither
  joined nor copied.

**The sequences.** Each was replayed through ninep's client
against a navafs on a file of 4 GB, as in the first trial, with
the store chosen when the server started. The client compared
each file with its own copy at the end.

- `delete`: the `sqlite` phase, as before: 294.3 MB in 144,102
  writes, 16,008 syncs.
- `wal`: the same program with a write-ahead log, traced on a
  plain directory: 198.7 MB in 85,541 writes, 4,118 syncs, 37
  truncations. The program was given `locking_mode=exclusive`, so
  that SQLite keeps the index of the log in its own memory; a
  mount with `cache=none` has no shared mapping for it.
- `rewrite`: made, not traced. A file of 64 MB is written and
  synced, then written again from its start in writes of 4 KB,
  twice, with one sync after each pass.
- `rewrite-sync`: the same with a sync after each write of 4 KB,
  16,384 to a pass, twice; then a third pass with no sync between
  the writes.

**The figures.** Write amplification at leaves of 16,384 bytes,
and the leaves that the database, or the file of 64 MB, lies in
at the end of the sequence or the pass:

| Sequence | 58dd6b1 | A | B | C |
|---|---|---|---|---|
| `delete` | 2.73; 1,618 | 1.63; 4,269 | 1.64; 3,455 | 1.64; 3,562 |
| `wal` | 1.63; 1,618 | 1.37; 4,264 | 1.52; 3,235 | 1.40; 3,376 |
| `rewrite`, each pass | 1.00; 4,096 | 1.01; 16,384 | 1.00; 4,096 | 1.00; 4,096 |
| `rewrite-sync`, first pass | 6.15; 4,096 | 4.71; 16,384 | 4.71; 16,384 | 4.71; 16,384 |
| `rewrite-sync`, second pass | 6.15; 4,096 | 3.24; 16,384 | 3.24; 16,384 | 3.24; 16,384 |
| `rewrite-sync`, third pass, no syncs | 1.00; 4,096 | 1.01; 16,384 | 1.00; 4,096 | 1.00; 4,096 |

- `delete` under the store of 58dd6b1 and under A gives the first
  trial's figures, 803.7 and 478.8 MB.
- **Rule A does the harm that was foreseen.** A file rewritten in
  place in writes of 4 KB ends in leaves of 4 KB, four times as
  many, though no write was made durable by itself, and nothing
  joins them again.
- **Rule B loses on the write-ahead log.** As the code reads: a
  checkpoint writes
  many pages to the database and syncs once. Under B the pieces
  that the first page leaves of a leaf are not committed, and the
  next page that falls in that leaf joins them again: the leaf is
  written whole at every checkpoint that changes two of its pages.
- **Rule C is within 0.03 of A on both SQLite sequences and keeps
  the rewritten file in full leaves.** Pages that are written
  together and lie together become one leaf, which costs nothing
  then; a later write to one of them cuts it again.
- A file that was cut into leaves of 4 KB by writes that were each
  made durable comes back to full leaves under B and C when it is
  rewritten without syncs: the third pass of `rewrite-sync`.
  Nothing else joins leaves again. A database keeps the leaves
  that its page writes gave it.
- Under C the database lies in 2.2 times the leaves and 1.5 times
  the extents of the store of 58dd6b1 after `delete` (3,562 and
  2,319 for 1,618 and 1,545), and in 2.1 and 1.5 times after `wal`
  (3,376 and 1,927 for 1,618 and 1,278).
- At leaves of 57,344 bytes C brings `delete` from 6.85 to 2.08
  and `wal` from 2.91 to 1.72, with the database in 2,900 and
  2,553 leaves for 463. At 4,096 bytes no leaf is large enough to
  cut; the store of 58dd6b1 gives 1.56 and 1.30 there.

**What is left when the leaves are cut.** In the second pass of
`rewrite-sync` the store writes 13.3 KB for each write of 4 KB:
4.1 KB of data, 8.75 KB of index and 0.4 KB of entries. The index
node that names the leaf has 8,192 bytes, and it is written whole
with the root at every sync. For a file of this size the index is
then two thirds of the cost of a small durable write. In `delete`
under C it is 79.4 MB of 481.5, a sixth.

**Limits.**

- Replays, one of each. `delete` is compared with the mount for
  the store of 58dd6b1; `wal` has no run on the mount, and the two
  `rewrite` sequences come from no program.
- Checks: each replay read its files back as written, and each
  server ended without a fault. The suite passes in the scratch
  copy under each rule, but at leaves of 512 bytes it does not
  reach the cut. A test in the scratch copy does: 4,000 writes,
  insertions, removals and holes on a file of 600 KB at the
  default leaf, compared with a model after each and after the
  disk is opened again. It passes under each rule.
- The trial tells a committed leaf by its block's ID, which it
  reads without the lock under which a commit changes it. A rule
  that is built must learn it in a way that is safe and adds no
  lock to a write. As built, the store reads the leaf's ID in the
  node above it.
- Not measured: the other phases of the whole run under any rule,
  which want the mount; what the added leaves cost the mark and
  the lists, which the figures of the long run at 4,096 bytes
  bound from above; a threshold other than 4,096 bytes; a database
  with pages of another size.

### The cut, as built

In 96da33b: rule C of the trial above,
in `Write` (`btree.go`), with `Config.Mincutsz` (`navawi.go`) and
its tests (`cut_test.go`, and a case in `crash_test.go`). The disk
format is unchanged: a disk written with the cut and one written
without it differ only in the sizes of their leaves.

**The rule.** It is for plain data, and for a write that replaces
bytes that the file has. A write at the end of the file replaces
none, and joins the last leaf as before. (No longer, if the leaf
is committed: "The append after a sync, as built".)

- A write of `Mincutsz` bytes or more leaves what remains of a
  leaf that it cuts as a leaf of its own, if that has `Mincutsz`
  bytes or more, whether the leaf is committed or not. A smaller
  piece is joined to the data, and a smaller write is joined to
  the pieces: the leaf is written again whole, as before.
- A whole leaf of `Mincutsz` bytes or more beside the data, before
  it or after it, is left alone if it is committed. The leaf that
  ends where the write begins then stays, with its entry in the
  node above, as a full leaf does.
- A whole leaf that is not committed is joined as before. Writes
  that follow one another with no commit between them fill their
  leaves, and nothing is written for it that would not be written
  anyway.

`Mincutsz` is 4,096 in the default configuration, the only size
tried. Zero is no cut. A size above the largest leaf cuts nothing.
navafs has no option for it.

**How a write tells a committed leaf.** By the ID that the node
above has for the leaf, which is even when the leaf is on the
disk; a commit writes the disk IDs into the nodes it commits. The
write reads it under the node's lock, as a path does when it
descends, and only when it replaces bytes and a whole leaf of
`Mincutsz` bytes or more, short of the largest size, lies beside
its data. A leaf that was committed while its node was not is taken
for one that is not committed, and is joined: more is written
then, and nothing is wrong.

**A fault of the original code, fixed with it.** `prev`, which
steps a path back by a leaf, did not set the count of entries when
it went into another index node. `next` uses the count. A write
that looks at the leaf before its data and then leaves it alone
goes back and forward. Before the cut it did so only when that
leaf was of another type; with the cut it does so whenever the
leaf is one that the cut leaves alone. If the node behind had
fewer entries than the node the path left, `next` then read past
the node's entries. `TestPathBackAndForward` fails without the
fix, and so does the crash test below.

**Tests.**

- `TestCut`: twenty cases at leaves of 512 bytes cut at 128,
  each with the bytes of leaves that it must write and the leaves
  that the file must have afterwards: a page in a leaf, and the
  same page again; a smaller write; pieces smaller than a page; a
  committed leaf, and a smaller one, before the data, before the
  leaf it cuts and after the data; leaves that are not committed;
  pages written together with and without a commit between them;
  an append; a leaf of entries; no cut when `Mincutsz` is zero;
  and an index node that stays whole above a leaf that is cut.
  The file is read back from the store and from the disk opened
  again.
- `TestCutRewrite`: a file written again from its start in pages
  keeps full leaves with no commit between the writes, comes to
  leaves of a page when each write is committed, writes the pages
  and no more on the next such pass, and has full leaves again
  after a pass with no commits.
- `TestCutRandom`: 3,000 overwrites, appends, insertions,
  removals and holes, compared with a model after each and after
  the disk is opened again; it wants 300 overwrites that left the
  file in more leaves.
- `TestCrashCut`: the crash test with the cut, 200 generations and
  988 crashes.
- Twenty-two ways of breaking the rule and the fix, each in a
  copy of the tree: each fails a test.
- The whole suite passes, and passes under the race detector.

**Replays of the store as built.** The four sequences of the
trial, against the binaries of 96da33b: the figures of rule
C, to the megabyte. At leaves of 16,384 bytes `delete` wrote
481.5 MB (1.64) and `wal` 278.3 (1.40); `rewrite` 1.00 in each
pass, with the file in 4,096 leaves; `rewrite-sync` 4.71, 3.24 and
1.00. At 57,344 bytes `delete` is at 2.08 and `wal` at 1.72. At
4,096 bytes they are at 1.56 and 1.30, as without the cut. Each
file was read back as written.

**On the mount.** The whole of `workloads/run.sh` with the store of
96da33b: the ten phases at each of the three leaf sizes, on a disk
of 2 GB, in 59, 47 and 44 minutes (`20261217-155636`). No phase
failed, no store stuck, and the server's logs hold only the line
of a new disk. The `sqlite` phase, per sync, in KB, beside the run
with the leaf that stays (`20261217-055852`):

| Leaf | Written | WA | Plain data | Index | Leaves | Extents | Of them back |
|---|---|---|---|---|---|---|---|
| 4,096, the leaf stays | 28.7 | 1.56 | 19.5 | 8.9 | 6,470 | 4,021 | 1,468 |
| 4,096, the cut | 28.9 | 1.57 | 19.5 | 8.9 | 6,470 | 4,023 | 1,468 |
| 16,384, the leaf stays | 50.2 | 2.73 | 45.7 | 4.1 | 1,618 | 1,545 | 697 |
| 16,384, the cut | 30.2 | 1.65 | 24.8 | 5.0 | 3,562 | 2,315 | 1,088 |
| 57,344, the leaf stays | 125.9 | 6.85 | 124.2 | 1.4 | 463 | 457 | 225 |
| 57,344, the cut | 38.3 | 2.09 | 34.5 | 3.3 | 2,900 | 1,813 | 888 |

- The mount gives what the replay gave. The phase wrote 462.4,
  484.2 and 613.8 MB at the three sizes, each 2.7 to 2.9 MB above
  the replay. The plain data is the replay's to 0.1 MB, and the
  database is in the replay's leaves, 3,562 and 2,900. Of the
  difference, 2.3 MB are leaves of entries and 0.4 index. The
  phase comes here after five others, on a disk that holds their
  files; the replay had a new disk, and so had the run with the
  leaf that stays. That accounts also for the 1.57 at 4,096
  bytes, where the cut changes nothing.
- SQLite checked the database (`pragma integrity_check`) each of
  the three times that the script ran it at each size: before
  `read`, in `sqlite` and in `writers`.
- `writers` has the same database among its four writers. Its
  write amplification is 1.33, 1.41 and 1.67 at the three sizes.
  The last run before this that had the phase on 2 GB
  (`20261211-172125`) gave 1.47, 1.94 and 3.34; its store had
  neither the cut nor the leaf that stays, and an older
  allocator, so the difference is not the cut's alone.
- No other file changed. Every tree that both that run and this
  one measured has the leaves it had then: the unpacked tree, the
  build, the copy that `churn` leaves, the three other writers'
  files and the first copy of `full`; at 16,384 bytes, 22,648
  leaves for the tree and 12,191 for the build. Those phases are
  at 1.00 or 1.01, as they were. The cut acted on the two
  databases and on nothing else. (`git` is not compared: it had
  another repository then.)
- `full`, `holes` and `thin` began here on a disk that held the
  files of the earlier phases, some 430 MB, where the runs of
  those phases by themselves began on a new disk. At 16,384 bytes
  the full disk held 1,462 MB of copies after the five rounds of
  `holes` and 1,469 after those of `thin`, not 1,881 and 1,860,
  and each round removed and wrote less. In shares the rounds
  repeat those runs. At 16,384 bytes the rounds of `holes`
  wrote 41, 144, 116, 104 and 102 % of what had been removed,
  where `20261214-050717` had 41, 134, 115, 112 and 100; those of
  `thin` wrote 91, 97, 98, 100 and 99 %, where `20261215-175546`
  had 91, 96, 99, 99 and 99. `thin` ran its five rounds at each
  size.
- The read phase reads nothing that the cut touches, and reads as
  before: the tree at 14.0, 16.5 and 19.3 MB/s and the copy
  written beside others at 12.5, 11.1 and 15.5, where
  `20261212-093359` had 13.8, 13.7, 15.5 and 12.3, 13.2, 14.0,
  with what was read from the disk within 10 MB of what it was.
- A run of the same binaries before this one
  (`20261217-124256`) ended in the first removal of `thin` at
  16,384 bytes, 94 seconds into it. The phase's log is empty, no
  removal was refused, and the server's log has no error. The
  files read as a run stopped from outside. Up to there it repeats this
  run: the `sqlite` phase wrote 462.4 and 484.2 MB and left the
  same leaves and extents, and `writers` is at 1.33 and 1.41.
- The phases of a full disk vary from run to run with the same
  binaries. At 16,384 bytes `holes` made 188 passes of the
  collector and waited 51 s for room in the earlier run, and made
  76 passes and waited 26 s in this one; both wrote 3.0 GB at
  1.01. A difference of that size between two runs of those
  phases shows nothing by itself.

**Limits.**

- A program that overwrites part of a file in writes of 4 KB or
  more now leaves that file in more leaves and more extents. The
  ten phases have no such program but SQLite.
- `wal` has not run on the mount: the phase's journal is the
  default, and a write-ahead log needs a mount that allows shared
  mmap.
- Nothing joins the leaves of a file again but a write that
  replaces them with no commit between its parts. A database
  keeps the leaves that its page writes gave it: 2.2 times as
  many, in the trial.
- The first write to a page costs more than it did by the headers
  of the pieces, 16 bytes each; the gain comes with the second.
- With the leaves cut, the index node of 8,192 bytes is the larger
  part of what a small durable write costs in a large file ("The
  cut, tried again"). Nothing is changed there.
- `next` and `prev` leave some of the offsets that a path keeps
  above its leaves wrong: at the level where it turns, `next` adds
  where it should assign. As the code reads, `Write` uses none of
  the wrong ones after a step; `isEndOfFile` does, and is itself
  at fault (above). They were left as they were here, and are
  corrected since ("The path's offsets and the end of a file, as
  built").

### What SQLite still costs, and the size of the index node

A measurement and a trial, in the scratch copy; nothing in the tree
changes. With the cut, SQLite with a journal is at 1.65 at the
default leaf. This part finds what the 0.65 is made of, and tries
the one remedy that the figures point to.

**Method.** The replays of "The cut, tried again", `delete` and
`wal`, against navafs of bd5d8bc with one addition: the store logs
the kind and the length of each block that a commit writes. The
client reads the server's counters after every sync. Each interval
between two syncs then has the writes that the program made in it
and the blocks that the store wrote for them. The replays write
what they wrote before, 481.5 and 278.3 MB at the default leaf,
and each file was read back as written.

**SQLite with a journal.** A transaction is four syncs: the journal
is written and synced; the directory is synced; 12 bytes are
written at the start of the journal, the count of its records, and
the journal is synced again; the pages of the database are written
and synced. SQLite writes 294.3 MB in all, 135.0 of them to
journals and 159.2 to the database. What the store writes above
that, in MB:

| Leaf | In all | The journal's first leaf, for the 12 bytes | Leaves of the database, above its pages | Index nodes | Leaves of entries |
|---|---|---|---|---|---|
| 4,096 | 165.4 | 16.5 | 0.7 | 141.9 | 5.4 |
| 16,384 | 187.2 | 66.3 | 35.5 | 79.4 | 5.4 |
| 57,344 | 316.6 | 133.0 | 124.9 | 52.9 | 5.4 |

- **The 12 bytes.** They fall in a leaf that the sync before them
  committed, and the leaf is written again whole: 16.6 KB a
  transaction at the default leaf, 33.2 at 57,344 bytes, 4.1 at
  4,096. The cut does not help and cannot: a journal is new in
  each transaction and its header is written again once, and the
  pieces of a leaf that is cut are new blocks the first time. An
  entry names a whole block; only an entry that named part of one
  would spare the rest of the leaf.
- **Leaves of the database above its pages.** The same cause. A
  page written into a leaf that has not been cut has the leaf's
  other pieces written with it, and a page appended joins the last
  leaf. At the default leaf the database intervals wrote 5,585
  leaves larger than a page, 70.5 MB. Each leaf pays it until it is
  in pages: a leaf of four pages, no more than one and a half
  times its size. The second half of the run, which updates rows
  and inserts none, still pays 9.6 KB a transaction: its pages are
  chosen at random, and leaves that are not yet in pages go on
  being cut.
- **Index nodes.** At the default leaf all but 0.8 MB of them are
  written for the pages of the database. In the updating half a
  transaction writes 4.9 pages, 19.9 KB, and the store writes
  26.1 KB of nodes for them, in 6.1 nodes of which 2.8 are full.
  The file is small, 26 MB, and has few nodes; several pages of a
  transaction share one. A larger file has a node for each page:
  in the file of 64 MB of "The cut, tried again" a durable write
  of a page costs 8.75 KB of nodes.
- The journals themselves are written as they are: 135.2 MB of
  leaves for 135.0.

**SQLite with a write-ahead log,** at the default leaf: 79.6 MB
above the 198.7 that SQLite writes. The log's leaves are 35.0 MB
above its bytes and its nodes 22.9; the leaves of the database,
written at the checkpoints, are 18.8 above and its nodes 0.8;
entries are 1.8. SQLite writes the log again from its start after
each checkpoint, in frames of 4,120 bytes that do not fall on the
bounds of leaves. The frames of a sync begin and end inside
leaves, and what else those leaves hold is written with them:
8.7 KB a sync at the default leaf, 17.0 at 57,344 bytes, 4.2 at
4,096.

**What follows from it.** The leaves that are written beyond the
bytes of a write have one cause, a write that ends inside a
committed leaf, and no remedy within the format: the choices are a
smaller leaf, which the author has weighed, or entries that name
parts of blocks, which is another format and another collector.
The index nodes are the largest part at the default leaf, six
sevenths of it at 4,096 bytes, and the part that grows with the
file.
Their size is a number in the configuration, `Maxblocksz`, which
bounds the index nodes. It has one other effect: where the leaf is
smaller than the node, at 4,096 bytes, the node is the largest
block that the store writes, and a free block is large when it
holds one ("On the mount", below).

**The trial.** The scratch navafs with an option for `Maxblocksz`,
at the default leaf, on new disks. `rewrite-sync` is the file of
64 MB written again in pages with a sync after each; its second
pass is given, in KB of nodes for a page.

| Index node | Entries | `delete`, MB | WA | Nodes, MB | `wal`, MB | WA | Nodes, MB | `rewrite-sync`, nodes per page | WA |
|---|---|---|---|---|---|---|---|---|---|
| 8,192 | 512 | 481.5 | 1.64 | 79.4 | 278.3 | 1.40 | 23.7 | 8.75 | 3.24 |
| 4,096 | 256 | 459.0 | 1.56 | 56.9 | 274.3 | 1.38 | 19.8 | 5.17 | 2.37 |
| 2,048 | 128 | 441.8 | 1.50 | 39.7 | 264.6 | 1.33 | 10.1 | 4.14 | 2.12 |
| 1,024 | 64 | 429.5 | 1.46 | 27.4 | 260.6 | 1.31 | 6.0 | 2.18 | 1.64 |
| 512 | 32 | 421.8 | 1.43 | 19.7 | 258.7 | 1.30 | 4.1 | 1.34 | 1.44 |
| 256 | 16 | 416.3 | 1.41 | 14.2 | 258.2 | 1.30 | 3.7 | 0.91 | 1.33 |

The leaves and the entries are the same at every size; only the
nodes change. Each file was read back as written.

**What a smaller node costs in time.** A test in the scratch copy,
on a disk in memory, in one goroutine, with the default
configuration but for the node: a file in leaves of a page, as a
database comes to have; 400,000 reads of a page chosen at random,
100,000 writes of one with a commit after each thousand, and
20,000 writes each made durable. The file of 32 MB has 8,192
leaves, which the block cache holds; that of 256 MB has 65,536,
four times what it holds. Mean of two runs, which agree within
10 %:

| Index node | 32 MB: levels | Read, ns | Write, µs | Durable, µs | Nodes, KB | 256 MB: levels | Read, ns | Write, µs | Durable, µs | Nodes, KB |
|---|---|---|---|---|---|---|---|---|---|---|
| 8,192 | 2 | 993 | 13.0 | 23.1 | 8.87 | 2 | 6,231 | 17.9 | 30.8 | 10.64 |
| 4,096 | 2 | 829 | 10.9 | 23.3 | 4.81 | 2 | 5,914 | 18.6 | 30.9 | 8.50 |
| 2,048 | 2 | 796 | 10.3 | 22.9 | 3.28 | 3 | 5,514 | 18.3 | 26.1 | 4.53 |
| 1,024 | 3 | 828 | 10.6 | 22.1 | 2.25 | 3 | 5,524 | 18.3 | 25.9 | 2.60 |
| 512 | 3 | 806 | 10.8 | 20.2 | 1.33 | 4 | 5,866 | 18.4 | 25.6 | 1.83 |
| 256 | 4 | 943 | 12.4 | 22.5 | 0.99 | 4 | 6,269 | 19.9 | 28.8 | 1.28 |

With nodes of 4,096 to 512 bytes a read or a write of a page
takes what it takes with nodes of 8,192, to within what two runs
differ by, though the tree is a level or two deeper: a smaller
node is cheaper to search and to copy. At 256 bytes the depth
begins to cost.

**Proposed.** A smaller index node. The figures put it
between 2,048 and 512 bytes; at 1,024 the tree of a file of 256
MB in pages has three levels of nodes, and a durable page costs
2.2 to 2.6 KB of nodes where it costs 8.9 to 10.6. The size is to
be chosen on the mount.

**The option, as built.** navafs takes `-node`, the largest index
node in bytes: `Maxblocksz`, a multiple of 16 from 256 to 8,192,
the sizes that have been tried. The default was left at 8,192, and
the format stays version 4: the size of a node is in each node's
header, not in the configuration of the disk.
`NAVAFS_FLAGS="-node 1024" workloads/run.sh` runs the phases with
it, and `report.py` prints the node size at the head of each
table. The store is unchanged. It does not check the number
itself: with one that is not a multiple of 16 a commit fails, on
an entry split between two nodes, and with a node of two entries
a file of more than 128 leaves is too big. (It checks now:
"Three small faults, as built".)

- `TestNodeLimitChanged` (`node_test.go`): a file written with
  nodes of 1,024 bytes and opened with a limit of 256, and the
  other way about. The larger nodes are read as they are; 1,500
  overwrites, insertions, removals and holes are compared with a
  model after each; the collector passes; the file written whole
  again has nodes of the new limit and no larger; and the disk
  goes back to the first limit.
- `TestNodeSizes` (navafs): a file of 300 leaves and a directory
  of 300 names at nodes of 256, 1,024 and 8,192 bytes, with pages
  written in place and made durable; a durable page costs no more
  in nodes than the limit allows; and the disk is then served with
  the next of the three sizes, changed and read back.
- Each test fails with the store changed for it: with the limit
  taken for 8,192 whatever the configuration says, and with the
  mark reading no more of a block than the limit.
- The replays of `delete` and `wal` against the binaries of the
  tree with `-node 1024` give the trial's figures.

**On the mount.** The whole of `workloads/run.sh` with
`NAVAFS_FLAGS="-node 1024"` and the binaries of ce6392a: the ten
phases at the three leaf sizes, on a disk of 2 GB, in 62, 47 and
42 minutes (`20261218-020648`). No phase failed, no store stuck,
and the server's logs hold only the line of a new disk. Beside
the run with nodes of 8,192 bytes (`20261217-155636`):

| Leaf | Index node | `sqlite`, MB | WA | Of it nodes, MB | `writers`, WA | Of it nodes, MB |
|---|---|---|---|---|---|---|
| 4,096 | 8,192 | 462.4 | 1.57 | 142.3 | 1.33 | 156.9 |
| 4,096 | 1,024 | 357.6 | 1.21 | 37.5 | 1.21 | 44.9 |
| 16,384 | 8,192 | 484.2 | 1.65 | 79.8 | 1.41 | 89.1 |
| 16,384 | 1,024 | 432.2 | 1.47 | 27.8 | 1.35 | 31.8 |
| 57,344 | 8,192 | 613.8 | 2.09 | 53.3 | 1.67 | 58.4 |
| 57,344 | 1,024 | 579.8 | 1.97 | 19.3 | 1.63 | 22.4 |

- The mount gives what the replay gave. At the default leaf the
  phase wrote 432.2 MB, 2.7 above the replay's 429.5, and 27.8 MB
  of nodes, 0.4 above: the differences that the run with nodes of
  8,192 bytes had. The plain data and the leaves of entries are
  what they were to 0.1 MB at each size, and the database is in
  the same leaves, 6,470, 3,562 and 2,900. A sync writes 22.3,
  27.0 and 36.2 KB where it wrote 28.9, 30.2 and 38.3.
- Nothing else changed in what is written. The unpacked tree, the
  build, the copy that `churn` leaves and the first copy of `full`
  have the leaves they had, and the other phases are at 1.00 to
  1.02 as they were. A file of more than 64 leaves has more nodes
  than it had, and few files are that long: the unpacked tree is
  in 565 more blocks, of 69,111, at leaves of 4,096 bytes and in
  128 more, of 25,806, at 16,384; the one file of 230 MB is in
  820 and 205 more.
- **The mark.** Over the phases of a full disk a pass of the
  collector takes 0.34, 0.15 and 0.10 s at the three sizes, where
  it took 0.33, 0.16 and 0.11. The mark makes more reads a pass:
  8 to 14 % more at 4,096 bytes, phase by phase, 4 to 13 % more at
  16,384, and between 4 % fewer and 5 % more at 57,344. It reads
  the same bytes: within 3 % in thirteen of the fifteen phases,
  8 % more in `holes` at 16,384 and 5 % fewer in `full` at
  57,344. The reading ahead is left as it is. The disk here is a
  file that the machine holds in memory; what the added reads
  cost on a device is not measured.
- **The read phase,** from a server just started and a disk that
  nothing has cached. The server reads the disk as many times:
  65,867, 61,474 and 54,434 times at the three sizes, where
  66,685, 61,253 and 54,399. The tree reads at 17.1, 15.2 and 14.8
  MB/s, where 14.0, 16.5 and 19.3, and the copy written beside
  others at 12.2, 12.8 and 14.1, where 12.5, 11.1 and 15.5: they
  differ as two runs of this phase do. The file of 230 MB took
  1.24 s at leaves of 4,096 bytes, where four runs with nodes of
  8,192 took 0.71 to 0.88; at the two larger leaves it took 0.87
  and 0.90 s, as before.
- **That file, read again off the mount.** navafs of the tree on a
  disk of 2 GB that holds the one file, 241,162,240 bytes; before
  each reading the server starts anew and the kernel drops the
  pages of the disk; ninep's client reads the file in order. At
  leaves of 4,096 bytes, twelve readings a node size: 1.13 s with
  nodes of 8,192 bytes and 1.24 with nodes of 1,024, 9 % more;
  the standard deviation of the readings of one size is 5 to 6 %
  of their mean. At 16,384 bytes, six readings each: 1.16 and
  1.22 s, 5 % more, which is within what the readings differ by.
  The server reads the disk 14,957 and 14,961 times at 4,096
  bytes and 14,884 times at 16,384 with either node. A smaller
  node costs a reading of a large file in order some time, then,
  and not the 43 % of the one reading on the mount. Where the
  time goes is not examined.
- **Leaves of 4,096 bytes are a different store with the smaller
  node.** With nodes of 8,192 bytes the node is the largest block
  there, and a free block is large only if it holds one; with
  nodes of 1,024 a free block that holds a leaf is large. The full
  disk then has less than 0.1 MB in small free blocks, where it
  had 7 to 19 MB after each round of `holes`, and holds 1,511 MB
  of copies after the five rounds, where 1,501. The first round
  of `holes` took 475 s and waited 146 s for room; with nodes of
  8,192 it took 213 and 218 s in two runs and waited 81 s in the
  later. The second to the fourth round took 16 to 26 % longer
  and the fifth a quarter less; `thin` took what it took. At
  the two larger leaves the leaf is the largest block with either
  node, and this does not arise.
- At 16,384 bytes `holes` made 322 passes of the collector, 199
  of them in its third round, and waited 73 s; the two runs with
  nodes of 8,192 made 76 and 188 passes and waited 26 and 51 s.
  It wrote the same 3.0 GB at 1.01, and the full disk holds
  1,448 MB after the five rounds, where 1,462. These are the
  passes of a full disk that gain nothing ("The passes of a full
  disk that takes small changes"), which vary from run to run;
  one run does not show whether the smaller node adds to them.
  At 57,344 bytes the same phases made fewer passes than before.

**The default node, as built.** The author chose 1,024 bytes on
2026-12-18. `DefaultConfig.Maxblocksz` is 1,024, which is 64
entries. navafs takes it when `-node` is not given, and so do
`navafsx`, `navadump` and `navatest`, which open a store with the
default configuration; `-node 8192` gives navafs the nodes it had.
The format stays version 4. A disk written with nodes of 8,192
bytes is served as it is, and its nodes become smaller as they
are written again (`TestNodeLimitChanged`). With the default, the
mark reads 1,040 bytes ahead for a block, and at leaves of 4,096
bytes the smallest large free block holds a leaf, not a node of
8,192 bytes: what the run above measured. The replays of `delete`
and `wal` against navafs of the tree with no `-node` give the
trial's figures for 1,024 bytes, 429.5 and 260.6 MB, and each file
was read back as written.

**Limits.**

- One run on the mount with nodes of 1,024 bytes; 2,048 and 512
  bytes have replays only.
- The cost to a reading in order is measured with a client in
  user space, on the device of this machine, a solid-state disk.
  On a hard disk it is not measured.
- The mark reads as much ahead for each block as an index node
  may hold. With a smaller node it reads less ahead, and a leaf of
  entries longer than a node, a directory of some size, takes it
  two reads where it took one; so does a node that an older limit
  left larger. `MarkReads` in the statistics counts them. On the
  mount the added reads cost a pass no time that shows; on a
  device they are not measured.
- With `wal` the replay alone speaks: the phase's journal is the
  default.
- The log of blocks and the client that reads a file in order are
  in the scratch copy, not in the tree.

### The path's offsets and the end of a file, as built

Two faults of the original code, which the parts above record and
leave, are corrected. Both are in `btree.go`, in the path that
`find` makes from the root to an offset and that `Write` and
`Read` step along. The format is unchanged.

**The offsets after a step.** A path holds, at each level, the
offsets at which its entry begins and ends. At the level where a
step forward turned, `next` added the old end to the start, where
the start is the old end, and below that level it gave the first
entry of a node the size of the whole node. A step back moved the
end by the size of the entry it came to, where the end is the old
start. After one step the offsets above the leaves were wrong, and
more so with each step: in a file of leaves of 512 bytes, 512 to
1,536 for the second leaf and 2,048 to 4,096 for the third.
Nothing read them but `isEndOfFile`: `Read` and the walks use the
size of a leaf, its end less its start, and that was right. Now
the entry at the turn begins where the one before it ended, or
ends where the one after it began, and an entry below the turn
takes its offsets from the entry above it, not from what the path
held at its own level before the step, which may be out of date.

**The end of a file.** `isEndOfFile` compared, above the leaves,
the index of an entry with an offset in bytes, and so reported the
end only at the top level of a file. `Write` asks it, level by
level, whether the blocks it has made end the file; with those
that begin it, a single block is then the root.

- A file kept its levels however much shorter it became. A file
  of 48 leaves and three levels, cut to 100 bytes, was a leaf
  under two nodes of one entry each.
- A write inside a file of one leaf, anywhere but at its end, put
  a node of one entry above the leaf. At the leaves the test
  asked also that the end of the write be the end of its leaf,
  though what the leaf has after the end is among the new blocks.
- `Read` asks it before it reads, and was not wrong: at the end
  of a file with index nodes it went on, and found no next leaf.

Now `isLast` reports whether the block that the path is at on a
level is the last of the file on that level, its entry the last
of every node above; `Write` asks that. `isEndOfFile` reports
that the path is at the end of its leaf or hole and that the leaf
is the last; `Read` asks that. A file has the levels that its
blocks need: cut to 100 bytes it is one leaf, cut to five leaves
it is a node of five entries, and written inside its one leaf it
stays one leaf. A full leaf that a write does not copy keeps a
node of one entry above it, because the mark of a root is in the
block and the leaf is not written again. A file that an earlier
store left with needless levels is read as it is; as the code
reads, a write to it makes the levels that its blocks need.

The rule that new blocks after a leaf that stays do not begin the
file, which was not needed while the end was not reported, is
needed now: without it two tests fail.

**Tests** (`path_test.go`).

- `TestPathSteps`: a file of three levels with leaves of
  different sizes and 60 holes. A path that steps from leaf to
  leaf, forward to the end and back to the start, holds at every
  level what a path found from the root holds; so does one that
  steps from node to node, from that level up.
- `TestFileShrinks`: nine writes that leave a file shorter or
  change a file of one leaf, each with the levels and the nodes
  that are wanted, the contents compared with a model, a read at
  the end, and the file grown again to three levels.
- `TestRootAfterRandomWrites`: 3,000 writes of every kind, among
  them cuts that leave a few leaves or none, each compared with
  a model; a root that is a node of one entry is the node above a
  leaf or a hole.
- Each fails with its correction undone, in copies of the tree:
  with `next` as it was and with `prev` as it was, `TestPathSteps`;
  with the old comparison, the other two; with the end of the
  leaf asked for in `Write` as before, `TestFileShrinks`.
- The suite and the run with the race detector pass.
- The replays, at the default leaf and node, against navafs of
  the tree. `delete` writes 429.1 MB where it wrote 429.5, in
  12,154 fewer blocks, and `wal` 260.4 where 260.6, in 4,078
  fewer. The plain data is the same to the byte in both. What is
  gone are index nodes, 0.39 and 0.13 MB, at 32 bytes a block:
  nodes of one entry. As that reads, they stood above files of
  one leaf that are written inside, as a directory is when one of
  its entries changes. `rewrite-sync`, whose file never shrinks, writes
  the same bytes in the same number of blocks. Each file was read
  back as written.

**Limits.**

- Run on the mount since, with the rule for appends ("The append
  after a sync, as built").
- `seek` leaves the end of the leaf at zero in a path to a file
  of one leaf: it asks whether the file has levels where it means
  more than one. `growth` is written to what `seek` leaves, and
  nothing else reads that end now. It is left as it is.
  (Corrected since: "Three small faults, as built".)
- `Write` makes holes only at the level of the leaves, and `find`
  could not follow one in a node above: a hole however large is
  one entry beside the leaves.

### The append after a sync, a trial

A measurement and a trial, in scratch copies of 10574f5; nothing
in the tree changes. An append joins the last leaf of its file,
if the leaf is not full, and the leaf is written again with what
is appended. That is right while the leaf is not committed:
writes that follow one another fill their leaves. Once a sync has
committed the leaf, the append writes the committed bytes again.
The cut does not come into it, since an append replaces nothing
("The cut, as built").

**The rule tried.** An append, a write that begins at the end of
its file, leaves alone a committed last leaf of plain data that
has `Mincutsz` bytes or more, and begins a new leaf. A later
append joins the new leaf while that is uncommitted, and does not
reach back for the committed one. A smaller last leaf is joined
as before. In `Write` it is one more case of the leaf that stays
and of the leaf before the data that is not joined: three lines.

**The traces,** replayed through ninep's client against navafs on
a new disk, with the default node:

- `wal` and `delete`, as before.
- `walgrow`: the program of `wal` with `wal_autocheckpoint=0`, so
  that the log only grows: 153.3 MB appended in frames, a header
  of 24 bytes and a page, with 4,010 syncs; the database, 26.5
  MB, is written at the close.
- `records8`: the append workload of the experiment
  (`gcmap_test.go`): records of 100 to 4,099 bytes appended to
  eight files chosen at random, 64 MB, with a sync at every eighth
  record. `records1`: the same with a sync at every record.
- `lines`: one file, lines of 80 to 299 bytes, 8 MB, each made
  durable.
- `applog`: one file, the records of `records8`, 256 MB, a sync
  at every eighth.
- `rewrite-sync`, as before.

**At the default leaf.**

| Trace | The program's MB | As the tree is, MB | WA | With the rule, MB | WA | Leaves of the files, as is | With the rule |
|---|---|---|---|---|---|---|---|
| `wal` | 198.7 | 260.4 | 1.31 | 258.8 | 1.30 | 3,376 | 3,364 |
| `walgrow` | 179.8 | 219.2 | 1.22 | 186.5 | 1.04 | 1,618 | 1,618 |
| `records8` | 67.1 | 256.9 | 3.83 | 112.5 | 1.68 | 4,100 | 10,353 |
| `records1` | 67.1 | 378.9 | 5.65 | 168.0 | 2.50 | 4,100 | 12,069 |
| `lines` | 8.4 | 418.6 | 49.9 | 152.8 | 18.2 | 513 | 1,994 |
| `applog` | 268.4 | 427.2 | 1.59 | 307.0 | 1.14 | 16,385 | 19,288 |
| `delete` | 294.3 | 429.1 | 1.46 | 424.4 | 1.44 | 3,562 | 3,845 |
| `rewrite-sync` | 201.3 | 388.4 | 1.93 | 388.4 | 1.93 | 16,384 | 16,384 |

The leaves of `wal`, `walgrow` and `delete` are those of the
database: the log is removed at the close. Each file was read
back as written.

- **A file that is only appended** gains most of what it paid.
  What is left at `records1` is, for a record of 2.1 KB, 3.6 KB of
  leaves, the record and a last leaf of less than 4,096 bytes
  written again, 0.75 KB of nodes and 0.83 of the directory. A
  line of 190 bytes made durable still costs 3.4 KB: no rule
  spares it a block for each sync.
- **SQLite's log by default gains 0.01.** Of the 153 MB that
  SQLite writes to the log in `wal`, 4.2 are appended and 149 are
  written over what an earlier pass left: after a checkpoint
  SQLite begins the log again at its start. What its leaves cost
  above the frames has the cause that "What SQLite still costs"
  gives, and no remedy within the format. With the log left to
  grow, the rule brings SQLite to 1.04.
- **The database gains a little** in `delete`: a page appended to
  it after a sync leaves the last leaf alone. It is then in 8 %
  more leaves.
- A file written again in pages is untouched.

**The other leaf sizes.**

| Trace | 4,096: as is | With the rule | 57,344: as is | With the rule |
|---|---|---|---|---|
| `wal` | 1.13 | 1.13 | 1.66 | 1.63 |
| `walgrow` | 1.09 | 1.09 | 1.67 | 1.04 |
| `records8` | 1.96 | 1.96 | 10.17 | 1.73 |
| `records1` | 2.80 | 2.80 | 15.30 | 2.59 |
| `delete` | 1.20 | 1.20 | 1.96 | 1.81 |

At 4,096 bytes nothing changes, to the byte: the only leaf of
`Mincutsz` bytes is a full one, which stays already. At 57,344
bytes, with the rule, the appended files cost what they cost at
the default leaf; as the tree is, they cost 2.7 times as much
there. With the rule an appended file costs less at either larger
leaf than at 4,096.

**What the smaller leaves cost a reader.** `applog` written with
and without the rule; then, six times each, the server started
anew, the pages of the disk dropped, and the file read in order
by ninep's client.

| Leaf | | Written, MB | Leaves | Read, s | Reads of the disk |
|---|---|---|---|---|---|
| 16,384 | As is | 427.2 | 16,385 | 1.46 | 26,051 |
| 16,384 | With the rule | 307.0 | 19,288 | 1.41 | 18,995 |
| 57,344 | As is | 752.0 | 4,682 | 1.72 | 21,320 |
| 57,344 | With the rule | 293.6 | 16,004 | 1.39 | 18,172 |

The file with the rule is read no more slowly, and at 57,344
bytes faster: it lies closer together, with no dead copies of its
last leaf between its leaves.

**Files that are not appended with syncs.** A file of 230 MB
written in order in writes of 64 KB, with no sync, is the same to
the byte with the rule: 14,720 leaves in 14,958 blocks. The suite
passes on the copy with the rule but for the one case of `TestCut`
that states the present behaviour, an append to a committed last
leaf.

**Proposed** then: to build the rule, with its tests and a case in
`TestCut`, and to run the phases on the mount with it. The author
chose to build it on 2026-12-19; the part that follows is the rule
as built, with the run on the mount that followed.

**Limits.**

- SQLite is the only real program here that appends and syncs,
  and only with its checkpoints turned off. The records and the
  lines are made up, the records in the sizes of the experiment.
  No other program that keeps a log was installed, and none was
  fetched.
- Not run on the mount. A copy through the kernel's client writes
  in pieces that need not be whole leaves; a commit that falls
  inside the copy would then leave one short leaf, where now the
  next write fills it. The 30 seconds between commits and the 64
  MB of uncommitted blocks bound how many.
- What more and smaller leaves cost the collector, and what they
  do on a full disk, is not measured. The mark reads no leaf of
  plain data; it reads the nodes, which have an entry for each
  leaf.

### The append after a sync, as built

In e0ba9f9: the rule of the trial
above, in `Write` (`btree.go`), with its tests (`cut_test.go`, and
a case in `crash_test.go`). `Config.Mincutsz` is its size, as it
is the cut's, and zero is no rule. The disk format is unchanged,
version 4: a disk written with the rule and one written without it
differ only in the sizes of their leaves.

**The rule.** It is for plain data, and for a write that begins at
the end of its file, whatever its size.

- A last leaf of `Mincutsz` bytes or more that is committed stays,
  with its entry in the node above, and the bytes go into a new
  leaf after it.
- A last leaf that is not committed, or is smaller, is joined to
  the bytes and written with them, as before. The leaf before it
  is then not joined if it is committed and has `Mincutsz` bytes
  or more. Without that the second append after a commit takes
  back the leaf that the first left alone.
- A leaf that is the root has no node above it, and is copied as
  before: the first leaf of a file is written again at each
  append until it is full.
- A leaf of entries is joined as before.

A file that is appended to with a commit after each append thus
has leaves that grew until a commit found them with `Mincutsz`
bytes or more, and is written from the end of the last such leaf.
With no commit between the appends its leaves fill, as before.

**What it adds to a write.** One look at the path, at each level a
comparison of two integers, to see whether the write begins at the
end of the file. The write tells a committed leaf as the cut does,
by the ID that the node above has for it, read under the node's
lock; it reads the ID only when it begins at the end of the file
and the leaf beside its data has `Mincutsz` bytes or more and is
not full. No read of the disk and no lookup is added.

**Tests.**

- `TestCut`: the case of an append to a committed last leaf now
  wants the leaf left where it is, and seven cases are new: no
  rule when `Mincutsz` is zero; a committed last leaf smaller than
  a page; a last leaf that is not committed; two appends with no
  commit between them; two appends each committed, of which the
  second joins the short leaf of the first and not the leaf
  before it; a leaf that is the root; a leaf of entries.
- `TestCutAppend`: sixty records of 50 bytes after four full
  leaves of 512, cut at 128. With a commit after each record the
  records are in leaves of 150 bytes, and 7,200 bytes of leaves
  are written for them; without the rule, 18,992. With no commit
  between them they are in full leaves, each written once.
- `TestCutRandom`, as it was: a third of its writes begin where a
  leaf ends, the end of the file among them.
- `TestCrashAppend`: the crash test with the cut and with half of
  its changes made at the end of the file, 200 generations and 976
  crashes. Counted once, with a line added for the count and
  removed: 13 of its appends left a committed leaf alone, and 18
  to 25 with three other seeds. With `-short` it has 60
  generations and one such append.
- Five ways of breaking the rule, each in a copy of the tree: the
  last leaf joined though committed; the leaf before it joined
  though committed; a leaf left alone though not committed; a
  leaf of entries left alone; the rule in force when `Mincutsz`
  is zero. Each fails `TestCut`, and the first two `TestCutAppend`
  as well.
- The whole suite passes, and passes under the race detector.

**Replays of the store as built.** The traces of the trial, at the
three leaf sizes, against the tree's code with the log of blocks
added: nineteen replays, each file read back as written. Fourteen
write what the trial wrote, to the byte. The two of `applog`, of
which the trial kept the figures only, write those: 307.0 and
293.6 MB, in 19,288 and 16,004 leaves. The three of `delete`
write 424.4, 354.5 and 533.1 MB where the trial has 424.4, 354.5
and 533.6: within 0.1 %. `delete` is not the same from run to run:
the tree's code, run again at 57,344 bytes, wrote 533.6 MB. The
logs of blocks of the three runs at that size are the same for
their first 5,087 fragments of 12,000. The cause is the periodic
commit, which comes 30 seconds after the server starts and falls
inside a replay of 50 seconds at a place that the clock chooses.
With the commits an hour apart, in copies of the trial's code and
of the tree's, `delete` at 57,344 bytes writes 533,620,064 bytes
in 12,059 fragments with either, and with the tree's code a
second time: the logs of blocks are the same file.

**On the mount.** The whole of `workloads/run.sh` with no flags
and the binaries of e0ba9f9: the ten phases at the three leaf
sizes, on a disk of 2 GB, in 61, 47 and 42 minutes
(`20261219-072811`). It is the first run with the rule, with the
path's corrections of 10574f5, and with nodes of 1,024 bytes by
default and not by a flag. No phase failed, no store stuck, and
the server's logs hold only the line of a new disk. Beside the run
of ce6392a with `-node 1024` (`20261218-020648`):

| Leaf | Store | `sqlite`, MB | WA | A sync, KB | Leaves of the database | `writers`, MB | WA |
|---|---|---|---|---|---|---|---|
| 4,096 | ce6392a | 357.6 | 1.21 | 22.3 | 6,470 | 1,077.5 | 1.21 |
| 4,096 | e0ba9f9 | 356.8 | 1.21 | 22.3 | 6,470 | 1,075.6 | 1.21 |
| 16,384 | ce6392a | 432.2 | 1.47 | 27.0 | 3,562 | 1,199.8 | 1.35 |
| 16,384 | e0ba9f9 | 426.7 | 1.45 | 26.7 | 3,845 | 1,171.4 | 1.31 |
| 57,344 | ce6392a | 579.8 | 1.97 | 36.2 | 2,900 | 1,457.4 | 1.63 |
| 57,344 | e0ba9f9 | 535.9 | 1.82 | 33.5 | 3,285 | 1,338.3 | 1.50 |

- **The mount gives what the replay gave.** The replay of `delete`
  went from 1.46 to 1.44 at the default leaf and from 1.96 to 1.81
  at 57,344 bytes, and left the database in 3,845 leaves at the
  default: the mount's figures. At 4,096 bytes the phase writes
  0.8 MB less, all of it nodes, which is the path's correction and
  not the rule.
- **The trees written beside the database gain more than the
  database.** `writers` unpacks two trees and copies a third while
  SQLite syncs 16,009 times. It wrote 28 MB less at the default
  leaf and 119 MB less at 57,344 bytes, of which the database by
  itself accounts for 5.5 and 44, if it gained there what it
  gained in `sqlite`. Each sync commits the last leaf of every
  file that is being written, and the write that follows no longer
  writes that leaf again.
- **What the limit of the trial foresaw is there, and small.** A
  tree unpacked beside the database is in 2.0 to 2.3 % more leaves
  at the default leaf, 23,109 to 23,177 where 22,648, and in 4.4
  to 4.7 % more at 57,344 bytes, 14,316 to 14,355 where 13,707:
  three trees at each size. At 4,096 bytes it has the leaves it
  had. Every tree and file written with no program syncing beside
  it has, at every size, exactly the leaves it had: the unpacked
  tree, the build, the file of 230 MB, the copies of `churn` and
  `full`, and those of the five rounds of `holes` and of `thin`.
  No periodic commit left a short leaf in them.
- **Fewer blocks, and fewer reads for the mark.** The unpacked
  tree, of 1,224 directories, is written in about 700 fewer blocks
  at each size, of 69,676, 25,934 and 15,995, and `sqlite` in an
  eighth to a sixth fewer. Over the phases of a full disk the mark
  makes 11 to 18 % fewer reads a pass at 4,096 bytes, 15 to 31 %
  fewer at 16,384 and 31 to 39 % fewer at 57,344. It reads the
  same bytes to within 4 % in twelve of the fifteen phases; 6 %
  more in `full` and 8 % fewer in `holes` at 16,384, and 14 %
  fewer in `holes` at 57,344. A pass takes
  0.34, 0.15 and 0.09 s, where 0.34, 0.15 and 0.10. As I read it
  this is the path's correction: a directory of one leaf no longer
  has a node of one entry above it, which the mark read as a block
  of its own.
- **The other phases** are at 1.00 to 1.02, as they were. After
  five rounds of `holes` the disk holds 1,509, 1,460 and 1,394 MB,
  where 1,511, 1,448 and 1,380, and after five of `thin` 1,529,
  1,473 and 1,322, where 1,529, 1,472 and 1,337. The first round
  of `holes` at 4,096 bytes took 280 s and waited 59 s; the run
  before had 475 and 146 s, and the two before that 213 and 218 s.
- **The passes of a full disk vary as before.** At the default
  leaf `full` made 81 passes, where 22 in each of the two runs
  before, and `holes` made 112, where 322, 76 and 188. Over the
  five phases of a full disk the three sizes made 151, 276 and 303
  passes, where 141, 432 and 279. The run does not tell whether
  the store of this revision makes more of them or fewer.
- **The read phase,** from a server just started. The server reads
  the disk 65,874, 61,296 and 54,776 times, where 65,867, 61,474
  and 54,434. The file of 230 MB, which has the leaves it had,
  took 1.15, 0.77 and 1.07 s, where 1.24, 0.87 and 0.90. The tree
  written beside the database took 20.3, 18.1 and 20.6 s, where
  18.1, 17.3 and 15.6. At 57,344 bytes that is a third longer, for
  1.4 % more reads of the disk; at 4,096 bytes, where the tree has
  the leaves it had and the server reads as often, it is 12 %
  longer. One reading of each. The run does not show that the
  added leaves cost a reader, and does not show that they cost
  nothing.

**Limits.** No real program that appends but SQLite. What more
and smaller leaves do on a full disk is not measured. Of a tree
written beside a program that syncs there is one reading a size.

### Three small faults, as built

Three faults seen along the way and left, corrected at the
author's word. The format is unchanged. No read and no write does
more work: the check of the configuration runs once, when a disk
is opened.

**`seek` and a file of one leaf.** `Write` finds the path to the
start of its range and seeks a copy of it to the end. At the
leaves `seek` asked whether the file has levels, where it meant
more than one, and so took the offsets of a leaf that is the root
from a node that is not there: the end of the leaf was left at
zero, unless the offset was inside the leaf and the path already
at the leaf. Nothing read that end, so no file was written wrong.
The path now holds what `find` gives for the same offset.

**The configuration.** `OpenDisk` took any configuration. What
the store of dc9c391 did with a bad one, in a scratch copy:

- Index nodes of 100 bytes, which is no multiple of an entry's
  16: a file of 5,000 leaves was written, committed and closed
  with no error. Opened again, its size was reported as
  3,603,597,821,899,356 bytes where it has 2,560,000.
- Index nodes of 16 bytes, one entry: a file of more than one
  leaf is "too big", since its tree never narrows to a root.
- An index node or a leaf of no size, or of more than the 65,535
  bytes that the length of a block can say: `Write` panics.
- A `Committime` of zero or less: the goroutine that commits
  panics when the store is opened.

`OpenDisk` now refuses, before it reads the disk, a `Maxblocksz`
that is not a multiple of 16 from 32 to 65,535, a
`Maxdatablocksz` that is not from 1 to 65,535, and a `Committime`
that is not more than zero (`Config.check`, `navawi.go`). A
`Committime` of zero is refused, not read as no periodic commit:
the fault was the panic, and nothing has asked for a store that
commits only when told. navafs keeps its own narrower bounds for
`-leaf` and `-node`, which are the sizes that have been run. The
leaf was not among the faults listed; it is checked because it
fails in the same way and for the same reason.

**Tests.**

- `TestPathSeeks` (`path_test.go`): a path found at one offset
  and sought to another holds what a path found at the other
  holds, in a file of one leaf (the start, inside, the end, past
  the end) and in the file of three levels with holes that
  `TestPathSteps` uses. With `seek` as it was the file of one
  leaf fails ("at 0 to 0, want 0 to 100") and the other passes.
- `TestConfigRefused` (`navawi_test.go`): eight configurations,
  each refused; the disk then opens with a good one and has its
  file. With the check not called, six are taken and two panic.
- `TestConfigLimits`: the store works at the bounds it takes. A
  file under nodes of two entries (100 leaves, eight levels),
  under nodes of 65,520 bytes (5,000 leaves, three levels), in
  leaves of one byte and in leaves of 65,535 is written,
  committed, read from the disk opened again, and read after a
  pass of the collector.
- The suite and the run with the race detector pass.

**Limits.**

- The other numbers of a configuration are not checked: the
  sizes of the two caches, `Maxuncommitted`, `Mincutsz`. What
  the store does with a bad one was not tried.
- A largest block that no segment of the disk can hold is not
  refused when the disk is opened: the segment's size is the
  disk's, not the configuration's. With segments of 64 KB and a
  leaf or a node of 65,535 bytes, a write that makes such a block
  fails with "storage full".
- Nodes and leaves at the bounds are tested for correctness
  only. The node sizes that have been tried are 256 to 8,192
  bytes.

### Discard, as built

The store tells the disk which of its bytes are free, which
section 8 asked for under "What flash first implies". Off by
default. The format is unchanged, and no read or write does more
work: the collector's pass does it.

**The interface** (`navawi.go`). `Disk` is as it was. A disk that
can be told is also a `Discarder`: `Discard(off, n)` says that
the bytes hold nothing that will be read before they are written
again. The disk may forget all of them, some or none, and a crash
may keep a discard or lose it. `Config.Discard` has the collector
use it. For a disk that is no `Discarder` the setting does
nothing ("Where the disk cannot be told", below).

**The pass** (`sweep.go`). When the records of the free lists are
durable, the pass tells the disk of each free block on the lists
it wrote, of all of the block but its header of 16 bytes. Then it
lets the allocator take the lists.

- Nothing reads what a free block holds after its header, and
  nothing is written there while the pass keeps the allocator
  from the segment. A mount follows the chain from the checkpoint
  that the pass wrote and made durable before its sweep, so no
  fragment in a free block is needed.
- The disk is told after the records are durable, not before: a
  crash between would leave the old lists, whose headers may lie
  inside the new blocks. That loses no data, only space until the
  next pass, which is what the order of the sweep's two steps is
  for as well.
- A discard that fails fails its pass with the disk's error. The
  lists are written and stand. The blocks that the disk was not
  told of are not told of later, unless their lists change.
- A pass writes the list of a segment whose gaps grew, and tells
  the disk of every free block on it, those of the last pass
  among them. Nothing records what the disk has been told.
- `Collection.Discarded` and `Counters.Discarded` count the bytes.

**A file** (`filedisk_linux.go`). `FileDisk(f)` returns a regular
file as a `Disk` that discards, on Linux: it punches a hole
(`fallocate`) where the range covers whole blocks of the file
system, and leaves the ends, since a hole in part of a block is a
write of zeros. `Open` uses it. navafs has `-discard`, and opens
its disk the same way. A block device is returned as it is, and
is not told: the call that tells a device (`BLKDISCARD`)
destroys what it names, and there is no device here to try it
on. On another system no file discards.

**Tests.**

- `TestDiscard` (`discard_test.go`): 30 files on a disk of 512
  KB, half of them removed, and a pass. The test's disk makes
  garbage of what it is told of. The discards are exactly the
  free blocks of the lists less their headers, one each; they
  follow the sync of the records with no write among them; the
  allocator may take none of their segments meanwhile; the files
  that stay are read from the disk opened again; new files go
  into discarded blocks; and a second pass tells the disk of
  nothing.
- `TestNoDiscard`, `TestDiscardFails`: no discard without the
  setting; a failing discard fails the pass, and the lists
  stand. `TestDiscardRefused` held that the setting is refused
  for a disk with no `Discard`; `TestDiscardCannot` has taken
  its place (below).
- `TestCrashDiscard` (`crash_test.go`): `TestCrash` with the
  setting, on the disk that makes garbage. A discard is among the
  writes that a crash keeps, loses or tears. Seeds 1 to 10 pass,
  with 800 to 1,300 crash states and 3 to 15 discards each. The
  counts of one seed differ a little from run to run, as those of
  `TestCrash` do without the setting (2,308 and 2,476 states in
  two runs). With `-short` the workload is half as long and may
  make no discard; the test then proves nothing, and passes.
- `TestFileDiscard` (`filedisk_linux_test.go`): a store on a real
  file of 16 MB, through `Open`. Six of eight files of 1 MB are
  removed; after the pass the file system holds less for the
  file by what the pass discarded, to within two blocks a free
  block. The two files that stay and four new ones are read from
  the file opened again. It ran on ext4.
- Each of ten safeguards was undone in a scratch copy, and a test
  failed for each: the header discarded with its block; the
  discards after the allocator is let in; the discards before the
  records; discards without the setting; the setting taken for a
  disk that cannot; the error dropped; the lists not kept after
  an error; the hole rounded outward; no hole made; the bytes not
  counted. Two of the first ten did not build and proved nothing;
  they were rewritten.
- The suite passes, in 26 s where it took 20, and so does the run
  with the race detector, in 5.5 minutes where 4.5. The store
  also builds for a system that is not Linux (`GOOS=darwin go
  vet`), where it was not run.

**A replay.** SQLite with a journal (`delete`), at the default
leaf, against navafs of the tree on a sparse file on ext4, with
and without `-discard`. The disk is small so that the collector
passes: on 4 GB, as in the earlier replays, it makes no pass.

| Disk | `-discard` | Written, MB | Passes | Pass time, ms | Discarded, MB | File system holds: mean, MB | Most | At the end |
|---|---|---|---|---|---|---|---|---|
| 512 MB | no | 424.4 | 1 | 13 | 0 | 224 | 420 | 424 |
| 512 MB | yes | 424.4 | 1 | 55 | 362 | 202 | 401 | 70 |
| 256 MB | no | 424.4 | 3 | 25 to 29 | 0 | 184 to 189 | 268 | 268 |
| 256 MB | yes | 424.4 | 3 | 77 to 81 | 441 | 80 to 82 | 150 to 152 | 99 |

The pass time is of all the passes of a run. On 256 MB each
variant ran three times, and the file system's figures are of two
of the three.

- The store writes the same bytes in the same fragments either
  way, and the file is read back as written.
- On 256 MB the file system holds 80 to 82 MB for the disk file
  on average, read each second, where it holds 184 to 189, and
  never more than 152 where the file fills at 268.
- A pass takes three to four times as long. On 512 MB the one
  pass takes 55 ms where 13, for 2,036 holes: 20 microseconds a
  hole. On 256 MB a pass takes 26 ms where 9, and the three are
  0.15 % of the replay.
- The replay takes 48.7 to 51.7 s with discard and 48.2 to 50.0
  without, three runs each. The two ranges overlap; the runs do
  not show that writing into holes costs time, nor that it does
  not.
- Of the 441 MB that the disk was told of on 256 MB, 333 MB were
  gained by those passes. The rest, a quarter, is blocks told of
  again because their segment's list changed.
- The three passes gain 14 KB more with discard, the same in
  every run. As that reads, a longer pass ends with less room,
  and the next begins at another moment; it is not proven.

**The record of a mount run** (`workloads/run.sh`,
`workloads/report.py`). The mount run could not show what discard
saves: its statistics are the store's, and the store does not
know what the file system holds for its disk file.

- `run.sh` reads that (`stat`) every second, from the format of
  the disk to the end of the leaf size, and once more at the end
  of each phase, when it saves the statistics. The lines are in
  `disk-held` beside the statistics: the time, the bytes, and the
  phase's name in the line of its end. A reading each second and
  not only at the ends of phases, because the figure rises until
  a pass and falls with it: in the replay above the mean was 81
  MB and the end 99.
- `report.py` prints a table `disk file` for each leaf size: for
  each phase the mean of its readings, the most, the last, and
  the bytes of which the collector told the disk
  (`Counters.Discarded`). The head of the tables says when the
  store ran with the setting. A run without `disk-held` has no
  such table, and the reports of the three whole runs on the
  mount are, byte for byte, what they were.
- The store is not changed, and nothing runs as root that did
  not.

Tried off the mount, where the script cannot run its phases. A
harness took `held`, `sample` and `snap` out of `run.sh` as they
stand and ran them around three replays in turn, against navafs of
the tree on a sparse file of 256 MB on ext4: SQLite with a journal
(`delete`), SQLite with a write-ahead log that grows (`walgrow`),
and `delete` again in another directory. The report of each run:

| Phase | Without: mean, MB | Most | End | With `-discard`: mean, MB | Most | End | Discarded, MB |
|---|---|---|---|---|---|---|---|
| journal, first | 184 | 256 | 256 | 77 | 139 | 95 | 420 |
| write-ahead log | 256 | 256 | 256 | 141 | 212 | 212 | 183 |
| journal, second | 256 | 256 | 256 | 130 | 227 | 157 | 578 |
| all | 228 | 256 | 256 | 111 | 227 | 157 | 1,181 |

- The store wrote 989 MB for 733 MB of the clients' in both, in
  11 passes that gained 858 MB; the passes took 0.16 s in all
  without the setting and 0.34 s with it. Every file was read
  back as written.
- The figures of the table are those that a separate count over
  `disk-held` gives, and each line that `snap` wrote is what the
  harness read from the file system at the same moment.
- Of the 1,181 MB that the disk was told of, 858 MB were gained
  by those passes: 27 % was told again, where a quarter in the
  one replay.
- The whole script then ran off the mount, with a stand-in for
  `sudo` that mounts nothing, so that its phases wrote into a
  plain directory while a replay wrote to its server: it started
  and stopped the reader of the file, wrote a line at each
  phase's end, and left no process behind, nor did it when a
  phase failed. With `NOMOUNT=1` it records nothing, as it saves
  no statistics.

It is one run of each, and the readings are of ext4. A file
system that counts a file's blocks later than it takes them would
give other figures.

**On the mount.** The author ran the ten phases twice at the
default leaf, on a disk of 2 GB, with the binaries of a6526bb:
without the flag (`navafs-runs/20261220-132135`, 48 minutes) and
with `NAVAFS_FLAGS="-discard"` (`navafs-runs/20261220-174836`, 46
minutes). The disk file is on ext4. No phase failed, the store did
not stick, and the server logged no error in either. What the file
system held for the disk file, in megabytes, and what the passes
did with the flag:

| Phase | Without: mean | With: mean | Most | End | Discarded | Gained |
|---|---|---|---|---|---|---|
| `sqlite` | 1,894 | 986 | 1,917 | 655 | 1,496 | 1,496 |
| `churn` | 1,952 | 1,179 | 1,851 | 873 | 1,283 | 1,120 |
| `writers` | 2,037 | 1,431 | 1,894 | 1,151 | 932 | 798 |
| `full` | 2,048 | 1,639 | 2,026 | 430 | 3,639 | 3,280 |
| `pairs` | 2,048 | 1,479 | 2,021 | 2,021 | 14 | 2 |
| `holes` | 2,048 | 1,726 | 1,935 | 1,935 | 4,476 | 3,213 |
| `copies` | 2,048 | 1,313 | 2,021 | 2,021 | 1,642 | 1,603 |
| `thin` | 2,048 | 1,883 | 2,026 | 1,975 | 4,662 | 3,850 |
| all | 2,005 | 1,690 | 2,026 | 1,975 | 18,142 | 15,362 |

The four phases before these make no pass, and the two runs agree
in them: the file grows to 393 MB by the end of `git`, and what
is written for the `read` phase takes it to 1,740 MB.

- **What it saves.** Without the flag the file system holds all
  of the 2 GB from `writers` on. With it the file system holds 1,690
  MB on average over the phases, 315 MB less. In `sqlite`,
  `churn` and `writers`, which leave the disk room, it holds 52,
  60 and 70 % of what it holds without. In `holes` and `thin` the
  files on the full disk are 1.1 to 1.5 GB, and the file system
  holds 1.7 and 1.9 GB on average: what a pass gives back is
  soon written again.
- **The figure at the end of a phase** depends on when the last
  pass ran: 430 MB after `full`, whose last act has statfs run a
  pass over an empty disk, and 1,975 MB after `thin`, which
  removes everything and makes no pass. The mean is the figure to
  compare.
- **What a pass costs.** Three phases make one pass each, the
  same pass in every run, and the run of 2026-12-19 gives a second
  figure without the flag:

  | Pass of | Free blocks listed | Discarded, MB | Without, s | With, s |
  |---|---|---|---|---|
  | `sqlite` | 1,002 | 1,496 | 0.30, 0.31 | 0.38 |
  | `churn` | 2,550 | 1,283 | 0.06, 0.07 | 0.13 |
  | `writers` | 20,332 | 932 | 0.17, 0.17 | 0.29 |

  A pass that frees about a gigabyte takes 0.06 to 0.12 s longer.
  On the full disk, where a pass frees little, a pass takes 0.13
  to 0.18 s with the flag and 0.14 to 0.16 s without, in `full`,
  `pairs`, `holes`, `copies` and `thin`: no difference shows.
- **What the phases cost.** The phases took 2,690 s with the flag
  and 2,768 s without, and 2,723 s in the run of 2026-12-19.
  `sqlite` and `writers`, which sync 16,009 times each, took 47
  and 107 s with the flag where 45 and 105, and 44 and 105 on
  2026-12-19. No other phase took longer with it than in both
  of those runs. Two seconds are at the edge of what whole seconds and
  one run show. They may be real: where a hole was, the file
  system must allot blocks again, and a sync has that to make
  durable as well; it is not proven. The fillings of `holes` and
  `thin` wrote 5.0 to 11.0 MB/s with the flag and 5.7 to 11.8
  without.
- **The store's work is the same**: write amplification 1.03 in
  all three runs, 1.45 in `sqlite`, 1.31 or 1.32 in `writers`;
  the same mean extents but for a kilobyte in three rounds of
  `thin`; and in each round of `holes` and `thin` the same share
  of what was removed written back, to within a point.
- **Told again.** The disk was told of 18,142 MB where the passes
  gained 15,362: 15 % of what it was told it had been told
  before. In the replay it was a quarter.
- **The count of passes on a full disk is no measure.** Without
  the flag `full` made 81 passes in one run and 22 in the other,
  and `holes` 112 and 390; with it they made 19 and 216. The sums
  of pass time follow the counts, 41 to 75 s a run, and say
  nothing of discard. The time of one pass does, above.

What the two runs do not show:

- **A reader.** The `read` phase comes before the first pass, so
  nothing is read back from space that was discarded and written
  again, where the file system may have laid the file in more
  pieces.
- **That the data stand.** After the first pass the phases read
  little of what they wrote: SQLite its pages, and nothing of the
  copies of the tree. That no block is lost is what the tests
  show, not these runs.
- **Another leaf size, another file system, a device.** It is one
  run of each kind, at 16,384 bytes, on ext4.

**Where the disk cannot be told.** The setting did harm on two
kinds of disk: a store did not open on a block device, and on a
file of a file system that makes no holes every pass failed, the
first one first. Neither is so now, which the setting needs
before it can be the default.

- **The store** (`navawi.go`). With `Config.Discard`, `OpenDisk`
  takes a disk that is no `Discarder` and tells it nothing: the
  passes are those of a store without the setting. A caller that
  must know asks the disk, `d.(Discarder)`.
- **A file** (`filedisk_linux.go`). `FileDisk` asks the file
  system for a hole of one block past the end of the file. A file
  system that makes holes does nothing there; one that makes none
  answers that it does not support the request (`EOPNOTSUPP`),
  and the file is then returned as it is, no `Discarder`. If the
  request fails for another reason, the file is a `Discarder`
  and its first discard fails the pass with that reason, as any
  failed discard does: a file that is open for reading only, or
  one that may not be changed, is a fault to report and not a
  disk that cannot be told.
- **navafs** (`setup`). If the setting is on and the disk is no
  `Discarder`, navafs logs that the disk cannot be told of free
  space, and turns the setting off, so that `/navafs/stats`, and
  with it the head of the tables of `report.py`, say what the
  store does. The server starts.
- **Tests.** `TestDiscardCannot`: on a disk with no `Discard`,
  with the setting, the store opens, a pass frees what was
  removed and discards nothing, and the files that stay are read.
  `TestFileDiskAsks` (`filedisk_linux_test.go`): files of 0,
  4,096 and 20,000 bytes are `Discarder`s, and have their size,
  their blocks and their bytes after the question.
  `TestFileDiskCannot`: a file of `/proc`, which is regular, can
  be written, and whose file system makes no holes, is no
  `Discarder`; nor is a pipe. `TestFileDiskFails`: a file open
  for reading only is a `Discarder`, and its discard reports an
  error. `TestDiscardSetting` (navafs): the statistics give the
  setting as off on a disk that cannot be told and as on on one
  that can. The tests of files ask the file system themselves
  whether it makes holes, with a hole in a file of their own, and
  skip only if it makes none: a `FileDisk` that never discarded
  would fail them, not skip them.
- Each of six safeguards was undone in a scratch copy, and a
  test failed for each: the answer of the file system not
  heeded; the hole asked for at the front of the file, where it
  destroys a segment's header; the setting refused by `OpenDisk`
  as before; navafs leaving the setting on; no file ever a
  `Discarder`; every failed request taken for a file system that
  makes no holes. One of the six did not build at first and
  proved nothing; it was rewritten.
- The suite passes, and so do the short run and the run with the
  race detector. A replay of SQLite with a journal against the
  new navafs with `-discard`, on a file of 256 MB on ext4, is as
  before: 3 passes, 420 MB discarded, the file read back as
  written.
- No crash case comes with it: the change writes nothing, and
  the hole asked for lies where the store keeps nothing.

What is not tried: a file system that makes no holes for an
ordinary file, such as FAT or an NFS server without the call.
There is none here that a user may write to; `/proc` stands for
it, and gives the same answer through the same call. A file
system that answers the question at the end of the file one way
and a discard inside it another would fail its passes as before.

**Limits.**

- A block device is not told. That is the case flash first is
  about: on a file the discard reaches the device only as the
  file system passes it on.
- Off by default. That is now a decision and no longer a fault
  to mend first.
- What a discard costs a device is not measured. On a device that
  is slow to discard, telling it again of blocks it was told of
  would matter, and a record of what it has been told would be
  the remedy.
- The free space of a new disk is not discarded: `FormatDisk`
  tells the disk of nothing, so a file or a device that held
  something before keeps it until the store writes there or a
  pass lists the space again.
- Gaps too small to list are not told of, nor what the allocator
  holds and lets go of.
- The disk of the crash test makes garbage of every discard. A
  disk that forgets some discards for good is not modelled apart;
  a discard that is lost leaves the bytes as every other crash
  test has them.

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

- **The smallest listed gap** is 4,152 bytes, by the author's
  decision (section 7, "Blocks fitted to gaps"). In the model of
  section 5 a floor of 256 bytes gave 6 to 10 points more of the
  freed space, with more gaps to read and to hold. Not measured on
  the store.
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

### Evacuation (not built now; the table is decided, the rest proposed)

Decided by the author on 2026-12-18: evacuation is not built now
(section 10, step 6). What follows is the design as it stood.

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

### Blocks fitted to gaps (decided 2026-12-13; steps 1 to 3 built)

Steps 1 to 3 are built (section 5, "Blocks fitted to gaps, as
built"). What follows is the proposal as it was decided on.

Step 6 was to decide how much of evacuation to build. The measurements
argue for something else first.

- A disk of small holes strands a fifth to two fifths of itself in
  gaps too small to list (section 5, "The run of the corrected
  store").
- Most of that space would hold the blocks that the workload writes,
  if the allocator chose a gap for a block and not the next gap for
  whatever comes (section 5, "The sizes of the gaps"). Nothing is
  copied, and no reference changes.
- Evacuation there copies a byte for each byte it frees, on flash,
  and needs what "Running beside normal work" leaves open: a
  relocation serialized with the writes of whoever holds the root.

Proposed, in the order of building:

1. **The sweep lists smaller gaps,** down to a floor well under the
   largest block. The smallest free block as it is now stays the
   bound for the room that is promised.
2. **The allocator holds its free blocks by size** as well as by
   address. For the block that does not fit where the fragment being
   written ends, it takes the smallest free block that holds the
   block and a fragment's header. The chain needs no change: a
   fragment already names the place of the next, wherever that is.
3. **The room that is promised stays as it is** at first: what the
   large free blocks are sure to hold. What goes into small gaps is
   then a gain that the count does not promise, and the large blocks
   last longer. That alone is the third row of the table: 70, 45 and
   22 % in the model.
4. **Admission by size,** for the rest: a write whose blocks are all
   small is let in for room in small gaps when the large ones are
   down to the reserve. It needs a count for each size of block and
   an argument, like the one for the present count, that what is let
   in can be committed. This is the hard part, and it is not worked
   out.

What it costs: fragments of 6 to 10 KB where they were 15 to 68 KB,
so more headers, a longer chain for a mount to follow after a crash,
and files in more pieces; a free header to read for every gap when a
segment is taken, where the trial's gaps number 700 to 1,000 a
segment; and memory for the free blocks that are held.

What it leaves for evacuation: the gaps under the floor; a disk whose
holes are all smaller than the blocks now written; and the hole of
one leaf exactly, which no leaf fits for want of a fragment header:
23 and 30 % of the free space at the two larger leaves, though
smaller blocks do fit it.

Decided by the author, 2026-12-13:

- This is the next thing to build, before any evacuation.
- The floor is 4,152 bytes: a leaf of 4,096 bytes and the header of
  its fragment.
- Steps 1 to 3 are built first. Whether admission by size (step 4)
  is wanted is decided after they have run on the mount.
- The leaf size stays open: the work is built and measured at all
  three sizes, and the default is chosen after that.

Decided by the author after the run on the mount, 2026-12-13:

- Admission by size (step 4) is not built now.
- The allocator scatters the pieces of a file, because it chooses a
  free block by size. A variant that chooses by address, the first
  block that fits from the end of the chain on, is to be built and
  measured beside the present one in the trial on 1 GB, for the
  space written and for the distances between extents.
- The leaf size stays open until that is settled.

Decided by the author on the trial of three choices, 2026-12-13
(section 5, "The nearest free block, as built"): the allocator takes
the nearest small free block that holds the block, and a large one
only where no small one does. By address alone it gave up most of
what fitting gained at the two larger leaf sizes.

Decided by the author after the run of that allocator on the mount,
2026-12-13: the default leaf is 16,384 bytes (section 5, "The
default leaf, as built").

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
  free (discard). It now can (section 5, "Discard, as built"): a
  pass tells a disk that is a `Discarder` of the free blocks it
  lists, and a regular file is one. On the mount, on a file, it
  saved 16 % of what the file system held over the ten phases and
  30 to 48 % where the disk had room, at 0.06 to 0.12 s for a
  pass that frees a gigabyte. Not built: a block device. Not measured: what
  a discard costs a device. Not decided: whether it is the
  default.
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
  more than any policy. Measured (section 5, "The whole run"): SQLite
  with a sync at each commit has a write amplification of 7.06 at
  leaves of 57,344 bytes, 3.21 at 16,384 and 1.96 at 4,096; files
  written whole are at 1.01 at every size. What a small leaf costs
  elsewhere, measured on a full disk of 8 GB (section 5, "The long
  run"): a pass of the collector takes 1.25 s at 4,096 bytes and
  0.40 s at 57,344, and its lists 11.8 MB and 3.9 MB; a reader pays
  nothing that shows. The author has chosen 16,384 bytes for the
  default (section 5, "The default leaf, as built"). Part of the
  3.21 was a fault, now removed: a write that began where a leaf
  ended wrote that leaf again (section 5, "The leaf before a write,
  as built, and the trial of the cut"). On the mount the default
  leaf is then at 2.73, leaves of 4,096 bytes at 1.56 and leaves of
  57,344 at 6.85. What is
  left of the question: whether an overwrite should cut the leaves
  at its bounds, so that a file overwritten in pages comes to have
  leaves of a page. In the same replay that brings the default
  leaf to 1.63, with the database in 2.6 times as many leaves. A
  second trial (section 5, "The cut, tried again") finds a rule
  that does as much and leaves a file rewritten without syncs in
  full leaves: 1.64 for SQLite with a journal and 1.40 with a
  write-ahead log, with the database in 2.2 times as many leaves.
  When the leaves are cut, the index node of 8,192 bytes is the
  larger part of what a small durable write costs in a large file.
  The author chose that rule on 2026-12-17, and it is built
  (section 5, "The cut, as built"). On the mount the whole run
  then has SQLite at 1.65 at the default leaf, 2.09 at 57,344
  bytes and 1.57 at 4,096, and no other phase changed. What is
  left above SQLite's own bytes is measured (section 5, "What
  SQLite still costs, and the size of the index node"): at the
  default leaf two fifths of it are index nodes, a third the
  journal's first leaf, written again for 12 bytes, and a fifth
  leaves cut for the first time. The last two have no remedy
  within the format. Proposed for the first: an index node
  smaller than 8,192 bytes; in replays one of 1,024 brings SQLite
  from 1.64 to 1.46 and a durable page in a file of 64 MB from
  3.24 to 1.64. navafs has `-node` for it. On the mount, with
  nodes of 1,024 bytes, SQLite is at 1.47 at the default leaf,
  1.97 at 57,344 bytes and 1.21 at 4,096; no other phase changed,
  a pass of the collector takes what it took, and a file of 230 MB
  that nothing has cached is read in order 5 to 9 % more slowly.
  The author chose 1,024 bytes for the default on 2026-12-18, and
  it is built. Not measured: a reading in order on a hard disk.
  One more case was measured and had a remedy (section 5, "The
  append after a sync, a trial"): an append joined a committed last
  leaf and wrote it again. In a trial, with a rule that leaves
  such a leaf of 4,096 bytes or more alone, records appended with
  a sync at every eighth are at 1.68 where 3.83 at the default
  leaf, and at 1.73 where 10.17 at 57,344 bytes. The rule is
  built ("The append after a sync, as built"). On the mount
  SQLite is then at 1.45 and 1.82 at the two larger leaves, and
  files written beside a program that syncs gain as well, in 2 to
  4.7 % more leaves. Not measured: an appending program other
  than SQLite; what more and smaller leaves do on a full disk;
  and whether a tree written beside a program that syncs is read
  more slowly, of which the one run has one reading a size, 5 to
  32 % longer, with 12 % longer where the tree did not change.
- **Read locality** under hole reuse, on hard disks above all.
  Measured in part (section 5, "The second run" and "The long run"):
  files written into freed space are in 1.00 to 1.48 pieces on a
  disk of 2 GB and in 1.00 to 1.05 on one of 8 GB, a few of them
  with the pieces far apart. Both disks were freed a whole copy of
  the tree at a time. The `holes` phase makes a disk whose free
  space is in small holes among live data: on the mount, at leaves
  of 57,344 bytes, a file written into the holes lay in 10 pieces,
  as one written beside three other writers does (section 5, "The
  run with the holes phase"). What the pieces cost a reader is
  measured on NVMe only: the tree written beside other writers
  takes 3 to 12 % longer to read than the tree written alone, for
  twice the bytes read from the disk.
- **A full disk whose free space is in small holes** (section 5,
  "The trial of the holes phase", "The run with the holes phase").
  The store came to refuse every write, a removal among them, until
  it restarted. That is corrected: a write is let in only for room
  that the free blocks are sure to have ("The room in free blocks,
  as built"), and on the mount the corrected store did not stick
  ("The run of the corrected store"). What stays open: of the space
  removed, 60 % came back at leaves of 4,096 bytes and 16 % at
  57,344; the rest waits in gaps too small to list until its
  neighbours die, a fifth to two fifths of the disk. The allocator
  now fits blocks to gaps of 4,152 bytes and more (section 5,
  "Blocks fitted to gaps, as built"): in a trial on 1 GB, 71 % of
  the space came back at leaves of 4,096 bytes where 61 % did, and
  20 % at 57,344 where 11 % did; on the mount, 70 % where 60 and
  21 % where 16, with the pieces of a file farther apart; the
  choice of the nearest free block ("The nearest free block, as
  built") puts them together again, in a trial and on the mount,
  and writes as much. What is left waits for admission by size (section
  7, "Blocks fitted to gaps", step 4), which the author has decided
  not to build now; for evacuation (section 7), which the author
  decided on 2026-12-18 not to build now; or for a smaller
  free block. At leaves of 4,096 bytes the smallest free
  block was 8,288 bytes while an index node could be 8,192;
  in one trial with index nodes of 4,096 bytes a quarter more of the
  space removed was written again ("The room in free blocks, as
  built"). With the default node of 1,024 bytes it holds a leaf
  (section 5, "What SQLite still costs, and the size of the index
  node").
- **The cost of a refused write.** On a full disk of 8 GB each
  write that was refused took 21 to 28 ms, against 4 to 7 ms on
  2 GB (section 5, "The long run"). The cause was the commit, which
  visited every held root; it no longer does ("The commit beside
  held roots, as built"). On the mount, on 2 GB, a refused write
  now takes 0.3 to 1.5 ms ("The run with the holes phase", "The run
  of the corrected store"). All of that was passes of the collector
  that found nothing, run after a commit had already made the room.
  The store no longer runs them ("The pass that a commit makes
  needless, as built"): in a trial on 1 GB a refused write
  takes 0.1 to 0.2 ms where it took 1.5 to 2.5, and on the mount, on
  2 GB, 0.2 to 0.4 ms where it took 0.7 to 1.5. What is left is 13
  to 15 passes that a write or a commit waited for. Which writes
  is now known (section 5, "The passes of a full disk that takes
  small changes"): those larger than the margin of room that a full
  disk keeps above the reserve, each after smaller changes got in.
  One run on the mount made 334 such passes in a filling, 22.7 s
  of its 55. To skip a pass that a commit of small changes sets
  off would refuse, now and then, a write that the pass would have
  let in. **Decided: the store stays as it is.**
  It is not measured on a disk of 8 GB.
- **The request that had no answer.** One run on the mount hung:
  tar waited for an answer to a 9P request, and the server had no
  request in hand (section 5, "The request that had no answer").
  Whether the kernel, ninep or navafs lost it is not known. navafs
  now counts its requests and serves its stacks, to tell at the
  next hang. The three runs after it did not hang.
- **The free space after a removal.** Once the `full` phase had
  removed everything from a full disk of 2 GB, the store reported
  12 to 16 MB free and nothing available (section 5, "The pass that
  a commit makes needless, as built"). statfs now has the store
  look for the space where the room is below the low-water mark
  ("The space after a removal, as built"). What stays open: above
  the mark the figure is as late as it was; and whoever asks on a
  low disk under change pays a commit and a pass each time, which
  no workload has measured.
- **The checkpoint** of step 2 is built (section 5, "The chain, the
  root table and the hold rule, as built"). Of what it was to hold,
  the format version is in the segment header, the named roots are
  in the root table, and the free space is a list in each segment.
  Not built: a tip for each log, which waits for several logs, and
  the commit number (section 10, step 2).
- **Step 5's splice between files** would let files share subtrees. It
  would weaken the rule that a file stays in one log, and any rule that
  assumes one parent per block.

## 9. Evidence required before deciding

Candidate workloads, most realistic first:

1. **A real file system on navawi.** Either navafs over 9P driven by
   real programs (unpack and build a source tree, git operations,
   SQLite); or navawi as a block device under ext4 or XFS, which needs
   the NBD front end of step 6. Both are practical on Linux: the
   kernel's 9P client can mount navafs over 9P2000.L. The first is
   done (`workloads/`; section 5, "The whole run").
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

The workloads before the mount could not test the several-logs design.
They had one large file, or files written whole and one at a time. That
design needs traces with concurrent writers. The `writers` phase of
`workloads/` has four writers at once. The whole run gives what they
cost in bytes written (section 5), not how their files lie on the
disk, which is what several logs would change. The extents of files
tell that (section 5, "The second run"): with one log, a file of
several leaves written beside other writers is in 6 to 10 pieces,
each of one write or one leaf. The gaps between the pieces tell what
cut them (section 5, "The long run"): at leaves of 4,096 bytes, the
other writers' data in 96 of 100.

## 10. Next steps

The order, revised after a review of this note and confirmed by the
author on 2026-12-09.

1. Mount navafs with the Linux kernel's client and drive it with real
   programs. Run each workload at several leaf sizes
   (`Maxdatablocksz`): rewriting a 57 KB leaf for a small change may
   cost more than any cleaner (section 6). **Done (section 5, "The
   whole run"): seven phases at three leaf sizes, on a disk of 2 GB.
   The leaf size is the largest cost found: SQLite's write
   amplification is 7.06 at 57 KB and 1.96 at 4 KB. A second run
   measured the extents of files and read the tree back (section 5,
   "The second run"), and a third, on 8 GB, the gaps between the
   extents and what a reading reads ("The long run").**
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
   **Built (section 5). Measured through the mount on files of
   2 GB and 8 GB (section 5, "The whole run", "The long run").
   Neither is a steady state: the workloads free a whole copy of the
   tree at a time, and no disk came to have its free space in small
   holes. The `holes` phase makes such a disk, and has run on the
   mount ("The run with the holes phase"): a fifth to two thirds of
   what was removed could be written again, slowly, and the store
   stuck. With the correction ("The room in free blocks, as built")
   it did not stick ("The run of the corrected store"), and a sixth
   to three fifths was written again.**
6. Decide, from those measurements, whether to build several logs and
   how much of evacuation. **The gaps of a disk of small holes are
   measured (section 5, "The sizes of the gaps"). The author has
   decided to fit blocks to gaps before any evacuation (section 7,
   "Blocks fitted to gaps"): the sweep lists smaller gaps and the
   allocator fits blocks to them, with the room that is promised
   left as it is. That is built (section 5, "Blocks fitted to gaps,
   as built"), and has run on the mount: it writes what the model
   said, and scatters the pieces of a file. Admission by size is
   not built now. An allocator that chooses by place is built
   (section 5, "The nearest free block, as built") and has run on
   the mount: it writes as much, and the pieces of a file lie
   together again. The default leaf is then chosen: 16,384 bytes
   (section 5, "The default leaf, as built"). For the decision on
   evacuation, the `holes` phase now repeats its removal and filling
   (section 5, "The rounds of the holes phase, as built"), and has
   run on the mount: what the first round leaves unused comes back
   as its neighbours die, and after five rounds the full disk holds
   89 to 93 % of its size in files at every leaf size. That is for
   copies that die whole. For a disk where single files die among
   files that stay, the `thin` phase is written (section 5, "The
   thin phase, as built"). In a trial on 1 GB such a disk holds 76
   to 89 % of its size in files after five rounds, and at two of
   the three leaf sizes it had not settled. On the mount, on 2 GB,
   it holds 94, 90 and 83 % after five rounds at 4,096, 16,384 and
   57,344 bytes. At the default leaf single deaths cost 33 MB of
   2,048 more than whole ones and the disk has all but settled; at
   57,344 bytes they cost 117 MB and it still loses 15 to 19 MB a
   round. One run of the phase hung ("The request that had no
   answer"). What such a disk holds in small free blocks that took
   nothing is now counted ("The small free blocks of a full disk"):
   on the mount 0.1, 6 and 14 % of the disk, beside 3, 2 and 1 % in
   gaps too small to list; what the full disk loses in files from
   round to round, it gains in small free blocks. Why they take
   nothing is measured in a trial ("Why the small free blocks take
   nothing"): at the default leaf three fifths are ends of free
   blocks that the allocator drops, and a quarter are blocks that
   it held and passed over. The allocator now keeps those ends
   ("The ends that the chain leaves, as built"): in a trial two in
   five take a later block, and the full disk holds 1.3 to 1.4 %
   more of its size in files at the two larger leaf sizes. On the
   mount, in one run, it holds 0.5 and 0.9 % more, and the small
   free blocks still hold 5.5 and 13 % of the disk. Fifteen rounds
   at the default leaf ("Fifteen rounds of the thin phase") do not
   settle: after the fifth the disk loses 3 MB a round and holds
   89.3 % in files at the end. The phase left the directories of
   every copy on the disk, more of them than files by then. It now
   removes those that a round empties; in a trial on 1 GB the disk
   then settles after three rounds at 85 to 86 % in files, and as
   the phase was it goes on losing. On the mount the changed phase
   settles too: 1,848 to 1,852 MB in files from the seventh round
   to the fifteenth, 90 % of the disk, with 6 % in small free
   blocks and 2 % in gaps too small to list. Decided by the
   author on 2026-12-18: evacuation is not built now. It would
   work for those 8 % of a full disk, and the segments it would
   empty are half live (section 5, "The sizes of the gaps").
   Several logs stay as section 7 has them: decided in outline,
   and not built.**

With that, every step of this section is done or decided. What is
open is in section 8.

## 11. Files and sources

### In this tree

| Path | Content |
|---|---|
| `crash_test.go`, `disk_test.go`, `navawi_test.go` | The tests of steps 1 and 4, and of the configurations that `OpenDisk` refuses |
| `entries_test.go` | The tests of entry leaves |
| `format_test.go` | The tests of the block ID, the alignment and the format version |
| `mark.go`, `mark_test.go` | The mark, with the limit on its memory, and its tests |
| `segment.go`, `chain_test.go` | The segments, their free lists, the allocator, the chain of fragments and the checkpoint; the tests of the chain |
| `roots.go`, `roots_test.go` | The root table and `Ref`, and their tests |
| `hold_test.go` | The tests of the hold rule |
| `sweep.go`, `sweep_test.go` | The collector's pass and sweep, and the tests of the free lists, the allocator and the reuse of space |
| `full_test.go` | The tests of a full disk: what is refused, what goes on, when the store looks for room, and what `Space` reports |
| `background_test.go` | The tests of the pass in the background: when it begins, who waits for it, how it stops and fails |
| `counters.go`, `counters_test.go` | The store's counters, for measurements, and their tests |
| `leafend_test.go` | The tests of writes that begin where a leaf ends |
| `cut_test.go` | The tests of the cut: what a write that replaces bytes leaves of the leaves at its bounds, and what a write at the end of the file leaves of a committed last leaf |
| `node_test.go` | A disk written with one limit on its index nodes and opened with another |
| `filedisk_linux.go`, `filedisk_other.go` | A file as a `Disk`: on Linux a regular file discards, by holes |
| `discard_test.go`, `filedisk_linux_test.go` | The tests of discard: what a pass tells the disk and when, and a file that gives blocks back |
| `path_test.go` | The offsets that a path holds after a step and after a seek, and the levels of a file that a write leaves shorter |
| `workloads/` | The scripts for the kernel mount: `run.sh` runs the phases at each leaf size, `report.py` makes the tables, `README.md` has the particulars |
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
