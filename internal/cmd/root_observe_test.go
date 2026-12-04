package cmd_test

import (
	"bytes"
	"crypto/md5"
	"encoding/hex"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/algoboy-kevin/go-james/internal/cmd"
	"github.com/algoboy-kevin/go-james/internal/model"
	"github.com/algoboy-kevin/go-james/internal/output"
	"github.com/algoboy-kevin/go-james/internal/yamlio"
)

// frontDoorHow is a plain --how value the evidence gate accepts. It is spelled
// out here, not imported from another test file, so the command text in the
// assertion is the command the test supplied.
const frontDoorHow = "aws ec2 describe-instances --instance-ids i-0abc"

// frontDoor runs one argv through the real root command, exactly as the binary
// does, and returns the A7 exit code plus both captured streams.
func frontDoor(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := cmd.Execute(args, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

// seedCard runs init and new through the front door against a throwaway HOME
// and returns the path of the one card the CLI created.
func seedCard(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)

	if code, stdout, stderr := frontDoor(t, "init", "--yes"); code != cmd.ExitOK {
		t.Fatalf("init exit = %d, want %d; stdout=%q stderr=%q", code, cmd.ExitOK, stdout, stderr)
	}
	if code, stdout, stderr := frontDoor(t, "new", "--adapter", "aws", "probe one"); code != cmd.ExitOK {
		t.Fatalf("new exit = %d, want %d; stdout=%q stderr=%q", code, cmd.ExitOK, stdout, stderr)
	}
	path := filepath.Join(home, ".james", "machines", "aws-probe-one-1.yaml")
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("new did not write %s: %v", path, err)
	}
	return path
}

// readSeededCard decodes one card file and returns the model, the
// byte-for-byte Markdown body and the raw file bytes.
func readSeededCard(t *testing.T, path string) (model.Card, []byte, []byte) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read card %s: %v", path, err)
	}
	var card model.Card
	body, findings := yamlio.Decode(path, raw, &card)
	if len(findings) != 0 {
		t.Fatalf("decode card %s: %+v", path, findings)
	}
	return card, body, raw
}

func md5Hex(data []byte) string {
	sum := md5.Sum(data)
	return hex.EncodeToString(sum[:])
}

// TestObserveFrontDoorPersistsThroughRoot is the release-blocker regression
// test: the observe verb registered on the root command must persist the
// observation. A nil-sink registration prints the success line and exits 0
// while the card stays byte-identical, which is exactly the JMS-32 bug.
func TestObserveFrontDoorPersistsThroughRoot(t *testing.T) {
	path := seedCard(t)
	beforeCard, beforeBody, beforeRaw := readSeededCard(t, path)
	beforeMD5 := md5Hex(beforeRaw)

	code, stdout, stderr := frontDoor(t, "observe", "aws-probe-one-1", "state=running", "--how", frontDoorHow)
	if code != cmd.ExitOK {
		t.Fatalf("observe exit = %d, want %d; stdout=%q stderr=%q", code, cmd.ExitOK, stdout, stderr)
	}
	if !strings.Contains(stdout, "observe: aws-probe-one-1 state=running") {
		t.Errorf("observe stdout = %q, want the success line", stdout)
	}

	afterCard, afterBody, afterRaw := readSeededCard(t, path)
	afterMD5 := md5Hex(afterRaw)
	if afterMD5 == beforeMD5 {
		t.Fatalf("observe left the card byte-identical (md5 %s): the write never reached the store", beforeMD5)
	}
	if afterCard.Observed.State != "running" {
		t.Errorf("observed.state = %q, want running", afterCard.Observed.State)
	}
	if len(afterCard.ChangeLog) != len(beforeCard.ChangeLog)+1 {
		t.Fatalf("change log has %d entries, want %d", len(afterCard.ChangeLog), len(beforeCard.ChangeLog)+1)
	}
	last := afterCard.ChangeLog[len(afterCard.ChangeLog)-1]
	if last.Field != "state" || last.Verb != "observe" || last.How != frontDoorHow {
		t.Errorf("change entry = %+v, want field=state verb=observe how=%q", last, frontDoorHow)
	}
	if !bytes.Equal(beforeBody, afterBody) {
		t.Errorf("Markdown body changed: before=%q after=%q", beforeBody, afterBody)
	}
	if !reflect.DeepEqual(afterCard.Declared, beforeCard.Declared) {
		t.Error("a declared field changed during an observation")
	}
}

// TestObserveFrontDoorRefusalsLeaveCardIdentical proves a refused observation
// is gated before the write boundary: the file keeps its exact bytes and its
// change log grows by nothing.
func TestObserveFrontDoorRefusalsLeaveCardIdentical(t *testing.T) {
	cases := []struct {
		name string
		args []string
		code string
	}{
		{
			name: "declared field",
			args: []string{"observe", "aws-probe-one-1", "purpose=web", "--how", frontDoorHow},
			code: "field_owner_violation",
		},
		{
			name: "free-text how",
			args: []string{"observe", "aws-probe-one-1", "state=paused", "--how", "I think it is paused"},
			code: "evidence_free_text",
		},
		{
			name: "missing how",
			args: []string{"observe", "aws-probe-one-1", "state=paused"},
			code: "evidence_missing",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := seedCard(t)
			_, _, beforeRaw := readSeededCard(t, path)

			code, stdout, stderr := frontDoor(t, tc.args...)
			if code != cmd.ExitFindings {
				t.Fatalf("exit = %d, want %d; stdout=%q stderr=%q", code, cmd.ExitFindings, stdout, stderr)
			}
			if !strings.Contains(stdout, tc.code) {
				t.Errorf("refusal output %q lacks code %q", stdout, tc.code)
			}

			afterCard, _, afterRaw := readSeededCard(t, path)
			if md5Hex(afterRaw) != md5Hex(beforeRaw) {
				t.Fatalf("refused observation changed the card (md5 %s -> %s)",
					md5Hex(beforeRaw), md5Hex(afterRaw))
			}
			if len(afterCard.ChangeLog) != 0 {
				t.Errorf("refused observation appended %d change entries, want 0", len(afterCard.ChangeLog))
			}
		})
	}
}

// TestObserveFrontDoorJSONEnvelope pins the success envelope: exactly one
// schema-1 envelope, ok true, and the observe payload key set and order.
func TestObserveFrontDoorJSONEnvelope(t *testing.T) {
	path := seedCard(t)
	_, _, beforeRaw := readSeededCard(t, path)

	code, stdout, stderr := frontDoor(t, "observe", "aws-probe-one-1", "address=box.example.com", "--how", frontDoorHow, "--json")
	if code != cmd.ExitOK {
		t.Fatalf("observe --json exit = %d, want %d; stdout=%q stderr=%q", code, cmd.ExitOK, stdout, stderr)
	}

	header, members, err := output.DecodeEnvelope([]byte(stdout))
	if err != nil {
		t.Fatalf("decode observe envelope: %v (stdout=%q)", err, stdout)
	}
	if header.Command != "observe" {
		t.Errorf("envelope command = %q, want observe", header.Command)
	}
	if !header.OK {
		t.Error("envelope ok = false, want true")
	}
	wantKeys := []string{"schema", "command", "ok", "card", "field", "how"}
	if len(members) != len(wantKeys) {
		t.Fatalf("envelope has %d keys, want exactly %v (stdout=%q)", len(members), wantKeys, stdout)
	}
	for _, key := range wantKeys {
		if _, ok := members[key]; !ok {
			t.Errorf("envelope is missing key %q (stdout=%q)", key, stdout)
		}
	}

	fields, err := output.Fields([]byte(stdout))
	if err != nil {
		t.Fatalf("read observe payload fields: %v", err)
	}
	gotOrder := make([]string, 0, len(fields))
	for _, f := range fields {
		gotOrder = append(gotOrder, f.Name)
	}
	if strings.Join(gotOrder, ",") != "card,field,how" {
		t.Errorf("payload fields = %v, want [card field how]", gotOrder)
	}

	afterCard, _, afterRaw := readSeededCard(t, path)
	if md5Hex(afterRaw) == md5Hex(beforeRaw) {
		t.Fatal("observe --json left the card byte-identical")
	}
	if afterCard.Observed.Address != "box.example.com" {
		t.Errorf("observed.address = %q, want box.example.com", afterCard.Observed.Address)
	}
}
