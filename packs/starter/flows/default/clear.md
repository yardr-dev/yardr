summary: A bead waits here for a person's yes before it lands.

A bead here waits for your yes before it lands: landing it is now your call.
No agent works this stage. Read the bead and its notes, which say what was
built and which checks were run; the diff is on branch `yard/<bead>` when you
want to look at it yourself.

Answer with `yardr review`, which offers the three outcomes, or move the
bead by hand (`yardr bead done <id> --outcome <outcome>`, with a note):

- `done`: land it. The bead goes to `approved`, where it is landed on the
  base. The depot's test command runs first on what lands; a depot with none
  lands it untested.
- `changes`: it needs the builder. Your note says what is wrong, concretely,
  and the bead goes back to `new`. Where the flow limits the rounds back to
  `new` (`yardr flow show` writes a limit as `max 3 then decide`), a further
  round past the limit goes to `decide` instead, for a longer look.
- `question`: landing it needs more than a yes or a note. Where it has
  answers to pick from, ask it first
  (`yardr bead ask <id> - --move <stage> ...`): the ask has the question and
  the options (one `--move` each), and the bead parks in `decide` for a
  longer look. A question with no options to pick from, one that wants their
  words, stays the note alone.

## Ask
kind: choice
question: Should this bead land?
context:
- Landing it is now your call. No agent works on it while it waits here.
- What was built and which checks were run is in the bead's notes.
- The diff is on the branch named above when you want to look at it yourself.
options:
done: The bead goes to approved, where it is landed on the base. The depot's test command runs first on what lands; a depot with none lands it untested.
changes: The bead goes back to new with your words as the note; past the flow's limit on rounds back, it goes to decide instead.
question: The bead parks in decide for a longer look, with your words as the question.
