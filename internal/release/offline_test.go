// Package release holds the repository-level release gates that no single
// internal package can prove from the inside. R19 is the product boundary:
// the shipped binary runs as one static file with no database, daemon,
// network dependency at rest or language model, so the store is YAML and
// Markdown on the owner's disk and nothing else.
//
// The tests here are the carrier for R19.1 and R19.2. The guard test reads
// the module source and go.mod, so a dependency or import that would break the
// promise fails a test instead of leaking into the binary. The round-trip test
// builds the real binary and drives the whole verb surface against an empty
// scratch HOME, proving the store it writes is files only.
package release

import (
	"bytes"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// modulePath is the module the guard reads in go.mod.
const modulePath = "github.com/algoboy-kevin/go-james"

// allowedExecImporter is the one non-test file R19.1 allows to import
// os/exec. Process launch is confined to the runner seam, so the rest of the
// module receives a runner interface and cannot spawn a child of its own.
const allowedExecImporter = "internal/runner/runner.go"

// allowedRequires is the ruled dependency set (D3b): cobra plus its two
// indirect requirements and the YAML library. Anything else is a dependency
// R19.2 has to justify, and a language-model client would arrive this way.
var allowedRequires = map[string]bool{
	"github.com/spf13/cobra":               true,
	"github.com/spf13/pflag":               true,
	"github.com/inconshreveable/mousetrap": true,
	"go.yaml.in/yaml/v3":                   true,
}

// forbiddenImports are the package prefixes that would give the binary a
// database, a daemon, a socket or a child process at rest. os/exec is banned
// everywhere except the single runner file in allowedExecImporter; "net"
// already covers "net/http" and "net/rpc"; the longer entries stay spelled out
// so the intent survives a future edit of the prefix check.
var forbiddenImports = []string{
	"net",
	"net/http",
	"net/rpc",
	"database/sql",
	"os/exec",
	"sqlite",
}

// TestNoRuntimeNetworkOrDbImports walks every non-test Go file in the module
// and fails on an import that would break R19.1 or R19.2, then reads go.mod
// directly so an unused-but-required dependency cannot hide.
func TestNoRuntimeNetworkOrDbImports(t *testing.T) {
	root := repoRoot(t)

	scanned := 0
	fset := token.NewFileSet()
	walkErr := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			switch entry.Name() {
			case ".git", "vendor", "node_modules", ".david":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		file, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("%s does not parse: %v", rel, err)
		}
		scanned++
		for _, spec := range file.Imports {
			imported, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				t.Fatalf("%s has an unreadable import %s: %v", rel, spec.Path.Value, err)
			}
			for _, banned := range forbiddenImports {
				if !strings.HasPrefix(imported, banned) {
					continue
				}
				if banned == "os/exec" {
					if rel != allowedExecImporter {
						t.Errorf("%s imports %q: R19.1 allows exactly one os/exec importer, %s", rel, imported, allowedExecImporter)
					}
					continue
				}
				t.Errorf("%s imports %q: R19.1 bans a database, daemon or network dependency at rest", rel, imported)
			}
		}
		return nil
	})
	if walkErr != nil {
		t.Fatalf("walking the module source under %s: %v", root, walkErr)
	}
	if scanned == 0 {
		t.Fatalf("scanned no non-test Go files under %s: the guard proved nothing", root)
	}

	requires := readRequires(t, filepath.Join(root, "go.mod"))
	if len(requires) == 0 {
		t.Fatalf("go.mod under %s lists no requires: the dependency check proved nothing", root)
	}
	for _, mod := range requires {
		if !allowedRequires[mod] {
			t.Errorf("go.mod requires %q: R19.2 bans a language model and every dependency beyond the ruled cobra and YAML set", mod)
		}
	}
}

// TestOnlyOneExecImporter proves R19.1's one-package rule on its own, without
// reusing the guard's boolean: it collects every non-test file that imports
// os/exec and compares the whole list with the single allowed path. Zero
// importers, a second importer or a moved runner each fail with the list, so
// the rule cannot pass because the guard happened to look the other way.
func TestOnlyOneExecImporter(t *testing.T) {
	root := repoRoot(t)

	var importers []string
	fset := token.NewFileSet()
	walkErr := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			switch entry.Name() {
			case ".git", "vendor", "node_modules", ".david":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		file, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("%s does not parse: %v", rel, err)
		}
		for _, spec := range file.Imports {
			imported, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				t.Fatalf("%s has an unreadable import %s: %v", rel, spec.Path.Value, err)
			}
			if imported == "os/exec" {
				importers = append(importers, rel)
				return nil
			}
		}
		return nil
	})
	if walkErr != nil {
		t.Fatalf("walking the module source under %s: %v", root, walkErr)
	}
	if len(importers) != 1 {
		t.Fatalf("R19.1 allows exactly one os/exec importer, %s; found %d: %v", allowedExecImporter, len(importers), importers)
	}
	if importers[0] != allowedExecImporter {
		t.Fatalf("R19.1 allows exactly one os/exec importer, %s; found %s", allowedExecImporter, importers[0])
	}
}

// TestOfflineStoreRoundTrip is the R19.1 integration carrier: it builds the
// shipped static binary, gives it a HOME holding nothing but what it creates,
// and drives init, new, observe, validate, check and every read verb through
// one offline session. A database file, a socket or a daemon would show up in
// the store tree; the binary must leave only YAML, JSON and Markdown.
func TestOfflineStoreRoundTrip(t *testing.T) {
	root := repoRoot(t)
	workspace := t.TempDir()
	binary := filepath.Join(workspace, "james")

	build := exec.Command("go", "build", "-o", binary, "./cmd/james")
	build.Dir = root
	build.Env = append(os.Environ(), "CGO_ENABLED=0", "GOFLAGS=-mod=readonly")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("building the static binary: %v\n%s", err, out)
	}

	home := filepath.Join(workspace, "home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatalf("creating the scratch HOME: %v", err)
	}
	// The child gets a scratch HOME and no proxy, credential or cloud
	// profile: any network read would have to come from the source tree,
	// which the guard test above forbids.
	env := []string{"HOME=" + home, "PATH=" + os.Getenv("PATH"), "TMPDIR=" + workspace}

	// run executes one verb and fails the test on any non-zero exit. It uses
	// exec.Command and Run, so every child is waited for and none survives
	// the call; a leftover daemon would fail the store-tree check below.
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command(binary, args...)
		cmd.Env = env
		cmd.Dir = home
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		err := cmd.Run()
		if state := cmd.ProcessState; state == nil || !state.Exited() {
			t.Fatalf("james %s left a child that did not exit", strings.Join(args, " "))
		}
		if err != nil {
			t.Fatalf("james %s did not exit 0; R19.1 wants the store to round trip with no database, daemon or network: %v %s %s",
				strings.Join(args, " "), err, stdout.String(), stderr.String())
		}
		return stdout.String()
	}

	run("init", "--yes")
	run("new", "--adapter", "aws", "offline probe")

	cards, err := filepath.Glob(filepath.Join(home, ".james", "machines", "*.yaml"))
	if err != nil {
		t.Fatalf("listing the machine cards: %v", err)
	}
	if len(cards) != 1 {
		t.Fatalf("new wrote %d machine cards, want 1: the round trip has no card to drive", len(cards))
	}
	id := strings.TrimSuffix(filepath.Base(cards[0]), ".yaml")

	run("observe", id, "state=active", "--how", "aws ec2 describe-instances --instance-ids i-0abc")
	run("validate", cards[0])
	run("check")

	for _, args := range [][]string{
		{"list", "--json"},
		{"show", id, "--json"},
		{"status", "--json"},
		{"next", "--json"},
		{"doctor", "--json"},
		{"adapters", "--json"},
		{"sync", "--json", "--adapter", "aws", "--account", "offline-probe"},
	} {
		run(args...)
	}

	// R19.1 is about the STORE: no database, socket or daemon under ~/.james.
	// Walking the whole home let an external tool's own files fail the check -
	// the AWS CLI writes ~/.aws/cli/cache/session.db when james shells out to
	// it, and that cache is not a store file (JMS-109 CI).
	storeRoot := filepath.Join(home, ".james")
	walkErr := filepath.WalkDir(storeRoot, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		name := strings.ToLower(entry.Name())
		if strings.Contains(name, "sqlite") || strings.HasSuffix(name, ".db") || strings.HasSuffix(name, ".sock") {
			t.Errorf("%s appeared under the store: R19.1 bans a database, a socket and a daemon", path)
		}
		switch strings.ToLower(filepath.Ext(name)) {
		case ".yaml", ".json", ".md":
		default:
			t.Errorf("%s is not a card, config or schema file: the store must stay YAML, JSON and Markdown", path)
		}
		return nil
	})
	if walkErr != nil {
		t.Fatalf("walking the store tree under %s: %v", home, walkErr)
	}
}

// repoRoot returns the module root. `go test` runs each package's tests with
// the package directory as the working directory, and this package lives two
// levels below the root.
func repoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("reading the test's working directory: %v", err)
	}
	root := filepath.Clean(filepath.Join(wd, "..", ".."))
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("%s has no go.mod: the test must run from internal/release: %v", root, err)
	}
	return root
}

// readRequires returns the module paths go.mod requires, direct and indirect,
// in declaration order. It reads the file as text so the check needs only the
// standard library and cannot be fooled by a module the build never imports.
func readRequires(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading %s: %v", path, err)
	}
	var mods []string
	inBlock := false
	for _, line := range strings.Split(string(data), "\n") {
		text := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(text, "require ("):
			inBlock = true
			continue
		case inBlock && text == ")":
			inBlock = false
			continue
		case strings.HasPrefix(text, "require "):
			text = strings.TrimSpace(strings.TrimPrefix(text, "require "))
		case !inBlock:
			continue
		}
		fields := strings.Fields(text)
		if len(fields) == 0 {
			continue
		}
		mods = append(mods, fields[0])
	}
	return mods
}
