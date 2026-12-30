#!/bin/sh
# setup.sh: the first start of the trial, called by start.cmd with the
# environment of env.cmd. It makes a sample repository with a bare origin, a
# yard on it with the starter line, and one bead that waits. What the commands
# say goes to data/setup.log, and its end is shown when one fails.
set -eu
cd "$TRIAL"
mkdir data
exec 3>&1 >data/setup.log 2>&1
failed() {
  { echo 'The setup failed. The end of data\setup.log:'; tail -n 20 "$TRIAL/data/setup.log"; } >&3
}
trap '[ $? = 0 ] || failed' EXIT
set -x
cd data
# A Windows path with slashes, as git and yardr both take it.
here=$(pwd -W 2>/dev/null || pwd)

git init -q --bare -b main origin.git
git init -q -b main sample
cd sample
# Its own name and line ends, whatever this account's git settings are.
git config user.name tester
git config user.email tester@example.invalid
git config core.autocrlf false
mkdir .yardr
echo '* text eol=lf' >.gitattributes
echo 'one' >notes.txt
cat >.yardr/test <<'GATE'
#!/bin/sh
# The sample's test: notes.txt has text and no empty line.
sleep 1
[ -s notes.txt ] || { echo "notes.txt is empty"; exit 1; }
if grep -n '^$' notes.txt; then echo "notes.txt has an empty line"; exit 1; fi
echo "notes.txt is fine"
GATE
git add .
git update-index --chmod=+x .yardr/test
git commit -q -m "Start the sample"
git remote add origin "$here/origin.git"
git push -q -u origin main
cd ..

# herdr asks nothing at its first start and looks for no update.
mkdir -p config/herdr
cat >config/herdr/config.toml <<'TOML'
onboarding = false

[update]
version_check = false
TOML

yardr init --harness claude --operator tester
yardr user add tester || true
yardr settings set herdr_session yardr-trial
yardr settings set web_as tester
yardr settings set web_addr 127.0.0.1:18791
yardr settings set web_pages_addr 127.0.0.1:18792
yardr depot add sample "$here/sample" --base main --test .yardr/test
# The agents get Claude Code's auto mode and no path of a sandbox, which it has
# not on Windows.
yardr line apply starter --depot sample --yes --crew yardmaster=yardmaster \
  --bind builders=claude --bind reviewers=claude --members backlog=tester --members decisions=tester
yardr crew rm yardmaster
for group in builders reviewers security-reviewers; do yardr group set "sample-$group" --limit 1; done
yardr group set sample-assembly "cmd=YARDR_PUSH=origin YARDR_LAND=squash '$here/yard/packs/starter/scripts/merge-local'"
bead=$(yardr bead create "Add a line to notes.txt" -d sample -b - <<'BEAD'
Add one line with the word `two` to the end of `notes.txt`, and commit it.

Done when: `notes.txt` has the lines `one` and `two` and nothing else, and
`sh .yardr/test` passes. Change no other file.
BEAD
)
# start.cmd opens this bead's page.
echo "$bead" >ready
