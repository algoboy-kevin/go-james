package cmd

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"go.yaml.in/yaml/v3"

	"github.com/algoboy-kevin/go-james/internal/adapter"
	"github.com/algoboy-kevin/go-james/internal/fields"
	"github.com/algoboy-kevin/go-james/internal/gates"
	"github.com/algoboy-kevin/go-james/internal/ids"
	"github.com/algoboy-kevin/go-james/internal/model"
	"github.com/algoboy-kevin/go-james/internal/output"
	cardstore "github.com/algoboy-kevin/go-james/internal/store"
	"github.com/algoboy-kevin/go-james/internal/yamlio"
)

// setName is the verb name used in envelopes and diagnostics.
const setName = "set"

// scopeImmutableCode refuses every scope assignment: scope is written once by
// the verb that created the card and never rewritten (v1.3.0 W-1, E-2; JMS-78).
// A legacy card's scope is initialized by `adopt`, never by `set` (JMS-87).
const scopeImmutableCode = "scope_immutable"

// NewSetVerb builds the set command. The ownership gate is internal/fields:
// this file never restates which verb owns a field, and a refusal happens
// before the card is read, so a refused write cannot touch the filesystem.
// It is exported so the root command can register it without a second root
// being built here (the JMS-3/JMS-5 pattern).
func NewSetVerb() *cobra.Command {
	cmd := &cobra.Command{Use: setName, Short: "change one declared field"}
	cmd.Flags().Bool("json", false, "print one versioned JSON envelope")
	cmd.RunE = func(c *cobra.Command, args []string) error {
		jsonFlag, err := c.Flags().GetBool("json")
		if err != nil {
			return &verbError{name: setName, err: err}
		}

		// One refusal path for both surfaces: text uses the shared
		// refusalError, --json uses the shared schema-1 envelope. Both
		// map to exit code 1 through ExitCode/reportError.
		refuse := func(code, message, fix string) error {
			refusal := &refusalError{Code: code, Message: message, Fix: fix}
			if !jsonFlag {
				return &verbError{name: setName, err: refusal}
			}
			line, err := output.BuildEnvelope(setName, false, output.Finding{
				Code: code, Message: message, Fix: fix,
			})
			if err != nil {
				return &verbError{name: setName, err: err}
			}
			fmt.Fprintln(c.OutOrStdout(), string(line))
			return &verbError{name: setName, err: &exitStatus{code: ExitFindings}}
		}

		// refuseAll reports every refused assignment of a batch. One refusal
		// keeps the single-problem shape (a script's existing parse does not
		// change); several are named in one message and, on --json, carried
		// as a findings list beside the first as `error`.
		refuseAll := func(refusals []assignmentRefusal) error {
			if len(refusals) == 1 {
				return refuse(refusals[0].Code, refusals[0].Message, refusals[0].Fix)
			}
			parts := make([]string, 0, len(refusals))
			for _, r := range refusals {
				parts = append(parts, r.Field+": "+r.Message)
			}
			message := fmt.Sprintf("set refused all %d assignments: %s", len(refusals), strings.Join(parts, "; "))
			fix := "fix every assignment named above, then run the batch again; no card was changed"
			if !jsonFlag {
				return &verbError{name: setName, err: &refusalError{Code: refusals[0].Code, Message: message, Fix: fix}}
			}
			findings := make([]output.Finding, 0, len(refusals))
			for _, r := range refusals {
				findings = append(findings, output.Finding{Code: r.Code, Message: r.Field + ": " + r.Message, Fix: r.Fix})
			}
			line, err := output.BuildEnvelope(setName, false,
				output.Finding{Code: refusals[0].Code, Message: message, Fix: fix},
				output.Field{Name: "findings", Value: findings})
			if err != nil {
				return &verbError{name: setName, err: err}
			}
			fmt.Fprintln(c.OutOrStdout(), string(line))
			return &verbError{name: setName, err: &exitStatus{code: ExitFindings}}
		}

		if len(args) < 2 {
			return refuse("usage",
				"set needs one card and at least one <field>=<value> assignment",
				"run 'james set <card> <field>=<value> [<field>=<value> ...]'")
		}
		// The --json surface is frozen to one assignment (card, field, value;
		// internal/output's registry pins one payload shape per verb). A batch
		// is refused on --json rather than silently reshaping v1, and nothing
		// is written; the text surface applies the whole batch.
		if jsonFlag && len(args) > 2 {
			return refuse("usage",
				"set --json reports one assignment: the v1 envelope is frozen to card, field and value",
				"drop --json to apply the batch, or run one --json set call per field")
		}
		// R52/S16 §3: every assignment is parsed before any gate runs, so a
		// malformed batch names the token that is malformed instead of
		// applying the prefix. An empty value clears a watch member (R35.1)
		// or one keyed entry (R38/S9 §4) and is the only accepted empty form;
		// every other field keeps the usage refusal.
		assignments := make([]assignment, 0, len(args)-1)
		for _, arg := range args[1:] {
			name, value, ok := splitAssignment(arg)
			if !ok {
				if cleared, found := watchClear(arg); found {
					name, value, ok = cleared, "", true
				}
				if cleared, found := keyedClear(arg); found {
					name, value, ok = cleared, "", true
				}
			}
			if !ok {
				return refuse("usage",
					fmt.Sprintf("set needs a <field>=<value> assignment, got %q", arg),
					"run 'james set <card> <field>=<value> [<field>=<value> ...]'")
			}
			assignments = append(assignments, assignment{Name: name, Value: value})
		}

		// Every field gate runs before the card is read, for the whole batch:
		// an unknown, derived, scope or foreign field refuses the call and
		// names each offending assignment. Nothing has been written.
		ref := args[0]
		if refusals := gateAssignments(ref, assignments); len(refusals) != 0 {
			return refuseAll(refusals)
		}

		// R49/S14 §2 + R52/S16 §1: the reference resolves against the store
		// root through the one resolver every verb uses, so the same argv
		// works from any working directory and with an id, name, file name,
		// stem or store-relative path. The resolved path is proven to sit
		// inside <root>/machines before either the read or the write.
		root, err := resolveStore("")
		if err != nil {
			return refuse("store_unusable", "set cannot find the store: "+err.Error(),
				"set a home directory, then run 'james set <card> <field>=<value>' again")
		}
		resolved, problem := resolveWriteCard(root, ref)
		if problem != nil {
			return refuse(problem.Code, problem.Message, problem.Fix)
		}
		path := resolved.Path

		data, err := readCard(path)
		if err != nil {
			return refuse("unreadable_card", err.Error(),
				"check the card path and permissions, then run 'james set <card> <field>=<value>' again")
		}

		var card model.Card
		body, strict := yamlio.Decode(ref, data, &card)
		if len(strict) != 0 {
			f := strict[0]
			field := f.Field
			if field == "" {
				field = "front_matter"
			}
			return refuse("invalid_card",
				fmt.Sprintf("%s: %s: %s", field, f.Message, path), f.Fix)
		}

		// R52/S16 §3-4: every assignment is applied to an in-memory copy and
		// every failing assignment is reported. Not one byte is written unless
		// the whole batch applies, and the batch then becomes ONE write with
		// ONE change-log entry naming every field.
		draft := card
		var problems []assignmentRefusal
		for _, a := range assignments {
			problem := assignDeclared(&draft, a.Name, a.Value)
			if problem == nil {
				continue
			}
			field := problem.Field
			if field == "" {
				field = a.Name
			}
			problems = append(problems, assignmentRefusal{
				Field: field, Code: problem.Code, Message: problem.Message, Fix: problem.Fix,
			})
		}
		if len(problems) != 0 {
			return refuseAll(problems)
		}
		draft.ChangeLog = append(draft.ChangeLog, model.Change{
			Field: assignmentFieldList(assignments),
			Verb:  string(fields.Set),
		})

		front, err := yaml.Marshal(&draft)
		if err != nil {
			return refuse("write_failed",
				fmt.Sprintf("cannot render card %q: %v", ref, err),
				"fix the card content and run 'james set <card> <field>=<value>' again")
		}
		updated := append([]byte("---\n"), front...)
		updated = append(updated, []byte("---\n")...)
		updated = append(updated, body...)
		if err := writeCard(path, updated); err != nil {
			return refuse("write_failed", err.Error(),
				"check the card directory is writable and run 'james set <card> <field>=<value>' again")
		}

		if jsonFlag {
			line, err := output.BuildEnvelope(setName, true, nil,
				output.Field{Name: "card", Value: ref},
				output.Field{Name: "field", Value: assignments[0].Name},
				output.Field{Name: "value", Value: assignments[0].Value})
			if err != nil {
				return &verbError{name: setName, err: err}
			}
			fmt.Fprintln(c.OutOrStdout(), string(line))
			return nil
		}
		fmt.Fprintf(c.OutOrStdout(), "set: %s %s\n", ref, assignmentList(assignments))
		return nil
	}
	return cmd
}

// splitAssignment takes the first '=' so a value may itself contain one.
func splitAssignment(arg string) (name, value string, ok bool) {
	i := strings.IndexByte(arg, '=')
	if i <= 0 || i == len(arg)-1 {
		return "", "", false
	}
	return arg[:i], arg[i+1:], true
}

// setProblem is a refusal produced while applying a value or writing a card.
// Field names the assignment the refusal belongs to; it is empty when the
// problem is not about one field (a store or reference problem), which is why
// the caller falls back to the assignment it was applying.
type setProblem struct {
	Field   string
	Code    string
	Message string
	Fix     string
}

func (e *setProblem) Error() string { return e.Message }

// watchInvalidCode is the stable code the read verbs already use for a watch
// block whose values cannot be probed (status.CodeWatchInvalid). The set verb
// keeps the same spelling so a refusal and a read-time UNKNOWN name one rule.
const watchInvalidCode = "watch_invalid"

// workloadKeyCode refuses a whole-member assignment to a keyed member: one
// assignment writes one entry (R38/S9 §4).
const workloadKeyCode = "workload_key_required"

// watchClear accepts the one empty assignment `set` takes: "watch.<member>=".
// It is a clearing write (R35.1), not a malformed assignment, and every other
// field keeps the usage refusal.
func watchClear(arg string) (string, bool) {
	name, found := strings.CutSuffix(arg, "=")
	if !found || !strings.HasPrefix(name, "watch.") || name == "watch." {
		return "", false
	}
	return name, true
}

// keyedClear accepts the one empty assignment a keyed member takes:
// "<member>.<key>=" removes that entry (R38/S9 §4). Only the members whose
// writer owns a key are accepted; every other empty value keeps the usage
// refusal.
func keyedClear(arg string) (string, bool) {
	name, found := strings.CutSuffix(arg, "=")
	if !found {
		return "", false
	}
	if _, _, keyed := fields.Keyed(name); !keyed {
		return "", false
	}
	return name, true
}

// assignWatch writes one member of the root-level watch block (A4/R35). Lists
// are comma-separated so one assignment can declare several values; an empty
// value clears the member, and clearing the last one removes the block rather
// than leaving an empty `watch:` that would read as configuration.
func assignWatch(card *model.Card, name, value string) *setProblem {
	trimmed := strings.TrimSpace(value)
	switch name {
	case "watch.paths", "watch.processes", "watch.services":
		items, problem := watchList(name, value)
		if problem != nil {
			return problem
		}
		watch := ensureWatch(card)
		switch name {
		case "watch.paths":
			watch.Paths = items
		case "watch.processes":
			watch.Processes = items
		default:
			watch.Services = items
		}
	case "watch.freshness":
		if trimmed != "" {
			window, err := time.ParseDuration(trimmed)
			if err != nil || window <= 0 {
				return &setProblem{
					Code:    watchInvalidCode,
					Message: fmt.Sprintf("%q is not a positive duration for %q", value, name),
					Fix:     "use a positive Go duration such as 30m, or an empty value to clear it",
				}
			}
		}
		ensureWatch(card).Freshness = trimmed
	default:
		return &setProblem{
			Code:    "unknown_field",
			Message: "set cannot write unknown field \"" + name + "\": no verb owns it",
			Fix:     "remove \"" + name + "\" or add it to the ownership table and the schema",
		}
	}
	if watchBlockEmpty(card.Watch) {
		card.Watch = nil
	}
	return nil
}

// watchList splits one comma-separated assignment. A watched path must be
// absolute: the probe hands it to `stat` as a single argv element on the
// remote machine, where no shell expands a relative or `~/` spelling. Every
// element also passes the R23.3 credential predicate, so a bare token can
// never be tucked into the block beside a legitimate path.
// assignDesiredBuild writes one entry of the per-workload expectation map
// (R38/S9 §4). An empty value removes that entry; clearing the last one drops
// the map so the card renders exactly as v1.3.0 did. A workload name outside
// the S9 §3 shape is refused, and the scalar/collection conflict is refused
// rather than resolved: one card carries one answer per question.
func assignDesiredBuild(card *model.Card, key, value string) *setProblem {
	if !model.ValidWorkloadName(key) {
		return &setProblem{
			Code:    model.WorkloadNameCode,
			Message: fmt.Sprintf("%q is not a workload name", key),
			Fix:     "use lower-case letters, digits, '-' or '_', starting with a letter or digit (for example gms, gmd, grafana)",
		}
	}
	if card.Declared.DesiredBuild != "" {
		return &setProblem{
			Code:    model.WorkloadsConflictCode,
			Message: "`desired_build` and `desired_builds` cannot both be set",
			Fix:     "clear the scalar first (james set <card> desired_build=) or keep the scalar form",
		}
	}
	trimmed := strings.TrimSpace(value)
	if trimmed != "" && strings.ContainsAny(trimmed, " \t\r\n") {
		return &setProblem{
			Code:    "invalid_value",
			Message: fmt.Sprintf("%q is not a single version string for %q", value, "desired_builds."+key),
			Fix:     "a version is one token with no spaces, e.g. v0.3.1",
		}
	}
	if trimmed == "" {
		if len(card.Declared.DesiredBuilds) == 0 {
			return nil
		}
		delete(card.Declared.DesiredBuilds, key)
		if len(card.Declared.DesiredBuilds) == 0 {
			card.Declared.DesiredBuilds = nil
		}
		return nil
	}
	if card.Declared.DesiredBuilds == nil {
		card.Declared.DesiredBuilds = map[string]string{}
	}
	card.Declared.DesiredBuilds[key] = trimmed
	return nil
}

func watchList(name, value string) ([]string, *setProblem) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return nil, nil
	}
	items := make([]string, 0, 4)
	for _, part := range strings.Split(trimmed, ",") {
		item := strings.TrimSpace(part)
		if item == "" || strings.ContainsAny(item, "\r\n") {
			return nil, &setProblem{
				Code:    watchInvalidCode,
				Message: fmt.Sprintf("%q has an empty or multi-line element for %q", value, name),
				Fix:     "use one comma-separated value per element, or an empty value to clear it",
			}
		}
		if problem := credentialRefusal(name, item); problem != nil {
			return nil, problem
		}
		if name == "watch.paths" && !strings.HasPrefix(item, "/") {
			return nil, &setProblem{
				Code:    watchInvalidCode,
				Message: fmt.Sprintf("%q is not an absolute path for %q", item, name),
				Fix:     "name an absolute path on the watched machine, such as /srv/app",
			}
		}
		items = append(items, item)
	}
	return items, nil
}

// ensureWatch returns the card's watch block, creating it on the first write.
// A card that never declared one keeps Watch nil until `set` declares a value.
func ensureWatch(card *model.Card) *model.WatchConfig {
	if card.Watch == nil {
		card.Watch = &model.WatchConfig{}
	}
	return card.Watch
}

// watchBlockEmpty reports whether the block carries no declaration. The
// MarshalYAML writer renders a non-nil block even when every member is empty,
// so a fully cleared block must become nil to disappear from the card.
func watchBlockEmpty(watch *model.WatchConfig) bool {
	if watch == nil {
		return true
	}
	return len(watch.Paths) == 0 && len(watch.Processes) == 0 &&
		len(watch.Services) == 0 && strings.TrimSpace(watch.Freshness) == ""
}

// credentialRefusal is the R23.3 gate for the four declared connection
// fields. It uses the shared composed predicate in internal/model, the same
// one `validate` reports a hand-edited card with, so the two surfaces cannot
// drift, and never echoes the value in the finding.
func credentialRefusal(name, value string) *setProblem {
	v := strings.TrimSpace(value)
	shaped := model.CredentialShaped(v)
	// A port is a number, so "@" there is never an inline login: that field
	// uses the rule without the user@host arm, while every other credential
	// shape still refuses.
	if name == "port" {
		shaped = model.CredentialMaterialShaped(v)
	}
	if !shaped {
		return nil
	}
	return &setProblem{
		Code:    adapter.SecretValueCode,
		Message: "a credential value is refused in " + name + "; store a relative pointer or a named credential profile instead",
		Fix:     "use a path or a named credential, never a key, token or password",
	}
}

// assignDeclared writes one declared field using the model struct's yaml tags
// as the spelling source. It does not keep a second list of field names: the
// ownership table has already decided that this field belongs to set.
func assignDeclared(card *model.Card, name, value string) *setProblem {
	// R23.3 runs before any parse or write: a credential value is refused in
	// every connection field, including a string where a number is expected.
	if problem := credentialRefusal(name, value); problem != nil {
		return problem
	}
	// The watch block is a root-level declared section, so its members are
	// written here rather than through the DeclaredFields reflection walk
	// (A4/R35). The ownership table has already decided that set owns them.
	if strings.HasPrefix(name, "watch.") {
		return assignWatch(card, name, value)
	}
	// A keyed member is written one entry at a time (R38/S9 §4): the bare
	// member has no whole-map assignment, and the key decides which entry.
	if name == "desired_builds" {
		return &setProblem{
			Code:    workloadKeyCode,
			Message: "`desired_builds` is keyed by workload name: one assignment writes one entry",
			Fix:     "write one workload at a time, e.g. james set <card> desired_builds.gms=<version>",
		}
	}
	if member, key, keyed := fields.Keyed(name); keyed {
		if member != "desired_builds" {
			return &setProblem{
				Code:    "field_owner_violation",
				Message: fmt.Sprintf("%q is observed: only observe writes it, with --how", name),
				Fix:     "run james observe <card> " + name + `=<version> --how "<command you ran or API you read>"`,
			}
		}
		return assignDesiredBuild(card, key, value)
	}
	// key_pointer names a relative or `~/`-relative path, never contents.
	// A relative pointer resolves under the ~/.james store root when it
	// becomes an argv (JMS-65), so nothing is expanded or rewritten here.
	// Existence is not checked here either: a card may name a key that
	// arrives later, so that check belongs where the file is used.
	if name == "key_pointer" && !model.IsKeyPointerPath(value) {
		return &setProblem{
			Code:    model.KeyPointerPathCode,
			Message: fmt.Sprintf("%q cannot be a relative key pointer", value),
			Fix:     "use a store-relative path (keys/id_ed25519, resolved under ~/.james) or a home-relative one (~/.ssh/id_ed25519), never an absolute path or key content",
		}
	}
	target := reflect.ValueOf(&card.Declared).Elem()
	t := target.Type()
	for i := 0; i < t.NumField(); i++ {
		tag := strings.Split(t.Field(i).Tag.Get("yaml"), ",")[0]
		if tag != name {
			continue
		}
		field := target.Field(i)
		switch field.Kind() {
		case reflect.String:
			if name == "desired_build" && value != "" && len(card.Declared.DesiredBuilds) != 0 {
				return &setProblem{
					Code:    model.WorkloadsConflictCode,
					Message: "`desired_build` and `desired_builds` cannot both be set",
					Fix:     "clear desired_builds first (james set <card> desired_builds.<name>=) or keep the per-workload form",
				}
			}
			field.SetString(value)
		case reflect.Bool:
			b, err := strconv.ParseBool(value)
			if err != nil {
				return &setProblem{Code: "invalid_value", Message: fmt.Sprintf("%q is not a boolean value for %q", value, name),
					Fix: "use true or false for " + name}
			}
			field.SetBool(b)
		case reflect.Int:
			n, err := strconv.Atoi(value)
			if err != nil {
				return &setProblem{Code: "invalid_value", Message: fmt.Sprintf("%q is not an integer value for %q", value, name),
					Fix: "use a whole number for " + name}
			}
			if name == "port" && !model.ValidPort(n) {
				return &setProblem{
					Code:    model.PortRangeCode,
					Message: fmt.Sprintf("%q is outside the port range 1-65535 for %q", value, name),
					Fix:     "use a port from 1 to 65535",
				}
			}
			// A declared disk is a positive size in GB (R43): 0 clears the
			// declaration, and a negative size is refused before a card can
			// hold a disk it cannot describe.
			if name == "storage_gb" && n != 0 && !model.ValidStorageGB(n) {
				return &setProblem{
					Code:    model.StorageRangeCode,
					Message: fmt.Sprintf("%q is not a positive disk size in GB for %q", value, name),
					Fix:     "use a positive whole number of GB, or 0 to clear the declared disk",
				}
			}
			field.SetInt(int64(n))
		default:
			return &setProblem{Code: "unsupported_field_type", Message: fmt.Sprintf("field %q has unsupported type %s", name, field.Kind()),
				Fix: "add a value parser for " + name + " to the set verb"}
		}
		return nil
	}
	return &setProblem{Code: "field_not_stored", Message: fmt.Sprintf("field %q is owned by set but missing from the card model", name),
		Fix: "add " + name + " to model.DeclaredFields and the schema"}
}

// referenceOutsideStoreCode is the stable code for a reference the write verbs
// may not follow: an absolute path, a `..` segment or a name outside
// <root>/machines (R49.4/S14 §2). set and observe share the one code, so a
// script sees the same failure from either verb.
const referenceOutsideStoreCode = "reference_outside_store"

// unresolvedCardCode is the read verbs' unresolved_ref spelled through gates,
// so the write verbs cannot drift from `show` on what "no such card" means.
const unresolvedCardCode = string(gates.UnresolvedRef)

// cardDir is the one directory a card reference may name.
func cardDir(root string) string { return filepath.Join(root, ids.MachinesDir) }

// cardRefProblem maps a reference failure onto the one refusal both write verbs
// print: the reference as typed, the store directory searched, and one stable
// code. Nothing here reads a file.
func cardRefProblem(root, ref string, err error) *setProblem {
	dir := cardDir(root)
	fix := "name the card by its store path, e.g. 'machines/<id>.yaml', then run the command again"
	switch {
	case errors.Is(err, cardstore.ErrRefEmpty):
		return &setProblem{
			Code:    "usage",
			Message: "a card reference cannot be empty",
			Fix:     fix,
		}
	case errors.Is(err, cardstore.ErrRefAbsolute),
		errors.Is(err, cardstore.ErrRefEscapes),
		errors.Is(err, cardstore.ErrRefNotCard):
		return &setProblem{
			Code:    referenceOutsideStoreCode,
			Message: fmt.Sprintf("card reference %q does not name a card inside %s", ref, dir),
			Fix:     fix,
		}
	case errors.Is(err, os.ErrNotExist):
		return &setProblem{
			Code:    unresolvedCardCode,
			Message: fmt.Sprintf("reference %q resolves to no card: searched %s", ref, dir),
			Fix:     "check the card exists (james list), then run the command again",
		}
	default:
		return &setProblem{
			Code:    "unreadable_card",
			Message: fmt.Sprintf("cannot read card %q under %s: %v", ref, dir, err),
			Fix:     "check the card path and permissions, then run the command again",
		}
	}
}

// readCard refuses directories, symlinks and non-regular files: a set write
// must stay on the one card the owner named, not follow a link elsewhere.
func readCard(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("card " + path + " is not a regular file (symlinks are refused)")
	}
	return os.ReadFile(path)
}

// writeCard replaces one file through a same-directory temp file, an fsync
// and an atomic rename. The temp file is removed on every failed path.
func writeCard(path string, data []byte) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("card " + path + " is not a regular file (symlinks are refused)")
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".james-set-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	committed := false
	defer func() {
		if !committed {
			os.Remove(name)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(name, info.Mode().Perm()); err != nil {
		return err
	}
	if err := os.Rename(name, path); err != nil {
		return err
	}
	committed = true
	return nil
}
