package awscli

// These tests start no process: a provider error is a string the CLI printed.

import "testing"

// TestParseProviderErrorTable is the JMS-118 / R64.1 table: the provider's own
// code and message survive the classifier's stable code, whatever the CLI's
// wrapper spelling is. A row that stops parsing fails here rather than
// silently degrading to the stable code alone.
func TestParseProviderErrorTable(t *testing.T) {
	tests := []struct {
		name   string
		stderr string
		want   ProviderError
		wantOK bool
	}{
		{
			name: "not found, aws cli wrapper",
			stderr: "An error occurred (InvalidInstanceID.NotFound) when calling the DescribeInstances " +
				"operation: The instance ID 'i-0123abcd' does not exist",
			want: ProviderError{
				Code:    "InvalidInstanceID.NotFound",
				Message: "The instance ID 'i-0123abcd' does not exist",
			},
			wantOK: true,
		},
		{
			name:   "permission denial",
			stderr: "An error occurred (UnauthorizedOperation) when calling the StartInstances operation: You are not authorized to perform this operation.",
			want: ProviderError{
				Code:    "UnauthorizedOperation",
				Message: "You are not authorized to perform this operation.",
			},
			wantOK: true,
		},
		{
			name:   "throttling",
			stderr: "An error occurred (RequestLimitExceeded) when calling the DescribeInstances operation: Request limit exceeded.",
			want: ProviderError{
				Code:    "RequestLimitExceeded",
				Message: "Request limit exceeded.",
			},
			wantOK: true,
		},
		{
			name:   "malformed id",
			stderr: "An error occurred (InvalidInstanceID.Malformed) when calling the StartInstances operation: Invalid id: \"web-1\"",
			want: ProviderError{
				Code:    "InvalidInstanceID.Malformed",
				Message: `Invalid id: "web-1"`,
			},
			wantOK: true,
		},
		{
			name:   "botocore code-prefix spelling",
			stderr: "InvalidInstanceID.NotFound: The instance ID 'i-0123abcd' does not exist",
			want: ProviderError{
				Code:    "InvalidInstanceID.NotFound",
				Message: "The instance ID 'i-0123abcd' does not exist",
			},
			wantOK: true,
		},
		{
			name:   "code with no message",
			stderr: "An error occurred (IncorrectInstanceState) when calling the StopInstances operation",
			want:   ProviderError{Code: "IncorrectInstanceState"},
			wantOK: true,
		},
		{
			name:   "warning line before the error line",
			stderr: "Warning: deprecation\nAn error occurred (AccessDenied) when calling the DescribeInstances operation: not allowed",
			want: ProviderError{
				Code:    "AccessDenied",
				Message: "not allowed",
			},
			wantOK: true,
		},
		{
			name:   "ordinary provider text with a parenthetical",
			stderr: "Could not connect to the endpoint URL (us-east-1)",
			wantOK: false,
		},
		{
			name:   "empty stderr",
			stderr: "",
			wantOK: false,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := ParseProviderError(tc.stderr)
			if ok != tc.wantOK {
				t.Fatalf("ParseProviderError(%q) ok = %v, want %v (got %#v)", tc.stderr, ok, tc.wantOK, got)
			}
			if got != tc.want {
				t.Errorf("ParseProviderError(%q) = %#v, want %#v", tc.stderr, got, tc.want)
			}
		})
	}
}

// TestParseProviderErrorKeepsOneSentence proves a multi-line provider body
// collapses onto one line: a refusal is one sentence, and a newline inside it
// would split the text surface into a second diagnostic.
func TestParseProviderErrorKeepsOneSentence(t *testing.T) {
	got, ok := ParseProviderError("An error occurred (InvalidParameterValue) when calling the RunInstances operation: Value (\n  a\n  b) is invalid.")
	if !ok {
		t.Fatal("ParseProviderError reported no provider error")
	}
	if want := "Value ( a b) is invalid."; got.Message != want {
		t.Errorf("Message = %q, want %q", got.Message, want)
	}
}

// TestParseProviderErrorNeverInventsACode proves a bare parenthesised word is
// not a provider code: the parser refuses rather than promoting prose into the
// stable contract's neighbourhood.
func TestParseProviderErrorNeverInventsACode(t *testing.T) {
	for _, stderr := range []string{
		"(see below)",
		"An error occurred when calling the DescribeInstances operation: x",
		"error (  ) when calling the X operation: y",
	} {
		if got, ok := ParseProviderError(stderr); ok {
			t.Errorf("ParseProviderError(%q) = %#v, want no provider error", stderr, got)
		}
	}
}
