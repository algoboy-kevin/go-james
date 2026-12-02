package awscli

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// ErrBadJSON is returned when a successful call's stdout is not the JSON shape
// this package understands. It is a distinct outcome from a provider refusal.
var ErrBadJSON = errors.New("awscli: unreadable JSON output")

// Instance is one EC2 instance reduced to the fields the adapter needs. State
// is always one of active, stopped, destroyed or transitioning; Transitioning
// records that the provider reported an in-flight state instead of a settled
// one, so the caller can emit a warning finding rather than writing a state.
type Instance struct {
	ID            string
	Name          string
	State         string
	Transitioning bool
	Size          string
	Specs         string
	CPU           int
	Address       string
	LaunchedAt    string
}

// describePayload mirrors only the fields this package reads. encoding/json
// ignores every other key, so unknown provider fields never affect a parse.
type describePayload struct {
	Reservations []struct {
		Instances []describeInstance `json:"Instances"`
	} `json:"Reservations"`
}

type describeInstance struct {
	InstanceID      string `json:"InstanceId"`
	InstanceType    string `json:"InstanceType"`
	PublicIPAddress string `json:"PublicIpAddress"`
	LaunchTime      string `json:"LaunchTime"`
	Tags            []tag  `json:"Tags"`
	State           struct {
		Name string `json:"Name"`
	} `json:"State"`
	CpuOptions *struct {
		CoreCount      *int `json:"CoreCount"`
		ThreadsPerCore *int `json:"ThreadsPerCore"`
	} `json:"CpuOptions"`
}

// tag is one EC2 tag pair. Only the Name tag is read.
type tag struct {
	Key   string `json:"Key"`
	Value string `json:"Value"`
}

// ParseDescribe turns `aws ec2 describe-instances --output json` into instances
// keyed by provider id. Reservations and their Instances are walked in payload
// order. An unknown state is an error, never an invented state.
func ParseDescribe(data []byte) (map[string]Instance, error) {
	var payload describePayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadJSON, err)
	}
	instances := make(map[string]Instance)
	for _, reservation := range payload.Reservations {
		for _, raw := range reservation.Instances {
			if raw.InstanceID == "" {
				return nil, fmt.Errorf("%w: instance without InstanceId", ErrBadJSON)
			}
			state, transitioning, err := translateState(raw.State.Name)
			if err != nil {
				return nil, err
			}
			cpu := 0
			if raw.CpuOptions != nil && raw.CpuOptions.CoreCount != nil && raw.CpuOptions.ThreadsPerCore != nil {
				cpu = *raw.CpuOptions.CoreCount * *raw.CpuOptions.ThreadsPerCore
			}
			instances[raw.InstanceID] = Instance{
				ID:            raw.InstanceID,
				Name:          tagValue(raw.Tags, "Name"),
				State:         state,
				Transitioning: transitioning,
				Size:          raw.InstanceType,
				Specs:         raw.InstanceType,
				CPU:           cpu,
				Address:       raw.PublicIPAddress,
				LaunchedAt:    normaliseStamp(raw.LaunchTime),
			}
		}
	}
	return instances, nil
}

// tagValue returns the value of the first tag with key, or "" when absent.
func tagValue(tags []tag, key string) string {
	for _, t := range tags {
		if t.Key == key {
			return t.Value
		}
	}
	return ""
}

// translateState maps an EC2 state name onto the one store vocabulary. The
// three in-flight states report transitioning; every other unknown name is an
// error so a new provider state cannot be written silently.
func translateState(name string) (state string, transitioning bool, err error) {
	switch name {
	case "running":
		return "active", false, nil
	case "stopped":
		return "stopped", false, nil
	case "terminated":
		return "destroyed", false, nil
	case "pending", "stopping", "shutting-down":
		return "transitioning", true, nil
	default:
		return "", false, fmt.Errorf("awscli: unknown instance state %q", name)
	}
}

// normaliseStamp renders the CLI's ISO timestamp as second-precision UTC
// RFC3339, the store's one stamp form. An absent or unreadable stamp is "".
func normaliseStamp(text string) string {
	if text == "" {
		return ""
	}
	parsed, err := time.Parse(time.RFC3339, text)
	if err != nil {
		return ""
	}
	return parsed.UTC().Truncate(time.Second).Format(time.RFC3339)
}

// regionsPayload mirrors only the region names.
type regionsPayload struct {
	Regions []struct {
		RegionName string `json:"RegionName"`
	} `json:"Regions"`
}

// ParseRegions turns `aws ec2 describe-regions --output json` into region
// names in payload order. Duplicates keep their first occurrence and empty
// names are skipped.
func ParseRegions(data []byte) ([]string, error) {
	var payload regionsPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadJSON, err)
	}
	names := make([]string, 0, len(payload.Regions))
	seen := make(map[string]bool, len(payload.Regions))
	for _, region := range payload.Regions {
		if region.RegionName == "" || seen[region.RegionName] {
			continue
		}
		seen[region.RegionName] = true
		names = append(names, region.RegionName)
	}
	return names, nil
}
