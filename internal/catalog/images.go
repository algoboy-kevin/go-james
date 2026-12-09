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

// ImageTable is one decoded offline image table: provider/region/arch keys to
// the image id that arch needs there.
type ImageTable struct {
	SchemaVersion string            `json:"schema_version"`
	Images        map[string]string `json:"images"`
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
		return &ImageTable{SchemaVersion: ImagesSchemaVersion, Images: map[string]string{}}, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return &ImageTable{SchemaVersion: ImagesSchemaVersion, Images: map[string]string{}}, nil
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
		value := t.Images[key]
		if strings.TrimSpace(value) == "" || strings.TrimSpace(value) != value {
			return fmt.Errorf("image key %q: field %q must be a non-empty image id", key, "value")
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
	value := strings.TrimSpace(t.Images[ImageKey(provider, region, arch)])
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
