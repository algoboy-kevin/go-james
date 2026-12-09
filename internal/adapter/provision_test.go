package adapter_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/algoboy-kevin/go-james/internal/adapter"
	"github.com/algoboy-kevin/go-james/internal/model"
	"github.com/algoboy-kevin/go-james/internal/runner"
)

// The two shipped adapters must satisfy the interface that now declares
// Provision, so the compile-time assertion is the first half of R58.1.
var (
	_ adapter.Adapter = (*adapter.AWS)(nil)
	_ adapter.Adapter = (*adapter.DigitalOcean)(nil)
)

// fullyDeclaredCard is the v1.7.0 shape with every provisioning input the
// printed command consumes, plus the network fields R59 added. The network
// members are declared so the block must not claim a provider default.
func fullyDeclaredCard() model.Card {
	return model.Card{
		ID:      "aws-prod-web-1",
		Name:    "prod web",
		Adapter: "aws",
		Scope:   &model.Scope{Account: "default", Region: "us-east-1"},
		Declared: model.DeclaredFields{
			ProviderKey:   "web-1",
			KeyPointer:    "~/.ssh/web-1.pem",
			StorageGB:     20,
			VolumeType:    "gp3",
			NetworkGroup:  "sg-0a1b2c3d",
			NetworkSubnet: "subnet-0a1b2c3d",
		},
		Observed: model.ObservedFields{Size: "t4g.small"},
	}
}

// countingRunner records every process call; Provision must make none (S20 §7).
type countingRunner struct{ calls int }

func (r *countingRunner) Run(context.Context, runner.Invocation) (runner.Result, error) {
	r.calls++
	return runner.Result{}, nil
}

// fullyDeclaredProvisionCommand is the exact command the v1.7.0 writer printed for the
// fully declared card above, captured from the tip binary before the adapter
// method existed. Byte identity is the whole contract (S20 §6).
const fullyDeclaredProvisionCommand = `aws --profile default --region us-east-1 ec2 run-instances \
    --image-id ami-0123456789abcdef0 \
    --instance-type t4g.small \
    --key-name web-1 \
    --tag-specifications 'ResourceType=instance,Tags=[{Key=james:id,Value=aws-prod-web-1},{Key=Name,Value=prod web}]' \
    --block-device-mappings 'DeviceName=/dev/xvda,Ebs={VolumeSize=20,VolumeType=gp3}' \
    --security-group-ids sg-0a1b2c3d \
    --subnet-id subnet-0a1b2c3d \
    --output json`

// TestEveryAdapterImplementsProvision is R58.1: the interface declares the
// method and each registered adapter answers it. The AWS adapter renders; the
// DigitalOcean adapter refuses because this build has no Droplet renderer.
func TestEveryAdapterImplementsProvision(t *testing.T) {
	card := fullyDeclaredCard()
	in := adapter.ProvisionInput{Op: adapter.ProvisionOpCreate, Image: "ami-0123456789abcdef0", Arch: "arm64"}
	for _, name := range adapter.KnownAdapters() {
		t.Run(name, func(t *testing.T) {
			a, err := adapter.NewAdapter(name, "default", []string{"us-east-1"})
			if err != nil {
				t.Fatalf("NewAdapter(%q): %v", name, err)
			}
			if _, err := a.Provision(card, in); name == adapter.DigitalOceanName && err == nil {
				t.Fatalf("%s rendered a command this build does not have", name)
			}
		})
	}
}

// TestAWSProvisionIsByteIdenticalForAFullyDeclaredCard is R58.2's adapter half:
// the command is exactly the block v1.7.0 printed, and every note is retained.
func TestAWSProvisionIsByteIdenticalForAFullyDeclaredCard(t *testing.T) {
	a := adapter.NewAWS("default", []string{"us-east-1"})
	got, err := a.Provision(fullyDeclaredCard(), adapter.ProvisionInput{
		Op:    adapter.ProvisionOpCreate,
		Image: "ami-0123456789abcdef0",
		Arch:  "arm64",
	})
	if err != nil {
		t.Fatalf("Provision: %v", err)
	}
	if got.Operation != adapter.ProvisionOpCreate {
		t.Fatalf("operation = %q, want %q", got.Operation, adapter.ProvisionOpCreate)
	}
	if len(got.Missing) != 0 {
		t.Fatalf("fully declared card reported missing %+v", got.Missing)
	}
	if got.Command != fullyDeclaredProvisionCommand {
		t.Fatalf("command changed\n--- got ---\n%s\n--- want ---\n%s", got.Command, fullyDeclaredProvisionCommand)
	}
	if len(got.Notes) != 2 {
		t.Fatalf("notes = %#v, want the root-device note and the sync hint", got.Notes)
	}
	if !strings.Contains(got.Notes[0], "/dev/xvda") {
		t.Fatalf("first note = %q, want the root-device note", got.Notes[0])
	}
	for _, note := range got.Notes {
		if strings.Contains(note, "is unset") {
			t.Fatalf("a fully declared card still claims a provider default: %q", note)
		}
	}
}

// TestAWSProvisionMakesNoProviderCall is S20 §7: the method is pure, even on an
// adapter built with a real runner.
func TestAWSProvisionMakesNoProviderCall(t *testing.T) {
	r := &countingRunner{}
	a := adapter.NewAWSWithRunner("default", []string{"us-east-1"}, r)
	if _, err := a.Provision(fullyDeclaredCard(), adapter.ProvisionInput{
		Op:    adapter.ProvisionOpCreate,
		Image: "ami-0123456789abcdef0",
		Arch:  "arm64",
	}); err != nil {
		t.Fatalf("Provision: %v", err)
	}
	if r.calls != 0 {
		t.Fatalf("Provision ran %d provider call(s); want 0", r.calls)
	}
}

// TestAWSProvisionMissingBeatsGuessing is R58.5's adapter half: an unresolved
// input produces no command and a Missing entry naming the field and a fix.
func TestAWSProvisionMissingBeatsGuessing(t *testing.T) {
	a := adapter.NewAWS("default", []string{"us-east-1"})
	got, err := a.Provision(model.Card{ID: "aws-empty-1", Adapter: "aws"}, adapter.ProvisionInput{Op: adapter.ProvisionOpCreate})
	if err != nil {
		t.Fatalf("Provision: %v", err)
	}
	if got.Command != "" {
		t.Fatalf("a card with no inputs printed a command:\n%s", got.Command)
	}
	if len(got.Missing) == 0 {
		t.Fatal("a card with no inputs reported nothing missing")
	}
	for _, m := range got.Missing {
		if strings.TrimSpace(m.Field) == "" || strings.TrimSpace(m.Fix) == "" {
			t.Errorf("missing entry %+v does not name a field and a fix", m)
		}
	}
}

// TestDigitalOceanProvisionRefusesNamingItselfAndTheOperation is R58.4: the
// refusal names the adapter and the operation and carries no AWS vocabulary.
func TestDigitalOceanProvisionRefusesNamingItselfAndTheOperation(t *testing.T) {
	a := adapter.NewDigitalOcean("default", []string{"ams3"})
	_, err := a.Provision(fullyDeclaredCard(), adapter.ProvisionInput{Op: adapter.ProvisionOpCreate})
	if err == nil {
		t.Fatal("digitalocean printed a command it does not have")
	}
	var refusal adapter.Refusal
	if !errors.As(err, &refusal) {
		t.Fatalf("refusal is %T, want adapter.Refusal", err)
	}
	text := err.Error()
	for _, want := range []string{adapter.DigitalOceanName, adapter.ProvisionOpCreate} {
		if !strings.Contains(text, want) {
			t.Errorf("refusal %q does not name %q", text, want)
		}
	}
	for _, forbidden := range []string{"aws", "ec2", "run-instances", "image-id", "key-name"} {
		if strings.Contains(text, forbidden) {
			t.Errorf("refusal %q carries another provider's vocabulary %q", text, forbidden)
		}
	}
	if refusal.Fix == "" {
		t.Error("refusal carries no fix")
	}
}
