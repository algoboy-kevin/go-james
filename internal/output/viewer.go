package output

import (
	"fmt"
	"reflect"
	"strings"
)

// GoldenPathTemplate is the golden path of one verb's --json envelope, relative
// to the module root: the file that pins the rendered bytes. A verb may not
// point a viewer anywhere else, and a missing golden is a contract defect.
const GoldenPathTemplate = "testdata/json/%s.json"

// GoldenPath returns the golden path for verb.
func GoldenPath(verb string) string {
	return fmt.Sprintf(GoldenPathTemplate, verb)
}

// ViewerVerb is one verb on the viewer register: its name, the ordered keys of
// its --json envelope and the golden path that pins the envelope.
type ViewerVerb struct {
	Name         string   `json:"verb"`
	EnvelopeKeys []string `json:"envelope_keys"`
	GoldenPath   string   `json:"golden_path"`
}

// Register is the machine-readable register of the frozen --json surface for a
// viewer to render. It is a pointer, not a second source of truth: every field
// is derived from Registry() and SchemaVersion at call time, and the package
// holds no package-level state.
type Register struct {
	Version      int          `json:"version"`
	EnvelopeKeys []string     `json:"envelope_keys"`
	Verbs        []ViewerVerb `json:"verbs"`
}

// ViewerRegister returns a fresh Register describing every verb on the frozen
// surface: the version, the shared header keys in printed order, and one entry
// per registry verb carrying the header keys followed by that verb's payload
// keys in printed order.
//
// The verb set and payload order come from Registry() and nothing else, so a
// verb added to the registry appears here without this package learning about
// it. Version is SchemaVersion, the value the envelope header prints, and is
// required to agree with Registry().Version.
func ViewerRegister() Register {
	contract := Registry()
	register := Register{
		Version:      SchemaVersion,
		EnvelopeKeys: envelopeKeys(),
		Verbs:        make([]ViewerVerb, 0, len(contract.Verbs)),
	}
	for _, verb := range contract.Verbs {
		keys := make([]string, 0, len(register.EnvelopeKeys)+len(verb.Fields))
		keys = append(keys, register.EnvelopeKeys...)
		keys = append(keys, verb.Fields...)
		register.Verbs = append(register.Verbs, ViewerVerb{
			Name:         verb.Name,
			EnvelopeKeys: keys,
			GoldenPath:   GoldenPath(verb.Name),
		})
	}
	return register
}

// envelopeKeys returns the shared header keys in printed order. They are read
// from the Header struct's json tags, so the register cannot disagree with the
// shape BuildEnvelope writes, and no key is listed twice.
func envelopeKeys() []string {
	typ := reflect.TypeOf(Header{})
	keys := make([]string, 0, typ.NumField())
	for i := 0; i < typ.NumField(); i++ {
		tag := typ.Field(i).Tag.Get("json")
		if tag == "" || tag == "-" {
			continue
		}
		name, _, _ := strings.Cut(tag, ",")
		keys = append(keys, name)
	}
	return keys
}
