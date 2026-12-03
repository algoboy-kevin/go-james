// File start.go: the plan-gated billed start verb and the shared two-step
// apply path used by start, stop and sync --apply (ARCHITECTURE A9, PRD §13
// requirement 8, docs/requirements/R8.yaml).
//
// Nothing in this file reads ~/.james, a cloud SDK, the wall clock or a random
// source. The store reader, write sink, adapter factory and change-log stamp
// are all supplied by ActionDeps. A refusal returns before the sink is called,
// so a billed action writes zero bytes without both --yes and the exact id
// printed by the plan step.

package cmd

import (
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/spf13/cobra"
	"go.yaml.in/yaml/v3"

	"github.com/algoboy-kevin/go-james/internal/adapter"
	"github.com/algoboy-kevin/go-james/internal/awscli"
	"github.com/algoboy-kevin/go-james/internal/fields"
	"github.com/algoboy-kevin/go-james/internal/gates"
	"github.com/algoboy-kevin/go-james/internal/ids"
	"github.com/algoboy-kevin/go-james/internal/model"
	"github.com/algoboy-kevin/go-james/internal/propose"
	"github.com/algoboy-kevin/go-james/internal/yamlio"
)

// actionRefusal is the shared refusal shape: the same four fields as
// adapter.Refusal, so a text refusal and the adapter's own refusal cannot
// drift apart. The refused value is never carried in the error.
type actionRefusal struct{ refusal adapter.Refusal }

func (e *actionRefusal) Error() string { return e.refusal.Error() }

func refuse(r adapter.Refusal) error { return &actionRefusal{refusal: r} }

func refuseText(code, field, message, fix string) error {
	return refuse(adapter.Refusal{Code: code, Field: field, Message: message, Fix: fix})
}

// exitCode is the A7 mapping for an apply attempt. It reuses gates.ExitCode
// rather than keeping a second 0/1/2 table: a refusal is an error finding
// (1), an infrastructure failure is "cannot run" (2), success is 0.
func exitCode(err error) int {
	if err == nil {
		return gates.ExitCode(gates.Result{})
	}
	var r *actionRefusal
	if errors.As(err, &r) {
		return gates.ExitCode(gates.Result{Findings: []model.Finding{{
			Code: r.refusal.Code, Severity: model.SeverityError,
		}}})
	}
	return gates.ExitCode(gates.Result{Err: err})
}

// cardReader is the read-only card view. It deliberately has no Write or
// Remove: a billed action cannot acquire a second, unguarded write path.
// List exists so a positional reference is resolved against the names the
// store actually holds, exactly as the read verbs resolve it, and a reference
// no card owns is refused before any Read (JMS-74).
type cardReader interface {
	Read(name string) ([]byte, error)
	List() ([]string, error)
}

// writeSink is the one write boundary of an applied plan. A successful apply
// calls it exactly once; every refusal calls it zero times.
type writeSink interface {
	Write(name string, data []byte) error
}

// ActionDeps injects every side effect. No field falls back to ~/.james, a
// cloud SDK, the wall clock or a generated id; the parent wires the real
// store, provider and stamp at review.
type ActionDeps struct {
	Store      cardReader
	Sink       writeSink
	NewAdapter func(name, account string, regions []string) (adapter.Adapter, error)
	At         string // caller-supplied RFC3339 stamp for the change log
	// Root is the store root the account resolver reads config.yaml from when
	// --account is absent. An empty value reads no config, so a test that
	// injects a store cannot pick up the operator's real ~/.james.
	Root string
}

type actionFlags struct {
	card    string
	account string
	regions []string
	how     string
	planID  string
	yes     bool
	reason  string
}

// bindActionFlags binds the shared adapter flags plus the A9 two-step gate.
// --reason belongs only to stop and sync --apply, where a retired machine
// moves to the terminal destroyed state.
func bindActionFlags(c *cobra.Command, withReason bool) {
	c.Flags().String(adapter.AccountFlag, "", "named credential profile or context (never a key, token or password)")
	c.Flags().StringSlice(adapter.RegionFlag, nil, "cloud region or scope; repeatable")
	c.Flags().String(adapter.HowFlag, "", "named command or API that observed the facts")
	c.Flags().String(adapter.PlanFlag, "", "exact plan id printed by the plan step")
	c.Flags().Bool(adapter.YesFlag, false, "confirm the exact printed plan")
	if withReason {
		c.Flags().String("reason", "", "why a retired machine is destroyed; no credential value")
	}
}

func readActionFlags(c *cobra.Command, args []string, withReason bool) actionFlags {
	str := func(name string) string {
		v, _ := c.Flags().GetString(name)
		return strings.TrimSpace(v)
	}
	yes, _ := c.Flags().GetBool(adapter.YesFlag)
	regions, _ := c.Flags().GetStringSlice(adapter.RegionFlag)
	f := actionFlags{
		account: str(adapter.AccountFlag),
		regions: regions,
		how:     str(adapter.HowFlag),
		planID:  str(adapter.PlanFlag),
		yes:     yes,
	}
	if len(args) != 0 {
		f.card = strings.TrimSpace(args[0])
	}
	if withReason {
		f.reason = str("reason")
	}
	return f
}

// prepared is one validated read: the card as stored, the body preserved
// byte-for-byte, and the observation and proposals the plan id commits to.
type prepared struct {
	name       string
	card       model.Card
	body       []byte
	obs        adapter.Observation
	proposals  []adapter.Proposal
	account    string
	how        string // the source the observation was made with, after the default
	newAdapter func() (adapter.Adapter, error)
}

// resolveCardRef maps a positional card reference onto one name the store
// listed, using the same membership rule as findCard (internal/cmd/list.go):
// an exact store path, a bare file name, a file stem or the immutable id. The
// id is the file stem (internal/ids, internal/validate enforces it), so names
// alone are enough and the user's string is never handed to Read. A non-member
// is refused with the stable card_not_found code, naming `james list`.
func resolveCardRef(store cardReader, ref string) (string, error) {
	want := strings.TrimSpace(ref)
	names, err := store.List()
	if err != nil {
		return "", fmt.Errorf("list cards: %w", err)
	}
	path := want
	if !strings.Contains(path, "/") {
		path = filepath.ToSlash(filepath.Join(ids.MachinesDir, want))
	}
	for _, name := range names {
		// readStore only decodes .yaml/.yml, so only those names are cards a
		// read verb could have resolved. Anything else is not a member.
		switch strings.ToLower(filepath.Ext(name)) {
		case ".yaml", ".yml":
		default:
			continue
		}
		if name == path || name == want {
			return name, nil
		}
		if strings.TrimSuffix(filepath.Base(name), filepath.Ext(name)) == want {
			return name, nil
		}
	}
	return "", refuseText("card_not_found", "card",
		fmt.Sprintf("card %q is not in the store", want),
		"run 'james list' to find the card, then pass its name, file name, stem or id")
}

// prepareAction validates the wiring, reads one card and observes it through
// the injected provider. A denied read is reported as UNKNOWN through the
// shared gate and never lowers the state to stopped or absent.
func prepareAction(deps ActionDeps, f actionFlags) (*prepared, error) {
	if deps.Store == nil {
		return nil, errors.New("billed action needs a store reader")
	}
	if deps.Sink == nil {
		return nil, errors.New("billed action needs a write sink")
	}
	if deps.NewAdapter == nil {
		return nil, errors.New("billed action needs an adapter factory")
	}
	if f.card == "" {
		return nil, refuseText("card_required", "card", "a billed action names exactly one card", "run 'james <verb> <card>'")
	}
	name, err := resolveCardRef(deps.Store, f.card)
	if err != nil {
		return nil, err
	}
	data, err := deps.Store.Read(name)
	if err != nil {
		return nil, fmt.Errorf("read card %q: %w", name, err)
	}
	var card model.Card
	body, decodeFindings := yamlio.Decode(name, data, &card)
	if len(decodeFindings) != 0 {
		return nil, refuseText("invalid_card", "front_matter", decodeFindings[0].Message, decodeFindings[0].Fix)
	}

	factory := func() (adapter.Adapter, error) {
		return deps.NewAdapter(card.Adapter, f.account, f.regions)
	}
	account, err := resolveAccount(deps.Root, f.account, card.Adapter)
	if err != nil {
		return nil, err
	}
	f.account = account
	// The aws plan is about one describe call, so an owner who typed no --how
	// still gets a truthful source for the read the plan is about to perform
	// (the documented `james stop <card> --region <id>` step, JMS-74). Every
	// other adapter has no single read to name, so the refusal stays.
	if f.how == "" && card.Adapter == "aws" {
		f.how = adapter.DescribeCall(account, f.regions)
	}
	a, err := factory()
	if err != nil {
		return nil, err
	}
	opt := adapter.Options{
		Account: f.account, Regions: f.regions, How: f.how,
		InstanceID: card.Observed.ProviderID,
	}
	obs, err := a.Observe(opt)
	if err != nil {
		if errors.Is(err, adapter.ErrDeniedRead) {
			_, finding := gates.DeniedReadGate(name, card.Observed.State, f.how)
			return nil, refuse(adapter.Refusal{
				Code: finding.Code, Field: finding.Field,
				Message: finding.Message, Fix: finding.Fix,
			})
		}
		if refusal, ok := err.(adapter.Refusal); ok {
			return nil, refuse(refusal)
		}
		if errors.Is(err, adapter.ErrInstanceNotFound) {
			// A describe that does not list the card's instance is a stable
			// refusal, not an unclassified error: no plan can be printed for a
			// machine the provider does not have.
			notFound, _ := adapter.RefusalForDenial(awscli.Denial{Code: awscli.CodeNotFound})
			return nil, refuse(notFound)
		}
		return nil, err
	}
	if strings.TrimSpace(obs.How) == "" {
		return nil, refuseText(adapter.HowRequiredCode, adapter.HowFlag,
			"an observation without a source is refused", "pass --how <command or API>")
	}

	changes := propose.Diff(observedValuesForAction(card), obs.Facts, obs.How)
	proposals := make([]adapter.Proposal, 0, len(changes))
	for _, change := range changes {
		proposals = append(proposals, adapter.Proposal{Change: change})
	}
	return &prepared{
		name: name, card: card, body: body, obs: obs,
		proposals: proposals, account: account, how: f.how, newAdapter: factory,
	}, nil
}

// planFor derives the exact printed id from the current cloud inputs. It is
// called again at apply time, so a changed fact, proposal, account, region,
// operation or card id yields a different id and the apply is refused.
func planFor(op string, p *prepared, f actionFlags) (adapter.Plan, error) {
	id := p.card.ID
	if strings.TrimSpace(id) == "" {
		id = p.name
	}
	return adapter.BuildPlan(adapter.PlanInputs{
		Operation:   op,
		CardID:      id,
		Adapter:     p.card.Adapter,
		Account:     f.account,
		Regions:     f.regions,
		Proposals:   p.proposals,
		Observation: p.obs,
		InstanceID:  strings.TrimSpace(p.card.Observed.ProviderID),
	})
}

// cardMutation applies the confirmed plan to the prepared card in memory and
// returns the new Markdown body. It is called only after every gate passed.
type cardMutation func(p *prepared, f actionFlags) ([]byte, error)

// applyPlan is the one A9 gate path. With neither --yes nor --plan it prints
// the plan and writes nothing. Only an exact id plus --yes reaches the sink,
// and then with exactly one write.
func applyPlan(c *cobra.Command, deps ActionDeps, p *prepared, op string, f actionFlags, plan adapter.Plan, mutate cardMutation) error {
	// A billed start or stop must name the card's instance before any argv
	// exists or any byte is written. Without an id, Observe fell back to the
	// legacy list-and-first read, which could bill a different machine.
	if strings.TrimSpace(p.card.Observed.ProviderID) == "" {
		return refuse(adapter.Refusal{
			Code:    adapter.ProviderIDRequiredCode,
			Field:   "observed.provider_id",
			Message: "a billed start or stop needs the card's exact provider id",
			Fix:     "observe the card to record observed.provider_id",
		})
	}
	if !f.yes && f.planID == "" {
		fmt.Fprintf(c.OutOrStdout(), "%s plan %s: %s\n", op, plan.ID, plan.Summary)
		fmt.Fprintf(c.OutOrStdout(), "%s: 0 files written; apply with --yes --plan %s\n", op, plan.ID)
		return nil
	}
	// The apply step must record and validate the same source the printed plan
	// was observed with, including the aws default --how prepareAction chose
	// (the caller's flags are a copy). JMS-74.
	f.how = p.how

	if finding := gates.PlanRequiredGate(p.name, op, f.yes, f.planID); finding.Code != "" {
		return refuse(adapter.Refusal{
			Code: finding.Code, Field: "plan",
			Message: finding.Message, Fix: finding.Fix,
		})
	}
	opt := adapter.Options{
		Account: f.account, Regions: f.regions, How: f.how,
		PlanID: f.planID, Yes: f.yes,
	}
	if err := adapter.Validate(op, opt); err != nil {
		if refusal, ok := err.(adapter.Refusal); ok {
			return refuse(refusal)
		}
		return err
	}
	if f.planID != plan.ID {
		return refuseText("stale_plan", adapter.PlanFlag,
			"the plan id no longer matches the current cloud inputs",
			fmt.Sprintf("print a fresh plan with 'james %s %s' and apply that exact id", op, p.name))
	}
	if strings.TrimSpace(f.reason) != "" && adapter.SecretShaped(f.reason) {
		return refuse(adapter.Refusal{
			Code: adapter.SecretValueCode, Field: "reason",
			Message: "a credential value is refused as a reason; use a plain explanation",
			Fix:     "pass a short plain reason such as --reason \"owner retired the machine\"",
		})
	}

	// Render the post-apply card in memory BEFORE the billed call. A gate that
	// fires here (terminal state, field ownership, destroyed without a reason)
	// must refuse without ever billing the provider.
	updatedBody, err := mutate(p, f)
	if err != nil {
		return err
	}
	p.body = updatedBody
	data, err := renderAppliedCard(p)
	if err != nil {
		return err
	}

	// The provider's billed operation is called only after the exact id and
	// confirmation both matched the freshly recomputed plan.
	a, err := p.newAdapter()
	if err != nil {
		return err
	}
	confirmed := adapter.Options{
		Account: f.account, Regions: f.regions, How: f.how,
		PlanID: plan.ID, Yes: true,
		InstanceID: strings.TrimSpace(p.card.Observed.ProviderID),
	}
	var applied adapter.Plan
	if op == adapter.StartOp {
		applied, err = a.Start(confirmed)
	} else {
		applied, err = a.Stop(confirmed)
	}
	if err != nil {
		if refusal, ok := err.(adapter.Refusal); ok {
			return refuse(refusal)
		}
		return err
	}
	if applied.ID != plan.ID {
		return refuseText("plan_mismatch", adapter.PlanFlag,
			"the adapter did not accept the exact plan id",
			"print a fresh plan and apply that exact id")
	}

	if err := deps.Sink.Write(p.name, data); err != nil {
		return fmt.Errorf("write card %q: %w", p.name, err)
	}
	fmt.Fprintf(c.OutOrStdout(), "%s: applied plan %s to %s (1 write)\n", op, plan.ID, p.name)
	return nil
}

// newStartVerb is the production spelling for root registration.
func newStartVerb() *cobra.Command { return NewStartVerb(defaultActionDeps()) }

// NewStartVerb builds the real start command object. --plan/--yes absent means
// print the plan; both present with the exact id means apply once.
func NewStartVerb(deps ActionDeps) *cobra.Command {
	c := &cobra.Command{
		Use:   "start <card>",
		Short: "plan a billed start, or apply its exact plan with --yes --plan <id>",
		Args:  cobra.ExactArgs(1),
	}
	bindActionFlags(c, false)
	c.RunE = func(c *cobra.Command, args []string) error {
		f := readActionFlags(c, args, false)
		p, err := prepareAction(deps, f)
		if err != nil {
			return err
		}
		f.account = p.account
		plan, err := planFor(adapter.StartOp, p, f)
		if err != nil {
			return err
		}
		return applyPlan(c, deps, p, adapter.StartOp, f, plan, mutateStart(deps))
	}
	return c
}

func mutateStart(deps ActionDeps) cardMutation {
	return func(p *prepared, f actionFlags) ([]byte, error) {
		if p.card.Observed.State == "destroyed" {
			return nil, refuseText("terminal_state", "observed.state",
				"a destroyed machine is terminal and cannot be started again",
				"keep its card and create a new machine")
		}
		p.card.Observed.State = "active"
		p.card.ChangeLog = append(p.card.ChangeLog, model.Change{
			Field: "observed.state", Verb: string(fields.Observe), How: f.how, At: deps.At,
		})
		return p.body, nil
	}
}

// observedValues mirrors the read-only view used by sync: only observed
// fields are compared, so a billed plan cannot propose a declared value.
func observedValuesForAction(card model.Card) propose.Values {
	return propose.Values{
		"state":         card.Observed.State,
		"address":       card.Observed.Address,
		"size":          card.Observed.Size,
		"specs":         card.Observed.Specs,
		"running_build": card.Observed.RunningBuild,
		"provider_id":   card.Observed.ProviderID,
	}
}

// assignObserved applies one observed-field change through the A4 ownership
// table and the struct's yaml tags. A declared or derived field is refused.
func assignObserved(card *model.Card, name, value string) error {
	target := reflect.ValueOf(&card.Observed).Elem()
	t := target.Type()
	for i := 0; i < t.NumField(); i++ {
		tag := strings.Split(t.Field(i).Tag.Get("yaml"), ",")[0]
		if tag != name {
			continue
		}
		target.Field(i).SetString(value)
		return nil
	}
	return refuseText("unknown_field", name, "no observed field has that name",
		"propose only fields owned by observe")
}

// renderCard writes one complete card with preserved Markdown body. It is
// shared by the three apply paths so a write cannot be shaped differently.
func renderAppliedCard(p *prepared) ([]byte, error) {
	front, err := yaml.Marshal(&p.card)
	if err != nil {
		return nil, fmt.Errorf("render card %q: %w", p.name, err)
	}
	data := append([]byte("---\n"), front...)
	data = append(data, []byte("---\n")...)
	return append(data, p.body...), nil
}
