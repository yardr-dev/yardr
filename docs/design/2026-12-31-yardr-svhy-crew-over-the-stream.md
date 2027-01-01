# A crew member over Claude Code's own stream, beside herdr, live in the apps

Design yardr-svhy, proposed 2026-12-31. A proposal as it was decided on, not a description of what the code does today; the decision is on the bead.

Some words first. A **crew member** is an always-on agent of the yard with a mail inbox. **herdr** is the terminal multiplexer yardr runs agents in; a **pane** is one terminal it holds. A **runner** is the part of yardr that starts, watches and stops sessions. A **turn** is what an agent does from one message to the moment it is ready for the next. The **stream** is what Claude Code speaks on its standard input and output when it is started with `claude -p --input-format stream-json --output-format stream-json`: one JSON object a line, with the text as it is written, each tool call, and each question for a permission. The **holder** is a small process this design adds, which holds those two pipes for one session. A **card** is a question the yard puts to a person, who answers it in an app. The **daemon** starts and watches sessions; the **server** owns the store. The **edge** is the hosted router a device reaches the yard through. The **core** is the packages with a line ceiling in `docs/contracts/core.md`.

## 1. The question

A crew member runs today as a full-screen program in a pane. yardr types into it and reads its screen to learn what it does. A person who writes to it sees nothing until the finished letter arrives, and a permission question can be read only as lines of a drawn screen. How does a crew member run over Claude Code's stream inside the yard, chosen for each member and with herdr kept, so that its text grows in the apps and its questions come as data?

The answer in short:

- A second runner, `stream`, stands beside `herdr`. A member names it with the setting it already has, `runner`.
- One holder for each session keeps the pipes, so the daemon and the server can replace themselves under it.
- What the agent writes last in a turn answers the mail that started the turn. A permission question is a card to the operator. Live text goes past the store, on the road that yardr-0h07 builds.
- About 330 lines of core in three weeks, and about 1,700 beside it, apps aside.

## 2. What exists today

Read at yardr 10f82e78c, the trial at yardr 58870571d (`contrib/acp-trial/`, branch `trial/acp`, never merged), footplate-android 8dbc10c3, footplate 45c18dc and footplate-ios 4909b22. A path below without a commit is at the first.

### Tried, and only read

**Tried by the trial**, on macOS, with a chat program in a terminal in the holder's place: first words after 0.6 s and the last after 4.9 s for an answer of about 300 words; one question answered yes and one no; a turn stopped; a turn the agent began by itself when a background command ended; `kill -9` and then `--resume`, after which the session knew what came before, the half turn was not continued, and the unread mail came again and was answered; `claude --resume <id>` opening the finished session in a terminal.

**Tried for this design**, everything removed after: whom the store takes a crew member's command for (answer 4), in a throwaway yard and a throwaway Go test; and Claude Code 2.1.358 with `-p`, with a fresh home, no login and a folder nobody had trusted (answer 7).

**Only read**: everything else, Anthropic's pages among it (31 Dec 2026). Not tried by anybody: a real usage limit or a login that expires in the middle of a session over the stream, Linux, a holder that outlives the daemon.

### What the code gives

| What | Where |
|---|---|
| A member already names a runner, `herdr` unless said; `yardr crew add --runner` exists, `crew set` has none | `internal/store/crew.go:107`, `internal/cli/crew.go:209` |
| The daemon asks a runner what it can do through small optional interfaces | `internal/dispatch/crew.go:18`, `dispatch.go:95` |
| Runners are listed in one place | `builtinRunners`, `internal/cli/runners.go` |
| An exec session is started detached and outlives the daemon's replacement, stop and crash; the service files leave it alone | `internal/runner/exec.go:148`, `internal/cli/service.go:302`, `:350` |
| A blocked member's pane becomes a card, taken back when the question is gone | `internal/dispatch/crewdialog.go` |
| A switch of settings asks for a handoff, restarts, and puts the old settings back if the new session does not start | `internal/dispatch/crewswitch.go`, `internal/store/crewswitch.go` |
| A session without a pane is shown from its log | `Screen`, `internal/server/screen.go`; `internal/store/sessionpane.go:77` |
| A member keeps one session for the operator, the **line session**, and beside it one for each person who has an `env_for_<user>` setting, all at the same time. A person's mail goes to their own session where there is one, else to the line session | `crewJobs`, `internal/dispatch/crewkeep.go:39`; `ConversationUsers`, `forSlice`, `internal/store/crew.go:347`, `:1040` |
| An unknown runner's name is not refused (tried: `crew add odd --runner stream` was taken), and a change of runner is not held to the operator | `internal/store/configkeys.go:134`, `internal/store/define.go:66` |

### The interfaces, and who answers them

| Interface | herdr answers from | stream answers from | A third way (ACP) would find |
|---|---|---|---|
| `Runner`, `CrewRunner`: start, alive, stop | a workspace and its shell | the holder's process and its start time | the holder, ready |
| `CrewFinder`, `CrewCloser`: find and end what a lost start left | herdr's tabs | the holder's own file | ready |
| `Statuser`: working, idle, blocked | herdr's reading of the screen | the holder's status file | ready; its own adapter fills it |
| `Nudger`: a line of the yard's | typing, and proof that it arrived | a message on the pipe | ready |
| `TakeInbox` (new): begin on the mail | does not answer it; keeps the nudge | the holder, which reads the inbox | ready |
| `ContextReader`, `SessionIDer`, `UsageReader`, `Modeler` | the session file | the status file, and the same session file | an adapter that says as much, or nothing |
| `LoginReader`, the harness's error lines | the screen | the error on the stream | its adapter's words |
| `KeyPresser`, `TrustAcceptor`, `DialogReader`, `InputEmptier`, `ScreenWatcher` and their like | the screen | not answered; nothing to press or empty | not answered |

So a third way would bring one adapter from its protocol to the holder's few events (text, tool, question, end of turn). The process, the mail, the card, the live file and the setting would stand. Only Claude Code is designed here.

### What is documented

`CLAUDE_CODE_EMIT_SESSION_STATE_EVENTS` has been documented since the trial (`code.claude.com/docs`, environment variables and the TypeScript reference). `--permission-prompt-tool` is documented for the name of an MCP tool; the value `stdio`, which the trial uses, stands on none of the pages read. So one undocumented thing is left.

## 3. The proposal

### The smallest version

Beads 1 to 3 of section 6: a new crew member can be added with `--runner stream`, gets its mail, and answers it with its own text. It is held to the limits of a crew member. What it would have to ask is refused, with words that say so, until bead 4 brings the card.

```text
 daemon ── starts, stops, "take the inbox" ──> holder ══ pipes ══> claude -p … stream-json
                                               │   │
 store <── inbox, answer, card (as the member)─┘   └─> the session's live file ──> server ──> apps
```

**Carried by what is there:** the runner list, the daemon's optional interfaces, the detached start of exec sessions, `yardr reply`, asks and their files, the inbox with a cursor for each session, the switch with its way back, the log a session without a pane is shown from, and the live file of yardr-0h07. **New:** the package `internal/runner/stream` (the stream's codec, the holder, the runner), a hidden subcommand that is the holder, and one optional interface, `TakeInbox`. The package stands beside `internal/runner/herdr`, has no ceiling and may name `claude`, which the core may not.

**What a person types and sees**

```text
$ yardr crew add ida --runner stream --set kind=claude --set model=opus --on mail
$ yardr crew set yardmaster --runner stream      (bead 7: asks for its handoff, then moves)
```

Nobody has to type either. The yardmaster files each as a card with that command on it, and the operator approves it in an app, as for any other change of a crew member.

In the app the answer grows in the conversation and becomes the letter. A command that needs a yes shows as a card with the whole command, Allow once and No.

### The ten answers

**1. What is the reply? The text the agent writes last in the turn.**
The holder sends it as the member's reply to the mail that started the turn, by running `yardr reply <seq> -` with the text on standard input. The parts of a long answer, the record of which mail it answers and the mark that the mail is handled are then the ones of today (`internal/cli/reply.go`). The reason: what a person watches grow has to be the letter they get. If the agent wrote a mail with a command, the live text would be something else than the letter, and every answer would be written twice.

- *Only for mail of a person of this yard.* Two such members would otherwise answer each other for ever, each answer starting the next turn. Mail of a crew member, of another yard or of a stranger is answered by the agent with `yardr reply`, if at all.
- *One mail, one turn*, oldest first and with its whole text. Other inbox entries are handed over together, in a turn that answers nobody. The holder marks what it handed over as handled when the turn has ended.
- *Text before a tool call* is shown live and is not mailed. It says what the agent is about to do, and the next message replaces it.
- *A turn that ends in an error* does not send the error as the member's answer. Without a login the turn's text is "Not logged in · Please run /login", in a result whose `subtype` is `success` and whose `is_error` is true (tried). The holder goes by `is_error`; the mail stays unread, and the member is marked (answer 7).
- *A turn that ends without words* sends one fixed line, that the turn ended with nothing written. A person who waits must not wait for nothing.
- *If the agent answered that mail itself*, with `yardr reply` or `yardr react`, nothing more is sent. Many roles and connectors tell it to, so this must not give two letters.

`yardr prime`, the text a session starts from, says to such a member, in place of "Answer a user's mail with yardr reply": what you write last in a turn is the answer to the person whose mail you were handed; do not send it yourself; use `yardr mail` to write first, and `yardr reply` for everyone who is not a person of this yard.

**2. Who is told of a turn nobody's mail started? Nobody, unless it goes on with a person's mail.**
A turn from the yard (an event, a timer, the request for a handoff) is on the live stream and in the session's log, for who may look in. No app draws it in a conversation, and it is mailed to no one; the agent writes `yardr mail` if somebody must know. A turn that Claude Code starts itself, when a background command ends, says so in its result (`origin.kind` is `task-notification`, documented) and names the task. The holder knows which turn started that task. If a person's mail did, the text goes to that person as an answer to the same mail. If it cannot tell, nobody is mailed. The reason: a letter to the wrong person shows them somebody else's matter, while a missing one is still in the transcript. The trial mailed all such turns to its one user, which is right only with one.

**3. Who holds the pipes? One holder for each session, started detached by the daemon.**
It is yardr itself under a hidden subcommand. If the daemon held the pipes, every upgrade would end every member's turn, since a replacement closes all descriptors above standard error (`internal/version/version.go`).

| What ends | What dies | How it is taken up |
|---|---|---|
| The daemon or the server replaces itself, or crashes | nothing | The daemon finds the holder by process and start time on the session's handle. The holder repeats a call to the store until the server is back. |
| The daemon is stopped | nothing; a running turn ends normally, and no new mail is handed over | as above |
| Claude Code | the turn | The holder writes how it ended and ends too. The daemon starts a new holder with `--resume <session id>`. The mail is still unread, so it comes again. |
| The holder | the pipes close, so Claude Code ends | the same |
| The machine | all | the same |
| A second failure to resume | the conversation's memory | A fresh session starts from the last handoff, as today. |

A mail can therefore be worked on twice after a crash, the first time in part. The prompt of a resumed session says that the last turn was cut off and may have done some of its work. The session id and the way the last one ended stand in the runner's own directory under the yard's home, so the store needs no field. A holder runs the yardr it was started from until its session ends. The handle therefore carries the version of the few words the daemon and the holder say to each other, and the runner goes on speaking the older one.

**4. How is it held to a crew member's limits? The holder's process is recorded as the session's shell.**
The store recognises a crew member by the process its session was started in: `shell_pid` and `shell_start` on the handle, looked up through the caller's parents (`paneCrewSession`, `internal/store/caller.go:162`). The runner records the holder there, first on `Starting`, before Claude Code is started. Nothing else has to be recorded.

| Caller, asking to change a setting in the operator's name | Today |
|---|---|
| a child of the agent, holder not recorded | **done**, as the operator |
| a child of the agent, holder recorded | refused; the caller is the member |
| a command whose parent has ended, holder recorded | **done**, as the operator |

The second row is why this is a condition of bead 3. The third is a hole that is open for a pane too. The store does know such a caller as a crew member (`strayCaller`, `caller.go:391`), but the name a write is judged by comes from the parents alone (`paneAuthorSession`, `internal/store/graph.go:838`). Claude Code gives each command a session of its own, so a detached holder does not catch it either. In the throwaway yard, a command that named itself and the operator could also set `preset=bypass` on its own member, which ends all its questions. Bead 1 closes this: where the parents lead nowhere, the name comes from what `strayCaller` found. It lands first.

What stays open, as for a pane: a process that empties its own environment and leaves its parents. It runs as the same user of the machine, and only separate users would hold it. That is why the person's yes to the command shown is the guard for a member that asks, and no filter of words is.

**5. A permission question is a card to the operator, with the whole command, and it waits.**

- *Who puts it:* the holder, as an ask on the member's journal, at once and without a daemon's pass. It takes the answer from the store alone, for the one ask it wrote. It has no other door for an answer, since the agent's own commands could reach any socket or file of the same user. The store already refuses the member as the answerer (`ruleAnswerAsk`, `internal/store/policy.go:912`), once bead 1 is in.
- *Who may answer:* the operator, for a member's conversation with somebody else too. The command runs as the operator's user of the machine.
- *Where it shows:* as a card where cards show, from the first day and in every app. The same card is shown in place in the conversation when the app can (beads 10 to 12). One question, two places, one answer.
- *What it offers:* Allow once, and No. No "always": a rule made on a phone at one command is read by nobody afterwards, and lasting permissions have a place, the member's `args`. yardr adds "You decide" to every ask with options (`internal/store/asks.go:50`). Here it counts as No, and the card says so.
- *How the command is shown:* whole. An ask's context folds runs of spaces to one (`foldSpaces`, `asks.go:285`), which can change what a command means. So a command of one short line that folding leaves as it is stands on the card, and any other goes on it as a text file, unshortened, with its first lines above. Control characters and characters that turn the direction of text are written out as codes. The purpose the agent gave stands apart, marked as the agent's words.
- *When nobody answers:* it waits, and the member with it; new mail stays unread until then. After five minutes, or one where a person's mail waits, the operator is mailed as for a pane (`internal/dispatch/stall.go:36`). A silence never becomes a yes, and no time limit on Anthropic's side is documented.
- *When it is over:* if the turn is stopped, the member restarted, or Claude Code withdraws the question, the holder takes the card back. A holder that finds an open card of the one before it takes that back when it starts.
- *Two things are refused without a card:* a question of a helper agent, as in the trial, and Claude Code's tool for asking the user choices, which is switched off. The member asks a person in its text, or with a card of its own.

**6. Live text does not go through the store.**
The holder writes a small file, as the trial's chat is to do for yardr-wxge, and the server passes it on as yardr-0h07 has it. The store would sync every piece to disk and keep for ever what the letter says a moment later.

- *One file for each session, never one for each member.* A member's sessions run at the same time, so one file would put one person's text in place of another's and show it to the wrong reader. The line session writes `<home>/live/<member>.json`, as yardr-0h07 reads it. The session for a person writes `<home>/live/<member>@<user>.json`. In both names every byte but a small letter, a digit, `.`, `-` and `_` is written as `%` and its number. A person's name may hold a `/` and capitals (`internal/store/peermail.go:247`), `PutCrew` does not check a member's characters, and macOS takes `Ben` and `ben` for one file. So no two sessions share a path, and an ordinary name stays as yardr-0h07 reads it. The holder's status file and log are named by the same pair.
- *Which session a request reads is the yard's to say, not the client's.* The request stays `GET /user/screen?text=<member>`. The yard knows the person from the device's credential, and picks the session by the rule that sorts their mail: their own session where they have one; else the line session if they are an operator; else 404. No parameter names another person, so there is none to guess or to forge. The apps, the edge and the sealed channel need no change for it.
- *Who may read it*, then: a person their own session, and an operator the line session, or their own if they have one. An operator's device is never given another person's session here. It can still open that session's Screen, as today. On the yard's own socket only the line session is read, since a caller there has no device that proves a person.
- *Asked again before every line:* whether the device is still let in, and whether the session that was opened is still the one the rule picks. If not, the stream ends, and a client that opens it again gets the right one or a 404.
- *A served person without a session of their own* gets the letter only. The line session that answers them also writes the operator's matters.
- *Since bead 8* a member with an `env_for_<user>` runs over the stream with a session for each such person. Until then the runner refused to start one.
- These are walls between devices. The agents of a yard run as one user of the machine and can read its files, as `docs/users.md` says of all else.
- *A late client* gets the whole text as it stands, then what is added.
- *What it costs over the edge* (reckoned, not measured): only added text is sent, at most ten lines a second. An answer of 300 words is about 2 KB of text and 2 KB of wrapping, once for each device that looks, and about a third more where the edge carries it sealed. With nothing being written it is a beat of some 14 bytes every five seconds. A scrolling pane costs 3.2 KB a second (footplate, `docs/design/2026-12-25-footplate-fjwn-live-pane-watch.md`, at 45c18dc).

**7. What each other part needs in place of a pane**

| Part | From a pane today | Over the stream | The stream says it already |
|---|---|---|---|
| Rotation by age and handoff | a typed request, then a restart | the same request as a message; the next session is fresh, not resumed | yes: the end of a turn |
| Context percent | the session file | the tokens of the last message, against the yard's own table (`internal/agents/models.go:354`). Not the window the stream names: the trial saw 1,000,000 where Claude Code itself used 400,000 | tokens yes, window no |
| Usage for the count | the session file, by the session's id | the same reader and file (`Usage`, `internal/runner/herdr/usage.go:81`), by the id the holder records | also, in each result; not used, so that both ways count alike |
| Usage limit reached | an error line on the screen | `rate_limit_event` and the error of the turn, into the same marks and the same fallback model | yes; not tried |
| Limits before a start | the limits source | unchanged | – |
| Model and effort | flags at the start; a change restarts | the same flags and the same restart | it could change both live; not used at first |
| Login | env file, key file or the machine's login | the same environment, by the same code, which moves out of the herdr package to where both call it | – |
| Login missing or lost | the login screen | the error on the stream (`authentication_failed`), by the patterns in `harnesses/claude.yaml`. The member is marked as today and nothing is handed over. `/login` does not exist under `-p`; the yard's own login steps do it, or a terminal | yes; missing tried, lost in a session not |
| First-run screens and the question about an API key | read and answered | none came in a fresh home (tried). A key in the environment is used without asking (documented) | – |
| Folder trust | the dialog is read and answered, unless the member has `trust=false` | no dialog, and that is not the same as trust: see below | a line on standard error |
| Conversation sessions (`env_for_<user>`) | a pane for each person | a holder for each person, with its own inbox cursor, environment, live file, status file and log; bead 8 | – |

*Folder trust under `-p`.* Claude Code shows no trust dialog there, and goes on as if nobody had answered it (`claude --help`; `code.claude.com/docs`, permissions, "What runs before you trust a folder"). In a folder never trusted:

- The project's hooks, `env` and helper commands are used (a hook: tried), and the servers in its `.mcp.json` are connected without a question (read).
- The allow rules and additional directories in its `.claude/settings.json` are not used, and Claude Code says so on standard error (tried). Its deny and ask rules hold (read).

Where a pane session has already accepted the folder, that stands on record and nothing changes. Where none has, the holder puts Claude Code's line on the member. The operator opens `claude` there once and accepts, or lives with more cards. For the stream yardr does not write that record itself: every running Claude Code rewrites the same file (`internal/runner/herdr/trust.go:29`). `trust=false` means that a person wants to decide first, and no dialog waits for them here. Such a member is started with `--setting-sources user`, which leaves out the project's settings (the hook did not run: tried) and its `.mcp.json` (read).

**8. What herdr gives, and what becomes of it**

| Today | Over the stream |
|---|---|
| Looking in: Screen in footplate and in the Android and iOS apps, `SessionScreen` | Replaced. The holder writes a plain log (who wrote, the text, each tool call with its command, each result shortened), and names it on the handle. The Screen of today then shows it with no new call, as it does an exec session's. It does not follow live there; the conversation does. |
| Typing into the input | Given up. A person writes mail, which is what the apps send anyway. Typing on the Screen is refused, since there is no pane. |
| Escape | Replaced: `InterruptSession` sends the stream's own interrupt (bead 6). The person gets what was written, with a line that the turn was stopped. |
| Taking over in a terminal | Changed. `yardr crew stop <member>`, then `claude --resume <id>` in its directory; `yardr crew show` prints both. The two never run at once. What is typed there runs as the person and not as the member. |
| Slash commands (`/compact`, `/model`) | Given up. The yard's handoff and settings do this. |
| Seeing it all in one window at the machine | Given up for this member. Whoever wants it keeps herdr. |

**9. The setting is the member's `runner`, with the value `stream`.**
It exists, is stored, and decides which code is asked. A config key on the herdr runner would cost fewer lines, but then a session without a pane would have the runner whose every answer is about panes. Changing it is the operator's alone, as `kind` is, but the yardmaster does not run it on the operator's mail, as it may a change of `kind`: it takes the operator's own command or a card.

A switch, to and fro, goes by the standing switch that a change of model uses. The member is asked for its handoff when idle, the old session is ended by the runner that started it, and the new one starts from the handoff. If it does not come up, the old runner is put back and the operator is told. The conversation's memory does not move, only the handoff. Resuming the same Claude session under the other runner might work, but nobody tried it, and it would carry a full context along. The session's own runner stands on its handle from bead 3 on, and `CrewMember.RunnerOf` reads it there: the daemon asks that one to end the old session, and the member's own to start the next. Where the old session does not end, no new one is started.

The switch stands for a running member alone, whichever way the definition is saved (`putCrew`). One that does not run starts on the new runner as on any other setting, and is not put back where that fails.

**10. herdr stays the default for a new yard. Not yet the stream.**
It runs one harness of many, hangs its questions on an undocumented value, was never run on Linux or at a real usage limit, and leaves a new operator no terminal to look into. It may become the default for members of kind `claude` when the yardmaster of one yard has run on it for four weeks, through a usage limit and an upgrade of yardr and of Claude Code, with no mail lost and nobody going back to herdr for a reason, and when bead 9 is in. Changing the default is then one word and a card.

### If an undocumented thing goes

| What | What breaks | How the yard notices |
|---|---|---|
| `--permission-prompt-tool stdio` | No question reaches the yard. I expect Claude Code to refuse the flag and not start, or to refuse each call that would ask, as `-p` does with nobody to ask. Not tried. | Refused flag: the start fails with Claude Code's own line, the operator is told, and a member just switched goes back to herdr. Silent change: Claude Code sends a line of its own for a call it refuses with nobody asked (`system`, `permission_denied`, with no `decision_reason_type`; tried with 2.1.358 by leaving the flag out), and the holder says on the member and in `yardr doctor` that one came (bead 9). The `permission_denials` of a turn's result cannot tell this: it also lists the calls that a deny rule or a mode refused, which never come as a question either. A Bash command of several parts names what decided (`subcommandResults`) whoever refused it, so it is passed over, and a silent change shows at the next plain call. The way out is the documented one, an MCP tool that asks the holder: about 120 lines beside the core by my guess, not tried. |
| `CLAUDE_CODE_EMIT_SESSION_STATE_EVENTS` | Less: "idle" would be taken from the end of the turn, "blocked" from an open question. A turn that Claude Code starts itself would show only at its first text. | The holder never sees a state in the first turn; the same place says so. |

`yardr doctor` names the versions of Claude Code this was run with, and a newer one gets a line, not a refusal.

### The slice in work, what stays and what changes

Read on the branch of yardr-0h07 at 8e56af053, which had not landed.

- **yardr-0h07** keeps its request, its lines and its beat. Three things change. Bead 4 adds `ask`, the number of the card, beside the state `asking`. Bead 8 changes *which file* is read, from the member's to that of the session the caller's mail goes to, and *who may read*, from operators alone to each person for their own session. An operator with a session of their own then gets that one and no longer the line session. The page in `docs/api.md` says both, and loses the sentence that it is a first version.
- **yardr-wxge** goes with the trial, whose one member has only a line session. The holder writes that file for the line session, and a file of its own for every other.
- **footplate-android-bdek** stays, all but two things (bead 10): "Asks at its own chat" becomes the question itself, and text is drawn only where `answers` names a mail of that conversation. The line session also answers people who have no session of their own, and works on events; the operator may read that, but it does not belong in their thread.

### Builders over the stream

A builder has one task, no inbox and a worktree, and a group of them runs many harnesses. The holder would serve it as it is. What differs is what a turn's end means (a builder ends with an outcome, not a letter), that nobody waits for its words, and that people do go into builders' panes to help. The gain is smaller and the loss greater, so builders stay on herdr, and nothing here waits on them.

### Lines

All are guesses, taken from the trial's files (363 lines of ACP, 200 of the agent, 193 of the stream, 243 of process tracking) and from the places named. Without tests.

| Package | Lines | Room at 10f82e78c |
|---|---|---|
| `internal/store` (core) | 110 | 0 |
| `internal/dispatch` (core) | 120 | 444 |
| `internal/rpc` (core) | 83 | 0, once yardr-0h07 is in |
| `internal/server` (core) | 15 | 1 |
| **Core together** | **328** | |
| `internal/runner/stream` (new) | 1,450 | no ceiling |
| `internal/cli`, `internal/limits`, `internal/agents`, the harness file | 280 | no ceiling |

`internal/runner` has no room left and gets nothing. No week comes near the 1,000 lines of core. The store, the server and `internal/rpc` need a grant for each bead, since a week's allowance is not room under a ceiling. Nothing has to move out first. If the store's lines are to be found inside it, the ETA cells (`internal/store/eta.go`) are the move that `docs/contracts/core.md` already plans.

## 4. Left out

- ACP, and any harness but Claude Code; the code.
- A person who is no operator answering a permission question, and lasting permissions.
- Changing model and effort without a restart, and resuming a session under the other runner.
- Files in the prompt: a picture in a mail stays a path the agent reads, as today.
- Helpers' questions as cards. They are refused until somebody misses them.
- Live text for a member under herdr.

## 5. Open questions

**1. What may a stream member do without asking?**

- *(a) What the same member may in a pane:* its `args`, and the person's own Claude Code settings with their allow rules, hooks and the project's `CLAUDE.md`. In a folder nobody has trusted, the project's allow rules do not hold (answer 7). Cost: a rule the person once made for themselves also holds for the member, and the operator sees fewer cards than some would like.
- *(b) Nothing but reading:* no settings are loaded, and everything else asks, as in the trial. Cost: a card for nearly every command. A yardmaster would stand still most of the day. Files such as `CLAUDE.md` would have to be handed over by the holder.

I would take (a), so that a switch changes the way it runs and not what it may do. Somebody who wants (b) for one member sets it in that member's `args`.

**2. May a stream member run on a person's Claude plan?**
Anthropic's page on credentials says that a product built on its SDK should use an API key, and that a person may sign in to unmodified Claude Code with their own plan. `claude -p` is Claude Code itself, but the pages read do not name a program that drives it for its owner.

- *(a) Yes, the login the member has today.* Cost: if Anthropic reads it otherwise, every such member needs a key or goes back to herdr.
- *(b) Only with an API key.* Cost: it is paid by use, beside a plan already paid for, and few would switch.
- *(c) (a) for this yard, and (b) in what the docs tell others until Anthropic has said.* Cost: one mail to Anthropic, and docs that say less than the code allows.

I would take (c).

## 6. The beads it would become

Each lands alone. The lines are for product code without tests. The weeks begin on Monday.

| # | Depot | Title | Core lines | Beside it | What a person can see after it | After |
|---|---|---|---|---|---|---|
| 1 | yardr | Hold a crew member's command to its limits when its parent has ended | store 25 | – | such a command is refused, under herdr too | – |
| 2 | yardr | Hold Claude Code's stream in a process of its own | 0 | stream 600, cli 30 | nothing; no member can use it yet | – |
| 3 | yardr | Run a crew member over the stream and send what it writes last as its answer | store 30, dispatch 70, rpc 5 | stream 350, cli 90, others 30 | a member added with `--runner stream` answers mail | 1, 2 |
| 4 | yardr | Ask a stream member's permission questions as cards | dispatch 20, rpc 8 | stream 200 | a card with the whole command, Allow once, No | 3 |
| 5 | yardr | Show what a stream member is writing | 0 | stream 90 | the answer grows in the Android app | 3, yardr-0h07, footplate-android-bdek |
| 6 | yardr | Look into a stream member and stop its turn | store 10, server 15 | stream 60, cli 20 | Screen shows its log; Interrupt works | 3 |
| 7 | yardr | Switch a crew member between herdr and the stream | store 45, dispatch 30, rpc 10 | cli 40 | `crew set --runner`, with the way back | 4, 6 |
| 8 | yardr | Run a stream member's conversations with each person | rpc 60 | stream 80 | each person has their own, and sees it live, and nobody else's | 5, 7 |
| 9 | yardr | Tell when Claude Code's stream has changed | 0 | stream 70, cli 70 | a line in `yardr doctor` and on the member | 4 |
| 10 | footplate-android | Answer a member's question and stop its turn in the conversation | – | 250 | the card in the thread, and Stop | 4, 6, footplate-android-bdek |
| 11 | footplate | Show a member's answer as it is written, with its questions | – | 450 | the same on the desktop | 10 |
| 12 | footplate-ios | Show a member's answer as it is written, with its questions | – | 450 | the same on iOS | 10 |

| Week of | Beads | Core lines, of 1,000 |
|---|---|---|
| 4 Jan | 1, 2, 3 | 130 |
| 11 Jan | 4, 5, 6 | 53 |
| 18 Jan | 7, 8, 9 | 145 |

**1.** Goal: the name a write is judged by follows the member where the caller's parents lead nowhere. Where: `paneCrewSession`, `strayCaller` in `internal/store/caller.go`; `paneAuthorSession` in `internal/store/graph.go`. Done when a test with a real process whose parent has ended is refused `SetSetting`, `PutCrewSettings` and the answer to an ask in the operator's name, under a herdr handle too; when a person's own terminal is still taken for the person; and when the cost of one write is measured before and after.

**2.** Goal: the codec and the holder with its table of ends (answer 3). Where: `contrib/acp-trial/stream.go` and `family.go` at 58870571d, to be written anew and not merged; `internal/runner/exec.go` for the detached start; AGENTS.md gets the package. Done when tests with a stand-in `claude` show text, a tool, a question, a stopped turn and an end, and the holder living through its parent's death on macOS and Linux; and when one run with the real Claude Code on Linux is in a note.

**3.** Goal: the runner, `TakeInbox`, the reply rules of answers 1 and 2, the prime's words, the runner on the handle. An unknown runner's name is refused, and a change of runner is the operator's. Every question is refused with words that say why. A member with conversation sessions is refused, and folder trust is as in answer 7. Where: `crewRunning` in `internal/dispatch/crew.go`, `crewkeep.go`, `internal/store/configkeys.go` and `define.go`, the places that test for the word `herdr` where they mean "runs a harness" (`internal/limits/yard.go:455`, `internal/agents/modellists.go:141`, `internal/rpc/server.go:358`, `internal/cli/limits.go:455`, `needs.go:916`), and `internal/runner/herdr/herdr_crew.go` for the environment. Done when the three rows of answer 4 are tests over a real holder and all are refused; when two stream members who write to each other once stop there; when a daemon replaced in the middle of a turn loses nothing; when a turn cut off by `kill -9` is answered after the restart; when a turn without a login mails nobody; and when a member with an `env_for_<user>` and no `for` is not started.

**4.** Goal: answer 5. Where: `internal/dispatch/crewblocked.go` and `crewdialog.go`, which must not put a second card for the same question; `internal/store/askfiles.go`; the live line of yardr-0h07. Done when tests show a command with two spaces, with line breaks, of 20 KB and with a character that turns the text's direction, each whole; "You decide" as No; an answer in the agent's own name refused; and the card gone after a stop, a restart and a killed holder.

**5.** Goal: the live file of the line session, by the naming of answer 6. Where: `docs/api.md`, the live text; yardr-wxge. Done when a curl shows the lines as they come, and the time from the pipe to the line is under 300 ms.

**6.** Goal: the log, `InterruptSession`, and the two commands for a terminal in `yardr crew show`. Where: `internal/store/sessionpane.go:181`, `internal/server/server.go:213`. Done when today's Screen in each app shows the log without a change there, and an interrupt mails what was written.

**7.** Goal: answer 9. Where: `crewSwitchKeys` in `internal/store/crewswitch.go`, `internal/dispatch/crewswitch.go`. Done when a member goes over and back with its handoff, a start that fails puts herdr back, and the old session is ended by its own runner.

**8.** Goal: a holder for each person with `env_for_<user>`, a live file for each session, and the stream that picks the session by the caller (answer 6). Each session's handle has a name of its own in `agent`, by which Screen finds it today (`internal/store/sessionpane.go:291`). Where: `crewJobs` in `internal/dispatch/crewkeep.go`; `HasConversation` and the `Conversations` rows in `internal/store/crew.go`; `UserServer.screen` in `internal/rpc/screenstream.go`; `livetext.go` of yardr-0h07; `docs/api.md`. It changes who may read what, so it goes to the security review. Done when one test has the operator's line session and the sessions of two people of one member write at the same time, each its own words, with a device of each following from the first line to the last, and:

- each device gets its own session's words whole and not one of another's, plain and sealed, under the race detector;
- the operator's line session stays apart from both, and an operator with a session of their own gets that one;
- a person without a session of their own gets 404, and so does everybody else for whom the rule finds none, whatever else the query holds;
- the member `ida` with the people `b`, `B` and `b/c`, and members named `ida/b` and `ida@b`, have files of their own;
- taking away `env_for_<user>`, or the device, ends that stream before its next line.

**9.** Goal: the two rows of "If an undocumented thing goes". Done when a stand-in without the flag, one that refuses by itself and one without states are each named in `yardr doctor` and on the member.

**10 to 12.** Goal: the live letter where it is missing (footplate, iOS), the question in the thread with the same answers as its card, text only where `answers` names a mail of that thread, and Stop while the member writes. Where: `ui/ConversationScreen.kt` and `ui/AskPreviewView.kt`; `src/window/asks.rs` and `src/session.rs`; `Footplate/UI/ConversationScreen.swift` and `AskCard.swift`. Done when a question answered in the thread is gone from the cards and the other way round, and an older yard shows today's conversation. Android comes first, since bead footplate-android-bdek has the live letter there already.
