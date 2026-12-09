// File documented_cli_test.go: JMS-84 — the invocations the documents spell.
//
// v1.2.1 shipped README/PRD spellings that no test executed: every earlier
// fixture passed `machines/<file>.yaml` plus an explicit `--how`, so the
// shorter documented forms were never run. This file builds a temp HOME (no
// case can read the real ~/.james), creates the store through the documented
// `james init --yes`, writes two scoped aws cards and one legacy scopeless
// card, then drives the exact argv from README.md's "Command surface" and
// "Invocation notes" (README.md:61-116) and PRD §10 (docs/PRD.md:115-140).
// The provider and the ssh/tunnel process seam are fakes: no cloud read, no
// child process, no real store.
package cmd

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/algoboy-kevin/go-james/internal/adapter"
	"github.com/algoboy-kevin/go-james/internal/model"
	"github.com/algoboy-kevin/go-james/internal/runner"
)

// The fixture's one account and region are the same pair every scoped card
// records in its creation-time scope (v1.3.0 W-1/JMS-79). A billed verb
// documents no --account/--region on the shorter forms, so these values have
// to come from the card itself.
const (
	documentedAccount = "dev-profile"
	documentedRegion  = "test-region-1"
	documentedCard    = "jms-84-box"       // active, aws, scoped
	documentedIdle    = "jms-84-idle"      // stopped, aws, scoped
	documentedLegacy  = "gms-storage1-fit" // aws, no scope (v1.2.1 shape)
	documentedHost    = "203.0.113.10"
	documentedHow     = "aws ec2 describe-instances --profile dev-profile --region test-region-1"
	documentedStamp   = "2026-12-03T09:00:00Z"
)

// documentedRunner is the armed process seam: any ssh/tunnel path that reaches
// the runner fails the case instead of starting a child.
type documentedRunner struct{ calls int }

func (r *documentedRunner) Run(context.Context, runner.Invocation) (runner.Result, error) {
	r.calls++
	return runner.Result{}, errors.New("documented cli test refuses to start a process")
}

// documentedStore is one temp HOME and the fixed store path under it.
type documentedStore struct {
	root string
}

// newDocumentedStore builds the store the documented way and then writes the
// fixture cards into it. HOME is overridden before `init` runs, so every
// default-deps verb resolves this temp directory and nothing else.
func newDocumentedStore(t *testing.T) documentedStore {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	s := documentedStore{root: filepath.Join(home, ".james")}

	setupRoot, _ := newDocumentedRoot(t, s.root, &testAdapter{facts: testFacts()})
	out, err := runCommand(setupRoot, "init", "--yes")
	if code := ExitCode(err); code != ExitOK {
		t.Fatalf("documented `james init --yes`: exit %d, output %q, err %v", code, out, err)
	}
	if _, err := os.Stat(filepath.Join(s.root, "config.yaml")); err != nil {
		t.Fatalf("init did not create config.yaml under the temp HOME: %v", err)
	}

	machines := filepath.Join(s.root, "machines")
	for _, item := range []struct {
		id    string
		state string
		id2   string
		scope bool
	}{
		{documentedCard, "active", "i-0123456789abcdef0", true},
		{documentedIdle, "stopped", "i-0123456789abcdef1", true},
		{documentedLegacy, "active", "i-0123456789abcdef2", false},
	} {
		card := model.Card{
			ID:      item.id,
			Name:    item.id,
			Adapter: "aws",
			Declared: model.DeclaredFields{
				RateSource: "manual",
			},
			Observed: model.ObservedFields{
				State: item.state, Address: documentedHost, Size: "t3.micro",
				Specs: "2 vCPU / 1 GiB", ProviderID: item.id2,
			},
			ChangeLog: []model.Change{{
				Field: "state", Verb: "observe", How: documentedHow, At: documentedStamp,
			}},
		}
		if item.scope {
			card.Scope = &model.Scope{Account: documentedAccount, Region: documentedRegion}
		}
		writeCardFile(t, filepath.Join(machines, item.id+".yaml"), card, "documented cli fixture\n")
	}
	return s
}

// newDocumentedRoot is the shipped command tree with only the two side-effect
// seams replaced: the provider factory returns the recording fake, and the
// ssh/tunnel runner refuses to start a child. Every other verb keeps its
// production constructor and resolves the temp HOME. The surface test below
// proves this tree still carries the same verbs and flags as NewRootCmd, so a
// documented invocation is never exercised against an invented command.
func newDocumentedRoot(t *testing.T, storeRoot string, a *testAdapter) (*cobra.Command, *documentedRunner) {
	t.Helper()
	refuse := &documentedRunner{}
	action := ActionDeps{
		Store: dirStore{root: storeRoot},
		Sink:  &fileSink{root: storeRoot},
		NewAdapter: func(name, account string, regions []string) (adapter.Adapter, error) {
			if name != "aws" {
				t.Fatalf("documented invocation asked for adapter %q; the fixture cards are aws", name)
			}
			return a, nil
		},
		At:   documentedStamp,
		Root: storeRoot,
	}
	syncDeps := SyncDeps{
		Store:      dirSyncStore{root: storeRoot},
		NewAdapter: action.NewAdapter,
		StoreRoot:  storeRoot,
		Runner:     refuse,
	}

	root := &cobra.Command{
		Use:           "james",
		Short:         "james - a file-backed ledger for cloud machines",
		SilenceErrors: true,
		SilenceUsage:  true,
	}
	root.PersistentFlags().Bool(strictPricesFlag, false, "withhold every fixture-backed price as ? (same as JAMES_PRICE_STRICT=1)")
	root.AddCommand(
		NewAdaptersVerb(defaultAdaptersDeps()),
		NewInitVerb(),
		NewNewVerb(NewFileSink()),
		NewCheckVerb(CheckDeps{}),
		NewDoctorVerb(ReadDeps{}),
		NewExportVerb(ExportDeps{}),
		NewListVerb(ReadDeps{}),
		NewNextVerb(ReadDeps{}),
		NewObserveVerb(NewFileObserveSink()),
		NewSetVerb(),
		NewShowVerbWithRunner(ReadDeps{}, refuse),
		NewSyncVerb(syncDeps),
		newDestroyVerbWith(action),
		newSSHVerbWith(refuse),
		newTunnelVerbWith(refuse),
		NewStartVerb(action),
		NewStopVerb(action),
		NewStatusVerbWithRunner(ReadDeps{}, refuse),
		NewValidateVerb(),
		newVersionCmd(),
		NewAdoptVerb(),
		NewImportOpsVerb(),
		NewCatalogVerb(),
		newPlanVerbWith(action),
		NewPreflightVerb(PreflightDeps{Store: dirReadStore{root: storeRoot}, Prober: &preflightProber{}}),
	)
	root.InitDefaultHelpFlag()
	root.InitDefaultHelpCmd()
	root.InitDefaultCompletionCmd()
	return root, refuse
}

// documentedInvocation is one documented argv. `command` is the JSON envelope
// command for a --json case; `want` is one substring the text path must print.
// `writes` marks the documented invocations that persist a card, the catalog
// overlay or an observation; every other case must leave the store
// byte-identical.
type documentedInvocation struct {
	name    string
	args    []string
	command string
	want    string
	writes  bool
	billed  bool
	verify  func(t *testing.T, store documentedStore)
}

// TestDocumentedInvocationsRunFromTempStore is JMS-84's acceptance: each argv
// below is spelled the way README.md:61-116 / docs/PRD.md:115-140 spell it —
// card by stem or id, no machines/...yaml crutch where the document names a
// card, no explicit --how on an aws card, no --account/--region on a billed
// verb whose card carries its scope — and every one exits 0 against a temp
// store with a fake provider and a refusing process seam.
func TestDocumentedInvocationsRunFromTempStore(t *testing.T) {
	cardPath := func(s documentedStore, id string) string {
		return filepath.Join(s.root, "machines", id+".yaml")
	}
	cases := []documentedInvocation{
		// README "Enable ...": james init --yes; james list --json
		{name: "init --yes", args: []string{"init", "--yes"}},
		{name: "list --json", args: []string{"list", "--json"}, command: "list"},
		{name: "list", args: []string{"list"}, want: "card " + documentedCard},
		// README list flags: --adapter, --state, plus the v1.3 scope/stale set.
		{name: "list --state active --json", args: []string{"list", "--state", "active", "--json"}, command: "list"},
		{name: "list --adapter aws --json", args: []string{"list", "--adapter", "aws", "--json"}, command: "list"},
		{
			name:    "list --account --region --json",
			args:    []string{"list", "--account", documentedAccount, "--region", documentedRegion, "--json"},
			command: "list",
		},
		{name: "list --stale --json", args: []string{"list", "--stale", "--json"}, command: "list"},
		// README note: show/observe are looser and accept a file name, stem or id.
		{name: "show <stem> --json", args: []string{"show", documentedCard, "--json"}, command: "show"},
		{name: "show <id>", args: []string{"show", documentedLegacy}, want: "id: " + documentedLegacy},
		{
			name:    "show <file name> --json",
			args:    []string{"show", "machines/" + documentedCard + ".yaml", "--json"},
			command: "show",
		},
		{name: "show <stem> --body", args: []string{"show", documentedCard, "--body"}, want: "documented cli fixture"},
		{
			name: "show <stem> --section declared",
			args: []string{"show", documentedCard, "--section", "declared"},
			want: "purpose:",
		},
		// README/PRD read verbs with --json.
		{name: "status --json", args: []string{"status", "--json"}, command: "status"},
		{name: "status --adapter aws --json", args: []string{"status", "--adapter", "aws", "--json"}, command: "status"},
		{
			name:    "status --by-card --json --card <id>",
			args:    []string{"status", "--by-card", "--json", "--card", documentedCard},
			command: "status by-card",
		},
		{name: "next --json", args: []string{"next", "--json"}, command: "next"},
		{name: "check --json", args: []string{"check", "--json"}, command: "check"},
		{name: "doctor --json", args: []string{"doctor", "--json"}, command: "doctor"},
		{name: "adapters --json", args: []string{"adapters", "--json"}, command: "adapters"},
		{name: "version --json", args: []string{"version", "--json"}, command: "version"},
		// PRD §10: james set <path> <field>=<value>
		{name: "validate <path>", args: []string{"validate", ""}, want: "no findings"}, // path filled below
		{
			name:   "set <path> purpose=...",
			args:   []string{"set", "machines/" + documentedCard + ".yaml", "purpose=documented cli"},
			want:   "set: ",
			writes: true,
			verify: func(t *testing.T, s documentedStore) {
				t.Helper()
				data, err := os.ReadFile(cardPath(s, documentedCard))
				if err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(string(data), "purpose: documented cli") {
					t.Fatalf("documented `set` did not write purpose: %s", data)
				}
			},
		},
		// PRD §10: james observe <card> <field>=<value> --how <text>
		{
			name:   "observe <stem> <field>=<value> --how <text>",
			args:   []string{"observe", documentedCard, "address=203.0.113.77", "--how", "aws ec2 describe-instances"},
			want:   "observe: ",
			writes: true,
			verify: func(t *testing.T, s documentedStore) {
				t.Helper()
				data, err := os.ReadFile(cardPath(s, documentedCard))
				if err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(string(data), "address: 203.0.113.77") {
					t.Fatalf("documented `observe` did not write the observed address: %s", data)
				}
			},
		},
		// PRD §10: james new --adapter <adapter> [--account <profile>] [--region <id>] <title>
		{
			name:   "new --adapter aws --region --account <title>",
			args:   []string{"new", "--adapter", "aws", "--region", documentedRegion, "--account", documentedAccount, "Documented Draft"},
			want:   "new: wrote",
			writes: true,
			verify: func(t *testing.T, s documentedStore) {
				t.Helper()
				entries, err := os.ReadDir(filepath.Join(s.root, "machines"))
				if err != nil {
					t.Fatal(err)
				}
				found := false
				for _, entry := range entries {
					if strings.Contains(entry.Name(), "documented-draft") {
						found = true
					}
				}
				if !found {
					t.Fatalf("documented `new` wrote no draft under machines/: %v", entries)
				}
			},
		},
		// README invocation notes: catalog list/show take --json; set-price is
		// text-only with --region/--hourly.
		{name: "catalog list --json", args: []string{"catalog", "list", "--json"}, command: "catalog list"},
		{name: "catalog show t3.micro --json", args: []string{"catalog", "show", "t3.micro", "--json"}, command: "catalog show"},
		{
			name:   "catalog set-price <spec> --region --hourly",
			args:   []string{"catalog", "set-price", "t3.micro", "--region", documentedRegion, "--hourly", "0.02"},
			want:   "set-price: wrote user overlay",
			writes: true,
		},
		// README note: the documented plan step is `james stop <card> --region
		// <id>`; PRD §10 also spells `james start <card>` and `james destroy
		// <card>`. None of them passes --account: the card's scope supplies it.
		{name: "plan stop <card> --json", args: []string{"plan", "stop", documentedCard, "--json"}, command: "plan", billed: true},
		{name: "stop <card> --region <id>", args: []string{"stop", documentedCard, "--region", documentedRegion}, want: "0 files written", billed: true},
		{name: "start <card>", args: []string{"start", documentedIdle}, want: "0 files written", billed: true},
		{name: "destroy <card>", args: []string{"destroy", documentedCard}, want: "0 files written", billed: true},
		// PRD §10: james ssh <host> [command], james tunnel <host> --local <spec>.
		{name: "ssh <host> --print", args: []string{"ssh", documentedHost, "--print"}, want: "ssh -o"},
		{name: "ssh <host> <command> --print", args: []string{"ssh", documentedHost, "uptime", "--print"}, want: "ssh -o"},
		{
			name: "tunnel <host> --local <spec> --print",
			args: []string{"tunnel", documentedHost, "--local", "18080:localhost:80", "--print"},
			want: "-N -L 18080:localhost:80",
		},
		// README table: sync is a read verb with --json; its note says an AWS
		// read still names --region. The fake provider accepts the read, so no
		// aws CLI runs.
		{
			name:    "sync --region <id> --json",
			args:    []string{"sync", "--region", documentedRegion, "--json"},
			command: "sync",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := newDocumentedStore(t)
			args := append([]string(nil), tc.args...)
			for i := range args {
				if args[i] == "" {
					args[i] = cardPath(store, documentedCard)
				}
			}
			a := &testAdapter{facts: testFacts()}
			root, refuse := newDocumentedRoot(t, store.root, a)
			before := documentedSnapshot(t, store.root)

			out, err := runCommand(root, args...)
			if code := ExitCode(err); code != ExitOK {
				t.Fatalf("james %s: exit %d, want 0\noutput: %q\nerror: %v",
					strings.Join(args, " "), code, out, err)
			}
			if tc.command != "" {
				assertOneEnvelope(t, out, tc.command)
			} else if tc.want != "" && !strings.Contains(out, tc.want) {
				t.Fatalf("james %s output %q does not contain %q", strings.Join(args, " "), out, tc.want)
			}
			if tc.billed {
				if !strings.Contains(out, `"plan_id":"`) && planIDPattern.FindString(out) == "" {
					t.Fatalf("billed argv %q printed no plan id: %q", strings.Join(args, " "), out)
				}
				if a.writes != 0 {
					t.Fatalf("billed argv %q billed the provider %d time(s) while only printing a plan", strings.Join(args, " "), a.writes)
				}
				if a.reads == 0 {
					t.Fatalf("billed argv %q made no provider read; the plan has no observation", strings.Join(args, " "))
				}
			}
			if refuse.calls != 0 {
				t.Fatalf("argv %q reached the process seam %d time(s); --print must start nothing", strings.Join(args, " "), refuse.calls)
			}
			after := documentedSnapshot(t, store.root)
			if tc.writes {
				if reflect.DeepEqual(before, after) {
					t.Fatalf("argv %q is documented to write, but the store is byte-identical", strings.Join(args, " "))
				}
			} else if !reflect.DeepEqual(before, after) {
				t.Fatalf("argv %q changed the store: before %v, after %v", strings.Join(args, " "), before, after)
			}
			if tc.verify != nil {
				tc.verify(t, store)
			}
		})
	}
}

// TestDocumentedInvocationMissingCardFails is the discrimination case: the
// same documented `show` spelling pointed at a card the fixture does not
// create must fail, so the table above cannot be passing vacuously.
func TestDocumentedInvocationMissingCardFails(t *testing.T) {
	const missing = "jms-84-not-a-card"

	run := func(t *testing.T, ref string) (string, int) {
		t.Helper()
		store := newDocumentedStore(t)
		root, refuse := newDocumentedRoot(t, store.root, &testAdapter{facts: testFacts()})
		before := documentedSnapshot(t, store.root)
		out, err := runCommand(root, "show", ref, "--json")
		code := ExitCode(err)
		if refuse.calls != 0 {
			t.Fatalf("show reached the process seam %d time(s)", refuse.calls)
		}
		if after := documentedSnapshot(t, store.root); !reflect.DeepEqual(before, after) {
			t.Fatalf("show changed the store: before %v, after %v", before, after)
		}
		return out, code
	}

	out, code := run(t, missing)
	if code == ExitOK {
		t.Fatalf("show %q exited 0 against a store that does not hold it: %q", missing, out)
	}
	if code != ExitFindings {
		t.Fatalf("show %q exit = %d, want %d (a finding, not a usage error)", missing, code, ExitFindings)
	}
	if !strings.Contains(out, "unresolved_ref") || !strings.Contains(out, `"ok":false`) {
		t.Fatalf("show %q output %q does not name the unresolved reference", missing, out)
	}

	// The same argv against the fixture card succeeds: the case keys on the
	// reference, not on `show` being broken for everyone.
	okOut, okCode := run(t, documentedCard)
	if okCode != ExitOK {
		t.Fatalf("show %q exit = %d, want 0: %q", documentedCard, okCode, okOut)
	}
}

// TestDocumentedRootMatchesShippedSurface keeps the test tree honest: same
// verbs and same flags as NewRootCmd, descendant by descendant. A new verb or
// flag the documents do not cover fails here instead of silently escaping the
// documented-CLI test.
func TestDocumentedRootMatchesShippedSurface(t *testing.T) {
	want := documentedCommandSurface(NewRootCmd(nil, nil))
	documentedCmd, _ := newDocumentedRoot(t, t.TempDir(), &testAdapter{facts: testFacts()})
	got := documentedCommandSurface(documentedCmd)

	var missing, extra []string
	for key := range want {
		if _, ok := got[key]; !ok {
			missing = append(missing, key)
		}
	}
	for key := range got {
		if _, ok := want[key]; !ok {
			extra = append(extra, key)
		}
	}
	sort.Strings(missing)
	sort.Strings(extra)
	if len(missing) != 0 || len(extra) != 0 {
		t.Fatalf("documented test tree and shipped tree disagree; missing %v, extra %v", missing, extra)
	}
	for key, wantFlags := range want {
		if !reflect.DeepEqual(wantFlags, got[key]) {
			t.Fatalf("%s flags = %v in the test tree, %v on the shipped tree", key, got[key], wantFlags)
		}
	}
}

// documentedCommandSurface maps "verb subverb" to its sorted flag names.
func documentedCommandSurface(root *cobra.Command) map[string][]string {
	out := map[string][]string{}
	var walk func(prefix string, cmd *cobra.Command)
	walk = func(prefix string, cmd *cobra.Command) {
		key := strings.TrimSpace(prefix + " " + cmd.Name())
		flags := make([]string, 0, cmd.Flags().NFlag())
		cmd.Flags().VisitAll(func(f *pflag.Flag) { flags = append(flags, f.Name) })
		sort.Strings(flags)
		out[key] = flags
		for _, child := range cmd.Commands() {
			walk(key, child)
		}
	}
	walk("", root)
	return out
}

// documentedSnapshot hashes every file under the store so a case can prove it
// wrote nothing (or, for the documented writers, that it wrote something).
func documentedSnapshot(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		out[filepath.ToSlash(rel)] = fmt.Sprintf("%x", sha256.Sum256(data))
		return nil
	})
	if err != nil {
		t.Fatalf("snapshot store %s: %v", root, err)
	}
	return out
}

// assertOneEnvelope proves a --json invocation printed exactly one schema-1
// success envelope for the command it claims to be.
func assertOneEnvelope(t *testing.T, out, command string) {
	t.Helper()
	line := strings.TrimSuffix(out, "\n")
	if line == "" {
		t.Fatalf("no envelope printed; want one line for command %q", command)
	}
	if strings.Contains(line, "\n") {
		t.Fatalf("output is not exactly one envelope line: %q", out)
	}
	var env struct {
		Schema  int    `json:"schema"`
		Command string `json:"command"`
		OK      bool   `json:"ok"`
	}
	if err := json.Unmarshal([]byte(line), &env); err != nil {
		t.Fatalf("decode envelope %q: %v", line, err)
	}
	if env.Schema != 1 || env.Command != command || !env.OK {
		t.Fatalf("envelope = (schema %d, command %q, ok %v); want (1, %q, true): %s",
			env.Schema, env.Command, env.OK, command, line)
	}
}
