package james

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// createNoClobber publishes data at path only when path does not exist. It
// writes a temp file in the target's own directory, fsyncs it, then publishes
// it atomically. The destination is reserved with link(2): unlike os.Rename,
// link fails with EEXIST instead of replacing an existing file, which is the
// portable no-clobber guarantee the Go standard library offers (there is no
// stdlib renameat2/RENAME_NOREPLACE). The temp link is removed immediately
// after, so the result is one file at path. A failed publish leaves no temp
// file behind and never touches a pre-existing file.
func createNoClobber(path string, data []byte) error {
	if _, err := os.Lstat(path); err == nil {
		return fmt.Errorf("create %s: %w", path, fs.ErrExist)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("inspect %s: %w", path, err)
	}

	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".james-init-*")
	if err != nil {
		return fmt.Errorf("create temp file in %s: %w", dir, err)
	}
	name := tmp.Name()
	published := false
	defer func() {
		if !published {
			os.Remove(name)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("write temp file for %s: %w", path, err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("fsync temp file for %s: %w", path, err)
	}
	if err := tmp.Chmod(0o644); err != nil {
		tmp.Close()
		return fmt.Errorf("chmod temp file for %s: %w", path, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp file for %s: %w", path, err)
	}

	if err := os.Link(name, path); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("create %s: %w", path, fs.ErrExist)
		}
		return fmt.Errorf("publish %s: %w", path, err)
	}
	published = true
	if err := os.Remove(name); err != nil {
		return fmt.Errorf("remove temp file %s after publishing %s: %w", name, path, err)
	}
	// Best-effort durability of the directory entry; some filesystems do not
	// support directory fsync, and the data file was already fsynced above.
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}
