// A run on the yardmaster's own reason (design yardr-6g18 3.2): at the step
// standing it runs a short list of routine commands with --why in place of the
// operator's cited mail. The list is the writes that ask standingIn; every other
// command refuses a reason (delegatedFor). What a run may do is read from the
// yard in its write and never from the reason: it chooses among what the yard
// has, brings no new kind, login or permission, and touches no review.
package store

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"runtime"
	"slices"
	"strconv"
	"strings"

	bolt "go.etcd.io/bbolt"
)

// MaxWhy is how long a reason may be, in bytes.
const MaxWhy = 300

// CheckWhy holds a reason to one line of plain text, not blank, as
// CheckPageTitle holds a title: the operator reads it in a list and a mail.
func CheckWhy(why string) error {
	switch {
	case strings.TrimSpace(why) == "":
		return errors.New("a reason (--why) says in one line why the command runs, and this one is blank")
	case len(why) > MaxWhy:
		return fmt.Errorf("a reason (--why) is at most %d bytes, not %d", MaxWhy, len(why))
	case !plainLine(why):
		return fmt.Errorf("a reason (--why) is one line of plain text, with no line break or control character: %q", why)
	}
	return nil
}

// Reason is what a record made on no mail says of why.
func (d Delegation) Reason() string { return or(d.Why, "no reason given") }

// notOnReason is where a command goes that no reason opens.
const notOnReason = "cite the operator's mail for it (--for, --mail) where a mail opens it, or propose it on a card"

type reasonKey struct{}

// holdReason marks ctx, where its call has a reason, as of a write that holds
// the run to its list and records it: without the mark delegable opens nothing,
// so another door to the same deeds (PutGroupSettings) stays shut. With flows the
// mark carries each depot's, since git runs in no write.
func (s *Store) holdReason(ctx context.Context, flows bool) context.Context {
	if d, _ := DelegationOf(ctx); d.Why == "" {
		return ctx
	}
	read := map[string]*RepoFlows{}
	depots, _ := s.Depots(ctx) // one that is not read here is refused by name (noReviewer)
	for i := 0; flows && i < len(depots); i++ {
		read[depots[i].Name], _ = s.RepoFlows(ctx, depots[i].Name)
	}
	return context.WithValue(ctx, reasonKey{}, read)
}

func onReason(ctx context.Context) bool { return ctx.Value(reasonKey{}) != nil }

// standingIn is the delegated run ctx carries, on a cited mail (delegatedIn) or
// on a reason, which takes the switch at standing.
func standingIn(ctx context.Context, tx *bolt.Tx, actor string) (*DelegatedCall, error) {
	if d, _ := DelegationOf(ctx); d.Why == "" {
		return delegatedIn(ctx, tx, actor)
	}
	d, err := ownRun(ctx, tx, actor)
	if err == nil && d == nil {
		err = fmt.Errorf("a run on a reason (--why) takes %s at %s, and an operator to tell (the %s setting): %s", DelegationSetting, StepStanding, OperatorSetting, notOnReason)
	}
	return d, err
}

// ownRun is the run a write that no mail opened is recorded as, for the yard's
// operator: nil below standing, for anyone but the yardmaster and under a line
// apply, which has its own record. At any step it refuses a bad reason.
func ownRun(ctx context.Context, tx *bolt.Tx, actor string) (*DelegatedCall, error) {
	if underPack(ctx) {
		return nil, nil
	}
	by, err := paneAuthor(tx, callerOf(ctx), actor)
	ym, ymErr := yardmasterIn(tx)
	step, stepErr := delegationStep(tx)
	operator, operatorErr := operatorIn(tx)
	if err := errors.Join(err, ymErr, stepErr, operatorErr); err != nil {
		return nil, err
	}
	own := by == ym && tx.Bucket(bCrew).Get([]byte(ym)) != nil
	d, _ := DelegationOf(ctx)
	switch {
	case d.Why == "":
		d = DelegatedCall{} // a mail that nobody checked is not recorded as one
	case d.Mail != 0:
		err = errors.New("a run goes on the operator's mail (--mail) or on a reason (--why), not on both")
	case !own:
		err = fmt.Errorf("a run on a reason (--why) is the yardmaster's (%s) alone; this is %s", ym, or(by, "nobody"))
	case len(d.Command) > maxDelegatedCommand:
		err = fmt.Errorf("a run's command is %d bytes, over %d", len(d.Command), maxDelegatedCommand)
	default:
		err = CheckWhy(d.Why)
	}
	if d.For = operator; err != nil || !own || step < StepStanding || operator == "" {
		return nil, err
	}
	return &d, nil
}

// groupRun is the run that SetGroup's edit e is: a limit needs no step, so one
// alone is no more than recorded, and so is one set with no reason.
func (w *wtx) groupRun(ctx context.Context, e GroupEdit, actor string) (*DelegatedCall, error) {
	d, delegated := DelegationOf(ctx)
	if e.Limit != nil && (!delegated || d.Why != "" && len(e.Set)+len(e.Unset) == 0 && e.Members == nil) {
		return ownRun(ctx, w.Tx, actor)
	}
	return standingIn(ctx, w.Tx, actor)
}

// reasonGroup holds a run on a reason, which made changes of old, beside what a
// cited mail is held to (delegatedGroup): agents alone, the four settings alone,
// a model within what the yard has, and no reviewers. A limit alone is free.
func (w *wtx) reasonGroup(ctx context.Context, d *DelegatedCall, old, g Group, had bool, changes []DelegatedChange) error {
	if d.Why == "" || had && !slices.ContainsFunc(changes, func(c DelegatedChange) bool { return c.Key != "--limit" }) {
		return nil
	}
	if g.Runner != "herdr" || had && old.Runner != "herdr" {
		return fmt.Errorf("group %s: a run on a reason adds or changes a group of agents (herdr) and no other: %s", g.Name, notOnReason)
	}
	for _, c := range changes {
		if !strings.HasPrefix(c.Key, "--") && !slices.Contains([]string{"kind", "model", "effort", "args"}, c.Key) {
			return fmt.Errorf("group %s: a run on a reason sets a group's kind, model, effort, preset and limit, and not its %s: %s", g.Name, c.Key, notOnReason)
		}
	}
	return cmp.Or(w.heldModel(old, g), w.noReviewer(ctx, g.Name))
}

// heldModel refuses a model the yard cannot place. A kind with one provider sends
// any name there, on the group's login. For any other the name picks the provider,
// so another group or crew member has to run exactly that model on the same login.
func (w *wtx) heldModel(old, g Group) error {
	model := g.Config["model"]
	had, err := w.kindOf(old.Config)
	kind, kindErr := w.kindOf(g.Config)
	if err := errors.Join(err, kindErr); err != nil || model == nil || model == "" || kind == had && sameSetting(old.Config["model"], model) {
		return err
	}
	if h := w.catalogue().of(kind); h != nil && h.Provider != "" {
		return nil
	}
	runs := false
	look := func(subject, runner string, config map[string]any) error {
		other := func(key string) bool { return !sameSetting(config[key], g.Config[key]) }
		if runs || subject == "group "+g.Name || runner != "herdr" || slices.ContainsFunc([]string{"model", "env_file", "env_command", "login_for"}, other) {
			return nil
		}
		has, err := w.kindOf(config)
		runs = has == kind
		return err
	}
	err = each(w.Tx, bGroups, "", func(_ []byte, o *Group) error { return look("group "+o.Name, o.Runner, o.Config) })
	if err := errors.Join(err, each(w.Tx, bCrew, "", func(_ []byte, r *CrewMember) error { return look("", r.Runner, r.Config) })); err != nil || runs {
		return err
	}
	return fmt.Errorf("group %s: no other group or crew member runs %s with the model %v on this login, and the yard cannot tell which provider the name reaches: %s", g.Name, kind, model, notOnReason)
}

// noReviewer refuses a group that works a review (Flow.sendsBack) in any depot,
// for whichever beads, by the routes and seats as the write leaves them: a new
// group can start to serve a {depot} route.
func (w *wtx) noReviewer(ctx context.Context, group string) error {
	read, _ := ctx.Value(reasonKey{}).(map[string]*RepoFlows)
	operator, operatorErr := operatorIn(w.Tx)
	r, err := w.routing()
	if err := errors.Join(operatorErr, err); err != nil {
		return err
	}
	seats := map[string]bool{}
	for _, route := range r.routes {
		if route.Role != "" && route.Names(group) {
			seats[route.Role] = true
		}
	}
	for _, depot := range keys(w.Tx, bDepots, "") {
		stages := map[string]bool{}
		for _, route := range EffectiveRoutes(r.routes, &depot, operator, r.groups) {
			if route.Names(group) {
				stages[route.Stage] = true
			}
		}
		var flows []DepotFlow
		if read[depot] != nil {
			flows, err = w.governingFlows(read[depot])
		}
		if len(stages)+len(seats) == 0 {
			continue
		} else if read[depot] == nil || err != nil {
			return fmt.Errorf("group %s works in depot %s, whose flows cannot be read, so whether it works a review cannot be told: %s", group, depot, notOnReason)
		}
		for _, df := range flows {
			for _, stage := range df.Flow.Stages {
				if (stages[stage] || df.Flow.Roles[stage].seatedBy(seats)) && df.Flow.sendsBack(stage) {
					return fmt.Errorf("group %s works a review, stage %s of depot %s, and a run on a reason changes no more than the limit of such a group: %s", group, stage, depot, notOnReason)
				}
			}
		}
	}
	return nil
}

// seatedBy says whether one of seats may work a stage of this role: its own, a
// for entry's, or for builders any seat, since a bead's label picks one.
func (r StageRole) seatedBy(seats map[string]bool) bool {
	return seats[r.Role] || r.Role == "builders" && len(seats) > 0 ||
		slices.ContainsFunc(r.For, func(e ForEntry) bool { return seats[e.Role] })
}

// sendsBack says whether stage is a review: an outcome of it other than
// question leads to an earlier stage, at once or past its limit. A move no
// outcome names is none, since most flows have one back to their first stage.
func (f *Flow) sendsBack(stage string) bool {
	earlier := func(to string) bool { return slices.Contains(f.Stages[:slices.Index(f.Stages, stage)], to) }
	return slices.ContainsFunc(f.Outcomes[stage], func(o Outcome) bool {
		return o.Name != questionOutcome && (earlier(o.To) || earlier(o.Then))
	})
}

// reasonSetting is setSetting for SetSetting, with a run on a reason held to a
// max_sessions that caps the yard and does not pause it, and recorded.
func (w *wtx) reasonSetting(ctx context.Context, key, value string, known bool, actor string) error {
	if !onReason(ctx) {
		return w.setSetting(ctx, key, value, known, actor, nil)
	}
	d, err := standingIn(ctx, w.Tx, actor)
	if err != nil {
		return err
	}
	if n, err := strconv.Atoi(value); key != MaxSessionsSetting || err != nil || n < 1 || n > runtime.NumCPU() {
		return fmt.Errorf("a run on a reason sets %s from 1 to %d, this machine's processors, and not %s to %q: only the operator does", MaxSessionsSetting, runtime.NumCPU(), key, value)
	}
	was := w.settingValue(key)
	if err := w.setSetting(ctx, key, value, known, actor, nil); err != nil {
		return err
	}
	change := DelegatedChange{Key: key, Was: was, Had: was != "", Is: value, Has: true}
	return w.recordDelegated(d, "setting "+key, DelegatedBody{Changes: []DelegatedChange{change}, Back: "yardr settings set " + key + " " + shellQuote(was)})
}

// wroteRoute is the end of a write of a route, whose event was logged with the
// error logged: was is nil for a new route and is nil for one removed. The
// yardmaster's at standing (ownRun) is recorded, the route whole on both sides.
func (w *wtx) wroteRoute(ctx context.Context, actor string, was, is *Route, logged error) error {
	d, err := ownRun(ctx, w.Tx, actor)
	if err = errors.Join(logged, err); err != nil || d == nil {
		return err
	}
	r, back := was, "by hand, from the route as the record holds it"
	if was == nil {
		r, back = is, "yardr route rm "+is.ID
	}
	change := DelegatedChange{Key: "route", Was: valueWords(was), Had: was != nil, Is: valueWords(is), Has: is != nil}
	return w.recordDelegated(d, r.Word(), DelegatedBody{Changes: []DelegatedChange{change}, Back: back})
}

// skippersWeight is a line of the card that raises the switch to standing, where
// the yard has groups whose agents never ask: the step leaves that path open.
func (w *wtx) skippersWeight(to DelegationStep) ([]AskWeight, error) {
	r, err := w.routing()
	var on, paused []string
	for _, name := range slices.Sorted(maps.Keys(r.skips)) {
		if r.skips[name] && r.groups[name].Limit == 0 {
			paused = append(paused, name)
		} else if r.skips[name] {
			on = append(on, name)
		}
	}
	line := ""
	if len(on) > 0 {
		line = fmt.Sprintf("%s here %s agents that never ask permission: %s. ", countNoun(len(on), "group"), map[bool]string{true: "runs", false: "run"}[len(on) == 1], strings.Join(on, ", "))
	}
	if len(paused) > 0 {
		line += "Paused, with agents that never ask, and the yardmaster can start them: " + strings.Join(paused, ", ") + ". "
	}
	if err != nil || line == "" || to != StepStanding {
		return nil, err
	}
	return []AskWeight{weighs(WeightTrust, line+"A stranger who talks the yardmaster round can have them run a command. That is so today too.")}, nil
}
