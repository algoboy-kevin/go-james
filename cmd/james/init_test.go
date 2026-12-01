package james

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/algoboy-kevin/go-james/internal/schema"
	"github.com/algoboy-kevin/go-james/internal/validate"
)

// runInit executes a standalone init command with injected stdio. The tty
// argument is injected rather than detected, so no test depends on the
// harness terminal or writes to the real ~/.james/.
func runInit(t *testing.T, tty bool, stdin io.Reader, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	cmd := newInitVerbWith(func() bool { return tty })
	var out, errOut strings.Builder
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	if stdin != nil {
		cmd.SetIn(stdin)
	}
	cmd.SetArgs(args)
	err = cmd.Execute()
	return out.String(), errOut.String(), err
}

func initPathList(store string) []string {
	paths := []string{
		store,
		filepath.Join(store, "schema"),
		filepath.Join(store, "machines"),
		filepath.Join(store, "config.yaml"),
	}
	for _, name := range schema.Names() {
		paths = append(paths, filepath.Join(store, "schema", name))
	}
	return paths
}

func createdLines(t *testing.T, stdout string) []string {
	t.Helper()
	var lines []string
	for _, line := range strings.Split(strings.TrimSpace(stdout), "\n") {
		if line != "" {
			lines = append(lines, line)
		}
	}
	return lines
}

func snapshot(t *testing.T, paths []string) map[string][]byte {
	t.Helper()
	out := make(map[string][]byte)
	for _, path := range paths {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		out[path] = b
	}
	return out
}

func assertSameBytes(t *testing.T, path, before string) {
	t.Helper()
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s after init: %v", path, err)
	}
	if string(after) != before {
		t.Fatalf("%s was rewritten: before %q, after %q", path, before, after)
	}
}

// TestInitIdempotent: first run creates the skeleton once, second run is a
// silent no-op that rewrites nothing.
func TestInitIdempotent(t *testing.T) {
	cases := []struct {
		name string
		seed func(t *testing.T, store string)
		want int
	}{
		{name: "fresh store", want: 6},
		{name: "empty store directory exists", want: 5, seed: func(t *testing.T, store string) {
			t.Helper()
			if err := os.MkdirAll(store, 0o755); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := filepath.Join(t.TempDir(), "store")
			if tc.seed != nil {
				tc.seed(t, store)
			}
			stdout, _, err := runInit(t, false, nil, "--store", store, "--yes")
			if err != nil {
				t.Fatalf("first init: %v", err)
			}
			lines := createdLines(t, stdout)
			all := initPathList(store)
			wantPaths := all[len(all)-tc.want:]
			if len(lines) != tc.want {
				t.Fatalf("first init printed %d lines, want %d: %q", len(lines), tc.want, lines)
			}
			for i, line := range lines {
				want := fmt.Sprintf("init: created %s", wantPaths[i])
				if line != want {
					t.Fatalf("line %d = %q, want %q", i, line, want)
				}
			}
			files := all[3:]
			before := snapshot(t, files)
			if findings := validate.Files([]string{files[0]}); validate.HasErrors(findings) {
				t.Fatalf("generated config.yaml does not validate: %+v", findings)
			}
			for _, name := range schema.Names() {
				want, err := schema.Bytes(name)
				if err != nil {
					t.Fatal(err)
				}
				assertSameBytes(t, filepath.Join(store, "schema", name), string(want))
			}

			stdout2, _, err := runInit(t, false, nil, "--store", store, "--yes")
			if err != nil {
				t.Fatalf("second init: %v", err)
			}
			if strings.TrimSpace(stdout2) != "" {
				t.Fatalf("second init should be silent, got %q", stdout2)
			}
			for _, path := range files {
				assertSameBytes(t, path, string(before[path]))
			}
		})
	}
}

// TestInitNoOverwrite: a pre-existing config, schema or card keeps its exact
// bytes; init only reports the paths it actually created.
func TestInitNoOverwrite(t *testing.T) {
	const card = "---\nschema_version: 1\n---\nseeded machine body\n"
	cases := []struct {
		name          string
		seed          map[string]string
		wantCreated   int
		wantUntouched []string
	}{
		{
			name:          "existing config",
			seed:          map[string]string{"config.yaml": "schema_version: 7\n"},
			wantCreated:   4,
			wantUntouched: []string{"config.yaml"},
		},
		{
			name:          "existing schema",
			seed:          map[string]string{"schema/machine.schema.json": "{\"seeded\":true}\n"},
			wantCreated:   3,
			wantUntouched: []string{"schema/machine.schema.json"},
		},
		{
			name:          "existing card",
			seed:          map[string]string{"machines/seeded.yaml": card},
			wantCreated:   4,
			wantUntouched: []string{"machines/seeded.yaml"},
		},
		{
			name: "all seeded files",
			seed: map[string]string{
				"config.yaml":                "schema_version: 9\n",
				"schema/config.schema.json":  "{\"seeded\":\"config\"}\n",
				"schema/machine.schema.json": "{\"seeded\":\"machine\"}\n",
				"machines/seeded.yaml":       card,
			},
			wantCreated:   0,
			wantUntouched: []string{"config.yaml", "schema/config.schema.json", "schema/machine.schema.json", "machines/seeded.yaml"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := filepath.Join(t.TempDir(), "store")
			for rel, content := range tc.seed {
				path := filepath.Join(store, rel)
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			stdout, _, err := runInit(t, false, nil, "--store", store, "--yes")
			if err != nil {
				t.Fatalf("init: %v", err)
			}
			lines := createdLines(t, stdout)
			if len(lines) != tc.wantCreated {
				t.Fatalf("init printed %d created lines, want %d: %q", len(lines), tc.wantCreated, lines)
			}
			for _, line := range lines {
				for _, rel := range tc.wantUntouched {
					path := filepath.Join(store, rel)
					if strings.Contains(line, path) {
						t.Fatalf("init reported an existing path as created: %q", line)
					}
				}
			}
			for _, rel := range tc.wantUntouched {
				path := filepath.Join(store, rel)
				assertSameBytes(t, path, tc.seed[rel])
			}
			for _, path := range initPathList(store)[3:] {
				if _, err := os.Lstat(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
					t.Fatalf("inspect %s: %v", path, err)
				}
			}
		})
	}
}

// TestInitDryRun: --dry-run, a missing terminal without --yes and a terminal
// answer of "no" all produce the same preview and no filesystem writes.
func TestInitDryRun(t *testing.T) {
	cases := []struct {
		name      string
		tty       bool
		input     string
		args      []string
		wantLines int
		wantInErr string
		seedCard  bool
	}{
		{
			name:      "dry-run with yes",
			args:      []string{"--dry-run", "--yes"},
			wantLines: 6,
		},
		{
			name:      "no terminal without yes",
			wantLines: 6,
			wantInErr: "preview only",
		},
		{
			name:      "terminal answers no",
			tty:       true,
			input:     "n\n",
			wantLines: 6,
		},
		{
			name:      "dry-run preserves a seeded card",
			args:      []string{"--dry-run", "--yes"},
			wantLines: 4,
			seedCard:  true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := filepath.Join(t.TempDir(), "store")
			cardPath := filepath.Join(store, "machines", "seeded.yaml")
			const card = "---\nschema_version: 1\n---\nkeep me\n"
			if tc.seedCard {
				if err := os.MkdirAll(filepath.Dir(cardPath), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(cardPath, []byte(card), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			args := append([]string{"--store", store}, tc.args...)
			var stdin io.Reader
			if tc.input != "" {
				stdin = strings.NewReader(tc.input)
			}
			stdout, stderr, err := runInit(t, tc.tty, stdin, args...)
			if err != nil {
				t.Fatalf("init: %v", err)
			}
			lines := createdLines(t, stdout)
			if len(lines) != tc.wantLines {
				t.Fatalf("preview printed %d lines, want %d: %q", len(lines), tc.wantLines, lines)
			}
			for _, line := range lines {
				if !strings.HasPrefix(line, "init: would create ") {
					t.Fatalf("preview wrote instead of planning: %q", line)
				}
			}
			if tc.wantInErr != "" && !strings.Contains(stderr, tc.wantInErr) {
				t.Fatalf("stderr %q does not contain %q", stderr, tc.wantInErr)
			}
			for _, path := range []string{
				filepath.Join(store, "config.yaml"),
				filepath.Join(store, "schema", schema.ConfigFile),
				filepath.Join(store, "schema", schema.MachineFile),
			} {
				if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
					t.Fatalf("preview created %s (lstat err %v)", path, err)
				}
			}
			if tc.seedCard {
				assertSameBytes(t, cardPath, card)
			}
		})
	}
}

// TestAtomicCreateNoClobber: a new file is published once; an existing file
// or symlink is refused with fs.ErrExist and keeps its bytes. No temp file
// survives either path.
func TestAtomicCreateNoClobber(t *testing.T) {
	const (
		data     = "new content\n"
		oldData  = "original content\n"
		tempGlob = ".james-init-*"
	)
	cases := []struct {
		name    string
		seed    string // none, file, symlink
		wantErr bool
	}{
		{name: "new file", seed: "none"},
		{name: "existing file", seed: "file", wantErr: true},
		{name: "existing symlink", seed: "symlink", wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "target.yaml")
			target := filepath.Join(dir, "link-target.yaml")
			switch tc.seed {
			case "file":
				if err := os.WriteFile(path, []byte(oldData), 0o644); err != nil {
					t.Fatal(err)
				}
			case "symlink":
				if err := os.WriteFile(target, []byte(oldData), 0o644); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(target, path); err != nil {
					t.Fatal(err)
				}
			}

			err := createNoClobber(path, []byte(data))
			if tc.wantErr {
				if !errors.Is(err, fs.ErrExist) {
					t.Fatalf("create over existing path returned %v, want fs.ErrExist", err)
				}
			} else {
				if err != nil {
					t.Fatalf("create new file: %v", err)
				}
				info, err := os.Lstat(path)
				if err != nil {
					t.Fatal(err)
				}
				if !info.Mode().IsRegular() || info.Mode().Perm() != 0o644 {
					t.Fatalf("created file mode = %s, want regular 0644", info.Mode())
				}
				assertSameBytes(t, path, data)
			}
			if tc.seed != "none" {
				check := path
				if tc.seed == "symlink" {
					check = target
				}
				assertSameBytes(t, check, oldData)
			}
			leftovers, err := filepath.Glob(filepath.Join(dir, tempGlob))
			if err != nil {
				t.Fatal(err)
			}
			if len(leftovers) != 0 {
				t.Fatalf("temp files left behind: %v", leftovers)
			}
		})
	}
}
