# Providers, accounts, harnesses and models: one model for the yard, and the pages that show it

Design yardr-8v61, proposed 2026-12-28. A proposal as it was decided on, not a description of what the code does today; the decision is on the bead.

Some words first. A **harness** is the agent program yardr starts (Claude Code, Codex, opencode), and its **kind** is that program's short name (`claude`, `codex`). A **harness file** is `harnesses/<kind>.yaml`, built into yardr, which says what yardr knows of a kind. A **group** is a pool of agents that works beads; a **crew member** is an always-on agent; a **route** says which group takes which work. An **env file** is a file of environment variables that a group or crew member names (`env_file`). A **key file** is where the yard keeps a harness's API key for one user (`<yard home>/harness/<kind>/<user>.env`). A **limits source** is a command the yard runs to learn how much of a provider's allowance is used; a **window** is one such allowance, for five hours or a week. The **operator** is the person who runs the yard. **footplate** is the desktop client, and **Config** is its view of a yard's settings.

## 1. The question

A yard has providers, accounts, keys, harnesses and models, and today the yard and footplate mix them. Config's Providers page draws rows by provider, switches them by harness, counts them by group, and hides the account, the key and the models. The first run already gets this right: it lists the agents on the computer, says how far each one is, and signs in to them one at a time. The question is what the pieces are, what each one owns, where a person sees and changes each, and what has to change in the yard and in footplate so that both say the same thing.

The answer in short:

- A **provider** is who is paid. An **account** is one harness's sign-in at a provider. A **key** is one of the two ways an account signs in, and not a piece of its own.
- The yard works accounts out each time it is asked, and stores none.
- Config's Providers page has one row for each account, with a switch that acts on that account. Harnesses, with their install, sign-in and models, are listed by themselves, as the first run lists them.

## 2. What exists today

Read on 28 Dec 2026 at yardr d8e10b500 and footplate 20eda6f. Nothing was run except the tests that read this folder.

### Each piece, and what is wrong

| Piece | Where it is stored | Which call serves it | Where footplate shows it | What is wrong |
|---|---|---|---|---|
| Provider | the `provider` setting of a group or crew member, else the `kinds` table of a limits source (`Resolve`, `internal/limits/limits.go`) | `Providers`: `groups[].provider`, `crew[].provider`, `providers[]`; `ProviderStatus`: `limits[].provider` | the head of a band | `kinds[].provider` in the same answer is another fact, the maker of the harness |
| Account | nowhere. It is the harness's own login on the machine, or a folder or key that an env file or key file names | in part: `ProviderStatus.limits[].login`, a digest; `PutCrewSettings`: `logins`, for a crew member alone | the plan, in grey; the login's kind before each window where there are two | no call says which groups run on which login, so no client can |
| Key | the operator's key file, or an env file | `Providers`: `signed_in` is `key`, for the operator's key file alone | in the words of a sign-in step | not shown for a harness in use; its limits are read from the wrong login (below) |
| Harness | the harness files | `Providers`: `kinds[]` | a cell of a band; a band under "Not in use" | one list holds two things: providers in use, and harnesses not in use |
| Model | `models.json` in the yard's home, a copy of what the tools list | `Providers`: `lists` | under the pointer on the harness's name; in the menus that choose one | fine where a model is chosen, hidden where one is looked for |
| Group, crew member | the store | `Groups`, `Providers`, `PutGroupSettings`, `PutCrewSettings` | Agent groups | a group's band does not say what it runs on |
| Route | the store | `Routes` | Routing | nothing. It is left as it is |

`docs/glossary.md` defines group, route and crew. It defines none of provider, account, harness and model.

### The login is worked out in several places, and they disagree

A session signs in with what its env file carries, else with the key file of the user whose login it runs on, else with the harness's own login on the machine. These pieces of code work that out:

| Code | Used for | Reads the key file |
|---|---|---|
| `harnessKey` and what calls it, `internal/runner/herdr/herdr_crew.go` | starting a session | yes |
| `want`, `internal/agents/modellists.go` | which list of models is whose | yes |
| `crewLogin`, `internal/limits/crew.go` | what a crew member runs on, for `PutCrewSettings` | yes |
| `groupEnv`, `internal/dispatch/harness_limits.go` | whose limits a route is judged by | **no** |
| `groupEnv`, `internal/limits/yard.go`, and its twin in `internal/cli/grouplogin.go` | whose limits `yardr limits --group` prints | **no** |

Five faults follow from this and from facts that are kept by harness where they belong to a login:

1. **A key is judged by somebody else's limits.** A group whose sessions run on the operator's API key has its routes held by the windows of the subscription the machine is signed in to, or by nothing where it is signed in to none and the read fails. A key in the group's own env file does not help: the limits command is given it, but aiquokka, the command yardr ships a source for, has no use for a Claude key and reads the machine's login. Crew members are always read under the machine's login (`harnessError` in `internal/dispatch/harness.go` passes no environment).
2. **The Login pick in a group's Edit panel moves no login by itself.** It writes `login_for`, which is documented as the user whose login the env file carries (`internal/store/configkeys.go`). Picking `ada` for a group with no env file only has effect if there is a key file of ada's. Without one the group goes on using the machine's login, now under ada's name. `yardr doctor` notes this; the window does not.
3. **A lost sign-in belongs to a harness.** `SignedOutKinds` (`internal/store/signedout.go`) compares events by kind alone. When ada's login ends, the operator's row turns red too, and a login of the operator's clears ada's.
4. **The yard forgets a sign-in made on the first run.** The first run signs in to several agents with `yardr harness login --json`, before the yard exists. That command records nothing in a yard. The yardmaster's harness then counts as signed in because it runs. Every other one reads `signed_in: ""`, and Config offers to sign in to it again.
5. **A key that opencode or pi takes from an env file counts as the machine's login.** `LoginEntries` (`internal/agents/harness.go`) keeps the variables a harness file names: `login_env`, and the `home_env` of `model` and `session`. opencode's file names neither, and pi's only its folder, since both take the key of any provider from any variable. So a group of opencode with its own key is judged by the limits of the machine's login. The lists of models get this right: for a harness whose file says `models.env: true`, `want` counts the whole env file.

`login` in `ProviderStatus` is therefore not the name of an account. It says under which environment the limits command ran. `ambient` is "no variable was set", which is the machine's login of every harness at once. A row there is told by source, provider and login, and two sources may answer for the same provider and login.

### What the switch does

`ProviderStep` with `off` or `on` takes a harness kind and pauses or resumes every group of that kind (`providerGroups`, `internal/store/runask_provider.go`). It takes no account and no provider. It is refused while any crew member runs the kind. On a new yard the yardmaster runs the only harness there is, so the only switch on the page is always refused.

The other steps are by harness too. `sign_in` leads one sign-in of a harness at a time, and it can renew two things only: the machine's login, and the operator's key file. `remove` deletes that key file and runs the harness's logout, both in one step, while no crew member runs the harness and all its groups are paused. Neither reaches a login that an env file names, or another user's key.

### What footplate does with it

`stands_in` and `blocks` (`src/window/providers.rs`) make a band for each provider word that groups and crew burn. A use with no word stands under the harness's maker, and a harness with no maker (opencode, pi) under its own name, as if it were a provider. `Ledger::plan` shows the first plan of a band, whichever login it is of. `login_words` can say only "this machine's login" and "a group's own login". Where no window can be drawn there are three wordings, `usage not read`, `no limits known` and `no source of this yard reads <harness>'s limits`. "Ask its limits again" in a band's menu reads `ProviderStatus` once more, which the window does by itself at every `limits_read` event. It asks no provider.

The first run's agents screen (`agents` and `agent_row`, `src/window/firstrun.rs`) has two headings, "On this computer" and "Not on this computer". A row is a harness, by the name people know it by, with one line under it, three lamps (installed, signed in, in use) and one button. The lamps are the ones Providers draws (`step_lamps`).

## 3. The proposal

### The model

```text
 Provider ──< Account >── Harness ──< Model
 who is paid   a sign-in   a program    what it lists
                  │                     for that account
                  │ runs on
        Agent group, Crew member  (each has one harness, one account, one model)
                  │
                Route             (which group takes which work)
```

| Piece | What it is | What it owns | Who keeps it |
|---|---|---|---|
| **Provider** | who is paid: Anthropic, OpenAI, Google | nothing but its name. It is what accounts are listed under | the `provider` setting, the limits source, the harness file |
| **Account** | one sign-in of one harness at a provider, by subscription or by key | the plan, the windows, whether the sign-in still holds, and who runs on it | the harness or the key file. The yard works the account out |
| **Harness** | a program that runs agents | being installed, its ways to sign in, the models it lists, the efforts and permissions it takes | the yard's machine and the harness file |
| **Model** | an entry in a harness's list for one account | its label and its efforts | the tool. `models.json` is a copy |
| **Agent group**, **crew member** | what does the work | its choice of harness, account, model and effort | the store |
| **Route** | which group takes which work | its filters and its order | the store |

A key has no row in this table on purpose. It answers "how does this account sign in", as a subscription does. What differs for a person is the bill: a subscription has windows that fill up and open again, and a key is billed by use.

### The words

[yardr-5t02](2026-12-26-yardr-5t02-one-catalogue.md) decided three words: maker, author and subscription.

| Word of yardr-5t02 | Here |
|---|---|
| **maker**, who makes the harness | **Kept**, and carried through to the fields that still say `provider` for it |
| **author**, who makes the model | **Kept.** Still no field and no place in a window |
| **subscription**, whose allowance is burned | **Overturned: it becomes provider and account** |
| the order harness, model, effort, with the subscription beside the model | **Kept.** What stands beside the model is now called its provider |

"Subscription" goes for two reasons. It names one word for two facts: two sign-ins at Anthropic have the same value today (`claude`) and different allowances. And it is wrong for a key, which is no subscription. The stored setting has been called `provider` all along, so the new word brings documents and settings together and changes nothing that is stored. "Subscription" stays as an ordinary word for one of the two ways to pay.

The fields that change their name:

| Today | After |
|---|---|
| `provider` in a harness file, in `yardr doctor --json` and in `Providers.kinds[]` | `maker` |
| `subscription` in a row of a list of models | `provider` |

### Which provider an account is at

The yard decides this in one place, by the first line that gives an answer:

1. the `provider` setting of the group or crew member
2. the entry for its harness in a limits source's `kinds` table
3. the provider its model's row names. In opencode and pi this is the front of the model's id
4. the maker of the harness, which for the eight harnesses that have one is also who signs you in

If none answers, the provider is not known, and the row says so. This keeps the order of yardr-5t02 and adds the last line, which footplate applies by itself today. Limits are still read by lines 1 and 2 alone, as [limits by provider](2026-10-12-yardr-t5ts-limits-by-provider.md) decided, since only a limits source knows its own names.

### An account is worked out and not stored

**Decision: an account gets no record in the store.** The yard works accounts out from the settings and files whenever `Providers` is called.

- **A record could be wrong and nobody would know.** The harness owns the login. A person who signs in to another account in a terminal tells the yard nothing. A record would go on naming the old one, and it would be the thing a person trusts.
- **What it would hold is already held.** Who runs on what is in `env_file`, `login_for` and the key files. Plan and windows are in the `limits_read` events. The address is in the login's own folder.
- **It costs a migration** and a rule for when a record and a file disagree.

The price is that an account has no name a person gave it. It is named by the first of these that is there:

| What the yard can read | The row says |
|---|---|
| the address of the login (Claude Code alone writes one yardr reads) | `jo@example.com` |
| a key in a key file | `your key`, `ada's key` |
| the login of the machine | `your sign-in` |
| a login folder or a key in an env file, no address | `own sign-in of nightshift`, `own key of nightshift` |
| an env file of opencode or pi, where the yard cannot tell which entry is the key | `env file of nightshift` |
| an `env_command`, which the yard does not run to find out, or an env file it cannot read | `not known`, and why |

Question 3 in section 5 asks whether a person may also add and name a second account from the window. The rest of the design does not depend on the answer.

### What the yard serves

**What makes two sign-ins one account.** An account is told by three things: its provider, its harness and its login.

- **The harness** is one of them because each harness keeps its own login. Claude Code and opencode may both be on the machine's login and still be signed in as two people, and the yard cannot see whether they are. Where both do burn one allowance, that is two rows with the same windows. Two rows that turn out to be one mislead less than one row that hides two, and each switch pauses what its row names.
- **The login** is `ambient` for the machine's, else a digest of the entries that carry the login, as limits have it today. What counts as such an entry changes for opencode and pi: where a harness file says `models.env: true`, it is every entry of the env file. That is the rule the lists of models follow, and the one `LoginEntries` has for a harness with no file, for the same reason: the yard cannot tell which entry it is. A key file's entry is digested as an env file's is, so the same key in both is one account.
- **A login the yard cannot tell** (an `env_command`, an env file that does not read) is `unknown:` and the name of who runs on it. It is joined with no other.

The price of the rule for opencode and pi is that a file holding only a build cap makes a row, and a limits read, of its own. The row's name, `env file of nightshift`, claims no more than the yard knows.

The change is made in `LoginEntries`, which limits, lost sign-ins and accounts all use. So `login` means one thing in all of them.

**How an account finds its limits.** Its row names the sources that answer for it. Its rows in `ProviderStatus.limits` are those with one of its `sources`, its `provider` and its `login`. That is the key the yard keeps them by, so each source gives one row at most.

- There is more than one source only where groups on the account reach the provider by different ways: one by its `provider` setting, another by the `kinds` table of another source. The window then draws the windows of each, with the source's name before them, and picks none. Each route goes on being judged by its own group's source.
- There is no source for a key of Claude Code or Codex, which is not asked about (see the third hard case), and the row says `billed by use`. There is none either for opencode without a `provider` setting, and the row says `limits not known`.
- Two accounts may lead to the same row, as Claude Code and opencode do above.

`Providers` gets one new list, `accounts`. Here the yard has Claude Code on two sign-ins and opencode on a key in an env file:

```json
{
  "accounts": [
    {
      "provider": "claude", "label": "Anthropic", "kind": "claude", "login": "ambient",
      "way": "program", "by": "login", "user": "jo", "address": "jo@example.com",
      "signed_in": "yes", "sources": ["aiquokka"],
      "groups": ["builders", "reviewers"], "crew": ["yardmaster"]
    },
    {
      "provider": "claude", "label": "Anthropic", "kind": "claude", "login": "env:5f0c…",
      "way": "env_file", "by": "key", "user": "jo", "address": "",
      "signed_in": "yes", "sources": [],
      "groups": ["nightshift"], "crew": []
    },
    {
      "provider": "zai", "label": "zai", "kind": "opencode", "login": "env:91d2…",
      "way": "env_file", "by": "", "user": "jo", "address": "",
      "signed_in": "", "sources": [],
      "groups": ["drafts"], "crew": []
    }
  ]
}
```

- `way` has the four words that `PutCrewSettings` uses for the same fact (`env_file`, `env_command`, `key`, `program`), and is empty for an env file that does not read.
- `by` is `login` or `key`, the words of today's `signed_in`, or empty where the yard cannot tell, as for opencode and pi.
- `label` is the maker's name for a word of a limits source, as in `providers[]` today; else the maker whose name is the word, whatever its capitals; else the word itself. Rows with one `label` stand under one heading, so opencode on `anthropic` stands with Claude Code.
- `signed_in` is `yes`, `lost` with a `lost_at` beside it, or empty where the yard cannot tell.
- A sign-in that nobody runs on is listed too, with empty `groups` and `crew`, if the yard knows it holds. So an account shows from the moment it is made.
- A crew member stands in each account that one of its sessions runs on. Its conversation with ada may run on ada's.
- It holds no key and no path, as `lists` does not. `Providers` is the operator's alone to read, and the operator is given the same addresses by `PutCrewSettings` today.
- With `skip_models` it runs no tool. It reads settings and small files, so a client may ask again whenever a group is set.

`limits.Accounts` makes the list, beside `CrewReader`. The pieces of code in section 2 that work out a login ask one function there, except the runner, which starts the session and keeps its own.

`ProviderStep`'s `off` and `on` take `groups` in place of `kind`: the names the client showed on the row. The yard pauses exactly those and answers each as today. `install`, `sign_in` and `remove` keep `kind`: they are acts on a harness, and on the one login of it that the yard can lead. The client sends what its person saw, so a group that was added a moment ago is not paused unseen. The card that crew propose, `provider off <kind>`, stays by harness.

### Three hard cases

**Two accounts at one provider.** Jo has a private Claude subscription and one from work. The machine is signed in to the private one. The group `nightshift` has an env file that sets `CLAUDE_CONFIG_DIR` to a second folder. Today there is one band called Anthropic, with the plan of whichever answered first, and four windows labelled "this machine's login" and "a group's own login". Its switch pauses both. In the model these are two accounts at one provider: two rows, each with its address, plan, windows and groups. Both rows have the source `aiquokka` and the provider `claude`, and the login tells their windows apart. Turning off the work account pauses `nightshift` alone. If its sign-in ends, its row turns red and the other one stays green.

**A harness that serves several providers' models.** There are two kinds of these, and the question that separates them is who is paid.

- Antigravity runs Gemini, Claude and GPT models, and Google is paid for all of them. It has one account, at Google. A window called "Claude and GPT models" belongs there: it is Google's allowance for those models. Only the maker of the model differs, which is the author, and that shows in the model's name.
- opencode pays whoever the model's id begins with. Jo runs `builders` on `zai/glm-5.3-flash` and `reviewers` on `deepseek/deepseek-v4-pro`. In the model these are two accounts at two providers, both reached by opencode, and both on `ambient`: the provider tells them apart. If a third group, `drafts`, runs `zai/glm-5.3-flash` too, with a Z.ai key of its own in an env file, it has a third account, at the same provider as `builders` and with another login. Today its limits would be read as the machine's. opencode is no provider and has no row on that page. If a group sets no model, the yard cannot know who is paid. Its row stands under "Provider not known", and its words say what settles it: `choose a model, or set provider`.

**A key in place of a subscription.** Ada's group runs Claude Code on an API key. Today it looks like a subscription, and its routes are held by the machine's. In the model it is an account at Anthropic, `ada's key`, `billed by use`, with no windows. The yard does not ask a limits source about a key of Claude Code or Codex, the two harnesses whose files name one. It treats the account as one whose provider knows of no such limit. By the rule that stands ([groups.md](../groups.md#a-route-with-further-groups-and-quota-conditions)), a condition such as `Weekly<80` then holds. That is right for a key, and it also means that nothing in the yard limits what a key spends. The words `billed by use` are there to say so.

### The pages

Config's list becomes Providers, **Harnesses**, Agent groups, Routing, and then what follows today. Whether Harnesses is a page of its own is question 1. The text below assumes that it is and says at the end what changes otherwise.

| Page | A row is | The switch | Other acts on the row |
|---|---|---|---|
| Providers | an account, under its provider | pauses and resumes the groups that run on this account | Show its groups, as today. Sign in again, where the yard can lead this sign-in |
| Harnesses | a harness | none: nothing is spent here | Install, Sign in, Remove sign-in, its list of models |
| Agent groups | a group, then a crew member | pauses and resumes the group, as today | Edit, Copy command |
| Routing | a route | none | as today |

**Providers.** A provider with one account keeps the band it has now, with the account's name under the provider's. A second account is a second line in the same band.

```text
Providers                                                              ● 3  ● 1  ○ 1

Anthropic
  ● jo@example.com       5h     46%  ▓▓▓▓│░░   Claude Code   4 groups · 1 crew   ⋯  [on]
                         weekly 38%  ▓▓░│░░░
  ● jo@studio.example    5h     12%  ▓░░░│░░   Claude Code   1 group             ⋯  [on]
                         weekly 61%  ▓▓▓│▓░░
  ○ ada's key            billed by use         Claude Code   1 group             ⋯  [off]

zai
  ● your sign-in         limits not known      opencode      1 group             ⋯  [on]
  ● env file of drafts   limits not known      opencode      1 group             ⋯  [on]

OpenAI
  ● your sign-in         sign-in lost 2h ago   Codex         2 groups            ⋯  [on]
    (red)                [Sign in again]
```

- The plan stands after the account's name in grey, and is cut last. An account is told from another by its name and never by its plan.
- "Not in use" and the line of harnesses the yard cannot bring in leave this page. An account that nothing runs on is an ordinary row with a hollow lamp that says `nothing runs on it yet`.
- A yard with no account says: `No account yet. Sign in to an agent under Harnesses.` It is a sentence and not a button.
- **Sign in again** stands on a row whose sign-in the yard can lead: the machine's login of a harness that has a way to sign in, or the operator's own key file. For these, the step by harness that exists today acts on this row's sign-in and no other. There is at most one of each for a harness, so nothing needs an account's name. Where groups with different `provider` settings put two rows on one such login, both offer the step, and the yard answers both with the one ask that stands.
- **A row on an env file, or on another user's key, has no sign-in act.** Where its sign-in was lost it says whose it is and what to do: `sign-in lost 2h ago. Set by the env file of nightshift: sign in again on the yard's machine`. That is all the window can do today, and it stays so if question 3 is answered "not now". The switch works on such a row as on any other.
- **Remove sign-in** is not on this page. The step deletes the operator's key file and signs the harness out of the machine's login, which can be two rows here, so it belongs to the harness.
- **"Ask its limits again" goes.** It asks nobody. The daemon reads the limits, and the window follows by itself. When they were read stands under the pointer, on the windows.
- Every row that a group runs on has a switch. A band with several harnesses has none today, because its row means several things.

A person needs three states told apart where there are no windows, and not the three of today:

| The row says | When | Why it is told apart |
|---|---|---|
| `billed by use` | the account is a key | it costs money as it runs, and nothing here will stop it |
| `usage not read` | a source was asked and failed | something is broken, often a sign-in. The reason is under the pointer |
| `limits not known` | the provider answered with no windows, or no source reads this provider | nothing is broken and there is nothing to do. Which of the two it is stands under the pointer |

**Harnesses.** This is the first run's agents screen, kept in Config, with the same row, lamps and two headings. "This computer" becomes "the yard's machine", since a yard can be somewhere else.

```text
Harnesses                                                              ● 3  ○ 2

On the yard's machine
  Claude Code   Anthropic              ● installed  ● signed in  ● in use    3 models
  Codex         OpenAI · ChatGPT       ● installed  ● signed in  ○ in use    9 models
  opencode      many providers         ● installed    signs in in a terminal 11 models

Not on the yard's machine
  Antigravity   Google · Gemini        ○ installed  ○ signed in  ○ in use   [Install]
  Copilot       GitHub                 ○ installed  ○ signed in  ○ in use   [Install]

Not brought in by this yard: Grok, Kimi, Kiro, Muse Code, pi.
```

- **Remove sign-in** stands in the menu of a harness that is signed in, red and confirmed as today. Before it does anything it says what it takes away: `This deletes your key and signs Claude Code out on the yard's machine. Accounts set by an env file stay.` It is refused, as today, while a crew member runs the harness or one of its groups is on. The refusal says `pause its groups first` in place of `turn it off first`, since a harness has no switch any more.
- `9 models` opens the list in place: label, id and efforts, when it was read, and one part for each account where the lists differ. This is where a person looks at models. They choose one in a group's Edit panel or a crew member's menu, as today.
- A harness with no led sign-in says what to do in the first run's words, `start opencode in a terminal, and sign in on its own screen`.
- The name people know a harness by (`known_as`: ChatGPT, Gemini) stands beside its maker, so that somebody who picked "ChatGPT" on the first run finds it again. `Providers` gets the field `known_as` for this.

**Agent groups.** Each band gets a field **Account** between Harness and Model: `Anthropic · jo@example.com`. A crew member's band gets the same. In Edit, the Login pick goes, because it does not move a login (section 2), and the account stands there to read, with the words `set by its env file` or `the yard's own`. `login_for` stays a setting for the terminal. If question 3 is answered yes, the field becomes a pick that works.

**Routing** does not change.

If question 1 is answered with a section in place of a page, everything drawn under Harnesses stands below the accounts on Providers, under a heading "Harnesses", and nothing else changes. If it is answered "as today", "Not in use" stays on Providers, and Remove sign-in stays in the menu of the row that is on the machine's login or the operator's key.

### The first run

The screens stay as they are. The first run already has the model: a row is a harness, a sign-in is an act on it, and signing in to a second one is allowed. Two things change under it.

- The yard learns what was signed in to. `yardr init` takes `--signed-in <kind>`, which may be given more than once, and records for each the same event as a sign-in the yard led. footplate passes the kinds whose sign-in it saw end well. It leaves out one where the person only said so.
- footplate reads the maker from `maker` in doctor's answer.

After "Go on", Config then shows what the person just did: an account for each sign-in, one of them with the yardmaster on it.

### What becomes of the earlier picks

| Pick | Here |
|---|---|
| yardr-design-8c80: Agents holds Providers, Agent groups and Routing, in the yard's own words | **Kept**, with Harnesses added |
| yardr-design-8c80: no Harnesses page, install stays on the provider's row | **Overturned if question 1 is answered as proposed.** The row it stayed on was a harness drawn as a provider, which is what makes the page hard to read |
| yardr-design-8c80, the drawing: an agent is a provider, a model and a harness | **Kept and completed.** A group's band now shows all three. The provider comes with its account |
| yardr-design-8c80: every piece is a band over the full width, no grid | **Kept** |
| yardr-design-585f, the held frame: lamp, name, windows inline, harness, count, menu, switch | **Kept.** Its unit changes from a provider to an account; a provider with one account looks the same |
| yardr-design-r15v: the ledger, windows in the row, paused groups as a quiet state | **Kept** |
| yardr-design-2b0w: Providers is config and not a welcome; every harness has its row and its next step | **Kept**, both. The rows move to Harnesses. Neither page makes a group |
| yardr-design-496z: one agent signed in is enough to go on; what is on the computer comes first | **Kept**, and used in Config too |

### What it costs

`sh .yardr/test sizes` at d8e10b500 gives `internal/store` 1 line of room, `internal/rpc` 2 and `internal/dispatch` 545. `internal/limits` and `internal/agents` have no package ceiling. So the new code goes to `internal/limits`. `providerBurned`, `providerNames` and `providerSignedIns` move there out of `internal/rpc`, which makes the room for the new field. The store needs a raise of about 30 lines, for beads 3 and 6 below. That number is an estimate.

Added in all: one list and one field in `Providers`, one argument of `ProviderStep`, one flag of `yardr init`, and a field `login` in two events and in `ProviderStatus.signed_out`. Nothing new is stored, and there is no migration. If question 3 is answered yes, beads 9a and 9b add one setting and one more argument.

## 4. Left out

- **A stored account**, for the reasons in section 3.
- **A provider step when choosing what an agent runs on.** yardr-5t02 decided the order, and nothing here speaks against it.
- **Limits by the front of a model's id.** A limits source has its own names, and `zai` in opencode need not be `zai` there. The provider that is shown may come from the model; the allowance that is counted still needs the setting or the source.
- **Reading more addresses.** Codex and the others write none that yardr reads. Each would be a small bead of its own if somebody misses it.
- **A login in an env file of a harness whose file names no variable for it.** Muse Code is one. The yard cannot tell such an account from the machine's and shows it as that. The remedy is a line in the harness file.
- **A spending limit for keys.** No provider's figure for it reaches the yard.
- **A better word for a plan.** The plan is printed as the limits command gives it. yardr holds no table of plans and should not start one. Bead 11 asks the command for a readable one.
- **Asking a provider for its limits at once.** A provider may bound how often it is asked, and may renew a login as it answers, so the daemon keeps each answer for a minute or more. A button would have to say no most of the time.
- **Telling opencode's keys apart by their variables.** No harness file says which variables hold them, and a list kept by hand would fall behind opencode's own. Taking the whole env file is coarser and cannot go stale.
- **Uninstalling a harness, and making a group from any of these pages.**

## 5. Open questions

1. **Do harnesses get a page of their own in Config?** This overturns a pick of 2 Dec 2026.
   - *Yes, a page "Harnesses" beside Providers.* Each page has one kind of row, and somebody who has used the first run knows this one. It is one more entry in the list. I would take this.
   - *No, a section under the accounts on Providers.* No new entry, and the earlier pick stands. The page gets long: a yard with several accounts has them and ten harnesses in one scroll.
   - *No, as today.* Harnesses not in use stay bands among the providers. It costs nothing, and the mix that led to this design stays.

2. **What does an account's switch do while a crew member runs on it?**
   - *It pauses the groups, and the crew goes on.* The row then says `off · yardmaster still runs on it`. The switch works on a new yard, where the yardmaster runs on the only account. "Off" does not then mean that nothing is spent. I would take this.
   - *It is refused, as today.* Off always means off. On a yard with one account, the switch never works.

3. **May a person add a second account at the same provider from the window, and pick it for a group?**
   - *Yes, as the last step, with named account files.* The key file gets a second use: `<yard home>/harness/<kind>/<name>.env` may name a login folder as well as a key, and a group or crew member says `account=<name>`. Unset, it is the user's own file, as today. "Add an account" on a provider's band asks for a name and leads the sign-in into a new folder. It works for Claude Code and Codex, which have both a folder variable and a led sign-in. The row of a named account then has Sign in again and Remove sign-in of its own. It is one new setting, one new argument of `ProviderStep`, and beads 9a, 9b and 10. What a person has set up in the harness's own folder does not come along. I would take this, after the rest has shipped.
   - *Not now.* A second account is seen and switched in the window. It is set up, signed in to again and removed on the yard's machine, with an env file, as today, and its row says so. It costs nothing. Somebody who does not use a terminal cannot have one.

## 6. The beads it would become

None is filed. Small is a change in one place with its tests; medium goes through several packages or draws a page. **Breaks** marks what an older client or a habit would notice.

| # | Depot | Size | Waits for | Ships alone |
|---|---|---|---|---|
| 1 | yardr | small | nothing | yes |
| 2 | yardr, then footplate | small, small | nothing | yes |
| 3 | yardr | small | 1 | yes |
| 4 | yardr, then footplate | small, small | nothing | yes, both in one release |
| 5 | yardr | medium | 1, 3 and the yardr half of 4 | yes, nobody reads it yet |
| 6 | yardr, then footplate | small, small | question 2; also 5, if it is answered "refused" | yes, both in one release |
| 7 | yardr-design | medium | questions 1 and 2 | it is a drawing |
| 8a | footplate | small | 4, 5, 7 | yes |
| 8b | footplate | medium | 4, 5, 7 | in one release with 8c |
| 8c | footplate | medium | 5, 6, 7, 8b | in one release with 8b |
| 9a | yardr | small | 5, question 3 | yes |
| 9b | yardr | medium | 6, 9a | yes |
| 10 | footplate | small | 8a, 8c, 9b | yes |
| 11 | aiquokka | small | nothing | yes |
| 12 | yardr | small | a footplate release with 8a to 8c | yes |

A bead waits where it reads or renames what another one adds. 4 comes before 5 because both change the answer of `Providers`: the renamed fields are there when `accounts` is written, and the pages are built on the new names alone. "4" for a footplate bead means both halves. 3 and 6 both raise the ceiling of `internal/store`, each in a file of its own, so neither waits for the other.

**1. Read a login in one place, and leave a key out of the subscription's limits.**
Goal: faults 1 and 5 of section 2. `LoginEntries` keeps every entry for a harness whose file says `models.env: true`. One function in `internal/limits`, grown from `crewLogin`, gives the login of a kind, user and env file, with its entries. Both `groupEnv` functions, the one in `internal/cli/grouplogin.go`, `want` and the crew's reads of limits use it. The runner keeps its own. A key of a harness with a `login_env` is not asked about and counts as an answer with no windows. Where: `internal/limits/crew.go` and `yard.go`, `internal/dispatch/harness_limits.go`, `harness.go` and `limits_refresh.go` (`carriedLogins` too, which must then name the crew's logins), `internal/agents/harness.go`, `docs/integrations.md`, `docs/groups.md`. **Breaks:** a group on a key is no longer held by the machine's windows, and one of opencode or pi with an env file is read under that file. Done when tests show a group on the operator's key file, one on a key in its env file and a crew member on a key, none of them held by a machine login that is used up; a group with a login folder still read under it; two groups of opencode with different keys in their env files read under two logins; and one of Claude Code with build caps alone still on the machine's.
Leaves out: the runner, and any new field.

**2. Tell a new yard which agents the first run signed in to.**
Goal: fault 4. yardr: `yardr init --signed-in <kind>` logs `login_led` with the step `logged_in`; an unknown kind is refused before anything is written. footplate: pass the kinds whose sign-in ended well. Where: `internal/cli/init.go`, `docs/doctor.md`; footplate `src/setup.rs` (`init`), `src/window/firstrun.rs` (`create`). Done when `Providers` on a yard made with two such kinds answers `login` for both, and a window test shows the flag for a sign-in that was seen and none for one that was only claimed.
Leaves out: asking a harness whether it is signed in.

**3. Keep a lost sign-in by login.**
Goal: fault 3. `session_harness_error` and `login_led` carry `login`, the word that limits have; an event without it counts as the machine's. `SignedOutKinds` and the daemon's `signedOutKinds` compare kind and login. Where: `internal/store/signedout.go`, `internal/dispatch/signedout.go`, `harness.go` and `harnesslogin.go`, `docs/api.md` (`signed_out[].login`). Needs a raise in `internal/store`. Done when a test loses one of two logins of a harness and sees only that one lost, and a login of the other clears nothing.

**4. Say maker, provider and account everywhere.**
Goal: the words of section 3. yardr: the two renames of fields; rows for provider, account, harness and model in `docs/glossary.md`; "subscription" in `docs/groups.md`, `docs/crew.md`, `docs/integrations.md` and in messages, wherever it means the provider or the account. footplate: read the new names. Where: `harnesses/*.yaml`, `internal/store/harness.go`, `internal/agents/words.go`, `internal/cli/doctor.go`, `internal/rpc/providers.go`; footplate `src/setup.rs`, `src/api.rs`. **Breaks:** an older footplate shows a harness without its maker and a model without its provider. `docs/contracts/harness.md` changes with it, and the number of the file format rises to 2, since a key of it is renamed. Done when no field or message calls the maker a provider, and both depots' tests pass.
Leaves out: the stored setting `provider`, which already has the right name.

**5. Say the yard's accounts in `Providers`.**
Goal: `accounts` and `known_as`, as section 3 has them: what makes two sign-ins one account, the sources of each, and the rule for the provider and its label. Where: a new file in `internal/limits`; `providersBoard` in `internal/rpc/server.go`, from which `providerBurned`, `providerNames` and `providerSignedIns` move; the test yard of `runAPI` in `internal/rpc/api_test.go`; `docs/api.md`, which says how a row finds its limits. Done when tests show

- each of the three hard cases;
- two harnesses on `ambient` at one provider, as two accounts that lead to the same row of limits;
- two groups of opencode at one provider with different env files, as two accounts, and two with the same entries, as one;
- one account that two sources answer for, with both named, and each finding exactly one row of `ProviderStatus.limits`;
- two groups with an `env_command`, not joined;
- each line of the table that names an account, and each line of the rule for the provider;
- a sign-in nobody runs on, an env file that cannot be read, and a crew member with a conversation on another login;
- that `skip_models` runs no tool, and that no key and no path is in the answer.

Leaves out: any change to `ProviderStatus`, and removing what this replaces (bead 12).

**6. Turn off the groups a client names.**
Goal: `ProviderStep` takes `groups` for `off` and `on`, in place of `kind`; and the answer to question 2. The other steps keep `kind`. yardr: `providerGroups` in `internal/store/runask_provider.go`, `internal/rpc/providerstep.go`, `OperatorCalls` in `internal/rpc/api.go`, `docs/groups.md` ("A provider turned off and on"), `docs/api.md`. footplate: the switch of today's page sends the names of the groups it counts (`pull_provider`, `src/window/providers.rs`). Needs a raise in `internal/store`. **Breaks:** `off` and `on` with a `kind` are refused, so the switch of an older footplate does nothing but say so. If question 2 is answered "refused", the check for a crew member on the account is made in `internal/rpc` from the list of bead 5, since the store cannot work an account out. Done when naming two groups of different harnesses pauses those and no other, `on` gives each its limit back, `kind` with `off` or `on` is refused, and so is a group that starts no agents; when `remove` says `pause its groups first`; and when the switch of today's page still works.

**7. Draw Providers by account, and Harnesses.**
Goal: a visual bead in yardr-design, in the held style: Providers with one and with three accounts at a provider, the three states without windows, Harnesses, and an Agent groups band with its account. Each for a new yard and for a full one, with made-up accounts. One direction. Done when the frames are at the window's size and at its least size, and are picked.

**8. footplate: the three pages.**
- **8a. Agent groups says each group's account**, and Edit shows it in place of the Login pick. Where: `src/window/agents.rs`, `src/window/crewrun.rs` (`login_words`), one function for an account's name. **Breaks:** `login_for` is no longer set from the window.
- **8b. A Harnesses page**, with Install, Sign in and Remove sign-in by harness, as `ProviderStep` has them. The first run's row is shared and not copied: `agent_row` in `src/window/firstrun.rs` and `step_lamps`. Where: `YardEntry` in `src/window/yard.rs`, a new file for the page, `docs/window.md`.
- **8c. Providers by account.** `blocks`, `stands_in`, `usage_cell`, `band_acts`, `provider_menu_entries`; "Not in use", "Remove sign-in" and "Ask its limits again" go. Sign in again stands only on a row the yard can lead, and a lost row on an env file says what to do instead. An account's windows are found by its sources, provider and login. `Providers` is asked again with `skip_models` when a group is set.

If question 1 is answered "a section", 8b draws the section. If it is answered "as today", 8b is not built, and 8c keeps "Not in use" and Remove sign-in as section 3 says.

Done when window tests cover the hard cases, a lost sign-in on the machine's login and one on an env file, an account with two sources, a new yard with one account and a yard with none, a yard from before `accounts` drawn as today, and shots in both themes. 8b lands before 8c, so that no harness is without a place in between.

**9. An account by name, if question 3 is answered yes.** It decides who pays, so it is the operator's alone and weighty. Shape both halves again before they are built: I have read the code they touch and tried nothing.

- **9a. The setting `account`.** Goal: an account file `<yard home>/harness/<kind>/<name>.env` may name a login folder as well as a key, and a group or crew member names the file by `account=<name>`. `accounts` then has a field `name`, which is the first thing a row is called by. Where: `internal/store/configkeys.go`, the function of bead 1, `harnessKey` in `internal/runner/herdr/herdr_crew.go`. Done when a group and a crew member each start on a named account, are read under its limits, and show in `accounts` by its name. Leaves out: making the file from a window.
- **9b. Sign in to a named account, and remove it.** Goal: `ProviderStep` takes `account` with `sign_in` and `remove`. `sign_in` makes the folder and the file and leads the login into the folder. The yard goes on leading one sign-in of a harness at a time: asked for the account it is leading, it answers with the ask that stands; asked for another, it refuses and names the one under way, since handing back its ask would sign in to the wrong account. `remove` runs the harness's logout with the folder set and deletes the file. It is weighed as `remove` is today, and refused while a group on that account is on or a crew member runs on it, whatever the harness's other accounts do. Where: `internal/rpc/providersignin.go` (`signInLed`, whose mark then names the account), `internal/dispatch/harnesssignin.go` and `harnesslogin.go`, `internal/store/runask_provider.go`, `docs/api.md`, `docs/crew.md`. Needs a raise in `internal/store`. Done when tests sign in to a second account while the first stays signed in, refuse a sign-in to one while another is led, and remove one with the machine's login left as it was. Leaves out: an account that an env file names, which stays set up by hand.

**10. footplate: add an account and pick it.** "Add an account…" in the menu of a provider's band, Sign in again and Remove sign-in on the row of a named account, and Account as a pick in a group's Edit panel and a crew member's menu.

**11. aiquokka: print a plan as people read it.** Goal: `plan` holds the plan's name as its provider writes it on its own page, and the raw id only where there is no such name.

**12. Take out what `accounts` replaced.** `signed_in`, `groups[].provider` and `crew[].provider` in `Providers.kinds[]`, and `signed_out` in `ProviderStatus`. **Breaks:** a footplate from before bead 8 shows no lost sign-in and falls back to bands by maker.

### Open beads this touches

- **yardr-adn8**, which shrinks the suggested models in the harness files, goes ahead as it is shaped. The Harnesses page shows a suggested model only where a tool gives no list, which is all that bead leaves. It and bead 4 change different keys of the same files, so the second to land rebases.
- **footplate-1sc3**, the polish of the Providers view by hand, waits for 8a, 8b and 8c. Polish before that would go into rows that are about to change. Its body names yardr-design-8c80 as what it waits for, which has been built since; the yardmaster should put these three in its place.
