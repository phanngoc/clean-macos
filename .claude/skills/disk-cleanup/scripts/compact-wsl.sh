#!/usr/bin/env bash
# Return space freed inside WSL to the Windows drive. Run from Git Bash on Windows; from PowerShell
# or cmd use compact-wsl.cmd (there, plain `bash` is WSL's own bash).
#
#   compact-wsl.sh                 status only (read-only)
#   compact-wsl.sh trim            fstrim; WSL keeps running, no admin needed
#   compact-wsl.sh full --yes      SHUTS DOWN WSL, then compacts with diskpart (UAC prompt)
#
# Options: -d DISTRO (default: the default WSL distro)
set -euo pipefail
export MSYS_NO_PATHCONV=1 WSL_UTF8=1

die() { echo "error: $*" >&2; exit 1; }
usage() { sed -n '2,9p' "$0" | sed 's/^# \{0,1\}//'; }

mode=status yes=0 DISTRO=
while [ $# -gt 0 ]; do
  case "$1" in
    status|trim|full) mode=$1 ;;
    --yes) yes=1 ;;
    -d) [ $# -ge 2 ] || die "-d needs a distro name"; DISTRO=$2; shift ;;
    -h|--help) usage; exit 0 ;;
    *) usage >&2; die "unknown argument: $1" ;;
  esac
  shift
done
# Inside WSL, `wsl --shutdown` would kill this script half way, and exports do not reach powershell.exe.
if [ -n "${WSL_DISTRO_NAME:-}" ] || grep -qi microsoft /proc/version 2>/dev/null; then
  die "this is WSL's bash. From PowerShell run: .\\.claude\\skills\\disk-cleanup\\scripts\\compact-wsl.cmd $mode"
fi
command -v powershell.exe >/dev/null && command -v wsl.exe >/dev/null || die "needs Windows with WSL (Git Bash)"
export DISTRO
ps() { powershell.exe -NoProfile -NonInteractive -ExecutionPolicy Bypass -Command "$1" | tr -d '\r'; }

# Name and disk file of the distro, from the registry.
info=$(ps '
$k = "HKCU:\Software\Microsoft\Windows\CurrentVersion\Lxss"
$def = (Get-ItemProperty $k).DefaultDistribution
$d = Get-ChildItem $k | ForEach-Object { Get-ItemProperty $_.PSPath } | Where-Object {
  if ($env:DISTRO) { $_.DistributionName -eq $env:DISTRO } else { $_.PSChildName -eq $def } } | Select-Object -First 1
if ($d) {
  $f = $d.VhdFileName; if (-not $f) { $f = "ext4.vhdx" }
  $d.DistributionName; Join-Path ($d.BasePath -replace "^\\\\\?\\", "") $f
}')
DISTRO=$(sed -n 1p <<<"$info"); VHDX=$(sed -n 2p <<<"$info")
[ -n "$DISTRO" ] && [ -n "$VHDX" ] || die "WSL distro not found"
export DISTRO VHDX

# "logical allocated free sparse", sizes in MiB. A sparse file occupies `allocated`, not `logical`.
measure() {
  ps '
$ErrorActionPreference = "Stop"
Add-Type -Namespace W -Name K -MemberDefinition "[DllImport(`"kernel32.dll`",CharSet=CharSet.Unicode)] public static extern uint GetCompressedFileSizeW(string f, out uint h);"
$i = Get-Item -LiteralPath $env:VHDX
$h = [uint32]0; $l = [W.K]::GetCompressedFileSizeW($env:VHDX, [ref]$h)
$free = (New-Object IO.DriveInfo $env:VHDX.Substring(0,1)).AvailableFreeSpace
$sparse = [int](($i.Attributes -band [IO.FileAttributes]::SparseFile) -ne 0)
"{0} {1} {2} {3}" -f [math]::Floor($i.Length/1MB), [math]::Floor(($h*4294967296+$l)/1MB), [math]::Floor($free/1MB), $sparse'
}
gb() { awk -v m="$1" 'BEGIN{printf "%.1f GB", m/1024}'; }
read_sizes() { local m; m=$(measure); read -r logical alloc free sparse <<<"$m"; [ -n "${sparse:-}" ] || die "cannot measure $VHDX"; }
in_wsl() { wsl.exe -d "$DISTRO" -u root -- "$@" | tr -d '\r'; }

read_sizes
alloc0=$alloc free0=$free sparse0=$sparse
used=$(in_wsl df -BM --output=used / | tail -1 | tr -dc 0-9)
gain=$((alloc > used ? alloc - used : 0))
echo "distro:              $DISTRO"
echo "disk file:           $VHDX"
echo "file size:           $(gb "$logical") (sparse: $([ "$sparse" = 1 ] && echo yes || echo no))"
echo "occupied on Windows: $(gb "$alloc")"
echo "used inside WSL:     $(gb "$used")"
echo "reclaimable, at most: $(gb "$gain")"
echo "Windows drive free:  $(gb "$free")"

report() {
  read_sizes
  echo "occupied on Windows: $(gb "$alloc0") -> $(gb "$alloc")"
  echo "Windows drive free:  $(gb "$free0") -> $(gb "$free")"
}

case "$mode" in
  trim)
    echo "== fstrim (WSL keeps running)"
    in_wsl fstrim -v /
    report
    [ "$sparse" = 1 ] || echo "note: the file is not sparse, so only 'full' shrinks it"
    ;;
  full)
    echo "== running containers (all of them will stop)"
    in_wsl sh -c 'command -v docker >/dev/null && timeout 20 docker ps --format "{{.Names}}  {{.Status}}" || true'
    echo "== builds or tests in progress"
    in_wsl ps -eo etime,args | grep -E '(^|[ /])(cargo|rustc|pytest|docker (build|push)|go (build|test)|[^ ]*ci[0-9]*\.sh)( |$)' | cut -c1-120 || echo "none seen"
    if [ "$yes" != 1 ]; then
      echo "Nothing changed. 'full' shuts down WSL; repeat with --yes once the user agrees."
      exit 3
    fi
    # diskpart refuses sparse files, and clearing the flag allocates the holes first.
    if [ "$sparse" = 1 ]; then
      need=$((logical - alloc + 5120))
      [ "$free" -gt "$need" ] || die "needs $(gb "$need") free to un-sparse the file first; use 'trim'"
    fi
    in_wsl fstrim -v /

    # Scheduled tasks that run wsl.exe (e.g. a daemon with restart-on-failure) bring WSL straight
    # back, so pause them and always resume them on exit.
    tmp= TASKS=
    cleanup() {
      [ -z "$tmp" ] || rm -rf "$tmp"
      [ -z "$TASKS" ] || ps '$env:TASKS -split "\|" | ForEach-Object {
        try { Enable-ScheduledTask -TaskName $_ -ErrorAction Stop | Out-Null; "resumed task: $_" }
        catch { "COULD NOT resume task, run: Enable-ScheduledTask -TaskName ""$_""" } }'
    }
    trap cleanup EXIT; trap 'exit 130' INT TERM
    TASKS=$(ps '(Get-ScheduledTask -TaskPath "\" | Where-Object { $_.State -ne "Disabled" -and
      (($_.Actions | ForEach-Object { "$($_.Execute) $($_.Arguments)" }) -match "\bwsl\.exe\b") } | ForEach-Object {
        try { $_ | Disable-ScheduledTask -ErrorAction Stop | Out-Null; $_.TaskName } catch {} }) -join "|"')
    export TASKS
    [ -z "$TASKS" ] || echo "paused tasks: $TASKS"

    stopped=0
    for try in 1 2 3 4 5; do
      echo "== stopping WSL (try $try of 5)"
      wsl.exe --shutdown || true
      ps 'Stop-Process -Name wsl -Force -ErrorAction SilentlyContinue; exit 0'
      sleep 3
      if wsl.exe -l --running -q 2>/dev/null | tr -d '\r' | grep -qxF "$DISTRO"; then continue; fi
      if [ "$sparse" = 1 ]; then
        wsl.exe --manage "$DISTRO" --set-sparse false || continue
        read_sizes
        [ "$sparse" = 0 ] || continue
      fi
      stopped=1; break
    done
    [ "$stopped" = 1 ] || die "WSL keeps starting again, or its file is in use; see which programs run wsl.exe"
    tmp=$(mktemp -d)
    printf 'select vdisk file="%s"\r\nattach vdisk readonly\r\ncompact vdisk\r\ndetach vdisk\r\n' "$VHDX" > "$tmp/compact.txt"
    cat > "$tmp/compact.ps1" <<'PS'
param([string]$Dir, [string]$Vhdx)
# Once diskpart holds the file WSL cannot start, so only the moment before it needs retries.
foreach ($try in 1..5) {
  wsl.exe --shutdown | Out-Null
  Start-Sleep -Seconds 2
  diskpart.exe /s "$Dir\compact.txt" *> "$Dir\log.txt"
  $code = $LASTEXITCODE
  if ($code -eq 0) { break }
  Dismount-DiskImage -ImagePath $Vhdx -ErrorAction SilentlyContinue | Out-Null
}
exit $code
PS
    WORK=$(cygpath -w "$tmp"); export WORK
    echo "== diskpart compact (accept the UAC prompt; do not start WSL until it ends)"
    rc=0
    ps '
try {
  $a = "-NoProfile -ExecutionPolicy Bypass -File `"$env:WORK\compact.ps1`" -Dir `"$env:WORK`" -Vhdx `"$env:VHDX`""
  $p = Start-Process powershell.exe -Verb RunAs -Wait -PassThru -WindowStyle Hidden -ArgumentList $a
  exit $p.ExitCode
} catch { Write-Output "elevation refused: $_"; exit 1 }' || rc=$?
    [ ! -f "$tmp/log.txt" ] || iconv -f UTF-16LE -t UTF-8 "$tmp/log.txt" 2>/dev/null | tail -8 || true
    report
    [ "$sparse0" = 0 ] || echo "note: sparse mode is now off, so 'trim' no longer shrinks the file"
    [ "$rc" = 0 ] || die "compact failed (exit $rc)"
    echo "done; start WSL again with: wsl -d $DISTRO"
    ;;
esac
