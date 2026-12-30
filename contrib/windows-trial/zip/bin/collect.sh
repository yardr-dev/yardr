#!/bin/sh
# collect.sh: what a person sends back, as one text file. It reads the trial's
# own folder and what the programs say of themselves, no environment and no
# settings of the account's. The home directory, mail addresses and the token of
# the yard's page are taken out of what it writes.
set -u
cd "$TRIAL" || exit 1
home=$(printf '%s' "${USERPROFILE:-$HOME}" | sed 's/[][\\.*^$|]/\\&/g')
slashed=$(printf '%s' "${USERPROFILE:-$HOME}" | tr '\134' '/' | sed 's/[][\\.*^$|]/\\&/g')

part() {
  echo
  echo "======== $1"
}
# said <command...>: what it prints, for a minute at most.
said() {
  part "$*"
  /usr/bin/timeout 60 "$@" 2>&1 </dev/null
  code=$?
  [ "$code" = 0 ] || echo "(exit $code)"
}
report() {
  echo "yardr trial, $(date)"
  said cmd.exe //c ver
  said git --version
  said yardr --version
  said herdr --version
  said claude --version
  if [ -d data/yard ]; then
    said yardr doctor
    said yardr status
    said yardr group list
    said yardr bead list --all
    for bead in $(yardr --json bead list --all 2>/dev/null | sed -n 's/^ *"id": "\([a-z0-9.-]*\)".*/\1/p' | sort -u); do
      said yardr bead show "$bead"
      said yardr bead history "$bead"
    done
    said yardr session list
    said herdr --session yardr-trial agent list
    for pane in $(herdr --session yardr-trial agent list 2>/dev/null | grep -o '"pane_id":"[^"]*"' | cut -d'"' -f4 | sort -u); do
      said herdr --session yardr-trial pane read "$pane" --lines 80
    done
    said git -C data/sample log --all --stat -n 20
    said git -C data/sample worktree list
  fi
  find data -type f \( -name '*.log' -o -name '*.log.*' \) ! -path '*/worktrees/*' 2>/dev/null | sort |
    while IFS= read -r log; do
      part "$log (its last 400 lines)"
      tail -n 400 "$log"
    done
}
report | tr -d '\r' | sed -e "s|$home|~|g" -e "s|$slashed|~|g" \
  -e 's/token=[0-9A-Za-z_-]*/token=.../g' \
  -e 's/[[:alnum:]._%+-]*@[[:alnum:]-][[:alnum:].-]*\.[[:alpha:]]*/<address>/g' >report.txt
