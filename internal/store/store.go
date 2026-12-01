// Package store declares the read-only view of the local james store
// (ARCHITECTURE A1). It performs no file, network or clock I/O: a command
// package supplies the concrete implementation. Paths are store-relative
// names; path safety and symlink refusal belong to that implementation (A12).
package store

// Store is the read-only store contract. List and Read are the only
// operations; there is no write, delete or create method on purpose.
type Store interface {
	// List returns store-relative card names in a stable order.
	List() ([]string, error)

	// Read returns the raw bytes of one name returned by List. It does not
	// decode or validate them; internal/yamlio owns that pure step.
	Read(name string) ([]byte, error)
}
