package catalog_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/algoboy-kevin/go-james/internal/catalog"
)

// writeImages writes one image table under a temp dir and returns its path.
func writeImages(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "images.json")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestLoadImagesMissingFileIsAnEmptyTable pins the one absent-file rule: a
// store that never declared an image drafts cards, it just prints no command.
// A missing table is never a guessed image.
func TestLoadImagesMissingFileIsAnEmptyTable(t *testing.T) {
	table, err := catalog.LoadImages(filepath.Join(t.TempDir(), "absent.json"))
	if err != nil {
		t.Fatalf("LoadImages on a missing file: %v", err)
	}
	if len(table.Images) != 0 {
		t.Fatalf("missing file yielded %d images, want 0", len(table.Images))
	}
	if _, ok := table.Resolve("aws", "us-east-1", "arm64"); ok {
		t.Fatal("an empty table resolved an image")
	}
	if _, err := catalog.LoadImages(""); err != nil {
		t.Fatalf("LoadImages(\"\") : %v", err)
	}
}

// TestImageTableResolvesRegionAndArch pins the key shape: one image per
// provider, region AND arch, so an arm64 card never prints an x86_64 AMI.
func TestImageTableResolvesRegionAndArch(t *testing.T) {
	path := writeImages(t, `{"schema_version":"1.0","images":{
		"aws/us-east-1/arm64":"ami-0123456789abcdef0",
		"aws/us-east-1/x86_64":"ami-0fedcba9876543210"
	}}`)
	table, err := catalog.LoadImages(path)
	if err != nil {
		t.Fatalf("LoadImages: %v", err)
	}
	arm, ok := table.Resolve("aws", "us-east-1", "arm64")
	if !ok || arm != "ami-0123456789abcdef0" {
		t.Fatalf("arm64 resolve = %q, %v", arm, ok)
	}
	x86, ok := table.Resolve("aws", "us-east-1", "x86_64")
	if !ok || x86 != "ami-0fedcba9876543210" {
		t.Fatalf("x86_64 resolve = %q, %v", x86, ok)
	}
	if _, ok := table.Resolve("aws", "eu-west-1", "arm64"); ok {
		t.Fatal("an unlisted region resolved an image")
	}
	if _, ok := table.Resolve("digitalocean", "us-east-1", "arm64"); ok {
		t.Fatal("an unlisted provider resolved an image")
	}
	if got := catalog.ImageKey("aws", "us-east-1", "arm64"); got != "aws/us-east-1/arm64" {
		t.Fatalf("ImageKey = %q", got)
	}
}

// TestImageTableRefusals proves every malformed table is a refusal rather than
// a silent empty one: a table the operator wrote and james cannot read must be
// reported, or an image typo would look like "no image known".
func TestImageTableRefusals(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{"unknown key", `{"schema_version":"1.0","images":{"aws/us-east-1/arm64":"ami-0123456789abcdef0"},"extra":1}`, "extra"},
		{"wrong version", `{"schema_version":"2.0","images":{}}`, "schema_version"},
		{"empty document", `  `, "empty document"},
		{"key without arch", `{"schema_version":"1.0","images":{"aws/us-east-1":"ami-0123456789abcdef0"}}`, "<provider>/<region>/<arch>"},
		{"blank region", `{"schema_version":"1.0","images":{"aws//arm64":"ami-0123456789abcdef0"}}`, "non-empty"},
		{"empty value", `{"schema_version":"1.0","images":{"aws/us-east-1/arm64":""}}`, "non-empty image id"},
		{"duplicate key", `{"schema_version":"1.0","images":{"aws/us-east-1/arm64":"ami-0123456789abcdef0","aws/us-east-1/arm64":"ami-0123456789abcdef1"}}`, "duplicate"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := writeImages(t, tc.body)
			_, err := catalog.LoadImages(path)
			if err == nil {
				t.Fatalf("%s was accepted", tc.name)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q does not name %q", err, tc.want)
			}
		})
	}
}
