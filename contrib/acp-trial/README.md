# contrib/acp-trial

A trial, not part of yardr: one crew member of a scratch yard, spoken to with
no herdr and no terminal between. It lives on the branch `trial/acp` and is
not meant for main.

`acp-trial` starts an agent as its child, hands it `yardr prime` and then each
mail to the crew member as a prompt, and sends the last message of the turn
back with `yardr reply`. It speaks two languages:

- `-speak acp`: the [Agent Client Protocol](https://agentclientprotocol.com),
  v1 or v2 (`-acp 2`). Claude Code speaks it through an adapter.
- `-speak stream`: Claude Code's own `claude -p` with stream-json both ways.

Every message goes to the `-record` file with its time. A recording holds
what the agent read and the machine's paths, so it stays out of the
repository.

## The chat

`-chat <directory>` holds a chat with the crew member in a terminal, over
`-speak stream` alone. One process has the agent and draws the chat. Answers
appear as they are written and stay in the terminal's scrollback.

- What is typed goes to the agent at once, and to the yard as mail from the
  person; the finished answer goes back with `yardr reply`. Mail written in
  an app while the chat is open is answered too, and shown.
- What is typed while the agent works waits in line. Ctrl-C stops the turn.
  Ctrl-C when it is ready, or Ctrl-D, ends the chat.
- A command waits for an answer. The bottom line is then the answer's own,
  `y or n:`. `y` or `yes` and Enter runs the command once, `n` or `no` and
  Enter refuses it. Anything else answers nothing, and neither does a paste.
  A key within a second of the question, or of a key before it, does not begin
  an answer. A message half typed is back in its line afterwards.
- What the agent wrote of a call, its purpose and the command, stands behind a
  bar (`│`). A row without one is the chat's.
- Claude Code runs a few commands that only read, such as `ls` in the chat's
  own directory, without asking. `yardr` is never one of them.
- A call whose input names `--actor`, `--home`, `YARDR_ACTOR`, `YARDR_CREW` or
  `YARDR_HOME` is refused without asking, be it a command, a file to write or a
  task for a helper. So is one that has `yardr` or the yard's directory beside
  `env -i`, `env -`, `env -u`, `unset` or `--unix-socket`. This filter is a
  hint, and the guard is the person's yes to the command that is shown.
- A question still open when the turn ends is refused, and so is a helper's
  that comes marked as its own.
- The agent reads no settings of the person's, so none of their allow rules,
  hooks or plugins, and keeps no memory. Tools that reach their other sessions,
  their phone or the cloud are left out.
- Its commands run without the person's `~/.zshenv`. Claude Code does read
  `~/.zshrc` (or `~/.bashrc`) once, and takes the aliases and functions from
  it, though not the variables: one that is named `yardr` there is used in
  place of the program.
- Opened again, the chat takes up the same session. `-new` starts another.
- When the yard does not answer, the chat goes on and sends what it owes once
  the yard is back. It never starts the yard's server itself.
- While it is open, `live/trial.json` in the yard's home says what the agent
  is writing, and the yard passes that on to whoever follows it (docs/api.md on
  main, "A crew member's text, live"). See [The live text](#the-live-text).
- Closing the window ends the agent and the commands it left running. For that
  each command waits a moment until the program has seen it start, at most two
  seconds. A `kill -9` of the program can leave such a command behind, and so
  can a command that starts another in a group of its own and ends at once.

The member has no handoff, no rotation by age and no journal here. One long
session goes on until `-new`; Claude Code compacts it by itself.

### The live text

`<yard>/live/<crew member>.json` is one object, in a directory and a file that
only the user who runs the yard can read:

| field | |
|---|---|
| `state` | `writing`, `working` (it runs a tool), `asking` (a question stands in the chat) or `ready` |
| `tool` | beside `working`: the tool's name |
| `answers` | the seq of the mail the text answers, the one the finished answer will name. Absent until a line typed in the chat has its number in the yard, and on a text that answers none |
| `text` | the message being written, without control characters. After the turn it is the answer as it went out, until the next message begins |

It is there from the time the agent is ready. While something changes it is
put in place anew at most every 100 ms, and else about every 5 seconds. It goes
when the chat ends, after the last answer has gone out. After a `kill -9` it
stays, and the yard passes it over 15 seconds later.

A question's command is not in it, nor what the tool was called with: a command
is answered in the chat alone. The text itself is all there, so whoever the
yard lets follow it reads what the answer says as it is written.

The yard reads at most 64 KiB, so a longer text ends early there; the letter has
all of it. A link in the file's place is replaced and one in the directory's
place refused. When the file cannot be written the chat says so once and goes
on.

Mail from an app is looked for every 2 seconds, so it waits a second on average
before the agent has it. Looking takes two `yardr` commands, about 35 ms of
processor time: four times a second that would be a seventh of a core.

### Install

From this tree, on the yard's machine, in the shell of the person who will
chat (it takes the `yardr` and `claude` on PATH, and `YARDR_HOME` or
`~/.yardr`):

```sh
contrib/acp-trial/trial-chat install ~/.yardr/trial-chat
```

It builds the program there and writes the file `chat`, whose line `model=` is
the model. It changes nothing in the yard. Run again, it replaces the program
and keeps the session and the model. A directory that is not empty and holds
no chat of install's is refused and left as it is.

Then the crew member, once. Adding it is the operator's: `for`, `kind` and
`model` are refused to anyone else, the yardmaster included.

1. The operator runs it:

   ```sh
   yardr crew add trial --set kind=claude --set model=claude-opus-5-6 --set for=<operator> --on mail
   ```

   Or the yardmaster files it as a general card, which the operator approves.
   With this in `card.txt`, `yardr bead ask yardmaster-journal - < card.txt`:

   ```text
   Q: May I add the crew member trial for the chat in a terminal?
   C: It serves you alone, and I stop it at once, so that only the chat runs it.
   G: crew
   G: add
   G: trial
   G: --set
   G: kind=claude
   G: --set
   G: model=claude-opus-5-6
   G: --set
   G: for=<operator>
   G: --on
   G: mail
   ```

2. `yardr crew stop trial`. The daemon has started a session of it by then,
   and this ends it.
3. `yardr crew list` says `stopped (disabled)`. Now the chat can start:
   `~/.yardr/trial-chat/chat`.

The model of the chat is the one in the `chat` file. The one on the crew
member counts when it runs under herdr.

To have the member under herdr again: `yardr crew start trial`. An open chat
then ends and says why. To come back: `yardr crew stop trial`, and open the
chat. The two do not share a session.

While the chat runs it, the yard calls the member stopped: `stopped
(disabled)` in `yardr crew list`, `stopped · disabled` on the web page, `not
running` in `yardr status` and `yardr chat`. Mail to it is taken as ever, and
its answers arrive in every app. With the chat closed, mail waits unread until
the chat is opened.

### Undo

End the chat first.

```sh
contrib/acp-trial/trial-chat remove ~/.yardr/trial-chat
yardr crew rm trial
```

`remove` deletes the program, the `chat` file, the session's id and a live text
that a killed chat left in the yard. Files the
agent made in `work` stay, and are listed. Claude Code keeps its own record of
the session under `~/.claude/projects`, and the yard keeps the mail.

## Run the trial of the protocols

From a checkout. The yard first (`contrib/isolated-yard/README.md`), with a
crew member that nothing else starts:

```sh
D=$(contrib/isolated-yard/isolated-yard bare | tail -1)
$D/e yardr init --harness claude --operator ada
$D/e yardr --actor ada crew add trial --set kind=claude
$D/e yardr --actor ada crew stop trial
```

Then a directory with the yard's yardr alone. `D/bin` also holds a stand-in
named `claude`, which must not be found:

```sh
W=$(mktemp -d); mkdir $W/bin $W/work $W/home; cp $D/bin/yardr $W/bin/
go build -o $W/acp-trial ./contrib/acp-trial
```

opencode, in a home of its own. Without one, `opencode acp` may join the
background service of the person's own opencode, and its commands then run in
that service's environment. To be asked before each command, first put
`{"permissions":[{"action":"shell","resource":"*","effect":"ask"}]}` in
`$W/home/.config/opencode/opencode.jsonc`.

```sh
$W/acp-trial -speak acp -yardr $W/bin/yardr -yard $D/y -home $W/home -cwd $W/work \
  -record $W/opencode.jsonl -- "$(command -v opencode)" acp
```

Claude Code, with the login in the person's own HOME:

```sh
$W/acp-trial -speak stream -yardr $W/bin/yardr -yard $D/y -home "$HOME" -cwd $W/work \
  -record $W/claude.jsonl -- "$(command -v claude)" --model claude-sonnet-5-6
```

Claude Code over ACP, through the standalone file of
[claude-agent-acp](https://github.com/agentclientprotocol/claude-agent-acp)
(tried with 0.120.1), unpacked in a directory of its own. `mode=default` is the
asking mode, and `-meta` keeps the person's MCP servers out:

```sh
$W/acp-trial -speak acp -acp 2 -yardr $W/bin/yardr -yard $D/y -home "$HOME" -cwd $W/work \
  -env CLAUDE_CODE_EXECUTABLE="$(command -v claude)" \
  -config model=claude-sonnet-5-6 -config mode=default \
  -meta '{"claudeCode":{"options":{"strictMcpConfig":true}}}' \
  -record $W/adapter.jsonl -- <directory of the adapter>/claude-agent-acp
```

Write to it from another terminal, and answer a permission question by typing
the number of a choice into the first:

```sh
$D/e yardr --actor ada mail trial - < contrib/acp-trial/mails/text.txt
```

The first line it prints is the session's id. `-resume <id>` takes that
session up again after the program was stopped or killed. Ctrl-C ends the
program and its agent; `contrib/isolated-yard/isolated-yard down $D` ends the
yard.

The agent and every yardr it runs get an environment made from nothing
(`childEnv`): a few names of the caller's, and the scratch yard's `YARDR_*`.
The stream driver leaves the person's MCP servers out, since one of them may
lead to their own yard. Their hooks and settings still load.

## The page

`page` plays recordings of the four mails, sent in the order `text`, `state`,
`permission-yes`, `permission-no`, in one HTML file. It refuses a recording
whose shown parts hold a path or an address.

```sh
go run ./contrib/acp-trial/page "Claude Code over ACP v2|a remark=$W/adapter.jsonl" \
  "Claude Code's own stream=$W/claude.jsonl" > page.html
```
