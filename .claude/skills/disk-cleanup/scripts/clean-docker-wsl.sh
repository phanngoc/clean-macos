#!/usr/bin/env bash
# Clean Docker data inside WSL. Run from Git Bash on Windows.
#
#   clean-docker-wsl.sh                  preview (read-only)
#   clean-docker-wsl.sh --yes            delete build cache and old dated build images
#   clean-docker-wsl.sh --yes --volumes  also anonymous volumes no container uses (DATA IS LOST)
#
# Options: --keep N (newest builds to keep, default 3), --hours H (spare volumes younger than H
# hours, default 24), -d DISTRO. Never touched: named volumes, containers, images in use.
set -euo pipefail
export MSYS_NO_PATHCONV=1 WSL_UTF8=1
die() { echo "error: $*" >&2; exit 1; }

yes=0 volumes=0 keep=3 hours=24 distro=()
while [ $# -gt 0 ]; do
  case "$1" in
    --yes) yes=1 ;;
    --volumes) volumes=1 ;;
    --keep) keep=${2:-}; shift ;;
    --hours) hours=${2:-}; shift ;;
    -d) [ $# -ge 2 ] || die "-d needs a distro name"; distro=(-d "$2"); shift ;;
    -h|--help) sed -n '2,9p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
    *) die "unknown argument: $1" ;;
  esac
  shift
done
[[ $keep =~ ^[1-9][0-9]*$ ]] || die "--keep needs a number of 1 or more"
[[ $hours =~ ^[0-9]+$ ]] || die "--hours needs a number"
[ -z "${WSL_DISTRO_NAME:-}" ] || die "this is WSL's bash; use Git Bash or clean-all.cmd"

# The remote part is one function, so nothing it runs can swallow the rest of the script from stdin.
wsl.exe "${distro[@]}" -- bash -s -- "$yes" "$volumes" "$keep" "$hours" <<'REMOTE'
main() {
  local yes=$1 volumes=$2 keep=$3 hours=$4 tmp rc=0
  timeout 20 docker info >/dev/null 2>&1 || { echo "error: docker is not running in WSL" >&2; return 1; }
  tmp=$(mktemp -d); trap "rm -rf '$tmp'" EXIT
  echo "== docker now"; timeout 90 docker system df

  # Builds tagged YYYYMMDD-HHMM-<commit>, grouped by repository owner: keep the newest, and delete
  # an older one only if its commit is still in a local repository (so it can be built again).
  docker images --format '{{.Repository}}:{{.Tag}}' |
    grep -E ':20[0-9]{6}-[0-9]{4}-[0-9a-f]{7,40}$' > "$tmp/tags"
  find ~ -maxdepth 3 -name .git -not -path '*/node_modules/*' 2>/dev/null | sed 's#/\.git$##' > "$tmp/repos"
  : > "$tmp/rmi"; : > "$tmp/skip"
  local owner tag dir found
  for owner in $(sed 's#[^/]*$##' "$tmp/tags" | sort -u); do
    for tag in $(grep "^$owner[^/]*$" "$tmp/tags" | sed 's/.*://' | sort -ru | tail -n +$((keep + 1))); do
      found=0
      while read -r dir; do
        git -C "$dir" cat-file -e "${tag##*-}^{commit}" 2>/dev/null </dev/null && { found=1; break; }
      done < "$tmp/repos"
      if [ $found = 1 ]; then grep "^$owner[^/]*:$tag$" "$tmp/tags" >> "$tmp/rmi"; else echo "$tag" >> "$tmp/skip"; fi
    done
  done
  echo "== old builds: $(wc -l < "$tmp/rmi") tags to delete, newest $keep kept, $(wc -l < "$tmp/skip") skipped (commit not found locally)"

  # Anonymous, unused and older than the limit: running tests create new ones all the time.
  local limit; limit=$(( $(date +%s) - hours * 3600 ))
  docker volume ls -qf dangling=true | grep -E '^[0-9a-f]{64}$' |
    xargs -r docker volume inspect --format '{{.Name}} {{.CreatedAt}}' 2>/dev/null |
    while read -r name at; do [ "$(date -d "$at" +%s)" -lt "$limit" ] && echo "$name"; done > "$tmp/vol"
  echo "== unused anonymous volumes older than ${hours}h: $(wc -l < "$tmp/vol")$([ "$volumes" = 1 ] || echo ' (kept; add --volumes to delete them and their data)')"

  if [ "$yes" != 1 ]; then echo "Preview only. Repeat with --yes to delete."; return 0; fi
  # No -f anywhere: docker refuses what a container still uses.
  xargs -r -n 20 docker rmi < "$tmp/rmi" > "$tmp/out" 2> "$tmp/err" || rc=1
  [ "$volumes" != 1 ] || xargs -r -n 20 docker volume rm < "$tmp/vol" >> "$tmp/out" 2>> "$tmp/err" || rc=1
  docker builder prune -af </dev/null 2>> "$tmp/err" | tail -1 || rc=1
  if [ -s "$tmp/err" ]; then echo "refused or failed:"; cut -c1-200 "$tmp/err" | head -10; fi
  echo "== docker after"; timeout 90 docker system df
  return $rc
}
main "$@"
REMOTE
