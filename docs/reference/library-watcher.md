# Library Watcher

Keeps the `videos` table in sync with what is actually on disk, so a full manual
library scan is no longer needed to notice new or deleted files.

**Files**
- `api/internal/services/library_watcher.go` — the watcher + reconciliation
- `api/internal/services/drive_network_windows.go` — `GetDriveTypeW` wrapper
- `api/internal/api/library_watcher_handlers.go` — status + manual sweep
- `src/views/SystemHealthPage.vue` — Library Watcher card

## Design: hybrid, and why

Two mechanisms run together:

| Mechanism | Purpose | Latency |
|---|---|---|
| **fsnotify** on every directory of every *local* library | instant reaction | ~2s |
| **15-minute full sweep** | source of truth + safety net | ≤15 min |

The sweep is authoritative. fsnotify only makes the common case fast. This is the
same conclusion the roleplay watcher reached: fsnotify silently drops events on
network shares, after service restarts, and on Windows temp-file+rename writes, so
a periodic walk is mandatory.

**Network shares are sweep-only.** fsnotify on a UNC path either fails outright or
never fires. Adding thousands of remote watches would also stall startup.

## Drive-type detection

`isNetworkPath()` asks Windows via `GetDriveTypeW` instead of guessing from the
letter. This matters: on this machine **`G:` is a local disk** while **`Z:` is a
mapped share**. The first implementation assumed "anything but C: is network" and
therefore gave `G:` no fsnotify watch at all — new files there were only noticed on
the next sweep.

Unknown or unqueryable drives are treated as network, so the watcher falls back to
the sweep rather than claiming to watch a path it cannot see.

## Missing-marking is deliberately conservative

A file is marked `is_missing = 1` **only when its parent directory is reachable but
the file is not**.

If a library *root* is unreachable (share offline, credentials lost, mapped drive not
mounted for the service account), the entire library is skipped for that pass and
reported in `last_errors`. Nothing in it is touched.

Without this rule, a single network blip would mark tens of thousands of perfectly
good videos as missing. Verified: with 3 UNC libraries unreachable, the sweep skipped
them and still reconciled the 3 local libraries correctly.

A file that reappears is un-marked automatically.

## New file handling

New files get the same treatment as a normal scan:
1. `ExtractMetadata` (duration, codec, resolution, bitrate, fps)
2. `Create` the DB row
3. Async thumbnail generation, with the path write retried up to 5× on
   `database is locked` (the sweep holds the DB busy while walking)

Files whose `ModTime` is under 5 seconds old are skipped, so a file still being
copied never stores a truncated size or a broken thumbnail.

## API

```
GET  /api/v1/library-watcher/status   → live state + last sweep counters
POST /api/v1/library-watcher/sweep    → run a full reconciliation now
```

`status` returns `running`, `watched_dirs`, `libraries_ok/total/skipped`,
`last_sweep_at/ms`, `next_sweep_at`, `last_added/missing/recovered`, `last_errors`,
and running totals.

## Measured behaviour (2026-12-25, live DB)

- 74,609 videos, 6 libraries, 4,657 distinct directories
- Local sweep: **381 ms** for 3 libraries / 30 watched folders
- fsnotify: dropped file registered in **2 s**; deleted file marked missing in **2 s**
- First sweep registered 6 new videos with correct size/duration/codec/resolution and
  generated thumbnails; flagged 105 genuinely-missing files; recovered 1
- A later pass recovered 166 files that had reappeared

## Known limitation: mapped drives

`Z:` and `Y:` are mapped network drives. The service runs as **LocalSystem**, which
does not inherit the user's drive mappings, so those paths are permanently
unreachable to the service. 25,826 `Z:` rows are marked missing and can never be
verified or recovered until the paths are rewritten to UNC form
(`\\server\share\...`).

This is a data problem, not a watcher problem — the watcher correctly refuses to
guess about paths it cannot see.
