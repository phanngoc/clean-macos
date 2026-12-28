#!/usr/bin/env bash
# One command for the usual cleanup: Windows caches, then Docker in WSL, then trim the WSL disk.
#
#   clean-all.sh                  preview (deletes nothing)
#   clean-all.sh --yes            delete what cleanmind ticks from your habits, Docker build cache
#                                 and old dated build images
#   clean-all.sh --yes --volumes  also unused anonymous Docker volumes (DATA IS LOST)
#
# From PowerShell or cmd use clean-all.cmd. Never shuts down WSL; for that see compact-wsl.sh full.
set -uo pipefail
here=$(cd "$(dirname "$0")" && pwd)
root=$(cd "$here/../../../.." && pwd)
yes=0 docker_args=()
for a in "$@"; do
  case "$a" in
    --yes) yes=1; docker_args+=(--yes) ;;
    --volumes) docker_args+=(--volumes) ;;
    -h|--help) sed -n '2,9p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
    *) echo "error: unknown argument: $a" >&2; exit 1 ;;
  esac
done
[ -z "${WSL_DISTRO_NAME:-}" ] || { echo "error: this is WSL's bash; use Git Bash or clean-all.cmd" >&2; exit 1; }

cli="$root/cleanmind/cleanmind.exe"
[ -x "$cli" ] || (cd "$root/cleanmind" && go build -o cleanmind.exe .) || exit 1
free() { df -BG "${SYSTEMDRIVE:-C:}/" | awk 'END{print $4}'; }
before=$(free) failed=()

echo "##### 1/3 Windows caches"
if [ $yes = 1 ]; then "$cli" run --full --yes; else "$cli" suggest --full; fi || failed+=("Windows caches")
echo; echo "##### 2/3 Docker in WSL"
"$here/clean-docker-wsl.sh" "${docker_args[@]}" || failed+=("Docker")
echo; echo "##### 3/3 WSL disk file"
"$here/compact-wsl.sh" $([ $yes = 1 ] && echo trim || echo status) || failed+=("WSL disk")

echo; echo "Windows drive free: $before -> $(free)"
if [ ${#failed[@]} -gt 0 ]; then printf 'failed: %s\n' "${failed[@]}" >&2; exit 1; fi
[ $yes = 1 ] || echo "Preview only. Repeat with --yes to delete."
