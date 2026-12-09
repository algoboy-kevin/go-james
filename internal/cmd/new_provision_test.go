package cmd

import (
	"errors"

	"github.com/algoboy-kevin/go-james/internal/adapter"
	"github.com/algoboy-kevin/go-james/internal/model"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// provisionImages is the offline image table a temp store declares; the AMI is a fixture.
const provisionImages = `{"schema_version":"1.0","images":{"aws/us-east-1/arm64":"ami-0123456789abcdef0"}}`

// declareImages writes the offline image table into a temp store.
func declareImages(t *testing.T, store, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(store, imagesFileName), []byte(body), 0o644); err != nil {
		t.Fatalf("write %s: %v", imagesFileName, err)
	}
}

// TestNewPrintsTheProvisioningCommand is R56.1: a card whose inputs all resolve
// prints one runnable provider command, with every value taken from the card.
func TestNewPrintsTheProvisioningCommand(t *testing.T) {
	store := newTestStore(t)
	declareImages(t, store, provisionImages)

	stdout, _, err, plans := runNew(t, store,
		"--adapter", "aws", "--region", "us-east-1", "--spec", "t4g.small", "--provider-key", "web-1",
		"--key-pointer", "~/.ssh/web-1.pem",
		"--storage-gb", "20", "--volume-type", "gp3",
		"prod web")
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	if len(plans) != 1 {
		t.Fatalf("write plans = %d, want 1", len(plans))
	}
	id := plans[0].ID
	for _, want := range []string{
		"aws --profile default --region us-east-1 ec2 run-instances",
		"--image-id ami-0123456789abcdef0",
		"--instance-type t4g.small",
		"--key-name web-1",
		"Key=" + cardTagKeyForTest + ",Value=" + id,
		"--block-device-mappings",
		"VolumeSize=20",
		"VolumeType=gp3",
		"--output json",
		"then: james sync",
	} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("stdout does not carry %q:\n%s", want, stdout)
		}
	}
	// The command is one continued block: every line but the last ends in a
	// backslash, so it runs as printed (S19 §5).
	if !strings.Contains(stdout, " \\\n") {
		t.Fatalf("the command is not printed as a continued block:\n%s", stdout)
	}
	// The card records the declared inputs the command was resolved from.
	doc := frontMatter(t, plans[0].Path)
	declared, _ := doc["declared"].(map[string]any)
	if declared["key_pointer"] != "~/.ssh/web-1.pem" {
		t.Errorf("card key_pointer = %v", declared["key_pointer"])
	}
	if declared["storage_gb"] != 20 || declared["volume_type"] != "gp3" {
		t.Errorf("card disk = %v %v", declared["storage_gb"], declared["volume_type"])
	}
	if got := findings(t, plans[0].Path); len(got) != 0 {
		t.Fatalf("the written card fails validate: %v", got)
	}
}

// cardTagKeyForTest mirrors adapter.CardTagKey so this file does not have to
// import the adapter package for one constant; the sync test asserts the same
// spelling against a real read.
const cardTagKeyForTest = "james:id"

// TestNewPrintsNoCommandWithoutAKeyPointer is R56.4's canonical case: no
// key_pointer prints no command and names the field and the verb that supplies
// it.
func TestNewPrintsNoCommandWithoutAKeyPointer(t *testing.T) {
	store := newTestStore(t)
	declareImages(t, store, provisionImages)

	stdout, _, err, plans := runNew(t, store,
		"--adapter", "aws", "--region", "us-east-1", "--spec", "t4g.small", "no key")
	if err != nil {
		t.Fatalf("new without a key pointer: %v", err)
	}
	if len(plans) != 1 {
		t.Fatalf("write plans = %d, want 1", len(plans))
	}
	if strings.Contains(stdout, "aws --profile") {
		t.Fatalf("a card with no key_pointer printed a command:\n%s", stdout)
	}
	for _, want := range []string{
		"no command printed",
		"missing: key_pointer",
		"supply:  james set " + plans[0].ID + " key_pointer=",
	} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("stdout does not carry %q:\n%s", want, stdout)
		}
	}
}

// TestNewPrintsNoCommandWithoutAnImage proves the image half of R56.4: a card
// whose region+arch has no entry in the offline table prints no command and
// names the image, rather than inventing an AMI.
func TestNewPrintsNoCommandWithoutAnImage(t *testing.T) {
	store := newTestStore(t)

	stdout, _, err, plans := runNew(t, store,
		"--adapter", "aws", "--region", "us-east-1", "--spec", "t4g.small",
		"--key-pointer", "keys/web-1.pem", "no image")
	if err != nil {
		t.Fatalf("new without an image: %v", err)
	}
	if len(plans) != 1 {
		t.Fatalf("write plans = %d, want 1", len(plans))
	}
	if strings.Contains(stdout, "--image-id") {
		t.Fatalf("a card with no resolvable image printed a command:\n%s", stdout)
	}
	for _, want := range []string{
		"no command printed",
		"missing: image for aws/us-east-1/arm64",
		"catalog set-image --region us-east-1 --arch arm64",
	} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("stdout does not carry %q:\n%s", want, stdout)
		}
	}
}

// TestNewPrintsNoCommandWithoutASize proves the size half: a new card's size
// comes from a catalog spec, so a draft with no --spec names size and the flag
// that supplies it.
func TestNewPrintsNoCommandWithoutASize(t *testing.T) {
	store := newTestStore(t)
	declareImages(t, store, provisionImages)

	stdout, _, err, plans := runNew(t, store,
		"--adapter", "aws", "--region", "us-east-1", "--key-pointer", "keys/web-1.pem", "no size")
	if err != nil {
		t.Fatalf("new without a spec: %v", err)
	}
	if len(plans) != 1 {
		t.Fatalf("write plans = %d, want 1", len(plans))
	}
	if strings.Contains(stdout, "aws --profile") {
		t.Fatalf("a card with no size printed a command:\n%s", stdout)
	}
	for _, want := range []string{"missing: size", "supply:  james new --spec"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("stdout does not carry %q:\n%s", want, stdout)
		}
	}
}

// TestNewRefusesADiskWithoutAVolumeType is the one flag-level refusal of a
// provisioning input: a size with no type would make the printed command choose
// a volume type the card never declared, so nothing is written.
func TestNewRefusesADiskWithoutAVolumeType(t *testing.T) {
	store := newTestStore(t)
	declareImages(t, store, provisionImages)

	_, stderr, err, plans := runNew(t, store,
		"--adapter", "aws", "--spec", "t4g.small", "--storage-gb", "20", "no type")
	if err == nil {
		t.Fatal("new accepted a disk size with no volume type")
	}
	if len(plans) != 0 {
		t.Fatalf("a refused new reached the write sink: %+v", plans)
	}
	if !strings.Contains(stderr, "volume_type") || !strings.Contains(stderr, "--volume-type") {
		t.Fatalf("the refusal does not name the input and the flag:\n%s", stderr)
	}
	entries, readErr := os.ReadDir(filepath.Join(store, "machines"))
	if readErr != nil {
		t.Fatal(readErr)
	}
	if len(entries) != 0 {
		t.Fatalf("a refused new wrote %d file(s)", len(entries))
	}
}

// TestNewRunsNoProviderCommand is R56.3: the verb prints the command and stops.
// Every `aws` on PATH is a recorder, so any process the verb started would leave
// a log line - and the log must not exist.
func TestNewRunsNoProviderCommand(t *testing.T) {
	store := newTestStore(t)
	declareImages(t, store, provisionImages)
	tmp := t.TempDir()
	logPath := filepath.Join(tmp, "aws-calls.log")
	binDir := filepath.Join(tmp, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> '" + logPath + "'\n"
	if err := os.WriteFile(filepath.Join(binDir, "aws"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir)

	stdout, _, err, _ := runNew(t, store,
		"--adapter", "aws", "--region", "us-east-1", "--spec", "t4g.small", "--provider-key", "web-1",
		"--key-pointer", "keys/web-1.pem", "no spawn")
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	if !strings.Contains(stdout, "ec2 run-instances") {
		t.Fatalf("the command was not printed, so the no-spawn proof proves nothing:\n%s", stdout)
	}
	if _, statErr := os.Lstat(logPath); !errors.Is(statErr, fs.ErrNotExist) {
		raw, _ := os.ReadFile(logPath)
		t.Fatalf("new started a provider command (%v): %q", statErr, raw)
	}
}

// TestNewImageTableIsReadOnlyAndOptional proves a store with no image table
// still drafts cards: the absent table is "no image known", never a refusal of
// the draft itself.
func TestNewImageTableIsReadOnlyAndOptional(t *testing.T) {
	store := newTestStore(t)

	stdout, _, err, plans := runNew(t, store, "--adapter", "aws", "no table")
	if err != nil {
		t.Fatalf("new with no image table: %v", err)
	}
	if len(plans) != 1 {
		t.Fatalf("write plans = %d, want 1", len(plans))
	}
	if !strings.Contains(stdout, "new: wrote ") {
		t.Fatalf("new did not write the card:\n%s", stdout)
	}
	if _, statErr := os.Lstat(filepath.Join(store, imagesFileName)); !errors.Is(statErr, fs.ErrNotExist) {
		t.Fatalf("new created an image table (lstat err %v)", statErr)
	}
}

// TestNewPrintsNoCommandForAnotherAdapter keeps the printed command an AWS
// contract (S19 §1): a DigitalOcean draft still scaffolds, and the output says
// why it prints nothing rather than inventing a doctl command.
func TestNewPrintsNoCommandForAnotherAdapter(t *testing.T) {
	store := newTestStore(t)
	stdout, _, err, plans := runNew(t, store, "--adapter", "digitalocean", "droplet")
	if err != nil {
		t.Fatalf("new --adapter digitalocean: %v", err)
	}
	if len(plans) != 1 {
		t.Fatalf("write plans = %d, want 1", len(plans))
	}
	if strings.Contains(stdout, "aws --profile") {
		t.Fatalf("a digitalocean draft printed an aws command:\n%s", stdout)
	}
	if !strings.Contains(stdout, "no command printed for") || !strings.Contains(stdout, "digitalocean") {
		t.Fatalf("stdout does not explain the missing command:\n%s", stdout)
	}
}

// fullyDeclaredBlockV180 is the exact provision block the tip binary
// (6ee18a3) printed for the fully declared card, captured before the adapter
// method existed. R58.2 moves where the string is built, not what it says:
// every line, every note and the trailing sync hint must stay byte-identical.
const fullyDeclaredBlockV180 = `provision: run this to obtain the instance; james launched nothing:
    aws --profile default --region us-east-1 ec2 run-instances \
        --image-id ami-0123456789abcdef0 \
        --instance-type t4g.small \
        --key-name web-1 \
        --tag-specifications 'ResourceType=instance,Tags=[{Key=james:id,Value=aws-prod-web-1},{Key=Name,Value=prod web}]' \
        --block-device-mappings 'DeviceName=/dev/xvda,Ebs={VolumeSize=20,VolumeType=gp3}' \
        --security-group-ids sg-0a1b2c3d \
        --subnet-id subnet-0a1b2c3d \
        --output json
  note: the block-device mapping names /dev/xvda as the root device; adjust it if your image differs.
  then: james sync  (it proposes adopting an instance tagged james:id=aws-prod-web-1 into this card)
`

// TestNewPrintsTheAdapterBlockByteIdentical is R58.2: for a fully declared AWS
// card the printed provision block equals the v1.7.0 capture byte for byte.
func TestNewPrintsTheAdapterBlockByteIdentical(t *testing.T) {
	store := newTestStore(t)
	declareImages(t, store, provisionImages)

	stdout, stderr, err, plans := runNew(t, store,
		"--adapter", "aws", "--region", "us-east-1", "--spec", "t4g.small",
		"--key-pointer", "~/.ssh/web-1.pem", "--provider-key", "web-1",
		"--network-group", provGroup, "--network-subnet", provSubnet,
		"--storage-gb", "20", "--volume-type", "gp3", "prod web")
	if err != nil {
		t.Fatalf("new: %v (stderr %s)", err, stderr)
	}
	if len(plans) != 1 {
		t.Fatalf("write plans = %d, want 1", len(plans))
	}
	start := strings.Index(stdout, "provision:")
	end := strings.Index(stdout, "next step:")
	if start < 0 || end < start {
		t.Fatalf("stdout has no provision block followed by the next step:\n%s", stdout)
	}
	if got := stdout[start:end]; got != fullyDeclaredBlockV180 {
		t.Fatalf("the provision block is not byte-identical to the tip binary\n--- got ---\n%s\n--- want ---\n%s", got, fullyDeclaredBlockV180)
	}
}

// TestCmdConstructsNoProviderProvisionFlag is R58.3: the absence is checked on
// the package's production source, so a literal that reappears fails the build
// even if no test exercises the path. Test files are excluded because they
// assert the expected text.
func TestCmdConstructsNoProviderProvisionFlag(t *testing.T) {
	forbidden := []string{
		"run-instances",
		"--image-id",
		"--instance-type",
		"--key-name",
		"--tag-specifications",
		"--block-device-mappings",
		"--security-group-ids",
		"--subnet-id",
		"--profile",
	}
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read package dir: %v", err)
	}
	scanned := 0
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, readErr := os.ReadFile(name)
		if readErr != nil {
			t.Fatalf("read %s: %v", name, readErr)
		}
		scanned++
		for _, literal := range forbidden {
			if containsToken(string(src), literal) {
				t.Errorf("%s constructs the provider flag literal %q; the provision command belongs to internal/adapter (R58)", name, literal)
			}
		}
	}
	if scanned < 10 {
		t.Fatalf("scanned %d production file(s); the grep cannot prove an absence on that little source", scanned)
	}
}

// containsToken reports whether src carries literal as a whole token, so the
// catalog's `--image-ids` describe hint is not mistaken for the provision
// command's `--image-id`.
func containsToken(src string, literal string) bool {
	for offset := 0; offset < len(src); {
		index := strings.Index(src[offset:], literal)
		if index < 0 {
			return false
		}
		end := offset + index + len(literal)
		if end >= len(src) || !tokenByte(src[end]) {
			return true
		}
		offset = end
	}
	return false
}

func tokenByte(b byte) bool {
	switch {
	case b >= 'a' && b <= 'z', b >= 'A' && b <= 'Z', b >= '0' && b <= '9', b == '_', b == '-':
		return true
	}
	return false
}

// TestProvisionMissingFixesResolveInTheRegistry is R58.5: every Missing.Fix the
// AWS adapter returns is walked through the same resolver hint.go uses, so a
// fix can never name a verb or flag the build does not offer.
func TestProvisionMissingFixesResolveInTheRegistry(t *testing.T) {
	root := NewRootCmd(new(strings.Builder), new(strings.Builder))
	a := adapter.NewAWS("default", []string{"us-east-1"})
	cases := []struct {
		name string
		card model.Card
		in   adapter.ProvisionInput
	}{
		{
			name: "nothing declared",
			card: model.Card{ID: "aws-empty-1", Adapter: "aws"},
			in:   adapter.ProvisionInput{Op: adapter.ProvisionOpCreate},
		},
		{
			name: "image not recorded",
			card: model.Card{
				ID:      "aws-no-image-1",
				Adapter: "aws",
				Scope:   &model.Scope{Account: "default", Region: "us-east-1"},
				Declared: model.DeclaredFields{
					ProviderKey: "web-1",
					KeyPointer:  "~/.ssh/web-1.pem",
				},
				Observed: model.ObservedFields{Size: "t4g.small"},
			},
			in: adapter.ProvisionInput{Op: adapter.ProvisionOpCreate, Arch: "arm64"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := a.Provision(tc.card, tc.in)
			if err != nil {
				t.Fatalf("Provision: %v", err)
			}
			if len(got.Missing) == 0 {
				t.Fatal("no Missing entries to resolve")
			}
			for _, m := range got.Missing {
				if strings.TrimSpace(m.Field) == "" || strings.TrimSpace(m.Fix) == "" {
					t.Errorf("missing entry %+v names no field or no fix", m)
					continue
				}
				if _, err := resolveHint(root, m.Fix); err != nil {
					t.Errorf("fix %q does not resolve in the command registry: %v", m.Fix, err)
				}
			}
		})
	}
}

// TestNewPrintsNoForeignVocabularyForDigitalOcean keeps R58.4 at the surface:
// an adapter that cannot print refuses naming itself, and the CLI never falls
// back to another provider's command.
func TestNewPrintsNoForeignVocabularyForDigitalOcean(t *testing.T) {
	store := newTestStore(t)
	stdout, stderr, err, plans := runNew(t, store, "--adapter", "digitalocean", "--region", "ams3", "droplet")
	if err != nil {
		t.Fatalf("new --adapter digitalocean: %v (stderr %s)", err, stderr)
	}
	if len(plans) != 1 {
		t.Fatalf("write plans = %d, want 1", len(plans))
	}
	for _, forbidden := range []string{"aws", "ec2", "run-instances"} {
		if strings.Contains(stdout, forbidden) {
			t.Fatalf("digitalocean output carries another provider's vocabulary %q:\n%s", forbidden, stdout)
		}
	}
	if !strings.Contains(stdout, "no command printed for") || !strings.Contains(stdout, "digitalocean") {
		t.Fatalf("the refusal does not name the adapter that cannot print:\n%s", stdout)
	}
}

// The three adapter fakes live in sibling test files of this package; the
// interface gained Provision in R58, so the methods are stated here rather than
// editing files outside this card's write roots. Each returns a provider-neutral
// fixture: no test in this card drives new through an injected adapter.
func (a *testAdapter) Provision(card model.Card, in adapter.ProvisionInput) (adapter.Provision, error) {
	return adapter.Provision{Operation: in.Op, Command: "fake provision " + card.ID, Notes: []string{"fake note"}}, nil
}

func (a failingAdapter) Provision(model.Card, adapter.ProvisionInput) (adapter.Provision, error) {
	return adapter.Provision{}, adapter.CLIError{Code: a.code}
}

func (a causeAdapter) Provision(model.Card, adapter.ProvisionInput) (adapter.Provision, error) {
	return adapter.Provision{}, a.err
}

// TestNewRefusesAnUnreadableImageTable proves a table the operator wrote and
// james cannot read is a refusal, not a silent "no image known": the draft is
// not written, so the operator fixes the table rather than losing the fact.
func TestNewRefusesAnUnreadableImageTable(t *testing.T) {
	store := newTestStore(t)
	declareImages(t, store, `{"schema_version":"1.0","images":{"aws/us-east-1":"ami-0123456789abcdef0"}}`)

	_, stderr, err, plans := runNew(t, store, "--adapter", "aws", "--spec", "t4g.small", "bad table")
	if err == nil {
		t.Fatal("new accepted an unreadable image table")
	}
	if len(plans) != 0 {
		t.Fatalf("a refused new reached the write sink: %+v", plans)
	}
	if !strings.Contains(stderr, "<provider>/<region>/<arch>") {
		t.Fatalf("the refusal does not name the key shape:\n%s", stderr)
	}
}
