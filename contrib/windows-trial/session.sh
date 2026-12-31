#!/usr/bin/env bash
# session.sh: goes the way of CHECKLIST.html on a Windows runner. See README.md.
#
#     bash contrib/windows-trial/session.sh <folder> <PATH> unsigned|standin
#
# <folder> is the unpacked zip, <PATH> the PATH a person's window has, in the
# form with slashes, with a claude on it. unsigned: Claude Code with no login,
# to see how far a bead in new gets. standin: a program named claude does the
# agent's part, and the bead goes to merged. One line per check, "ok" or "FAIL";
# a "note" line is a fact and no verdict. It exits 1 when a check failed.
# Some checks are called by name.
# shellcheck disable=SC2317,SC2329
set -u
folder=$(cd "$1" && pwd) || exit 2
path=$2
how=$3
win=$(cygpath -w "$folder")
site=http://127.0.0.1:18791
jar=$(mktemp)
began=$(mktemp)

failed=0
ok() { echo "ok   $1"; }
fail() {
  echo "FAIL $1"
  failed=$((failed + 1))
}
note() { echo "note $1"; }
check() {
  what=$1
  shift
  if "$@"; then ok "$what"; else fail "$what"; fi
}
# within <seconds> <command...>: waits until the command succeeds.
within() {
  end=$((SECONDS + $1))
  shift
  until "$@"; do
    [ "$SECONDS" -lt "$end" ] || return 1
    sleep 1
  done
}
show() { sed 's/^/     | /'; }

# What a window of the account has. Windows takes the name of a variable in
# either case, and which one a shell sees differs.
window=()
for name in SystemRoot SystemDrive windir ComSpec PATHEXT USERNAME USERPROFILE HOMEDRIVE HOMEPATH APPDATA LOCALAPPDATA \
  ProgramData ProgramFiles OS PROCESSOR_ARCHITECTURE NUMBER_OF_PROCESSORS; do
  value=$(env | grep -i "^$name=" | head -n 1 | cut -d= -f2-)
  [ -z "$value" ] || window+=("$name=$value")
done
window+=("TEMP=$(cygpath -w "$TEMP")" "TMP=$(cygpath -w "$TEMP")")
# person runs a command with that, and nothing of this script's or the
# workflow's.
person() { env -i PATH="$path" "${window[@]}" "$@"; }
# clicks <file.cmd>: a double-click on it.
clicks() { (cd "$folder" && person "$(cygpath -S)/cmd.exe" //d //c "$1" </dev/null 2>&1); }
# in_yard <program> <arguments...>: a program of the folder, as the .cmd files run it.
in_yard() {
  program=$1
  shift
  person YARDR_HOME="$win\\data\\yard" YARDR_ACTOR=tester XDG_CONFIG_HOME="$win\\data\\config" \
    XDG_STATE_HOME="$win\\data\\state" "$folder/bin/$program.exe" "$@" 2>&1 </dev/null | tr -d '\r'
}
stage() { in_yard yardr --json bead show "$bead" | jq -r .stage 2>/dev/null; }
at() { [ "$(stage)" = "$1" ]; }
panes() { in_yard herdr --session yardr-trial pane list | grep -o '"pane_id":"[^"]*"' | cut -d'"' -f4 | sort -u; }
screens() {
  for pane in $(panes); do
    echo "== pane $pane"
    in_yard herdr --session yardr-trial pane read "$pane" --source visible
  done
}
# press <bead> <field> <value>: the button of the bead's page that sends it,
# with what the page's form carries. A page that refuses is a failed check, and
# the bead is moved by the command then, so that the rest is still tried.
hidden() { grep -o "name=\"$1\" value=\"[^\"]*\"" <<<"$form" | head -n 1 | cut -d'"' -f4; }
press() {
  curl -s -o /dev/null -c "$jar" "$(in_yard yardr web open --print)"
  form=$(curl -s -b "$jar" "$site/beads/$1")
  code=$(curl -s -o /dev/null -w '%{http_code}' -b "$jar" -H "Origin: $site" --data-urlencode "rev=$(hidden rev)" \
    --data-urlencode "csrf=$(hidden csrf)" --data-urlencode "$2=$3" "$site/beads/$1")
  [ "$code" != 303 ] || return 0
  note "the page answered $code; the command moves the bead"
  if [ "$2" = to ]; then in_yard yardr bead advance "$1" --to "$3"; else in_yard yardr bead "done" "$1" --outcome "$3"; fi | show
  return 1
}
# running lists the programs of the folder that run, and any claude.
running() {
  powershell.exe -NoProfile -Command \
    "Get-Process | Where-Object { \$_.Path -like '$win\\*' -or \$_.Name -eq 'claude' } | ForEach-Object { \"\$(\$_.Id) \$(\$_.Path)\" }" | tr -d '\r' | grep .
}
# reaches <seconds> <stage>: waits for the bead to come to the stage, and gives
# up at the first session that failed. watched holds the last screens that had
# more than the pane's own shell to show.
watched=
reaches() {
  end=$((SECONDS + $1))
  until at "$2"; do
    now=$(screens)
    [ "$(wc -l <<<"$now")" -le "$(wc -l <<<"$watched")" ] || watched=$now
    grep -q 'state=failed' "$folder/data/yard/daemon.log" && return 1
    [ "$SECONDS" -lt "$end" ] || return 1
    sleep 1
  done
}
none_runs() { ! running >/dev/null; }

echo "== start.cmd"
out=$(clicks start.cmd)
code=$?
printf '%s\n' "$out" | show
check "it says STARTED" grep -q '^STARTED' <<<"$out"
[ "$code" = 0 ] || fail "start.cmd: exit $code"
if [ "$failed" != 0 ]; then
  show <"$folder/data/setup.log"
  clicks collect.cmd | show
  cat "$folder/report.txt"
  clicks stop.cmd | show
  echo "== nothing started, so the rest was not tried"
  exit 1
fi
bead=$(in_yard yardr --json bead list --all | jq -r '.[0].id' 2>/dev/null)
note "the bead: $bead, in $(stage)"
check "it waits in backlog" at backlog
check "the page answers" test "$(curl -s -o /dev/null -w '%{http_code}' "$site/")" = 200

echo "== the bead is started on its page"
check "the page takes the move to new" press "$bead" to new

if [ "$how" = unsigned ]; then
  asks() { screens | grep -qiE 'select login method|paste code here|log in|sign in'; }
  check "a pane shows Claude Code at its sign-in" within 120 asks
  screens | show
  note "herdr lists: $(in_yard herdr --session yardr-trial workspace list | jq -c '[.result.workspaces[].label]')"
  check "the bead has a worktree" test -f "$folder/data/yard/worktrees/sample/$bead/notes.txt"
  in_yard yardr session list | show
else
  check "it gets to clear" reaches 240 clear
  note "it is in $(stage)"
  if [ "$(stage)" != clear ]; then
    grep -E 'state=(failed|died)' "$folder/data/yard/daemon.log" | show
    in_yard yardr bead show "$bead" | show
  fi
  printf '%s\n' "$watched" | show
  if at clear; then
    check "the page takes the yes at clear" press "$bead" outcome "done"
    check "it gets to merged" within 180 at merged
  else
    fail "the yes at clear and the landing were not tried"
  fi
  note "it is in $(stage)"
  two_lines() { [ "$(tr -d '\r' <"$folder/data/sample/notes.txt" | tr '\n' ' ')" = "one two " ]; }
  check "the sample's notes.txt has the line" two_lines
  landed=$(git -C "$folder/data/origin.git" log -1 --format=%B main 2>&1)
  printf '%s\n' "$landed" | show
  check "the origin has it, with the yard's trailer" grep -q "^Yardr-Bead: $bead" <<<"$landed"
  hooked=$(git -C "$folder/data/sample" log -1 --format=%B "yard/$bead" 2>&1)
  printf '%s\n' "$hooked" | show
  gone() { [ ! -e "$folder/data/yard/worktrees/sample/$bead" ]; }
  if within 60 gone; then note "its worktree is gone"; else note "its worktree is still there"; fi
fi

echo "== collect.cmd"
out=$(clicks collect.cmd)
printf '%s\n' "$out" | show
check "it says COLLECTED" grep -q '^COLLECTED' <<<"$out"
echo "::group::report.txt"
cat "$folder/report.txt"
echo "::endgroup::"
token=$(in_yard yardr web open --print | sed 's/.*token=//')
check "the report has no token of the page" test "$(grep -cF "$token" "$folder/report.txt")" = 0

echo "== stop.cmd, start.cmd again, stop.cmd"
# Asked before the stop: a yardr command starts the server it finds none of.
was=$(stage)
out=$(clicks stop.cmd)
printf '%s\n' "$out" | show
check "it says STOPPED" grep -q '^STOPPED' <<<"$out"
check "nothing runs any more" within 20 none_runs
running | show
out=$(clicks start.cmd)
check "the second start says STARTED" grep -q '^STARTED' <<<"$out"
check "it has the same bead" test "$(in_yard yardr --json bead list --all | jq -r '.[].id' 2>/dev/null)" = "$bead"
note "the bead was in $was and is in $(stage)"
out=$(clicks stop.cmd)
check "the second stop says STOPPED" grep -q '^STOPPED' <<<"$out"
check "nothing runs any more" within 20 none_runs

echo "== the folder is deleted"
cd / || exit 2
check "it can be" within 20 rm -rf "$folder"
note "changed outside it, in the account's home:"
find "$(cygpath "$USERPROFILE")" -newer "$began" -type f 2>/dev/null | grep -viE '/(Temp|Edge|INetCache|Microsoft)/' | head -n 40 | show

if [ "$failed" != 0 ]; then
  echo "== $failed checks failed"
  exit 1
fi
echo "== every check passed"
