// File opsimport_test.go: the pure proofs for `james import-ops` (R24, F6).
//
// No case starts a process or touches a file: the argv builder, the JSON
// parser, the machine-to-card mapping and the credential scrub are the seams
// under test. The whole-file scan of written cards lives in
// internal/cmd/importops_test.go, where files exist.
package opsimport

import (
	"errors"
	"strings"
	"testing"

	"github.com/algoboy-kevin/go-james/internal/model"
)

// machineRow is one row of the frozen store as `.mode json` prints it. The
// provider id comes from the incarnation join.
func machineRow(overrides map[string]string) string {
	row := map[string]string{
		"name":        `"GMS Storage 1"`,
		"type":        `"ec2"`,
		"purpose":     `"storage fit test"`,
		"notes":       `""`,
		"keep":        `"keep"`,
		"key_pointer": `"keys/tokyo.pem"`,
		"login_user":  `"ubuntu"`,
		"ssh_port":    `22`,
		"route":       `null`,
		"state":       `"running"`,
		"address":     `"203.0.113.54"`,
		"size_slug":   `"t4g.large"`,
		"cpu_count":   `2`,
		"ram_mb":      `7802`,
		"storage_gb":  `38`,
		"rate_source": `null`,
		"provider_id": `"i-0123456789abcdef0"`,
	}
	for key, value := range overrides {
		row[key] = value
	}
	fields := make([]string, 0, len(Columns()))
	for _, col := range Columns() {
		fields = append(fields, `"`+col+`":`+row[col])
	}
	return "{" + strings.Join(fields, ",") + "}"
}

func TestArgsAreReadOnly(t *testing.T) {
	args := Args("/tmp/ops store/ops.db", "select 1")
	if len(args) != 4 {
		t.Fatalf("Args = %q; want four arguments", args)
	}
	if args[0] != "-readonly" {
		t.Errorf("first arg = %q; want -readonly", args[0])
	}
	if args[2] != ".mode json" {
		t.Errorf("third arg = %q; want .mode json", args[2])
	}
	if args[3] != "select 1" {
		t.Errorf("fourth arg = %q; want the SQL", args[3])
	}
	if !strings.Contains(args[1], "immutable=1") {
		t.Errorf("database argument %q has no immutable=1: a read-only WAL open can still create a sidecar", args[1])
	}
	if !strings.HasPrefix(args[1], "file:") {
		t.Errorf("database argument %q is not a file URI", args[1])
	}
	if !strings.Contains(args[1], "ops%20store") {
		t.Errorf("database argument %q does not escape the space in the path", args[1])
	}
	for _, forbidden := range []string{"-cmd", ".open", "attach", "insert", "update", "delete"} {
		if strings.Contains(strings.ToLower(strings.Join(args, " ")), forbidden) {
			t.Errorf("argv %q contains %q; the read-only read takes no write path", args, forbidden)
		}
	}
	if Program != "sqlite3" {
		t.Errorf("Program = %q; want the allowlisted sqlite3", Program)
	}
}

func TestMachinesSQLNamesEveryColumn(t *testing.T) {
	sql := MachinesSQL()
	if strings.Contains(sql, "*") {
		t.Fatalf("MachinesSQL = %q; a select * lets a schema change through", sql)
	}
	if !strings.HasPrefix(sql, "select c.name") {
		t.Errorf("MachinesSQL = %q; want an explicit select list", sql)
	}
	for _, col := range Columns() {
		if !strings.Contains(sql, col) {
			t.Errorf("MachinesSQL does not name column %q", col)
		}
	}
	if !strings.Contains(sql, "from card c") {
		t.Errorf("MachinesSQL = %q; want the card table", sql)
	}
	if !strings.Contains(sql, "order by c.name") {
		t.Errorf("MachinesSQL = %q; want a stable order", sql)
	}
}

func TestCheckSchema(t *testing.T) {
	if err := CheckSchema(SchemaVersion); err != nil {
		t.Fatalf("CheckSchema(%d) = %v; want nil", SchemaVersion, err)
	}
	for _, version := range []int{0, 2, 4, 99} {
		err := CheckSchema(version)
		var own Err
		if !errors.As(err, &own) || own.Code != CodeSchemaUnsupported {
			t.Errorf("CheckSchema(%d) = %v; want %s", version, err, CodeSchemaUnsupported)
		}
		if err != nil && strings.Contains(err.Error(), "ops") && strings.Contains(err.Error(), "db") {
			t.Errorf("CheckSchema(%d) error %q names a source path it was never given", version, err)
		}
	}
}

func TestParseSchema(t *testing.T) {
	version, err := ParseSchema([]byte(`[{"user_version":3}]`))
	if err != nil || version != SchemaVersion {
		t.Fatalf("ParseSchema = (%d, %v); want (%d, nil)", version, err, SchemaVersion)
	}
	for _, data := range []string{"", "[]", `[{"user_version":3},{"user_version":3}]`, `not json`, `[{"version":3}]`} {
		if _, err := ParseSchema([]byte(data)); err == nil {
			t.Errorf("ParseSchema(%q) = nil error; want a refusal", data)
		} else {
			var own Err
			if !errors.As(err, &own) || own.Code != CodeSourceUnreadable {
				t.Errorf("ParseSchema(%q) code = %v; want %s", data, err, CodeSourceUnreadable)
			}
		}
	}
}

func TestParseMachines(t *testing.T) {
	data := []byte("[" + machineRow(nil) + "," + machineRow(map[string]string{
		"name": `"Web 2"`, "purpose": `null`, "state": `null`, "address": `null`,
		"size_slug": `null`, "cpu_count": `null`, "ram_mb": `null`,
		"provider_id": `""`, "rate_source": `"api"`,
	}) + "]")
	machines, err := ParseMachines(data)
	if err != nil {
		t.Fatalf("ParseMachines: %v", err)
	}
	if len(machines) != 2 {
		t.Fatalf("ParseMachines returned %d machines; want 2", len(machines))
	}
	if machines[0].Name != "GMS Storage 1" || machines[0].SSHPort != 22 || machines[0].CPUCount != 2 {
		t.Errorf("first machine = %+v; want the fixture values", machines[0])
	}
	if machines[1].Purpose != "" || machines[1].State != "" || machines[1].Address != "" {
		t.Errorf("NULL columns did not decode to zero values: %+v", machines[1])
	}
	if machines[1].RateSource != "api" {
		t.Errorf("rate_source = %q; want api", machines[1].RateSource)
	}

	if got, err := ParseMachines(nil); err != nil || len(got) != 0 {
		t.Errorf("ParseMachines(empty) = (%v, %v); want zero machines and no error", got, err)
	}

	broken := machineRow(nil)
	broken = strings.Replace(broken, `"purpose":"storage fit test",`, "", 1)
	if _, err := ParseMachines([]byte("[" + broken + "]")); err == nil {
		t.Error("ParseMachines accepted a row missing a column; want a refusal")
	} else {
		var own Err
		if !errors.As(err, &own) || own.Code != CodeSourceUnreadable {
			t.Errorf("missing-column code = %v; want %s", err, CodeSourceUnreadable)
		}
		if strings.Contains(err.Error(), "storage fit test") {
			t.Errorf("parse error %q echoed a source value", err)
		}
	}
	if _, err := ParseMachines([]byte(`{"name":"x"}`)); err == nil {
		t.Error("ParseMachines accepted a JSON object; want the .mode json array")
	}
}

func TestCardForMapsDeclaredAndObserved(t *testing.T) {
	machines, err := ParseMachines([]byte("[" + machineRow(nil) + "]"))
	if err != nil {
		t.Fatal(err)
	}
	how := "james import-ops /src/ops.db (select ...)"
	plan, err := CardFor(machines[0], how)
	if err != nil {
		t.Fatalf("CardFor: %v", err)
	}
	if plan.ID != "gms-storage-1" || plan.Name != "GMS Storage 1" || plan.Adapter != "aws" {
		t.Errorf("identity = (%q, %q, %q); want the machine's own slugified name and aws", plan.ID, plan.Name, plan.Adapter)
	}
	card := plan.Card
	if card.ID != plan.ID || card.Name != plan.Name || card.Adapter != "aws" {
		t.Errorf("card identity = (%q, %q, %q); want it to match the plan", card.ID, card.Name, card.Adapter)
	}
	if card.Declared.Purpose != "storage fit test" || !card.Declared.Keep {
		t.Errorf("declared = %+v; want the source's purpose and keep", card.Declared)
	}
	if card.Declared.KeyPointer != "keys/tokyo.pem" || card.Declared.LoginUser != "ubuntu" || card.Declared.Port != 22 {
		t.Errorf("pointer fields = %+v; want the source's stored pointer, user and port", card.Declared)
	}
	// JMS-65: the bare relative pointer the import keeps must be one the
	// verbs actually pass as -i, resolved under the store root. A shape the
	// import stores but the argv rule cannot resolve would be data the card
	// holds and ssh never uses.
	const home = "/home/owner"
	if got, want := model.KeyPointerArgv(card.Declared.KeyPointer, home), "/home/owner/.james/keys/tokyo.pem"; got != want {
		t.Errorf("imported pointer resolves to %q; want the store-root path %q", got, want)
	}
	if card.Declared.RateSource != ManualRateSource {
		t.Errorf("rate_source = %q; want %q when the source records none", card.Declared.RateSource, ManualRateSource)
	}
	// R43/F16: the source's disk is a fact the import used to decode and drop.
	// It lands in the declared field, and no volume type is invented for it.
	if card.Declared.StorageGB != 38 {
		t.Errorf("storage_gb = %d; want the source's 38 GB kept, not dropped", card.Declared.StorageGB)
	}
	if card.Declared.VolumeType != "" {
		t.Errorf("volume_type = %q; the source has no such column, so none may be invented", card.Declared.VolumeType)
	}
	observed := card.Observed
	if observed.State != "active" {
		t.Errorf("state = %q; want active (the source's running maps onto A6 active)", observed.State)
	}
	if observed.Address != "203.0.113.54" || observed.Size != "t4g.large" {
		t.Errorf("observed = %+v; want the source address and size", observed)
	}
	if observed.Specs != "2 vCPU / 7802 MiB" {
		t.Errorf("specs = %q; want the source's CPU and memory restated, unrounded", observed.Specs)
	}
	if observed.ProviderID != "i-0123456789abcdef0" {
		t.Errorf("provider_id = %q; want the latest incarnation id", observed.ProviderID)
	}
	if len(card.ChangeLog) != 5 {
		t.Fatalf("change log = %+v; want one entry per observed field", card.ChangeLog)
	}
	for _, change := range card.ChangeLog {
		if change.Verb != "observe" || change.How != how {
			t.Errorf("change %+v; want verb observe and the import invocation as how", change)
		}
		if strings.TrimSpace(change.Field) == "" {
			t.Error("a change entry names no field")
		}
	}
	if plan.DroppedCredentials != 0 || plan.DroppedPointers != 0 {
		t.Errorf("dropped = %d/%d; want none", plan.DroppedCredentials, plan.DroppedPointers)
	}
}

func TestCardForDropsCredentialShapedValues(t *testing.T) {
	secrets := map[string]string{
		"purpose":     `"aws AKIAIOSFODNN7EXAMPLE"`,
		"notes":       `"-----BEGIN RSA PRIVATE KEY-----"`,
		"key_pointer": `"ghp_0123456789abcdefghijABCDEFGHIJ"`,
		"login_user":  `"password=hunter2"`,
		"route":       `"token=abcdef"`,
		"address":     `"sk-live-abcdefghijklmnop"`,
	}
	machines, err := ParseMachines([]byte("[" + machineRow(secrets) + "]"))
	if err != nil {
		t.Fatal(err)
	}
	plan, err := CardFor(machines[0], "james import-ops /src/ops.db (select ...)")
	if err != nil {
		t.Fatalf("CardFor: %v", err)
	}
	card := plan.Card
	if card.Declared.Purpose != "" || card.Declared.Notes != "" || card.Declared.KeyPointer != "" {
		t.Errorf("declared = %+v; a credential-shaped value must be dropped, never copied", card.Declared)
	}
	if card.Declared.LoginUser != "" || card.Declared.Route != "" {
		t.Errorf("declared pointer fields = %+v; a credential-shaped value must be dropped", card.Declared)
	}
	if card.Observed.Address != "" {
		t.Errorf("observed address = %q; a credential-shaped value must be dropped", card.Observed.Address)
	}
	if plan.DroppedCredentials != 6 {
		t.Errorf("DroppedCredentials = %d; want 6 (one per dropped value)", plan.DroppedCredentials)
	}
	for _, change := range card.ChangeLog {
		if change.Field == "address" {
			t.Error("a dropped address still has a change-log entry")
		}
	}
}

// TestCardForKeepsHomeRelativePointer proves the owner's real row shape
// survives the import: the live store's `~/.ssh/…` pointer is a storable R23
// pointer (JMS-64), so it is copied verbatim — not expanded, not dropped — and
// nothing is counted as dropped.
func TestCardForKeepsHomeRelativePointer(t *testing.T) {
	const pointer = "~/.ssh/kevin-tailscale-tokyo.pem"
	machines, err := ParseMachines([]byte("[" + machineRow(map[string]string{
		"key_pointer": `"` + pointer + `"`,
	}) + "]"))
	if err != nil {
		t.Fatal(err)
	}
	plan, err := CardFor(machines[0], "james import-ops /src/ops.db (select ...)")
	if err != nil {
		t.Fatalf("CardFor: %v", err)
	}
	if plan.Card.Declared.KeyPointer != pointer {
		t.Errorf("key_pointer = %q; want the source's home-relative pointer kept verbatim", plan.Card.Declared.KeyPointer)
	}
	if plan.DroppedCredentials != 0 || plan.DroppedPointers != 0 {
		t.Errorf("dropped = %d credentials / %d pointers; want 0/0", plan.DroppedCredentials, plan.DroppedPointers)
	}
}

// TestCardForDropsNonConformingPointerWithoutCountingItAsCredential proves the
// shape rule still bites: an absolute pointer would pin one machine's layout
// into a card, so it is dropped and counted as a pointer, not a credential.
func TestCardForDropsNonConformingPointerWithoutCountingItAsCredential(t *testing.T) {
	machines, err := ParseMachines([]byte("[" + machineRow(map[string]string{
		"key_pointer": `"/home/ubuntu/.ssh/kevin-tokyo.pem"`,
	}) + "]"))
	if err != nil {
		t.Fatal(err)
	}
	plan, err := CardFor(machines[0], "james import-ops /src/ops.db (select ...)")
	if err != nil {
		t.Fatalf("CardFor: %v", err)
	}
	if plan.Card.Declared.KeyPointer != "" {
		t.Errorf("key_pointer = %q; an absolute pointer is not a storable R23 pointer", plan.Card.Declared.KeyPointer)
	}
	if plan.DroppedCredentials != 0 || plan.DroppedPointers != 1 {
		t.Errorf("dropped = %d credentials / %d pointers; want 0/1", plan.DroppedCredentials, plan.DroppedPointers)
	}
}

func TestCardForRefusals(t *testing.T) {
	cases := []struct {
		name      string
		overrides map[string]string
		code      string
	}{
		{"missing name", map[string]string{"name": `null`}, CodeMachineWithoutName},
		{"blank name", map[string]string{"name": `"   "`}, CodeMachineWithoutName},
		{"unslugifiable name", map[string]string{"name": `"###"`}, CodeMachineNameRefused},
		{"credential name", map[string]string{"name": `"AKIAIOSFODNN7EXAMPLE"`}, CodeMachineNameRefused},
		{"unknown type", map[string]string{"type": `"instance"`}, CodeUnsupportedType},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			machines, err := ParseMachines([]byte("[" + machineRow(tc.overrides) + "]"))
			if err != nil {
				t.Fatal(err)
			}
			_, err = CardFor(machines[0], "james import-ops /src/ops.db (select ...)")
			var own Err
			if !errors.As(err, &own) || own.Code != tc.code {
				t.Fatalf("CardFor = %v; want code %s", err, tc.code)
			}
			if own.Message == "" || own.Fix == "" {
				t.Errorf("refusal %+v has no message or fix", own)
			}
		})
	}
}

func TestPlanStoreRefusesDuplicateSlugs(t *testing.T) {
	machines, err := ParseMachines([]byte("[" + machineRow(nil) + "," + machineRow(map[string]string{
		"name": `"GMS  STORAGE 1"`,
	}) + "]"))
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = PlanStore(machines, "james import-ops /src/ops.db (select ...)")
	var own Err
	if !errors.As(err, &own) || own.Code != CodeDuplicateCardName {
		t.Fatalf("PlanStore = %v; want %s", err, CodeDuplicateCardName)
	}

	one, err := ParseMachines([]byte("[" + machineRow(nil) + "]"))
	if err != nil {
		t.Fatal(err)
	}
	plans, counts, err := PlanStore(one, "how")
	if err != nil || len(plans) != 1 || counts.Cards != 1 {
		t.Fatalf("PlanStore = (%d plans, %+v, %v); want one plan", len(plans), counts, err)
	}
}

func TestStateFor(t *testing.T) {
	cases := map[string]string{
		"running":    "active",
		"active":     "active",
		"stopped":    "stopped",
		"terminated": "destroyed",
		"destroyed":  "destroyed",
		"draft":      "draft",
		"paused":     "",
		"":           "",
	}
	for in, want := range cases {
		if got := StateFor(in); got != want {
			t.Errorf("StateFor(%q) = %q; want %q", in, got, want)
		}
	}
}

func TestCredentialShaped(t *testing.T) {
	yes := []string{
		"AKIAIOSFODNN7EXAMPLE", "ghp_0123456789abcdefghij", "sk-live-abcdefghijklmnop",
		"-----BEGIN OPENSSH PRIVATE KEY-----", "authorization: bearer abc",
		"password=hunter2", "AWS_SECRET_ACCESS_KEY=abcd", "api_key=abcd",
		"aB3dE5fG7hJ9kL1mN3pQ5rS7", // long mixed-case digit token
	}
	no := []string{"", "storage fit test", "us-east-1", "kevin-tokyo.pem", "2 vCPU / 7802 MiB", "ubuntu"}
	for _, value := range yes {
		if !CredentialShaped(value) {
			t.Errorf("CredentialShaped(%q) = false; want true", value)
		}
	}
	for _, value := range no {
		if CredentialShaped(value) {
			t.Errorf("CredentialShaped(%q) = true; want false", value)
		}
	}
}
