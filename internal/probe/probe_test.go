package probe_test

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/algoboy-kevin/go-james/internal/probe"
)

func TestProcessesArgvIsFixedAndShellFree(t *testing.T) {
	cmd, err := probe.Processes(probe.Target{User: "ubuntu", Address: "10.0.0.8", Port: 2222})
	if err != nil {
		t.Fatalf("Processes: %v", err)
	}
	want := []string{
		"-o", "BatchMode=yes", "-o", "ConnectTimeout=5", "-p", "2222",
		"ubuntu@10.0.0.8", "ps", "-eo", "comm=,args=",
	}
	if cmd.Program != probe.Program || probe.Program != "ssh" {
		t.Fatalf("program = %q, want the allowlisted ssh", cmd.Program)
	}
	if !reflect.DeepEqual(cmd.Args, want) {
		t.Fatalf("argv = %q, want %q", cmd.Args, want)
	}
}

func TestNewestFileArgvKeepsPathAsOneArgument(t *testing.T) {
	cmd, err := probe.NewestFile(probe.Target{User: "ubuntu", Address: "host"}, "/srv/app current")
	if err != nil {
		t.Fatalf("NewestFile: %v", err)
	}
	wantTail := []string{"stat", "-c", "%Y", "--", "/srv/app current"}
	if !reflect.DeepEqual(cmd.Args[len(cmd.Args)-len(wantTail):], wantTail) {
		t.Fatalf("argv tail = %q, want %q", cmd.Args, wantTail)
	}
	for _, arg := range cmd.Args {
		if strings.ContainsAny(arg, ";&|`$") {
			t.Errorf("argv element %q carries shell syntax", arg)
		}
	}
}

func TestInvalidTargetsAndPathsRefuse(t *testing.T) {
	for _, target := range []probe.Target{
		{Address: "host"},
		{User: "ubuntu"},
		{User: "ubuntu", Address: "host", Port: 70000},
	} {
		if _, err := probe.Processes(target); !errors.Is(err, probe.ErrInvalidTarget) {
			t.Errorf("Processes(%+v) error = %v, want ErrInvalidTarget", target, err)
		}
	}
	if _, err := probe.NewestFile(probe.Target{User: "u", Address: "h"}, ""); !errors.Is(err, probe.ErrInvalidPath) {
		t.Errorf("NewestFile(empty path) error = %v, want ErrInvalidPath", err)
	}
	if _, err := probe.NewestFile(probe.Target{User: "u", Address: "h"}, "/tmp/a\nb"); !errors.Is(err, probe.ErrInvalidPath) {
		t.Errorf("NewestFile(newline path) error = %v, want ErrInvalidPath", err)
	}
}

func TestParseProcessesAndMatch(t *testing.T) {
	lines := probe.ParseProcesses([]byte("  1 nginx -g daemon off\n2 /usr/sbin/sshd -D\n\n"))
	want := []string{"1 nginx -g daemon off", "2 /usr/sbin/sshd -D"}
	if !reflect.DeepEqual(lines, want) {
		t.Fatalf("lines = %q, want %q", lines, want)
	}
	for _, tc := range []struct {
		matcher string
		want    bool
	}{
		{"nginx", true},
		{"/usr/sbin/nginx", true},
		{"sshd", true},
		{"redis", false},
		{"", false},
	} {
		if got := probe.MatchesProcess(lines, tc.matcher); got != tc.want {
			t.Errorf("MatchesProcess(%q) = %v, want %v", tc.matcher, got, tc.want)
		}
	}
}

func TestParseMTimeAndNewest(t *testing.T) {
	if got, ok := probe.ParseMTime([]byte("1700000000\n")); !ok || got != 1700000000 {
		t.Fatalf("ParseMTime = %d,%v", got, ok)
	}
	for _, bad := range []string{"", "yesterday", "-1", "1.5"} {
		if _, ok := probe.ParseMTime([]byte(bad)); ok {
			t.Errorf("ParseMTime(%q) accepted bad output", bad)
		}
	}
	if got, ok := probe.NewestMTime([]byte("10"), []byte("30"), []byte("20")); !ok || got != 30 {
		t.Fatalf("NewestMTime = %d,%v, want 30,true", got, ok)
	}
	if _, ok := probe.NewestMTime([]byte("10"), []byte("bad")); ok {
		t.Error("NewestMTime accepted a broken probe among good ones")
	}
}
