#!/usr/bin/env python3
"""report.py OUT: tables from the statistics that run.sh saved under OUT.

For each leaf size, one row for each phase, from the difference between
the statistics after the phase and those before it:

  secs      the time the phase took
  user MB   the bytes the clients wrote
  disk MB   the bytes the store wrote in fragments
  WA        write amplification, disk over user
  run KB    the mean run of a write: fragment bytes over the times the
            chain went elsewhere than after the fragment, plus one
  index %   the index nodes' share of the bytes of blocks written
  entry %   the share of the leaves of entries: directories, the super,
            the root table
  frags     fragments written
  small MB  the bytes of the fragments that went into small free blocks:
            those that hold some blocks and not the largest, in which
            the store promises no room
  syncs     the clients' requests to make the file system durable
  passes    passes of the collector, and how many began in the background
  pass s    the time they took
  gain MB   the bytes they added to the free lists
  waits     writes that found no room and looked for it, and how long
  refused   writes refused for want of room
  free MB   free space at the end of the phase

A phase named restart is not a phase: the server started anew there, for
the read phase, and its counters with it. The phase named pairs is what
the holes phase begins from: the disk filled with copies of the tree
written two at once, and one of each two removed. The holes phase is
several rounds, each a removal and a filling of the disk; its row is of
all of them. Under the table, a row for each round, of its filling:

  removed   the bytes of the files removed before it
  written   the bytes the clients wrote into the room of what was removed
  %         the second over the first
  small MB  the bytes of the fragments that went into small free blocks
  secs, MB/s
            the time of the filling, and the bytes written over it
  waited s  how long writes that found no room looked for it
  passes    passes of the collector
  held MB   the bytes of the files on the full disk
  free MB   the free space of the full disk: its large free blocks
  small free MB
            what the store knows to lie in the small free blocks of the
            full disk, which took nothing; - if the server did not
            report it
  gaps MB   what the last pass on the full disk found in gaps too small
            to list

The phase named copies is what the thin phase begins from: the disk
filled with copies of the tree written one after another. The thin
phase is rounds as well, each the removal of half of the files on the
disk, chosen at random, and a filling; it has the same table of rounds.

Then whether the store was stuck at the end: whether it refused a
removal.

Then the last pass of the run; what the file system held for the disk
file, a row for each phase, from the samples that run.sh took every
second and at the phase's end, if it took them:

  mean MB   the mean of the phase's samples
  most MB   the largest of them
  end MB    the last, taken at the end of the phase
  discard MB
            the bytes of which the collector told the disk in the phase

how the files lie on the disk, from the measurements that the phases
asked for:

  files     files with plain data under the path measured
  MB        the space of their leaves on the disk
  file KB   the mean of that for a file
  ext KB    the mean extent: a run of a file's leaves, in the file's
            order, with only index nodes of the file between them
  ext/file  extents for each file; 1.00 is every file in one piece
  long ...  the same for the files of two leaves or more

where the next extent of a file lies, for the extents that have one:

  ends      extents that another extent of their file follows
  < 64 B    the share of them, in percent, with fewer than 64 bytes to
            the next: the header of a fragment and nothing else
  < 1 KB, < 8 KB, < 64 KB, < 1 MB, farther
            the share with so much between, and no less than the
            column before
  back      the share whose next extent lies before them on the disk

the readings of the read phase:

  MB        the bytes read
  secs      the time the reading took
  MB/s      the first over the second
  blocks    the blocks that the store did not have in its cache
  disk MB   what it read from the disk for them
  reads     in so many reads

and the write amplification, the mean extent and the readings, side by
side for the leaf sizes.
"""
import glob
import json
import os
import sys

MB = 1 << 20
NS = 1e9


def load(leafdir):
    snaps = []
    for path in sorted(glob.glob(os.path.join(leafdir, "[0-9]*-*.json"))):
        name = os.path.basename(path)[:-len(".json")].split("-", 1)[1]
        with open(path) as f:
            snaps.append((name, json.load(f)))
    secs = {}
    try:
        with open(os.path.join(leafdir, "seconds")) as f:
            for line in f:
                name, s = line.split()
                secs[name] = int(s)
    except OSError:
        pass
    return snaps, secs


def ratio(a, b):
    return "%.2f" % (a / b) if b else "-"


# The counters of the store whose growth over a phase the table shows.
KEYS = ["FragmentBytes", "Jumps", "DataBytes", "EntryBytes", "NodeBytes", "Fragments", "Passes",
        "BackgroundPasses", "PassTime", "Gained", "WriteWaits", "WriteWaitTime", "Refused", "FittedBytes",
        "Discarded"]


def deltas(snaps, secs):
    """The growth of the counters over each phase, by the phase's name."""
    out = []
    for (_, a), (name, b) in zip(snaps, snaps[1:]):
        if name == "restart":
            continue
        # A run of a store older than a counter has it as zero.
        d = {key: b["Store"].get(key, 0) - a["Store"].get(key, 0) for key in KEYS}
        d.update(phase=name, secs=secs.get(name, 0), user=b["WrittenBytes"] - a["WrittenBytes"],
                 syncs=b["Syncs"] - a["Syncs"], free=b["Space"]["Free"])
        out.append(d)
    return out


def total(ds):
    """The sum of the phases; the free space is that of the last."""
    t = {key: sum(d[key] for d in ds) for key in KEYS + ["secs", "user", "syncs"]}
    t.update(phase="all", free=ds[-1]["free"])
    return t


def row(d):
    """A phase's line of the table."""
    disk = d["FragmentBytes"]
    blocks = d["DataBytes"] + d["EntryBytes"] + d["NodeBytes"]
    return {
        "phase": d["phase"],
        "secs": d["secs"],
        "user": "%.0f" % (d["user"] / MB),
        "disk": "%.0f" % (disk / MB),
        "wa": ratio(disk, d["user"]),
        "run": "%.0f" % (disk / (d["Jumps"] + 1) / 1024) if disk else "-",
        "index": "%.1f" % (100 * d["NodeBytes"] / blocks) if blocks else "-",
        "entry": "%.1f" % (100 * d["EntryBytes"] / blocks) if blocks else "-",
        "frags": d["Fragments"],
        "small": "%.0f" % (d["FittedBytes"] / MB),
        "syncs": d["syncs"],
        "passes": "%d (%d)" % (d["Passes"], d["BackgroundPasses"]),
        "pass_s": "%.2f" % (d["PassTime"] / NS),
        "gain": "%.0f" % (d["Gained"] / MB),
        "waits": "%d, %.2f s" % (d["WriteWaits"], d["WriteWaitTime"] / NS),
        "refused": d["Refused"],
        "free": "%.0f" % (d["free"] / MB),
    }


def held(leafdir):
    """What the file system held for the disk file: for each phase by its
    name, the samples in bytes, the last of them taken at the phase's
    end. Empty for a run that took no samples."""
    out, samples = {}, []
    try:
        with open(os.path.join(leafdir, "disk-held")) as f:
            for line in f:
                # the time, the bytes and, at the end of a phase, its name
                fields = line.split()
                samples.append(int(fields[1]))
                if len(fields) > 2:
                    out[fields[2]] = samples
                    samples = []
    except OSError:
        pass
    return out


def held_lines(ds, by_phase):
    """The lines of the table of the disk file: one for each phase of ds
    that has samples, and one for all of them."""
    lines, every, told = [], [], 0
    for d in ds:
        samples = by_phase.get(d["phase"])
        if not samples:
            continue
        every += samples
        told += d["Discarded"]
        lines.append((d["phase"], samples, d["Discarded"]))
    if lines:
        lines.append(("all", every, told))
    return [[name, "%.0f" % (sum(samples) / len(samples) / MB), "%.0f" % (max(samples) / MB),
             "%.0f" % (samples[-1] / MB), "%.0f" % (discarded / MB)] for name, samples, discarded in lines]


def layouts(leafdir):
    """The measurements of extents that the phases saved, in their order."""
    out = []
    try:
        with open(os.path.join(leafdir, "layouts")) as f:
            names = f.read().split()
    except OSError:
        return out
    for name in names:
        with open(os.path.join(leafdir, "extents-%s.json" % name)) as f:
            out.append((name, json.load(f)))
    return out


def layout_cells(l):
    if not l["Files"]:
        return [0, "-", "-", "-", "-"]
    return [l["Files"], "%.0f" % (l["Bytes"] / MB), "%.0f" % (l["Bytes"] / l["Files"] / 1024),
            "%.0f" % (l["Bytes"] / l["Extents"] / 1024), "%.2f" % (l["Extents"] / l["Files"])]


# The classes of the gaps between the extents of a file: a title, and the
# most bits of a gap of the class.
GAPS = [("< 64 B", 6), ("< 1 KB", 10), ("< 8 KB", 13), ("< 64 KB", 16), ("< 1 MB", 20), ("farther", 64)]


def gap_cells(e):
    """The extents that have a next one, and the share of each class."""
    gaps = e.get("Gaps") or []
    back = e.get("Back", 0)
    ends = sum(gaps) + back
    if not ends:
        return [0] + ["-"] * (len(GAPS) + 1)
    cells, low = [ends], 0
    for _, bits in GAPS:
        cells.append("%.1f" % (100 * sum(gaps[low:bits + 1]) / ends))
        low = bits + 1
    return cells + ["%.1f" % (100 * back / ends)]


def read_cost(a, b):
    """What the store read between the statistics a and b."""
    d = {key: b["Store"][key] - a["Store"][key] for key in ("BlockHits", "BlockMisses", "DiskReads")}
    d["DiskBytes"] = d["DiskReads"] * b["Config"]["Dcacheblksz"]
    return d


def reads(snaps):
    """What the store read in the read phase, or None if it was not counted."""
    for (_, a), (name, b) in zip(snaps, snaps[1:]):
        if name == "read" and "DiskReads" in b["Store"]:
            return read_cost(a, b)
    return None


def read_times(leafdir, snaps):
    """The readings of the read phase: name, megabytes, seconds, and what
    the store read for it, or None if the statistics were not saved after
    the reading."""
    before = None
    for (_, a), (name, _) in zip(snaps, snaps[1:]):
        if name == "read":
            before = a
    out = []
    try:
        with open(os.path.join(leafdir, "read-times")) as f:
            for line in f:
                name, size, s = line.split()
                cost = None
                try:
                    with open(os.path.join(leafdir, "read-%s.json" % name)) as g:
                        after = json.load(g)
                    cost, before = read_cost(before, after), after
                except OSError:
                    pass
                out.append((name, int(size) / MB, float(s), cost))
    except OSError:
        pass
    return out


def rounds(leafdir, snaps, phase):
    """The rounds of the phase, holes or thin, a line of the table for
    each: the round, then what the docstring of this file lists. Empty if
    the phase did not run."""
    def stats(name):
        with open(os.path.join(leafdir, name)) as f:
            return json.load(f)

    rs = []  # round, bytes removed, seconds, bytes held, statistics before, statistics of the full disk
    try:
        with open(os.path.join(leafdir, "%s-rounds" % phase)) as f:
            for line in f:
                n, removed, secs, held = map(int, line.split())
                rs.append((n, removed, secs, held,
                           stats("%s-before-%d.json" % (phase, n)), stats("%s-filled-%d.json" % (phase, n))))
    except OSError:
        # A run from before the holes phase had rounds: one filling,
        # which began from the statistics saved under the name pairs.
        try:
            with open(os.path.join(leafdir, "holes-removed")) as f:
                removed = int(f.read())
            before = [a for name, a in snaps if name == "pairs"]
            if phase == "holes" and before:
                rs = [(1, removed, None, None, before[0], stats("holes-filled.json"))]
        except (OSError, ValueError):
            pass

    lines = []
    for n, removed, secs, held, a, b in rs:
        d = {key: b["Store"].get(key, 0) - a["Store"].get(key, 0)
             for key in ("FittedBytes", "WriteWaitTime", "Passes")}
        written = b["WrittenBytes"] - a["WrittenBytes"]
        lines.append([
            n, "%.0f" % (removed / MB), "%.0f" % (written / MB),
            "%.0f" % (100 * written / removed) if removed else "-",
            "%.0f" % (d["FittedBytes"] / MB),
            secs if secs is not None else "-", "%.1f" % (written / MB / secs) if secs else "-",
            "%.1f" % (d["WriteWaitTime"] / NS), d["Passes"],
            "%.0f" % (held / MB) if held is not None else "-",
            "%.0f" % (b["Space"]["Free"] / MB),
            "%.0f" % (b["Space"]["Small"] / MB) if "Small" in b["Space"] else "-",
            "%.0f" % (b["Store"]["LastPass"]["Stranded"] / MB),
        ])
    return lines


COLUMNS = [
    ("phase", "phase"), ("secs", "secs"), ("user", "user MB"), ("disk", "disk MB"), ("wa", "WA"),
    ("run", "run KB"), ("index", "index %"), ("entry", "entry %"), ("frags", "frags"), ("small", "small MB"),
    ("syncs", "syncs"),
    ("passes", "passes"), ("pass_s", "pass s"), ("gain", "gain MB"), ("waits", "waits"),
    ("refused", "refused"), ("free", "free MB"),
]


def table(header, lines):
    widths = [max(len(str(x)) for x in col) for col in zip(header, *lines)]
    for line in [header] + lines:
        print("  ".join(str(x).rjust(w) if i else str(x).ljust(w) for i, (x, w) in enumerate(zip(line, widths))))


def main():
    if len(sys.argv) != 2:
        sys.exit(__doc__)
    out = sys.argv[1]
    leafdirs = sorted(glob.glob(os.path.join(out, "leaf-*")), key=lambda p: int(p.rsplit("-", 1)[1]))
    if not leafdirs:
        sys.exit("report.py: no leaf-* directory under %s" % out)

    side = {}  # for the tables side by side: title -> row -> leaf -> cell
    order = {}  # the rows of each, in the order met

    def note(title, name, leaf, cell):
        side.setdefault(title, {}).setdefault(name, {})[leaf] = cell
        if name not in order.setdefault(title, []):
            order[title].append(name)

    for leafdir in leafdirs:
        leaf = int(leafdir.rsplit("-", 1)[1])
        snaps, secs = load(leafdir)
        ds = deltas(snaps, secs)
        if not ds:
            print("leaf %d: no statistics\n" % leaf)
            continue
        conf, space = snaps[-1][1]["Config"], snaps[-1][1]["Space"]
        opts = ""
        try:
            with open(os.path.join(leafdir, "mount-options")) as f:
                opts = "; mounted with " + f.read().strip()
        except OSError:
            pass
        print("leaf %d bytes; index node %d bytes; disk %.0f MB; reserve %.0f MB; the collector starts below %.0f MB%s%s" % (
            conf["Maxdatablocksz"], conf["Maxblocksz"], space["Total"] / MB, conf["Reserve"] / MB, conf["Lowwater"] / MB,
            " and tells the disk of what it frees" if conf.get("Discard") else "", opts))
        lines = []
        for d in ds + [total(ds)]:
            r = row(d)
            lines.append([r[key] for key, _ in COLUMNS])
            note("write amplification", r["phase"], leaf, r["wa"])
        table([title for _, title in COLUMNS], lines)

        ran = False
        for phase in ("holes", "thin"):
            h = rounds(leafdir, snaps, phase)
            if h:
                print()
                table([phase, "removed MB", "written MB", "%", "small MB", "secs", "MB/s", "waited s", "passes",
                       "held MB", "free MB", "small free MB", "gaps MB"], h)
                ran = True
        if ran:
            if os.path.exists(os.path.join(leafdir, "stuck")):
                print("the store was then stuck: it refused a removal")
            print()

        last = snaps[-1][1]
        p = last["Store"]["LastPass"]
        if last["Store"]["Passes"]:
            print("the last pass: %.2f s, %.2f s of it the mark, which read %d blocks, %.1f MB; "
                  "%d live blocks in %d segments, %d segments with none; lists of %.1f MB, %d dropped; "
                  "%d segments swept, %d free blocks listed, %.0f MB in large ones and %.1f MB in small, "
                  "%.1f MB in gaps too small to list" % (
                      p["Time"] / NS, p["MarkTime"] / NS, p["MarkReads"], p["MarkReadBytes"] / MB,
                      p["LiveBlocks"], p["Segments"], p["EmptySegments"], p["MarkMemory"] / MB, p["Dropped"],
                      p["Swept"], p["Blocks"], p["Listed"] / MB, p.get("Small", 0) / MB, p["Stranded"] / MB))

        hs = held_lines(ds, held(leafdir))
        if hs:
            print()
            table(["disk file", "mean MB", "most MB", "end MB", "discard MB"], hs)

        ls = layouts(leafdir)
        if ls:
            print()
            table(["files of", "files", "MB", "file KB", "ext KB", "ext/file",
                   "long", "MB", "file KB", "ext KB", "ext/file"],
                  [[name] + layout_cells(e["All"]) + layout_cells(e["Long"]) for name, e in ls])
            for name, e in ls:
                note("mean extent, KB", name, leaf, layout_cells(e["All"])[3])
            if any("Gaps" in e for _, e in ls):
                print()
                table(["next extent", "ends"] + [title for title, _ in GAPS] + ["back"],
                      [[name] + gap_cells(e) for name, e in ls])

        rs = read_times(leafdir, snaps)
        if rs and all(cost for _, _, _, cost in rs):
            print()
            table(["read back", "MB", "secs", "MB/s", "blocks", "disk MB", "reads"],
                  [[name, "%.0f" % mb, "%.1f" % s, "%.1f" % (mb / s), cost["BlockMisses"],
                    "%.0f" % (cost["DiskBytes"] / MB), cost["DiskReads"]] for name, mb, s, cost in rs])
            for name, mb, s, cost in rs:
                note("read back", "%s, MB/s" % name, leaf, "%.1f" % (mb / s))
            for name, mb, s, cost in rs:
                note("read back", "%s, MB read from the disk" % name, leaf, "%.0f" % (cost["DiskBytes"] / MB))
        elif rs:
            # a run from before the statistics were saved after each reading
            print()
            print("read back: " + "; ".join("%s, %.0f MB in %.1f s, %.1f MB/s" % (name, mb, s, mb / s) for name, mb, s, _ in rs))
            for name, mb, s, _ in rs:
                note("read back", "%s, MB/s" % name, leaf, "%.1f" % (mb / s))
            rd = reads(snaps)
            if rd:
                print("the store was asked for %d blocks it did not have and %d it had, and read %.0f MB of the disk in %d reads" % (
                    rd["BlockMisses"], rd["BlockHits"], rd["DiskBytes"] / MB, rd["DiskReads"]))
                note("read back", "blocks not in the cache", leaf, rd["BlockMisses"])
                note("read back", "MB read from the disk", leaf, "%.0f" % (rd["DiskBytes"] / MB))
        print()

    for title in side:
        leaves = sorted({leaf for per in side[title].values() for leaf in per})
        print("%s, by leaf size" % title)
        table(["", *map(str, leaves)],
              [[name] + [side[title][name].get(leaf, "-") for leaf in leaves] for name in order[title]])
        print()


if __name__ == "__main__":
    main()
