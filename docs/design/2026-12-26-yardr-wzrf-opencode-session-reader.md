# Reading an OpenCode session: OpenCode's own command, for the "Working" line and the usage count

Design yardr-wzrf, proposed 2026-12-26. A proposal as it was decided on, not a description of what the code does today; the decision is on the bead.

Some words first. A **harness** is the agent program yardr starts (Claude Code, Codex, OpenCode), and its **kind** is that program's short name. A **harness file** is `harnesses/<kind>.yaml`, built into the yardr binary, which says what yardr knows of a kind. A **session** is one conversation of an agent. A **call** is one use of a tool by the agent: a command, an edit, a read. The **action line** is the one line that tells the operator (the person who runs the yard) what an agent is doing, such as `Running go · 6m`. The **usage count** is the number of tokens a session used, which the yard records once the session has ended. A session's **handle** is the runner's own notes on it, among them the harness's id for the session. **footplate** is the desktop client.

## 1. The question

How does the yard read what an OpenCode session is doing, so that one way serves both the action line and the usage count? OpenCode 2.x writes no file per session: all sessions share one SQLite database. The yard's two readers each take one file per session with a JSON value on each line, and yardr has no SQLite library. Three ways are to be weighed: OpenCode's own export command, an OpenCode plugin that writes such a file, and reading the database. The check that the design of the action line asks of every kind comes first: is a call written before it finishes?

**In short:** the yard runs OpenCode's own command. The export does not pass the check, because it leaves out a message that is not finished. A second command of the same program, `opencode api`, passes it. So the action line reads the latest ten messages with `opencode api`, and the usage count reads the export of the ended session. Both go through one reader.

## 2. What exists today

Read on 26 Dec 2026 at yardr f6f8a7639 and footplate 330061d, with OpenCode 2.5.1.

### In yardr

- **The action line.** `Herdr.Action` in `internal/runner/herdr/action.go` finds the session file by a pattern, reads its last 1 MiB and walks back to the latest call. The key `action` of a harness file (`ActionSource`, `internal/store/harness_action.go`) says where a call stands in a line and what words each tool gets. `checkAction` in `internal/agents/action.go` holds it to its form. The call `SessionAction` (`internal/store/sessionpane.go`) serves the line to the operator. The design is [the action line](2026-12-22-yardr-ywx2-agent-action-line.md).
- **The usage count.** `Herdr.Usage` in `internal/runner/herdr/usage.go` reads the whole file once by the entries of the key `usage` (`UsageSource`, `internal/store/harness.go`). The first entry is the harness's own total. The ones after it are fallbacks, marked `partial`. The daemon asks for it in `internal/dispatch/usage.go`, and allows the fallbacks 10 minutes after the agent stopped.
- **A harness command run for one session.** `Herdr.Forget` in `internal/runner/herdr/forget.go` runs the kind's own program with the arguments the harness file names, the session's id in place of `{session}`. It uses no shell, has a time limit, and sets the variable that says where the harness keeps its data to what the session was started with. The handle keeps that value (`recordAgentHome`, `internal/runner/herdr/model.go`), and for a crew member, an always-on agent, also the home directory it started in (`pane_home`, in `herdr_crew.go`). **The session of a bead records no home directory**, although the env file of its group may set `HOME` just as well. Only Codex has a `forget` today.
- **`harnesses/opencode.yaml`** names no session file, no `action` and no `usage`. So `SessionAction` answers `{}` and the usage count is recorded as missing. Its `flags.always` starts each session with `--standalone`, which gives the session a server of its own.

### In footplate

While the open crew member works, footplate asks `SessionAction` every 10 seconds and shows its words beside "Working" (`ask_crew_act`, `src/window/chrome.rs`). An empty answer takes the words away. **An error that the yard answers ends the asking until footplate connects again.** A read that fails now and then must therefore not be answered as an error.

### In OpenCode

A session is a list of messages. A message of type `assistant` holds the calls it made, each with a name, a status, an input and times in milliseconds, and the tokens it used. On 15 Dec, when this machine moved to 2.x, the calls went from the table `part` to a new one, `session_part`, in the same database.

## 3. The check, and the measured cost

### Is a call written before it finishes?

I ran the real OpenCode 2.5.1 in an empty home, with a stand-in for the model that asked for one command, `sleep 60`. A second session ran a command of one second and then `sleep 45`. Each was read while the long command ran.

| Way | The running call | Passes |
|---|---|---|
| a. `opencode session export <id> --standalone` | absent, with the whole message that holds it. The newest call in the export is the one before | **no** |
| a. `opencode api --standalone GET /api/session/<id>/message` | there, `status: running`, with its input and start time | **yes** |
| b. a plugin, by the hook `execute.before` | told to the plugin 2 ms after the call began | **yes** |
| c. the database, table `session_part` | there, `status: running` | **yes** |

Looking at the table `session_message` alone gives the wrong answer: its row is written while the call runs, with an empty list of calls. That is why an earlier look at this machine's database could not settle the question.

### What a read costs

Finished sessions of this machine: the largest, with 163 assistant messages and an export of 2.3 MB, and a recent one with 105 and 0.5 MB. Each read was timed five times (the export three times) on a busy machine, with a load average of 12 to 22.

| Read | Time | CPU time | Memory | Size of the answer |
|---|---|---|---|---|
| `opencode api`, latest 10 messages, largest session | 0.23 to 0.25 s | 0.45 to 0.48 s | 152 MB | 40 KB |
| the same, recent session | 0.19 to 0.26 s | 0.38 to 0.45 s | 155 MB | 31 KB |
| `opencode api`, latest 200 messages, largest session | 0.29 to 0.37 s | 0.56 to 0.61 s | 188 MB | 2.2 MB |
| `opencode session export`, largest session | 0.46 to 0.76 s | 0.60 to 0.67 s | 195 MB | 2.3 MB |
| `opencode session export`, recent session | 0.44 to 0.54 s | 0.52 to 0.56 s | 169 MB | 0.5 MB |
| `sqlite3`, latest 10 calls, recent session | under 0.01 s | under 0.01 s | 4 MB | 18 KB |

Nearly all of the first five rows is the start of the program and its private server, so the length of a session hardly matters when 10 messages are asked for. The sizes are those of the answers the command printed, for these two sessions only. How large ten messages can get in other sessions is in section 4, under "Ten messages are enough".

**A read every 10 seconds costs 4 to 5% of one processor core for each session that is being watched**, and about 150 MB for a quarter of each ten seconds. A session nobody looks at costs nothing.

A read did not write to the database, load a plugin or need any key. It ran with only a home directory and a `PATH` in its environment.

## 4. The proposal

### The way: the harness's own command

| | a. OpenCode's command | b. A plugin | c. The database |
|---|---|---|---|
| Passes the check | `api` yes, `export` no | yes | yes |
| Cost of a read | 0.45 s of CPU | that of a file, as today | under 0.01 s |
| New in yardr | arguments in the harness file, one reader | a program in JavaScript that yardr ships, installs, updates and removes | a library, or a program the machine may lack |
| What ties it to a version | a documented server call, though OpenCode labels that interface as a whole experimental. 2.0.0, 2.3.2 and 2.5.1 all knew it | the plugin interface. A 1.x plugin does not run in 2.x | the tables, which are internal and moved on 15 Dec |
| Security review | one more command in a harness file, of the kind `forget` already is | code inside the agent's process, which sees every prompt and may change every call | `go.mod`, or reading a file that also holds the harness's credentials |
| When a read fails or is slow | no line (below) | the file stops growing: the last line stays with a growing age, and looks like one long command | no line, if built as a is. A changed table looks the same as no call |

**a is the smallest that is right.** It needs nothing installed, and it leaves the layout of the data to OpenCode. Its price is processor time, paid only while somebody looks.

**b** would be the cheapest to read. It costs more everywhere else: the harness contract has no notion of a file the yard puts into an agent, so it would need one for the install, the version and the removal. Put in OpenCode's own plugin directory, it would also run in the person's own sessions. It would have to write tokens as well as calls to serve the usage count.

**c** is the fastest. `sqlite3` comes with macOS, and a Linux machine may lack it. A library is a new dependency for one kind. Either way yardr would follow a layout that OpenCode does not promise to anyone.

### One reader, two sets of arguments

There is one reader for both uses. It runs a command and gives the entries of its answer one at a time, each as the line of JSON that `actionIn` and `UsageIn` already take. The rules for words and the rules for counting stay as they are.

The arguments differ for a reason. The line needs the running call, which only `api` has. The count needs the whole session, and `api` gives at most 200 messages a call, so a long session would take several. The export gives everything at once, with OpenCode's own total. What it leaves out while a session runs no longer matters once the session has ended.

In `harnesses/opencode.yaml`:

```yaml
reads:
  home_env: XDG_DATA_HOME
  latest:
    args: [api, --standalone, GET, "/api/session/{session}/message?limit=10&order=desc&type=assistant"]
    rows: data
    newest_first: true
  whole:
    args: [session, export, --standalone, "{session}"]
    rows: messages

action:
  types: [assistant]
  calls: content
  name: name
  input: state.input
  at: time.streamed
  at_unit: ms
  command: [command]
  tools:
    shell: {say: Running a command}
    read: {say: Reading, file: path}
    write: {say: Writing, file: path}
    grep: {say: Searching}
    # and edit, glob, webfetch, websearch, subagent, skill, question, execute

usage:
  - usage: info.tokens
    input: input
    output: [output, reasoning]
    cache_read: cache.read
    cache_write: cache.write
  - type: assistant
    usage: tokens
    read: sum
    at: time.completed
    at_unit: ms
    partial: true
    # the same four fields
```

What is new in the format, all of it optional, so it stays at version 1:

- **`reads`** names the two commands. The program is always the kind's own, as with `forget`, so the key can start nothing else. `rows` is the path to the list of entries. The rest of the answer, without that list, is given as one more entry at the end. That is where OpenCode's own total stands (`info.tokens`).
- **`at_unit` in `action`**, which `usage` already has. OpenCode writes milliseconds.
- **In `usage`, a count may name a path (`cache.read`) or a list of fields to add up.** OpenCode counts reasoning apart from output, and the yard's count of output includes it.

**The time of the line** is `time.streamed`, when the model had finished asking for the call. In all 691 calls of this machine's 2.x sessions it is there, and within 0.1 s of the call's start. The message's own start is up to 73 s earlier, while the model still thinks.

**Ten messages are enough.** In those sessions a call was never more than 2 assistant messages behind the one before it.

**How large ten messages can get** is a different figure from the 40 KB in the table of section 3. That is one answer, for the last ten messages of one session. For the bound I added up the stored data of every ten assistant messages in a row, in every session of this machine's database. The largest ten came to 157 KB in the sessions since 15 Dec, and to 560 KB in the older ones. An answer is about as large as the data stored for it (39.5 KB against 38.7 KB for the session in the table). Both bounds are far below the 2.2 MB of the third row, which took at most 0.37 s, so the time of a read holds for them too.

**The count.** In the largest session the sum over the messages equals OpenCode's total. In the recent one the total is higher by 472 of 490,884 input tokens and 241 of 31,189 output tokens, so the sum is a fallback, marked `partial`. A session whose agent was left running is counted from its messages, since the total names no time. This is how the two entries of Claude Code work too.

### What a person sees

In footplate, beside a crew member on OpenCode that works:

```text
Working · Running go · 6m
```

OpenCode's calls carry no description by the agent, so a command reads as `Running` and the program's name. This is the plainer kind of line that Codex gives.

### Which environment the read gets

**Not the session's.** A read asks no model, so it needs no key. It needs to know where the session's data is, and nothing more. The reader therefore starts from the server's or daemon's own environment and sets two variables from the handle, where the handle has them: `XDG_DATA_HOME` and `HOME`.

Both are needed, because the env file (the file of variables a crew member or group names) can move either. OpenCode keeps its data under `XDG_DATA_HOME`, and under `HOME` where that is not set. I read one finished session four times:

| `HOME` | `XDG_DATA_HOME` | The read |
|---|---|---|
| where the session ran | not set | finds it |
| elsewhere | not set | "Session not found", exit 1 |
| elsewhere | where the session ran | finds it |
| where the session ran | elsewhere | "Session not found", exit 1 |

A read in the wrong place also leaves a new, empty database there.

**The handle does not have both today, so the first bead adds them.** `recordAgentHome` keeps only the variable that `model.home_env` names, and OpenCode's file has no `model`. `HOME` is kept for crew members alone. `recordAgentHome` is called at all three starts: a bead in a worktree (`herdr.go`), a bead in a plain directory (`herdr_dir.go`) and a crew member (`herdr_crew.go`). It is therefore the place to keep `reads.home_env` and `HOME` as well, and the loop in `herdr_crew.go` that keeps `HOME` goes. A session that started before this is built lacks what was not kept then. It is read where the daemon's own environment points, and if it ran elsewhere it has no line and no count.

One other kind reads `pane_home`: Antigravity (`agy`), through `sessionHome`. A bead's session of that kind whose env file sets `HOME` is looked for in the daemon's home today, and would then be looked for where it ran.

The path to reuse is that of `Forget`, which is on main and has the form already: the kind's program, an id from the handle, the variable from the handle. Its start of the program becomes one function that `Forget` and the reader share.

The path that yardr-nejj builds, for [the lists of models](2026-12-26-yardr-5t02-one-catalogue.md), answers another question. It starts from the name of a group or member, reads that one's env file as it stands now, and hands over every variable, because the keys decide the list. A session must be read where it was started, even if the env file has changed since. **So this design needs nothing from yardr-nejj and does not wait for it.**

### When a read fails or is slow

| Case | The action line | The usage count |
|---|---|---|
| the command fails, answers no JSON, or knows no such session | `{}`: footplate shows `Working` alone. The server's log says why, once for each session and reason | tried again, and recorded as missing with a reason 10 minutes after the agent stopped |
| it runs longer than 5 s (action) or 60 s (usage) | stopped, then the same | stopped, then the same |
| the answer is larger than 64 MiB | stopped, then the same | stopped, then the same |
| the latest ten messages hold no call | `{}` | |

- An old line is never given for a failed read, since the reader keeps no line. The line of a good read carries the time of its call, so its age is true.
- After a failure the same read is not run again for a minute.
- If two windows ask for the same session at the same moment, they share one run.
- A failed read is `{}` and not an error, because an error would end footplate's asking.

### An older OpenCode

- **1.x** has neither command. 1.19.6 prints its help on stderr, nothing on stdout, and exits with 1. That is a failed read: no line, and the count is missing, as today. The yard cannot start a 1.x session anyway, since 1.x refuses `--standalone`.
- **2.0.0 and 2.3.2** know both commands and gave the same answer as 2.5.1 to an id that does not exist. I did not run a session in them, so whether their answer shows a running call is not proved.
- **A later version** that changes the form of the answer gives no line and a missing count, never a wrong one.

### Cost in lines

Go outside tests, estimated from the neighbouring code. Room is what `sh .yardr/test sizes` printed at f6f8a7639.

| Package | Added | Room |
|---|---:|---|
| `internal/store` | 25: the type of `reads` 16, its field 2, `at_unit` 1, paths and lists in `usage` 6 | 60, of which the catalogue design takes 27 |
| `internal/agents` | 45: the check of `reads`, `action` allowed with it, the guard | no package ceiling |
| `internal/runner/herdr` | 115: the reader 65, sharing and the minute's wait 25, its use in `Action` and `Usage` 20, `HOME` and `reads.home_env` kept at every start 5 | no package ceiling |
| `internal/runner`, `internal/dispatch`, `internal/rpc`, `internal/server` | 0 | 0, 599, 10 and 8 |

`harnesses/opencode.yaml` grows by about 65 lines. It is a security path, and so is `internal/store`, so both beads get the second review. In [the harness contract](../contracts/harness.md), `reads` joins the guarded keys of rule 19, which only yardr's own files may set, and rules 21 and 22 allow an `action` that is read from a command. No ceiling is raised.

## 5. Left out

- **Kimi, Kiro, Muse and Pi.** `reads` is general, so a kind with such a command could use it later.
- **Asking OpenCode's background service** by leaving out `--standalone`. It took 0.06 s and 0.07 s of CPU, a sixth of the cost. But it depends on a service that every OpenCode session of the user shares and that the yard does not run, and that service looks in the data directory it was itself started with.
- **Asking the session's own server.** It listens for its own pane alone, and the yard is not told where.
- **Following OpenCode's event stream.** It would keep a process alive for each session, watched or not.
- **The tokens of subagents.** OpenCode gives a subagent a session of its own, and the parent's total does not include it. 7 of the 179 sessions here name a parent. The count is short by them, and this design does not find them.
- **A database moved by `OPENCODE_DB`.** OpenCode's program names that variable, and I did not test it. Such a session has no line.
- **Context use and the model** of an OpenCode session. The same answers hold both, and nothing here asks for them.

## 6. Open questions

**May the server start OpenCode every 10 seconds while somebody watches a session?** This is the price of not installing anything and not reading the database.

- *Yes, at each question.* 4 to 5% of one core for each watched session, and nothing for the others. The line is as fresh as for the other kinds. I would take this.
- *Yes, but keep each answer for 30 seconds.* About 1.5%. The line can then be 30 seconds behind, and its age is still counted from the call. It is about 5 more lines.
- *No.* Then OpenCode has no action line. Bead 1 below is not built, and yardr-4g4k is closed; a line by a plugin (b) would be a design of its own. Bead 2 is built alone, waits for no other bead, and brings the reader itself. The count costs one run for each ended session. Section 7 says what each bead holds under either answer.

## 7. The beads it would become

The answer to the question of section 6 decides which beads there are and in what order. Whichever bead is built first brings the reader.

| Answer | Built | Order |
|---|---|---|
| *Yes*, in either form | bead 1 with the reader, then bead 2 | bead 2 waits for bead 1 |
| *No* | bead 2 with the reader | bead 2 waits for nothing but the answer; bead 1 is not built and yardr-4g4k is closed |

### The reader, a part of the first bead built and not a bead of its own

*Where to look:* sections 3 and 4 above; `Forget`, `agentHome`, `recordAgentHome` and `paneHome` in `internal/runner/herdr`; `guardedKeys` in `internal/agents`; `harnesses/opencode.yaml`; `docs/contracts/harness.md`; in `internal/runner/herdr/envfile_test.go`, `TestStartCrewRecordsPaneHome` and `TestHerdrCodexUsesLaunchHome`, which starts all three ways and can take the new cases.

*Done when:*
- `reads` is in the format with `home_env` and the one command this bead uses (`latest` in bead 1, `whole` in bead 2), checked and guarded: a file that sets it and is not built in is refused, and so are arguments without `{session}`. The id is refused if it holds anything but letters, digits, `_` and `-`, since it stands in a path.
- `Forget` and the reader start the program through one function, and Codex's `forget` behaves as before.
- **`HOME` and the variable of `reads.home_env` are on the handle after each of the three starts:** a bead in a worktree, a bead in a plain directory and a crew member. A test for each start, with an env file that sets `HOME` and not `XDG_DATA_HOME`, shows that the program of a later read gets that `HOME`, also when the env file has changed since. Another sets `XDG_DATA_HOME`. Without either in the env file, the handle has neither, and the read uses the daemon's.
- Tests with a stand-in program show: a program that fails, hangs, prints no JSON or prints too much is a failed read; after a failure a second question within a minute runs nothing.

### Bead 1. OpenCode: show what a session is doing, read by its own command

This is yardr-4g4k, reworded. It is built only if the answer is yes.

*Goal:* `SessionAction` answers the latest call of an OpenCode session, the running one included.

*Where to look:* what the reader names; `Action` in `internal/runner/herdr/action.go`; `checkAction` in `internal/agents`; `internal/store/harness_action.go`; `docs/api.md` (`SessionAction`) and `docs/groups.md` (opencode).

*Done when:*
- The reader is there, as above, with `latest`.
- Tests with a stand-in program show: a running call is the line, with the time of its call; the newest entry without a call is passed over; a failed read is `{}` and no error; two questions at once run the program once.
- Every tool that OpenCode 2.5.1 offers has its words, with the names of its input fields read from the program. Only `shell`, `read`, `write` and `grep` were seen here.
- A note repeats the check of section 3 on the installed version, through `SessionAction` in an isolated yard.

*Waits for:* the answer to the question of section 6.

### Bead 2. OpenCode: count the tokens of a session from its export

*Goal:* an ended OpenCode session, of a bead or of a crew member, has a usage count.

*Where to look:* section 4 above; `Usage` in `internal/runner/herdr/usage.go`; `UsageSource` and its check in `internal/store/harness.go`; `countRecord` in `internal/dispatch/usage.go`, which needs no change; `docs/groups.md`. If the answer is no, also what the reader names.

*Done when:*
- `reads` has `whole`, and `usage` takes a path and a list of fields. The other kinds' counts are unchanged.
- If the answer is no: the reader is there, as above, with `whole` alone. `latest`, `action` and the sharing of a run between two windows are not built.
- Tests with a stand-in program show: OpenCode's total is the count; without a total, the sum of the messages is, marked `partial`; for a kept session only messages completed by the cutoff count; reasoning is in the output; a program that keeps failing ends as a missing count with a reason, and not as a retry without end.
- A note compares the count of one real ended session with `opencode session export`, in numbers only.

*Waits for:* bead 1 if the answer is yes. If it is no, only the answer.
