package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/algoboy-kevin/go-james/internal/adapter"
	"github.com/algoboy-kevin/go-james/internal/ids"
	"github.com/algoboy-kevin/go-james/internal/runner"
)

// cardPath resolves one store-relative card name under the store root. A name
// that escapes the store is refused before any read or write; a symlink at the
// destination is not followed by this lexical guard (a real store has no
// symlinks under machines/).
func cardPath(name string) (string, error) {
	clean := filepath.Clean(filepath.FromSlash(name))
	if filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("card %q escapes the store", name)
	}
	root, err := resolveStore("")
	if err != nil {
		return "", err
	}
	return filepath.Join(root, clean), nil
}

// storeReader is the real read side of an applied plan.
type storeReader struct{}

func (storeReader) Read(name string) ([]byte, error) {
	path, err := cardPath(name)
	if err != nil {
		return nil, err
	}
	return os.ReadFile(path)
}

// List returns every store-relative name under <root>/machines, in the same
// shape dirReadStore.List gives the read verbs, so a billed verb resolves a
// reference against real files instead of trusting it as a path (JMS-74).
func (storeReader) List() ([]string, error) {
	root, err := resolveStore("")
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(filepath.Join(root, ids.MachinesDir))
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		out = append(out, filepath.ToSlash(filepath.Join(ids.MachinesDir, entry.Name())))
	}
	return out, nil
}

// storeWriter is the one real write side of an applied plan. It replaces an
// existing card atomically after writing and fsyncing a same-directory temp
// file, and refuses a path that escapes the store.
type storeWriter struct{}

func (storeWriter) Write(name string, data []byte) error {
	path, err := cardPath(name)
	if err != nil {
		return err
	}
	return replaceAtomic(path, data)
}

func replaceAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	mode := os.FileMode(0o644)
	if info, err := os.Lstat(path); err == nil {
		if !info.Mode().IsRegular() {
			return fmt.Errorf("replace %s: destination is not a regular file", path)
		}
		mode = info.Mode().Perm()
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("inspect %s: %w", path, err)
	}
	tmp, err := os.CreateTemp(dir, ".james-apply-*")
	if err != nil {
		return fmt.Errorf("create temp file in %s: %w", dir, err)
	}
	name := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(name)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp for %s: %w", path, err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("fsync temp for %s: %w", path, err)
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod temp for %s: %w", path, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp for %s: %w", path, err)
	}
	if err := os.Rename(name, path); err != nil {
		return fmt.Errorf("publish %s: %w", path, err)
	}
	ok = true
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}

// defaultActionDeps is the production wiring of the billed verbs. The clock
// stamp is supplied here, outside the pure plan-id derivation. The adapter
// factory injects the one process seam so a confirmed start/stop issues the
// real AWS CLI call; in-process fake factories are injected by tests instead.
func defaultActionDeps() ActionDeps {
	root := ""
	if resolved, err := resolveStore(""); err == nil {
		root = resolved
	}
	return ActionDeps{
		Store: storeReader{},
		Sink:  storeWriter{},
		NewAdapter: func(name, account string, regions []string) (adapter.Adapter, error) {
			return adapter.NewAdapterWithRunner(name, account, regions, runner.ExecRunner{})
		},
		At:     time.Now().UTC().Format(time.RFC3339),
		Root:   root,
		Prober: adapter.NewAWSProber(runner.ExecRunner{}),
	}
}
