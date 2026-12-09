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

// NoProviderIDCode refuses a start, stop or destroy plan for a card whose
// observed.provider_id is empty. It is additive and never renamed (A9.2). No
// plan id exists for such a card: a plan with no instance to name could bind
// to an unrelated machine (GH #115, JMS-94).
const NoProviderIDCode = "PLAN.NO_PROVIDER_ID"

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
	// Prober proves the permissions a billed plan requires (R41/S10). A nil
	// prober runs no preflight — tests that do not exercise the gate keep
	// their fake adapter and touch nothing. Production wires
	// adapter.NewAWSProber(runner.ExecRunner{}) in defaultActionDeps.
	Prober gates.Prober
}

// bestEffortFlag is the per-verb escape hatch name (R41.4). It is bound by
// bindActionFlags for start/stop/destroy and by the plan verb itself, never on
// the root command, so one plan's accepted risk cannot weaken another verb.
const bestEffortFlag = "best-effort"

type actionFlags struct {
	card       string
	account    string
	regions    []string
	how        string
	planID     string
	yes        bool
	reason     string
	bestEffort bool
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
	// --best-effort is per verb, never global (S10 §6 ruling 1): the risk an
	// operator accepts belongs to the one plan they are minting. It downgrades
	// POLICY.MISSING to a warning, stamps the plan permissions: unverified and
	// still requires an explicit --yes to apply (R41.4). It never downgrades
	// CAPABILITY.NOT_SUPPORTED, which no flag can reach.
	c.Flags().Bool(bestEffortFlag, false, "downgrade a POLICY.MISSING preflight to a warning; the plan is stamped permissions: unverified and still needs --yes")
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
	bestEffort, _ := c.Flags().GetBool(bestEffortFlag)
	regions, _ := c.Flags().GetStringSlice(adapter.RegionFlag)
	f := actionFlags{
		account:    str(adapter.AccountFlag),
		regions:    regions,
		how:        str(adapter.HowFlag),
		planID:     str(adapter.PlanFlag),
		yes:        yes,
		bestEffort: bestEffort,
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
	regions    []string // the card's creation-time scope, already validated
	how        string   // the source the observation was made with, after the default
	newAdapter func() (adapter.Adapter, error)
	// The permission preflight (R41/S10) runs before a plan id exists. A nil
	// prober leaves all four zero-valued: no probe ran, so no permission claim
	// is made. preflight holds the warnings (POLICY.PARTIAL, and a downgraded
	// POLICY.MISSING); an undowngraded POLICY.MISSING refuses planFor instead.
	prober         gates.Prober
	preflight      []model.Finding
	permissions    string // "" (no probe), verified or unverified
	volumesUnknown bool   // DescribeVolumes denied: storage unknown, per_day ?
	preflightHow   string // the exact least-privilege command, recorded on apply
	at             string // caller-supplied plan stamp, the preflight entry's `at`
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

// resolveActionScope is the one creation-time scope gate for every billed
// verb (v1.3.0 W-1; rulings D-4 and D-5, JMS-79). A card's scope records the
// account and region the card was created in; a billed plan must name those,
// not whatever the caller typed or the adapter's default. A card with no
// scope (or a half-written one, which the card writer never emits) predates
// v1.3.0 and cannot say where its machine lives: that absence is UNKNOWN, so
// the verb refuses rather than guessing, and names the one-time `adopt` path
// that can record a scope (JMS-87). An explicit --account or --region that
// contradicts the card is refused too: silently overriding it would bill the
// wrong account or region for a card that already says where it lives. The
// refused value is never echoed; only the card's recorded name is.
func resolveActionScope(name string, card model.Card, f actionFlags) (string, []string, error) {
	cardID := strings.TrimSpace(card.ID)
	if cardID == "" {
		cardID = name
	}
	if card.Scope == nil || strings.TrimSpace(card.Scope.Account) == "" || strings.TrimSpace(card.Scope.Region) == "" {
		return "", nil, refuse(adapter.Refusal{
			Code:    adapter.ProviderScopeMissingCode,
			Field:   "scope",
			Message: fmt.Sprintf("card %q has no scope, so its account and region are UNKNOWN", cardID),
			Fix:     fmt.Sprintf("run 'james adopt <provider-id> --existing %s --account <profile> --region <id>' once to record where the card lives", cardID),
		})
	}
	scopeAccount := strings.TrimSpace(card.Scope.Account)
	scopeRegion := strings.TrimSpace(card.Scope.Region)
	if f.account != "" && f.account != scopeAccount {
		return "", nil, refuse(adapter.Refusal{
			Code:    adapter.ScopeMismatchCode,
			Field:   adapter.AccountFlag,
			Message: fmt.Sprintf("card %q was created in account %q, so --account names a different account", cardID, scopeAccount),
			Fix:     fmt.Sprintf("drop --account; the card's scope supplies %q", scopeAccount),
		})
	}
	for _, region := range f.regions {
		if strings.TrimSpace(region) != scopeRegion {
			return "", nil, refuse(adapter.Refusal{
				Code:    adapter.ScopeMismatchCode,
				Field:   adapter.RegionFlag,
				Message: fmt.Sprintf("card %q was created in region %q, so --region names a different region", cardID, scopeRegion),
				Fix:     fmt.Sprintf("drop --region; the card's scope supplies %q", scopeRegion),
			})
		}
	}
	return scopeAccount, []string{scopeRegion}, nil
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
		return nil, refuseText("card_required", "card", "a billed action names exactly one card",
			"name the card: run 'james plan <verb> <card> --json', then apply the printed plan")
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

	// The card's creation-time scope is the only source of the account and
	// region a billed plan commits to (W-1, D-4/D-5). This runs before the
	// adapter factory, before the config fallback and before the observation,
	// so a scopeless card or a contradicting flag refuses with zero provider
	// calls, no printed plan and no bytes written.
	scopeAccount, scopeRegions, err := resolveActionScope(name, card, f)
	if err != nil {
		return nil, err
	}
	f.account, f.regions = scopeAccount, scopeRegions

	factory := func() (adapter.Adapter, error) {
		return deps.NewAdapter(card.Adapter, f.account, f.regions)
	}
	// An explicit value now equals the scope, so the resolver is a no-op here;
	// it stays because it is the one place a missing name is refused and the
	// store config is read for the account this verb bills.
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
			// machine the provider does not have. The provider's own code and
			// message travel with it (JMS-118, R64.1).
			notFound, _ := adapter.RefusalForInstanceMiss(err)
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
		proposals: proposals, account: account, regions: scopeRegions,
		how: f.how, newAdapter: factory,
		prober: deps.Prober, at: deps.At,
	}, nil
}

// preflightAction proves the permissions op requires before a plan id exists
// (R41/S10). It runs only for an AWS card that named its instance and only
// with an injected prober: a non-AWS adapter has no EC2 permission contract,
// and a caller that wired no prober makes no permission claim. The probe is
// never cached: every plan re-probes, and once a plan exists its expires_at
// governs apply (S10 §6 ruling 2). A POLICY.MISSING refuses here, so no plan
// id is minted; --best-effort downgrades it to a warning and stamps the plan
// permissions: unverified. CAPABILITY.NOT_SUPPORTED is decided earlier by the
// plan verb and never reaches this function.
func preflightAction(op string, p *prepared, f actionFlags) error {
	if p.prober == nil || !strings.EqualFold(strings.TrimSpace(p.card.Adapter), "aws") {
		return nil
	}
	if strings.TrimSpace(p.card.Observed.ProviderID) == "" {
		return nil
	}
	result, err := p.prober.Probe(op, gates.ProbeScope{
		Account:    p.account,
		Region:     firstRegion(p.regions),
		InstanceID: p.card.Observed.ProviderID,
	})
	if err != nil {
		if refusal, ok := err.(adapter.Refusal); ok {
			return refuse(refusal)
		}
		return refuseText("preflight_unavailable", "permissions",
			"james could not probe the permissions this plan requires",
			"check that the AWS CLI and the card's profile are usable, then re-plan")
	}
	findings := gates.PreflightFindings(p.name, result, f.bestEffort)
	if refused, ok := gates.FirstError(findings); ok {
		return refuse(adapter.Refusal{
			Code: refused.Code, Field: refused.Field,
			Message: refused.Message, Fix: refused.Fix,
		})
	}
	p.preflight = findings
	p.volumesUnknown = gates.VolumesDenied(result)
	p.preflightHow = gates.ProbeCommand(result)
	if len(gates.DeniedRequired(result)) != 0 {
		p.permissions = gates.PermissionsUnverified
	} else {
		p.permissions = gates.PermissionsVerified
	}
	return nil
}

// firstRegion is the one region a probe reads. A billed plan commits to the
// card's single creation region (W-1); an empty set stays empty and the
// prober refuses it rather than guessing a default.
func firstRegion(regions []string) string {
	if len(regions) == 0 {
		return ""
	}
	return strings.TrimSpace(regions[0])
}

// planFor derives the exact printed id from the current cloud inputs. It is
// called again at apply time, so a changed fact, proposal, account, region,
// operation or card id yields a different id and the apply is refused.
//
// The account and regions come from the prepared card, not from the caller's
// flags: prepareAction takes its actionFlags by value, so the scope it
// resolved cannot travel back through the caller's copy, and every verb would
// otherwise derive the plan from an empty --region. The flags argument is kept
// so the four call sites stay unchanged; the resolved scope is the only
// trustworthy source (W-1, JMS-79).
func planFor(op string, p *prepared, f actionFlags) (adapter.Plan, error) {
	// A billed plan must bind to the card's own instance. A card with no
	// observed provider id would otherwise be planned against whatever the
	// legacy list-and-first read returned, which can be another card's
	// machine (GH #115, JMS-94). Refuse before any plan id is minted. This
	// is the one refusal site: BuildPlan stays pure and the has-id path below
	// is unchanged from JMS-75.
	if strings.TrimSpace(p.card.Observed.ProviderID) == "" {
		return adapter.Plan{}, refuseText(NoProviderIDCode, "observed.provider_id",
			fmt.Sprintf("card %q has no observed.provider_id, so a %s plan cannot name its instance", p.name, op),
			fmt.Sprintf("run 'james adopt' to bind the card to its instance, or 'james observe %s provider_id=<id> --how \"<command you ran>\"' (provider_id is observed-only: set refuses it)", p.name))
	}
	// The permission preflight is the plan gate (S10 §2): no id is minted for
	// a permission the verb requires. It runs before the id is derived and
	// writes nothing.
	if err := preflightAction(op, p, f); err != nil {
		return adapter.Plan{}, err
	}
	id := p.card.ID
	if strings.TrimSpace(id) == "" {
		id = p.name
	}
	return adapter.BuildPlan(adapter.PlanInputs{
		Operation:   op,
		CardID:      id,
		Adapter:     p.card.Adapter,
		Account:     p.account,
		Regions:     p.regions,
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
		printPlan(c, op, p, plan)
		return nil
	}
	// R50.2: a fixture-backed cost never authorises a billed apply. The plan id
	// above was still issued; only applying is refused, naming the probe.
	if err := fixturePriceApplyRefusal(planCardID(p), p.card); err != nil {
		return err
	}
	// The apply step must record and validate the same source the printed plan
	// was observed with, including the aws default --how prepareAction chose
	// (the caller's flags are a copy). JMS-74. The account and region are the
	// card's scope for the same reason: planFor derived the id from it, so the
	// confirmed options must name it or the id would never match a plan
	// printed without --account/--region (JMS-79).
	f.how = p.how
	f.account = p.account
	f.regions = p.regions

	if finding := gates.PlanRequiredGate(p.name, op, f.yes, f.planID); finding.Code != "" {
		return refuse(adapter.Refusal{
			Code: finding.Code, Field: "plan",
			Message: finding.Message, Fix: finding.Fix,
		})
	}
	// --best-effort downgraded a POLICY.MISSING to a warning, so the plan
	// carries permissions: unverified. A plan id alone is not consent for a
	// risk the operator accepted by flag; applying needs an explicit --yes
	// (R41.4). A verified plan keeps the ordinary two-step gate.
	if p.permissions == gates.PermissionsUnverified && !f.yes {
		return refuse(adapter.Refusal{
			Code:    gates.PermissionsUnverifiedCode,
			Field:   "plan",
			Message: "this plan was issued with --best-effort, so its permissions are unverified; applying it needs an explicit --yes",
			Fix:     "re-run with --yes and the exact --plan <id> to accept the unverified permissions, or grant the action and re-plan",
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
			fmt.Sprintf("print a fresh plan with '%s' and apply that exact id", newHint(op, p.name).String()))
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
	previousID := p.card.Observed.ProviderID
	updatedBody, err := mutate(p, f)
	if err != nil {
		return err
	}
	p.body = updatedBody
	// R32.2: a successful apply that yields a provider id the card has not
	// recorded appends exactly one incarnation. The append happens here, before
	// the billed call, so a refused or failed apply still writes nothing at all.
	recordIncarnation(&p.card, p.obs.Facts["provider_id"], previousID)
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

// recordIncarnation appends one incarnation when the provider id an apply
// yielded is new to the card (R32.2). yielded is the id the observation the
// apply committed to returned; previous is the card's observed.provider_id
// before this apply, the baseline for a card that has no history yet. The list
// is append-only and N is 1-based: len(existing)+1. An empty yielded id, or
// one the card already records as its latest incarnation, appends nothing, so
// a plain start or stop of the same instance leaves the card untouched. No
// timestamp, credential or cost is invented here: an incarnation is an id and
// its place in the sequence, nothing else.
func recordIncarnation(card *model.Card, yielded, previous string) {
	id := strings.TrimSpace(yielded)
	if id == "" {
		return
	}
	last := strings.TrimSpace(previous)
	if n := len(card.Incarnations); n != 0 {
		last = strings.TrimSpace(card.Incarnations[n-1].ProviderID)
	}
	if id == last {
		return
	}
	card.Incarnations = append(card.Incarnations, model.Incarnation{
		N:          len(card.Incarnations) + 1,
		ProviderID: id,
	})
}

// renderCard writes one complete card with preserved Markdown body. It is
// shared by the three apply paths so a write cannot be shaped differently.
//
// It is also where the preflight evidence lands (R41.5/S10 §4): the plan
// stamps `permissions` (omitted when no probe ran, "unverified" after a
// --best-effort apply) and appends one change_log observation whose verb is
// preflight, whose how is the exact least-privilege command, and whose at is
// the plan stamp. Its lifetime is therefore the plan's expires_at — the TTL
// the probe result is allowed to live (S10 §6 ruling 2).
func renderAppliedCard(p *prepared) ([]byte, error) {
	p.card.Permissions = p.permissions
	if strings.TrimSpace(p.preflightHow) != "" {
		p.card.ChangeLog = append(p.card.ChangeLog, model.Change{
			Field: "permissions",
			Verb:  model.PreflightVerb,
			How:   p.preflightHow,
			At:    p.at,
		})
	}
	front, err := yaml.Marshal(&p.card)
	if err != nil {
		return nil, fmt.Errorf("render card %q: %w", p.name, err)
	}
	data := append([]byte("---\n"), front...)
	data = append(data, []byte("---\n")...)
	return append(data, p.body...), nil
}
