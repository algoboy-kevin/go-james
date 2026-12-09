// File aws_provision.go: the AWS EC2 adapter's printed provisioning command
// (R56, R58, S19/S20).
//
// james never calls run-instances. This file builds the argv an operator copies
// to the provider side so the machine that comes back is the machine the card
// asked for: the image resolved for the card's region and arch, the instance
// type from size, the provider-side key pair from provider_key, the declared
// disk, and a tag carrying the card id that `sync` matches the instance back on
// (S19 §4).
//
// The construction lives here, not in internal/cmd: EC2's subcommand, flag
// names and tag shorthand are this adapter's vocabulary (R58/S20 §2). Nothing
// here executes a process, reads a file or reads a clock, and missing inputs are
// returned as MissingInput values rather than guessed (S20 §4).
package adapter

import (
	"fmt"
	"path"
	"regexp"
	"strconv"
	"strings"

	"github.com/algoboy-kevin/go-james/internal/catalog"
	"github.com/algoboy-kevin/go-james/internal/model"
)

// CardTagKey is the EC2 tag key that ties an instance to the card that asked for
// it (R56.2, S19 §4). sync reads it back to propose an adoption into that card.
const CardTagKey = "james:id"

// RootDeviceName is the device name the printed block-device mapping names.
//
// A card cannot know its AMI's root device, and the operator can delete the
// mapping from the console once the instance exists, so the printed block names
// the documented default for an EBS-backed Linux image and says so in a note.
// It is a spelling of the CLI's required argument, not a guess about the card:
// the size and the volume type come from the card.
const RootDeviceName = "/dev/xvda"

// provisionHead is the token that ends the first printed line: the program, the
// global flags and the subcommand share it, and every flag after it gets its own
// continued line. It is EC2 vocabulary, so it lives with the AWS renderer.
const provisionHead = "run-instances"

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

// amiPattern is the documented AMI id shape. It is anchored, so a suffix or a
// prefix is refused.
var amiPattern = regexp.MustCompile(`^ami-[0-9a-f]{8,17}$`)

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
	// KeyName is the provider-side key pair name the card declares.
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
	// NetworkGroup and NetworkSubnet are the declared placement (S20 §3). Empty
	// means the operator left the provider's default in place, which the caller
	// states in Notes rather than inventing a value.
	NetworkGroup  string
	NetworkSubnet string
}

// Provision renders the AWS provisioning command for one card and the inputs
// the CLI resolved (R58/S20). It is pure: no runner, no file, no clock. Every
// input it cannot resolve becomes a MissingInput with the card field and a
// `james` fix; the returned Command is empty in that case, never degraded
// (S20 §4).
func (a *AWS) Provision(card model.Card, in ProvisionInput) (Provision, error) {
	op := strings.TrimSpace(in.Op)
	if op == "" {
		op = ProvisionOpCreate
	}
	if op != ProvisionOpCreate {
		return Provision{}, Refusal{
			Code:    ProvisionProviderCode,
			Field:   "operation",
			Message: fmt.Sprintf("the %s adapter has no printed %s command", awsName, op),
			Fix:     "run 'james new' to print the create command",
		}
	}

	account, region := "", ""
	if card.Scope != nil {
		account = strings.TrimSpace(card.Scope.Account)
		region = strings.TrimSpace(card.Scope.Region)
	}
	size := strings.TrimSpace(card.Observed.Size)
	keyName := strings.TrimSpace(card.Declared.ProviderKey)
	keyPointer := strings.TrimSpace(card.Declared.KeyPointer)
	image := strings.TrimSpace(in.Image)
	arch := strings.TrimSpace(in.Arch)

	var missing []MissingInput
	add := func(field, fix string) {
		missing = append(missing, MissingInput{Field: field, Fix: fix})
	}
	if region == "" {
		add("region", "james new --region <region-id>")
	}
	if account == "" {
		add("account", "james new --account <profile>")
	}
	if size == "" {
		add("size", "james new --spec <spec-id>")
	}
	if keyName == "" {
		// The provider-side key is declared, never derived: a card whose only
		// key fact is a local pointer gets no command and a fix that writes the
		// field the command actually consumes (R59.3).
		add("provider_key", fmt.Sprintf("james set %s provider_key=\"<provider-key-pair-name>\"", card.ID))
	}
	// key_pointer stays a launch input (R56.4): the printed block describes a
	// machine the owner can then reach, and the local key is what ssh uses.
	if keyPointer == "" {
		add("key_pointer", fmt.Sprintf("james set %s key_pointer=\"<path-to-private-key>\"", card.ID))
	}
	if card.Declared.StorageGB > 0 && strings.TrimSpace(card.Declared.VolumeType) == "" {
		add("volume_type", fmt.Sprintf("james set %s volume_type=\"<gp3|gp2|io1|...>\"", card.ID))
	}
	if card.Declared.StorageGB <= 0 && strings.TrimSpace(card.Declared.VolumeType) != "" {
		add("storage_gb", fmt.Sprintf("james set %s storage_gb=\"<GB>\"", card.ID))
	}

	// The image is resolved for the card's region AND arch. The arch comes from
	// the catalog spec the card was enriched from; a card with no spec has no
	// arch, and a table miss is a missing input, never a made-up AMI.
	imageKey := catalog.ImageKey(awsName, region, arch)
	switch {
	case arch == "":
		add("image", "james new --spec <spec-id>")
	case region == "":
		add("image", "james new --region <region-id>")
	case image == "":
		add("image for "+imageKey, imageFix(region, arch))
	case !ValidImageID(image):
		add("image for "+imageKey, imageFix(region, arch))
	}
	if strings.TrimSpace(card.ID) == "" {
		add("id", "james new <title>")
	}
	if len(missing) != 0 {
		return Provision{Operation: op, Missing: missing}, nil
	}

	// One construction path: ProvisionArgv owns the argv, so the method and the
	// v1.7.0 block can never drift apart.
	argv, err := ProvisionArgv(ProvisionRequest{
		Provider:      awsName,
		Account:       account,
		Region:        region,
		ImageID:       image,
		InstanceType:  size,
		KeyName:       keyName,
		CardID:        card.ID,
		CardName:      card.Name,
		StorageGB:     card.Declared.StorageGB,
		VolumeType:    card.Declared.VolumeType,
		NetworkGroup:  card.Declared.NetworkGroup,
		NetworkSubnet: card.Declared.NetworkSubnet,
	})
	if err != nil {
		return Provision{}, err
	}
	return Provision{
		Operation: op,
		Command:   FormatProvisionCommand(argv),
		Notes:     provisionNotes(card),
	}, nil
}

// imageFix is the exact `james` invocation that records an image for one
// region and arch. It is a bare invocation so R58.5's registry walk can resolve
// it; the operator replaces the placeholders.
func imageFix(region, arch string) string {
	return fmt.Sprintf("james catalog set-image --region %s --arch %s --ami <image-id> --how \"<command that established it>\"", region, arch)
}

// provisionNotes lists every assumption the printed command makes, in the
// stable order the v1.7.0 block printed them: the root device, the network
// defaults the card leaves unset, then the sync hint that carries the tag key
// (S20 §5). It reads only the card.
func provisionNotes(card model.Card) []string {
	var notes []string
	if card.Declared.StorageGB > 0 {
		notes = append(notes, "note: the block-device mapping names "+RootDeviceName+" as the root device; adjust it if your image differs.")
	}
	if strings.TrimSpace(card.Declared.NetworkGroup) == "" {
		notes = append(notes, "note: network_group is unset on this card, so the command names no network group; the account's default security group applies.")
	}
	if strings.TrimSpace(card.Declared.NetworkSubnet) == "" {
		notes = append(notes, "note: network_subnet is unset on this card, so the command names no subnet; the account's default VPC subnet applies.")
	}
	notes = append(notes, fmt.Sprintf(
		"then: james sync  (it proposes adopting an instance tagged %s=%s into this card)", CardTagKey, card.ID))
	return notes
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
		return nil, Refusal{Code: ProvisionKeyCode, Field: "provider_key", Message: "the card names no provider key pair", Fix: "set provider_key on the card with 'james set <card> provider_key=<name>'"}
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
	// Network placement is declared, never invented (S20 §3): a card that names a
	// group or subnet gets that flag, and one that names neither gets neither — the
	// provider default then applies, which the caller states in Notes (R59.4).
	if group := strings.TrimSpace(req.NetworkGroup); group != "" {
		argv = append(argv, "--security-group-ids", group)
	}
	if subnet := strings.TrimSpace(req.NetworkSubnet); subnet != "" {
		argv = append(argv, "--subnet-id", subnet)
	}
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

// KeyPairName derives an EC2 key pair name from a stored key_pointer: the
// pointer's file stem, so `~/.ssh/web-1.pem` and `keys/web-1.pem` both name the
// pair `web-1`.
//
// It is retained for callers that need the shape, but the printed command no
// longer uses it: provider_key is the declared provider-side identity and a
// local file stem may never become one (R59.3, S20 §3). An unusable pointer
// yields "".
func KeyPairName(pointer string) string {
	trimmed := strings.TrimSpace(pointer)
	if trimmed == "" || strings.ContainsAny(trimmed, " \t\r\n") {
		return ""
	}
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
