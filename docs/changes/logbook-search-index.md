# Change: a damaged log book search index can be rebuilt (TEN-735)

A log book was found whose integrity check named only `events_fts`, the full-text search
index. Its events were not named. Nothing repaired it: a store with a damaged index opens
cleanly, so it was never set aside, and text search went on with an index that could miss
events.

Now `Store.Check` says when only the index is damaged (`ErrIndex`, beside `ErrCorrupt`), and
`tenant doctor --fix` rebuilds the index from the events (`Store.Reindex`).

## The probable cause

There are two candidates. Both are inferred from the code and its history. **Neither is
proven.**

### A lost lock

The damaged log book was written by a build from before the lock fix of TEN-701 (`f27c636`).
On macOS and Linux a file lock belongs to the process, and closing any descriptor of the file
drops it. Before that fix:

1. A process could lose SQLite's lock on `logbook.db` by closing another descriptor of the
   file, for example the one it used to measure the file's size.
2. A second process that opened and closed the database then took itself for the last
   connection and removed the write-ahead log.
3. Two writers could then overwrite each other's pages.

That would show first in the index, because every commit, retention delete and forget
rewrites parts of it.

`main` already closes the ways this is known to have happened. Tenant tightens an existing
database by path without opening it, measures the log book by path on macOS and Linux, and
its file tools refuse Tenant's own database files. A log book damaged earlier stays damaged
until its index is rebuilt.

### A false alarm

The index may never have been damaged. Before this change the check could report damage in a
sound store, in about 1 check in 50 under steady writes (see "What was measured"). The daily
check runs in a long-lived process, which is where that happens, so a `logbook/3004` line from
an earlier build is not proof of damage.

To tell the two apart, run `tenant doctor` from a build with this change. If `log book
integrity` is OK and nobody has rebuilt the index, the earlier line may have been the false
alarm, and there is nothing to repair. If it still names the search index, the damage is real.

## What was measured

On the SQLite build this repository uses:

- `quick_check` names `events_fts` when a leaf of the index is missing and when its structure
  record is damaged, on a read-only connection too.
- FTS5's own `rebuild` command is refused, because the index is contentless: it stores no text
  to rebuild from.
- `delete-all` works on both kinds of damage. Filling the index again from `events` then makes
  `quick_check` answer `ok`.
- `VACUUM INTO` works while the index is damaged, and the copy keeps mode `0600`.
- A half-filled index passes `quick_check`.
- Inserting the same row into the index twice is accepted silently.
- One transaction over a million events holds the write lock for 8.6 seconds. Another writer
  waits 5 seconds before it gives up.

`quick_check` could also report damage in a sound store. FTS5's check uses the index structure
its connection cached, and only a search refreshes that. `quickCheck` therefore runs a search
first, in the same read transaction.

## The rebuild

1. Copy `logbook.db` with `VACUUM INTO`, on the store's own connection. If that fails, nothing
   has been changed.
2. In one transaction: empty the index, write the marker, and note the highest `seq`.
   If that fails, the copy just made is removed again (a reused one is kept), and nothing has
   been changed.
3. Fill the index from `events` in steps of 5,000 rows, each its own transaction.
4. Clear the marker.

It is safe beside other writers:

- Between steps the write lock is free.
- An event committed meanwhile has a `seq` above the one noted, and is indexed by its own
  commit.
- A retention delete or a forget of a row not yet reached deletes nothing from the index, and
  the row is gone, or reads as the tombstone, when its step comes.
- Forgotten Security records are left out of the index.

### The marker

The row `fts.rebuild` in `meta` holds the start time and the name of the copy. It does three
things:

- **`Check` reports it.** A half-filled index passes `quick_check`, so without the marker a
  stopped rebuild would look healthy.
- **Every step checks it, and only the run that wrote it clears it.** If a second rebuild
  starts, it empties the index and writes its own marker, and the first run stops at its next
  step. Otherwise both would insert the same rows.
- **A rerun reuses the copy it names,** if that file is still there and `quick_check` finds
  nothing new. The copy is as large as the database, so a second one could fail on the disk
  the first one filled. The name is read from a file, so it must be a plain file name of the
  store's own form.

### The copy's name

The copy is `logbook.db.corrupt-<time>-index`. The start of the name keeps it out of
`tenant backup` and away from the agent's file tools. The `-index` at the end keeps it from
`tenant logs recover`, which copies the events of a `logbook.db.corrupt-<time>` file (the
newest, or the one named) into the live log book. This copy's events are already there, so
recover does not take it even by name.

The copy holds every event, the Security log included. The repair files `security/4907` with
its name, whether the rebuild finished or stopped. A `tenant privacy forget` that removes
sessions or runs from the log book warns while such files exist, because it does not change
them.

## Known limits

| Limit | What it means | What would lift it |
|---|---|---|
| The repair is not automatic | A damaged index stays until someone runs `tenant doctor --fix` | Calling `Reindex` from the daily check, with a cap on copies |
| Damaged pages elsewhere are only reported | The advice is to stop and start Tenant, which sets the file aside only if it no longer opens | A `--fix` that sets the file aside and salvages it |
| The copy needs free disk the size of `logbook.db`, and nothing removes old copies | On a full disk the copy fails and nothing is changed | A free-space check and a retention rule |
| A rerun fills the index from the start | It takes longer, but makes no second copy | A cursor in the marker |
| A second rebuild replaces the first | The first run's work is lost, and it says so | A lock that makes the second wait |
| `Check` cannot tell a running rebuild from a dead one | It says "is running or did not finish" | A heartbeat in the marker |
| Steps are counted in rows | Very long messages hold the write lock longer | A limit in bytes |
| Index-only damage is recognised by the table's name in the check's lines | A line worded another way counts as damage to the whole file, which is the safe side | Nothing needed |
| `tenant privacy forget` does not search the copies | A session that is only in a copy is reported as not found, and a forget that selects only facts prints no warning about the copies | Searching the set-aside files too |
| The cause is inferred | It is not proven | A look at the copy a repair keeps |
