package adapter_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/algoboy-kevin/go-james/internal/adapter"
)

// resolve base request every case mutates one field of.
func baseProvision() adapter.ProvisionRequest {
	return adapter.ProvisionRequest{
		Provider:     "aws",
		Account:      "default",
		Region:       "us-east-1",
		ImageID:      "ami-0123456789abcdef0",
		InstanceType: "t4g.small",
		KeyName:      "web-1",
		CardID:       "aws-web-1",
		CardName:     "prod web",
	}
}

// argValue returns the value printed after flag in argv.
func argValue(argv []string, flag string) string {
	for i, token := range argv {
		if token == flag && i+1 < len(argv) {
			return argv[i+1]
		}
	}
	return ""
}

// TestProvisionArgvCarriesEveryResolvedInput is R56.1's command shape (S19 §1):
// one aws ec2 run-instances invocation carrying the image, the instance type,
// the key name, the card id in its tags and the declared disk.
func TestProvisionArgvCarriesEveryResolvedInput(t *testing.T) {
	req := baseProvision()
	req.StorageGB = 20
	req.VolumeType = "gp3"

	argv, err := adapter.ProvisionArgv(req)
	if err != nil {
		t.Fatalf("ProvisionArgv: %v", err)
	}
	joined := strings.Join(argv, " ")
	for _, want := range []string{
		"aws --profile default --region us-east-1 ec2 run-instances",
		"--image-id ami-0123456789abcdef0",
		"--instance-type t4g.small",
		"--key-name web-1",
		"--output json",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("argv %q lacks %q", joined, want)
		}
	}
	tags := argValue(argv, "--tag-specifications")
	if !strings.Contains(tags, "Key="+adapter.CardTagKey+",Value=aws-web-1") {
		t.Errorf("tag specification %q does not carry the card id under %s", tags, adapter.CardTagKey)
	}
	if !strings.Contains(tags, "Key=Name,Value=prod web") {
		t.Errorf("tag specification %q does not carry the card name", tags)
	}
	disk := argValue(argv, "--block-device-mappings")
	if !strings.Contains(disk, "VolumeSize=20") || !strings.Contains(disk, "VolumeType=gp3") {
		t.Errorf("block device mapping %q does not carry the declared disk", disk)
	}
	if strings.Contains(joined, "--subnet-id") || strings.Contains(joined, "--security-group-ids") {
		t.Errorf("argv %q invents a subnet or security group the card does not declare", joined)
	}
}

// TestProvisionArgvOmitsAnUndeclaredDisk proves an undeclared disk prints no
// mapping: S19 §5 omits what the card does not declare instead of assuming a
// size or a volume type.
func TestProvisionArgvOmitsAnUndeclaredDisk(t *testing.T) {
	argv, err := adapter.ProvisionArgv(baseProvision())
	if err != nil {
		t.Fatalf("ProvisionArgv: %v", err)
	}
	if strings.Contains(strings.Join(argv, " "), "--block-device-mappings") {
		t.Fatalf("argv %q declares a disk the card never declared", strings.Join(argv, " "))
	}
}

// TestProvisionArgvRefusesEveryMissingInput is R56.4's resolver half: each
// required input refuses with its own code, so the caller can name it.
func TestProvisionArgvRefusesEveryMissingInput(t *testing.T) {
	cases := []struct {
		name string
		mut  func(*adapter.ProvisionRequest)
		code string
	}{
		{"no provider", func(r *adapter.ProvisionRequest) { r.Provider = "digitalocean" }, adapter.ProvisionProviderCode},
		{"no region", func(r *adapter.ProvisionRequest) { r.Region = "" }, adapter.ProvisionRegionCode},
		{"no account", func(r *adapter.ProvisionRequest) { r.Account = "" }, adapter.ProvisionAccountCode},
		{"no image", func(r *adapter.ProvisionRequest) { r.ImageID = "" }, adapter.ProvisionImageCode},
		{"no size", func(r *adapter.ProvisionRequest) { r.InstanceType = "" }, adapter.ProvisionSizeCode},
		{"no key", func(r *adapter.ProvisionRequest) { r.KeyName = "" }, adapter.ProvisionKeyCode},
		{"no card id", func(r *adapter.ProvisionRequest) { r.CardID = "" }, adapter.ProvisionImageCode},
		{"disk without type", func(r *adapter.ProvisionRequest) { r.StorageGB = 20 }, adapter.ProvisionVolumeTypeCode},
		{"type without disk", func(r *adapter.ProvisionRequest) { r.VolumeType = "gp3" }, adapter.ProvisionStorageCode},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := baseProvision()
			tc.mut(&req)
			argv, err := adapter.ProvisionArgv(req)
			if err == nil {
				t.Fatalf("%s printed a command: %q", tc.name, strings.Join(argv, " "))
			}
			var refusal adapter.Refusal
			if !errors.As(err, &refusal) {
				t.Fatalf("%s refused with %T, want adapter.Refusal", tc.name, err)
			}
			if refusal.Code != tc.code {
				t.Fatalf("%s refused with code %q, want %q", tc.name, refusal.Code, tc.code)
			}
			if refusal.Field == "" || refusal.Fix == "" {
				t.Fatalf("%s refusal %+v does not name the input and the verb that supplies it", tc.name, refusal)
			}
		})
	}
}

// TestKeyPairNameIsThePointerStem pins the one key-pair rule: the name comes
// from the card's key_pointer and never from the account's key list.
func TestKeyPairNameIsThePointerStem(t *testing.T) {
	accept := map[string]string{
		"keys/web-1.pem":      "web-1",
		"./keys/web-1.pem":    "web-1",
		"~/.ssh/web-1.pem":    "web-1",
		"~/.ssh/prod_web.key": "prod_web",
		"web-1":               "web-1",
	}
	for pointer, want := range accept {
		if got := adapter.KeyPairName(pointer); got != want {
			t.Errorf("KeyPairName(%q) = %q, want %q", pointer, got, want)
		}
	}
	for _, refuse := range []string{"", " ", "keys/.pem", "~user/x.pem", "keys/web 1.pem", "/abs/web.pem", "keys/-leading.pem"} {
		if got := adapter.KeyPairName(refuse); got != "" {
			t.Errorf("KeyPairName(%q) = %q, want no name", refuse, got)
		}
	}
}

// TestValidImageIDRefusesANonAMI pins the shape gate on the offline table, so a
// typo is refused instead of printed into a command that cannot run.
func TestValidImageIDRefusesANonAMI(t *testing.T) {
	for _, good := range []string{"ami-0123456789abcdef0", "ami-1234abcd"} {
		if !adapter.ValidImageID(good) {
			t.Errorf("ValidImageID(%q) = false", good)
		}
	}
	for _, bad := range []string{"", "ami-", "ami-XYZ", "ami-0123456789abcdef0x", "snap-1234"} {
		if adapter.ValidImageID(bad) {
			t.Errorf("ValidImageID(%q) = true", bad)
		}
	}
}

// TestFormatProvisionCommandIsOnePasteableBlock pins S19 §5: the command prints
// as one block whose continued lines end in a backslash, and every token the
// shell would split (a tag list, an EBS mapping) is quoted.
func TestFormatProvisionCommandIsOnePasteableBlock(t *testing.T) {
	req := baseProvision()
	req.StorageGB = 20
	req.VolumeType = "gp3"
	argv, err := adapter.ProvisionArgv(req)
	if err != nil {
		t.Fatalf("ProvisionArgv: %v", err)
	}
	block := adapter.FormatProvisionCommand(argv)
	lines := strings.Split(block, "\n")
	if len(lines) < 4 {
		t.Fatalf("block is %d line(s), want one line per flag group:\n%s", len(lines), block)
	}
	if !strings.HasPrefix(lines[0], "aws --profile default --region us-east-1 ec2 run-instances") {
		t.Fatalf("first line %q does not carry the program and subcommand", lines[0])
	}
	for i, line := range lines[:len(lines)-1] {
		if !strings.HasSuffix(line, " \\") {
			t.Fatalf("line %d %q does not continue with a backslash", i, line)
		}
	}
	if strings.HasSuffix(lines[len(lines)-1], "\\") {
		t.Fatalf("last line %q continues past the command", lines[len(lines)-1])
	}
	if !strings.Contains(block, `--tag-specifications 'ResourceType=instance,Tags=[{Key=james:id,Value=aws-web-1}`) {
		t.Fatalf("the tag list is not quoted for a shell:\n%s", block)
	}
	if !strings.Contains(block, "--block-device-mappings 'DeviceName=") {
		t.Fatalf("the block device mapping is not quoted for a shell:\n%s", block)
	}
	if got := adapter.FormatProvisionCommand(nil); got != "" {
		t.Fatalf("FormatProvisionCommand(nil) = %q", got)
	}
}
