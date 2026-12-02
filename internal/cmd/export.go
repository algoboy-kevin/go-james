// Package cmd: the export verb (R17). It walks the fixed ~/.james store, hands
// the store-relative bytes to internal/store's deterministic archive builder
// and writes one file. Nothing is streamed to stdout: a root verb that writes
// binary to a terminal has no defensible text envelope, so export is text-only
// and carries no --json (parent ruling on JMS-58).
package cmd

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/algoboy-kevin/go-james/internal/store"
)

const exportName = "export"

// exportDefaultPrefix and exportDefaultLayout name the file export writes when
// --out is omitted: james-export-20261202T101112Z.tar.gz in the working
// directory. The timestamp is UTC so two machines name the same backup alike.
const (
	exportDefaultPrefix = "james-export-"
	exportDefaultLayout = "20060102T150405Z"
	exportDefaultSuffix = ".tar.gz"
)

// ExportDeps injects the export verb's I/O. A zero value uses the fixed
// ~/.james store, the wall clock and the process working directory, which is
// what the root command registers.
type ExportDeps struct {
	// Root is the store directory. Empty resolves the fixed ~/.james path.
	Root string
	// Now supplies the default --out timestamp. Nil uses time.Now.
	Now func() time.Time
	// WorkDir supplies the default --out directory. Nil uses os.Getwd.
	WorkDir func() (string, error)
}

// NewExportVerb builds the export command. It is exported so the root command
// can register it and tests can point it at a fixture store without touching
// the real ~/.james.
func NewExportVerb(deps ExportDeps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   exportName,
		Short: "write a portable, deterministic tar.gz backup of the local store",
	}
	cmd.Flags().String("out", "", "archive path; defaults to ./james-export-<UTC timestamp>.tar.gz")
	cmd.Flags().Bool("dry-run", false, "list what would be exported without writing the archive")
	cmd.Flags().Bool("force", false, "replace an existing archive")
	cmd.RunE = func(c *cobra.Command, args []string) error {
		return runExport(c, deps)
	}
	return cmd
}

// newExportVerb is the package-local spelling used by root registration.
func newExportVerb() *cobra.Command { return NewExportVerb(ExportDeps{}) }

func runExport(c *cobra.Command, deps ExportDeps) error {
	out, err := c.Flags().GetString("out")
	if err != nil {
		return &verbError{name: exportName, err: err}
	}
	dryRun, err := c.Flags().GetBool("dry-run")
	if err != nil {
		return &verbError{name: exportName, err: err}
	}
	force, err := c.Flags().GetBool("force")
	if err != nil {
		return &verbError{name: exportName, err: err}
	}

	root := deps.Root
	if root == "" {
		root, err = resolveStore("")
		if err != nil {
			return exportCannotRun(err, "set a home directory, then export again")
		}
	}
	if info, err := os.Stat(root); err != nil {
		return exportCannotRun(fmt.Errorf("read the store: %w", err),
			"run 'james init' to create ~/.james, then export again")
	} else if !info.IsDir() {
		return exportCannotRun(fmt.Errorf("%s is not a directory", root),
			"point the export at the ~/.james store directory")
	}

	if strings.TrimSpace(out) == "" {
		out, err = defaultExportPath(deps)
		if err != nil {
			return exportCannotRun(err, "pass an explicit --out path")
		}
	}
	out = filepath.Clean(out)
	absOut, err := filepath.Abs(out)
	if err != nil {
		return exportCannotRun(fmt.Errorf("resolve --out %s: %w", out, err), "pass a plain filesystem path to --out")
	}

	entries, err := collectExportEntries(root, absOut)
	if err != nil {
		return &verbError{name: exportName, err: err}
	}
	var size int64
	for _, entry := range entries {
		size += int64(len(entry.Data))
	}

	if !force {
		if _, err := os.Lstat(out); err == nil {
			return &verbError{name: exportName, err: &refusalError{
				Code:    "out_exists",
				Message: "refuses to overwrite " + out,
				Fix:     "pass --force to replace it, or choose another --out path",
			}}
		} else if !errors.Is(err, fs.ErrNotExist) {
			return exportCannotRun(fmt.Errorf("inspect --out %s: %w", out, err),
				"choose a path inside a directory you can write")
		}
	}

	if dryRun {
		fmt.Fprintf(c.OutOrStdout(), "export: would write %d file(s) (%d bytes) to %s\n", len(entries), size, out)
		return nil
	}

	flags := os.O_WRONLY | os.O_CREATE | os.O_EXCL
	if force {
		flags = os.O_WRONLY | os.O_CREATE | os.O_TRUNC
	}
	file, err := os.OpenFile(out, flags, 0o644)
	if err != nil {
		if errors.Is(err, fs.ErrExist) {
			return &verbError{name: exportName, err: &refusalError{
				Code:    "out_exists",
				Message: "refuses to overwrite " + out,
				Fix:     "pass --force to replace it, or choose another --out path",
			}}
		}
		return exportCannotRun(fmt.Errorf("create --out %s: %w", out, err),
			"choose a path inside a directory you can write")
	}
	if err := store.WriteArchive(file, entries); err != nil {
		file.Close()
		os.Remove(out)
		return exportCannotRun(fmt.Errorf("write %s: %w", out, err),
			"make sure the store files are readable and the target disk has room")
	}
	if err := file.Close(); err != nil {
		os.Remove(out)
		return exportCannotRun(fmt.Errorf("close %s: %w", out, err),
			"make sure the target disk has room, then export again")
	}
	info, err := os.Stat(out)
	if err != nil {
		return exportCannotRun(fmt.Errorf("inspect %s: %w", out, err),
			"make sure the target path is readable, then export again")
	}
	fmt.Fprintf(c.OutOrStdout(), "export: wrote %d file(s) (%d bytes) to %s\n", len(entries), info.Size(), out)
	return nil
}

// defaultExportPath names the archive in the working directory. The clock is
// injected so a test can pin the name; the content never depends on it.
func defaultExportPath(deps ExportDeps) (string, error) {
	now := time.Now
	if deps.Now != nil {
		now = deps.Now
	}
	workDir := os.Getwd
	if deps.WorkDir != nil {
		workDir = deps.WorkDir
	}
	dir, err := workDir()
	if err != nil {
		return "", fmt.Errorf("find the working directory: %w", err)
	}
	name := exportDefaultPrefix + now().UTC().Format(exportDefaultLayout) + exportDefaultSuffix
	return filepath.Join(dir, name), nil
}

// collectExportEntries walks the store and returns every regular file as a
// store-relative entry. It refuses, rather than skips, anything that would
// make the archive machine-specific or incomplete: a symlink (which can point
// outside the store), a device or socket (which is not a backup), or a path
// that is not a clean relative name. The archive being written is skipped when
// --out lands inside the store, so a second run cannot archive its own output.
func collectExportEntries(root, absOut string) ([]store.ArchiveEntry, error) {
	var entries []store.ArchiveEntry
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return fmt.Errorf("walk the store: %w", walkErr)
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return fmt.Errorf("name %s inside the store: %w", p, err)
		}
		name := filepath.ToSlash(rel)
		if d.IsDir() {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return &refusalError{
				Code:    "symlink_refused",
				Message: "refuses the symlink " + name + " inside the store",
				Fix:     "replace the symlink with a regular file or move it out of the store, then export again",
			}
		}
		info, err := d.Info()
		if err != nil {
			return fmt.Errorf("inspect %s: %w", name, err)
		}
		if !info.Mode().IsRegular() {
			return &refusalError{
				Code:    "unsupported_file",
				Message: "refuses " + name + ", which is not a regular file",
				Fix:     "move special files out of the store, then export again",
			}
		}
		abs, err := filepath.Abs(p)
		if err != nil {
			return fmt.Errorf("resolve %s: %w", name, err)
		}
		if abs == absOut {
			return nil
		}
		if err := store.ValidateArchiveName(name); err != nil {
			return &refusalError{
				Code:    "unsafe_path",
				Message: "cannot store " + name + ": " + err.Error(),
				Fix:     "rename the path to a plain relative name, then export again",
			}
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return fmt.Errorf("read %s: %w", name, err)
		}
		entries = append(entries, store.ArchiveEntry{Name: name, Data: data})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return entries, nil
}

// exportCannotRun is the A7 exit-2 refusal for a store or target that cannot
// be used at all, printed once by the shared error reporter.
func exportCannotRun(err error, fix string) error {
	return &verbError{name: exportName, err: &readExit{
		Code:    ExitUsage,
		Message: "cannot run: " + err.Error(),
		Fix:     fix,
	}}
}
