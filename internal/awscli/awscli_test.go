package awscli

// These tests start no process and import no execution package. Every argv is a
// pure value; every payload is a string.

import (
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"
)

// pluginFixturePath is the authoritative plugin's describe-instances payload.
// It is read at test time when present; CI runs on a host without it, so the
// same first instance is also carried inline by embeddedDescribe.
const pluginFixturePath = "/Users/kevin/.hermes/plugins/ops/tests/fixtures/aws-describe-instance.json"

// embeddedDescribe is a three-instance payload: a running instance matching the
// plugin fixture, a terminated one and a pending one with no optional fields.
// Unknown provider keys are included deliberately to prove they are ignored.
const embeddedDescribe = `{
  "Reservations": [
    {
      "ReservationId": "r-09acd8a1e5e2c7018",
      "OwnerId": "111122223333",
      "Instances": [
        {
          "InstanceId": "i-080a2beab250eb953",
          "InstanceType": "t4g.large",
          "PublicIpAddress": "203.0.113.54",
          "LaunchTime": "2026-11-26T13:35:43+00:00",
          "CpuOptions": {"CoreCount": 2, "ThreadsPerCore": 1},
          "State": {"Code": 16, "Name": "running"},
          "Tags": [
            {"Key": "Name", "Value": "gms-storage1-fit"},
            {"Key": "Purpose", "Value": "STORAGE1 8GiB ARM fit test"}
          ],
          "Architecture": "arm64",
          "EbsOptimized": false,
          "IamInstanceProfile": {"Arn": "arn:aws:iam::111122223333:instance-profile/ignored"}
        }
      ]
    },
    {
      "ReservationId": "r-0123456789abcdef0",
      "Instances": [
        {
          "InstanceId": "i-0123456789abcdef0",
          "InstanceType": "t3.micro",
          "LaunchTime": "2026-11-01T00:00:00Z",
          "CpuOptions": {"CoreCount": 2, "ThreadsPerCore": 2},
          "State": {"Code": 48, "Name": "terminated"},
          "Tags": [{"Key": "Name", "Value": "old-box"}]
        },
        {
          "InstanceId": "i-0a1b2c3d4e5f67890",
          "InstanceType": "m5.large",
          "State": {"Code": 0, "Name": "pending"},
          "Tags": []
        }
      ]
    }
  ]
}`

// embeddedDescribeExpected is the exact parse of embeddedDescribe.
var embeddedDescribeExpected = map[string]Instance{
	"i-080a2beab250eb953": {
		ID: "i-080a2beab250eb953", Name: "gms-storage1-fit",
		State: "active", Transitioning: false,
		Size: "t4g.large", Specs: "t4g.large", CPU: 2,
		Address: "203.0.113.54", LaunchedAt: "2026-11-26T13:35:43Z",
	},
	"i-0123456789abcdef0": {
		ID: "i-0123456789abcdef0", Name: "old-box",
		State: "destroyed", Transitioning: false,
		Size: "t3.micro", Specs: "t3.micro", CPU: 4,
		LaunchedAt: "2026-11-01T00:00:00Z",
	},
	"i-0a1b2c3d4e5f67890": {
		ID:    "i-0a1b2c3d4e5f67890",
		State: "transitioning", Transitioning: true,
		Size: "m5.large", Specs: "m5.large",
	},
}

func TestDescribeInstancesArgsGolden(t *testing.T) {
	t.Run("list region only", func(t *testing.T) {
		got := ListArgv("ap-northeast-1")
		t.Logf("list argv: %#v", got)
		want := []string{
			"aws", "--profile", "default", "--region", "ap-northeast-1",
			"ec2", "describe-instances", "--output", "json",
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("ListArgv = %#v, want %#v", got, want)
		}
	})

	t.Run("describe one instance", func(t *testing.T) {
		got, err := DescribeArgv("eu-west-2", "i-080a2beab250eb953")
		if err != nil {
			t.Fatalf("DescribeArgv returned error: %v", err)
		}
		t.Logf("describe argv: %#v", got)
		want := []string{
			"aws", "--profile", "default", "--region", "eu-west-2",
			"ec2", "describe-instances", "--instance-ids", "i-080a2beab250eb953",
			"--output", "json",
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("DescribeArgv = %#v, want %#v", got, want)
		}
	})
}

func TestLifecycleArgsGolden(t *testing.T) {
	const region = "us-west-2"
	const id = "i-0123456789abcdef0"

	tests := []struct {
		name string
		call string
		argv func(string, string) ([]string, error)
	}{
		{"start", "start-instances", StartArgv},
		{"stop", "stop-instances", StopArgv},
		{"terminate", "terminate-instances", TerminateArgv},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.argv(region, id)
			if err != nil {
				t.Fatalf("%s argv returned error: %v", tc.name, err)
			}
			t.Logf("%s argv: %#v", tc.name, got)
			want := []string{
				"aws", "--profile", "default", "--region", region,
				"ec2", tc.call, "--instance-ids", id, "--output", "json",
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("%s argv = %#v, want %#v", tc.name, got, want)
			}
		})
	}

	t.Run("invalid id refused before argv", func(t *testing.T) {
		for _, id := range []string{"", "i-", "i-1234", "i-ABCDEF12", "x-i-0123abcd", "i-0123456789abcdef0123"} {
			got, err := TerminateArgv(region, id)
			if !errors.Is(err, ErrInvalidInstanceID) {
				t.Fatalf("TerminateArgv(%q) error = %v, want ErrInvalidInstanceID", id, err)
			}
			if got != nil {
				t.Fatalf("TerminateArgv(%q) = %#v, want nil argv", id, got)
			}
			t.Logf("refused id %q -> %v", id, err)
		}
	})
}

func TestDescribeRegionsArgsGolden(t *testing.T) {
	got := RegionsArgv("us-east-1")
	t.Logf("regions argv: %#v", got)
	want := []string{
		"aws", "--profile", "default", "--region", "us-east-1",
		"ec2", "describe-regions", "--output", "json",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("RegionsArgv = %#v, want %#v", got, want)
	}
}

func TestValidInstanceID(t *testing.T) {
	tests := []struct {
		id   string
		want bool
	}{
		{"i-0123abcd", true},            // 8 hex chars, lower bound
		{"i-0123456789abcdef", true},    // 16 hex chars
		{"i-0123456789abcdef0", true},   // 17 hex chars, upper bound
		{"i-01234567", true},            // 8 hex chars
		{"", false},                     // empty
		{"i-", false},                   // prefix only
		{"i-0123abc", false},            // 7 hex chars
		{"i-0123456789abcdef01", false}, // 18 hex chars
		{"i-ABCDEF12", false},           // uppercase hex
		{"I-0123abcd", false},           // uppercase prefix
		{"i-0123abcg", false},           // non-hex character
		{"xi-0123abcd", false},          // prefix text
		{"i-0123abcd ", false},          // trailing space
		{"i-0123abcd; rm -rf /", false}, // shell text
	}
	for _, tc := range tests {
		if got := ValidInstanceID(tc.id); got != tc.want {
			t.Errorf("ValidInstanceID(%q) = %v, want %v", tc.id, got, tc.want)
		}
	}
}

func TestParseDescribeGolden(t *testing.T) {
	got, err := ParseDescribe([]byte(embeddedDescribe))
	if err != nil {
		t.Fatalf("ParseDescribe returned error: %v", err)
	}
	if !reflect.DeepEqual(got, embeddedDescribeExpected) {
		t.Fatalf("ParseDescribe = %#v, want %#v", got, embeddedDescribeExpected)
	}
	if len(got) != 3 {
		t.Fatalf("ParseDescribe returned %d instances, want 3", len(got))
	}
	for id, want := range embeddedDescribeExpected {
		if got[id] != want {
			t.Errorf("instance %s = %#v, want %#v", id, got[id], want)
		}
	}
}

// TestParseDescribePluginFixture pins parity with the authoritative plugin
// payload when it is readable. On a host without it (CI) the inline copy of the
// same instance is used, so the test still runs.
func TestParseDescribePluginFixture(t *testing.T) {
	data, err := os.ReadFile(pluginFixturePath)
	if err != nil {
		t.Logf("plugin fixture unreadable (%v); using inline equivalent", err)
		data = []byte(embeddedDescribe)
	}
	got, err := ParseDescribe(data)
	if err != nil {
		t.Fatalf("ParseDescribe returned error: %v", err)
	}
	instance, ok := got["i-080a2beab250eb953"]
	if !ok {
		t.Fatalf("fixture instance missing; got %d instances", len(got))
	}
	want := Instance{
		ID: "i-080a2beab250eb953", Name: "gms-storage1-fit",
		State: "active", Transitioning: false,
		Size: "t4g.large", Specs: "t4g.large", CPU: 2,
		Address: "203.0.113.54", LaunchedAt: "2026-11-26T13:35:43Z",
	}
	if instance != want {
		t.Fatalf("fixture instance = %#v, want %#v", instance, want)
	}
}

func TestParseDescribeBadJSON(t *testing.T) {
	for _, data := range []string{"", "not json", `{"Reservations": "nope"}`, `{"Reservations":[{"Instances":[{"InstanceId":"i-0123abcd","State":{"Name":"weird"}}]}]}`} {
		if _, err := ParseDescribe([]byte(data)); err == nil {
			t.Fatalf("ParseDescribe(%q) returned nil error", data)
		}
	}
	if _, err := ParseDescribe([]byte("not json")); !errors.Is(err, ErrBadJSON) {
		t.Fatalf("ParseDescribe error = %v, want ErrBadJSON", err)
	}
}

func TestParseRegionsGolden(t *testing.T) {
	data := `{"Regions":[
		{"RegionName":"us-west-2"},
		{"RegionName":"eu-west-1"},
		{"RegionName":"us-west-2"},
		{"RegionName":""},
		{"RegionName":"ap-south-1"}
	]}`
	got, err := ParseRegions([]byte(data))
	if err != nil {
		t.Fatalf("ParseRegions returned error: %v", err)
	}
	t.Logf("regions: %#v", got)
	want := []string{"us-west-2", "eu-west-1", "ap-south-1"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ParseRegions = %#v, want %#v (payload order, first occurrence)", got, want)
	}

	if _, err := ParseRegions([]byte(`{"Regions":"nope"}`)); !errors.Is(err, ErrBadJSON) {
		t.Fatalf("ParseRegions bad payload error = %v, want ErrBadJSON", err)
	}
}

func TestClassifyPermissionTable(t *testing.T) {
	tests := []struct {
		name   string
		stderr string
		rc     int
		want   Denial
	}{
		{"UnauthorizedOperation", "An error occurred (UnauthorizedOperation) when calling the StartInstances operation", 255, Denial{CodePermission, DenialPermission}},
		{"AccessDenied", "An error occurred (AccessDenied) when calling the TerminateInstances operation", 255, Denial{CodePermission, DenialPermission}},
		{"AuthFailure", "AuthFailure: AWS was not able to validate the provided access credentials", 255, Denial{CodePermission, DenialPermission}},
		{"UnauthorizedAccess", "UnauthorizedAccess: not authorised", 255, Denial{CodePermission, DenialPermission}},
		{"OptInRequired", "OptInRequired: region not opted in", 255, Denial{CodePermission, DenialPermission}},
		{"marker on later line", "first line\nAn error occurred (AccessDenied)\n", 1, Denial{CodePermission, DenialPermission}},
		{"no match generic", "connect ECONNREFUSED", 255, Denial{CodeGeneric, DenialGeneric}},
		{"clean success", "", 0, Denial{}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := Classify(tc.stderr, tc.rc, false, false); got != tc.want {
				t.Fatalf("Classify(%q, %d) = %#v, want %#v", tc.stderr, tc.rc, got, tc.want)
			}
		})
	}
}

func TestClassifyNotFound(t *testing.T) {
	stderr := "An error occurred (InvalidInstanceID.NotFound) when calling the DescribeInstances operation: The instance ID 'i-0123abcd' does not exist"
	want := Denial{CodeNotFound, DenialNotFound}
	if got := Classify(stderr, 255, false, false); got != want {
		t.Fatalf("Classify not-found = %#v, want %#v", got, want)
	}
}

func TestClassifyBadJSON(t *testing.T) {
	want := Denial{CodeBadJSON, DenialBadJSON}
	if got := BadJSONDenial(); got != want {
		t.Fatalf("BadJSONDenial = %#v, want %#v", got, want)
	}
	if _, err := ParseDescribe([]byte("<html>")); !errors.Is(err, ErrBadJSON) {
		t.Fatalf("parser error = %v, want ErrBadJSON", err)
	}
}

func TestClassifyTimeout(t *testing.T) {
	want := Denial{CodeTimeout, DenialTimeout}
	if got := Classify("", 0, true, false); got != want {
		t.Fatalf("Classify timeout = %#v, want %#v", got, want)
	}
	// Transport outcome wins over a provider marker in stderr.
	if got := Classify("AccessDenied", 255, true, false); got != want {
		t.Fatalf("Classify timeout with marker = %#v, want %#v", got, want)
	}
}

func TestClassifySpawn(t *testing.T) {
	want := Denial{CodeSpawnFailed, DenialSpawn}
	if got := Classify("", 0, false, true); got != want {
		t.Fatalf("Classify spawn = %#v, want %#v", got, want)
	}
	// Spawn failure outranks timeout and every stderr marker.
	if got := Classify("AccessDenied", 255, true, true); got != want {
		t.Fatalf("Classify spawn precedence = %#v, want %#v", got, want)
	}
}

func TestClassifyGeneric(t *testing.T) {
	want := Denial{CodeGeneric, DenialGeneric}
	for _, stderr := range []string{"", "An error occurred (SomethingElse)", "Could not connect to the endpoint URL"} {
		if got := Classify(stderr, 2, false, false); got != want {
			t.Fatalf("Classify(%q, 2) = %#v, want %#v", stderr, got, want)
		}
	}
	if got := Classify("", 0, false, false); got != (Denial{}) {
		t.Fatalf("Classify clean success = %#v, want zero Denial", got)
	}
}

func TestStateTable(t *testing.T) {
	tests := []struct {
		name          string
		state         string
		want          string
		transitioning bool
		wantErr       bool
	}{
		{"running", "running", "active", false, false},
		{"stopped", "stopped", "stopped", false, false},
		{"terminated", "terminated", "destroyed", false, false},
		{"pending", "pending", "transitioning", true, false},
		{"stopping", "stopping", "transitioning", true, false},
		{"shutting-down", "shutting-down", "transitioning", true, false},
		{"unknown", "hibernated", "", false, true},
		{"empty", "", "", false, true},
		{"underscore variant", "shutting_down", "", false, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, transitioning, err := translateState(tc.state)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("translateState(%q) = %q, want error", tc.state, got)
				}
				if got != "" {
					t.Fatalf("translateState(%q) state = %q, want empty on error", tc.state, got)
				}
				if !strings.Contains(err.Error(), "unknown instance state") {
					t.Fatalf("translateState(%q) error = %v, want unknown-state message", tc.state, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("translateState(%q) returned error: %v", tc.state, err)
			}
			if got != tc.want || transitioning != tc.transitioning {
				t.Fatalf("translateState(%q) = (%q, %v), want (%q, %v)", tc.state, got, transitioning, tc.want, tc.transitioning)
			}
		})
	}
}
