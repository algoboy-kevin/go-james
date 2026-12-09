package cmd

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"go.yaml.in/yaml/v3"

	"github.com/algoboy-kevin/go-james/internal/adapter"
	"github.com/algoboy-kevin/go-james/internal/catalog"
	"github.com/algoboy-kevin/go-james/internal/ids"
	"github.com/algoboy-kevin/go-james/internal/model"
)

// newName is the verb name used in envelopes and diagnostics.
const newName = "new"

// secretScopeCode spells the adapter's stable credential refusal code (JMS-85)
// so one code names one refusal across the CLI; new deliberately does not
// import the provider package (it has no provider path).
const (
	regionRequiredCode = "region_required"
	secretScopeCode    = "secret_value_refused"
)

// usageNew is the retry text for argument-level refusals.
const usageNew = `james new --adapter <name> <title>`

// newFlagKeyPointer, newFlagStorageGB and newFlagVolumeType let one `new` call
// carry every input the printed provisioning command needs (R56). Without them
// a fresh card could never print one: key_pointer and the declared disk are
// declared fields, and a declared field has no writer at scaffold time.
//
// newFlagProviderKey, newFlagNetworkGroup and newFlagNetworkSubnet declare the
// provider-side provisioning inputs (R59/S20 §3). They are separate from
// key-pointer on purpose: key_pointer names a LOCAL file and its stem is never
// a provider key name, so the provider identity is declared, never derived.
const (
	newFlagKeyPointer    = "key-pointer"
	newFlagStorageGB     = "storage-gb"
	newFlagVolumeType    = "volume-type"
	newFlagProviderKey   = "provider-key"
	newFlagNetworkGroup  = "network-group"
	newFlagNetworkSubnet = "network-subnet"
)

// imagesFileName is the offline image table inside the store. The catalog
// document cannot carry images (see internal/catalog/images.go), so a store
// declares them in this one file beside catalog.json.
const imagesFileName = "images.json"

// NewNewVerb builds the new command (A10). The sink is the single write
// boundary; it is called at most once and only after every gate passes, so a
// refusal never reaches it. A nil sink makes a write fail with
// sink_unavailable instead of persisting (gate tests only); the real
// registration passes NewFileSink.
//
// The verb takes the store from resolveStore("") and lists the store's
// machine directory at run time, so a caller that keeps every write inside a
// temp directory can build the command with newNewVerbWith instead.
func NewNewVerb(sink NewSink) *cobra.Command {
	return newNewVerbWithCatalog("", listCardNames, sink, "", "")
}

// newNewVerb is the package-local spelling for root registration. The parent
// registers NewNewVerb(NewFileSink()) on the wave branch after this PR
// lands; this card does not edit cmd/james/root.go.
func newNewVerb() *cobra.Command { return NewNewVerb(NewFileSink()) }

// NewSink is the write boundary for the new verb. A nil sink means the verb
// reports the planned write without persisting it.
type NewSink func(NewPlan) error

// NewPlan is the one planned write handed to NewSink.
type NewPlan struct {
	// ID is the card id, e.g. "aws-prod-web-1".
	ID string
	// Path is the absolute target.
	Path string
	// Data is the rendered card, front matter only (no Markdown body).
	Data []byte
}

// NewFileSink returns the real write sink: it publishes plan.Data at
// plan.Path through cmd/james/atomic.go's same-directory temp file, fsync and
// no-clobber writer. It is the boundary the parent registers on root.go.
func NewFileSink() NewSink {
	return func(p NewPlan) error { return createNoClobber(p.Path, p.Data) }
}

// newNewVerbWith splits the store source, the existing-card source and the
// write sink out so a test can keep every path under t.TempDir(). An empty
// store resolves to the fixed ~/.james path at run time.
func newNewVerbWith(store string, list func(string) ([]string, error), sink NewSink) *cobra.Command {
	return newNewVerbWithCatalog(store, list, sink, "", "")
}

// newNewVerbWithCatalog adds the two catalog path seams. An empty seedPath
// means the embedded seed; an empty userPath means <store>/catalog.json. A
// caller with temp files can inject both explicitly. The runner is not a
// parameter: this verb has no provider path at all.
func newNewVerbWithCatalog(store string, list func(string) ([]string, error), sink NewSink, seedPath, userPath string) *cobra.Command {
	cmd := &cobra.Command{
		Use:   newName,
		Short: "scaffold one card for a machine; this verb writes the card file and prints the provider command",
		Long: `scaffold one card for a machine, then print the exact provider command that
would obtain a matching instance.

The verb has no provider path: it never talks to a cloud, it runs no provider
command, and it does not write outside the store. What it prints is an
'aws ec2 run-instances' argv resolved from the card itself - the image for the
card's region and arch, the instance type from size, the key pair from
provider_key, the declared disk, and a james:id tag carrying the card id - so
running it and then 'james sync' proposes adopting that instance into this card
instead of a second card.

key_pointer names a LOCAL key file and is never turned into a provider key
name; provider_key is the provider-side identity the launch attaches. When the
card declares no network group or subnet the block prints a note naming the
provider default instead of choosing one.

An input the card cannot supply prints no command; the output names the input
and the verb that supplies it. The printed command is output only: nothing in
james calls run-instances, and a refusal never reaches the write sink.`,
		SilenceErrors: true,
		SilenceUsage:  true,
	}
	cmd.Flags().String("adapter", "", "adapter name")
	cmd.Flags().String("spec", "", "offline catalog spec id used to enrich the draft")
	cmd.Flags().String("account", "", "named credential profile the card's scope records (never a key, token or password)")
	cmd.Flags().String("region", catalog.DefaultRegion, "region that sets BOTH the catalog price on the draft AND the card's lifecycle scope")
	cmd.Flags().String(newFlagKeyPointer, "", "card-relative path to the private key; it names a LOCAL file only and is never the provider key name")
	cmd.Flags().Int(newFlagStorageGB, 0, "declared disk size in GB for the printed block-device mapping")
	cmd.Flags().String(newFlagVolumeType, "", "declared volume type (gp3, gp2, io1, ...); required with --storage-gb")
	cmd.Flags().String(newFlagProviderKey, "", "provider-side key identity the launch attaches (an EC2 key pair name today); declared, never derived from --key-pointer")
	cmd.Flags().String(newFlagNetworkGroup, "", "provider-side network group the instance joins (a security group id today)")
	cmd.Flags().String(newFlagNetworkSubnet, "", "provider-side subnet the instance launches into")
	cmd.Flags().Bool("dry-run", false, "preview writes without writing")
	cmd.RunE = func(c *cobra.Command, args []string) error {
		adapterName, err := c.Flags().GetString("adapter")
		if err != nil {
			return &verbError{name: newName, err: err}
		}
		dryRun, err := c.Flags().GetBool("dry-run")
		if err != nil {
			return &verbError{name: newName, err: err}
		}
		specID, err := c.Flags().GetString("spec")
		if err != nil {
			return &verbError{name: newName, err: err}
		}
		region, err := c.Flags().GetString("region")
		if err != nil {
			return &verbError{name: newName, err: err}
		}
		account, err := c.Flags().GetString("account")
		if err != nil {
			return &verbError{name: newName, err: err}
		}
		keyPointer, err := c.Flags().GetString(newFlagKeyPointer)
		if err != nil {
			return &verbError{name: newName, err: err}
		}
		storageGB, err := c.Flags().GetInt(newFlagStorageGB)
		if err != nil {
			return &verbError{name: newName, err: err}
		}
		volumeType, err := c.Flags().GetString(newFlagVolumeType)
		if err != nil {
			return &verbError{name: newName, err: err}
		}
		providerKey, err := c.Flags().GetString(newFlagProviderKey)
		if err != nil {
			return &verbError{name: newName, err: err}
		}
		networkGroup, err := c.Flags().GetString(newFlagNetworkGroup)
		if err != nil {
			return &verbError{name: newName, err: err}
		}
		networkSubnet, err := c.Flags().GetString(newFlagNetworkSubnet)
		if err != nil {
			return &verbError{name: newName, err: err}
		}
		region = strings.TrimSpace(region)
		account = strings.TrimSpace(account)
		keyPointer = strings.TrimSpace(keyPointer)
		volumeType = strings.TrimSpace(volumeType)
		providerKey = strings.TrimSpace(providerKey)
		networkGroup = strings.TrimSpace(networkGroup)
		networkSubnet = strings.TrimSpace(networkSubnet)
		// The declared disk is one declaration, not two: a size with no volume
		// type would make the printed command choose a type the card never
		// declared, and a type with no size describes no disk. Both are
		// flag-level refusals, so nothing is written.
		if storageGB < 0 {
			return newRefuse(newName, model.StorageRangeCode,
				"--storage-gb must be a positive whole number of GB",
				"pass --storage-gb with a positive size, or omit it")
		}
		if storageGB > 0 && volumeType == "" {
			return newRefuse(newName, adapter.ProvisionVolumeTypeCode,
				fmt.Sprintf("a declared disk needs storage_gb and volume_type: --storage-gb %d names no volume type", storageGB),
				"pass --volume-type gp3 (or the type you want) with --storage-gb")
		}
		if volumeType != "" && storageGB == 0 {
			return newRefuse(newName, adapter.ProvisionStorageCode,
				fmt.Sprintf("a declared disk needs storage_gb and volume_type: --volume-type %q names no disk size", volumeType),
				"pass --storage-gb <GB> with --volume-type, or omit --volume-type")
		}
		// key_pointer is a declared field: it must name a path a card may keep
		// (model.IsKeyPointerPath), never key contents. It is a LOCAL file, so
		// its stem is not examined: the provider key identity is its own field
		// (provider_key), and no name is ever derived from this spelling
		// (R59.3/S20 §3).
		if keyPointer != "" && !model.IsKeyPointerPath(keyPointer) {
			return newRefuse(newName, model.KeyPointerPathCode,
				"the key pointer is not a relative or ~/ path a card may store",
				"pass --key-pointer keys/<name>.pem (or ~/.ssh/<name>.pem), never key contents")
		}
		// The R23.3 rule reaches these new declared fields too: a provider key
		// name or a network id is a name, never key material or an inline
		// assignment, and `set` already refuses such a value. One predicate,
		// both writers, so the scaffold cannot store what set would reject.
		for _, field := range []struct{ flag, value string }{
			{newFlagProviderKey, providerKey},
			{newFlagNetworkGroup, networkGroup},
			{newFlagNetworkSubnet, networkSubnet},
		} {
			if model.CredentialShaped(field.value) {
				return newRefuse(newName, adapter.SecretValueCode,
					"a credential value is refused in --"+field.flag,
					"pass a name or an id, never a key, token or password")
			}
		}
		if len(args) != 1 {
			return newRefuse(newName, "usage",
				"new needs exactly one title", usageNew)
		}
		title := strings.TrimSpace(args[0])
		if title == "" {
			return newRefuse(newName, "empty_title",
				"new needs a non-empty title", usageNew)
		}
		if !isKnownAdapter(adapterName) {
			return newRefuse(newName, "unknown_adapter",
				fmt.Sprintf("unknown adapter %q: known adapters are %s", adapterName, strings.Join(knownAdapters(), ", ")),
				"use one of: aws, digitalocean")
		}
		root, err := storePath(store)
		if err != nil {
			return newRefuse(newName, "store_unusable", err.Error(),
				"run 'james init' first, or pass an absolute store path")
		}
		// E-2: --account wins, then the store config, then the named default.
		// The RESOLVED value is persisted in the card's creation-only scope, so
		// the operator never retypes it on a billed verb. This is a creation
		// read, not the D-4 fallback that billed verbs are forbidden to use.
		account, err = resolveAccount(root, account, adapterName)
		if err != nil {
			return newRefuse(newName, "config_unreadable", err.Error(),
				"check ~/.james/config.yaml, then run 'james new' again")
		}
		if code, message, fix := newScopeRefusal(adapterName, account, region); code != "" {
			return newRefuse(newName, code, message, fix)
		}
		machinesDir := filepath.Join(root, ids.MachinesDir)
		if err := checkMachinesDir(machinesDir); err != nil {
			return newRefuse(newName, "store_unusable", err.Error(),
				"run 'james init' to create the store")
		}

		// A spec is an offline enrichment, never a provider read. It is
		// resolved before the id plan and the write sink, so a refusal writes
		// nothing. An injected seed/user pair keeps tests in temp dirs.
		var enriched map[string]string
		// specArch is the catalog entry's arch: the card does not store one, so
		// it is the only way the printed command can resolve an image for the
		// card's region AND arch (R56, S19 §2).
		var specArch string
		if specID != "" {
			effectiveUser := userPath
			if effectiveUser == "" {
				effectiveUser = filepath.Join(root, "catalog.json")
			}
			var cat *catalog.Catalog
			var loadErr error
			if seedPath != "" {
				cat, loadErr = catalog.Load(seedPath, effectiveUser)
			} else {
				cat, loadErr = catalog.LoadEmbedded(effectiveUser)
			}
			if loadErr != nil {
				return newRefuse(newName, "catalog_file", loadErr.Error(),
					"run 'james catalog list --json' to inspect the offline catalog")
			}
			entry, ok := cat.Get(specID)
			if !ok {
				return newRefuse(newName, "unknown_spec",
					fmt.Sprintf("unknown spec %q: known specs are %s", specID, strings.Join(cat.KnownIDs(), ", ")),
					"run 'james catalog list' to choose a known spec, or 'james catalog show <spec-id>' for detail")
			}
			specArch = strings.TrimSpace(entry.Arch)
			enriched, err = catalog.Enrich(map[string]string{}, entry, region)
			if err != nil {
				var catalogErr *catalog.Error
				if errors.As(err, &catalogErr) {
					// The library's generic fix line names an older argv; the
					// verb owns the current flags and the error's real spec.
					fix := fmt.Sprintf("run 'james catalog set-price %s --region %s --hourly N' to set a price",
						specID, region)
					return newRefuse(newName, catalogErr.Code, catalogErr.Message, fix)
				}
				return newRefuse(newName, "catalog_enrich_failed", err.Error(),
					"check the spec entry and retry the draft")
			}
		}
		existing, err := list(machinesDir)
		if err != nil {
			return newRefuse(newName, "list_failed", err.Error(),
				"check the store is readable")
		}

		plan, err := ids.Plan(existing, ids.Options{Adapter: adapterName, Title: title, Store: root})
		if err != nil {
			code, message := planCode(err), planMessage(err)
			return newRefuse(newName, code, message, fixFor(code))
		}

		// The plan check and the write are separate: the path must not exist
		// when the writer publishes, and createNoClobber still refuses a file
		// that appears in between.
		if _, err := os.Lstat(plan.Path); err == nil {
			return newRefuse(newName, "path_exists",
				fmt.Sprintf("card %s already exists at %s", plan.ID, plan.Path),
				"choose a different title; a card file is never overwritten")
		} else if !errors.Is(err, fs.ErrNotExist) {
			return newRefuse(newName, "path_unreadable",
				fmt.Sprintf("inspect %s: %v", plan.Path, err),
				"check the card path and permissions, then run 'james new' again")
		}

		declared := model.DeclaredFields{RateSource: rateSourceManual}
		if keyPointer != "" {
			declared.KeyPointer = keyPointer
		}
		if providerKey != "" {
			declared.ProviderKey = providerKey
		}
		if networkGroup != "" {
			declared.NetworkGroup = networkGroup
		}
		if networkSubnet != "" {
			declared.NetworkSubnet = networkSubnet
		}
		if storageGB > 0 {
			declared.StorageGB = storageGB
			declared.VolumeType = volumeType
		}
		card := cardFor(plan, title, enriched, scopeFor(account, region), declared)
		data, err := renderCardModel(card)
		if err != nil {
			return newRefuse(newName, "render_failed", err.Error(),
				"try a different title and run 'james new' again")
		}

		// The provisioning block is resolved from the card this call is about
		// to write, before the write: a card that cannot supply an input still
		// gets scaffolded, but it never reaches the sink with a command that
		// claims more than the card knows. Loading the table reads one local
		// file; no provider is asked and no process exists (R56.3).
		images, err := catalog.LoadImages(filepath.Join(root, imagesFileName))
		if err != nil {
			return newRefuse(newName, "image_table_unreadable", err.Error(),
				"fix or remove "+filepath.Join(root, imagesFileName)+", then run 'james new' again")
		}
		provision := provisionFor(card, specArch, images)

		if dryRun {
			fmt.Fprintf(c.OutOrStdout(), "new: would write %s (id %s)\n", plan.Path, plan.ID)
			printProvisionBlock(c.OutOrStdout(), card, provision)
			return nil
		}
		if sink == nil {
			return newRefuse(newName, "sink_unavailable",
				"the write sink is not wired", "rebuild james with a write sink")
		}
		if err := sink(NewPlan{ID: plan.ID, Path: plan.Path, Data: data}); err != nil {
			return newRefuse(newName, "write_failed", err.Error(),
				"check the store path is writable and run 'james new' again")
		}
		fmt.Fprintf(c.OutOrStdout(), "new: wrote %s (id %s)\n", plan.Path, plan.ID)
		printProvisionBlock(c.OutOrStdout(), card, provision)
		printNewNextStep(c.OutOrStdout(), plan.ID)
		return nil
	}
	return cmd
}

// printNewNextStep prints the real path from a scaffolded card to a machine.
// The verb has no provider path, so it cannot say what happens next; it names
// the shipped verbs that do. 'observe' records the instance id because
// provider_id is an observed field — 'james set' refuses it and points here —
// 'sync' is the read-only comparison, and 'adopt' is the alternative when the
// card should be built from the instance instead of scaffolded first.
func printNewNextStep(w io.Writer, cardID string) {
	fmt.Fprintln(w, "next step: this verb wrote the card file only; no instance was obtained or launched.")
	fmt.Fprintln(w, "  launch/obtain the instance on the provider side, then record it on the card:")
	fmt.Fprintf(w, "    james observe %s provider_id=<instance-id> --how \"<command or API read>\"\n", cardID)
	fmt.Fprintln(w, "    james sync")
	fmt.Fprintln(w, "  or, if you want the card built from the instance instead:")
	fmt.Fprintln(w, "    james adopt <provider-id>")
}

// newScopeRefusal is the creation-time scope gate. It is pure and runs after
// the account is resolved, so a refusal cannot leave a byte behind. The one
// rule that matters here: never write a credential-shaped value into a card.
// An empty member yields a nil scope through scopeFor (UNKNOWN, never guessed).
func newScopeRefusal(adapterName, account, region string) (code, message, fix string) {
	if strings.TrimSpace(region) == "" {
		return regionRequiredCode,
			"new needs the region the card's scope records",
			"pass --region <region-id> or use the catalog default"
	}
	if model.CredentialShaped(account) {
		return secretScopeCode,
			"a credential value is refused as the card's scope account",
			"pass a named profile or context, never a key, token or password"
	}
	if model.CredentialShaped(region) {
		return secretScopeCode,
			"a credential value is refused as the card's scope region",
			"pass a region id such as us-east-1, never a key, token or password"
	}
	return "", "", ""
}

// scopeFor builds the creation-only scope block. Both members must be real
// values: model.Card omits a half-written scope, and a card that cannot say
// where it lives must not pretend, so the pointer is nil rather than partial
// (v1.3.0 W-1).
func scopeFor(account, region string) *model.Scope {
	if account == "" || region == "" {
		return nil
	}
	return &model.Scope{Account: account, Region: region}
}

// knownAdapters is the adapter set the verb accepts. A8's internal/adapter
// contract does not exist yet, so the two adapters in PRD §8 and the README
// table are the local source of truth.
func knownAdapters() []string { return []string{"aws", "digitalocean"} }

// isKnownAdapter reports whether name is a known adapter name.
func isKnownAdapter(name string) bool {
	for _, known := range knownAdapters() {
		if known == name {
			return true
		}
	}
	return false
}

// storePath resolves an empty store to the fixed ~/.james path and requires
// an absolute root so every target can be checked against the store.
func storePath(store string) (string, error) {
	if store == "" {
		resolved, err := resolveStore("")
		if err != nil {
			return "", err
		}
		store = resolved
	}
	if !filepath.IsAbs(store) {
		return "", fmt.Errorf("store %q is not an absolute path", store)
	}
	return filepath.Clean(store), nil
}

// checkMachinesDir refuses a missing or non-directory machine directory so a
// missing `init` is reported as a store refusal, not a write failure.
func checkMachinesDir(dir string) error {
	info, err := os.Lstat(dir)
	switch {
	case err == nil:
		if !info.IsDir() {
			return fmt.Errorf("%s exists but is not a directory (symlinks are refused)", dir)
		}
		return nil
	case errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("machines directory %s does not exist", dir)
	default:
		return fmt.Errorf("inspect %s: %w", dir, err)
	}
}

// listCardNames returns the filenames in one machine directory. It is the
// store-side source of the next free id; a missing directory means no cards
// and the verb has already refused that case.
func listCardNames(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		// A directory is not a card; everything else (file, symlink, device)
		// occupies its name, so it still reserves its id.
		if entry.IsDir() {
			continue
		}
		names = append(names, entry.Name())
	}
	return names, nil
}

// rateSourceManual is the schema's owner-sourced rate source. The shipped
// enum is [api, catalog, manual]; no rate is invented at scaffold time, so a
// fresh card marks the source manual until `set` declares one.
const rateSourceManual = "manual"

// cardFor builds the card model `new` writes, from the id plan, the title, the
// catalog enrichment, the creation-time scope and the declared inputs the
// caller supplied. It is pure: no I/O, no clock. Field spellings have one owner
// (model.Card), so the printed provisioning block and the file on disk are
// resolved from the same values.
func cardFor(plan ids.Result, title string, enriched map[string]string, scope *model.Scope, declared model.DeclaredFields) model.Card {
	if declared.RateSource == "" {
		declared.RateSource = rateSourceManual
	}
	card := model.Card{
		ID:        plan.ID,
		Name:      title,
		Adapter:   plan.Adapter,
		Declared:  declared,
		Observed:  model.ObservedFields{},
		Scope:     scope,
		ChangeLog: []model.Change{},
	}
	if len(enriched) != 0 {
		// provider_id is deliberately not filled: a catalog spec id is not an
		// instance incarnation id. The sync front door skips draft cards with
		// no provider_id, so a spec id here would make the draft look like a
		// real instance and be read by 'james sync'.
		card.Observed.Size = enriched["size"]
		card.Observed.Specs = enriched["specs"]
		if rate := enriched["hourly_rate"]; rate != "" {
			card.Declared.HourlyRate = rate
		}
		if source := enriched["rate_source"]; source != "" {
			card.Declared.RateSource = source
		}
		if how := enriched["how"]; how != "" {
			card.ChangeLog = append(card.ChangeLog, model.Change{
				Field: "size", Verb: "observe", How: how,
			})
		}
	}
	return card
}

// renderCardModel renders one card through model.Card so field spellings have
// one owner: front matter only, delimited exactly as every writer writes it.
func renderCardModel(card model.Card) ([]byte, error) {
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

// planCode and planMessage turn a pure planner refusal into the finding code
// and text the verb prints.
func planCode(err error) string {
	var planErr *ids.Error
	if errors.As(err, &planErr) {
		return planErr.Code
	}
	return "plan_failed"
}

func planMessage(err error) string {
	var planErr *ids.Error
	if errors.As(err, &planErr) {
		return planErr.Message
	}
	return err.Error()
}

// fixFor maps a planner refusal to the exact command a caller must run
// instead. The verb owns this wording; ids only names the code.
func fixFor(code string) string {
	switch code {
	case "empty_title":
		return `pass a title, for example 'james new --adapter aws "prod web"'`
	case "missing_adapter":
		return "pass --adapter aws or --adapter digitalocean"
	case "slug_escape":
		return "choose a title without a path separator"
	case "store_unusable":
		return "run 'james init' first, or pass an absolute store path"
	default:
		return "run 'james new --help' for the usage"
	}
}

// newRefuse is the package's user-facing refusal (A7 exit code 1).
func newRefuse(verb, code, message, fix string) error {
	return &verbError{name: verb, err: &refusalError{Code: code, Message: message, Fix: fix}}
}

// provisionGap is one input the drafted card cannot supply, and the verb (or
// the file) that supplies it. R56.1/R56.4 require the refusal to name both.
type provisionGap struct {
	Field  string
	Supply string
}

// provisionBlock is what `new` prints after the card line: the resolved command,
// the inputs it could not resolve, or the reason this adapter prints none. It is
// output only: nothing here calls a provider, and Command is an argv an operator
// runs, never one james runs.
type provisionBlock struct {
	Command []string
	Gaps    []provisionGap
	Blocked string
}

// provisionFor resolves one drafted card into the printed provisioning command
// (R56.1, S19 §1-§2). It reads nothing: the card, the catalog entry's arch and
// the offline image table are the whole input.
//
// Every required input comes from the card or the offline table. Nothing is
// guessed: no subnet, no security group, no key pair taken from the account's
// key list, and no image id invented. A missing input is a gap naming the field
// and the verb that supplies it. The provider key identity is provider_key
// alone: the v1.7.0 derivation from the key_pointer file stem is gone, because
// a local file name is not a provider key pair (R59.3/S20 §3).
func provisionFor(card model.Card, arch string, images *catalog.ImageTable) provisionBlock {
	if provider := strings.ToLower(strings.TrimSpace(card.Adapter)); provider != "aws" {
		return provisionBlock{Blocked: fmt.Sprintf(
			"adapter %s has no printed command in this build; the printed command is 'aws ec2 run-instances'", card.Adapter)}
	}

	account, region := "", ""
	if card.Scope != nil {
		account = strings.TrimSpace(card.Scope.Account)
		region = strings.TrimSpace(card.Scope.Region)
	}
	var gaps []provisionGap
	if region == "" {
		gaps = append(gaps, provisionGap{"region", "james new --region <region-id>"})
	}
	if account == "" {
		gaps = append(gaps, provisionGap{"account", "james new --account <profile>"})
	}
	if strings.TrimSpace(card.Observed.Size) == "" {
		gaps = append(gaps, provisionGap{"size", "james new --spec <spec-id> (an id from the offline catalog)"})
	}
	keyName := strings.TrimSpace(card.Declared.ProviderKey)
	if keyName == "" {
		// The provider-side key is declared, never derived: a card whose only
		// key fact is a local pointer gets no command and a fix that writes the
		// field the command actually consumes (R59.3).
		gaps = append(gaps, provisionGap{"provider_key", "james set " + card.ID + " provider_key=<provider key pair name>"})
	}
	// key_pointer stays a launch input (R56.4): the printed block describes a
	// machine the owner can then reach, and the local key is what ssh uses.
	if strings.TrimSpace(card.Declared.KeyPointer) == "" {
		gaps = append(gaps, provisionGap{"key_pointer", "james set " + card.ID + " key_pointer=<path to the private key>"})
	}
	if card.Declared.StorageGB > 0 && strings.TrimSpace(card.Declared.VolumeType) == "" {
		gaps = append(gaps, provisionGap{"volume_type", "james set " + card.ID + " volume_type=<gp3|gp2|io1|...>"})
	}
	if card.Declared.StorageGB <= 0 && strings.TrimSpace(card.Declared.VolumeType) != "" {
		gaps = append(gaps, provisionGap{"storage_gb", "james set " + card.ID + " storage_gb=<GB>"})
	}

	// The image is resolved for the card's region AND arch. The arch comes from
	// the catalog spec the card was enriched from; a card with no spec has no
	// arch, and a table miss is a refusal, never a made-up AMI.
	image, key := "", catalog.ImageKey(card.Adapter, region, arch)
	switch {
	case strings.TrimSpace(arch) == "":
		gaps = append(gaps, provisionGap{"image", "the card records no arch: james new --spec <spec-id> so the image can be resolved for the arch"})
	case region == "":
		gaps = append(gaps, provisionGap{"image", "the card records no region: james new --region <region-id> so the image can be resolved for it"})
	default:
		if images != nil {
			image, _ = images.Resolve(card.Adapter, region, arch)
		}
		if image == "" {
			gaps = append(gaps, provisionGap{"image for " + key,
				`run 'james catalog set-image --region ` + region + ` --arch ` + arch +
					` --ami <image-id> --how "<command that established it>"'; this build reads no DescribeImages`})
		} else if !adapter.ValidImageID(image) {
			gaps = append(gaps, provisionGap{"image for " + key,
				"re-record it with 'james catalog set-image --ami <image-id> --how \"<command>\"': the stored value is not an AMI id"})
			image = ""
		}
	}
	if len(gaps) != 0 {
		return provisionBlock{Gaps: gaps}
	}

	argv, err := adapter.ProvisionArgv(adapter.ProvisionRequest{
		Provider:     card.Adapter,
		Account:      account,
		Region:       region,
		ImageID:      image,
		InstanceType: card.Observed.Size,
		KeyName:      keyName,
		CardID:       card.ID,
		CardName:     card.Name,
		StorageGB:    card.Declared.StorageGB,
		VolumeType:   card.Declared.VolumeType,
		// A subnet and a security group are deliberately absent: the card
		// declares neither, and S19 §5 makes an undeclared one omitted so the
		// provider default applies rather than a guess.
	})
	if err != nil {
		var refusal adapter.Refusal
		if errors.As(err, &refusal) {
			return provisionBlock{Gaps: []provisionGap{{refusal.Field, refusal.Fix}}}
		}
		return provisionBlock{Gaps: []provisionGap{{"command", err.Error()}}}
	}
	return provisionBlock{Command: argv}
}

// printProvisionBlock prints the resolved command as one copy-pasteable block,
// or names every input the card cannot supply. It is output only (R56.3).
func printProvisionBlock(w io.Writer, card model.Card, plan provisionBlock) {
	if plan.Blocked != "" {
		fmt.Fprintf(w, "provision: no command printed for %s: %s\n", card.ID, plan.Blocked)
		return
	}
	if len(plan.Command) == 0 {
		fmt.Fprintln(w, "provision: no command printed; the card cannot resolve these inputs yet:")
		for _, gap := range plan.Gaps {
			fmt.Fprintf(w, "  missing: %s\n", gap.Field)
			fmt.Fprintf(w, "  supply:  %s\n", gap.Supply)
		}
		return
	}
	fmt.Fprintln(w, "provision: run this to obtain the instance; james launched nothing:")
	for _, line := range strings.Split(adapter.FormatProvisionCommand(plan.Command), "\n") {
		fmt.Fprintf(w, "    %s\n", line)
	}
	if card.Declared.StorageGB > 0 {
		fmt.Fprintf(w, "  note: the block-device mapping names %s as the root device; adjust it if your image differs.\n",
			adapter.RootDeviceName)
	}
	for _, note := range networkDefaultNotes(card) {
		fmt.Fprintf(w, "  %s\n", note)
	}
	fmt.Fprintf(w, "  then: james sync  (it proposes adopting an instance tagged %s=%s into this card)\n",
		adapter.CardTagKey, card.ID)
}

// networkDefaultNotes states the network defaults the printed command relies on
// when the card declares no network placement (R59.4). An undeclared input is
// never guessed: the command omits it, and the operator is told which default
// the account's provider will apply. One note per undeclared field, in a stable
// order, so a card that declares both gets none.
func networkDefaultNotes(card model.Card) []string {
	var notes []string
	if strings.TrimSpace(card.Declared.NetworkGroup) == "" {
		notes = append(notes, "note: network_group is unset on this card, so the command names no network group; the account's default security group applies.")
	}
	if strings.TrimSpace(card.Declared.NetworkSubnet) == "" {
		notes = append(notes, "note: network_subnet is unset on this card, so the command names no subnet; the account's default VPC subnet applies.")
	}
	return notes
}
