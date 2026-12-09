// Volume pricing for the offline catalog (S11 / R44).
//
// A volume type is versioned and dated exactly like an instance spec: one
// entry per type, one price per region, and `source` + `date` on every price.
// The lookup follows the instance rule — the region's own price first, then
// the "*" wildcard — and a type or region with no price is ABSENT, never a
// zero or a default. The caller must leave per_day UNKNOWN instead of billing
// a number the data never supplied.
package catalog

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// VolumePrice is one region's per-GB-month price for a volume type. Source and
// Date are the price's provenance, exactly as they are for an instance Price.
type VolumePrice struct {
	PerGBMonth float64 `json:"per_gb_month"`
	Source     string  `json:"source"`
	Date       string  `json:"date"`
}

// VolumeEntry is one priced volume type. ID is the stable key the card's
// volume_type names (gp3, io2, ...) and Prices is keyed by region, with "*" as
// the fallback, so the section merges per type and per region like Specs.
type VolumeEntry struct {
	ID     string                 `json:"id"`
	Date   string                 `json:"date"`
	Prices map[string]VolumePrice `json:"prices"`
}

// Price resolves a region to its own price, then to the wildcard price.
func (e VolumeEntry) Price(region string) (VolumePrice, bool) {
	if p, ok := e.Prices[region]; ok {
		return p, true
	}
	if p, ok := e.Prices[wildcardRegion]; ok {
		return p, true
	}
	return VolumePrice{}, false
}

// VolumePrice resolves a volume type's regional price through the wildcard
// fallback. An unknown type or an unpriced region reports false: the price is
// missing, not zero.
func (c *Catalog) VolumePrice(volumeType, region string) (VolumePrice, bool) {
	entry, ok := c.VolumeType(volumeType)
	if !ok {
		return VolumePrice{}, false
	}
	return entry.Price(region)
}

// VolumeType returns a copy of one volume entry by its stable key.
func (c *Catalog) VolumeType(volumeType string) (VolumeEntry, bool) {
	if c == nil {
		return VolumeEntry{}, false
	}
	entry, ok := c.VolumeTypes[strings.TrimSpace(volumeType)]
	if !ok {
		return VolumeEntry{}, false
	}
	return cloneVolumeEntry(entry), true
}

// KnownVolumeTypes returns every priced type in sorted order, for refusal
// messages and for `catalog show`.
func (c *Catalog) KnownVolumeTypes() []string {
	if c == nil {
		return nil
	}
	return sortedVolumeIDs(c.VolumeTypes)
}

// SetVolumePrice sets one volume type's per-GB-month price for a region. A type
// the catalog does not carry yet is created, because adding a rate for a type
// outside the seed is the documented write path (S11 §5.2). It refuses an empty
// type or region, a non-positive price and a malformed date, and leaves the
// catalog untouched when it refuses. It writes no file.
func (c *Catalog) SetVolumePrice(volumeType, region string, perGBMonth float64, date string) error {
	if c == nil {
		return fmt.Errorf("catalog: nil catalog")
	}
	volumeType = strings.TrimSpace(volumeType)
	region = strings.TrimSpace(region)
	if volumeType == "" {
		return &Error{
			Code:    "invalid_volume_type",
			Message: "a volume type is required",
			Fix:     "name the provider's volume type, for example gp3",
		}
	}
	if region == "" {
		return &Error{
			Code:    "invalid_region",
			Message: fmt.Sprintf("volume type %q: a region is required", volumeType),
			Fix:     "pass --region with the region the price applies to",
		}
	}
	if !finitePositive(perGBMonth) {
		return &Error{
			Code:    "invalid_price",
			Message: fmt.Sprintf("volume type %q region %q: price %v must be a finite positive number", volumeType, region, perGBMonth),
			Fix:     "pass a positive --per-gb-month value",
		}
	}
	if err := validateDate(date); err != nil {
		return &Error{
			Code:    "invalid_date",
			Message: fmt.Sprintf("volume type %q: %v", volumeType, err),
			Fix:     "pass the price date as YYYY-MM-DD",
		}
	}
	if c.VolumeTypes == nil {
		c.VolumeTypes = map[string]VolumeEntry{}
	}
	entry, ok := c.VolumeTypes[volumeType]
	if !ok {
		entry = VolumeEntry{ID: volumeType, Date: date}
	}
	if entry.ID == "" {
		entry.ID = volumeType
	}
	if entry.Date == "" {
		entry.Date = date
	}
	if entry.Prices == nil {
		entry.Prices = map[string]VolumePrice{}
	}
	entry.Prices[region] = VolumePrice{PerGBMonth: perGBMonth, Source: "set-price", Date: date}
	c.VolumeTypes[volumeType] = entry
	return c.Validate()
}

// parseVolumeTypes strictly decodes the document's volume section. An absent or
// empty section is no volume price at all, which is valid: the section is
// additive, so a seed or overlay written before it existed still loads.
func parseVolumeTypes(raw map[string]json.RawMessage, label string) (map[string]VolumeEntry, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	out := make(map[string]VolumeEntry, len(raw))
	for _, id := range rawKeys(raw) {
		if id == "" || strings.TrimSpace(id) != id {
			return nil, fmt.Errorf("catalog: %s volume type %q field %q: id must be a non-empty trimmed string", label, id, "id")
		}
		var fields map[string]json.RawMessage
		if err := decodeStrict(raw[id], &fields); err != nil {
			return nil, fmt.Errorf("catalog: %s volume type %q: %w", label, id, err)
		}
		if err := requireKeys(fields, "id", "date", "prices"); err != nil {
			return nil, fmt.Errorf("catalog: %s volume type %q: %w", label, id, err)
		}
		var entry VolumeEntry
		if err := decodeStrict(raw[id], &entry); err != nil {
			return nil, fmt.Errorf("catalog: %s volume type %q: %w", label, id, err)
		}
		if entry.ID != id {
			return nil, fmt.Errorf("catalog: %s volume type %q field %q: %q does not match its key", label, id, "id", entry.ID)
		}
		var rawPrices map[string]json.RawMessage
		if err := decodeStrict(fields["prices"], &rawPrices); err != nil {
			return nil, fmt.Errorf("catalog: %s volume type %q field %q: %w", label, id, "prices", err)
		}
		if len(rawPrices) == 0 {
			return nil, fmt.Errorf("catalog: %s volume type %q field %q: at least one regional price is required", label, id, "prices")
		}
		entry.Prices = make(map[string]VolumePrice, len(rawPrices))
		for _, region := range rawKeys(rawPrices) {
			var priceFields map[string]json.RawMessage
			if err := decodeStrict(rawPrices[region], &priceFields); err != nil {
				return nil, fmt.Errorf("catalog: %s volume type %q field %q: %w", label, id, "prices."+region, err)
			}
			if err := requireKeys(priceFields, "per_gb_month", "source", "date"); err != nil {
				return nil, fmt.Errorf("catalog: %s volume type %q field %q: %w", label, id, "prices."+region, err)
			}
			var price VolumePrice
			if err := decodeStrict(rawPrices[region], &price); err != nil {
				return nil, fmt.Errorf("catalog: %s volume type %q field %q: %w", label, id, "prices."+region, err)
			}
			entry.Prices[region] = price
		}
		out[id] = entry
	}
	return out, nil
}

// validateVolumeTypes applies the same rules to the volume section that Validate
// applies to specs: a stable id that matches its key, a real date, and a
// positive, sourced, dated price in every region.
func (c *Catalog) validateVolumeTypes() error {
	for _, id := range sortedVolumeIDs(c.VolumeTypes) {
		entry := c.VolumeTypes[id]
		if id == "" || strings.TrimSpace(id) != id {
			return fmt.Errorf("catalog: volume type %q field %q: id must be a non-empty trimmed string", id, "id")
		}
		if entry.ID != id {
			return fmt.Errorf("catalog: volume type %q field %q: %q does not match its key", id, "id", entry.ID)
		}
		if err := validateDate(entry.Date); err != nil {
			return fmt.Errorf("catalog: volume type %q field %q: %v", id, "date", err)
		}
		for _, region := range sortedVolumeRegions(entry.Prices) {
			price := entry.Prices[region]
			if region == "" || strings.TrimSpace(region) != region {
				return fmt.Errorf("catalog: volume type %q field %q: region key must be non-empty and trimmed", id, "prices.region")
			}
			if !finitePositive(price.PerGBMonth) {
				return fmt.Errorf("catalog: volume type %q field %q: must be a finite positive number, got %v", id, "prices."+region+".per_gb_month", price.PerGBMonth)
			}
			if strings.TrimSpace(price.Source) == "" {
				return fmt.Errorf("catalog: volume type %q field %q: source is required", id, "prices."+region+".source")
			}
			if err := validateDate(price.Date); err != nil {
				return fmt.Errorf("catalog: volume type %q field %q: %v", id, "prices."+region+".date", err)
			}
		}
	}
	return nil
}

// mergeVolumeTypes applies an overlay type by type and price region by price
// region. Only present overlay values win; absent ones keep the seed's value,
// which is the same deep merge the instance section uses.
func mergeVolumeTypes(base, overlay map[string]VolumeEntry) map[string]VolumeEntry {
	if base == nil && overlay == nil {
		return nil
	}
	out := make(map[string]VolumeEntry, len(base)+len(overlay))
	for id, entry := range base {
		out[id] = cloneVolumeEntry(entry)
	}
	for id, over := range overlay {
		current, ok := out[id]
		if !ok {
			out[id] = cloneVolumeEntry(over)
			continue
		}
		if over.ID != "" {
			current.ID = over.ID
		}
		if over.Date != "" {
			current.Date = over.Date
		}
		if len(over.Prices) != 0 {
			if current.Prices == nil {
				current.Prices = map[string]VolumePrice{}
			}
			for region, price := range over.Prices {
				current.Prices[region] = price
			}
		}
		out[id] = current
	}
	return out
}

func cloneVolumeEntry(entry VolumeEntry) VolumeEntry {
	out := entry
	if entry.Prices != nil {
		out.Prices = make(map[string]VolumePrice, len(entry.Prices))
		for region, price := range entry.Prices {
			out.Prices[region] = price
		}
	}
	return out
}

func sortedVolumeIDs(m map[string]VolumeEntry) []string {
	out := make([]string, 0, len(m))
	for id := range m {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

func sortedVolumeRegions(m map[string]VolumePrice) []string {
	out := make([]string, 0, len(m))
	for region := range m {
		out = append(out, region)
	}
	sort.Strings(out)
	return out
}
