// Package awscli is the pure AWS CLI layer of the EC2 observation path.
//
// It builds the exact argv the AWS CLI receives, parses the JSON it returns and
// classifies a failed call into a stable refusal. Nothing here imports os/exec,
// reads the environment or opens a socket: internal/runner executes an argv this
// package produced, and internal/adapter maps the parsed rows onto card facts.
// The profile is the fixed literal "default"; no caller text can choose it.
package awscli

import (
	"errors"
	"fmt"
	"regexp"
)

// Profile is the only AWS CLI profile this rollout uses. It is a name, never a
// key, token or credential value.
const Profile = "default"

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
func instanceArgv(region, call, id string) ([]string, error) {
	if !ValidInstanceID(id) {
		return nil, fmt.Errorf("%w: %q", ErrInvalidInstanceID, id)
	}
	return []string{
		"aws", "--profile", Profile, "--region", region,
		"ec2", call, "--instance-ids", id, "--output", "json",
	}, nil
}

// ListArgv is `aws ec2 describe-instances` for every instance in region.
func ListArgv(region string) []string {
	return []string{
		"aws", "--profile", Profile, "--region", region,
		"ec2", "describe-instances", "--output", "json",
	}
}

// DescribeArgv is `aws ec2 describe-instances` for exactly one instance.
func DescribeArgv(region, id string) ([]string, error) {
	return instanceArgv(region, "describe-instances", id)
}

// StartArgv is `aws ec2 start-instances` for exactly one instance.
func StartArgv(region, id string) ([]string, error) {
	return instanceArgv(region, "start-instances", id)
}

// StopArgv is `aws ec2 stop-instances` for exactly one instance.
func StopArgv(region, id string) ([]string, error) {
	return instanceArgv(region, "stop-instances", id)
}

// TerminateArgv is `aws ec2 terminate-instances` for exactly one instance. It
// is the real destroy path (owner ruling 2), not a stop under another name.
func TerminateArgv(region, id string) ([]string, error) {
	return instanceArgv(region, "terminate-instances", id)
}

// RegionsArgv is `aws ec2 describe-regions` observed through region.
func RegionsArgv(region string) []string {
	return []string{
		"aws", "--profile", Profile, "--region", region,
		"ec2", "describe-regions", "--output", "json",
	}
}
