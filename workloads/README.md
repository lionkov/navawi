# Workloads for the kernel mount

These scripts carry out step 1 of the plan in `docs/forward.md`: mount
navafs with the Linux kernel's 9P client, drive it with real programs
at several leaf sizes, and collect the figures on which the open
thresholds wait.

The whole of it has run on the author's mount: seven phases at leaves
of 4,096, 16,384 and 57,344 bytes, with `cache=none`, in about 19
minutes for each leaf size (`docs/forward.md`, section 5, "The whole
run"). `sqlite` fails with `cache=mmap` and `cache=loose` ("What to look
out for", below). The mount options are composed from the kernel's
documentation of them, `Documentation/filesystems/9p.rst`.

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
each. It then unmounts, stops the server, and removes the disk file.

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
| `CACHE` | `none` | The client's cache mode: `none` or `readahead` |
| `MSIZE` | the kernel's default | The client's message size |
| `NAVAFS_FLAGS` | none | More flags for navafs: `-reserve`, `-lowwater`, `-markmem`, in bytes |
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
| `sqlite` | 2,000 transactions of inserts and 2,000 of updates, each synced | Small writes in place, each made durable |
| `churn` | Unpacks the tree `ROUNDS` times, removing each copy when the next is in place | Reuse of freed space; passes of the collector |
| `writers` | Two unpacks, the database, and a loop of copies and removals, at once | Several writers |
| `full` | Fills the disk until a write is refused, removes half, fills it again | What is refused, who waits, and for how long |

`sqlite.py` uses a rollback journal. `JOURNAL=wal` picks the
write-ahead log, which maps a file shared and writable and so needs a
cache mode that allows it.

## What the report shows

`report.py` prints, for each leaf size, a row for each phase with the
figures named at the top of the script, and then the write
amplification of each phase side by side for the leaf sizes.

How they bear on what is open:

- **The leaf size.** Write amplification in `sqlite` and `git`
  against the leaf size shows what rewriting a whole leaf for a small
  change costs. The index and entry shares show what the tree itself
  costs.
- **The reserve.** In `full`, refusals of writes that do not lengthen
  a file would show a reserve too small. The script does not tell them
  from refusals of longer files: look at what failed in its output.
- **The low-water mark and the rule of the half.** `passes` gives the
  passes and how many began in the background; `waits` gives the
  writes that had to look for room themselves, and for how long. Many
  waits beside few background passes say the mark is too low.
  `NAVAFS_FLAGS="-lowwater N"` varies it.
- **The smallest free block.** The line for the last pass gives the
  megabytes in gaps too small to list.
- **The mark.** The same line gives its time, its reads, the memory
  of its lists, and the lists it dropped.

The raw statistics are JSON, one file for each phase, as
`/navafs/stats` on the server's statistics port gives them: the
settings, the space, the store's counters (`Counters` in
`counters.go`), and the clients' writes, reads and syncs.

## What to look out for

The first two items are what the runs showed. The rest are guesses.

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
