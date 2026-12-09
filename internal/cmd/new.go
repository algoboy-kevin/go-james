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
		Short: "scaffold one card for a machine; this verb writes only the card file",
		Long: `scaffold one card for a machine; this verb writes only the card file.

The verb has no provider path: it never talks to a cloud and it does not
write outside the store. The card records the adapter, account and region
the machine should live in. The machine itself is obtained on the provider
side by a separate workflow, then recorded on the card with:

    james observe <card> provider_id=<instance-id> --how "<command or API read>"
    james sync

Use 'james adopt <provider-id>' instead if you want the card built from the
instance rather than scaffolded first.`,
		SilenceErrors: true,
		SilenceUsage:  true,
	}
	cmd.Flags().String("adapter", "", "adapter name")
	cmd.Flags().String("spec", "", "offline catalog spec id used to enrich the draft")
	cmd.Flags().String("account", "", "named credential profile the card's scope records (never a key, token or password)")
	cmd.Flags().String("region", catalog.DefaultRegion, "region that sets BOTH the catalog price on the draft AND the card's lifecycle scope")
	cmd.Flags().Bool("dry-run", false, "preview writes without writing")
	cmd.RunE = func(c *cobra.Command, args []string) error {
		adapter, err := c.Flags().GetString("adapter")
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
		region = strings.TrimSpace(region)
		account = strings.TrimSpace(account)
		if len(args) != 1 {
			return newRefuse(newName, "usage",
				"new needs exactly one title", usageNew)
		}
		title := strings.TrimSpace(args[0])
		if title == "" {
			return newRefuse(newName, "empty_title",
				"new needs a non-empty title", usageNew)
		}
		if !isKnownAdapter(adapter) {
			return newRefuse(newName, "unknown_adapter",
				fmt.Sprintf("unknown adapter %q: known adapters are %s", adapter, strings.Join(knownAdapters(), ", ")),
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
		account, err = resolveAccount(root, account, adapter)
		if err != nil {
			return newRefuse(newName, "config_unreadable", err.Error(),
				"check ~/.james/config.yaml, then run 'james new' again")
		}
		if code, message, fix := newScopeRefusal(adapter, account, region); code != "" {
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

		plan, err := ids.Plan(existing, ids.Options{Adapter: adapter, Title: title, Store: root})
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

		data, err := renderCard(plan, title, enriched, scopeFor(account, region))
		if err != nil {
			return newRefuse(newName, "render_failed", err.Error(),
				"try a different title and run 'james new' again")
		}

		if dryRun {
			fmt.Fprintf(c.OutOrStdout(), "new: would write %s (id %s)\n", plan.Path, plan.ID)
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

// renderCard renders one card through model.Card so field spellings have one
// owner. With no enriched map (the default), declared and observed stay empty
// and the change log starts empty — the original behaviour. A catalog spec
// fills only the fields the catalog owns; every fact still comes from local
// data, so this function performs no I/O. scope is the creation-time scope
// block (nil when the draft has no location to record).
func renderCard(plan ids.Result, title string, enriched map[string]string, scope *model.Scope) ([]byte, error) {
	card := model.Card{
		ID:        plan.ID,
		Name:      title,
		Adapter:   plan.Adapter,
		Declared:  model.DeclaredFields{RateSource: rateSourceManual},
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
	front, err := yaml.Marshal(&card)
	if err != nil {
		return nil, fmt.Errorf("render card %q: %w", plan.ID, err)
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
