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

## Run it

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
