#!/usr/bin/env bash
# yard.sh: does a real yardr keep a yard here? See README.md. It makes a yard
# in a temporary directory, with an environment that holds nothing of the
# caller's, starts its server and its daemon, and stops both. One line per
# check, "ok" or "FAIL", with what the command printed under a FAIL; a "note"
# line is a fact and no verdict. It exits 1 when a check failed.
#
#     bash contrib/windows-trial/yard.sh [<yardr binary>]
#
# With no binary it builds one from this checkout.
# What cleans up is called by a trap, and some checks by name.
# shellcheck disable=SC2317,SC2329
set -u

here=$(cd "$(dirname "$0")" && pwd) || exit 2
failed=0
ok() { echo "ok   $1"; }
fail() {
  echo "FAIL $1"
  failed=$((failed + 1))
}
note() { echo "note $1"; }
show() { printf '%s\n' "$1" | sed 's/^/     | /'; }

top=$(mktemp -d "${TMPDIR:-/tmp}/yt.XXXXXX") || exit 2
posix=$top
exe=
path=/usr/bin:/bin
windows=
if command -v cygpath >/dev/null 2>&1; then
  windows=1
  exe=.exe
  top=$(cygpath -m "$top")
  # git is beside Git's sh and not with it, in a directory that has changed
  # its name between versions.
  path=$(dirname "$(command -v git)"):/usr/bin:$(cygpath -S)
fi
mkdir "$posix/bin" "$posix/user" "$posix/tmp" "$posix/files" "$posix/repo" || exit 2
bin=$posix/bin/yardr$exe

# timeout is coreutils' where there is one: Windows has another of the name.
limit=
[ ! -x /usr/bin/timeout ] || limit="/usr/bin/timeout 60"

# clean runs a command with the yard's environment alone. Windows programs do
# not start without some of the machine's own variables.
clean() {
  if [ -n "$windows" ]; then
    set -- SYSTEMROOT="${SYSTEMROOT:-C:/Windows}" SYSTEMDRIVE="${SYSTEMDRIVE:-C:}" WINDIR="${WINDIR:-C:/Windows}" \
      COMSPEC="${COMSPEC:-}" PATHEXT="${PATHEXT:-.COM;.EXE;.BAT;.CMD}" USERNAME=trial \
      USERPROFILE="$top/user" APPDATA="$top/user/AppData/Roaming" LOCALAPPDATA="$top/user/AppData/Local" \
      TEMP="$top/tmp" TMP="$top/tmp" "$@"
  fi
  env -i HOME="$top/user" USER=trial PATH="$path" TMPDIR="$top/tmp" YARDR_HOME="$top/y" \
    XDG_CONFIG_HOME="$top/user/c" XDG_STATE_HOME="$top/user/s" GIT_CONFIG_GLOBAL="$top/user/gitconfig" "$@"
}
# yard runs yardr, keeps what it printed in out and its exit code in rc.
yard() {
  # shellcheck disable=SC2086
  out=$(clean $limit "$bin" "$@" 2>&1 </dev/null)
  rc=$?
}
# does <what> <yardr arguments...>: a check that the command succeeds.
does() {
  what=$1
  shift
  yard "$@"
  if [ "$rc" = 0 ]; then ok "$what"; else
    fail "$what: exit $rc"
    show "$out"
  fi
}
# says <what> <text>: a check that the last command printed text.
says() {
  case "$out" in
  *"$2"*) ok "$1" ;;
  *)
    fail "$1: no \"$2\" in"
    show "$out"
    ;;
  esac
}

# ours <pid>: whether the process runs and is of this yard's binary.
ours() {
  [ -n "$1" ] || return 1
  if [ -n "$windows" ]; then
    tasklist //NH //FI "PID eq $1" 2>/dev/null | grep -qi 'yardr\.exe'
  else
    ps -o args= -p "$1" 2>/dev/null | grep -qF "$top/"
  fi
}
kill9() {
  if [ -n "$windows" ]; then taskkill //F //PID "$1" >/dev/null 2>&1; else kill -KILL "$1" 2>/dev/null; fi
}
gone() { ! ours "$1"; }
# within <seconds> <command...>: waits until the command succeeds.
within() {
  left=$(($1 * 5))
  shift
  until "$@"; do
    left=$((left - 1))
    [ "$left" -gt 0 ] || return 1
    sleep 0.2
  done
}
check() {
  what=$1
  shift
  if "$@"; then ok "$what"; else fail "$what"; fi
}

pids=
# started <file>: remembers the server's pid, for finish.
started() {
  server=$(cat "$posix/y/server.pid" 2>/dev/null)
  pids="$pids $server"
}
finish() {
  yard down --yes --handoff-wait 0
  touch "$posix/files/stop" # the loop's own end
  for pid in $pids $(cat "$posix/y/server.pid" 2>/dev/null); do
    ! ours "$pid" || { note "still running at the end, killed: $pid"; kill9 "$pid"; }
  done
  cd / || exit 2
  # What was just stopped may hold its files a moment longer on Windows.
  within 10 rm -rf "$posix" 2>/dev/null || note "left behind: $posix"
}
trap finish EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

note "system: $(uname -a)"
if [ $# -gt 0 ]; then cp "$1" "$bin"; else (cd "$here/../.." && go build -o "$top/bin/yardr$exe" .); fi || exit 2
cd "$posix/files" || exit 2

echo "== the binary"
does "yardr --version" --version
note "version $out"

echo "== the server"
does "server status on a home with no server" server status
says "it says that none runs" "running=false"
does "server start" server start
started
yard server status
says "the server answers on its socket" "running=true"
check "its pid is a process of this yard" ours "$server"
[ -z "$windows" ] || note "who may use the home: $(icacls "$(cygpath -w "$posix/y")" 2>&1 | tr -s '\r\n ' ' ')"

echo "== a yard"
does "init" init --harness claude
# Its agent would need a harness and herdr, which this trial has not.
does "crew rm yardmaster" crew rm yardmaster
does "a plain directory as a depot" depot add files "$top/files" --kind dir
if clean git -C "$top/repo" init -q -b main &&
  clean git -C "$top/repo" -c user.name=t -c user.email=t@example.invalid commit -q --allow-empty -m base; then
  does "a git repository as a depot" depot add code "$top/repo" --base main
else
  fail "a git repository to add"
fi
does "depot list" depot list
says "it names the git depot" code
does "bead create" bead create "First bead" -d files -b "what it is about" -s waiting
bead=$out
does "bead list" bead list
says "it names the bead" "First bead"
does "bead show --json" --json bead show "$bead"
says "it has the body" "what it is about"
echo a file >"$posix/user/note.txt"
does "bead note --file" bead note "$bead" "with a file" --file "$top/user/note.txt"
does "bead history" bead history "$bead"
says "the writer is known" trial

echo "== the store over a stop"
was=$server
does "server stop" server stop
check "its process has ended" within 10 gone "$was"
yard server status
says "status says so" "running=false"
does "a command starts the server again" bead list
started
says "the bead is still there" "First bead"
mkdir -p "$posix/y/backups"
does "store backup" store backup "$top/y/backups/copy.db"
check "the copy is there" test -s "$posix/y/backups/copy.db"
does "server stop" server stop
does "store compact" store compact
does "bead list after it" bead list
started
says "the bead is still there" "First bead"

echo "== a server that was killed"
was=$server
ours "$was" && kill9 "$was"
check "its process has ended" within 10 gone "$was"
if [ -e "$posix/y/yard.sock" ] || [ -L "$posix/y/yard.sock" ]; then note "its socket file is left"; else note "its socket file is gone"; fi
yard server status
says "status says that none runs" "running=false"
does "the next command starts another" bead list
started
says "the bead is still there" "First bead"

echo "== compute"
yard compute -- sh -c 'echo ran; exit 7'
if [ "$rc" = 7 ]; then ok "the command's exit code comes through"; else fail "exit $rc, want 7"; fi
says "so does what it prints" ran

echo "== the daemon and a script group"
# shellcheck disable=SC2016
does "group add, exec" group add work --runner exec --set 'cmd=echo "$YARDR_BEAD" >worked; echo said'
# Its child writes on until it is stopped, or for two minutes at most.
does "group add, a script that does not end" group add loop --runner exec \
  --set 'cmd=(n=0; while [ $n -lt 120 ] && [ ! -e stop ]; do n=$((n+1)); echo $n >beat; sleep 1; done) & wait'
does "route add" route add --stage work --group work
does "route add" route add --stage loop --group loop
does "daemon start" daemon start
yard daemon status
daemon=$(printf '%s\n' "$out" | sed -n 's/.*running (pid \([0-9]*\)).*/\1/p')
pids="$pids $daemon"
check "the daemon runs" ours "$daemon"
does "a bead for the script" bead create "For a script" -d files -s work
bead=$out
wrote() { [ "$(tr -d '\r' 2>/dev/null <"$posix/files/worked")" = "$bead" ]; }
check "the script ran in the depot, for the bead" within 30 wrote
logged() { grep -rqs said "$posix/y/logs/sessions"; }
check "what it said is in the session's log" within 10 logged
ended() {
  yard session list
  case "$out" in *"$bead"*running*) return 1 ;; *) return 0 ;; esac
}
check "its session has ended" within 60 ended
yard session list
note "sessions:"
show "$out"

echo "== yardr down, with a script that runs"
does "a bead for it" bead create "For the loop" -d files -s loop
check "its child runs" within 30 test -s "$posix/files/beat"
yard daemon status
was=$server
does "yardr down --yes" down --yes
show "$out"
check "the daemon has ended" within 10 gone "$daemon"
check "the server has ended" within 10 gone "$was"
sleep 1
beat=$(cat "$posix/files/beat" 2>/dev/null)
sleep 3
check "the script's child has ended" test "$beat" = "$(cat "$posix/files/beat" 2>/dev/null)"

if [ "$failed" != 0 ]; then
  for log in server daemon; do
    echo "== the end of $log.log"
    tail -n 40 "$posix/y/$log.log" 2>/dev/null
  done
  echo "== $failed checks failed"
  exit 1
fi
echo "== every check passed"
