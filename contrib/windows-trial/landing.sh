#!/usr/bin/env bash
# landing.sh: does contrib/assembly/merge-local land a bead under the sh that
# Git for Windows brings? See README.md. It needs bash and git and nothing
# else, makes everything it uses in one temporary directory with a space in its
# name, and starts no yardr. One line per check, "ok" or "FAIL"; a "note" line
# is a fact and no verdict. It exits 1 when a check failed.
# Many functions are called through check and within, by name.
# shellcheck disable=SC2317,SC2329
set -u
# Each background job gets a process group of its own, as the yard gives a
# session: setsid is not in Git for Windows.
set -m

here=$(cd "$(dirname "$0")" && pwd) || exit 2
source_script=$here/../assembly/merge-local
[ -f "$source_script" ] || { echo "landing.sh: no $source_script" >&2; exit 2; }

failed=0
ok() { echo "ok   $1"; }
fail() { echo "FAIL $1"; failed=$((failed + 1)); }
note() { echo "note $1"; }
# check <what> <command...>: one line for whether the command succeeds.
check() {
  what=$1
  shift
  if "$@" >/dev/null 2>&1; then ok "$what"; else fail "$what"; fi
}

top=$(mktemp -d "${TMPDIR:-/tmp}/windows trial.XXXXXX") || exit 2
posix=$top
# A yardr on Windows hands the script Windows paths, so this does too (native,
# as start uses it). git takes the form with slashes, and PATH the other one,
# since its separator is a colon here.
native() { printf '%s\n' "$1"; }
if command -v cygpath >/dev/null 2>&1; then
  native() { cygpath -w "$1"; }
  top=$(cygpath -m "$top")
fi
group=
finish() {
  [ -z "$group" ] || kill -KILL -- "-$group" 2>/dev/null
  cd / && rm -rf "$posix"
}
trap finish EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

export TRIAL=$top
mkdir "$posix/bin" "$posix/scripts" "$posix/tmp" "$posix/tips"

# Nobody's own git settings, and the machine's left in force: core.autocrlf is
# one of those on Windows.
export GIT_CONFIG_GLOBAL=$top/gitconfig
unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE GIT_CONFIG_COUNT GIT_CONFIG_PARAMETERS
git config --global user.name trial
git config --global user.email trial@example.invalid
git config --global init.defaultBranch main
git config --global advice.detachedHead false

note "system: $(uname -a)"
note "bash $BASH_VERSION, $(git --version), core.autocrlf=$(git config core.autocrlf || echo unset), MSYS_NO_PATHCONV=${MSYS_NO_PATHCONV-unset}"
missing=
for tool in awk sed grep tail head wc sort cut paste find mktemp uptime ps nproc df \
  flock setsid mkfifo nohup timeout jq gh; do
  command -v "$tool" >/dev/null 2>&1 || missing="$missing $tool"
done
note "tools of the assembly scripts and the gate not on PATH:${missing:- none}"

script=$top/scripts/merge-local
tr -d '\r' <"$source_script" >"$script"
chmod +x "$script"
cmp -s "$source_script" "$script" ||
  note "merge-local is checked out with CRLF, which no sh runs; the trial runs a copy without"

# The stand-in yardr: what merge-local asks, answered from files, and every
# move the script makes written down in calls.
cat >"$posix/bin/yardr" <<'STUB'
#!/bin/sh
words="$*"
case "$words" in *"--note -"*) text=$(cat) ;; *) text= ;; esac
case "$1 ${2:-}" in
"prime --bead")
  printf '{\n  "next": {\n    "outcomes": [\n      {\n        "name": "failed"\n      }\n    ]\n  }\n}\n' ;;
"bead show")
  printf '{\n  "id": "%s",\n  "type": "task",\n  "title": "Change %s",\n  "metadata": {\n    "tip": "%s"\n  }\n}\n' \
    "$3" "$3" "$(cat "$TRIAL/tips/$3")" ;;
"bead update") printf '%s' "${5#tip=}" >"$TRIAL/tips/$3" ;;
"link list") echo '[]' ;;
"compute --weight")
  while [ "$1" != -- ]; do shift; done
  shift
  exec "$@" ;;
"bead note" | "bead hold" | "bead done" | "bead advance" | "bead close" | mail*)
  printf '%s\n' "$words" "$text" >>"$TRIAL/calls" ;;
esac
STUB
chmod +x "$posix/bin/yardr"
export PATH="$posix/bin:$PATH"
unset YARDR_BIN YARDR_HOME YARDR_TRAIN YARDR_DEPOT_KIND YARDR_NOTIFY MERGE_LOCAL_RESTARTS

git init -q --bare "$top/origin.git"
git clone -q "$top/origin.git" "$top/depot" 2>/dev/null
mkdir "$posix/depot/.yardr"
# The gate does what the file mode says. hang leaves a child of its own
# running, as a go test does its test binaries.
cat >"$posix/depot/.yardr/test" <<'GATE'
#!/bin/sh
echo "trial gate: mode $(cat "$TRIAL/mode"), YARDR_LANDING=${YARDR_LANDING:-}"
case $(cat "$TRIAL/mode") in
pass) exit 0 ;;
hang)
  sleep 600 &
  echo "$!" >"$TRIAL/child"
  wait
  ;;
esac
echo "--- FAIL: TestTrial"
exit 1
GATE
chmod +x "$posix/depot/.yardr/test"
echo base >"$posix/depot/README"
git -C "$top/depot" add . 2>/dev/null
git -C "$top/depot" update-index --chmod=+x .yardr/test
git -C "$top/depot" commit -q -m "base"
git -C "$top/depot" push -q origin main

# bead <id> [gate]: its branch in a worktree with one commit, reviewed as it
# is. With gate, the commit also makes the branch's own gate say yes.
bead() {
  git -C "$top/depot" worktree add -q -b "yard/$1" "$top/worktrees/$1" main
  echo "$1" >"$posix/worktrees/$1/$1.txt"
  if [ -n "${2:-}" ]; then printf '#!/bin/sh\nexit 0\n' >"$posix/worktrees/$1/.yardr/test"; fi
  git -C "$top/worktrees/$1" add . 2>/dev/null
  git -C "$top/worktrees/$1" commit -q -m "add $1"
  git -C "$top/worktrees/$1" rev-parse HEAD | tr -d '\n' >"$posix/tips/$1"
}
# start <id> <mode>: merge-local for the bead, started as the exec runner does
# it (sh -c, a group of its own) and as the starter line sets it up.
start() {
  echo "$2" >"$posix/mode"
  rm -f "$posix/child"
  : >"$posix/calls"
  before=$(git -C "$top/origin.git" rev-parse main)
  YARDR_BEAD=$1 YARDR_DEPOT=trial YARDR_DEPOT_PATH=$(native "$top/depot") YARDR_BASE=main \
    YARDR_BRANCH=yard/$1 YARDR_WORKTREE=$(native "$top/worktrees/$1") YARDR_TYPE=task \
    YARDR_TEST=.yardr/test YARDR_TEST_TIMEOUT=${limit:-600} TMPDIR=$top/tmp \
    sh -c "YARDR_PUSH=origin YARDR_LAND=squash '$(native "$script")'" </dev/null >"$posix/out" 2>&1 &
  group=$!
}
# within <seconds> <command...>: whether it succeeds before the time is up.
within() {
  end=$((SECONDS + $1))
  shift
  until "$@" >/dev/null 2>&1; do
    [ "$SECONDS" -lt "$end" ] || return 1
    sleep 0.2
  done
}
gate_runs() { [ -s "$posix/child" ] || over; }
over() { ! kill -0 "$group"; }
group_gone() { ! kill -0 -- "-$group"; }
# ended <what>: waits for the script, and takes away what is left of it.
ended() {
  check "$1: the script ended by itself or by the stop" within 300 over
  wait "$group" 2>/dev/null
}
clear_group() {
  kill -KILL -- "-$group" 2>/dev/null
  group=
}
# show prints the script's output when a check of this landing failed.
show() {
  [ "$failed" = "$1" ] || sed 's/^/     | /' "$posix/out"
}
landed() { git -C "$top/origin.git" cat-file -e "main:$1.txt"; }
not_landed() {
  [ "$(git -C "$top/origin.git" rev-parse main)" = "$before" ] &&
    [ "$(git -C "$top/depot" rev-parse main)" = "$before" ]
}
called() { grep -q -e "$1" "$posix/calls"; }
no_files() { [ -z "$(ls -A "$posix/tmp")" ]; }
no_locks() {
  [ -z "$(find "$posix/depot/.git" "$posix/origin.git" -name '*.lock')" ]
}

echo "== what the script stands on"
lists_itself() { ps -A -o pid= -o ppid= | awk -v p="$$" '$1 == p { f = 1 } END { exit !f }'; }
check "ps lists processes with their parents (-A -o pid= -o ppid=), by which a run's processes are found" lists_itself
base_gate() { [ "$(git -C "$top/depot" cat-file -t "refs/heads/main:.yardr/test")" = blob ]; }
check "git is given refs/heads/main:.yardr/test as it is written" base_gate
high_fds() { (eval 'exec 10>&-') && [ -e /dev/fd/0 ]; }
check "sh closes descriptors above 9 and /dev/fd lists them" high_fds

echo "== landing 1: a green gate, on a base that moved at the origin"
was=$failed
bead t-1
git clone -q "$top/origin.git" "$top/other"
echo more >"$posix/other/more.txt"
git -C "$top/other" add . 2>/dev/null
git -C "$top/other" commit -q -m "more"
git -C "$top/other" push -q origin main
start t-1 pass
ended 1
check "1: origin's main holds the change" landed t-1
check "1: it holds what was pushed there meanwhile" git -C "$top/origin.git" cat-file -e main:more.txt
subject() { [ "$(git -C "$top/origin.git" log -1 --format=%s main)" = "chore: Change t-1 (t-1)" ]; }
check "1: it is one commit, with the bead's title" subject
check "1: the bead went to merged" called '^bead advance t-1 --to merged'
check "1: the base's copy of the gate judged it" grep -q "tests on yard/t-1 at .*: the base's copy of" "$posix/out"
check "1: no process of the script is left" within 10 group_gone
check "1: no temporary file is left" no_files
clear_group
show "$was"

echo "== landing 2: a red gate"
was=$failed
bead t-2
start t-2 fail
ended 2
check "2: nothing landed" not_landed
check "2: the bead went back as failed" called '^bead done t-2 --outcome failed'
check "2: the note names the failing test" called 'FAIL: TestTrial'
clear_group
show "$was"

echo "== landing 3: stopped by TERM to its group while the gate runs"
was=$failed
bead t-4
start t-4 hang
within 300 gate_runs
check "3: the gate started" test -s "$posix/child"
kill -TERM -- "-$group" 2>/dev/null
ended 3
check "3: nothing landed" not_landed
check "3: no process of the script is left" within 10 group_gone
check "3: no temporary file is left" no_files
check "3: no lock file is left in a repository" no_locks
clear_group
start t-4 pass
ended "3, again"
check "3: the same bead lands when it is run again" landed t-4
clear_group
show "$was"

echo "== landing 4: killed while the gate runs, as a stop without signals does"
was=$failed
bead t-5
start t-5 hang
within 300 gate_runs
check "4: the gate started" test -s "$posix/child"
kill -KILL -- "-$group" 2>/dev/null
ended 4
check "4: nothing landed" not_landed
check "4: no process of the script is left" within 10 group_gone
check "4: no lock file is left in a repository" no_locks
note "4: temporary files left, since no trap ran: $(find "$posix/tmp" -type f | wc -l | tr -d ' ')"
rm -f "$posix"/tmp/*
clear_group
start t-5 pass
ended "4, again"
check "4: the same bead lands when it is run again" landed t-5
clear_group
show "$was"

echo "== landing 5: a gate that runs past its deadline"
was=$failed
bead t-6
limit=5 start t-6 hang
ended 5
check "5: the gate started" test -s "$posix/child"
check "5: nothing landed" not_landed
check "5: the note says the deadline passed" called 'ran past their deadline'
check "5: no process of the gate is left" within 10 group_gone
clear_group
show "$was"

# Last, since a branch that got through would leave its gate to the others.
echo "== landing 6: a red gate, on a branch whose own copy of the gate says yes"
was=$failed
bead t-7 gate
start t-7 fail
ended 6
check "6: the base's copy judged it, and nothing landed" not_landed
clear_group
show "$was"

if [ "$failed" = 0 ]; then
  echo "== every check passed"
else
  echo "== $failed failed"
  exit 1
fi
