// File aws_tags.go: the read that closes the provisioning loop (R56.2, S19 §4).
//
// `new` prints a run-instances command whose tags carry james:id=<card id>.
// Once the operator runs it, the instance exists but no card names it: the
// draft card still has no provider id. This read is how sync finds it — one
// `describe-instances` per region, then the james:id tag of every instance it
// lists. It is a read only: the argv comes from internal/awscli (which builds no
// mutating call here) and nothing is written.
//
// The tag is read from the same payload awscli.ParseDescribe maps; ParseDescribe
// carries no tags, so this file walks the payload's tag arrays itself and takes
// the state mapping from ParseDescribe rather than re-deriving the store's state
// vocabulary a second time.
package adapter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/algoboy-kevin/go-james/internal/awscli"
	"github.com/algoboy-kevin/go-james/internal/runner"
)

// TagReadUnsupportedCode refuses a tag read on an adapter that holds no tag
// table: the in-process fake models one canned instance and no tags, so it can
// never be the source of an adoption.
const TagReadUnsupportedCode = "tag_read_unsupported"

// TaggedInstance is one instance a region-wide read found, with the james:id tag
// that ties it to the card that asked for it. CardID is empty when the instance
// carries no james:id tag, so an untagged machine is never proposed for
// adoption.
type TaggedInstance struct {
	ID     string
	State  string
	Name   string
	CardID string
}

// TaggedInstances lists every instance in the configured regions with the
// james:id tag it carries. It is the capability sync uses to match a draft card
// to the machine the printed command created.
//
// A region the profile refuses is remembered, not fatal: one denied region never
// stops the others. Only when every region denied does the read report
// ErrDeniedRead. The returned how is the argv of the last call that answered, so
// a proposal names the command that saw the tag (R7).
func (a *AWS) TaggedInstances(opt Options) ([]TaggedInstance, string, error) {
	if err := Validate(ObserveOp, opt); err != nil {
		return nil, "", err
	}
	if a.Runner == nil {
		// The in-process fake has one canned instance and no tags; a caller
		// that needs a tag match must read a real account.
		return nil, "", Refusal{
			Code:    TagReadUnsupportedCode,
			Field:   "adapter",
			Message: "the in-process aws adapter holds no instance tags, so it cannot match a james:id tag",
			Fix:     "run 'james sync' against the real account (no fake runner)",
		}
	}
	if !awscli.ValidProfile(strings.TrimSpace(a.Account)) {
		return nil, "", Refusal{
			Code:    ProfileNameInvalidCode,
			Field:   AccountFlag,
			Message: "the configured AWS account is not a valid profile name",
			Fix:     "set adapters[].account to a profile named in ~/.aws/config, or pass --account <profile>",
		}
	}
	if len(a.Regions) == 0 {
		return nil, "", Refusal{
			Code:    RegionRequiredCode,
			Field:   RegionFlag,
			Message: "an AWS CLI read needs at least one --region",
			Fix:     "pass --region <region-id>, for example --region us-east-1",
		}
	}

	var out []TaggedInstance
	how := ""
	denied := false
	for _, region := range a.Regions {
		found, call, err := a.taggedInRegion(region)
		if err != nil {
			if errors.Is(err, ErrDeniedRead) {
				denied = true
				continue
			}
			return nil, call, err
		}
		out = append(out, found...)
		how = call
	}
	if len(out) == 0 && denied {
		return nil, "", fmt.Errorf("%w: %w", ErrDeniedRead, CLIError{Code: awscli.CodePermission})
	}
	return out, how, nil
}

// taggedInRegion runs one `describe-instances` in one region and returns the
// instances it lists with their james:id tag.
func (a *AWS) taggedInRegion(region string) ([]TaggedInstance, string, error) {
	argv := awscli.ListArgvWithProfile(a.Account, region)
	how := strings.Join(argv, " ")
	res, runErr := a.Runner.Run(context.Background(), runner.Invocation{
		Program: argv[0],
		Args:    argv[1:],
	})
	if runErr != nil {
		timedOut := errors.Is(runErr, context.DeadlineExceeded) || errors.Is(runErr, context.Canceled)
		denial := awscli.Classify("", 0, timedOut, !timedOut)
		return nil, how, cliErrorFor(denial, string(res.Stderr))
	}
	denial := awscli.Classify(string(res.Stderr), res.RC, false, false)
	switch denial.Kind {
	case awscli.DenialPermission:
		return nil, how, fmt.Errorf("%w: %w", ErrDeniedRead, cliErrorFor(denial, string(res.Stderr)))
	case awscli.DenialNotFound:
		return nil, how, nil
	}
	if denial.Code != "" {
		return nil, how, cliErrorFor(denial, string(res.Stderr))
	}
	// One gate for the response itself (R47, S13): rc, stderr and the body.
	if err := validateStdout("describe-instances", res.Stdout, res.Stderr, res.RC); err != nil {
		return nil, how, err
	}
	instances, parseErr := awscli.ParseDescribe(res.Stdout)
	if parseErr != nil {
		return nil, how, badResponseRefusal("describe-instances")
	}
	tags, parseErr := parseCardTags(res.Stdout)
	if parseErr != nil {
		return nil, how, badResponseRefusal("describe-instances")
	}
	out := make([]TaggedInstance, 0, len(instances))
	for id, instance := range instances {
		out = append(out, TaggedInstance{
			ID:     id,
			State:  instance.State,
			Name:   instance.Name,
			CardID: strings.TrimSpace(tags[id]),
		})
	}
	return out, how, nil
}

// tagPayload mirrors only the tag arrays this file reads. Every other key of the
// describe payload is ignored, exactly as awscli's own decoder ignores it.
type tagPayload struct {
	Reservations []struct {
		Instances []struct {
			InstanceID string `json:"InstanceId"`
			Tags       []struct {
				Key   string `json:"Key"`
				Value string `json:"Value"`
			} `json:"Tags"`
		} `json:"Instances"`
	} `json:"Reservations"`
}

// parseCardTags returns instance id -> james:id tag value for one describe
// payload. An instance without the tag maps to "", which is a miss, not an
// adoption.
func parseCardTags(data []byte) (map[string]string, error) {
	var payload tagPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, err
	}
	out := make(map[string]string)
	for _, reservation := range payload.Reservations {
		for _, instance := range reservation.Instances {
			if instance.InstanceID == "" {
				continue
			}
			for _, tag := range instance.Tags {
				if tag.Key == CardTagKey {
					out[instance.InstanceID] = strings.TrimSpace(tag.Value)
					break
				}
			}
		}
	}
	return out, nil
}

// CardOwner returns the instance in list whose james:id tag equals cardID, and
// whether there is exactly one such instance. A card id matched twice is
// ambiguous: two machines cannot both be the card's machine.
func CardOwner(list []TaggedInstance, cardID string) (TaggedInstance, bool, bool) {
	cardID = strings.TrimSpace(cardID)
	if cardID == "" {
		return TaggedInstance{}, false, false
	}
	var found TaggedInstance
	matches := 0
	for _, instance := range list {
		if instance.CardID != cardID {
			continue
		}
		matches++
		if matches == 1 {
			found = instance
		}
	}
	if matches == 0 {
		return TaggedInstance{}, false, false
	}
	if matches > 1 {
		return TaggedInstance{}, false, true
	}
	return found, true, false
}
