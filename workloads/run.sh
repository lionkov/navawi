#!/bin/bash
# run.sh drives navafs with real programs through the Linux kernel's 9P
# client, once for each leaf size, and saves the server's statistics
# after each phase. report.py turns them into tables. README.md has the
# particulars.
#
# Mounting needs root: the script calls sudo for mount and umount, and
# for nothing else. With NOMOUNT=1 it runs the phases in a plain
# directory instead, which checks the script and measures nothing.
set -eu

here=$(cd "$(dirname "$0")" && pwd)
repo=$(cd "$here/.." && pwd)

# Each run has its own directory, named for the second it began. A run
# that fails at once must not share the directory of the next.
if [ -z "${OUT:-}" ]; then
	OUT=$PWD/navafs-runs/$(date +%Y%m%d-%H%M%S)
	while [ -e "$OUT" ]; do
		sleep 1
		OUT=$PWD/navafs-runs/$(date +%Y%m%d-%H%M%S)
	done
fi
MNT=${MNT:-/mnt/navafs}
LEAVES=${LEAVES:-"4096 16384 57344"}
DISKMB=${DISKMB:-2048}
PHASES=${PHASES:-"unpack build git read sqlite churn writers full holes thin"}
TREE=${TREE:-$(go env GOROOT)}	# a source tree with a Go toolchain in bin/
REPO=${REPO:-$repo}		# a git repository whose history is replayed
COMMITS=${COMMITS:-200}		# the most commits of it to check out
ROUNDS=${ROUNDS:-6}		# rounds of the churn phase
CYCLES=${CYCLES:-5}		# rounds of the holes and thin phases: removals, each with its filling
CACHE=${CACHE:-none}		# the client's cache mode; not mmap or loose (README.md)
MSIZE=${MSIZE:-}		# the client's message size; the kernel's default if empty
PORT=${PORT:-5640}
STATS=${STATS:-6060}
NOMOUNT=${NOMOUNT:-}
NAVAFS_FLAGS=${NAVAFS_FLAGS:-}	# more flags for navafs: -node, -reserve, -lowwater, -markmem, -discard
TRACE=${TRACE:-}		# set to have navafs log every 9P message

mkdir -p "$OUT/bin"
go build -C "$repo" -o "$OUT/bin/" ./cmd/navafmt ./cmd/navafs
# The tree is packed with its owner allowed to write. A toolchain in
# Go's module cache is read-only, and copies of it packed so could be
# unpacked but not removed.
tarball=$OUT/tree.tar
[ -f "$tarball" ] || tar -C "$(dirname "$TREE")" --mode=u+w -cf "$tarball" "$(basename "$TREE")"
treename=$(basename "$TREE")

server=
mounted=
renewer=
sampler=
cleanup() {
	trap - EXIT
	if [ -n "$sampler" ]; then kill -TERM "$sampler" 2>/dev/null || true; fi
	if [ -n "$mounted" ]; then sudo umount "$MNT" || true; fi
	if [ -n "$server" ]; then kill -TERM "$server" 2>/dev/null || true; wait "$server" 2>/dev/null || true; fi
	if [ -n "$renewer" ]; then kill -TERM "$renewer" 2>/dev/null || true; fi
}
trap cleanup EXIT

# sudo forgets the password after some minutes, fewer than one leaf size
# takes, and the run would stop at each umount to ask for it again. The
# script asks once, here, and renews sudo's record every minute until it
# ends. If a renewal fails, sudo asks again when it is next called.
renew() {
	trap 'kill "$nap" 2>/dev/null; exit' TERM
	while :; do
		sleep 60 & nap=$!
		wait "$nap"
		$1 -n -v 2>/dev/null || exit 0
	done
}
if [ -z "$NOMOUNT" ]; then
	sudo -v
	renew sudo & renewer=$!
fi

# held prints the time and the bytes that the file system holds for the
# disk file. The file is sparse: the bytes are those that the store has
# written and, with -discard, has not told the file system to forget.
held() {
	echo "$(date +%s) $(($(stat -c '%b * %B' "$disk")))"
}

# sample prints a line of held every second, until it is stopped.
sample() {
	trap 'kill "$nap" 2>/dev/null; exit' TERM
	while :; do
		held
		sleep 1 & nap=$!
		wait "$nap"
	done
}

# snap saves the statistics under the name of the phase that just ended,
# and adds to disk-held a line of held with that name after it: the last
# of the phase's samples. The phase's writes are made durable first, by
# an fsync of the mount point, which the server answers by committing
# the whole file system. A store that is stuck (discard, below) can
# commit nothing.
n=0
snap() {
	[ -e "$dir/stuck" ] || sync "$MNT"
	n=$((n+1))
	if [ -z "$NOMOUNT" ]; then
		curl -sf "http://127.0.0.1:$STATS/navafs/stats" > "$dir/$(printf %02d $n)-$1.json"
		echo "$(held) $1" >> "$dir/disk-held"
	fi
	echo "$1 $(($(date +%s) - t0))" >> "$dir/seconds"
	t0=$(date +%s)
}

# serve starts navafs on the disk and mounts it.
serve() {
	"$OUT/bin/navafs" -disk "$disk" -addr "127.0.0.1:$PORT" -stats "127.0.0.1:$STATS" -leaf "$leaf" ${TRACE:+-d 1} $NAVAFS_FLAGS >> "$dir/navafs.log" 2>&1 &
	server=$!
	for i in $(seq 1 50); do
		curl -sf "http://127.0.0.1:$STATS/navafs/stats" > /dev/null && break
		sleep 0.1
	done
	# access=user: the kernel attaches once for each user, by
	# number, and navafs makes a file the property of the user
	# of the attach. With access=any there is one attach, as
	# "nobody", and the user who runs the phases is shut out of
	# the directories that user has just made.
	opts="trans=tcp,port=$PORT,version=9p2000.L,access=user,cache=$CACHE${MSIZE:+,msize=$MSIZE}"
	echo "$opts" > "$dir/mount-options"
	sudo mkdir -p "$MNT"
	sudo mount -t 9p -o "$opts" 127.0.0.1 "$MNT"
	mounted=1
}

# unserve unmounts navafs and stops it, which commits the file system.
unserve() {
	sudo umount "$MNT"
	mounted=
	kill -TERM "$server"
	wait "$server" || true
	server=
}

# layout NAME PATH saves how the files under PATH, a path from the root
# of the mount, lie on the disk. The server commits before it measures.
# A measurement that fails is reported and left out; the phase goes on.
layout() {
	[ -z "$NOMOUNT" ] || return 0
	if curl -sSfG --data-urlencode "path=$2" "http://127.0.0.1:$STATS/navafs/extents" > "$dir/extents-$1.json"; then
		echo "$1" >> "$dir/layouts"
	else
		rm -f "$dir/extents-$1.json"
		echo "  the extents of $2 were not measured"
	fi
}

unpack() {	# unpack DIR: the source tree, into DIR
	mkdir -p "$1"
	tar -C "$1" -xf "$tarball"
}

phase_unpack() {
	unpack "$MNT/src"
	layout unpack /src
}

# The standard library is compiled by the toolchain of the copy, with
# its build cache on the mount as well: many small files, written once.
phase_build() {
	[ -d "$MNT/src/$treename" ] || unpack "$MNT/src"
	(cd "$MNT/src/$treename/src" &&
		GOROOT="$MNT/src/$treename" GOCACHE="$MNT/cache" GOFLAGS=-mod=mod GOTOOLCHAIN=local \
		"$MNT/src/$treename/bin/go" build std)
	layout build /cache
}

# A clone, then a checkout of each commit in turn, oldest first: the
# creations, rewrites and removals of the repository's history. git packs
# nothing of its own accord: a collection that it started in the
# background would write beside the next phase and keep the mount busy.
phase_git() {
	git clone -q --no-hardlinks "$REPO" "$MNT/git"
	(cd "$MNT/git" &&
		git config gc.auto 0 &&
		for c in $(git rev-list --reverse HEAD | tail -n "$COMMITS"); do
			git checkout -q "$c"
		done &&
		git fsck --no-progress --no-dangling)
	layout git /git
}

# four DIR: four writers at once under DIR. Two unpack the tree, into a
# and b; one runs the database; one copies and removes files, and leaves
# the copy c3.
four() {
	mkdir -p "$1"
	unpack "$1/a" & p1=$!
	unpack "$1/b" & p2=$!
	python3 "$here/sqlite.py" "$1/test.db" & p3=$!
	(for i in 1 2 3; do cp -r --no-preserve=mode "$TREE/src/cmd" "$1/c$i" && rm -rf "$1/c$((i-1))"; done) & p4=$!
	wait $p1 && wait $p2 && wait $p3 && wait $p4
}

# before_read writes what the read phase reads and no phase before it
# has written: one large file, the packed tree, and a copy of the tree
# that is written beside three other writers and so lies in pieces. It
# runs before the server starts anew, so its writes are in the
# statistics of no phase.
before_read() {
	[ -d "$MNT/src/$treename" ] || unpack "$MNT/src"
	cp "$tarball" "$MNT/big"
	layout big /big
	four "$MNT/beside"
	layout beside /beside/a
}

# Three readings, by a server that has just started and so has nothing
# in its caches, of a disk file that the machine has dropped from its
# memory: the tree that was written alone, file by file; the large file,
# in one piece; and the tree that was written beside other writers, file
# by file. The statistics are saved after each, so that the report can
# tell what each one cost. What before_read wrote is removed, to leave
# the later phases the room they would have had.
phase_read() {
	local t bytes
	took() {	# took NAME BYTES START: note a reading that began at START
		local secs
		secs=$(awk -v a="$3" -v b="$(date +%s.%N)" 'BEGIN { printf "%.3f", b - a }')
		echo "$1 $2 $secs" >> "$dir/read-times"
		echo "  $1: $(($2 >> 20)) MB in $secs s"
		[ -n "$NOMOUNT" ] || curl -sf "http://127.0.0.1:$STATS/navafs/stats" > "$dir/read-$1.json"
	}
	tree() {	# tree NAME DIR: read every file under DIR
		t=$(date +%s.%N)
		bytes=$(find "$2" -type f -print0 | xargs -0 cat | wc -c)
		took "$1" "$bytes" "$t"
	}
	tree tree "$MNT/src"
	t=$(date +%s.%N)
	bytes=$(cat "$MNT/big" | wc -c)
	took file "$bytes" "$t"
	tree beside "$MNT/beside/a"
	rm -r "$MNT/big" "$MNT/beside"
}

phase_sqlite() {
	mkdir -p "$MNT/db"
	python3 "$here/sqlite.py" "$MNT/db/test.db"
	layout sqlite /db
}

# The tree is unpacked again and again, each copy removed when the next
# is in place, so that the store comes to write into space it has freed.
phase_churn() {
	for i in $(seq 1 "$ROUNDS"); do
		unpack "$MNT/churn/$i"
		rm -rf "$MNT/churn/$((i-1))"
		sync "$MNT"
	done
	layout churn "/churn/$ROUNDS"
	rm -rf "$MNT/churn"
}

phase_writers() {
	four "$MNT/w"
	layout writers-a /w/a
	layout writers-b /w/b
	layout writers-copy /w/c3
	layout writers-db /w/test.db
	rm -rf "$MNT/w"
}

# fill DIR NAME: copies of the tree, DIR/NAME-0 and on, until a write is
# refused.
fill() {
	local i=0
	mkdir -p "$1"
	while unpack "$1/$2-$i" 2>/dev/null; do i=$((i+1)); done
	echo "  the disk took $i copies and part of another"
}

# nomount tells whether the phase is one that fills the disk, and cannot
# run without a mount.
nomount() {
	[ -n "$NOMOUNT" ] || return 1
	echo "  skipped: without a mount it would fill the disk that holds $MNT"
}

# discard PATH...: removes copies of the tree from a full disk. There
# the store has been stuck: with no free block that a fragment fit in,
# it refused every write, the removal of a file among them, until it
# started anew (docs/forward.md, section 5, "The run with the holes
# phase"). It lets in less now, and should not stick ("The room in free
# blocks, as built"). If it does, the script says so and makes the file
# stuck beside the statistics, and snap asks for no commit.
discard() {
	if rm -rf "$@" 2> "$dir/holes-rm.log"; then
		rm "$dir/holes-rm.log"
	else
		echo "  the store is stuck: it refused to remove the copies; the first refusals:"
		head -n 3 "$dir/holes-rm.log"
		touch "$dir/stuck"
	fi
}

# discard_files LIST DIR: as discard, for the files that LIST names, one
# to a line, and then for the directories under DIR that are left
# empty.
discard_files() {
	if xargs -r -d '\n' -a "$1" rm -f 2> "$dir/thin-rm.log" &&
	   find "$2" -mindepth 1 -type d -empty -delete 2>> "$dir/thin-rm.log"; then
		rm "$dir/thin-rm.log"
	else
		echo "  the store is stuck: it refused to remove the files; the first refusals:"
		head -n 3 "$dir/thin-rm.log"
		touch "$dir/stuck"
	fi
}

# stuck tells whether an earlier phase left the store stuck, so that
# this one cannot run.
stuck() {
	[ -e "$dir/stuck" ] || return 1
	echo "  skipped: the store is stuck"
}

# before_holes fills the disk with copies of the tree that are written
# two at once, so that the blocks of the two lie among each other, and
# removes one of each two. What it leaves free is in small pieces among
# live data. The bytes of the files removed are saved for the report. Its
# writes are in the statistics under the name pairs.
before_holes() {
	nomount && return
	local i=0 ok=1
	mkdir -p "$MNT/holes"
	while [ -n "$ok" ]; do
		unpack "$MNT/holes/a-$i" 2>/dev/null & p1=$!
		unpack "$MNT/holes/b-$i" 2>/dev/null & p2=$!
		wait $p1 || ok=
		wait $p2 || ok=
		i=$((i+1))
	done
	echo "  the disk took $((i-1)) pairs of copies and part of another"
	du -sbc "$MNT"/holes/b-* | tail -n 1 | cut -f 1 > "$dir/holes-removed"
	discard "$MNT"/holes/b-*
}

# The disk is filled again, into the pieces that before_holes left: the
# first of $CYCLES rounds. Each round after it removes every other copy
# on the disk, in the order in which the copies were written, and fills
# the disk again. So half of what the disk holds goes in each round,
# old and new alike, and the first copy stays to the end.
#
# For the report, each round saves the statistics before its filling and
# while the disk is full, and adds a line to holes-rounds: the round, the
# bytes of the files removed, the seconds of the filling, and the bytes
# of the files on the full disk. The statistics after the phase would
# not do: removing the copies starts a pass of the collector, which they
# may or may not have. The first copy that a round writes is measured for
# how it lies, under the name holes in the first round and holes-N in
# round N.
#
# The phase has left the store stuck (discard, above). The thin phase,
# which follows it, then skips itself, and the script goes on to the
# next leaf size; another phase that came after this one would fail.
phase_holes() {
	nomount && return
	local round removed t secs gone
	removed=$(cat "$dir/holes-removed")
	for round in $(seq 1 "$CYCLES"); do
		if [ "$round" != 1 ]; then
			mapfile -t gone < <(printf '%s\n' "$MNT"/holes/* | sort -V | awk 'NR % 2 == 0')
			removed=$(du -sbc "${gone[@]}" | tail -n 1 | cut -f 1)
			discard "${gone[@]}"
			[ ! -e "$dir/stuck" ] || break
			sync "$MNT"
		fi
		curl -sf "http://127.0.0.1:$STATS/navafs/stats" > "$dir/holes-before-$round.json"
		t=$(date +%s)
		fill "$MNT/holes" "c$round"
		secs=$(($(date +%s) - t))
		if [ "$round" = 1 ]; then
			layout holes "/holes/c$round-0"
		else
			layout "holes-$round" "/holes/c$round-0"
		fi
		curl -sf "http://127.0.0.1:$STATS/navafs/stats" > "$dir/holes-filled-$round.json"
		echo "$round $removed $secs $(du -sb "$MNT/holes" | cut -f 1)" >> "$dir/holes-rounds"
	done
	discard "$MNT/holes"
}

# before_thin fills the disk with copies of the tree, written one after
# another, so that each file lies whole. Its writes are in the
# statistics under the name copies.
before_thin() {
	nomount && return
	stuck && return
	fill "$MNT/thin" a
}

# Single files die among files that stay. Each of $CYCLES rounds removes
# half of the files on the disk, chosen at random among all the copies,
# old and new alike, and fills the disk again with whole copies. A hole
# is then of one file, or of the few that lay together and were chosen,
# and its neighbours live on. In the holes phase copies die whole, and
# the neighbours of a hole die with it or soon after. The choice is the
# same from run to run: awk's rand, seeded with the number of the round,
# over the sorted names.
#
# A directory goes when its last file has gone. Left in place, the
# directories of every copy gathered from round to round, until the
# disk had more of them than files (docs/forward.md, section 5,
# "Fifteen rounds of the thin phase").
#
# Each round saves what a round of the holes phase saves, under the name
# thin: the statistics before its filling and while the disk is full,
# and a line of thin-rounds. The first copy that round N writes is
# measured for how it lies, under the name thin-N.
phase_thin() {
	nomount && return
	stuck && return
	local round removed t secs
	for round in $(seq 1 "$CYCLES"); do
		find "$MNT/thin" -type f | LC_ALL=C sort |
			awk -v seed="$round" 'BEGIN { srand(seed) } rand() < 0.5' > "$dir/thin-gone"
		removed=$(xargs -r -d '\n' -a "$dir/thin-gone" stat -c %s | awk '{ s += $1 } END { print s + 0 }')
		discard_files "$dir/thin-gone" "$MNT/thin"
		[ ! -e "$dir/stuck" ] || break
		sync "$MNT"
		curl -sf "http://127.0.0.1:$STATS/navafs/stats" > "$dir/thin-before-$round.json"
		t=$(date +%s)
		fill "$MNT/thin" "c$round"
		secs=$(($(date +%s) - t))
		layout "thin-$round" "/thin/c$round-0"
		curl -sf "http://127.0.0.1:$STATS/navafs/stats" > "$dir/thin-filled-$round.json"
		echo "$round $removed $secs $(du -sb "$MNT/thin" | cut -f 1)" >> "$dir/thin-rounds"
	done
	rm -f "$dir/thin-gone"
	discard "$MNT/thin"
}

# The disk is filled until a write is refused; half of what filled it is
# removed; and it is filled again. All is then removed, and statfs is
# asked what is free: the store looks for the space of what was removed
# only then (docs/forward.md, section 5, "The space after a removal, as
# built").
phase_full() {
	nomount && return
	fill "$MNT/full" a
	for d in "$MNT"/full/a-*; do
		case $d in *[02468]) rm -rf "$d";; esac
	done
	sync "$MNT"
	fill "$MNT/full" b
	layout full /full/b-0
	rm -rf "$MNT/full"
	stat -f -c '  with all removed, statfs: %f free and %a available of %b blocks of %S bytes' "$MNT"
}

# attempt LOG FUNCTION runs FUNCTION for the phase, keeps what it prints
# in LOG beside the statistics, and shows it. If FUNCTION fails, the
# script stops, and leaves the disk file where it is.
attempt() {
	set +e
	( set -e; "$2" ) > "$dir/$1.log" 2>&1
	status=$?
	set -e
	if [ $status != 0 ]; then
		echo "the phase $phase failed with status $status; the end of $dir/$1.log:"
		tail -n 20 "$dir/$1.log"
		echo "the server's log is $dir/navafs.log, and the disk is $disk"
		exit 1
	fi
	cat "$dir/$1.log"
}

for leaf in $LEAVES; do
	dir=$OUT/leaf-$leaf
	mkdir -p "$dir"
	disk=$OUT/disk
	rm -f "$disk"
	truncate -s "${DISKMB}M" "$disk"
	"$OUT/bin/navafmt" -disk "$disk"

	echo "== leaf $leaf"
	if [ -z "$NOMOUNT" ]; then
		# Both this and snap add lines to disk-held, so each opens
		# it to append.
		sample >> "$dir/disk-held" & sampler=$!
		serve
	else
		MNT=$dir/mnt
		mkdir -p "$MNT"
	fi

	# The kernel checks the owner and the mode that navafs reports, so
	# a file made here must belong to whoever made it.
	touch "$MNT/.probe"
	owner=$(stat -c %u "$MNT/.probe")
	rm "$MNT/.probe"
	if [ "$owner" != "$(id -u)" ]; then
		echo "a file made on $MNT belongs to user $owner, not to user $(id -u); the mount options are in $dir/mount-options"
		exit 1
	fi

	n=0
	t0=$(date +%s)
	snap start
	for phase in $PHASES; do
		echo "-- $phase"

		# The read phase is for reads that find nothing in the
		# server's caches, nor the disk file in the machine's
		# memory, so navafs starts anew, and dd has the kernel
		# drop the file's pages once sync has written them. The
		# server's counters start at zero with it: the statistics
		# saved here are those the phase begins from.
		if [ "$phase" = read ]; then
			attempt before-read before_read
			if [ -z "$NOMOUNT" ]; then
				unserve
				sync "$disk"
				dd if="$disk" iflag=nocache count=0 status=none
				serve
				snap restart
			fi
		fi

		if [ "$phase" = holes ]; then
			attempt before-holes before_holes
			snap pairs
		fi

		if [ "$phase" = thin ]; then
			attempt before-thin before_thin
			snap copies
		fi

		attempt "$phase" "phase_$phase"
		snap "$phase"
	done

	if [ -z "$NOMOUNT" ]; then
		unserve
		kill -TERM "$sampler"
		wait "$sampler" || true
		sampler=
	else
		rm -rf "$MNT"
	fi
	rm -f "$disk"
done

echo "the results are in $OUT; python3 $here/report.py $OUT"
