#!/usr/bin/env python3
"""sqlite.py DB [TRANSACTIONS]: a database with a sync at every commit.

It inserts rows in small transactions, then updates rows picked at random,
each update its own transaction. SQLite syncs the journal and the database
at every commit, so this is the workload of many small writes, each made
durable. JOURNAL in the environment picks the journal mode: delete, the
default, or wal, which needs a client mount that allows shared mmap.
"""
import os
import random
import sqlite3
import sys

path = sys.argv[1]
count = int(sys.argv[2]) if len(sys.argv) > 2 else 2000
mode = os.environ.get("JOURNAL", "delete")

rnd = random.Random(1)
db = sqlite3.connect(path)
got = db.execute("pragma journal_mode=%s" % mode).fetchone()[0]
if got != mode:
    sys.exit("sqlite.py: journal mode %s, not %s" % (got, mode))
db.execute("pragma synchronous=full")
db.execute("create table if not exists t (id integer primary key, k integer, v blob)")
db.execute("create index if not exists tk on t (k)")
db.commit()

rows = 0
for i in range(count):
    with db:
        for j in range(10):
            db.execute("insert into t (k, v) values (?, ?)",
                       (rnd.randrange(1 << 30), rnd.randbytes(rnd.randrange(50, 2000))))
            rows += 1

for i in range(count):
    with db:
        db.execute("update t set k = ?, v = ? where id = ?",
                   (rnd.randrange(1 << 30), rnd.randbytes(rnd.randrange(50, 2000)), rnd.randrange(1, rows + 1)))

n = db.execute("select count(*) from t").fetchone()[0]
ok = db.execute("pragma integrity_check").fetchone()[0]
db.close()
if n < rows or ok != "ok":
    sys.exit("sqlite.py: %d rows, want at least %d; integrity check: %s" % (n, rows, ok))
print("  %d rows in %d transactions, %d updates, journal mode %s" % (n, count, count, mode))
