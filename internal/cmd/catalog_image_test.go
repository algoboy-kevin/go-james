package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// R57: the image a draft launches can be recorded through a verb, so the printed
// provisioning command resolves without anyone hand-editing images.json.

func setImageDeps(store string, stamp string) catalogDeps {
	return catalogDeps{store: store, now: func() string { return stamp }}
}

// TestR57SetImageUnblocksThePrintedCommand is R57.1: record the image, and the
// very next `new` in that region and architecture prints the runnable command
// instead of refusing.
func TestR57SetImageUnblocksThePrintedCommand(t *testing.T) {
	store := newTestStore(t)

	// Before: no image is recorded, so no command is printed.
	before, _, err, _ := runNew(t, store,
		"--adapter", "aws", "--region", "us-east-1", "--spec", "t4g.micro",
		"--key-pointer", "~/.ssh/web-1.pem", "unblocked")
	if err != nil {
		t.Fatalf("new before set-image: %v", err)
	}
	if strings.Contains(before, "--image-id") {
		t.Fatalf("a command was printed with no image recorded:\n%s", before)
	}

	out, err := runCommand(newCatalogSetImageVerb(setImageDeps(store, "2026-12-09T00:00:00Z")),
		"--region", "us-east-1", "--arch", "arm64", "--ami", "ami-0123456789abcdef0",
		"--how", "aws ec2 describe-images --owners amazon")
	if err != nil {
		t.Fatalf("set-image: %v", err)
	}
	if !strings.Contains(out, "aws/us-east-1/arm64 -> ami-0123456789abcdef0") {
		t.Fatalf("set-image output = %q, want the key and the id", out)
	}

	// After: the same card shape prints the command with that image.
	stdout, _, err, _ := runNew(t, store,
		"--adapter", "aws", "--region", "us-east-1", "--spec", "t4g.micro", "--provider-key", "web-1",
		"--key-pointer", "~/.ssh/web-1.pem", "unblocked")
	if err != nil {
		t.Fatalf("new after set-image: %v", err)
	}
	if !strings.Contains(stdout, "--image-id ami-0123456789abcdef0") {
		t.Fatalf("new did not resolve the recorded image:\n%s", stdout)
	}
}

// TestR57BadImageRefusesAndWritesNothing is R57.2: a malformed id is refused,
// the refusal names the expected form, and the table stays byte-identical.
func TestR57BadImageRefusesAndWritesNothing(t *testing.T) {
	store := newTestStore(t)
	path := filepath.Join(store, imagesFileName)
	if err := os.WriteFile(path, []byte(`{"schema_version":"1.0","images":{}}`), 0o644); err != nil {
		t.Fatalf("seed table: %v", err)
	}
	before := fileMD5(t, path)

	_, err := runCommand(newCatalogSetImageVerb(setImageDeps(store, "2026-12-09T00:00:00Z")),
		"--region", "us-east-1", "--arch", "arm64", "--ami", "nb-1234", "--how", "aws ec2 describe-images")
	if err == nil {
		t.Fatal("a malformed image id was accepted")
	}
	if !strings.Contains(err.Error(), "AMI") {
		t.Fatalf("refusal %q does not name the expected id form", err)
	}
	if after := fileMD5(t, path); after != before {
		t.Fatalf("a refused set-image rewrote the table: %s -> %s", before, after)
	}

	// A missing --how is refused the same way: the source is part of the record.
	if _, err := runCommand(newCatalogSetImageVerb(setImageDeps(store, "2026-12-09T00:00:00Z")),
		"--region", "us-east-1", "--arch", "arm64", "--ami", "ami-0123456789abcdef0"); err == nil {
		t.Fatal("an image with no source was accepted")
	}
	if after := fileMD5(t, path); after != before {
		t.Fatalf("a source-less set-image rewrote the table: %s -> %s", before, after)
	}
}

// TestR57ShowImagePrintsTheSource is R57.3: the recorded image is printed with
// the source and date that established it.
func TestR57ShowImagePrintsTheSource(t *testing.T) {
	store := newTestStore(t)
	deps := setImageDeps(store, "2026-12-09T10:11:12Z")
	if _, err := runCommand(newCatalogSetImageVerb(deps),
		"--region", "us-east-1", "--arch", "arm64", "--ami", "ami-0123456789abcdef0",
		"--how", "aws ec2 describe-images --owners amazon"); err != nil {
		t.Fatalf("set-image: %v", err)
	}
	out, err := runCommand(newCatalogShowImageVerb(catalogDeps{store: store}))
	if err != nil {
		t.Fatalf("show-image: %v", err)
	}
	for _, want := range []string{
		"aws/us-east-1/arm64: ami-0123456789abcdef0",
		"aws ec2 describe-images --owners amazon",
		"2026-12-09",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("show-image output %q does not carry %q", out, want)
		}
	}

	// A store with no recorded image says so, and says which command records one.
	empty := newTestStore(t)
	none, err := runCommand(newCatalogShowImageVerb(catalogDeps{store: empty}))
	if err != nil {
		t.Fatalf("show-image on an empty table: %v", err)
	}
	if !strings.Contains(none, "none recorded") || !strings.Contains(none, "catalog set-image") {
		t.Fatalf("empty table output = %q, want none recorded + the recording verb", none)
	}
}
