---
name: disk-cleanup
description: Free disk space on this Windows 11 machine with the repo's Go CLI `cleanmind`. It loads XML knowledge (where junk lives), scans caches and build output of idle projects, suggests what to delete (pre-ticked from what it learned about the user's past choices), cleans only the ids the user picks, notes every session in a history, and learns where to focus next time. Use for "ổ đầy", "dọn ổ C", "dọn máy", "giải phóng dung lượng", "dọn cache", "xóa node_modules cũ", "cái gì chiếm nhiều dung lượng", "lần trước đã xóa gì", "free up disk space", "clean caches", "what is eating my disk", or "what did we delete last time".
---

# disk-cleanup

Drive `cleanmind` (Go, in `cleanmind/`) through its JSON interface. Everything it knows is on disk
in `~/.cache-cleaner/`:

| File | What it is |
|------|------------|
| built-in catalog (in the binary, source `cleanmind/internal/knowledge/windows11.xml`) | rules: where rebuildable data lives on Windows 11, and the risk of deleting it |
| `knowledge.xml` | rules the user loaded, their preferences, and `<lessons>`: habits, hot spots, refill rates, the `<focus>` list |
| `history/session-*.xml` | one file per session: what was measured, offered, **deleted** and kept |

The loop is **scan → ask → clean → note → learn**. Your job is to show the suggestions, let the
user decide, pass exactly their decision back, and tell them what was noted and learned.

## 1. Get the binary

```bash
cd cleanmind
ls cleanmind.exe 2>/dev/null || go build -o cleanmind.exe .
```

Below, `$CLI` is `cleanmind/cleanmind.exe`. Rebuild after editing anything under `cleanmind/`.

## 2. Recall, then scan (read-only)

```bash
$CLI knowledge --json     # lessons so far: focus, hot_spots, usually_cleaned, usually_kept, insights
$CLI history --json       # past sessions; `$CLI history last --json` = what the last one deleted
$CLI suggest --json       # scan; deletes nothing
```

Read the lessons first: say in one or two lines what was learned (e.g. "uv cache refills
~1 GB/day, you always clean it; you keep ~/.cache") before showing the new scan.

`suggest` picks its own scope and reports it as `mode`:

- `quick`: only the focus places and what the user habitually cleans. Default while a full scan
  is less than 14 days old. This is the fast path.
- `full`: every rule plus build output (`node_modules`, `target`, `.venv`, ...) of projects idle
  for 30 days. First run, or pass `--full`. Use it when the user asks what is eating the disk,
  or the quick result is much smaller than what they need to free.

Flags: `--min-mb 100`, `--root PATH` (extra project folder, repeatable), `--idle-days 30`,
`--no-artifacts`.

Each suggestion has `id`, `label`, `location`, `size`, `risk` (`safe` | `review` | `danger`),
`note` (what deleting costs), `preselect` + `reason` (from the lessons), `hot`, `needs_admin`,
`user_rule`, and `history` (offered / cleaned / kept / regrow rate).

## 3. Ask the user

Show a compact table, largest first: size, label, risk, reason. Mark pre-ticked rows and hot
spots. Then ask which ids to delete. Recommend the pre-ticked set, but:

- Never include a `danger` item unless the user names it after you explained its `note`.
- For `review` items, say what is lost (`note`) before recommending them.
- `user_rule: true` means the path came from a loaded file, not the reviewed catalog: show its
  `location` and let the user confirm it explicitly the first time.
- `needs_admin`: only partly cleaned unless the terminal is elevated. Say so.
- Do not decide for the user. "Dọn hết cái được gợi ý" is consent to the pre-ticked set only.

## 4. Clean exactly the chosen ids

```bash
$CLI clean --select <id> --select <id> --dry-run --json          # optional preview
$CLI clean --select <id> --select <id> --json --note "why"        # deletes
```

Quote ids (they contain `:` and paths). `clean` only accepts ids from the last scan (within
24 h); anything else is exit code 2: run step 2 again. Everything that was offered and not
selected is recorded as **kept**, which is how habits are learned, so only run `clean` after
the user has actually chosen. Use `--note` for the user's reason when they gave one ("ổ C đầy
trước buổi demo"); it is stored in the session.

Never use `cleanmind run --yes` on the user's behalf: it deletes the pre-ticked set unasked.

## 5. Report what was done, noted and learned

From the `clean` output:

- `results`: freed per item; failures with their `message` (locked files and admin-only places
  are skipped, not fatal). `freed`, `disk_free`.
- `session`: the id of the history file that now records this (`history/session-<id>.xml`).
- `learned.focus`: where the next run will look first, with reasons; `learned.insights`
  (cadence, refill per day, what is always kept). Tell the user the top few so they can correct
  them.

## Teaching it: preferences and new knowledge

When the user states a standing wish, record it instead of relying on habit counting:

```bash
$CLI prefer <id> never --note "reason"    # never scan or suggest this place again
$CLI prefer <id> always                   # tick it every time (ignored for danger)
$CLI prefer <id> auto                     # back to learned behaviour
```

When they want a new place cleaned (an app cache the catalog does not know), write a small XML
file and load it. Same format as the catalog:

```xml
<knowledge version="1">
  <rules>
    <rule id="custom:MyTool" label="MyTool cache" risk="safe">
      <note>what deleting it costs</note>
      <path>%LOCALAPPDATA%\MyTool\Cache</path>
    </rule>
  </rules>
</knowledge>
```

```bash
$CLI load my-rules.xml --dry-run     # validate
$CLI load my-rules.xml               # merge into knowledge.xml
```

A `<path>` is a directory whose **contents** are deleted. `%VAR%` is expanded, `*` may stand for
one middle segment (`Profiles\*\Cache`), `mode="files"` matches files, `minAgeHours="24"` spares
recent entries. `load` rejects personal folders (Documents, Desktop, Downloads, OneDrive...),
folders directly under home (`~\.ssh`), system folders, and patterns ending in `*`. Do not try
to work around a rejection: tell the user why it was refused. Look at the real folder before
proposing a rule, and prefer `risk="review"` when unsure.

`$CLI load ~/.cache-cleaner/memory.json` imports what the old Rust CLI had learned (once).
`$CLI learn` re-derives all lessons from the history (they are reproducible; `knowledge.xml`
can be rebuilt from `history/`).

## Not covered yet

Docker (images, build cache, volumes), WSL caches and large stale folders are not in the Go
CLI. If those are what fills the disk, say so rather than implying the scan saw everything.

The user can also run `cleanmind` themselves with no arguments: a numbered list, toggle by
number, Enter to clean the ticked ones.
