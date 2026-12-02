// File account_test.go: the JMS-68 acceptance for the resolved AWS account.
//
// Every test here is new with JMS-68 and lives in its own file so the line
// numbers of the existing citations in docs/requirements keep pointing at the
// lines they were written against. The helpers (card, drifted, scriptedRunner,
// dirSyncStore, executeSync) are the ones sync_test.go already defines in the
// same package.

package cmd

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/algoboy-kevin/go-james/internal/runner"
)

// configStore seeds a real directory store with config.yaml and one AWS card,
// so the account resolver reads a config exactly as it does for an owner.
func configStore(t *testing.T, account string) string {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "machines"), 0o755); err != nil {
		t.Fatal(err)
	}
	config := "schema_version: 1\n" +
		"adapters:\n" +
		"  - name: aws\n" +
		"    account: " + account + "\n" +
		"    regions: [ap-northeast-1]\n" +
		"defaults:\n" +
		"  adapter: \"\"\n" +
		"  max_age: 24h\n" +
		"  cost_source: catalog\n"
	if err := os.WriteFile(filepath.Join(root, "config.yaml"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "machines", "aws-prod-web-1.yaml"),
		[]byte(card("aws", drifted(), "2026-12-01T00:00:00Z")), 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

// TestSyncUsesConfiguredAccount is the JMS-68 front-door acceptance: a store
// whose config names `kevin` makes plain `james sync --adapter aws` issue
// `--profile kevin` with no --account flag anywhere in the argv.
func TestSyncUsesConfiguredAccount(t *testing.T) {
	root := configStore(t, "kevin")
	fake := &scriptedRunner{results: []runner.Result{{Stdout: []byte(cliDescribePayload)}}}

	stdout, _, err := executeSync(SyncDeps{
		Store: dirSyncStore{root: root}, StoreRoot: root,
		Now: time.Unix(0, 0).UTC(), Runner: fake,
	}, "--adapter", "aws", "--region", "ap-northeast-1")
	if err != nil {
		t.Fatalf("sync with a configured account: %v", err)
	}
	if !strings.Contains(stdout, "2 proposal(s)") {
		t.Errorf("sync did not print the proposals:\n%s", stdout)
	}
	if len(fake.calls) != 1 {
		t.Fatalf("runner calls = %d; want exactly one read", len(fake.calls))
	}
	wantArgs := []string{"--profile", "kevin", "--region", "ap-northeast-1",
		"ec2", "describe-instances", "--instance-ids", testProviderID, "--output", "json"}
	if !sameStrings(fake.calls[0].Args, wantArgs) {
		t.Errorf("args = %q; want %q", fake.calls[0].Args, wantArgs)
	}
	for _, arg := range fake.calls[0].Args {
		if arg == "--account" {
			t.Errorf("argv carries --account: %q", fake.calls[0].Args)
		}
	}
}

// TestSyncExplicitAccountOverridesConfig proves --account wins over the store
// config: kevin is configured, other-profile is passed, and the argv uses the
// flag.
func TestSyncExplicitAccountOverridesConfig(t *testing.T) {
	root := configStore(t, "kevin")
	fake := &scriptedRunner{results: []runner.Result{{Stdout: []byte(cliDescribePayload)}}}

	_, _, err := executeSync(SyncDeps{
		Store: dirSyncStore{root: root}, StoreRoot: root,
		Now: time.Unix(0, 0).UTC(), Runner: fake,
	}, "--adapter", "aws", "--account", "other-profile", "--region", "ap-northeast-1")
	if err != nil {
		t.Fatalf("sync with an explicit account: %v", err)
	}
	if len(fake.calls) != 1 {
		t.Fatalf("runner calls = %d; want exactly one read", len(fake.calls))
	}
	if got := fake.calls[0].Args; len(got) < 2 || got[0] != "--profile" || got[1] != "other-profile" {
		t.Errorf("args = %q; want --profile other-profile from the flag", got)
	}
}

// TestResolveAccountPrecedence pins the resolver rule in one place: flag,
// then the config entry for the adapter name, then "default" (including a
// store with no config at all, and a test's injected store with no root).
func TestResolveAccountPrecedence(t *testing.T) {
	kevin := configStore(t, "kevin")
	cases := []struct {
		name    string
		root    string
		flag    string
		adapter string
		want    string
	}{
		{"flag wins", kevin, "other-profile", "aws", "other-profile"},
		{"config entry", kevin, "", "aws", "kevin"},
		{"adapter not configured", kevin, "", "digitalocean", "default"},
		{"no config in store", "", "", "aws", "default"},
		{"empty root", "", "", "aws", "default"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := resolveAccount(tc.root, tc.flag, tc.adapter)
			if err != nil {
				t.Fatalf("resolveAccount: %v", err)
			}
			if got != tc.want {
				t.Errorf("resolveAccount(%q, %q, %q) = %q; want %q", tc.root, tc.flag, tc.adapter, got, tc.want)
			}
		})
	}
}

// TestSyncRefusesCredentialShapedConfiguredAccount proves a credential value
// in adapters[].account is refused before any argv exists and is never echoed
// in the refusal text.
func TestSyncRefusesCredentialShapedConfiguredAccount(t *testing.T) {
	const secret = "AKIAIOSFODNN7EXAMPLE"
	root := configStore(t, secret)
	fake := &scriptedRunner{}

	stdout, _, err := executeSync(SyncDeps{
		Store: dirSyncStore{root: root}, StoreRoot: root,
		Now: time.Unix(0, 0).UTC(), Runner: fake,
	}, "--adapter", "aws", "--region", "ap-northeast-1")
	if err == nil {
		t.Fatal("a credential-shaped configured account was accepted")
	}
	if len(fake.calls) != 0 {
		t.Errorf("runner calls = %d; a refused account must not start a process", len(fake.calls))
	}
	if strings.Contains(err.Error()+stdout, secret) {
		t.Errorf("the refused value was echoed: err=%q stdout=%q", err, stdout)
	}
}

// TestBinarySyncUsesConfiguredProfile is the real-binary acceptance for
// JMS-68: it builds cmd/james, puts a fake `aws` on PATH, points HOME at a
// scratch store whose config names `kevin`, and runs the shipped argv with no
// --account flag. The fake records every argv, so the assertion is on what the
// process actually executed, not on an in-process builder.
func TestBinarySyncUsesConfiguredProfile(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go toolchain not on PATH")
	}
	work := t.TempDir()
	binary := filepath.Join(work, "james")
	build := exec.Command("go", "build", "-o", binary, "./cmd/james")
	build.Dir = "../.."
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build james: %v\n%s", err, out)
	}

	home := t.TempDir()
	store := filepath.Join(home, ".james")
	if err := os.MkdirAll(filepath.Join(store, "machines"), 0o755); err != nil {
		t.Fatal(err)
	}
	config := "schema_version: 1\n" +
		"adapters:\n" +
		"  - name: aws\n" +
		"    account: kevin\n" +
		"    regions: [ap-northeast-1]\n" +
		"defaults:\n" +
		"  adapter: \"\"\n" +
		"  max_age: 24h\n" +
		"  cost_source: catalog\n"
	if err := os.WriteFile(filepath.Join(store, "config.yaml"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(store, "machines", "aws-prod-web-1.yaml"),
		[]byte(card("aws", drifted(), "2026-12-01T00:00:00Z")), 0o644); err != nil {
		t.Fatal(err)
	}

	payload := filepath.Join(work, "describe.json")
	if err := os.WriteFile(payload, []byte(cliDescribePayload), 0o644); err != nil {
		t.Fatal(err)
	}
	argvLog := filepath.Join(work, "aws-argv.log")
	fakeDir := filepath.Join(work, "bin")
	if err := os.MkdirAll(fakeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"$JAMES_TEST_ARGV_LOG\"\ncat \"$JAMES_TEST_STDOUT\"\n"
	if err := os.WriteFile(filepath.Join(fakeDir, "aws"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	run := exec.Command(binary, "sync", "--adapter", "aws", "--region", "ap-northeast-1", "--json")
	run.Env = append(os.Environ(),
		"HOME="+home,
		"PATH="+fakeDir+string(os.PathListSeparator)+os.Getenv("PATH"),
		"JAMES_TEST_ARGV_LOG="+argvLog,
		"JAMES_TEST_STDOUT="+payload,
	)
	var stdout, stderr strings.Builder
	run.Stdout = &stdout
	run.Stderr = &stderr
	if err := run.Run(); err != nil {
		t.Fatalf("james sync: %v\nstdout=%s\nstderr=%s", err, stdout.String(), stderr.String())
	}

	raw, err := os.ReadFile(argvLog)
	if err != nil {
		t.Fatalf("the fake aws was never called: %v\nstdout=%s\nstderr=%s", err, stdout.String(), stderr.String())
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 1 {
		t.Fatalf("fake aws calls = %d; want exactly one describe:\n%s", len(lines), raw)
	}
	want := "--profile kevin --region ap-northeast-1 ec2 describe-instances " +
		"--instance-ids " + testProviderID + " --output json"
	if lines[0] != want {
		t.Errorf("aws argv = %q; want %q", lines[0], want)
	}
	if strings.Contains(lines[0], "--account") {
		t.Errorf("aws argv carries --account: %q", lines[0])
	}
	if !strings.Contains(stdout.String(), `"ok":true`) {
		t.Errorf("sync --json did not report success: %s", stdout.String())
	}
}
