// File adopt.go: the adopt verb (R21, F8, wave 15; ARCHITECTURE A10).
//
// adopt turns one instance that `sync` discovered but no card owns into one
// card. It takes a provider id as its only argument and reads exactly that
// instance once, through the same AWS CLI read `sync` uses
// (adapter.ObserveInstance -> readCLI): one `describe-instances` for the given
// id, never a list-and-pick and never a second call.
//
// The card's name is human-chosen (PRD §19 D8, ruled by the owner 2026-12-02):
// the instance's Name tag slugified, or --name. An instance with no Name tag,
// or a tag that slugifies to nothing, is refused with a stable code rather
// than given an id-derived name nobody chose. A name another card already uses
// is refused, never suffixed. A card that already carries the provider id is
// refused before the provider is called, so adopt can never overwrite one.
//
// The verb is text-only: it emits no output.Field, so it carries no --json
// flag and has no entry in the frozen envelope contract.
//
// --existing <card-id> is the one-time scope initialization a legacy card
// needs: the positional provider id still names the single read, the card is
// found and every refusal is decided before that read, and only the scope
// block plus one change entry are written (JMS-87). `set scope.*` stays
// immutable; this flag is the only way an older card gains a scope.
package cmd

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"go.yaml.in/yaml/v3"

	"github.com/algoboy-kevin/go-james/internal/adapter"
	"github.com/algoboy-kevin/go-james/internal/awscli"
	"github.com/algoboy-kevin/go-james/internal/fields"
	"github.com/algoboy-kevin/go-james/internal/ids"
	"github.com/algoboy-kevin/go-james/internal/model"
	"github.com/algoboy-kevin/go-james/internal/runner"
)

const adoptName = "adopt"

// adoptProvider is the provider whose read path adopt uses. It is the same
// fixed EC2 CLI path sync reads through; a second provider adds a case here,
// not a verb (A8).
const adoptProvider = "aws"

// adoptUsage is the retry text for argument-level refusals.
const adoptUsage = `james adopt <provider-id> --region <region-id> [--name <name>] [--account <profile>] [--existing <card-id>]`

// adoptExistingFlag selects the one-time scope initialization of a legacy
// card. The positional provider id stays the object of the single read; the
// flag names the card to initialize.
const adoptExistingFlag = "existing"

// Stable refusal codes this verb owns. They are additive and never renamed
// (A9.2); the adapter's codes pass through unchanged.
const (
	// adoptAdoptedCode refuses a provider id a card already carries.
	adoptAdoptedCode = "already_adopted"
	// adoptUntaggedCode refuses an instance with no Name tag to name the card.
	adoptUntaggedCode = "untagged_instance"
	// adoptEmptyNameCode refuses a name that slugifies to nothing.
	adoptEmptyNameCode = "empty_name"
	// adoptNameTakenCode refuses a name another card already uses.
	adoptNameTakenCode = "name_taken"
	// adoptTerminatedCode refuses an instance that is already terminated.
	adoptTerminatedCode = "instance_terminated"
	// adoptReadMismatchCode refuses a read that did not return the asked id.
	adoptReadMismatchCode = "read_mismatch"
	// adoptScopeCode refuses an adoption whose card cannot record a truthful
	// scope: no named account, or not exactly one region (JMS-78).
	adoptScopeCode = "scope_unresolved"
	// adoptExistingMissingCode refuses an --existing card id no card matches.
	adoptExistingMissingCode = "existing_card_not_found"
	// adoptScopeSetCode refuses to initialize a scope a card already carries.
	adoptScopeSetCode = "scope_already_set"
	// adoptProviderMismatchCode refuses an --existing card whose observed
	// provider id is not the positional provider id.
	adoptProviderMismatchCode = "provider_id_mismatch"
	// adoptNameWithExistingCode refuses a name override on an existing card:
	// initialization never renames one.
	adoptNameWithExistingCode = "name_with_existing"
)

// adoptFacts is one read of exactly one instance: the card facts the AWS read
// path produced, the exact argv that produced them, and the instance's Name
// tag. NameTag is empty when the instance carries no Name tag.
type adoptFacts struct {
	Facts   map[string]string
	How     string
	NameTag string
}

// adoptReader reads exactly one provider instance by id. A test injects the
// same production reader with a fake process seam, so no case starts a child.
type adoptReader func(providerID string) (adoptFacts, error)

// AdoptDeps is the command's injected I/O. A zero value is production: the
// fixed ~/.james store, the exec process seam and the no-clobber writer.
type AdoptDeps struct {
	// Store is the absolute store root; "" resolves to ~/.james at run time.
	Store string
	// Runner is the process seam; nil uses runner.ExecRunner.
	Runner runner.Runner
	// Read replaces the provider read; nil builds the AWS CLI reader.
	Read adoptReader
	// Sink publishes the one rendered card; nil uses the no-clobber writer.
	Sink func(path string, data []byte) error
}

// NewAdoptVerb builds the adopt command registered on the root command.
func NewAdoptVerb() *cobra.Command { return newAdoptVerbWith(AdoptDeps{}) }

// newAdoptVerbWith builds the command with injected store, read and sink, so
// a test keeps every path and every provider call inside its own fakes.
func newAdoptVerbWith(deps AdoptDeps) *cobra.Command {
	cmd := &cobra.Command{
		Use:           "adopt <provider-id>",
		Short:         "create one card from an instance sync found but no card owns",
		Args:          cobra.ExactArgs(1),
		SilenceErrors: true,
		SilenceUsage:  true,
	}
	cmd.Flags().String(adapter.AccountFlag, "", "named credential profile (never a key, token or password)")
	cmd.Flags().StringSlice(adapter.RegionFlag, nil, "region the instance is in; repeatable")
	cmd.Flags().String("name", "", "human-chosen card name; defaults to the instance's Name tag")
	cmd.Flags().String(adoptExistingFlag, "", "initialize the scope of one existing scopeless card instead of creating a card")
	cmd.RunE = func(c *cobra.Command, args []string) error { return runAdopt(c, deps, args) }
	return cmd
}

// runAdopt performs one adoption. Every gate runs before the single write and
// a refusal reaches neither the provider nor the sink.
func runAdopt(c *cobra.Command, deps AdoptDeps, args []string) error {
	refuse := func(code, message, fix string) error {
		return &verbError{name: adoptName, err: &refusalError{Code: code, Message: message, Fix: fix}}
	}
	providerID := strings.TrimSpace(args[0])
	if providerID == "" {
		return refuse("empty_provider_id", "adopt needs a provider id", adoptUsage)
	}
	account, err := c.Flags().GetString(adapter.AccountFlag)
	if err != nil {
		return &verbError{name: adoptName, err: err}
	}
	regions, err := c.Flags().GetStringSlice(adapter.RegionFlag)
	if err != nil {
		return &verbError{name: adoptName, err: err}
	}
	override, err := c.Flags().GetString("name")
	if err != nil {
		return &verbError{name: adoptName, err: err}
	}
	existing, err := c.Flags().GetString(adoptExistingFlag)
	if err != nil {
		return &verbError{name: adoptName, err: err}
	}
	if strings.TrimSpace(existing) != "" && strings.TrimSpace(override) != "" {
		return refuse(adoptNameWithExistingCode,
			"--name cannot be combined with --existing; a legacy card keeps its name",
			"run 'james adopt --existing <card-id>' without --name, or create a new card to rename it")
	}

	// The account is resolved once: --account wins, then the store config's aws
	// entry, then "default". The name gates are the adapter's, so adopt refuses
	// a missing or secret-shaped name with the same code every other verb does,
	// before any card is opened or any process exists.
	root, err := storePath(deps.Store)
	if err != nil {
		return refuse("store_unusable", err.Error(),
			"run 'james init' first, or pass an absolute store path")
	}
	account, err = resolveAccount(root, account, adoptProvider)
	if err != nil {
		return err
	}
	// JMS-78 (E-2): the written card records the account and region this one
	// read runs with, so the scope is pinned here — before the read and before
	// any write. A read that names no single region cannot become a truthful
	// scope, so it is refused rather than guessed.
	account = strings.TrimSpace(account)
	scopeRegion, code, message, fix := adoptScope(account, regions)
	if code != "" {
		return refuse(code, message, fix)
	}
	if err := adapter.Validate(adapter.ObserveOp, adapter.Options{
		Account: account, Regions: regions, How: adoptSource(providerID),
	}); err != nil {
		return adoptError(err)
	}
	machinesDir := filepath.Join(root, ids.MachinesDir)
	if err := checkMachinesDir(machinesDir); err != nil {
		return refuse("store_unusable", err.Error(), "run 'james init' to create the store")
	}
	cards, _, err := readStore(ReadDeps{Store: dirReadStore{root: root}})
	if err != nil {
		return refuse("store_unusable", "adopt cannot read the store: "+err.Error(),
			"run 'james init' first, or make the ~/.james store readable, then adopt again")
	}

	// --existing initializes the scope of one legacy card exactly once. Every
	// refusal below runs before the provider is called, so a refused call
	// touches neither the provider nor the store. The positional provider id
	// stays the object of the single read; the flag only names the card.
	existingID := strings.TrimSpace(existing)
	var target *listCardRecord
	if existingID != "" {
		record, found := adoptExistingRecord(cards, existingID)
		if !found {
			return refuse(adoptExistingMissingCode,
				"no card with id "+existingID+" exists in the store",
				"pass the card id or file stem shown by 'james list', then run 'james adopt' again")
		}
		if record.card.Scope != nil {
			return refuse(adoptScopeSetCode,
				"card "+record.card.ID+" already records a scope; a scope is written once and never rewritten",
				"run 'james show "+record.card.ID+"' to read the card it already carries")
		}
		if got := strings.TrimSpace(record.card.Observed.ProviderID); got != providerID {
			return refuse(adoptProviderMismatchCode,
				"card "+record.card.ID+" observes provider id "+got+", not the one asked for",
				"pass the provider id the card observes, or adopt the instance as a new card")
		}
		target = &record
	} else if owner, found := adoptOwner(cards, providerID); found {
		// The overwrite guard runs first and costs no provider call: a card
		// that already carries the id is the answer, and adopting it again
		// must not even read the machine (R21.3).
		return refuse(adoptAdoptedCode,
			"provider id is already card "+owner.card.ID+"; adopt never overwrites a card",
			"run 'james show "+owner.card.ID+"' to read it, or 'james sync' to refresh it")
	}

	read := deps.Read
	if read == nil {
		read = awsAdoptReader(deps.Runner, account, regions)
	}
	facts, err := read(providerID)
	if err != nil {
		return adoptError(err)
	}
	// A read that answers for another instance is not this instance's card.
	if got := strings.TrimSpace(facts.Facts["provider_id"]); got != providerID {
		return refuse(adoptReadMismatchCode,
			"the provider read did not return the instance that was asked for",
			"check the provider id and the region, then run 'james adopt' again")
	}
	if strings.TrimSpace(facts.How) == "" {
		return refuse("read_failed", "the provider read recorded no source command",
			"run 'james adopt' again; an observation without a source is refused")
	}
	if strings.TrimSpace(facts.Facts["state"]) == "destroyed" {
		return refuse(adoptTerminatedCode,
			"the instance is already terminated, so there is nothing to adopt",
			"run 'james sync' to see the machine's last state; a terminated machine has no cost to reclaim")
	}

	// Existing mode writes the scope and one change entry, nothing else: the
	// card is not a second adoption, so the owner/name/slug guards above are
	// skipped and declared/observed/identity stay exactly as read. The write
	// keeps the Markdown body and replaces the file atomically through
	// writeCard, the same sink `set` uses.
	if target != nil {
		card := target.card
		card.Scope = scopeFor(account, scopeRegion)
		card.ChangeLog = append(append([]model.Change{}, target.card.ChangeLog...),
			model.Change{Field: "scope", Verb: "adopt", How: facts.How})
		data, err := renderAdoptCard(card)
		if err != nil {
			return refuse("render_failed", err.Error(),
				"fix the card content and run 'james adopt --existing <card-id>' again")
		}
		data = append(data, target.body...)
		path := filepath.Join(root, filepath.FromSlash(target.name))
		if err := writeCard(path, data); err != nil {
			return refuse("write_failed", err.Error(),
				"check the card is a writable regular file and run 'james adopt --existing <card-id>' again")
		}
		fmt.Fprintf(c.OutOrStdout(), "adopt: initialized scope on %s (id %s, account %s, region %s, how: %s)\n",
			path, card.ID, card.Scope.Account, card.Scope.Region, facts.How)
		return nil
	}

	name, code, message, fix := adoptNameFor(override, facts.NameTag)
	if code != "" {
		return refuse(code, message, fix)
	}
	slug := model.Slug(name)
	if slug == "" {
		if strings.TrimSpace(override) != "" {
			return refuse(adoptEmptyNameCode, "--name has no filename-safe characters",
				"pass a --name with at least one letter or digit")
		}
		return refuse(adoptEmptyNameCode, "the instance's Name tag has no filename-safe characters",
			"give the instance a Name tag with at least one letter or digit, then run 'james adopt' again")
	}
	if holder, found := adoptNameHolder(cards, slug); found {
		return refuse(adoptNameTakenCode,
			"card "+holder.card.ID+" already uses that name; adopt never suffixes a name",
			"change the instance's Name tag, or pass --name with a different name")
	}

	card := model.Card{
		ID:        slug,
		Name:      name,
		Adapter:   adoptProvider,
		Declared:  model.DeclaredFields{RateSource: rateSourceManual},
		Observed:  model.ObservedFields{},
		Scope:     scopeFor(account, scopeRegion),
		ChangeLog: []model.Change{},
	}
	for _, field := range adoptObservedFields() {
		value := strings.TrimSpace(facts.Facts[field])
		if value == "" {
			continue
		}
		setObserved(&card, field, value)
		card.ChangeLog = append(card.ChangeLog, model.Change{
			Field: field, Verb: string(fields.Observe), How: facts.How,
		})
	}
	if card.Observed.ProviderID == "" {
		return refuse(adoptReadMismatchCode,
			"the provider read returned no provider id to record",
			"run 'james adopt' again; a card must name the instance it describes")
	}

	data, err := renderAdoptCard(card)
	if err != nil {
		return refuse("render_failed", err.Error(),
			"try a different Name tag or --name, then run 'james adopt' again")
	}

	path := filepath.Join(machinesDir, slug+ids.FileSuffix)
	sink := deps.Sink
	if sink == nil {
		sink = createNoClobber
	}
	if err := sink(path, data); err != nil {
		return refuse("write_failed", err.Error(),
			"check the store path is writable and run 'james adopt' again")
	}
	fmt.Fprintf(c.OutOrStdout(), "adopt: wrote %s (id %s, provider_id %s, how: %s)\n",
		path, card.ID, card.Observed.ProviderID, facts.How)
	return nil
}

// adoptNameFor picks the card name: --name wins, the instance's Name tag is
// the default, and neither present is a refusal (D8). The returned code is
// empty when a name was chosen.
func adoptNameFor(override, tag string) (name, code, message, fix string) {
	if chose := strings.TrimSpace(override); chose != "" {
		return chose, "", "", ""
	}
	if tagged := strings.TrimSpace(tag); tagged != "" {
		return tagged, "", "", ""
	}
	return "", adoptUntaggedCode,
		"the instance has no Name tag, so adopt has no name to put on the card",
		"add a Name tag to the instance in the console, then run 'james adopt' again; an id-derived name is not used"
}

// adoptScope pins the account/region pair the card's scope records. The read
// is made with the same values, so a card can never claim a location its
// observation did not use (JMS-78, E-2). A read that names no single region —
// none, or several — cannot become a truthful scope, so it is refused before
// the provider is called rather than guessed.
func adoptScope(account string, regions []string) (region, code, message, fix string) {
	if strings.TrimSpace(account) == "" {
		return "", adoptScopeCode,
			"adopt cannot name the account its read used, so no card was written",
			"pass --account <profile>; the card records the account its observation used"
	}
	if len(regions) != 1 || strings.TrimSpace(regions[0]) == "" {
		return "", adoptScopeCode,
			"adopt needs exactly one --region so the card's scope records where the instance lives",
			"pass one --region <region-id>; a read over no region or several names no single location"
	}
	return strings.TrimSpace(regions[0]), "", "", ""
}

// adoptOwner returns the card that already carries providerID. An empty
// provider_id never matches, so a scaffolded draft cannot block an adoption.
func adoptOwner(cards []listCardRecord, providerID string) (listCardRecord, bool) {
	for _, item := range cards {
		if strings.TrimSpace(item.card.Observed.ProviderID) == "" {
			continue
		}
		if item.card.Observed.ProviderID == providerID {
			return item, true
		}
	}
	return listCardRecord{}, false
}

// adoptExistingRecord returns the card an --existing id names. The card id is
// tried first, then the file stem, so an owner may pass either the id or the
// filename the store shows. A card whose id and stem disagree is still found
// by its id, which is the identity the rest of the verb uses.
func adoptExistingRecord(cards []listCardRecord, id string) (listCardRecord, bool) {
	for _, item := range cards {
		if item.card.ID == id {
			return item, true
		}
	}
	for _, item := range cards {
		stem := strings.TrimSuffix(filepath.Base(item.name), filepath.Ext(item.name))
		if stem == id {
			return item, true
		}
	}
	return listCardRecord{}, false
}

// adoptNameHolder returns the card whose id or file stem is the slug. The id
// is the file stem (validate enforces it), so a card that already uses the
// name is a collision whatever its name field says.
func adoptNameHolder(cards []listCardRecord, slug string) (listCardRecord, bool) {
	for _, item := range cards {
		stem := strings.TrimSuffix(filepath.Base(item.name), filepath.Ext(item.name))
		if item.card.ID == slug || stem == slug {
			return item, true
		}
	}
	return listCardRecord{}, false
}

// adoptObservedFields is the card field order adopt fills, in the order
// model.ObservedFields declares them. Only fields the read actually returned
// are written.
func adoptObservedFields() []string {
	return []string{"state", "address", "size", "specs", "running_build", "provider_id"}
}

// adoptSource names the command in the provider call's options. It is the
// invocation, never a credential; the card records the exact argv the read
// returned, which is the stronger source.
func adoptSource(providerID string) string { return "james adopt " + providerID }

// renderAdoptCard renders one card through model.Card so field spellings have
// one owner: front matter only, delimited exactly as `new` writes it.
func renderAdoptCard(card model.Card) ([]byte, error) {
	front, err := yaml.Marshal(&card)
	if err != nil {
		return nil, fmt.Errorf("render card %q: %w", card.ID, err)
	}
	data := make([]byte, 0, len(front)+8)
	data = append(data, "---\n"...)
	data = append(data, front...)
	data = append(data, "---\n"...)
	return data, nil
}

// adoptError maps a read failure onto the verb's refusal. A provider refusal
// keeps its stable code; a denial and a miss get their own codes; the message
// never echoes provider output, the argv or the provider id (A9.2).
func adoptError(err error) error {
	var own *refusalError
	if errors.As(err, &own) {
		return &verbError{name: adoptName, err: own}
	}
	var refusal adapter.Refusal
	if errors.As(err, &refusal) {
		return &verbError{name: adoptName, err: &refusalError{
			Code: refusal.Code, Message: refusal.Message, Fix: refusal.Fix,
		}}
	}
	switch {
	case errors.Is(err, adapter.ErrDeniedRead):
		return &verbError{name: adoptName, err: &refusalError{
			Code:    "read_denied",
			Message: "the provider refused the read, so no card was written",
			Fix:     "check the AWS profile and the region, then run 'james adopt' again",
		}}
	case errors.Is(err, adapter.ErrInstanceNotFound):
		return &verbError{name: adoptName, err: &refusalError{
			Code:    "instance_not_found",
			Message: "no instance with that provider id is listed in the region(s) read",
			Fix:     "pass the --region the instance is in, or run 'james sync' to rediscover it",
		}}
	}
	var cli adapter.CLIError
	if errors.As(err, &cli) && cli.Code != "" {
		// The refusal carries the provider's own code and message and a fix
		// selected from the cause (JMS-118, R64), so an adoption that cannot
		// succeed is never reported as something to run again.
		if mapped, ok := cli.Refusal(); ok {
			return &verbError{name: adoptName, err: &refusalError{
				Code:    mapped.Code,
				Message: mapped.Message + "; no card was written",
				Fix:     mapped.Fix,
			}}
		}
		return &verbError{name: adoptName, err: &refusalError{
			Code:    cli.Code,
			Message: "the provider read failed, so no card was written",
			Fix:     "check the AWS CLI is installed and signed in for the profile, then run 'james adopt' again",
		}}
	}
	return &verbError{name: adoptName, err: &refusalError{
		Code:    "read_failed",
		Message: "the provider read failed, so no card was written",
		Fix:     "run 'james adopt' again; if it repeats, check the store and the provider read",
	}}
}

// awsAdoptReader is the production read: one describe for exactly providerID
// through adapter.ObserveInstance, which is the readCLI path sync uses. The
// Name tag is taken from the same payload that produced the facts, so one
// read yields one truthful --how and no second provider call exists to
// disagree with it.
func awsAdoptReader(seam runner.Runner, account string, regions []string) adoptReader {
	if seam == nil {
		seam = runner.ExecRunner{}
	}
	return func(providerID string) (adoptFacts, error) {
		recorder := newTagRecorder(seam)
		a, err := adapter.NewAdapterWithRunner(adoptProvider, account, regions, recorder)
		if err != nil {
			return adoptFacts{}, err
		}
		// The exact-id read is an optional adapter capability, declared once
		// in sync.go; an adapter without it cannot answer an adoption.
		scoped, ok := a.(instanceObserver)
		if !ok {
			return adoptFacts{}, &refusalError{
				Code:    "provider_not_adoptable",
				Message: "this adapter cannot read one instance by id",
				Fix:     "adopt reads the aws EC2 instance path with --account default and a --region",
			}
		}
		obs, err := scoped.ObserveInstance(adapter.Options{
			Account: account, Regions: regions, How: adoptSource(providerID),
		}, providerID)
		if err != nil {
			return adoptFacts{}, err
		}
		return adoptFacts{Facts: obs.Facts, How: obs.How, NameTag: recorder.nameTag(providerID)}, nil
	}
}

// tagRecorder is the process seam adopt reads through. It records the parsed
// instance of every describe that answered, so the card's name can come
// through the card facts. It adds no call, changes no result, and parses with
// the same parser the adapter uses. A failed call, a non-zero exit or an
// unreadable payload records nothing: the adapter classifies it.
type tagRecorder struct {
	inner runner.Runner
	seen  map[string]awscli.Instance
}

func newTagRecorder(inner runner.Runner) *tagRecorder {
	return &tagRecorder{inner: inner, seen: make(map[string]awscli.Instance)}
}

func (r *tagRecorder) Run(ctx context.Context, inv runner.Invocation) (runner.Result, error) {
	res, err := r.inner.Run(ctx, inv)
	if err != nil || res.RC != 0 {
		return res, err
	}
	instances, parseErr := awscli.ParseDescribe(res.Stdout)
	if parseErr != nil {
		return res, nil
	}
	for id, instance := range instances {
		if strings.TrimSpace(id) == "" || strings.TrimSpace(instance.Name) == "" {
			continue
		}
		r.seen[id] = instance
	}
	return res, nil
}

// nameTag returns the Name tag recorded for providerID, or "" when the
// instance carried none.
func (r *tagRecorder) nameTag(providerID string) string {
	if instance, ok := r.seen[providerID]; ok {
		return strings.TrimSpace(instance.Name)
	}
	return ""
}
