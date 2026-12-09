// Package cmd: the sync verb (PRD §9 step 2; R7, R9, R18; ARCHITECTURE
// A8/A9). It reads a store through an injected read-only view, asks one
// registered adapter to observe the cloud and prints the proposals
// propose.Diff produces, naming the command or API that observed each value.
// It writes nothing: no file, no credential and no clock of its own (the
// --max-age clock is SyncDeps.Now).
package cmd

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/algoboy-kevin/go-james/internal/adapter"
	"github.com/algoboy-kevin/go-james/internal/fields"
	"github.com/algoboy-kevin/go-james/internal/gates"
	"github.com/algoboy-kevin/go-james/internal/model"
	"github.com/algoboy-kevin/go-james/internal/output"
	"github.com/algoboy-kevin/go-james/internal/propose"
	"github.com/algoboy-kevin/go-james/internal/runner"
	"github.com/algoboy-kevin/go-james/internal/status"
	"github.com/algoboy-kevin/go-james/internal/yamlio"
)

const syncName = "sync"

// syncStore is the read-only view of the local store. It is the same shape as
// store.Store, repeated here so the verb can be built from either cmd/james
// or internal/cmd and so a test can keep every path in a temp directory.
type syncStore interface {
	List() ([]string, error)
	Read(name string) ([]byte, error)
}

// SyncDeps is the command's injected I/O. A nil Store uses the fixed
// ~/.james store; a nil NewAdapter uses the registered providers with the
// process seam (Runner, or the exec runner when that is nil too); a zero Now
// means time.Now().
type SyncDeps struct {
	Store      syncStore
	Now        time.Time
	NewAdapter func(name, account string, regions []string) (adapter.Adapter, error)
	// StoreRoot is the store directory the account resolver reads config.yaml
	// from when --account is absent. An empty value reads no config, so a test
	// that injects a store cannot pick up the operator's real ~/.james. A
	// default-store run sets it to the resolved ~/.james path.
	StoreRoot string
	// Runner is the process seam a real AWS read goes through. A nil Runner
	// uses runner.ExecRunner for the default factory; a test injects a fake
	// so no process is started. It is ignored when NewAdapter is supplied.
	Runner runner.Runner
}

// dirSyncStore is the file-backed store. It reads only under <root>/machines
// and never writes.
type dirSyncStore struct{ root string }

// List returns the store-relative card names in a stable order.
func (s dirSyncStore) List() ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(s.root, "machines"))
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		out = append(out, filepath.ToSlash(filepath.Join("machines", e.Name())))
	}
	return out, nil
}

// Read returns the raw bytes of one name returned by List.
func (s dirSyncStore) Read(name string) ([]byte, error) {
	return os.ReadFile(filepath.Join(s.root, filepath.FromSlash(name)))
}

// defaultSyncStore resolves the fixed ~/.james store, mirroring the check
// verb: a missing store is a "cannot run" error, not an empty result.
func defaultSyncStore() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	return filepath.Join(home, ".james"), nil
}

// NewSyncVerb builds the sync command. It takes the read-only store and the
// provider factory from deps; an empty Store or NewAdapter falls back to
// ~/.james and the registered aws provider.
func NewSyncVerb(deps SyncDeps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   syncName,
		Short: "compare cards with the cloud and print read-only proposals",
	}
	cmd.Flags().Bool("json", false, "print one versioned JSON envelope")
	cmd.Flags().String("adapter", "", "adapter name, or all")
	cmd.Flags().String("account", "", "named credential profile or context (never a key, token or password)")
	cmd.Flags().StringSlice("region", nil, "cloud region or scope; repeatable")
	cmd.Flags().String("max-age", "", "skip a read whose last observation is within this age")
	cmd.Flags().Bool("apply", false, "apply the exact printed plan for one card")
	cmd.Flags().String("plan", "", "exact plan id printed by the plan step")
	cmd.Flags().Bool("yes", false, "confirm the exact printed plan")
	cmd.Flags().String("reason", "", "why a retired machine is destroyed; no credential value")
	cmd.Args = cobra.MaximumNArgs(1)
	cmd.RunE = func(c *cobra.Command, args []string) error { return runSync(c, deps) }
	return cmd
}

// newSyncVerb is the package-local spelling for root registration. The
// parent registers it on the root command during review.
func newSyncVerb() *cobra.Command { return NewSyncVerb(SyncDeps{}) }

// syncProposal is one proposed field change: the card, the field, the value
// the card carries, the value observed and the command or API that observed
// it (R7). The JSON tags are the payload shape; the text form is one line per
// proposal.
type syncProposal struct {
	Card  string `json:"card"`
	Field string `json:"field"`
	From  string `json:"from"`
	To    string `json:"to"`
	How   string `json:"how"`
}

// runSync performs one read-only comparison. It never writes: the only
// boundary it touches is the injected read-only store and the injected
// adapter.
func runSync(c *cobra.Command, deps SyncDeps) error {
	asJSON, err := c.Flags().GetBool("json")
	if err != nil {
		return err
	}
	adapterName, err := c.Flags().GetString("adapter")
	if err != nil {
		return err
	}
	account, err := c.Flags().GetString("account")
	if err != nil {
		return err
	}
	flagAccount := account
	regions, err := c.Flags().GetStringSlice("region")
	if err != nil {
		return err
	}
	maxAgeText, err := c.Flags().GetString("max-age")
	if err != nil {
		return err
	}

	// refuse is the one path for a flag or input refusal: a schema-1 envelope
	// on --json (exit 1, diagnostics already on stdout), or a text refusal
	// with its fix line that maps to A7 exit 2.
	refuse := func(code, message, fix string) error {
		if !asJSON {
			return &verbError{name: syncName, err: &cliError{Code: ExitUsage, Msg: message + " (" + code + ")", Fix: fix}}
		}
		line, err := output.BuildEnvelope(syncName, false, output.Finding{
			Code: code, Message: syncName + ": " + message, Fix: fix,
		})
		if err != nil {
			return err
		}
		fmt.Fprintln(c.OutOrStdout(), string(line))
		return &verbError{name: syncName, err: &exitStatus{code: ExitFindings}}
	}

	var maxAge time.Duration
	if strings.TrimSpace(maxAgeText) != "" {
		var err error
		maxAge, err = time.ParseDuration(strings.TrimSpace(maxAgeText))
		if err != nil || maxAge < 0 {
			return refuse("bad_max_age", "--max-age "+maxAgeText+" is not a non-negative duration",
				"use a Go duration such as 24h or 1h30m")
		}
	}

	if deps.Store == nil {
		root, err := defaultSyncStore()
		if err != nil {
			return err
		}
		deps.Store = dirSyncStore{root: root}
		deps.StoreRoot = root
	}
	if deps.NewAdapter == nil {
		seam := deps.Runner
		if seam == nil {
			seam = runner.ExecRunner{}
		}
		deps.NewAdapter = func(name, account string, regions []string) (adapter.Adapter, error) {
			return adapter.NewAdapterWithRunner(name, account, regions, seam)
		}
	}
	if deps.Now.IsZero() {
		deps.Now = time.Now()
	}

	target := strings.ToLower(strings.TrimSpace(adapterName))
	if target == "" {
		target = "all"
	}
	if target != "all" && !containsAdapter(adapter.KnownAdapters(), target) {
		return refuse("unknown_adapter",
			fmt.Sprintf("unknown adapter %q", adapterName),
			"use --adapter aws, or omit --adapter to scan every registered adapter")
	}
	how := newHint("sync").withFlag("adapter", target).String()
	if apply, _ := c.Flags().GetBool("apply"); apply {
		args := c.Flags().Args()
		if len(args) != 1 {
			return &verbError{name: syncName, err: &cliError{Code: ExitUsage, Msg: "sync --apply names exactly one card", Fix: "run 'james sync --apply <card> --yes --plan <id>'"}}
		}
		planID, _ := c.Flags().GetString("plan")
		yes, _ := c.Flags().GetBool("yes")
		reason, _ := c.Flags().GetString("reason")
		return runSyncApply(c, defaultActionDeps(), actionFlags{
			card: strings.TrimSpace(args[0]), account: flagAccount, regions: regions,
			how: how, planID: strings.TrimSpace(planID), yes: yes, reason: strings.TrimSpace(reason),
		})
	}

	// Validate the read before it touches the store: --account is a name, not a
	// credential, and a missing or secret-shaped one is a flag-level refusal
	// that leaves every card unopened and every provider uncalled. The account
	// is resolved once per command: an explicit --account wins, then the store
	// config's entry for the provider, then "default".
	accountFor := func(name string) (string, error) {
		return resolveAccount(deps.StoreRoot, flagAccount, name)
	}
	preAccount := "aws"
	if target != "all" {
		preAccount = target
	}
	account, err = accountFor(preAccount)
	if err != nil {
		var refusal *refusalError
		if errors.As(err, &refusal) {
			return refuse(refusal.Code, refusal.Message, refusal.Fix)
		}
		return err
	}
	if err := adapter.Validate(adapter.ObserveOp, adapter.Options{
		Account: account, Regions: regions, How: how,
	}); err != nil {
		refusal, ok := err.(adapter.Refusal)
		if !ok {
			return err
		}
		return refuse(refusal.Code, refusal.Message, refusal.Fix)
	}

	names, err := deps.Store.List()
	if err != nil {
		return fmt.Errorf("cannot list the store: %w", err)
	}

	var proposals []syncProposal
	var skipped []string
	var findings []model.Finding

	// R67.1: a bound card's read is scoped by the card, not by the flag. The
	// adopt path below has always read card.Scope; the bound path built its
	// adapter from --region, so a card that declared us-east-1 and a run with
	// no --region aborted the whole scan with aws_region_required. The scope
	// returns the account and the regions the card's read runs in, or ok=false
	// when the card cannot say where it lives and neither can the flag (R67.2).
	readScope := func(card model.Card) (string, []string, bool, error) {
		if card.Scope != nil && strings.TrimSpace(card.Scope.Region) != "" {
			region := strings.TrimSpace(card.Scope.Region)
			acct := strings.TrimSpace(card.Scope.Account)
			if acct == "" {
				resolved, err := accountFor(card.Adapter)
				if err != nil {
					return "", nil, false, err
				}
				acct = resolved
			}
			return acct, []string{region}, true, nil
		}
		// --region is the fallback for a card that declares none: the v1.2.1
		// card, and the shape every pre-scope fixture uses.
		if len(regions) > 0 {
			acct, err := accountFor(card.Adapter)
			if err != nil {
				return "", nil, false, err
			}
			return acct, regions, true, nil
		}
		return "", nil, false, nil
	}

	// R67.1: one adapter per adapter|account|region, so two cards in one region
	// share one build. Keying by the adapter name alone (what the flag-keyed
	// build did) would hand the first card's region to every later card.
	type buildKey struct{ adapter, account, region string }
	built := make(map[buildKey]adapter.Adapter)
	build := func(name, acct string, cardRegions []string) (adapter.Adapter, error) {
		key := buildKey{adapter: name, account: acct, region: strings.Join(cardRegions, ",")}
		if existing, ok := built[key]; ok {
			return existing, nil
		}
		found, err := deps.NewAdapter(name, acct, cardRegions)
		if err != nil {
			return nil, err
		}
		built[key] = found
		return found, nil
	}

	// R56.2: the printed provisioning command tags its instance with
	// james:id=<card id>, so a draft card can be matched to the machine that
	// came back. Both caches are lazy: a store with no scoped draft costs no
	// extra read and no provider call, so a sync that cannot print a command is
	// exactly as cheap as it was before.
	taggedCache := map[string]taggedRegion{}
	var claimed map[string]string
	claimedIDs := func() map[string]string {
		if claimed != nil {
			return claimed
		}
		claimed = make(map[string]string, len(names))
		for _, candidate := range names {
			if !strings.EqualFold(filepath.Ext(candidate), ".yaml") {
				continue
			}
			raw, err := deps.Store.Read(candidate)
			if err != nil {
				continue
			}
			var held model.Card
			if _, decodeFindings := yamlio.Decode(candidate, raw, &held); len(decodeFindings) != 0 {
				continue
			}
			if id := strings.TrimSpace(held.Observed.ProviderID); id != "" {
				claimed[id] = candidate
			}
		}
		return claimed
	}

	// adoptDraft matches one draft card against the james:id tags of the
	// instances in the card's own scope region. It reads that region and no
	// other: a card that cannot say where it lives is skipped exactly as it was
	// before, and a --region flag never redirects which machine is the card's.
	adoptDraft := func(name string, card model.Card) adoption {
		if card.Scope == nil || strings.TrimSpace(card.Scope.Region) == "" {
			return adoption{}
		}
		region := strings.TrimSpace(card.Scope.Region)
		acct := strings.TrimSpace(card.Scope.Account)
		if acct == "" {
			resolved, err := accountFor(card.Adapter)
			if err != nil {
				return adoption{note: "its scope names no account, so james cannot read the region it lives in"}
			}
			acct = resolved
		}
		call := adapter.DescribeCall(acct, []string{region})
		key := card.Adapter + "|" + acct + "|" + region
		read, cached := taggedCache[key]
		if !cached {
			found, err := deps.NewAdapter(card.Adapter, acct, []string{region})
			switch {
			case err != nil:
				read.err = err
			default:
				reader, ok := found.(cardTagReader)
				if !ok {
					// The adapter cannot list tags, so it cannot close the
					// loop; the draft keeps the skip line it always had.
					return adoption{}
				}
				read.instances, read.how, read.err = reader.TaggedInstances(adapter.Options{
					Account: acct, Regions: []string{region}, How: how,
				})
			}
			taggedCache[key] = read
		}
		if read.err != nil {
			return adoption{err: read.err, call: call}
		}
		instance, matched, ambiguous := adapter.CardOwner(read.instances, card.ID)
		switch {
		case ambiguous:
			return adoption{note: fmt.Sprintf("more than one instance carries %s=%s in %s, so james will not pick which one is this card's",
				adapter.CardTagKey, card.ID, region)}
		case !matched:
			return adoption{note: fmt.Sprintf("no instance carries %s=%s in %s (run the printed command, then 'james sync')",
				adapter.CardTagKey, card.ID, region)}
		}
		if owner, taken := claimedIDs()[instance.ID]; taken {
			return adoption{note: fmt.Sprintf("instance %s already belongs to card %s, so this draft is not given it as well",
				instance.ID, owner)}
		}
		return adoption{
			found: true,
			proposal: syncProposal{
				Card:  name,
				Field: "provider_id",
				From:  "",
				To:    instance.ID,
				How:   read.how,
			},
		}
	}

	for _, name := range names {
		if !strings.EqualFold(filepath.Ext(name), ".yaml") {
			continue
		}
		data, err := deps.Store.Read(name)
		if err != nil {
			return fmt.Errorf("cannot read card %q: %w", name, err)
		}
		var card model.Card
		if _, decodeFindings := yamlio.Decode(name, data, &card); len(decodeFindings) != 0 {
			return fmt.Errorf("card %q does not decode: %s", name, decodeFindings[0].Message)
		}
		if target != "all" && card.Adapter != target {
			continue
		}

		// A fresh read is skipped before the provider is asked, so a card
		// inside --max-age produces zero provider calls (R18).
		last := newestObservation(card.ChangeLog)
		if maxAge > 0 && !status.Stale(last, maxAge, deps.Now) {
			skipped = append(skipped, fmt.Sprintf("%s: last observation %s is within --max-age %s",
				name, last, maxAgeText))
			continue
		}

		// A card with no provider id names no instance a read could address.
		// That is the scaffolded draft (and any card observed before an id
		// was recorded), so it is never observed: a read must not promote a
		// draft to active by itself (T3, Decision 5).
		//
		// R56.2 is the one exception, and it is not a read of the instance:
		// the machine whose james:id tag equals this card's id is the machine
		// the printed command created, so it is proposed as an adoption into
		// this card rather than scaffolded as a second one.
		if strings.TrimSpace(card.Observed.ProviderID) == "" {
			match := adoptDraft(name, card)
			switch {
			case match.err != nil && errors.Is(match.err, adapter.ErrDeniedRead):
				_, finding := gates.DeniedReadGate(name, card.Observed.State, match.call)
				findings = append(findings, finding)
			case match.err != nil:
				skipped = append(skipped, fmt.Sprintf("%s: the tag read failed (%v); record the id with 'james observe %s provider_id=<id>'",
					name, match.err, name))
			case match.found:
				proposals = append(proposals, match.proposal)
			case match.note != "":
				skipped = append(skipped, name+": "+match.note)
			default:
				skipped = append(skipped, fmt.Sprintf("%s: no provider_id, so there is no instance to read (a draft is never observed; record it with 'james observe %s provider_id=<id>')",
					name, name))
			}
			continue
		}

		// R67.2: a bound card that declares no scope, in a run with no
		// --region, cannot say where it lives. One finding names it and the
		// run continues: aborting here would hide every card after it.
		scopedAccount, cardRegions, scopable, err := readScope(card)
		if err != nil {
			if target == "all" {
				skipped = append(skipped, fmt.Sprintf("%s: provider %q is not registered (%v)",
					name, card.Adapter, err))
				continue
			}
			return err
		}
		if !scopable {
			findings = append(findings, scopelessFinding(name, card))
			continue
		}

		a, err := build(card.Adapter, scopedAccount, cardRegions)
		if err != nil {
			if target == "all" {
				skipped = append(skipped, fmt.Sprintf("%s: provider %q is not registered (%v)",
					name, card.Adapter, err))
				continue
			}
			return err
		}

		obs, err := observeCard(a, card, adapter.Options{Account: scopedAccount, Regions: cardRegions, How: how})
		if err != nil {
			if errors.Is(err, adapter.ErrDeniedRead) {
				// A denial is UNKNOWN, not absent or stopped: the card's state
				// is passed through unchanged and the finding names the call.
				_, finding := gates.DeniedReadGate(name, card.Observed.State, adapter.DescribeCall(scopedAccount, cardRegions))
				findings = append(findings, finding)
				continue
			}
			return fmt.Errorf("read of card %q failed: %w", name, err)
		}
		if strings.TrimSpace(obs.How) == "" {
			return fmt.Errorf("adapter %q returned an observation with no source", card.Adapter)
		}

		for _, change := range propose.Diff(observedValues(card), obs.Facts, obs.How) {
			proposals = append(proposals, syncProposal{
				Card:  name,
				Field: change.Field,
				From:  change.From,
				To:    change.To,
				How:   change.How,
			})
		}
	}

	w := c.OutOrStdout()
	if asJSON {
		// A denied read is a warning (A6), not a failure: A7 lets warnings
		// through, so ok stays true and findings carries the warning.
		line, err := output.BuildEnvelope(syncName, true, nil,
			output.Field{Name: "adapter", Value: target},
			output.Field{Name: "account", Value: account},
			output.Field{Name: "regions", Value: regions},
			output.Field{Name: "max_age", Value: maxAgeText},
			output.Field{Name: "proposals", Value: proposals},
			output.Field{Name: "skipped", Value: skipped},
			output.Field{Name: "findings", Value: findings},
		)
		if err != nil {
			return err
		}
		fmt.Fprintln(w, string(line))
		return nil
	}
	for _, finding := range findings {
		fmt.Fprintf(w, "%s: %s [%s]: %s\n  fix: %s\n",
			finding.Card, finding.Field, finding.Code, finding.Message, finding.Fix)
	}
	for _, line := range skipped {
		fmt.Fprintf(w, "sync: skipped %s\n", line)
	}
	for _, proposal := range proposals {
		// An adoption is a proposal on provider_id with no current value: the
		// instance the card's own tag names. It is not a diff, so it is printed
		// as the adopt step it is, with the verb that records it (set refuses
		// provider_id; observe owns it).
		if proposal.Field == "provider_id" && proposal.From == "" {
			fmt.Fprintf(w, "%s: adopt %s -> %s (how: %s)\n",
				proposal.Card, proposal.Field, proposal.To, proposal.How)
			fmt.Fprintf(w, "  fix: james observe %s provider_id=%s --how %q\n",
				proposal.Card, proposal.To, proposal.How)
			continue
		}
		fmt.Fprintf(w, "%s: %s %s -> %s (how: %s)\n",
			proposal.Card, proposal.Field, proposal.From, proposal.To, proposal.How)
	}
	fmt.Fprintf(w, "sync: %d proposal(s), %d read(s) skipped, 0 files written\n",
		len(proposals), len(skipped))
	return nil
}

// scopelessFinding is R67.2's one finding for a bound card that cannot say
// where it lives. It is a warning, not a refusal: the run continues, the cards
// that can be read are read, and the summary line is printed. The fix names the
// verb that actually writes a scope — `set` refuses it as immutable, and
// `adopt --existing` is the one-time initializer (JMS-87) — plus the flag that
// scopes this run for a card that declares nothing.
func scopelessFinding(name string, card model.Card) model.Finding {
	reference := strings.TrimSpace(card.ID)
	if reference == "" {
		reference = name
	}
	return model.Finding{
		Code:     "no_scope",
		Severity: model.SeverityWarning,
		Card:     name,
		Field:    "scope",
		Message:  "the card declares no scope and the run names no --region, so james cannot tell which region to read it in",
		Fix: fmt.Sprintf("run 'james adopt %s --existing %s --account <profile> --region <region-id>', "+
			"or pass --region <region-id>", card.Observed.ProviderID, reference),
	}
}

// instanceObserver is the optional adapter capability one card's read uses.
// The AWS adapter implements it; an adapter that does not falls back to the
// four-operation contract's Observe, which has no card to address.
type instanceObserver interface {
	ObserveInstance(adapter.Options, string) (adapter.Observation, error)
}

// cardTagReader is the optional adapter capability a draft card's tag match
// uses (R56.2, S19 §4): one region-wide read of the instances carrying a
// james:id tag. The AWS adapter implements it. An adapter without it proposes no
// adoption, so a draft keeps the skip line it always had.
type cardTagReader interface {
	TaggedInstances(adapter.Options) ([]adapter.TaggedInstance, string, error)
}

// taggedRegion is one cached region-wide tag read: the instances it listed, the
// argv that produced them and the failure, if any.
type taggedRegion struct {
	instances []adapter.TaggedInstance
	how       string
	err       error
}

// adoption is the outcome of matching one draft card against the tags a region
// already returned. exactly one of proposal/found/note/err describes it.
type adoption struct {
	// proposal is set when exactly one untagged-owner instance carries the
	// card's id and no other card names it.
	proposal syncProposal
	// found reports that proposal is set.
	found bool
	// note explains why no proposal was made, when a read did run.
	note string
	// err is a provider failure; a denial is reported as UNKNOWN, not absence.
	err error
	// call names the read a denial refused, so the finding can say what was
	// refused rather than only that something was.
	call string
}

// observeCard reads the instance one card names. It is the only place the
// per-card provider id reaches a read, so a card without one never gets here.
func observeCard(a adapter.Adapter, card model.Card, opt adapter.Options) (adapter.Observation, error) {
	if scoped, ok := a.(instanceObserver); ok {
		return scoped.ObserveInstance(opt, card.Observed.ProviderID)
	}
	return a.Observe(opt)
}

// observedValues maps the card's recorded observed facts to the propose.Values
// keys the adapter returns. Only observed fields are compared: observe owns
// them (A4), so a sync proposal can never propose a declared value.
func observedValues(card model.Card) propose.Values {
	return propose.Values{
		"state":         card.Observed.State,
		"address":       card.Observed.Address,
		"size":          card.Observed.Size,
		"specs":         card.Observed.Specs,
		"running_build": card.Observed.RunningBuild,
		"provider_id":   card.Observed.ProviderID,
	}
}

// newestObservation returns the newest observe timestamp on a card's change
// log. It applies the same rule the staleness gate uses: an RFC3339 stamp,
// the newest one wins, and a card with no valid stamp is never observed.
func newestObservation(changes []model.Change) string {
	var latest time.Time
	stamp := ""
	for _, change := range changes {
		if change.Verb != string(fields.Observe) || strings.TrimSpace(change.At) == "" {
			continue
		}
		at, err := time.Parse(time.RFC3339, strings.TrimSpace(change.At))
		if err != nil {
			continue
		}
		if stamp == "" || at.After(latest) {
			latest, stamp = at, strings.TrimSpace(change.At)
		}
	}
	return stamp
}

// containsAdapter reports whether name is in the provider list.
func containsAdapter(list []string, name string) bool {
	for _, item := range list {
		if item == name {
			return true
		}
	}
	return false
}
