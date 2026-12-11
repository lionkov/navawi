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
  syncs     the clients' requests to make the file system durable
  passes    passes of the collector, and how many began in the background
  pass s    the time they took
  gain MB   the bytes they added to the free lists
  waits     writes that found no room and looked for it, and how long
  refused   writes refused for want of room
  free MB   free space at the end of the phase

Then the last pass of the run, and the write amplification of each phase
side by side for the leaf sizes.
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


def rows(snaps, secs):
    out = []
    for (_, a), (name, b) in zip(snaps, snaps[1:]):
        sa, sb = a["Store"], b["Store"]

        def d(key):
            return sb[key] - sa[key]

        user = b["WrittenBytes"] - a["WrittenBytes"]
        disk = d("FragmentBytes")
        blocks = d("DataBytes") + d("EntryBytes") + d("NodeBytes")
        out.append({
            "phase": name,
            "secs": secs.get(name, 0),
            "user": user,
            "disk": disk,
            "wa": ratio(disk, user),
            "run": "%.0f" % (disk / (d("Jumps") + 1) / 1024) if disk else "-",
            "index": "%.1f" % (100 * d("NodeBytes") / blocks) if blocks else "-",
            "entry": "%.1f" % (100 * d("EntryBytes") / blocks) if blocks else "-",
            "frags": d("Fragments"),
            "syncs": b["Syncs"] - a["Syncs"],
            "passes": "%d (%d)" % (d("Passes"), d("BackgroundPasses")),
            "pass_s": "%.2f" % (d("PassTime") / NS),
            "gain": "%.0f" % (d("Gained") / MB),
            "waits": "%d, %.2f s" % (d("WriteWaits"), d("WriteWaitTime") / NS),
            "refused": d("Refused"),
            "free": "%.0f" % (b["Space"]["Free"] / MB),
        })
    return out


COLUMNS = [
    ("phase", "phase"), ("secs", "secs"), ("user", "user MB"), ("disk", "disk MB"), ("wa", "WA"),
    ("run", "run KB"), ("index", "index %"), ("entry", "entry %"), ("frags", "frags"), ("syncs", "syncs"),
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

    wa = {}
    phases = []
    for leafdir in leafdirs:
        leaf = int(leafdir.rsplit("-", 1)[1])
        snaps, secs = load(leafdir)
        if len(snaps) < 2:
            print("leaf %d: no statistics\n" % leaf)
            continue
        conf, space = snaps[-1][1]["Config"], snaps[-1][1]["Space"]
        opts = ""
        try:
            with open(os.path.join(leafdir, "mount-options")) as f:
                opts = "; mounted with " + f.read().strip()
        except OSError:
            pass
        print("leaf %d bytes; disk %.0f MB; reserve %.0f MB; the collector starts below %.0f MB%s" % (
            conf["Maxdatablocksz"], space["Total"] / MB, conf["Reserve"] / MB, conf["Lowwater"] / MB, opts))
        rs = rows(snaps, secs)
        lines = []
        for r in rs:
            line = dict(r, user="%.0f" % (r["user"] / MB), disk="%.0f" % (r["disk"] / MB))
            lines.append([line[key] for key, _ in COLUMNS])
            wa.setdefault(r["phase"], {})[leaf] = r["wa"]
            if r["phase"] not in phases:
                phases.append(r["phase"])
        first, last = snaps[0][1], snaps[-1][1]
        total = rows([("start", first), ("all", last)], {"all": sum(secs.values())})[0]
        total = dict(total, user="%.0f" % (total["user"] / MB), disk="%.0f" % (total["disk"] / MB))
        lines.append([total[key] for key, _ in COLUMNS])
        wa.setdefault("all", {})[leaf] = total["wa"]
        table([title for _, title in COLUMNS], lines)

        p = last["Store"]["LastPass"]
        if last["Store"]["Passes"]:
            print("the last pass: %.2f s, %.2f s of it the mark, which read %d blocks, %.1f MB; "
                  "%d live blocks in %d segments, %d segments with none; lists of %.1f MB, %d dropped; "
                  "%d segments swept, %.0f MB listed in %d free blocks, %.1f MB in gaps too small to list" % (
                      p["Time"] / NS, p["MarkTime"] / NS, p["MarkReads"], p["MarkReadBytes"] / MB,
                      p["LiveBlocks"], p["Segments"], p["EmptySegments"], p["MarkMemory"] / MB, p["Dropped"],
                      p["Swept"], p["Listed"] / MB, p["Blocks"], p["Stranded"] / MB))
        print()

    if "all" not in phases:
        phases.append("all")
    leaves = sorted({leaf for per in wa.values() for leaf in per})
    if leaves:
        print("write amplification by leaf size")
        table(["phase"] + [str(leaf) for leaf in leaves],
              [[ph] + [wa.get(ph, {}).get(leaf, "-") for leaf in leaves] for ph in phases if ph in wa])


if __name__ == "__main__":
    main()
