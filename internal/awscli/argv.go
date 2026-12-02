// Package awscli is the pure AWS CLI layer of the EC2 observation path.
//
// It builds the exact argv the AWS CLI receives, parses the JSON it returns and
// classifies a failed call into a stable refusal. Nothing here imports os/exec,
// reads the environment or opens a socket: internal/runner executes an argv this
// package produced, and internal/adapter maps the parsed rows onto card facts.
// The profile is a name the adapter resolved from the store config or an
// explicit --account; it is never a key, token or credential value, and
// ValidProfile refuses a value that is not a profile name.
package awscli

import (
	"errors"
	"fmt"
	"regexp"
)

// Profile is the default AWS CLI profile: the one a store that configures no
// adapter account uses, and the one every pre-JMS-68 build hardcoded. It is a
// name, never a key, token or credential value.
const Profile = "default"

// profilePattern is the shape of an AWS CLI profile name before it may become
// part of an argv: a leading letter or digit, then letters, digits and the
// punctuation AWS allows in a config section name. Whitespace, quotes, slashes,
// '~', ':' and '=' are refused, so no shell metacharacter or path can be
// smuggled through the profile slot.
var profilePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_+=,.@-]{0,63}$`)

// ValidProfile reports whether name has the shape of an AWS CLI profile name.
func ValidProfile(name string) bool { return profilePattern.MatchString(name) }

// ErrInvalidInstanceID is returned before any argv is built when a provider id
// does not have the documented EC2 instance-id shape.
var ErrInvalidInstanceID = errors.New("awscli: invalid instance id")

// instanceIDPattern is the shape a provider id must match before any argv
// exists (OPS-24). It is anchored, so a suffix or prefix is refused.
var instanceIDPattern = regexp.MustCompile(`^i-[0-9a-f]{8,17}$`)

// ValidInstanceID reports whether id has the EC2 instance-id shape.
func ValidInstanceID(id string) bool { return instanceIDPattern.MatchString(id) }

// instanceArgv builds one EC2 instance action: profile and region precede the
// service, the instance ids follow the call, and --output json is last.
func instanceArgv(profile, region, call, id string) ([]string, error) {
	if !ValidInstanceID(id) {
		return nil, fmt.Errorf("%w: %q", ErrInvalidInstanceID, id)
	}
	return []string{
		"aws", "--profile", profile, "--region", region,
		"ec2", call, "--instance-ids", id, "--output", "json",
	}, nil
}

// ListArgvWithProfile is `aws --profile <profile> ec2 describe-instances` for
// every instance in region. Production passes the account the store config or
// --account resolved; ListArgv is the unconfigured default-profile spelling.
func ListArgvWithProfile(profile, region string) []string {
	return []string{
		"aws", "--profile", profile, "--region", region,
		"ec2", "describe-instances", "--output", "json",
	}
}

// DescribeArgvWithProfile is `aws ec2 describe-instances` for exactly one
// instance under the given profile.
func DescribeArgvWithProfile(profile, region, id string) ([]string, error) {
	return instanceArgv(profile, region, "describe-instances", id)
}

// StartArgvWithProfile is `aws ec2 start-instances` for exactly one instance
// under the given profile.
func StartArgvWithProfile(profile, region, id string) ([]string, error) {
	return instanceArgv(profile, region, "start-instances", id)
}

// StopArgvWithProfile is `aws ec2 stop-instances` for exactly one instance
// under the given profile.
func StopArgvWithProfile(profile, region, id string) ([]string, error) {
	return instanceArgv(profile, region, "stop-instances", id)
}

// TerminateArgvWithProfile is `aws ec2 terminate-instances` for exactly one
// instance under the given profile. It is the real destroy path (owner ruling
// 2), not a stop under another name.
func TerminateArgvWithProfile(profile, region, id string) ([]string, error) {
	return instanceArgv(profile, region, "terminate-instances", id)
}

// RegionsArgvWithProfile is `aws ec2 describe-regions` observed through region
// under the given profile.
func RegionsArgvWithProfile(profile, region string) []string {
	return []string{
		"aws", "--profile", profile, "--region", region,
		"ec2", "describe-regions", "--output", "json",
	}
}

// ListArgv is ListArgvWithProfile under the default profile. It is the
// unconfigured spelling; a verb must pass its resolved account to the
// WithProfile form so a configured store is never read as `default`.
func ListArgv(region string) []string {
	return ListArgvWithProfile(Profile, region)
}

// DescribeArgv is DescribeArgvWithProfile under the default profile.
func DescribeArgv(region, id string) ([]string, error) {
	return DescribeArgvWithProfile(Profile, region, id)
}

// StartArgv is StartArgvWithProfile under the default profile.
func StartArgv(region, id string) ([]string, error) {
	return StartArgvWithProfile(Profile, region, id)
}

// StopArgv is StopArgvWithProfile under the default profile.
func StopArgv(region, id string) ([]string, error) {
	return StopArgvWithProfile(Profile, region, id)
}

// TerminateArgv is TerminateArgvWithProfile under the default profile.
func TerminateArgv(region, id string) ([]string, error) {
	return TerminateArgvWithProfile(Profile, region, id)
}

// RegionsArgv is RegionsArgvWithProfile under the default profile.
func RegionsArgv(region string) []string {
	return RegionsArgvWithProfile(Profile, region)
}
