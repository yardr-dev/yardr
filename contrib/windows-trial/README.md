# windows-trial

A trial, not part of yardr: does yardr run on Windows without WSL? Nothing
here is built into the binary, released or run by the gate, and the directory
goes when the question is answered.

`landing.sh` asks it of the assembly scripts. The only `sh` to count on there
is the one Git for Windows brings, so it runs `contrib/assembly/merge-local`
under that one: a bare origin, a clone and a worktree in a temporary directory
with a space in its name, a stand-in `yardr` on PATH, and six landings (green,
red, stopped by TERM, killed, past its deadline, and a branch that rewrites
its own gate).

`yard.sh` asks it of yardr itself: a real binary keeps a yard in a temporary
directory, with an environment of its own. It starts and stops the server,
writes and reads beads over the socket, kills the server and goes on, compacts
the store, runs a command under `compute`, has the daemon run a script for a
bead, and takes the yard down while a script's child still runs. It needs git
and no harness or herdr, whose part it leaves out.

`zip/` is what a person gets to try yardr with real agents on a machine of their
own: `CHECKLIST.html` says how, `start.cmd`, `watch.cmd`, `stop.cmd` and
`collect.cmd` are double-clicked, and `bin/setup.sh` makes the sample repository
and the yard at the first start. `pack.sh` puts yardr and herdr, at a pinned
version, beside them.

`session.sh` goes the way of that checklist on a runner, down to deleting the
folder: once with `stage.sh` doing the agent's part, behind a stand-in named
`claude` (`contrib/isolated-yard/fake`), and once with Claude Code and no login.

`.github/workflows/windows-trial.yml` runs all of it on a Windows runner, beside
the tests, for a push to the branch `trial/windows`. The folder the job `zip`
makes is the one `session` tries and `package` keeps, as the artifact
`yardr-windows-trial`, when the bead got through.

## Run it

In Git Bash on Windows, or in any shell on Linux:

    bash contrib/windows-trial/landing.sh
    bash contrib/windows-trial/yard.sh [<yardr binary>]

In a GitHub workflow, a step with `shell: bash` on `windows-latest`. They need
bash and git (and `yard.sh` go, where it is given no binary), install nothing,
and take everything they made away.

Each check prints a line that starts with `ok` or `FAIL`, all of them run, and
the exit code is 1 when one failed. A failed landing's output follows it. A
`note` line is a fact about the machine and no verdict.

Git for Windows rewrites arguments that look like Unix paths before a Windows
program gets them. A second run of `landing.sh` shows what is left without
that:

    MSYS_NO_PATHCONV=1 bash contrib/windows-trial/landing.sh

## What it does not show

No agent on the runner is signed in, so what a model makes of its brief there,
and of Windows, is for the person's try.

The stand-in in `landing.sh` is a shell script, where a real yardr is a Windows
program that starts the script and stops it, and that runs the gate under its
own `compute`.
