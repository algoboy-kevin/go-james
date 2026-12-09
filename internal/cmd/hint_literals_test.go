// R60.1/R60.2 at the sources: every `james …` invocation written into a string
// literal under internal/ is extracted and resolved against the same cobra
// tree the binary dispatches from.
//
// A hint reaches the operator as a literal in an error's Fix line or a printed
// row far more often than through newHint: this sweep is what keeps those
// literals honest after JMS-115 converted the write roots it owned. It walks
// the compiled (non-test) sources, because those are the strings the binary can
// print; a test file's fixtures are not a surface.
//
// The allowlist below is the complete set of literals that mention `james` but
// are deliberately not invocations. It is keyed by file and exact candidate
// text, so adding an entry is a reviewable one-line diff and it cannot mask a
// second, different literal that happens to share the wording.
package cmd

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// sourceInvocation matches one `james …` invocation inside a decoded string
// literal. It stops where operator prose resumes: a closing single quote (the
// spelling every Fix line uses), a newline, or the closing parenthesis of a
// parenthesised aside.
var sourceInvocation = regexp.MustCompile(`(?:^|[^A-Za-z0-9_./-])(james [^'\n)\r]+)`)

// printfVerb matches any fmt verb, so a format string is resolved with its
// substitutions standing in as inert tokens. A verb in a flag-value slot is
// fine; one in the verb slot still fails, which is the point.
var printfVerb = regexp.MustCompile(`%[-+# 0-9.]*[a-zA-Z]`)

// proseSeparators end an invocation that is quoted inline in a sentence
// ("… with 'james list --json, then show …'"). They are only cut when a space
// follows, so a flag value may still contain a colon or comma.
var proseSeparators = []string{", ", "; ", ": "}

// trimInvocation cuts the prose that follows an inline invocation and the
// punctuation that closes it.
func trimInvocation(raw string) string {
	for _, sep := range proseSeparators {
		if i := strings.Index(raw, sep); i >= 0 {
			raw = raw[:i]
		}
	}
	return strings.TrimRight(printfVerb.ReplaceAllString(raw, "x"), " \t,;:.")
}

// sourceHint is one invocation found in a string literal.
type sourceHint struct {
	where string // internal/<dir>/<file>.go:<line>
	text  string // the invocation, printf verbs replaced by x
	key   string // internal/<dir>/<file>.go|text, the allowlist key
}

// hintLiteralAllowlist lists the literals that contain the word `james` but do
// not name an invocation. Each entry says why in one line; empty reasons fail
// the test. Keep this list small: a hint belongs in it only when it is prose or
// a usage template, never to silence a wrong verb or flag.
var hintLiteralAllowlist = map[string]string{
	// Prose in a message or a package doc: the sentence is about what james
	// does, and no part of it is offered to the operator as a command.
	"internal/adapter/aws_lifecycle.go|james does not classify":                          "message prose: 'a provider failure james does not classify'",
	"internal/adapter/aws_provision.go|james knows the arch":                             "message prose about what james can infer for the card",
	"internal/adapter/stdout.go|james cannot verify the call took effect":                "message prose: the state is unknown, so james cannot verify it",
	"internal/catalog/catalog.go|james with the process seam wired":                      "message prose: 'rebuild james with the process seam wired'",
	"internal/cmd/catalog.go|james derives day = hour * 24 and month = hour * 720":       "message prose stating the derivation rule, not a command",
	"internal/cmd/new.go|james launches anything":                                        "package doc prose: 'nothing in james launches anything'",
	"internal/cmd/new.go|james with a write sink":                                        "message prose: 'rebuild james with a write sink'",
	"internal/cmd/new.go|james launched nothing":                                         "printed-line prose stating the provision block only prints a command",
	"internal/cmd/preflight.go|james could not probe the permissions this card requires": "message prose: the probe did not run; the fix line names the actionable step",
	"internal/cmd/root.go|james - a file-backed ledger for cloud machines":               "root command Short description, not an invocation",
	"internal/cmd/root.go|james x":                                                       "version banner ('james <version>'), printed by `james version`",
	"internal/cmd/start.go|james could not probe the permissions this plan requires":     "message prose: the probe did not run; the fix line names the actionable step",
	"internal/cmd/sync.go|james cannot read the region it lives in":                      "message prose explaining why the card cannot be adopted",
	"internal/cmd/sync.go|james will not pick which one is this card":                    "message prose explaining the ambiguity james refuses to guess",
	"internal/cmd/sync.go|james cannot tell which region to read it in":                  "message prose; the fix line beside it names `james adopt` and its flags",
	"internal/gates/preflight.go|james does not implement the x verb":                    "message prose naming the unsupported verb",
	"internal/gates/preflight.go|james implements":                                       "message prose: the fix line lists the implemented verbs after the colon",
	"internal/gates/state.go|james build that supports this store schema_version":        "message prose: 'a newer james build …', not an invocation",
	"internal/next/next.go|james build that supports that schema_version":                "message prose: 'a newer james build …', not an invocation",
	"internal/opsimport/map.go|james has no adapter for":                                 "message prose: 'james has no adapter for <provider>'",
	"internal/validate/validate.go|james with the shipped schema files":                  "message prose: 'rebuild james with the shipped schema files'",
	// A next-action sentence that points at a real verb but is not a rendered
	// command line: the observation fields are card-specific and --how carries
	// the operator's own command, so no single invocation can stand here.
	"internal/next/next.go|james observe --how": "next-action prose: the observation fields are card-specific; --how is the operator's own command",
	// Root help is guidance, not a verb: the resolver requires a verb path, and
	// `james --help` intentionally names none.
	"internal/cmd/exit.go|james --help": "root-level help guidance; no verb path exists to resolve",
}

// scanSourceHints walks every non-test .go file below root (internal/) and
// returns the invocations its string literals contain, sorted by position.
func scanSourceHints(t *testing.T, root string) []sourceHint {
	t.Helper()
	fset := token.NewFileSet()
	var out []sourceHint
	files := 0
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			switch info.Name() {
			case ".git", "testdata", "vendor":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		files++
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		f, err := parser.ParseFile(fset, path, src, parser.ParseComments)
		if err != nil {
			return err
		}
		rel := "internal/" + strings.TrimPrefix(filepath.ToSlash(path), "../")
		ast.Inspect(f, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			text, err := strconv.Unquote(lit.Value)
			if err != nil {
				// A malformed literal is the compiler's finding, not ours.
				return true
			}
			line := fset.Position(lit.Pos()).Line
			for _, match := range sourceInvocation.FindAllStringSubmatch(text, -1) {
				invocation := trimInvocation(match[1])
				if invocation == "" {
					continue
				}
				where := fmt.Sprintf("%s:%d", rel, line)
				out = append(out, sourceHint{where: where, text: invocation, key: rel + "|" + invocation})
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatalf("scan %s: %v", root, err)
	}
	if files == 0 {
		t.Fatalf("scan %s found no Go sources; the sweep would be vacuous", root)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].where != out[j].where {
			return out[i].where < out[j].where
		}
		return out[i].text < out[j].text
	})
	return out
}

// TestEverySourceHintLiteralResolves is R60.1/R60.2 at the sources: every
// `james …` string written into an internal/ source is walked and its verb
// path and each of its flags must resolve. Everything not on the allowlist
// must be a real invocation, and a wrong one fails here.
func TestEverySourceHintLiteralResolves(t *testing.T) {
	root := NewRootCmd(io.Discard, io.Discard)
	hints := scanSourceHints(t, "..")
	if len(hints) < minScannedHints {
		t.Fatalf("the scan found %d james invocations under internal/; fewer than %d means the walk lost its grip on the sources", len(hints), minScannedHints)
	}
	for _, hint := range hints {
		if reason, allowed := hintLiteralAllowlist[hint.key]; allowed {
			if strings.TrimSpace(reason) == "" {
				t.Errorf("allowlist entry %q has no reason; every exclusion must be reviewable", hint.key)
			}
			continue
		}
		if _, err := resolveHint(root, hint.text); err != nil {
			t.Errorf("a literal hint at %s does not resolve: %v", hint.where, err)
		}
	}
}

// minScannedHints is the floor that keeps the sweep from passing on an empty
// or mis-rooted walk. The tree carries well over two hundred at the time the
// sweep was introduced; the floor is deliberately loose so ordinary edits do
// not have to touch it.
const minScannedHints = 150

// TestSourceSweepRejectsADeadLiteral is the sweep's own control: resolveHint is
// the same call the walk makes, so a literal naming a verb or flag the build
// does not offer fails. Without this, a resolver that accepted everything would
// make TestEverySourceHintLiteralResolves pass on any source at all.
func TestSourceSweepRejectsADeadLiteral(t *testing.T) {
	root := NewRootCmd(io.Discard, io.Discard)
	for _, bad := range []string{
		"james catalog price-probe t4g.micro --region us-east-1",
		"james catalog set-price gp3 --hour 1 --region us-east-1",
	} {
		if _, err := resolveHint(root, bad); err == nil {
			t.Fatalf("the sweep accepted %q; a dead literal would pass unnoticed", bad)
		}
	}
}

// TestSourceSweepSeesLiterals is a coverage check on the extractor itself: the
// dead set-price hint that motivated JMS-125 must be found, and the extraction
// must stop at the closing quote rather than swallowing the surrounding prose.
func TestSourceSweepSeesLiterals(t *testing.T) {
	hints := scanSourceHints(t, "..")
	seen := map[string]bool{}
	for _, hint := range hints {
		seen[hint.where+"|"+hint.text] = true
	}
	// The literal is corrected by the same change that adds this test; what is
	// asserted here is that the scanner reads it as an invocation at all.
	var found bool
	for key := range seen {
		if strings.Contains(key, "internal/catalog/catalog.go:") &&
			strings.Contains(key, "james catalog set-price") {
			found = true
		}
	}
	if !found {
		t.Fatalf("the sweep did not see the catalog set-price literal it was written for; keys: %v", sortedKeys(seen))
	}
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
