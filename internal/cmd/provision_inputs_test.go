package cmd

// R59/S20 §3: the provider-side key identity and the network placement are
// adapter-neutral declared card fields. This file is the R59 acceptance table:
// `new` and `set` declare the three fields, `validate` accepts them (and a card
// that carries none of them), the printed block refuses instead of deriving a
// key name from a local file stem, and the same card maps to two provider
// vocabularies.

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/algoboy-kevin/go-james/internal/adapter"
	"github.com/algoboy-kevin/go-james/internal/model"
)

// The fixture values name a provider-side key pair, a security group and a
// subnet: nothing here is a local file, so no assertion can pass by accident
// from the file stem.
const (
	provKey    = "james-web-1"
	provGroup  = "sg-0a1b2c3d"
	provSubnet = "subnet-0a1b2c3d"
)

// TestNewDeclaresTheProvisionInputs is R59.1 for the scaffold path: the three
// flags declare the fields, they land under `declared`, and the printed
// command uses the declared provider key — never the pointer's file stem.
func TestNewDeclaresTheProvisionInputs(t *testing.T) {
	store := newTestStore(t)
	declareImages(t, store, provisionImages)

	stdout, stderr, err, plans := runNew(t, store,
		"--adapter", "aws", "--region", "us-east-1", "--spec", "t4g.small",
		"--key-pointer", "~/.ssh/id_ed25519",
		"--provider-key", provKey,
		"--network-group", provGroup,
		"--network-subnet", provSubnet,
		"prod web")
	if err != nil {
		t.Fatalf("new: %v (stderr %s)", err, stderr)
	}
	if len(plans) != 1 {
		t.Fatalf("write plans = %d, want 1", len(plans))
	}
	declared, _ := frontMatter(t, plans[0].Path)["declared"].(map[string]any)
	want := map[string]string{
		"provider_key":   provKey,
		"network_group":  provGroup,
		"network_subnet": provSubnet,
		"key_pointer":    "~/.ssh/id_ed25519",
	}
	for name, value := range want {
		if declared[name] != value {
			t.Errorf("declared.%s = %v, want %q", name, declared[name], value)
		}
	}
	if !strings.Contains(stdout, "--key-name "+provKey) {
		t.Fatalf("the printed command does not carry the declared provider key %q:\n%s", provKey, stdout)
	}
	if strings.Contains(stdout, "id_ed25519") {
		t.Fatalf("the printed command names the local file stem as the key pair:\n%s", stdout)
	}
	if got := findings(t, plans[0].Path); len(got) != 0 {
		t.Fatalf("the written card fails validate: %v", got)
	}
}

// TestSetWritesTheProvisionInputs is R59.1 for the write path: one batch writes
// all three fields under `declared`, and the card still validates.
func TestSetWritesTheProvisionInputs(t *testing.T) {
	path, _ := newFixture(t)
	stdout, stderr, code := runSet(t, path,
		"provider_key="+provKey, "network_group="+provGroup, "network_subnet="+provSubnet)
	if code != 0 {
		t.Fatalf("set = %d, stdout %q stderr %q", code, stdout, stderr)
	}
	card, _ := decodeCard(t, path)
	for name, value := range map[string]string{
		"provider_key":   provKey,
		"network_group":  provGroup,
		"network_subnet": provSubnet,
	} {
		if got := declaredString(card, name); got != value {
			t.Errorf("declared.%s = %q, want %q", name, got, value)
		}
	}
	if got := findings(t, path); len(got) != 0 {
		t.Fatalf("the card james wrote fails validate: %v", got)
	}
}

// provisionCardFront is a complete card with none of the three R59 fields, so
// the absent case is a real v1.7.0-shaped card and not a partial one.
const provisionCardFront = `id: jms-1
name: jms-1
adapter: aws
declared:
  purpose: provision inputs
  notes: ""
  keep: false
  key_pointer: keys/web-1.pem
  login_user: ubuntu
  port: 22
  route: direct
  hourly_rate: "0.10"
  monthly_rate: "72.00"
  rate_source: manual
  desired_build: v1
`

// writeProvisionCard writes provisionCardFront plus extra declared members, so
// one fixture covers "carries none" and "carries all three".
func writeProvisionCard(t *testing.T, extra string) string {
	t.Helper()
	card := "---\n" + provisionCardFront + extra + `observed:
  state: ""
  address: ""
  size: ""
  specs: ""
  running_build: ""
  provider_id: ""
change_log: []
---
# body
`
	path := filepath.Join(t.TempDir(), "jms-1.yaml")
	if err := os.WriteFile(path, []byte(card), 0o600); err != nil {
		t.Fatalf("write card: %v", err)
	}
	return path
}

// TestValidateAcceptsTheProvisionInputs is R59.2: the three fields validate,
// and a card that carries none of them still validates (no migration; absent
// means empty).
func TestValidateAcceptsTheProvisionInputs(t *testing.T) {
	cases := []struct {
		name  string
		extra string
	}{
		{name: "absent", extra: ""},
		{name: "declared", extra: "  provider_key: " + provKey + "\n" +
			"  network_group: " + provGroup + "\n" +
			"  network_subnet: " + provSubnet + "\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := findings(t, writeProvisionCard(t, tc.extra)); len(got) != 0 {
				t.Fatalf("validate reported %v, want no findings", got)
			}
		})
	}
}

// TestNewRefusesToGuessAProviderKey is R59.3: the defect case. The pointer is a
// local ~/.ssh file whose stem the v1.7.0 writer turned into `--key-name
// id_ed25519`; with no declared provider_key the block prints no command and
// names the exact `james set` that supplies it.
func TestNewRefusesToGuessAProviderKey(t *testing.T) {
	store := newTestStore(t)
	declareImages(t, store, provisionImages)

	stdout, stderr, err, plans := runNew(t, store,
		"--adapter", "aws", "--region", "us-east-1", "--spec", "t4g.small",
		"--key-pointer", "~/.ssh/id_ed25519",
		"no provider key")
	if err != nil {
		t.Fatalf("new: %v (stderr %s)", err, stderr)
	}
	if len(plans) != 1 {
		t.Fatalf("write plans = %d, want 1", len(plans))
	}
	if strings.Contains(stdout, "aws --profile") {
		t.Fatalf("a card with no provider_key printed a command:\n%s", stdout)
	}
	if strings.Contains(stdout, "id_ed25519") {
		t.Fatalf("the output still derives a key name from the file stem:\n%s", stdout)
	}
	for _, want := range []string{
		"missing: provider_key",
		"supply:  james set " + plans[0].ID + " provider_key=",
	} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("stdout does not carry %q:\n%s", want, stdout)
		}
	}
}

// TestNewNotesTheProviderNetworkDefaults is R59.4: the command still prints
// when the network fields are unset, and it says what the provider will pick.
func TestNewNotesTheProviderNetworkDefaults(t *testing.T) {
	store := newTestStore(t)
	declareImages(t, store, provisionImages)

	stdout, stderr, err, _ := runNew(t, store,
		"--adapter", "aws", "--region", "us-east-1", "--spec", "t4g.small",
		"--key-pointer", "~/.ssh/web-1.pem", "--provider-key", provKey,
		"default network")
	if err != nil {
		t.Fatalf("new: %v (stderr %s)", err, stderr)
	}
	if !strings.Contains(stdout, "aws --profile") {
		t.Fatalf("the command was not printed, so the notes prove nothing:\n%s", stdout)
	}
	for _, want := range []string{
		"note: network_group is unset",
		"the account's default security group",
		"note: network_subnet is unset",
		"the account's default VPC subnet",
	} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("stdout does not carry %q:\n%s", want, stdout)
		}
	}
}

// v170FullyDeclaredBlock is the exact block the v1.7.0 writer printed for this
// card, captured from the binary built at the wave base (efa86d0) with
// `--key-pointer ~/.ssh/web-1.pem --storage-gb 20 --volume-type gp3`. R59 moves
// the key name's source, not the rendered block: a fully declared card keeps
// every line break and every note.
const v170FullyDeclaredBlock = `    aws --profile default --region us-east-1 ec2 run-instances \
        --image-id ami-0123456789abcdef0 \
        --instance-type t4g.small \
        --key-name web-1 \
        --tag-specifications 'ResourceType=instance,Tags=[{Key=james:id,Value=aws-prod-web-1},{Key=Name,Value=prod web}]' \
        --block-device-mappings 'DeviceName=/dev/xvda,Ebs={VolumeSize=20,VolumeType=gp3}' \
        --output json
  note: the block-device mapping names /dev/xvda as the root device; adjust it if your image differs.
`

// TestLegacyFullyDeclaredCardKeepsTheBlockByteIdentical proves R58 did not
// restyle the printed command: a card declaring exactly the inputs v1.7.0 knew
// (no network placement) still prints that capture byte for byte, /dev/xvda
// note included.
func TestLegacyFullyDeclaredCardKeepsTheBlockByteIdentical(t *testing.T) {
	store := newTestStore(t)
	declareImages(t, store, provisionImages)

	stdout, stderr, err, _ := runNew(t, store,
		"--adapter", "aws", "--region", "us-east-1", "--spec", "t4g.small",
		"--key-pointer", "~/.ssh/web-1.pem",
		"--provider-key", "web-1",
		"--storage-gb", "20", "--volume-type", "gp3",
		"prod web")
	if err != nil {
		t.Fatalf("new: %v (stderr %s)", err, stderr)
	}
	if !strings.Contains(stdout, v170FullyDeclaredBlock) {
		t.Fatalf("the fully declared block is not byte-identical to the v1.7.0 block:\n%s", stdout)
	}
}

// TestDeclaredNetworkPlacementReachesTheCommand is the half R59.5 promises: the
// adapter-neutral fields are what the provider's flags are built from, so a
// declared group and subnet appear in the command, and no default is claimed.
func TestDeclaredNetworkPlacementReachesTheCommand(t *testing.T) {
	store := newTestStore(t)
	declareImages(t, store, provisionImages)

	stdout, stderr, err, _ := runNew(t, store,
		"--adapter", "aws", "--region", "us-east-1", "--spec", "t4g.small",
		"--key-pointer", "~/.ssh/web-1.pem", "--provider-key", "web-1",
		"--network-group", provGroup, "--network-subnet", provSubnet,
		"--storage-gb", "20", "--volume-type", "gp3",
		"prod web")
	if err != nil {
		t.Fatalf("new: %v (stderr %s)", err, stderr)
	}
	for _, want := range []string{"--security-group-ids " + provGroup, "--subnet-id " + provSubnet} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("the declared placement did not reach the command, want %q in:\n%s", want, stdout)
		}
	}
	if strings.Contains(stdout, "network_group is unset") || strings.Contains(stdout, "network_subnet is unset") {
		t.Fatalf("a declared placement still claims a provider default:\n%s", stdout)
	}
}

// TestNewRefusesACredentialInAProvisionInput keeps the R23 rule on the new
// flags: `set` refuses a credential-shaped value, so the scaffold writer must
// refuse it too rather than write a card its own writer would reject.
func TestNewRefusesACredentialInAProvisionInput(t *testing.T) {
	store := newTestStore(t)
	declareImages(t, store, provisionImages)

	_, stderr, err, plans := runNew(t, store,
		"--adapter", "aws", "--region", "us-east-1", "--spec", "t4g.small",
		"--provider-key", "AKIAIOSFODNN7EXAMPLE",
		"credential value")
	if err == nil {
		t.Fatalf("new accepted a credential-shaped --provider-key (stderr %s)", stderr)
	}
	if got := refusalCode(err); got != adapter.SecretValueCode {
		t.Fatalf("refusal code = %q, want %q (err %v)", got, adapter.SecretValueCode, err)
	}
	if len(plans) != 0 {
		t.Fatalf("a refused new reached the write sink: %+v", plans)
	}
}

// provisionFieldVocabulary is the test's stand-in for one adapter's mapping of
// the three declared fields to its own vocabulary (S20 §3). It is pure and
// reads only the card, which is the point: the same card renders on either
// adapter without a schema change, and the AWS row is the mapping the real
// renderer consumes (provider_key becomes --key-name today; the network
// members land with the adapter's Provision method).
func provisionFieldVocabulary(adapter string, card model.Card) map[string]string {
	switch adapter {
	case "aws":
		return map[string]string{
			"key_name":           card.Declared.ProviderKey,
			"security_group_ids": card.Declared.NetworkGroup,
			"subnet_id":          card.Declared.NetworkSubnet,
		}
	case "digitalocean":
		return map[string]string{
			"ssh_keys":  card.Declared.ProviderKey,
			"firewalls": card.Declared.NetworkGroup,
			"vpc_uuid":  card.Declared.NetworkSubnet,
		}
	}
	return nil
}

// TestProvisionInputsAreAdapterNeutral is R59.5: one card, two provider
// vocabularies. Nothing in the card names a provider, and nothing in either
// mapping reads a field named after one.
func TestProvisionInputsAreAdapterNeutral(t *testing.T) {
	card := model.Card{
		ID:      "jms-1",
		Adapter: "aws",
		Declared: model.DeclaredFields{
			ProviderKey:   provKey,
			NetworkGroup:  provGroup,
			NetworkSubnet: provSubnet,
		},
	}
	cases := []struct {
		adapter string
		want    map[string]string
	}{
		{"aws", map[string]string{
			"key_name":           provKey,
			"security_group_ids": provGroup,
			"subnet_id":          provSubnet,
		}},
		{"digitalocean", map[string]string{
			"ssh_keys":  provKey,
			"firewalls": provGroup,
			"vpc_uuid":  provSubnet,
		}},
	}
	for _, tc := range cases {
		t.Run(tc.adapter, func(t *testing.T) {
			if got := provisionFieldVocabulary(tc.adapter, card); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("%s mapping = %v, want %v", tc.adapter, got, tc.want)
			}
		})
	}
}
