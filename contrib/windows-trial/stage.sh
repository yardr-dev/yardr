#!/bin/sh
# stage.sh: what the stand-in agent of session.sh does with a bead, by its
# stage: it writes the line in new, and reports the stage's outcome.
set -eu
if [ "$YARDR_STAGE" = new ]; then
  echo two >>notes.txt
  git add notes.txt
  # The yard's hook takes this trailer out and puts its own on.
  git commit -q -m "Add the line two" -m "Signed-off-by: stand-in <stand-in@example.invalid>"
  # The commit as the hook left it: without it the stage goes no further.
  message=$(git log -1 --format=%B)
  echo "$message"
  echo "$message" | grep -q "^Yardr-Bead: $YARDR_BEAD"
  if echo "$message" | grep -q '^Signed-off-by:'; then exit 1; fi
fi
"$YARDR_BIN" bead note "$YARDR_BEAD" "The stand-in was here, in $YARDR_STAGE."
"$YARDR_BIN" bead "done" "$YARDR_BEAD"
