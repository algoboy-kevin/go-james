package awscli

import "strings"

// DenialKind groups refusals by what went wrong. It is diagnostic: the stable
// contract is Denial.Code, which callers report and later cards must not
// change.
type DenialKind string

const (
	// DenialSpawn means the AWS CLI could not be started at all.
	DenialSpawn DenialKind = "spawn"
	// DenialTimeout means the call exceeded its deadline.
	DenialTimeout DenialKind = "timeout"
	// DenialPermission means the profile was refused by policy, rights or auth.
	DenialPermission DenialKind = "permission"
	// DenialNotFound means the provider answered that the instance id is unknown.
	DenialNotFound DenialKind = "not_found"
	// DenialGeneric means a non-zero exit with no recognised marker.
	DenialGeneric DenialKind = "generic"
	// DenialBadJSON means the call succeeded but its stdout was unreadable.
	DenialBadJSON DenialKind = "bad_json"
)

// Stable refusal codes. They are reported to the owner and must not change.
const (
	CodeSpawnFailed = "aws_spawn_failed"
	CodeTimeout     = "aws_timeout"
	CodePermission  = "provider_permission_denied"
	CodeNotFound    = "aws_not_found"
	CodeGeneric     = "aws_failed"
	CodeBadJSON     = "bad_json"
)

// Denial is the classified outcome of a failed call. The zero Denial means the
// call failed no classification: rc was zero and no marker matched.
type Denial struct {
	Code string
	Kind DenialKind
}

// permissionMarkers are the stderr fragments the authoritative plugin treats as
// a provider refusal (cloud.py:33-36). Matching is case-sensitive, as there.
var permissionMarkers = []string{
	"UnauthorizedOperation",
	"AccessDenied",
	"AuthFailure",
	"UnauthorizedAccess",
	"OptInRequired",
}

// notFoundMarker is a describe miss, not a failed read (OPS-24).
const notFoundMarker = "InvalidInstanceID.NotFound"

// Classify turns a finished call's stderr and exit status into a stable denial.
// Transport outcomes win over text: a spawn failure or timeout is reported as
// such even when stderr also carries a provider marker. The caller reports bad
// JSON separately with BadJSONDenial because a zero exit has no stderr signal.
func Classify(stderr string, rc int, timedOut bool, spawnFailed bool) Denial {
	switch {
	case spawnFailed:
		return Denial{Code: CodeSpawnFailed, Kind: DenialSpawn}
	case timedOut:
		return Denial{Code: CodeTimeout, Kind: DenialTimeout}
	}
	for _, marker := range permissionMarkers {
		if strings.Contains(stderr, marker) {
			return Denial{Code: CodePermission, Kind: DenialPermission}
		}
	}
	if strings.Contains(stderr, notFoundMarker) {
		return Denial{Code: CodeNotFound, Kind: DenialNotFound}
	}
	if rc != 0 {
		return Denial{Code: CodeGeneric, Kind: DenialGeneric}
	}
	return Denial{}
}

// BadJSONDenial is the denial a caller reports when ParseDescribe or
// ParseRegions returned ErrBadJSON.
func BadJSONDenial() Denial { return Denial{Code: CodeBadJSON, Kind: DenialBadJSON} }
