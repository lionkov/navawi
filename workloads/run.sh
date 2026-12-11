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
PHASES=${PHASES:-"unpack build git sqlite churn writers full"}
TREE=${TREE:-$(go env GOROOT)}	# a source tree with a Go toolchain in bin/
REPO=${REPO:-$repo}		# a git repository whose history is replayed
COMMITS=${COMMITS:-200}		# the most commits of it to check out
ROUNDS=${ROUNDS:-6}		# rounds of the churn phase
CACHE=${CACHE:-none}		# the client's cache mode; not mmap or loose (README.md)
MSIZE=${MSIZE:-}		# the client's message size; the kernel's default if empty
PORT=${PORT:-5640}
STATS=${STATS:-6060}
NOMOUNT=${NOMOUNT:-}
NAVAFS_FLAGS=${NAVAFS_FLAGS:-}	# more flags for navafs: -reserve, -lowwater, -markmem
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
cleanup() {
	trap - EXIT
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

# snap saves the statistics under the name of the phase that just ended.
# The phase's writes are made durable first, by an fsync of the mount
# point, which the server answers by committing the whole file system.
n=0
snap() {
	sync "$MNT"
	n=$((n+1))
	if [ -z "$NOMOUNT" ]; then
		curl -sf "http://127.0.0.1:$STATS/navafs/stats" > "$dir/$(printf %02d $n)-$1.json"
	fi
	echo "$1 $(($(date +%s) - t0))" >> "$dir/seconds"
	t0=$(date +%s)
}

unpack() {	# unpack DIR: the source tree, into DIR
	mkdir -p "$1"
	tar -C "$1" -xf "$tarball"
}

phase_unpack() {
	unpack "$MNT/src"
}

# The standard library is compiled by the toolchain of the copy, with
# its build cache on the mount as well: many small files, written once.
phase_build() {
	[ -d "$MNT/src/$treename" ] || unpack "$MNT/src"
	(cd "$MNT/src/$treename/src" &&
		GOROOT="$MNT/src/$treename" GOCACHE="$MNT/cache" GOFLAGS=-mod=mod GOTOOLCHAIN=local \
		"$MNT/src/$treename/bin/go" build std)
}

# A clone, then a checkout of each commit in turn, oldest first: the
# creations, rewrites and removals of the repository's history.
phase_git() {
	git clone -q --no-hardlinks "$REPO" "$MNT/git"
	(cd "$MNT/git" &&
		for c in $(git rev-list --reverse HEAD | tail -n "$COMMITS"); do
			git checkout -q "$c"
		done &&
		git fsck --no-progress --no-dangling)
}

phase_sqlite() {
	mkdir -p "$MNT/db"
	python3 "$here/sqlite.py" "$MNT/db/test.db"
}

# The tree is unpacked again and again, each copy removed when the next
# is in place, so that the store comes to write into space it has freed.
phase_churn() {
	for i in $(seq 1 "$ROUNDS"); do
		unpack "$MNT/churn/$i"
		rm -rf "$MNT/churn/$((i-1))"
		sync "$MNT"
	done
	rm -rf "$MNT/churn"
}

# Four writers at once: two unpack, one runs the database, one copies and
# removes files.
phase_writers() {
	mkdir -p "$MNT/w"
	unpack "$MNT/w/a" & p1=$!
	unpack "$MNT/w/b" & p2=$!
	python3 "$here/sqlite.py" "$MNT/w/test.db" & p3=$!
	(for i in 1 2 3; do cp -r --no-preserve=mode "$TREE/src/cmd" "$MNT/w/c$i" && rm -rf "$MNT/w/c$((i-1))"; done) & p4=$!
	wait $p1 && wait $p2 && wait $p3 && wait $p4
	rm -rf "$MNT/w"
}

# The disk is filled until a write is refused; half of what filled it is
# removed; and it is filled again.
phase_full() {
	if [ -n "$NOMOUNT" ]; then
		echo "  skipped: without a mount it would fill the disk that holds $MNT"
		return
	fi
	mkdir -p "$MNT/full"
	fill() {
		local i=0
		while unpack "$MNT/full/$1-$i" 2>/dev/null; do i=$((i+1)); done
		echo "  the disk took $i copies and part of another"
	}
	fill a
	for d in "$MNT"/full/a-*; do
		case $d in *[02468]) rm -rf "$d";; esac
	done
	sync "$MNT"
	fill b
	rm -rf "$MNT/full"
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
		"$OUT/bin/navafs" -disk "$disk" -addr "127.0.0.1:$PORT" -stats "127.0.0.1:$STATS" -leaf "$leaf" ${TRACE:+-d 1} $NAVAFS_FLAGS > "$dir/navafs.log" 2>&1 &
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

		# What the phase prints is kept beside the statistics. If
		# the phase fails, the script stops, and leaves the disk
		# file where it is.
		set +e
		( set -e; "phase_$phase" ) > "$dir/$phase.log" 2>&1
		status=$?
		set -e
		if [ $status != 0 ]; then
			echo "the phase $phase failed with status $status; the end of $dir/$phase.log:"
			tail -n 20 "$dir/$phase.log"
			echo "the server's log is $dir/navafs.log, and the disk is $disk"
			exit 1
		fi
		cat "$dir/$phase.log"
		snap "$phase"
	done

	if [ -z "$NOMOUNT" ]; then
		sudo umount "$MNT"
		mounted=
		kill -TERM "$server"
		wait "$server" || true
		server=
	else
		rm -rf "$MNT"
	fi
	rm -f "$disk"
done

echo "the results are in $OUT; python3 $here/report.py $OUT"
