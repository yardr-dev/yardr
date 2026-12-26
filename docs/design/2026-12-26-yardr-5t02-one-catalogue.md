# One catalogue of what an agent runs on: harness, model, effort, with the subscription beside them

Design yardr-5t02, proposed 2026-12-26. A proposal as it was decided on, not a description of what the code does today; the decision is on the bead.

Some words first. A **harness** is the agent program yardr starts (Claude Code, Codex, opencode), and its **kind** is that program's short name (`claude`, `codex`). A **harness file** is `harnesses/<kind>.yaml`, built into the yardr binary, which says what yardr knows of a kind. A **group** is a pool of agents that works beads, and a **crew member** is an always-on agent. An **effort** is how hard a model reasons, as a word such as `high`. An **env file** is a file of environment variables that a group or a crew member names (`env_file`), and its sessions start with them. A **key file** is where the yard keeps a harness's API key for one user (`<yard home>/harness/<kind>/<user>.env`), and every session on that user's login gets it under its env file. The **operator** is the person who runs the yard. **footplate** is the desktop client.

## 1. The question

footplate can now change what a crew member runs on, and its choice of models is inconsistent: for one harness it shows one model, for another three nicknames, for a third a list written by hand. The question is what proper setup in yardr would replace this, and whether its order should be harness, then provider, then model, then effort. The aim is one place in yardr that says, for this yard, which harnesses are installed, which subscriptions and logins they reach, which models each offers and which efforts each model takes, read by every form, check and client.

The answer in short: the order is harness, then model, then effort, and the subscription is shown beside the model and not picked before it. The installed tool stays the source. What changes is that yardr reads whole rows from it (id, label, efforts) in place of bare names, keeps the last good list in one file, and gives everyone that same list.

## 2. What exists today

Read on 26 Dec 2026 at yardr cd3d02fe9 and footplate 3092d23.

### Three sources that disagree

| Source | Where | What it says |
|---|---|---|
| the tool's own list | `models` in a harness file (`ModelList`, `internal/store/harness_words.go`), read by `Models` and `pickModels` in `internal/agents/models.go` | model ids as plain strings, found by one pattern |
| a list by hand | `offers` in a harness file (`Offer`, `internal/store/harness.go`) | 2 to 4 ids with a label, one of them recommended for a yardmaster |
| the efforts of a kind | `flags.effort.levels` in a harness file (`Effort`, `internal/store/harness_effort.go`) | one list for all models of the kind |

A fourth list, `ModelContextWindow` in `internal/agents/models.go`, names Claude models by hand to say how large their context is.

### Who reads what

- The call `Providers` (`providersBoard`, `internal/rpc/server.go`) carries `models`, `offers` and `efforts` for each kind. It runs the tools of the kinds in use at every call, each with up to 20 seconds, and answers `not in use` for the others. With the argument `skip_models` it runs no tool and leaves every `models` empty. footplate does not send that argument: it asks for everything when it opens a yard, and again when a crew member's menu opens, unless such a read is still out (`toggle_run_menu`, `src/window/crewrun.rs`).
- An argument that a yard does not know is refused (`named`, `internal/rpc/api.go`) with the code `error`, which most other refusals have too. Only the sentence beside it says what was wrong.
- `ModelsKept` keeps the last good list in the server's memory, so a restart loses it. It keeps it only when the tool fails. A tool that answers in a new form, so that nothing is found, empties the list without an error.
- The group form (`listModels`, `internal/cli/groupform.go`) runs the tool itself, in the terminal's environment.
- The store's `fallbackProblems` (`internal/store/harness_model.go`) refuses a crew member's fallback model when another kind offers it and its own does not. It reads `offers` alone. `modelProblems` lets any model id through. `effortProblems` refuses a level that the kind lacks.
- `yardr harness show`, `yardr doctor --json` and the telemetry batch (`bucketModel`, `internal/telemetry/build.go`) read `offers` too.
- footplate's chooser shows `models`, and `offers` only when `models` is empty (`models_of`, `src/window/crewrun.rs`). Its Edit panel for a group shows `models` alone (`group_pick_choices`, `src/window/agents.rs`).

### What the installed tools say

I ran each tool's own list command on the yard's machine, signed in as it stood, and today's patterns over the output.

| Kind | Version | Command | Time | The tool lists | yardr finds today |
|---|---|---|---|---|---|
| claude | 2.1.358 | `claude --help` | 0.1 s | 3 aliases, as examples in a sentence | 3 |
| codex | 0.177.3 | `codex debug models` | 0.2 s | 13 models, 9 of them for a person to pick | 1, since it reads the config file and not this command |
| agy | 1.6.4 | `agy models` | 2.2 s | 23 ids with labels | 23, without the labels |
| opencode | 2.5.1 | `opencode models` | 0.6 s | 9 ids | 9 |
| opencode | 2.5.1 | `opencode models --standalone` | 1.3 s | 11 ids | not run |
| pi | 0.84.3 | `pi --list-models` | 0.9 s | 22 models of 4 subscriptions | 22 |
| grok | 1.0.116 | `grok models` | 1.3 s | 4 models | 1: the other three lines now begin with `-`, which the pattern does not allow |
| muse | 1.5.5 | none, its catalogue file | | 6 visible models, with the efforts of each | 6, without the efforts |
| kimi | 2.2.0 | none, its config file | | 4 models, with labels | 4, without the labels |

Copilot (1.0.129) has a fixed list of two in its harness file. Kiro is not installed on this machine, so nothing here was checked for it.

Five findings decide the shape of the proposal.

**A list belongs to a login, not to a machine.** A crew member here runs `zai/glm-5.3-flash` in opencode, which neither opencode command lists. Its env file sets `ZHIPU_API_KEY`. In an empty home, with a made-up value in that variable, `opencode models --standalone` lists `zai/glm-5.3-flash` and 48 more ids that it does not list without it. A made-up `DEEPSEEK_API_KEY` adds the two `deepseek/...` ids in the same way. So opencode lists what the variables of its environment open, and does not check the key. pi does the same: an empty home lists nothing, and a made-up `ZAI_API_KEY` gives its `zai` models. Without `--standalone`, opencode asks a background service that keeps the environment it was started with, which is why the two commands differ. yardr's sessions run with `--standalone`.

**An env file belongs to the member, not to the harness.** When `PutCrewSettings` moves a crew member to another harness, it takes away the model, effort, provider, fallback model and args, and keeps `env_file` (`switchedConfig`, `internal/store/crewswitch.go`). So what a member's list would be under a harness it does not run yet is already decided before the move. `PutGroupSettings` changes no `kind`. Only the group form on the yard's machine does, and it keeps `env_file` too.

**An answer does not prove a login.** In an empty home, signed out, Codex still prints a list (15 models, not the same ones) and so does Grok (2 in place of 4), both with exit code 0. Antigravity prints an error and exits with 1.

**The hand-written levels are behind too.** `agy --help` now names an effort `none` that `agy.yaml` lacks. Codex's `gpt-6.3-astra` takes `persistent`, which `codex.yaml` lacks, and `gpt-6-luna` does not take `ultra`, which `codex.yaml` allows for every model. Copilot and Grok have a `--reasoning-effort` flag and pi has `--thinking`, and their harness files name no effort at all.

**Claude Code has no list.** Its help gives three aliases with "e.g." and says that a full name works as well. This yard runs `claude-opus-5-6`, which the help does not name.

### What a subscription is known by

`Resolve` in `internal/limits/limits.go` says which subscription an agent burns: the `provider` setting of the group or crew member, else the entry for its kind in the `kinds` table of a limits source. The limits source that yardr ships maps seven kinds. opencode and pi are not among them, because one kind there reaches several subscriptions, so without a setting the yard says nothing for them. The decided design is [limits by provider](2026-10-12-yardr-t5ts-limits-by-provider.md).

## 3. The proposal

### Point 1: the order

**Recommendation: a person picks harness, then model, then effort. The subscription is shown beside the model.** Provider as a step of its own would ask a question that is already answered: Claude Code burns an Anthropic login, and Antigravity burns Google's even when it runs a Claude model. Only in opencode and pi does one harness reach several, and there the model's id begins with it.

"Provider" is three facts today. They get three words, for documents and for what a person is shown. No stored key is renamed.

| Word | What it is | Which fields carry it today |
|---|---|---|
| **maker** | who makes the harness | `provider` in a harness file; `kinds[].provider` in `Providers`; `provider` in `yardr doctor --json` |
| **author** | who makes the model | none. It shows only in labels and ids. Nothing in yardr needs it, so no field is added |
| **subscription** | whose allowance is burned | the `provider` setting of a group or crew member; `groups[].provider`, `crew[].provider` and `providers[]` in `Providers`; the `kinds` table of a limits source; `provider` in the answer of `PutCrewSettings` |

The same model under two subscriptions is two rows. With that key in its environment, opencode lists `zai/glm-5.3-flash`, `zai-coding-plan/glm-5.3-flash` and `zhipuai/glm-5.3-flash`. A person who picks one of them picks the subscription with it.

### Point 2: the rows

**Recommendation: a list is rows, read by one of two general ways that a harness file configures.** A row has five fields, each empty where the tool does not say:

| Field | What it is |
|---|---|
| `id` | what `model=` takes, exactly as the tool prints it |
| `label` | the name a person reads; a client shows the id where it is empty |
| `efforts` | the levels this model takes; empty means the levels of the kind hold, where the kind takes an effort |
| `effort` | the level the model runs at when nobody sets one |
| `subscription` | the front of the id, in opencode and pi |

The two ways:

- **From text**, for help texts and columns: `pick` stays a pattern, and its groups may have names (`id`, `label`, `effort`, `subscription`). A pattern with no group named `id` makes the id as today, from its groups joined with `/`, leaving `label` and `effort` out.
- **From JSON**, a new word `json` in place of `pick`: paths of keys joined by dots, as harness files already use for session files. A step through a list goes through each of its entries.

```yaml
# codex.yaml
models:
  run: [codex, debug, models]
  json:
    rows: models
    id: slug
    label: display_name
    efforts: supported_reasoning_levels.effort
    effort: default_reasoning_level
    where: {visibility: list}

# agy.yaml
models:
  run: [agy, models]
  pick: '(?m)^[ \t]*(?P<id>\S+?(?:-(?P<effort>low|medium|high|xhigh|max))?)\t(?P<label>.*)$'

# opencode.yaml
models:
  run: [opencode, models, --standalone]
  env: true
  pick: '(?m)^[ \t]*(?P<id>(?P<subscription>[^/\s]+)/\S+)[ \t]*$'
```

I wrote both readers as a throwaway program outside the repository and ran them over the real output of 26 Dec 2026. Muse, Grok, Kimi and pi came out right as well, by configuration alone. One worked row for each of the four kinds the question names:

| Command | Row |
|---|---|
| `claude --help` | `{"id":"opus","label":"","efforts":[],"effort":"","subscription":""}` |
| `codex debug models` | `{"id":"gpt-6-luna","label":"GPT-6-Luna","efforts":["low","medium","high","xhigh","max"],"effort":"medium","subscription":""}` |
| `agy models` | `{"id":"gemini-4-neon-high","label":"Gemini Neon (High)","efforts":["high"],"effort":"high","subscription":""}` |
| `opencode models --standalone` | `{"id":"deepseek/deepseek-v4-pro","label":"","efforts":[],"effort":"","subscription":"deepseek"}` |

**An id that carries its effort stays whole.** Its row has that one level as `efforts` and as `effort`. A client that finds one level which is also the default shows no choice of effort, since the model was the choice. yardr does not fold the four `gemini-4-neon-...` ids into one model, because it would then have to build an id that the tool never printed. Antigravity's two ids without a level have empty `efforts`, so the levels of the kind hold for them.

Two more words in `models`:

- `env: true` says that the list depends on the environment (opencode, pi). See point 4.
- `partial: true` says that the list is examples and not everything (Claude Code). See point 6.

`run` is already a word that only yardr's own harness files may set, because it names a command the yard runs. `env` joins it, because it decides which command is given a login's variables.

### Point 3: `offers`

**Recommendation: `offers` shrinks to the recommendation and leaves the menus.** Each file keeps the one entry recommended for a yardmaster, and the one for builders where it has one. No tool says that. The label stays, without a version where the id is an alias: `Opus`, not `Opus 5.5`. `Harness.Check` then asks for 1 or 2 entries, each recommended for something.

It cannot go altogether. A setup shows it before the harness is installed, when there is no tool to ask.

What a kind shows when there is no list from the tool:

| State | Rows | What stands beside them |
|---|---|---|
| not installed | none | `not installed`, and the recommended model as a suggestion |
| installed, the tool refuses because nobody is signed in | none, or the last good ones | the last line the tool printed on stderr, and the recommended model |
| installed, signed out, and the tool prints a list anyway | those rows | `signed_in` is empty, which a client already shows as `not signed in` |

Today a failing tool gives `exit status 1`. The tool's own last line is more use, and is cut at 200 characters.

One consequence is outside the menus. The telemetry batch sends a model's name only if `offers` has it, and `other` for the rest, so that nothing a person typed leaves the yard. With shorter `offers`, more is `other`. Question 2 in section 5 is about this.

### Point 4: freshness

**Recommendation: the last good lists are kept in one file, and a list is read again only when somebody asks for it.** The file is `<yard home>/models.json`. The server alone writes it, whole, by a rename. It holds, for each list: the kind, the paths of the env file and key file it was read with, the change times of these and of the program, when it was read, why the last read failed, and the rows. It holds no value from those files and no account address. Deleting it costs one slow answer.

It is a file and not a record in the store because it is a copy of what the tools say, and it needs no migration and no backup.

When `Providers` is called, each list that the call asks for follows the first line that fits:

| State of the kept list | What the caller gets | What runs |
|---|---|---|
| none, or the program or one of the list's files changed since | waits for the tool, up to 20 s as today | the tool, once |
| read less than 10 minutes ago | the kept rows | nothing |
| older | the kept rows at once, with the time they were read | the tool, once, after the answer |

So a menu opens at once from the second time on, also after a restart, and an upgraded tool shows its new models at the next opening. A model that a provider adds without a new version of the tool shows at the opening after a refresh. Two calls at the same time share one run. Nothing runs on a timer.

A read that fails, or that finds nothing where there were rows before, keeps the rows and their time and says why. That covers a tool that changes the form of its output.

**A list for each login, where the list depends on it.** A list is known by its kind and by the files that its environment comes from: the env file, the key file, both, or neither. Which files count depends on the kind:

- For a kind with `env: true` (opencode, pi), any env file counts, since any variable in it may open models.
- For the other kinds, an env file counts only if it moves the login, which `agents.LoginEntries` already tells.
- A key file counts for a kind that takes an API key (`login_env`: Claude Code and Codex), if the env file does not set that key itself. The user is the operator for a crew member, and `EffectiveLogin` for a group, as when a session starts.

The tool is run with the server's environment and those entries over it, as a limits command already is for a group's login (`Answerer.Env`, `internal/limits`). Groups and crew members with the same files share one list, so most of a yard shares the one that has no files. A list whose files nobody on the yard has any more is dropped at the next write. I ran this rule as a throwaway program over yardr's own packages, for Claude Code, Codex, opencode and pi.

**A list is asked for by naming who it is for.** `Providers` takes three more arguments: `kind`, and `group` or `crew` with it. The server looks up the env file and the login of that name, and reads that one list by the table above. Everything else is answered from the file. So a menu runs at most one tool when it opens, and one for each other harness a person picks in it, in use or not.

| What the person does | What the client sends | The list that is read |
|---|---|---|
| opens the yard in footplate, or its Agents view | `{"skip_models": true}` | none: the kept lists come as they are, however old |
| opens the menu of `signalman`, on opencode | `{"kind": "opencode", "crew": "signalman"}` | opencode's, with the env file of `signalman` |
| picks another harness for `signalman` there, not saved yet | `{"kind": "pi", "crew": "signalman"}` | pi's, with the same env file, since the move keeps it |
| edits the group `builders` | `{"kind": "codex", "group": "builders"}` | Codex's, with what the env file and the login of `builders` give |
| makes a new group or crew member | `{"kind": "codex"}` | Codex's for the operator's login, with no env file |

A name, and not a path, is sent, so that no caller can have the server read a file that the operator did not set. A `group` or `crew` without `kind`, both at once, any of the three with `skip_models`, and a name the yard does not have are refused.

`skip_models` still means that no tool runs and `models` stays empty, and the answer now carries the kept lists as well. A list that was never read is not among them. Without arguments, `Providers` reads the list of each group and crew member under the harness it runs, and for each harness in use also the list a new member would get, which older clients are shown (point 5). It reads nothing for a harness that nobody runs. That call can run many tools, one for each list. It is there for older clients, and a new client never sends it to a yard that has `lists`.

An `env_command` is not run to make a list, which is the rule `CrewReader` already keeps. Such a crew member has the list of its env file, and nothing is told as missing from it (point 6). A crew member's conversations with single users can have env files of their own (`env_for_<user>`). They run the same `model` setting, so the menu shows the list of the member's own session.

One limit remains. The server's environment is not always the environment of a session's pane, so a variable that only the pane has is not seen. A model that this hides can still be typed.

### Point 5: one reader

**Recommendation: `Providers` carries the lists, and everyone reads them there, except the store, which reads the file.** Each kind gets one new field beside today's `models` and `offers`. It is in every answer, as `[]` where nothing is kept, so a client can tell a yard that has it from an older one:

```json
{
  "kind": "opencode",
  "lists": [
    {"new": true, "groups": ["builders"], "crew": ["yardmaster"],
     "read_at": "2026-12-26T09:12:04Z", "unknown": "", "partial": false,
     "rows": [{"id": "deepseek/deepseek-v4-pro", "label": "", "efforts": [], "effort": "", "subscription": "deepseek"}]},
    {"new": false, "groups": [], "crew": ["signalman"],
     "read_at": "2026-12-26T09:12:05Z", "unknown": "", "partial": false,
     "rows": [{"id": "zai/glm-5.3-flash", "label": "", "efforts": [], "effort": "", "subscription": "zai"}]}
  ],
  "crew": [{"name": "signalman", "model": "zai/glm-5.3-flash", "provider": "", "unlisted": []}]
}
```

**Each list says whom it is for.** `groups` and `crew` name everyone who would have this list under this kind, whether they run the kind today or not. Here `builders` and `yardmaster` run Claude Code. `new` marks the list that a group or crew member not made yet would have. The server works the names out at each call from the settings and files as they stand, so they are never stored. No path and no name of a variable is sent.

**A client learns what the yard can do from a call that runs no tool.** Its first call to a yard is `{"skip_models": true}`, before any menu needs a list:

| The yard's answer | The yard is | What the client does from then on |
|---|---|---|
| kinds with `lists` | new | asks with `kind` for one list at a time, as below, and never for all of them |
| kinds without `lists` | older, but knows `skip_models` | sends `{}` at once, and does what it does today |
| a refusal | older still | the same; a refusal that had another reason comes back on `{}` and is shown as today |

The client does not try `kind` first and fall back when it is refused. It would have to tell that refusal from others by its sentence. It asks this first question again whenever it reads the yard whole, as it does after the yard was upgraded.

Its call for one list is a read of its own. It waits for no other read, and no other read holds it back or replaces its answer: the client keeps that answer by kind and name, beside the board. A menu that is opened before the first answer is there waits for that answer alone, for which the yard runs no tool, and then asks for its one list. So on a yard that has kept nothing yet, the first menu waits for one tool, however many lists the yard has.

At a yard with `lists`, a client has one rule, for the harness a member runs and for any other it could be moved to:

1. When a menu opens, or another harness is picked in it, ask with `kind` and the name, or with `kind` alone for a member not made yet. The server runs no tool if the list is fresh.
2. Until the answer is there, show the list of that kind that names the member (or the one with `new`), from its own last call for it or else from the board, with the time it was read. If there is none, show that the list is being read. Never show another list in its place. A model can be typed all the while.
3. If the answer has no such list (the harness is not installed, or it lists no models), show the recommended model.

If the member's env file cannot be read, the answer has a list that names the member, with no rows and the reason in `unknown`. No tool is run, and that list is not kept. The session would not start either.

Two edits are not saved when the menu opens, and the name alone does not cover them. A pick of another `login_for` in footplate's Edit panel counts once it is saved: until then the list is that of the login that stands. A group in the import of a pack is not on the yard yet, so its form shows the `new` list. In both cases a model can be typed, and `unlisted` says afterwards whether it is in the right list.

For older clients, `models` is the ids of the list with `new`, `models_unknown` and `models_earlier` keep their meaning, and `offers` stays.

- **The group form** calls `Providers` with `kind`, and with the name where the group or crew member exists. It shows label, id and, where there is one, the subscription. Then it asks for the effort, which it does not do today, from the row or else from the kind. If the call fails, or an older server that still runs refuses `kind`, the model is typed, as today.
- **footplate** reads `lists` in the chooser and in the Edit panel, through one function. At an older yard it does what it does today.
- **The store** cannot run a tool inside a write. It may read the kept file, as `CrewReader` reads files inside a write today. The way in is a new function field on `Catalogue`, `Listed(kind)`, which gives the rows of all the kept lists of a kind. `Catalogue` has such a field already (`Executable`). A store opened without it knows no rows and behaves as today.

**The direction fails on `fallbackProblems`.** It cannot refuse by the rows. Claude Code lists three aliases, so `claude-opus-5-6` is missing from its list although it runs, and Antigravity already lists Claude models under similar ids. The day one of those ids is the same as Claude's own, a valid fallback would be refused as a model of Antigravity. opencode and pi already list the same ids, `deepseek/deepseek-v4-pro` for one, and what each lists depends on a key. The next smallest thing is this: the refusal stays on `offers`, a model that the member's own kind lists is always let through, and everything else is told and not refused (point 6).

### Point 6: what stays free text

**Recommendation: `model=` stays free text, and a setting that its list lacks is told, never refused.** A tool may take an id it does not list, and only the provider knows what an account may use ([groups.md](../groups.md#models)). A list can also be old, or be another login's. If the store refused by it, the same command would pass or fail depending on when a file was last written.

- `unlisted` on a group or crew member in `Providers` names which of its settings, `model` or `effort`, are missing from the list that names it under the kind it runs. A client marks it `not in the list`. It is empty where there is no list, where the list is `partial`, and for a crew member with an `env_command`, since the yard then does not know the login. On a yard that has kept nothing yet, the marks therefore appear as the lists are first read.
- The group form and footplate offer only the efforts of the model's row, so nobody picks a wrong one from a menu.
- `effortProblems` still refuses a level that nothing names. It accepts a level that the harness file names, and now also one that any kept row of the kind names. So `effort=persistent` works for Codex without a yardr release. A level read from a tool is held to the rule for a level in a harness file: one plain word, never `default`. It must also not begin with a dash.

`effort=ultra` with `gpt-6-luna` is therefore saved as today and fails at the session's first request. What is new is that the yard says so beforehand, wherever the group is shown.

### Each fact, its source and its freshness

| Fact | Source | Stays fresh without a yardr release | When it cannot be read |
|---|---|---|---|
| installed | the program on the server's `PATH`, at each call | yes | `installed: false`, no rows |
| signed in | the yard's key file and its events, as today | yes | empty, shown as `not signed in` |
| login of a crew member | `CrewReader`, as today | yes | an empty account, shown as not known |
| models, labels | the tool's list | yes | the last good rows with their time and the reason, else the recommended model |
| efforts of a model | the tool's list: Codex, Muse, and Antigravity by its ids | yes | the levels of the kind |
| efforts of a kind | the harness file | **no** for Claude Code: a new level needs a release, or the flag in `args` | the kind takes no effort |
| subscription | the `provider` setting, else a limits source, else the row's front | yes | empty, shown as not known |
| recommended model | the harness file | **no**, and it need not: it is yardr's advice | nothing is recommended |
| maker | the harness file | no, it does not change | empty (opencode, pi) |

### What a person sees

In footplate, for a crew member on opencode, a few of the rows. The middle column is the subscription:

```text
Model                                      Effort
  harness default                          (none: opencode takes no effort)
  deepseek-v4-pro        deepseek
✓ glm-5.3-flash          zai
  glm-5.3-flash          zai-coding-plan
  big-pickle             opencode
  list read 4 minutes ago
```

For Codex the Effort column holds what the chosen model takes, with its default marked:

```text
Model                                      Effort
  GPT-6.3-Astra                            harness default
✓ GPT-6-Luna                               low
  GPT-6-Sol                                medium   (the model's own)
                                           high · xhigh · max
```

On a terminal, `yardr harness show codex` prints the kept rows under `Models it lists`, with the time they were read, and the recommended ones apart from them.

### Cost

Lines of Go outside tests. The readers and the rule for whose list it is are counted: 91 and 77 lines in the throwaway programs. The block in `providersBoard` that runs the tools (49 lines) and the check of `offers` (24 lines) are counted in today's code. The rest is estimated from neighbouring code. Room is what `sh .yardr/test sizes` printed at cd3d02fe9.

| Package | Added | Removed | Net | Room |
|---|---:|---:|---:|---:|
| `internal/agents` | 347: readers 91, whose list it is 77, kept lists 125, checks 54 (24 moved from the store) | 75 (`ModelsKept`, most of `pickModels`) | +272 | no package ceiling |
| `internal/store` | 51: the row 16, the JSON paths 14, words of `ModelList` 8, `Listed` 5, effort 5, fallback 3 | 24 (the check of `offers`, moved to `internal/agents/words.go`) | +27 | 60 |
| `internal/rpc` | 56: the call into agents 23, with `skip_models`, fields 3, the three arguments and their refusals 10, the env file and login of each group and crew member 8, `unlisted` 12 | 49 (the block that runs the tools) | +7 | 17 |
| `internal/server` | 2: gives the store `Listed` | 0 | +2 | 8 |
| `internal/runner` | 0 | 0 | 0 | 0 |
| `internal/cli` | 45: the group form, `harness show` | 10 | +35 | no package ceiling; `doctor.go` has no room and changes one line in place |

Harness files change by about 60 lines, and footplate by about 180 lines of Rust, both estimated.

The move out of the store is needed. Without it the store would keep 9 of its 60 lines, and other work lands there too.

What it adds, whole:

- **Stored:** the file `<yard home>/models.json`. No field in the store and no migration.
- **Background read:** one run of a tool, started by a call to `Providers` after its answer. None by the clock.
- **Words in harness files:** `models.json`, `models.env`, `models.partial`, and names for groups in `models.pick`. The format stays at version 1, since all are optional.
- **Arguments of `Providers`:** `kind`, `group` and `crew`. With `skip_models`, which exists, the answer now has the kept lists.
- **Contract:** rules 5 and 19 of [the harness contract](../contracts/harness.md), for the new words and for `env` as a guarded one.

## 4. Left out

- **Why a pick in the chooser changed nothing.** It is a bug to find on its own.
- **A provider step**, for the reason in point 1, and a field for the author of a model.
- **A record of models in the store.** It would need a migration and a rule for when it is wrong. A file that can be deleted needs neither.
- **Refusing by the lists**, for the reasons in points 5 and 6.
- **Asking a provider's API for its models.** It would need a login's token in yardr. The tools' own commands are enough.
- **Reading the subscription of opencode and pi from the model for limits.** `Resolve` stays as it is. The row's front is shown; only the `provider` setting decides which allowance is counted.
- **The model behind an alias.** No command of Claude Code says which model `opus` runs. The running session does, and yardr already compares it with what was asked.
- **The context window as a field of a row.** Codex, Muse and pi print it, but yardr reads Codex's from the session, and its one list by hand is Claude's, which no tool prints.
- **Folding Antigravity's ids into one model with several efforts**, for the reason in point 2.
- **Routing by model or price, prices, scores, a model for one message, harness files outside the binary** ([yardr-tpb2](2026-10-17-yardr-tpb2-harness-packs.md)), and any change to the settings of a group or crew member.

## 5. Open questions

1. **Is the order harness, model, effort, with the subscription beside the model?**
   - *Yes.* Three picks at most. In opencode and pi, a person reads the subscription in the row. I would take this.
   - *No, a provider step between harness and model.* One more pick for every harness, with one entry in it for eight of the ten. It would shorten the list in opencode and pi, where one key can bring 49 rows. Grouping the rows by subscription in the client does that too.

2. **May telemetry name fewer models once `offers` is shorter?** This matters only to yards that turned telemetry on.
   - *Yes, more of them become `other`.* It costs nothing to build, and the numbers say less. Many models are `other` already: a full id such as `claude-opus-5-6` is not in `offers`. I would take this.
   - *No, keep a list of names for telemetry alone.* It is about 10 lines and one more list by hand, which goes out of date as `offers` did.

3. **May the server run a tool's list command with the variables of a crew member's or group's env file or key file?** Those files hold API keys. It matters most for opencode and pi, whose lists depend on them. The program is the one that gets the same variables when the session starts.
   - *Yes.* The list is right for that login. Limits commands already work this way. I would take this.
   - *No, list only for the machine's login.* No key goes to a further run of the tool. Each kind then has one list, which names everybody, and the arguments `group` and `crew` fall away. The model of the crew member in section 2 then stays missing from its own list, and must be typed.

## 6. The beads it would become

No bead below is filed yet, except the first, which already exists.

### Fixes that stand without the rest

They can land in any order among themselves, before or without a decision on this design. All but F5 change lines that a bead of the feature changes again, so that bead waits for them. The table under "The feature" says which.

**F1. yardr-qbv3, Codex: list the models the installed Codex offers.** Already shaped and open. Its pattern gives the right 9 ids today. Bead 1 below replaces it with paths, and does not start before it has landed.

**F2. Grok: list every model `grok models` prints.**
Goal: 4 models in place of 1. Where: `models.pick` in `harnesses/grok.yaml`, and the grok row of `TestModelsWords` in `internal/agents/models_test.go`. The pattern must take a line that begins with `-` as well as `*` or nothing. Done when the test's text has all three forms and every model is found, and a note gives the result of a real run.

**F3. opencode: list its models with `--standalone`, as its sessions run.**
Goal: the list no longer depends on when a background service was started. Where: `models.run` in `harnesses/opencode.yaml`. Done when the command has the flag, a comment says why, and a note gives the ids with and without it.

**F4. Efforts: bring the levels in the harness files up to what the tools take.**
Goal: `none` for Antigravity, `persistent` for Codex, and an effort for Copilot (`--reasoning-effort`) and pi (`--thinking`). Grok's help names its flag but no levels, so Grok waits until its levels are known. Where: `flags.effort` in the four files, and the paragraph "Effort" of `docs/groups.md`. Done when `yardr harness show` prints the levels, and a comment in each file gives the tool's version and the words they were read from.

**F5. Context window: know the current Claude models.**
Goal: `claude-opus-5-6` and `claude-sonnet-5-6` are missing from `ModelContextWindow`, so yardr takes 200,000 tokens for them where it takes 400,000 for the models before them, and asks a crew member for its handoff that much earlier. Where: `internal/agents/models.go`. Check first which window Claude Code uses for the two; I did not. Done when both have a row in the test, with the source of the number in the comment.

**F6. footplate: the Edit panel of a group offers what the chooser offers.**
Goal: a kind with no `models` shows its `offers` in both. Where: `group_pick_choices` in `src/window/agents.rs`, `models_of` in `src/window/crewrun.rs`. Done when both use one function, with a window test for a kind without `models`. Bead 4 below builds on that function, and older yards still need what it does.

### The feature

Each "waits for" is a hard dependency, to be set when the beads are filed: the bead does not start before the others have landed.

| Bead | Waits for | Why |
|---|---|---|
| 1 | F1, F2, F3 | they change `models` in `codex.yaml`, `grok.yaml` and `opencode.yaml`, and F1 and F2 change rows of `TestModelsWords`; bead 1 rewrites all of these |
| 2 | 1, and the answer to question 3 | it keeps the rows that bead 1 reads |
| 3 | 2, F4 | it reads the kept lists; F4 and bead 3 both change the paragraph "Effort" of `docs/groups.md` |
| 4 (footplate) | 2, F6 | it asks for the lists; F6 makes the one function that the chooser and the Edit panel share, and bead 4 gives that function the rows |
| 5 | 3, 4, and the answer to question 2 | no menu may still need the full `offers` |

F5 holds nothing up: it changes the function `ModelContextWindow` alone, which no other bead touches. F4 and bead 1 both change `codex.yaml`, `agy.yaml` and `pi.yaml`, but different keys of them. Bead 4 does not wait for bead 3.

**1. Read a harness's models as rows.**
Goal: `Models` gives rows with id, label, efforts, effort and subscription, from text or from JSON. `Providers` answers as before. Where: `ModelList` in `internal/store/harness_words.go`, `internal/agents/models.go`, `checkWords` and `guardedKeys` in `internal/agents`, the harness files, rules 5 and 19 of `docs/contracts/harness.md`. The check of `offers` moves to `internal/agents/words.go` here. Waits for F1, F2 and F3. Done when `TestModelsWords` has a row in full for every kind, a file with both `pick` and `json` is refused, a yard's own file that sets `env` is refused, and a note gives the rows of a real run for each installed kind.

**2. Keep the lists, and answer `Providers` from them.**
Goal: point 4, the field `lists` with `groups`, `crew` and `new` on each list, `unlisted`, the arguments `kind`, `group` and `crew`, and the kept lists in an answer to `skip_models`. Where: a new file in `internal/agents`, `providersBoard` in `internal/rpc/server.go`, `OperatorCalls` in `internal/rpc/api.go`, `docs/api.md`. The entries and their order are those of `crewSessionEnv` and `groupEnv` in `internal/runner/herdr/herdr_crew.go`. Waits for bead 1 and question 3. Done when tests show each line of the table in point 4, a list that survives a restart, a tool that finds nothing and keeps its rows, two calls that share one run, and that no key is in the file and no path in the answer. Tests on which tools run show:
- on a yard with several groups and crew members, all with different lists and nothing kept, a first call with `kind` and `crew` runs one tool once, with that member's files, and no other;
- `skip_models` runs no tool: with nothing kept, every kind has `lists` as `[]`; after the call above, the one list is there.

Tests on whose list it is show:
- two crew members on opencode with different env files, each named by its own list, and two with the same file sharing one;
- a crew member on Claude Code with an env file, asked for under opencode: opencode's list with that file names it, though it does not run opencode, and only that one tool ran;
- the same member after the move is saved: the same list names it, and no tool runs;
- an env file that moves no login: its group shares Codex's list with everybody, and has its own under opencode;
- a group whose `login_for` user has a Codex key file: a list of its own, and not where its env file sets the key itself;
- `kind` alone gives the list with `new`, and a call without arguments fills `models` for a harness that only a member with an env file runs;
- an env file that changed, one that cannot be read, and one that the member no longer names;
- each refused combination of arguments.

**3. Let the store, the group form and `harness show` read the rows.** Waits for bead 2 and F4.
Goal: `Catalogue.Listed`, the change to `effortProblems` and to `fallbackProblems`, the group form with labels and an effort. Where: `internal/store/catalogue.go`, `harness_effort.go`, `harness_model.go`, `internal/server/server.go`, `internal/cli/groupform.go`, `harness.go` and `doctor.go`, `docs/groups.md`. Done when a level that only a kept row names is saved, one that nothing names is refused, a store with no `Listed` behaves as today, and the form's test picks a model by its label and one of that model's efforts, asks with the name of a group it edits after another agent is picked, and asks without a name for a new one.

**4. footplate: choose from the rows.** Waits for bead 2 and F6, not for bead 3.
Goal: the chooser and the Edit panel show label, subscription and the efforts of the chosen model, mark a setting that is `unlisted`, say when the list was read, learn from the first call whether the yard has `lists`, and follow the three steps of point 5 for whose list to show, also when a person picks another harness. Where: `src/api.rs`, `src/model.rs` (`ask_providers`, and a read of its own for one list), `src/fake.rs`, `src/window/crewrun.rs`, `src/window/agents.rs`, `docs/window.md`. Done when window tests cover rows with and without labels, a model with one fixed effort, a model that lacks the effort now set, two members on one harness with different lists, a move to a harness where no list names the member yet (the menu says it is reading, asks with `kind` and `crew`, and shows no other list's rows), a move to one where a list names it already (its rows show at once, and it still asks), and shots show both themes. Tests on the first calls to a yard show, each from a client that has read nothing yet:
- a yard with `lists`: `{"skip_models": true}` is sent, then, for the menu that opens, one call with `kind` and `crew`, and never `{}`;
- a menu opened before the first answer: it asks for its list as soon as that answer is there;
- an older yard that answers `skip_models` without `lists`, and one that refuses it: each is sent `{}` next and never `kind`, and its menu is that of today;
- a call for one list that is out while the yard is read again: its answer still fills the menu.

**5. Shrink `offers` to the recommendation.** Waits for beads 3 and 4, so that no menu still needs it, and for question 2.
Goal: point 3. Where: `offers` in the harness files, its check in `internal/agents/words.go`, `internal/telemetry/build.go` or `docs/telemetry.md` as question 2 is answered, `docs/groups.md`. Done when every file with `offers` has 1 or 2 entries, each recommended for something, no label names a version beside an alias, and `yardr doctor --json` on a machine without the harness still shows the recommended model.
