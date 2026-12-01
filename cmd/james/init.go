package james

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"go.yaml.in/yaml/v3"

	"github.com/algoboy-kevin/go-james/internal/model"
	"github.com/algoboy-kevin/go-james/internal/schema"
)

// initName is the verb name used in diagnostics.
const initName = "init"

// NewInitVerb builds the real init command (A10). It is exported so the root
// command can register it without a second root being built here, as with the
// set and validate verbs. A write happens only with --yes (or an explicit
// terminal confirmation); anything else previews the writes and touches no
// path under the store.
func NewInitVerb() *cobra.Command { return newInitVerbWith(defaultInitTTY) }

// newInitVerb is the package-local spelling used by root registration.
func newInitVerb() *cobra.Command { return NewInitVerb() }

// defaultInitTTY reports whether both process streams are terminals. Tests
// inject this function so their answer never depends on the harness's stdio.
func defaultInitTTY() bool { return isTerminal(os.Stdin) && isTerminal(os.Stdout) }

func isTerminal(f *os.File) bool {
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

// newInitVerbWith splits the terminal decision out so the preview rule is
// testable without a real terminal.
func newInitVerbWith(tty func() bool) *cobra.Command {
	cmd := &cobra.Command{Use: initName, Short: "create the ~/.james/ skeleton without overwriting"}
	cmd.Flags().String("store", "", "store directory")
	cmd.Flags().Bool("dry-run", false, "preview writes without writing")
	cmd.Flags().Bool("yes", false, "confirm the write")
	cmd.RunE = func(c *cobra.Command, args []string) error {
		rawStore, err := c.Flags().GetString("store")
		if err != nil {
			return &verbError{name: initName, err: err}
		}
		dryRun, err := c.Flags().GetBool("dry-run")
		if err != nil {
			return &verbError{name: initName, err: err}
		}
		yes, err := c.Flags().GetBool("yes")
		if err != nil {
			return &verbError{name: initName, err: err}
		}

		store, err := resolveStore(rawStore)
		if err != nil {
			return initRefuse("store_unusable", err.Error(), "pass an absolute --store path or set a home directory")
		}
		plan, err := buildInitPlan(store)
		if err != nil {
			return initRefuse("store_unusable", err.Error(), "make the store paths writable or choose another --store path")
		}

		stdout, stderr := c.OutOrStdout(), c.ErrOrStderr()
		confirmed := yes
		if !confirmed && tty() {
			confirmed = confirmInit(stderr, c.InOrStdin(), len(plan), store)
		}
		preview := dryRun || !confirmed
		if preview && !dryRun && !tty() {
			fmt.Fprintf(stderr, "init: no terminal and no --yes; preview only (re-run with --yes to write)\n")
		}
		for _, item := range plan {
			verb := "created"
			if preview {
				verb = "would create"
			} else if err := applyInitPath(item); err != nil {
				return initRefuse("write_failed", err.Error(), "check the store path is writable and run 'james init --yes' again")
			}
			fmt.Fprintf(stdout, "init: %s %s\n", verb, item.path)
		}
		return nil
	}
	return cmd
}

// resolveStore maps an empty --store to the fixed ~/.james path (PRD §6).
// An explicit path is used verbatim, so a caller can keep every write inside
// a scratch directory.
func resolveStore(raw string) (string, error) {
	if raw != "" {
		return filepath.Clean(raw), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("cannot find the home directory: %w", err)
	}
	return filepath.Join(home, ".james"), nil
}

// initPath is one planned path: either a directory to create or a file with
// its exact bytes. Plans are ordered parents-before-children and hold no
// package-level state.
type initPath struct {
	path string
	dir  bool
	data []byte
}

// buildInitPlan lists only absent paths. Existing files, including machine
// cards, are never candidates and so can never be moved, truncated or
// rewritten. Schema bytes come from internal/schema unchanged.
func buildInitPlan(store string) ([]initPath, error) {
	var plan []initPath
	for _, dir := range []string{store, filepath.Join(store, "schema"), filepath.Join(store, "machines")} {
		info, err := os.Lstat(dir)
		switch {
		case err == nil:
			if !info.IsDir() {
				return nil, fmt.Errorf("%s exists but is not a directory (symlinks are refused)", dir)
			}
		case errors.Is(err, fs.ErrNotExist):
			plan = append(plan, initPath{path: dir, dir: true})
		default:
			return nil, fmt.Errorf("inspect %s: %w", dir, err)
		}
	}

	// Render config through the model so field spellings have one owner.
	config := model.Config{
		SchemaVersion: 1,
		Adapters:      []model.AdapterConfig{},
		Defaults: model.ConfigDefaults{
			Adapter:    "",
			MaxAge:     "24h",
			CostSource: "catalog",
		},
	}
	configBytes, err := yaml.Marshal(&config)
	if err != nil {
		return nil, fmt.Errorf("render config.yaml: %w", err)
	}
	files := []initPath{{path: filepath.Join(store, "config.yaml"), data: configBytes}}
	for _, name := range schema.Names() {
		b, err := schema.Bytes(name)
		if err != nil {
			return nil, err
		}
		files = append(files, initPath{path: filepath.Join(store, "schema", name), data: b})
	}
	for _, file := range files {
		_, err := os.Lstat(file.path)
		switch {
		case err == nil:
			continue
		case errors.Is(err, fs.ErrNotExist):
			plan = append(plan, file)
		default:
			return nil, fmt.Errorf("inspect %s: %w", file.path, err)
		}
	}
	return plan, nil
}

// applyInitPath creates one planned directory or publishes one planned file
// through the common no-clobber writer.
func applyInitPath(item initPath) error {
	if item.dir {
		if err := os.MkdirAll(item.path, 0o755); err != nil {
			return fmt.Errorf("create directory %s: %w", item.path, err)
		}
		return nil
	}
	return createNoClobber(item.path, item.data)
}

// confirmInit asks a terminal user once; only y/yes confirms. The no-TTY
// caller never reaches this function and therefore never blocks on stdin.
func confirmInit(stdout io.Writer, stdin io.Reader, count int, store string) bool {
	fmt.Fprintf(stdout, "init: create %d path(s) under %s? [y/N] ", count, store)
	line, err := bufio.NewReader(stdin).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes":
		return true
	default:
		return false
	}
}

// initRefuse is a user-facing refusal (A7 exit code 1) prefixed with the verb.
func initRefuse(code, message, fix string) error {
	return &verbError{name: initName, err: &refusalError{Code: code, Message: message, Fix: fix}}
}
