// File account.go: the one account resolver for every AWS-backed verb (JMS-68).
//
// The rule is the same for every verb, so it lives here once: an explicit
// --account wins, otherwise the store config's account for the adapter's name,
// otherwise model.DefaultAdapterAccount ("default", the profile every
// pre-JMS-68 build used). A verb reads the config once per run and passes the
// resolved name to adapter.NewAdapter; no verb keeps a second resolver.
//
// The value is always a profile/context name, never a credential value: the
// config is read for its `adapters[].account` field only, and a value that is
// not shaped like a profile name is refused by the adapter before any argv
// exists (and by `james validate` on the config file itself).

package cmd

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/algoboy-kevin/go-james/internal/model"
	"github.com/algoboy-kevin/go-james/internal/yamlio"
)

// configFileName is the store config the resolver reads for a default account.
const configFileName = "config.yaml"

// resolveAccount returns the account a verb passes to its adapter. explicit is
// the --account flag as typed; adapterName is the provider whose config entry
// is consulted. root is the store root: an empty root reads no config, so a
// test that injects a store cannot fall back to the real ~/.james.
func resolveAccount(root, explicit, adapterName string) (string, error) {
	if account := strings.TrimSpace(explicit); account != "" {
		return account, nil
	}
	cfg, err := readStoreConfig(root)
	if err != nil {
		return "", err
	}
	return cfg.AdapterAccount(adapterName), nil
}

// readStoreConfig decodes <root>/config.yaml. A missing file is an empty
// config (so the default account applies); a file that does not decode is a
// refusal rather than a silent fallback, because falling back would bill the
// default profile when the owner configured another one.
func readStoreConfig(root string) (model.Config, error) {
	var cfg model.Config
	root = strings.TrimSpace(root)
	if root == "" {
		return cfg, nil
	}
	data, err := os.ReadFile(filepath.Join(root, configFileName))
	if errors.Is(err, fs.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return cfg, fmt.Errorf("read %s: %w", configFileName, err)
	}
	if findings := yamlio.DecodeYAML(configFileName, data, &cfg); len(findings) != 0 {
		return model.Config{}, &refusalError{
			Code:    "config_unreadable",
			Message: "the store config cannot be decoded, so no default account can be resolved",
			Fix:     "run 'james validate <store>/config.yaml', fix the findings, or pass --account <profile>",
		}
	}
	return cfg, nil
}
