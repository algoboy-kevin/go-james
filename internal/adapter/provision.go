// File provision.go: the printed provisioning command (R56, S19).
//
// james never calls run-instances. This file builds the argv an operator copies
// to the provider side so the machine that comes back is the machine the card
// asked for: the image resolved for the card's region and arch, the instance
// type from size, the key pair from key_pointer, the declared disk, and a tag
// carrying the card id that `sync` matches the instance back on (S19 §4).
//
// Nothing here executes a process. ProvisionArgv is pure string work, no adapter
// method builds it, and the runner is never consulted: the verb that prints it
// has no provider path at all, which is the point of the card.
package adapter

import (
	"path"
	"regexp"
	"strconv"
	"strings"

	"github.com/algoboy-kevin/go-james/internal/model"
)

// CardTagKey is the EC2 tag key that ties an instance to the card that asked for
// it (R56.2, S19 §4). sync reads it back to propose an adoption into that card.
const CardTagKey = "james:id"

// RootDeviceName is the device name the printed block-device mapping names.
//
// A card cannot know its AMI's root device, and the operator can delete the
// mapping from the console once the instance exists, so the printed block names
// the documented default for an EBS-backed Linux image and says so in the
// accompanying comment. It is a spelling of the CLI's required argument, not a
// guess about the card: the size and the volume type come from the card.
const RootDeviceName = "/dev/xvda"

// Stable refusal codes for a printed provisioning command. They are additive and
// never renamed (A9.2).
const (
	// ProvisionProviderCode refuses a provider this build has no printed
	// command for. S19 §1 is an AWS contract; another provider needs its own.
	ProvisionProviderCode = "provision_provider_unsupported"
	// ProvisionRegionCode refuses a card that cannot say where it lives.
	ProvisionRegionCode = "provision_region_missing"
	// ProvisionAccountCode refuses a card with no named profile to pass.
	ProvisionAccountCode = "provision_account_missing"
	// ProvisionImageCode refuses a card whose region+arch has no known image.
	ProvisionImageCode = "provision_image_missing"
	// ProvisionSizeCode refuses a card with no instance type.
	ProvisionSizeCode = "provision_size_missing"
	// ProvisionKeyCode refuses a card with no key pair to name.
	ProvisionKeyCode = "provision_key_missing"
	// ProvisionStorageCode refuses a volume type declared with no disk size.
	ProvisionStorageCode = "provision_storage_missing"
	// ProvisionVolumeTypeCode refuses a declared disk with no volume type: the
	// size alone would make james pick a volume type the card never declared.
	ProvisionVolumeTypeCode = "provision_volume_type_missing"
)

// keyNamePattern is the shape an EC2 key pair name must have before it becomes
// an argv element. AWS accepts letters, digits and . _ - @; anything else
// (a space, a comma, a bracket) would break the printed command.
var keyNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.@-]{0,254}$`)

// ProvisionRequest is the fully resolved input of one printed command. Every
// member is a fact the card carries or a value resolved from the offline
// catalog/image table; an empty required member is a refusal, never a default.
type ProvisionRequest struct {
	// Provider is the adapter name. Only "aws" has a printed command (S19 §1).
	Provider string
	// Account is the named profile the command runs under, from the card scope.
	Account string
	// Region is the card's region, from the card scope.
	Region string
	// ImageID is the AMI resolved for Region and Arch, from the offline table.
	ImageID string
	// InstanceType is the card's size.
	InstanceType string
	// KeyName is the key pair name derived from the card's key_pointer.
	KeyName string
	// CardID is the id the james:id tag carries.
	CardID string
	// CardName is the human name, written as the Name tag so `adopt` can name a
	// card from the instance. Omitted when it contains a tag-shorthand
	// separator, because a broken tag would be worse than an unnamed instance.
	CardName string
	// StorageGB and VolumeType are the declared disk. Both are required
	// together: a size with no type would make james choose a type.
	StorageGB  int
	VolumeType string
}

// ProvisionArgv returns the exact `aws ec2 run-instances` argv for one request.
// It is pure: no runner, no file, no clock. Every missing input refuses with its
// own stable code, so the caller can name what it could not resolve.
func ProvisionArgv(req ProvisionRequest) ([]string, error) {
	if provider := strings.ToLower(strings.TrimSpace(req.Provider)); provider != awsName {
		return nil, Refusal{
			Code:    ProvisionProviderCode,
			Field:   "adapter",
			Message: "no printed provisioning command exists for adapter " + strings.TrimSpace(req.Provider) + " in this build",
			Fix:     "the printed command is ec2 run-instances; run 'james new --adapter aws' for a draft that can print one",
		}
	}
	if strings.TrimSpace(req.Region) == "" {
		return nil, Refusal{Code: ProvisionRegionCode, Field: "scope.region", Message: "the card does not record the region the instance would live in", Fix: "pass --region <region-id> when you scaffold the card"}
	}
	if strings.TrimSpace(req.Account) == "" {
		return nil, Refusal{Code: ProvisionAccountCode, Field: "scope.account", Message: "the card does not record the profile the command would run under", Fix: "pass --account <profile> when you scaffold the card"}
	}
	if strings.TrimSpace(req.ImageID) == "" {
		return nil, Refusal{Code: ProvisionImageCode, Field: "image", Message: "no image is known for this card's region and arch", Fix: "add one to the offline image table, or pass --spec so james knows the arch"}
	}
	if strings.TrimSpace(req.InstanceType) == "" {
		return nil, Refusal{Code: ProvisionSizeCode, Field: "size", Message: "the card declares no instance type", Fix: "pass --spec <spec-id> when you scaffold the card (see 'james catalog list')"}
	}
	if strings.TrimSpace(req.KeyName) == "" {
		return nil, Refusal{Code: ProvisionKeyCode, Field: "key_pointer", Message: "the card names no key pair", Fix: "set key_pointer on the card with 'james set <card> key_pointer=<path>'"}
	}
	if strings.TrimSpace(req.CardID) == "" {
		return nil, Refusal{Code: ProvisionImageCode, Field: "id", Message: "the card has no id to tag the instance with", Fix: "run 'james new' so the card gets an id"}
	}
	if req.StorageGB > 0 && strings.TrimSpace(req.VolumeType) == "" {
		return nil, Refusal{Code: ProvisionVolumeTypeCode, Field: "volume_type", Message: "the card declares a disk size but no volume type", Fix: "pass --volume-type <gp3|gp2|io1|...> with --storage-gb, or clear the disk"}
	}
	if req.StorageGB <= 0 && strings.TrimSpace(req.VolumeType) != "" {
		return nil, Refusal{Code: ProvisionStorageCode, Field: "storage_gb", Message: "the card declares a volume type but no disk size", Fix: "pass --storage-gb <GB> with --volume-type, or clear the volume type"}
	}

	region := strings.TrimSpace(req.Region)
	argv := []string{
		"aws",
		"--profile", strings.TrimSpace(req.Account),
		"--region", region,
		"ec2", "run-instances",
		"--image-id", strings.TrimSpace(req.ImageID),
		"--instance-type", strings.TrimSpace(req.InstanceType),
		"--key-name", strings.TrimSpace(req.KeyName),
		"--tag-specifications", tagSpecification(req.CardID, req.CardName),
	}
	if req.StorageGB > 0 {
		argv = append(argv, "--block-device-mappings", blockDeviceMapping(req.StorageGB, req.VolumeType))
	}
	// No --subnet-id and no --security-group-ids: a card declares neither, and
	// S19 §5 omits an undeclared one so the provider default applies rather
	// than a chosen subnet or group james invented.
	argv = append(argv, "--output", "json")
	return argv, nil
}

// tagSpecification renders the instance tag set. james:id is always present —
// it is what closes the loop — and the Name tag is added only when the card's
// name survives the CLI's tag shorthand (a comma, bracket or brace in the value
// would terminate the list early).
func tagSpecification(cardID, cardName string) string {
	tags := "[{Key=" + CardTagKey + ",Value=" + tagValue(cardID) + "}"
	if name := tagValue(cardName); name != "" {
		tags += ",{Key=Name,Value=" + name + "}"
	}
	return "ResourceType=instance,Tags=" + tags + "]"
}

// tagValue returns value when the CLI shorthand can carry it, and "" otherwise.
// The shorthand separates tags with commas and closes with brackets, so a value
// holding one of those characters cannot be represented at all.
func tagValue(value string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" || strings.ContainsAny(trimmed, ",[]{}") {
		return ""
	}
	return trimmed
}

// blockDeviceMapping renders the declared disk. The device name is the CLI's
// required argument (see RootDeviceName); the size and type are the card's.
func blockDeviceMapping(storageGB int, volumeType string) string {
	return "DeviceName=" + RootDeviceName + ",Ebs={VolumeSize=" + strconv.Itoa(storageGB) +
		",VolumeType=" + strings.TrimSpace(volumeType) + "}"
}

// ValidImageID reports whether id has the shape of an EC2 AMI id, so a typo in
// the offline image table is refused instead of printed into a command that
// cannot run.
func ValidImageID(id string) bool { return amiPattern.MatchString(strings.TrimSpace(id)) }

// amiPattern is the documented AMI id shape. It is anchored, so a suffix or a
// prefix is refused.
var amiPattern = regexp.MustCompile(`^ami-[0-9a-f]{8,17}$`)

// KeyPairName derives the EC2 key pair name from the card's key_pointer: the
// pointer's file stem, so `~/.ssh/web-1.pem` and `keys/web-1.pem` both name the
// pair `web-1`.
//
// This is the only key-pair source the card has (S19 §2: never guess from the
// account's key list), so an unusable pointer yields "" and the caller refuses.
// The pointer's shape is model.IsKeyPointerPath's rule; this function only
// decides the name a printable argv can carry.
func KeyPairName(pointer string) string {
	trimmed := strings.TrimSpace(pointer)
	if trimmed == "" || strings.ContainsAny(trimmed, " 	\r\n") {
		return ""
	}
	// The pointer must be a shape a card may store at all: an absolute path or
	// another account's home is refused by the model's one rule, so no argv can
	// carry a name derived from one.
	if !model.IsKeyPointerPath(trimmed) {
		return ""
	}
	base := path.Base(trimmed)
	if base == "" || base == "." || base == ".." || base == "/" {
		return ""
	}
	name := strings.TrimSuffix(base, path.Ext(base))
	if !keyNamePattern.MatchString(name) {
		return ""
	}
	return name
}

// shellSafe is the exact shape a token may have before it is printed without
// quotes: letters, digits and the punctuation a flag value never confuses the
// shell over. Everything else is single-quoted, so a tag list or an EBS mapping
// survives copy-paste.
var shellSafe = regexp.MustCompile(`^[A-Za-z0-9_./:@%+=-]+$`)

// provisionHead is the token that ends the first printed line: the program, the
// global flags and the subcommand share it, and every flag after it gets its own
// continued line.
const provisionHead = "run-instances"

// FormatProvisionCommand renders a provisioning argv as one copy-pasteable
// block: the first line carries the program, the global flags and the
// subcommand, then one continued line per flag. S19 §5 requires the `--`
// continuation so the block runs exactly as printed.
//
// It is the AWS provisioning formatter, so it knows the subcommand token
// (provisionHead). Everything after it groups by flag.
func FormatProvisionCommand(argv []string) string {
	if len(argv) == 0 {
		return ""
	}
	head := 0
	for i, token := range argv {
		if token == provisionHead {
			head = i + 1
			break
		}
	}
	if head == 0 {
		head = len(argv)
	}

	var lines []string
	var current []string
	flush := func() {
		if len(current) != 0 {
			lines = append(lines, strings.Join(quoteArgv(current), " "))
			current = nil
		}
	}
	for i, token := range argv {
		if i >= head && strings.HasPrefix(token, "--") {
			flush()
		}
		current = append(current, token)
	}
	flush()

	var b strings.Builder
	for i, line := range lines {
		if i == len(lines)-1 {
			b.WriteString(line)
			break
		}
		b.WriteString(line)
		b.WriteString(" \\\n    ")
	}
	return b.String()
}

// quoteArgv shell-quotes every token the shell would otherwise split or expand.
func quoteArgv(tokens []string) []string {
	out := make([]string, 0, len(tokens))
	for _, token := range tokens {
		out = append(out, quoteArg(token))
	}
	return out
}

func quoteArg(token string) string {
	if shellSafe.MatchString(token) {
		return token
	}
	return "'" + strings.ReplaceAll(token, "'", `'\''`) + "'"
}
