// Package opsimport is the pure half of `james import-ops` (R24, F6, wave 15;
// ARCHITECTURE A12.1): it builds the read-only `sqlite3` argv, parses the JSON
// the frozen ops store returns, maps one machine row onto one card and scrubs
// credential-shaped values. It performs no file, process, network or clock
// I/O and holds no package-level mutable state; internal/cmd owns the runner
// call, the store and the write.
//
// The transport is ruled (JMS-57): `sqlite3` executed through internal/runner
// with `-readonly` and an immutable file URI, `.mode json`, and an explicit
// column list. No Go database driver exists and internal/release still proves
// the binary imports no database package.
package opsimport

import (
	"fmt"
	"strings"
)

const (
	// Program is the fixed allowlisted program this package builds argv for.
	// internal/cmd passes it to internal/runner, which owns the exec seam.
	Program = "sqlite3"

	// SchemaVersion is the PRAGMA user_version of the frozen `hermes-ops`
	// store this importer understands. A different version is refused with a
	// stable code before any write.
	SchemaVersion = 3

	// ManualRateSource is the schema's owner-sourced rate source, used when
	// the source store records none. Rates themselves are not imported.
	ManualRateSource = "manual"
)

// Columns is the explicit select list, in one place so the query and the
// parser cannot drift. The order is the order the SQL emits; the JSON keys
// are the column names.
func Columns() []string {
	return []string{
		"name", "type", "purpose", "notes", "keep", "key_pointer", "login_user",
		"ssh_port", "route", "state", "address", "size_slug", "cpu_count",
		"ram_mb", "storage_gb", "rate_source", "provider_id",
	}
}

// MachinesSQL is the one read of the machine rows. Every column is named: no
// `select *`, so a changed source schema cannot silently add a column. The
// incarnation join takes the highest-numbered (latest) incarnation per card
// and never fans a card out into duplicate rows.
func MachinesSQL() string {
	cols := make([]string, 0, len(Columns()))
	for _, col := range Columns() {
		switch col {
		case "provider_id":
			// Aliased below; it comes from the join, not from card.
			continue
		default:
			cols = append(cols, "c."+col)
		}
	}
	return "select " + strings.Join(cols, ", ") +
		", coalesce(i.provider_id, '') as provider_id" +
		" from card c" +
		" left join incarnation i on i.card = c.name" +
		" and i.n = (select max(x.n) from incarnation x where x.card = c.name)" +
		" order by c.name"
}

// SchemaSQL reads the frozen store's version. It reads one row and writes
// nothing.
func SchemaSQL() string { return "pragma user_version" }

// Args is the complete argv for one read-only invocation. `-readonly` plus
// `immutable=1` makes the open read-only at the SQLite level: no lock file,
// no -wal/-shm/-journal sidecar and no write path, even for a store whose
// journal mode is WAL. `.mode json` is the parseable output the caller reads.
func Args(dbPath, sql string) []string {
	return []string{"-readonly", URI(dbPath), ".mode json", sql}
}

// URI renders the immutable file URI for dbPath. An absolute path becomes
// file:/…; bytes that would confuse the URI parser ('%', '?', '#', space,
// control and non-ASCII) are percent-escaped here, by hand, because R19 bans
// every net import — including net/url — from a non-test package.
func URI(dbPath string) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	b.WriteString("file:")
	for i := 0; i < len(dbPath); i++ {
		c := dbPath[i]
		if c == '%' || c == '?' || c == '#' || c == ' ' || c < 0x20 || c >= 0x80 {
			b.WriteByte('%')
			b.WriteByte(hex[c>>4])
			b.WriteByte(hex[c&0x0f])
			continue
		}
		b.WriteByte(c)
	}
	b.WriteString("?immutable=1")
	return b.String()
}

// Err wraps a refusal this package can name. Code is stable and additive
// (ARCHITECTURE A9.2); Message never echoes a source value, because a source
// value may be a credential.
type Err struct {
	Code    string
	Message string
	Fix     string
}

func (e Err) Error() string { return e.Code + ": " + e.Message }

// Stable codes this package owns.
const (
	// CodeSchemaUnsupported refuses a store whose user_version is not the
	// frozen one (or is not a number at all).
	CodeSchemaUnsupported = "schema_unsupported"
	// CodeSourceUnreadable refuses an open or query failure, or output that
	// is not the JSON shape the frozen store emits.
	CodeSourceUnreadable = "source_unreadable"
	// CodeMachineWithoutName refuses a machine whose name is NULL or blank:
	// a card name is the machine's own name, never a provider id.
	CodeMachineWithoutName = "machine_without_name"
	// CodeMachineNameRefused refuses a machine name that looks like a
	// credential or has no filename-safe characters.
	CodeMachineNameRefused = "machine_name_refused"
	// CodeUnsupportedType refuses a card type with no james adapter.
	CodeUnsupportedType = "unsupported_card_type"
	// CodeDuplicateCardName refuses two machines that slugify to one card.
	CodeDuplicateCardName = "duplicate_card_name"
)

func refuse(code, message, fix string) Err { return Err{Code: code, Message: message, Fix: fix} }

// CheckSchema refuses anything but the frozen schema version. It is pure so a
// version change is proved without a store.
func CheckSchema(version int) error {
	if version != SchemaVersion {
		return refuse(CodeSchemaUnsupported,
			fmt.Sprintf("the source store schema version is not %d", SchemaVersion),
			fmt.Sprintf("import a frozen hermes-ops store at schema version %d; do not convert the source", SchemaVersion))
	}
	return nil
}
