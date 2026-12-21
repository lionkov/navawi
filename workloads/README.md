# Workloads for the kernel mount

These scripts carry out step 1 of the plan in `docs/forward.md`: mount
navafs with the Linux kernel's 9P client, drive it with real programs
at several leaf sizes, and collect the figures on which the open
thresholds wait.

The nine phases other than `thin` have run on the author's mount, at leaves of 4,096,
16,384 and 57,344 bytes, with `cache=none`: in 17 to 20 minutes for
each leaf size on a disk of 2 GB, and in 70 minutes on one of 8 GB
with `ROUNDS=40` and `COMMITS=1000` (`docs/forward.md`, section 5,
"The whole run", "The second run" and "The long run"). `read`, `full`
and `holes` ran by themselves in 12 to 33 minutes a leaf size ("The
run with the holes phase"); that run left the store stuck at two leaf
sizes. The store has since been changed to prevent it, and `full` and
`holes` then ran in 9 to 14 minutes a leaf size without sticking
("The run of the corrected store"). `full` ran once more, in 5
minutes a leaf size, for a change that spares a full disk two
thirds of its passes of the collector ("The pass that a commit
makes needless, as built"), and again for statfs after a removal
("The space after a removal, as built"). `full` and `holes` ran
again, in 9 to 13 minutes a leaf size, for the allocator that fits
blocks to gaps ("Blocks fitted to gaps, as built"), and once more,
in 9 to 13 minutes, for the allocator that takes the nearest free
block ("The nearest free block, as built"). `holes` alone ran with
five rounds, in 13 to 22 minutes a leaf size ("The rounds of the
holes phase, as built"). `thin` has run its five rounds twice, in
26 to 34 minutes a leaf size ("The thin phase, as built" and "The
small free blocks of a full disk"), and a third time, in 27 to 33
minutes, for the allocator that keeps the ends of free blocks ("The
ends that the chain leaves, as built"), and twice for fifteen rounds
at leaves of 16,384 bytes, in 94 and 88 minutes, the second time
with the removal of emptied directories ("Fifteen rounds of the
thin phase"); an earlier run of it hung in
the fifth round at leaves of 4,096 bytes ("A run that hangs",
below). The ten phases have run together three times, on a disk of
2 GB: in 44 to 59 minutes a leaf size ("The cut, as built"), in 42
to 62 minutes with index nodes of 1,024 bytes ("What SQLite still
costs, and the size of the index node"), and in 42 to 61 minutes
with the rule for appends ("The append after a sync, as built").
They ran twice more at the default leaf alone, in 48 and 46
minutes, without `-discard` and with it ("Discard, as built").
`sqlite` fails with
`cache=mmap` and `cache=loose` ("What to look out for", below). The
mount options are composed from the kernel's documentation of them,
`Documentation/filesystems/9p.rst`.

## What it needs

- Linux with the `9p` and `9pnet` modules (`modprobe 9p`), and `sudo`
  for `mount` and `umount`. Nothing else runs as root. The script asks
  for the password once, at its start, and renews sudo's record of it
  each minute until it ends (`sudo -n -v`); otherwise sudo would ask
  again at each umount, a leaf size taking longer than sudo remembers.
- Go, git, python3 with its `sqlite3` module, tar and curl.
- Disk space under `OUT` for the store's disk file, `DISKMB`, and a tar
  file of the source tree.

## Running it

```
workloads/run.sh
python3 workloads/report.py navafs-runs/<date>
```

For each leaf size the script formats a disk file, starts navafs on it,
mounts it, runs the phases, and saves the server's statistics after
each. Some phases also ask the server how the files they wrote lie on
the disk (`/navafs/extents?path=...`), before they remove them; a
measurement that fails is reported and left out, and the run goes
on. Before the `read` phase the script copies the packed tree onto
the mount as one large file, writes a copy of the tree beside three
other writers, unmounts, has the kernel drop the disk file from the
machine's memory (`dd iflag=nocache`), and starts navafs anew, so that
the phase reads from the device with nothing in the server's caches.
The phase removes the large file and the copy when it has read them.
Before the `holes` phase the script fills the disk with copies of the
tree written two at once and removes one of each two; the statistics
of that are saved under the name `pairs`. The phase then fills the
disk again, and that is the first of its `CYCLES` rounds: each round
after it removes every other copy on the disk, in the order in which
they were written, and fills the disk again. Before the `thin` phase
the script fills the disk with copies written one after another; the
statistics of that are saved under the name `copies`. Each of the
phase's `CYCLES` rounds then removes half of the files on the disk,
chosen at random among all the copies, with the directories that
this leaves empty, and fills the disk again.
`holes` and `thin` are the last phases because `holes` has left the
store stuck ("What to look out for", below).
At the end the script unmounts, stops the server, and removes the disk
file.

What it runs to mount, with the defaults:

```
navafs -disk DISK -addr 127.0.0.1:5640 -stats 127.0.0.1:6060 -leaf LEAF
sudo mount -t 9p -o trans=tcp,port=5640,version=9p2000.L,access=user,cache=none 127.0.0.1 /mnt/navafs
```

Settings, in the environment:

| Name | Default | Meaning |
|---|---|---|
| `OUT` | `navafs-runs/<date>` | Where the results go |
| `MNT` | `/mnt/navafs` | The mount point |
| `LEAVES` | `4096 16384 57344` | The leaf sizes, `Maxdatablocksz`; 4096 to 65535 |
| `DISKMB` | `2048` | The size of the store's disk |
| `PHASES` | all, in the order below | The phases to run |
| `TREE` | `go env GOROOT` | A source tree with a Go toolchain in `bin/`; it may be read-only |
| `REPO` | this repository | A git repository whose history is replayed |
| `COMMITS` | `200` | The most commits of it to check out |
| `ROUNDS` | `6` | Rounds of the `churn` phase |
| `CYCLES` | `5` | Rounds of the `holes` and `thin` phases: removals, each with its filling |
| `CACHE` | `none` | The client's cache mode: `none` or `readahead` |
| `MSIZE` | the kernel's default | The client's message size |
| `NAVAFS_FLAGS` | none | More flags for navafs: `-node`, the largest index node, and `-reserve`, `-lowwater`, `-markmem`, all in bytes; `-discard`, to have the collector punch holes in the disk file where it frees space |
| `TRACE` | unset | Have navafs log every 9P message, in `navafs.log`; for a short run only |
| `NOMOUNT` | unset | Run in a plain directory, to check the script |

This repository has fewer than a hundred commits. For the `git` phase
to mean anything, give `REPO` a repository with years of history.

## The phases

| Phase | What it does | What it stands for |
|---|---|---|
| `unpack` | Unpacks the source tree | Many small files written once |
| `build` | Compiles Go's standard library with the copy's toolchain, its build cache on the mount | A build: reads, and small files written once |
| `git` | Clones `REPO`, checks out its commits oldest first, runs `git fsck` | Years of creations, rewrites and removals |
| `read` | Reads back, from a server just started: the tree written alone, file by file; the packed tree, a file of some 240 MB, in one piece; and a copy of the tree written beside three other writers, file by file | What reading costs at each leaf size, and what a file in pieces costs its reader |
| `sqlite` | 2,000 transactions of inserts and 2,000 of updates, each synced | Small writes in place, each made durable |
| `churn` | Unpacks the tree `ROUNDS` times, removing each copy when the next is in place | Reuse of freed space; passes of the collector |
| `writers` | Two unpacks, the database, and a loop of copies and removals, at once | Several writers |
| `full` | Fills the disk until a write is refused, removes half, fills it again, removes all, and asks statfs | What is refused, who waits, and for how long; whether the space of what was removed is reported |
| `holes` | Fills the disk again, after `pairs` has left its free space in small pieces among live data; then `CYCLES` - 1 times removes every other copy on the disk and fills it again | Reuse of space that no whole segment gives back; what the collector cannot list; whether a disk that is filled and half emptied again and again goes on holding as much |
| `thin` | After `copies` has filled the disk, `CYCLES` times removes half of the files on it, chosen at random, and the directories left empty, and fills it again | The same where single files die among files that stay, so that the neighbours of a hole live on |

`sqlite.py` uses a rollback journal. `JOURNAL=wal` picks the
write-ahead log, which maps a file shared and writable and so needs a
cache mode that allows it.

## What the report shows

`report.py` prints, for each leaf size, a row for each phase with the
figures named at the top of the script; what the file system held
for the store's disk file in each phase; how the files lie on the
disk, and how far apart their pieces are; and each reading of the
`read` phase, with its speed, the blocks that the store's cache did
not have, and what the store read from the disk for them. It ends
with the write amplification, the mean extent and the figures of
reading side by side for the leaf sizes.

The extents are measured of the same tree in six places: unpacked
alone on an empty disk (`unpack`), into space that the collector freed
(`churn`), beside three other writers (`writers-a`, `writers-b`, and
`beside`, the copy that the `read` phase reads), on a disk filled once
already (`full`), into the pieces that `pairs` left (`holes`) and those
that each later round of that phase left (`holes-2` and on, the first
copy that the round wrote), and into the holes of single files that
each round of `thin` left (`thin-1` and on). The
others are the build
cache, which several compilers write at once (`build`), the repository
(`git`), the database (`sqlite`, `writers-db`), and the copy made
beside the other writers (`writers-copy`). An extent is a run of a
file's leaves, in the file's order, with nothing between them but
index nodes of the same file; it never crosses from one fragment into
the next. If every file lay in one piece the mean extent would be the
mean file.

A count of extents does not say what ended them. The table "next
extent" does: for each extent that another of its file follows, how
many bytes lie between the two. The header of a fragment alone is 40
bytes, in the column `< 64 B`; a commit made while the file was being
written adds the blocks of the directories it wrote; another writer's
data is as large as that writer's writes; and `back` is a next extent
that lies before, as when a leaf is rewritten or a hole is filled. The
large file of the `read` phase (`big`), written alone, shows what the
ends of fragments look like.

How they bear on what is open:

- **The leaf size.** Write amplification in `sqlite` and `git`
  against the leaf size shows what rewriting a whole leaf for a small
  change costs. The index and entry shares show what the tree itself
  costs. The `read` phase shows what the leaf size costs a reader.
  The script has the kernel drop the disk file from memory before the
  phase, so the times include the device that holds the file.
- **Several logs.** The mean extent of `writers-a` and `writers-b`
  against that of `unpack` shows how far writers at once break up
  each other's files. Several logs would prevent the breaks with
  another writer's data between, not those that a commit makes: the
  gaps tell the two apart. The readings `tree` and `beside` are of
  the same files, written alone and beside other writers: the
  difference is what the pieces cost a reader.
- **Reuse of freed space.** The mean extent of `churn` and `full`
  against that of `unpack` shows what writing into holes does to
  the files. Those two phases free whole copies of the tree, and so
  whole segments. `holes` frees one of each two copies whose blocks
  lie among each other, and the table of its rounds, under that of
  the phases, tells how much could be written where so much was
  removed. The rest waits for neighbours to die, or for evacuation.
  The later rounds show which: there half of the copies on the disk
  die in each round, the neighbours of what was left unused among
  them, and the column `held MB` tells whether the full disk goes on
  holding as much.
- **Small free blocks.** The store lists free blocks from 4,152
  bytes and puts each block into the nearest that holds it, a small
  one before a large; it promises room only in those that hold any
  block, the large ones (`docs/forward.md`, section 5, "Blocks
  fitted to gaps, as built" and "The nearest free block, as built").
  The column `small MB` gives the bytes of the fragments that went
  into small free blocks, and the tables of the rounds of `holes` and
  `thin` how much of each round's writing did. The same table gives the
  megabytes that the store knows to lie in the small free blocks of
  the full disk, which took nothing (`small free MB`;
  `docs/forward.md`, section 5, "The small free blocks of a full
  disk"), and the
  megabytes that the last pass on the full disk found in gaps too
  small to list; the
  line for the last pass of the run gives the same after `full`,
  with what the pass listed in small free blocks. The megabytes
  that the full disk still had free, beyond the reserve, are what
  the store would not promise: a write is let in only for room that
  the large free blocks are sure to have, and each is counted for
  one smallest large block less than its size.
- **The reserve.** In `full`, refusals of writes that do not lengthen
  a file would show a reserve too small. The script does not tell them
  from refusals of longer files: look at what failed in its output.
- **The space after a removal.** The last line that `full` prints
  is what statfs reports once everything is removed: the blocks free
  and available, of the disk's. All but a few segments should be
  free. Before statfs had the store look for that space, a disk of
  2 GB reported 16 MB free and none available (`docs/forward.md`,
  section 5, "The space after a removal, as built"). The statistics
  saved after the phase include the pass that statfs ran.
- **The low-water mark and the rule of the half.** `passes` gives the
  passes and how many began in the background; `waits` gives the
  writes that had to look for room themselves, and for how long. Many
  waits beside few background passes say the mark is too low.
  `NAVAFS_FLAGS="-lowwater N"` varies it.
- **The mark.** The same line gives its time, its reads, the memory
  of its lists, and the lists it dropped.
- **Discard.** The disk file is sparse, and the file system holds
  for it what the store has written. With `NAVAFS_FLAGS="-discard"`
  the collector punches holes where it frees space
  (`docs/forward.md`, section 5, "Discard, as built"). The script
  reads what the file system holds for the file (`stat`) every
  second and at the end of each phase, and the table `disk file`
  gives the mean, the most and the last of each phase, with the
  bytes of which the collector told the disk. Two runs, one with
  the flag and one without, show what it saves; `pass s` and `secs`
  of the same two runs show what it costs. The head of each table
  says whether the store discarded. The file system under `OUT`
  must make holes, as ext4 does; where it does not, navafs says in
  `navafs.log` that the disk cannot be told, and discards nothing.

The raw statistics are JSON, one file for each phase, as
`/navafs/stats` on the server's statistics port gives them: the
settings, the space, the store's counters (`Counters` in
`counters.go`), the clients' writes, reads and syncs, and the 9P
requests that the server began and answered, with their bytes. The
samples of the disk file are in `disk-held`, a line for each: the
time in seconds, the bytes, and, in the line taken at the end of a
phase, the phase's name.

## What to look out for

The first three items are what the runs showed, and the fourth what
a trial without the mount showed. The rest are guesses.

- **Ownership.** navafs checks no permissions, but the kernel checks
  the owner and mode that navafs reports, and navafs makes a file the
  property of the user of the attach it was made over. With
  `access=user` the kernel attaches once for each user, by number, so
  new files are their maker's. navafs finds that user in the password
  file of its own machine, and refuses the attach of a number it does
  not find there. The first run used `access=any`, under which the
  kernel makes one attach, as `nobody`, for everyone; `dfltuid` and
  `dfltgid` do not change that under 9P2000.L. Its disk shows `src`
  and the tree's top directory, both owned by `nobody`, and nothing
  inside: tar could not write into the directory it had just made.
  The script now makes a file after mounting and stops if the file
  is not the user's.
- **The cache mode.** `cache=none`, the default here and the
  kernel's, sends every read and write to the server as the program
  makes it, and allows no shared writable mmap. `cache=readahead`
  caches what is read and sends the same writes: in `sqlite` navafs
  saw the same 144,102 writes under both. `cache=mmap` and
  `cache=loose` add a write-back cache, and with it the kernel
  (7.0.0-1025-nvidia) returns wrong data: SQLite writes its first
  two pages, syncs, takes a lock, and reads zeros, for which the
  kernel sends navafs no read. The trace and the disk show that
  navafs held the data and was not asked. Do not measure with those
  two modes on such a kernel. `cache=loose` failed as well, but its
  output was overwritten by the next run, so that it failed in the
  same way is an assumption.
- **A run that hangs.** One run stopped with tar waiting for an
  answer from a server that was idle and had no request in hand
  (`docs/forward.md`, section 5, "The request that had no answer").
  The cause is not known, and the three runs after it did not hang. If a
  run stands still, save three things
  before stopping anything, with the port of the statistics (6060)
  and that of the server (5640):
  `curl http://127.0.0.1:6060/navafs/stats`,
  `curl http://127.0.0.1:6060/navafs/goroutines`, and
  `ss -tni '( sport = :5640 )'`. The part of the note says how to
  read them.
- **A stuck store.** On a full disk whose free space is in small
  holes the store came to refuse every write, the removal of a file
  among them, until it started anew: at two of three leaf sizes on
  the mount (`docs/forward.md`, section 5, "The run with the holes
  phase"). The `holes` phase makes such a disk. The store now lets a
  write in only for room that the free blocks are sure to have ("The
  room in free blocks, as built"), and did not stick at any leaf
  size when the phase ran again ("The run of the corrected store").
  If the phase cannot remove its copies all the same, the script
  says so, makes the file `stuck` beside the statistics, does not
  ask for the commit that would fail, and goes on to the next leaf
  size; the report says that the store was stuck. `thin`, which
  comes after `holes`, then skips itself; another phase put after
  `holes` in `PHASES` would fail.
- **The message size.** No write that the store sees is larger than
  the client's `msize`. The options that the script used are saved in
  `mount-options` beside the statistics.
- **Hard links** are refused by navafs. git and the Go toolchain fall
  back to copies; a program that needs links will fail.
- **A phase that fails** stops the script, which unmounts and stops
  the server on its way out. The statistics of the phases before it
  are kept, with what each phase printed in `<phase>.log`, the
  server's log in `navafs.log`, and the disk file. To see what the
  kernel asked and what navafs answered, run the failing phase alone
  with `TRACE=1`.
