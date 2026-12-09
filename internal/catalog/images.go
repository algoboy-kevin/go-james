// File images.go: the offline machine-image table (R56 / S19 §2).
//
// `james new` prints one provider command, and the command's --image-id must be
// resolved for the card's region AND arch. The instance catalog
// (internal/catalog/specs.json) carries a shape and a price but no machine
// image, and this build has no DescribeImages read: internal/awscli builds only
// the instance, region and lifecycle argv. So the only source that exists is an
// offline table the operator maintains, read from <store>/images.json:
//
//	{"schema_version":"1.0","images":{"aws/us-east-1/arm64":"ami-..."}}
//
// The table ships empty. Nothing here invents an image id: an absent entry is
// "no image known for that region and arch", which the verb refuses to print a
// command for, naming the input it could not resolve.
//
// The table is a separate file on purpose. The catalog document is decoded
// strictly against schema 1.0, so an `images` member inside catalog.json would
// make an older binary refuse the operator's whole catalog; a separate file
// leaves that contract exactly as it shipped.
package catalog

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"sort"
	"strings"
)

// ImagesSchemaVersion is the exact image-table schema version this build
// understands. There is no coercion: an unknown version is refused.
const ImagesSchemaVersion = "1.0"

// ImageEntry is one recorded image: the id, and where it came from. The source
// is not decoration - an image id the operator typed and one a provider read
// returned are different claims, and the release's rule is that a rendered
// value states its origin (R50 carried to images by R57).
type ImageEntry struct {
	ID     string `json:"id"`
	Source string `json:"source,omitempty"`
	Date   string `json:"date,omitempty"`
}

// UnmarshalJSON accepts both spellings of one image entry: the bare string form
// the table shipped with (`"aws/us-east-1/arm64": "ami-..."`), and the object
// form that carries the source (R57.3). Decoding is deliberately tolerant so a
// table an operator wrote before the source was recorded keeps working; the
// write path always emits the object form.
func (e *ImageEntry) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if strings.HasPrefix(trimmed, `"`) {
		var id string
		if err := json.Unmarshal(data, &id); err != nil {
			return err
		}
		*e = ImageEntry{ID: id}
		return nil
	}
	type plain ImageEntry
	var decoded plain
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	*e = ImageEntry(decoded)
	return nil
}

// ImageTable is one decoded offline image table: provider/region/arch keys to
// the image that arch needs there.
type ImageTable struct {
	SchemaVersion string                `json:"schema_version"`
	Images        map[string]ImageEntry `json:"images"`
}

// ImageKey is the one spelling of an image-table key: <provider>/<region>/<arch>.
// The provider is part of the key because an image id is provider-specific: an
// AMI is never a DigitalOcean image slug.
func ImageKey(provider, region, arch string) string {
	return strings.TrimSpace(provider) + "/" + strings.TrimSpace(region) + "/" + strings.TrimSpace(arch)
}

// LoadImages reads one offline image table. A missing file is an empty table —
// "no image is known", never a guessed one — so a store that never declared an
// image still drafts cards; it just prints no command. A malformed file is a
// refusal, because a table the operator wrote and james cannot read must not be
// silently ignored.
func LoadImages(path string) (*ImageTable, error) {
	if strings.TrimSpace(path) == "" {
		return &ImageTable{SchemaVersion: ImagesSchemaVersion, Images: map[string]ImageEntry{}}, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return &ImageTable{SchemaVersion: ImagesSchemaVersion, Images: map[string]ImageEntry{}}, nil
		}
		return nil, fmt.Errorf("catalog: read image table %q: %w", path, err)
	}
	return ParseImages(data, path)
}

// ParseImages is the pure core of LoadImages. It decodes strictly (no unknown
// keys, no duplicate keys, no trailing content), then validates every key and
// value.
func ParseImages(data []byte, label string) (*ImageTable, error) {
	if len(strings.TrimSpace(string(data))) == 0 {
		return nil, fmt.Errorf("catalog: image table %s: empty document", label)
	}
	var table ImageTable
	if err := decodeStrict(data, &table); err != nil {
		return nil, fmt.Errorf("catalog: image table %s: %w", label, err)
	}
	if err := table.Validate(); err != nil {
		return nil, fmt.Errorf("catalog: image table %s: %w", label, err)
	}
	return &table, nil
}

// Validate checks every rule on a decoded table. A key must name a provider, a
// region and an arch; a value must be a non-empty image id. The error names the
// key, never a credential.
func (t *ImageTable) Validate() error {
	if t == nil {
		return fmt.Errorf("nil image table")
	}
	if t.SchemaVersion != ImagesSchemaVersion {
		return fmt.Errorf("field %q: version %q is not supported; exact match %q required",
			"schema_version", t.SchemaVersion, ImagesSchemaVersion)
	}
	for _, key := range t.sortedKeys() {
		parts := strings.Split(key, "/")
		if len(parts) != 3 {
			return fmt.Errorf("image key %q: use <provider>/<region>/<arch>", key)
		}
		for _, part := range parts {
			if strings.TrimSpace(part) == "" || strings.TrimSpace(part) != part {
				return fmt.Errorf("image key %q: every part must be non-empty and trimmed", key)
			}
		}
		entry := t.Images[key]
		if strings.TrimSpace(entry.ID) == "" || strings.TrimSpace(entry.ID) != entry.ID {
			return fmt.Errorf("image key %q: field %q must be a non-empty image id", key, "id")
		}
		if entry.Source != strings.TrimSpace(entry.Source) || entry.Date != strings.TrimSpace(entry.Date) {
			return fmt.Errorf("image key %q: source and date must be trimmed", key)
		}
	}
	return nil
}

// Resolve returns the image id the table holds for one provider, region and
// arch. An empty value or an unknown key is a miss: the caller refuses and names
// the input rather than inventing an id.
func (t *ImageTable) Resolve(provider, region, arch string) (string, bool) {
	if t == nil || len(t.Images) == 0 {
		return "", false
	}
	entry, ok := t.Images[ImageKey(provider, region, arch)]
	if !ok {
		return "", false
	}
	value := strings.TrimSpace(entry.ID)
	if value == "" {
		return "", false
	}
	return value, true
}

// Keys returns every key in sorted order, for a refusal message.
func (t *ImageTable) Keys() []string {
	if t == nil {
		return nil
	}
	return t.sortedKeys()
}

func (t *ImageTable) sortedKeys() []string {
	out := make([]string, 0, len(t.Images))
	for key := range t.Images {
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}

// Set records one image, replacing any entry for the same key. It validates the
// key parts and the id and touches nothing on disk: the caller decides when to
// write, so a refused command leaves the table byte-identical.
func (t *ImageTable) Set(provider, region, arch, id, source, date string) error {
	if t == nil {
		return fmt.Errorf("nil image table")
	}
	for _, part := range []struct{ name, value string }{
		{"provider", provider}, {"region", region}, {"arch", arch},
	} {
		if strings.TrimSpace(part.value) == "" || strings.TrimSpace(part.value) != part.value {
			return fmt.Errorf("%s must be non-empty and trimmed", part.name)
		}
	}
	if strings.TrimSpace(id) == "" || strings.TrimSpace(id) != id {
		return fmt.Errorf("image id must be non-empty and trimmed")
	}
	if t.Images == nil {
		t.Images = make(map[string]ImageEntry)
	}
	t.Images[ImageKey(provider, region, arch)] = ImageEntry{
		ID: id, Source: strings.TrimSpace(source), Date: strings.TrimSpace(date),
	}
	return t.Validate()
}

// Entry returns the recorded entry for one provider, region and arch.
func (t *ImageTable) Entry(provider, region, arch string) (ImageEntry, bool) {
	if t == nil {
		return ImageEntry{}, false
	}
	entry, ok := t.Images[ImageKey(provider, region, arch)]
	if !ok || strings.TrimSpace(entry.ID) == "" {
		return ImageEntry{}, false
	}
	return entry, true
}

// SaveImages writes the table canonically: sorted keys (encoding/json sorts map
// keys), two-space indent, one trailing newline, through a temp file and a
// rename so a crash cannot leave a half-written table. It is the only writer of
// this file; nothing here invents an entry.
func SaveImages(path string, table *ImageTable) error {
	if table == nil {
		return fmt.Errorf("nil image table")
	}
	if table.SchemaVersion == "" {
		table.SchemaVersion = ImagesSchemaVersion
	}
	if err := table.Validate(); err != nil {
		return err
	}
	data, err := json.MarshalIndent(table, "", "  ")
	if err != nil {
		return fmt.Errorf("catalog: encode image table: %w", err)
	}
	data = append(data, '\n')
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return fmt.Errorf("catalog: write image table %q: %w", path, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("catalog: replace image table %q: %w", path, err)
	}
	return nil
}
