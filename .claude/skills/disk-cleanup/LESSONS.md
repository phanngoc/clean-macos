# Lessons from past cleanups

Facts measured on this machine that are not obvious from the tools. Add one when a session teaches
something new; fix or delete one that turns out wrong. Habits and refill rates are not kept here:
`cleanmind` learns those by itself.

## 2026-12-27/28: C: was 96% full, 23.7 GB free -> 82 GB free

**Where the space was**

- Windows caches gave about 59 GB: uv 26, Go build 15, Temp 11 (10 of it one stale WSL
  `swap.vhdx`), npm 2.7, Chrome 2.2, crash dumps 1.3 (one dump of explorer.exe).
- Docker in WSL freed about 36 GB inside the distro: build cache 24.7, 206 anonymous volumes about
  16, but 166 old image tags only 1.5. Tags share layers, so trust `docker system df`, not the
  sizes in `docker images`.
- None of the WSL part reached C: by itself.

**What went wrong, and the rule that follows**

| What happened | Rule |
|---|---|
| Reclaimable WSL space was estimated at 90 GB from the file size; the real maximum was 33 GB | The vhdx is sparse: use the "reclaimable" line of `compact-wsl.sh`, never the file size |
| `fstrim` reported 64.8 GiB trimmed, C: gained 0.3 GB | Report free space before and after, not what a tool says it trimmed |
| A full compaction gave 11 GB (75 -> 86 GB free) of the 33 GB "at most", for about 10 minutes and every container stopped | Clean caches first; run `full` only when the reclaimable figure is large, and do not promise the maximum |
| Plain `diskpart compact` was suggested for a sparse file | diskpart refuses sparse files; the script clears the flag first, which needs free space |
| `bash script.sh` in PowerShell ran WSL's bash and lost the environment | Give the user the `.cmd` files for PowerShell |
| WSL came back seconds after `wsl --shutdown` | A scheduled task with restart-on-failure ran `wsl.exe`. The script pauses such tasks and resumes them. Do not run anything in WSL yourself meanwhile, not even a preview |
| A clean of about 60 GB ran over 10 minutes and was killed when RAM ran out; that part is missing from the history | Run it in the background, or let the user run `clean-all.cmd`. After a kill, run the same command again: what was deleted stays deleted |
| Containers and volumes appeared while cleaning | Tests were running. Never use `docker container prune` or `docker volume prune`; delete a fixed list, and only things older than a day |
| The repository checked first did not contain the commits of the images | Search every local clone for the commit before calling an image rebuildable |

**Other sessions share this machine.** Before stopping WSL or deleting caches, check for builds and
tests in progress. Clearing build caches makes everyone's next build slow.
