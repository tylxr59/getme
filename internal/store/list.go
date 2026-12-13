package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	MaxOperations = 100
	MaxNameBytes  = 160
	maxItemIDs    = 10000
)

// Error is a client-facing failure with an HTTP status and a stable code.
type Error struct {
	Status  int
	Code    string
	Message string
}

func (e *Error) Error() string { return e.Message }

func invalid(message string) *Error { return &Error{422, "validation", message} }

var (
	ErrConflict = &Error{409, "conflict", "The list changed. Refresh before saving again."}
	ErrNotFound = &Error{404, "not_found", "Item not found"}
)

type Item struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Checked  bool   `json:"checked"`
	Position int64  `json:"position"`
	AddedBy  string `json:"added_by,omitempty"`
}

type Snapshot struct {
	Revision int64  `json:"revision"`
	Items    []Item `json:"items"`
}

// Operation is one change in a batch. ID makes it idempotent: retrying the
// same ID with the same content returns the original result.
type Operation struct {
	ID      string   `json:"id,omitempty"`
	Type    string   `json:"type"`
	Name    *string  `json:"name,omitempty"`
	ItemID  *int64   `json:"item_id,omitempty"`
	Checked *Bool    `json:"checked,omitempty"`
	ItemIDs *[]int64 `json:"item_ids,omitempty"`
}

// Bool accepts JSON true/false as well as 0/1, which Pebble clients send.
type Bool bool

func (b *Bool) UnmarshalJSON(data []byte) error {
	switch string(data) {
	case "true", "1":
		*b = true
	case "false", "0":
		*b = false
	default:
		return invalid("checked must be true or false")
	}
	return nil
}

type Result struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	ItemID int64  `json:"item_id,omitempty"`
}

type Applied struct {
	Snapshot
	Results []Result `json:"results"`
}

var operationID = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,100}$`)

// ValidOperationID reports whether id can name an operation.
func ValidOperationID(id string) bool { return operationID.MatchString(id) }

// DecodeOperations parses raw JSON operations, keeping a canonical
// fingerprint of each so key order does not change a retry's identity.
func DecodeOperations(raw []json.RawMessage) ([]Operation, []string, error) {
	if len(raw) == 0 || len(raw) > MaxOperations {
		return nil, nil, invalid(fmt.Sprintf("Provide between 1 and %d operations", MaxOperations))
	}
	ops := make([]Operation, len(raw))
	prints := make([]string, len(raw))
	for i, r := range raw {
		var canonical map[string]any
		if err := json.Unmarshal(r, &canonical); err != nil {
			return nil, nil, invalid("Each operation must be a JSON object")
		}
		if err := json.Unmarshal(r, &ops[i]); err != nil {
			var apiErr *Error
			if errors.As(err, &apiErr) {
				return nil, nil, apiErr
			}
			return nil, nil, invalid("Operation " + fmt.Sprint(i+1) + " has a field of the wrong type")
		}
		sorted, _ := json.Marshal(canonical) // map keys marshal in sorted order
		sum := sha256.Sum256(sorted)
		prints[i] = hex.EncodeToString(sum[:])
	}
	return ops, prints, nil
}

// Fingerprint returns the canonical fingerprint of a server-built operation.
func Fingerprint(op Operation) string {
	raw, _ := json.Marshal(op)
	_, prints, _ := DecodeOperations([]json.RawMessage{raw})
	return prints[0]
}

func randomID(prefix string) string {
	b := make([]byte, 16)
	rand.Read(b)
	return prefix + hex.EncodeToString(b)
}

func (s *Store) revision(ctx context.Context, q querier) (int64, error) {
	var rev int64
	err := q.QueryRowContext(ctx, "SELECT revision FROM list_state WHERE id = 1").Scan(&rev)
	return rev, err
}

type querier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func (s *Store) snapshotItems(ctx context.Context, q querier, rev int64) (Snapshot, error) {
	rows, err := q.QueryContext(ctx, "SELECT id, name, checked, position, COALESCE(added_by, '') FROM items ORDER BY checked, position, id")
	if err != nil {
		return Snapshot{}, err
	}
	defer rows.Close()
	items := make([]Item, 0, 16)
	for rows.Next() {
		var it Item
		if err := rows.Scan(&it.ID, &it.Name, &it.Checked, &it.Position, &it.AddedBy); err != nil {
			return Snapshot{}, err
		}
		items = append(items, it)
	}
	return Snapshot{Revision: rev, Items: items}, rows.Err()
}

func (s *Store) snapshot(ctx context.Context, q querier) (Snapshot, error) {
	rev, err := s.revision(ctx, q)
	if err != nil {
		return Snapshot{}, err
	}
	return s.snapshotItems(ctx, q, rev)
}

// Read returns the list and its revision.
func (s *Store) Read(ctx context.Context) (Snapshot, error) {
	snap, _, err := s.ReadIfChanged(ctx, -1)
	return snap, err
}

// ReadIfChanged returns the list when its revision differs from knownRevision.
// When unchanged, changed is false and Snapshot carries only the current Revision.
func (s *Store) ReadIfChanged(ctx context.Context, knownRevision int64) (Snapshot, bool, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Snapshot{}, false, err
	}
	defer tx.Rollback()
	rev, err := s.revision(ctx, tx)
	if err != nil {
		return Snapshot{}, false, err
	}
	if knownRevision >= 0 && rev == knownRevision {
		return Snapshot{Revision: rev}, false, nil
	}
	snap, err := s.snapshotItems(ctx, tx, rev)
	if err != nil {
		return Snapshot{}, false, err
	}
	return snap, true, nil
}

// Apply commits a batch atomically. When baseRevision is non-nil, new
// operations are rejected with ErrConflict if the list has moved on; retries
// of already-applied operations still succeed with their original results.
// Operations without an ID get a random one and are not deduplicated.
// actor labels new items with who added them ("" on an open list).
func (s *Store) Apply(ctx context.Context, ops []Operation, fingerprints []string, baseRevision *int64, actor string) (Applied, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Applied{}, err
	}
	defer tx.Rollback()

	type pending struct {
		op          Operation
		fingerprint string
	}
	results := make([]Result, len(ops))
	var fresh []int
	pend := make([]pending, len(ops))
	seen := map[string]bool{}
	for i, op := range ops {
		if op.ID == "" {
			op.ID = randomID("server:")
		} else if !operationID.MatchString(op.ID) {
			return Applied{}, invalid("Operation ids must be 1-100 letters, digits, or . _ : -")
		}
		if seen[op.ID] {
			return Applied{}, invalid("Duplicate operation id in batch")
		}
		seen[op.ID] = true
		pend[i] = pending{op, fingerprints[i]}

		var savedPrint, savedResult string
		err := tx.QueryRowContext(ctx, "SELECT fingerprint, result FROM operations WHERE id = ?", op.ID).Scan(&savedPrint, &savedResult)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			fresh = append(fresh, i)
		case err != nil:
			return Applied{}, err
		case savedPrint != fingerprints[i]:
			return Applied{}, &Error{409, "operation_mismatch", "Operation id reused with different content"}
		default:
			if err := json.Unmarshal([]byte(savedResult), &results[i]); err != nil {
				return Applied{}, err
			}
		}
	}

	if len(fresh) > 0 && baseRevision != nil {
		current, err := s.revision(ctx, tx)
		if err != nil {
			return Applied{}, err
		}
		if current != *baseRevision {
			return Applied{}, ErrConflict
		}
	}
	now := s.now().Unix()
	for _, i := range fresh {
		op := pend[i].op
		itemID, err := s.mutate(ctx, tx, op, actor)
		if err != nil {
			return Applied{}, err
		}
		results[i] = Result{ID: op.ID, Status: "applied", ItemID: itemID}
		encoded, _ := json.Marshal(results[i])
		if _, err := tx.ExecContext(ctx, "INSERT INTO operations(id, fingerprint, result, created_at) VALUES (?, ?, ?, ?)",
			op.ID, pend[i].fingerprint, string(encoded), now); err != nil {
			return Applied{}, err
		}
	}
	var snap Snapshot
	if len(fresh) > 0 {
		var rev int64
		if err := tx.QueryRowContext(ctx, "UPDATE list_state SET revision = revision + 1 WHERE id = 1 RETURNING revision").Scan(&rev); err != nil {
			return Applied{}, err
		}
		snap, err = s.snapshotItems(ctx, tx, rev)
	} else {
		snap, err = s.snapshot(ctx, tx)
	}
	if err != nil {
		return Applied{}, err
	}
	if err := tx.Commit(); err != nil {
		return Applied{}, err
	}
	return Applied{Snapshot: snap, Results: results}, nil
}

// PlainText checks display labels shared by HTML, JSON and watch C strings.
// Punctuation and markup are ordinary text, escaped at the point of display.
func PlainText(s string) bool {
	return utf8.ValidString(s) && strings.IndexFunc(s, unicode.IsControl) < 0
}

func ValidName(name *string) (string, error) {
	if name == nil || strings.TrimSpace(*name) == "" {
		return "", invalid("Item name is required")
	}
	n := strings.TrimSpace(*name)
	if len(n) > MaxNameBytes {
		return "", invalid(fmt.Sprintf("Item name must fit in %d bytes", MaxNameBytes))
	}
	if !PlainText(n) {
		return "", invalid("Item names must be UTF-8 text without control characters")
	}
	return n, nil
}

func validID(id *int64) (int64, error) {
	if id == nil || *id < 1 {
		return 0, invalid("A valid item_id is required")
	}
	return *id, nil
}

func validIDs(ids *[]int64) ([]int64, error) {
	if ids == nil || len(*ids) > maxItemIDs {
		return nil, invalid("item_ids is required")
	}
	out := make([]int64, 0, len(*ids))
	seen := map[int64]bool{}
	for _, id := range *ids {
		if id < 1 {
			return nil, invalid("item_ids must be positive integers")
		}
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out, nil
}

func (s *Store) mutate(ctx context.Context, tx *sql.Tx, op Operation, actor string) (int64, error) {
	switch op.Type {
	case "add":
		name, err := ValidName(op.Name)
		if err != nil {
			return 0, err
		}
		res, err := tx.ExecContext(ctx, "INSERT INTO items(name, position, added_by) VALUES (?, (SELECT COALESCE(MAX(position), 0) + 1 FROM items), NULLIF(?, ''))", name, actor)
		if err != nil {
			return 0, err
		}
		return res.LastInsertId()
	case "edit":
		name, err := ValidName(op.Name)
		if err != nil {
			return 0, err
		}
		id, err := validID(op.ItemID)
		if err != nil {
			return 0, err
		}
		res, err := tx.ExecContext(ctx, "UPDATE items SET name = ? WHERE id = ?", name, id)
		if err != nil {
			return 0, err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return 0, ErrNotFound
		}
		return 0, nil
	case "set_checked":
		if op.Checked == nil {
			return 0, invalid("checked is required")
		}
		id, err := validID(op.ItemID)
		if err != nil {
			return 0, err
		}
		res, err := tx.ExecContext(ctx, "UPDATE items SET checked = ? WHERE id = ?", bool(*op.Checked), id)
		if err != nil {
			return 0, err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return 0, ErrNotFound
		}
		return 0, nil
	case "delete":
		id, err := validID(op.ItemID)
		if err != nil {
			return 0, err
		}
		res, err := tx.ExecContext(ctx, "DELETE FROM items WHERE id = ?", id)
		if err != nil {
			return 0, err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return 0, ErrNotFound
		}
		return 0, nil
	case "delete_items":
		ids, err := validIDs(op.ItemIDs)
		if err != nil {
			return 0, err
		}
		const chunk = 500
		for start := 0; start < len(ids); start += chunk {
			part := ids[start:min(start+chunk, len(ids))]
			args := make([]any, len(part))
			for i, id := range part {
				args[i] = id
			}
			placeholders := strings.Repeat("?,", len(part))
			q := "DELETE FROM items WHERE id IN (" + placeholders[:len(placeholders)-1] + ")"
			if _, err := tx.ExecContext(ctx, q, args...); err != nil {
				return 0, err
			}
		}
		return 0, nil
	case "reorder":
		ids, err := validIDs(op.ItemIDs)
		if err != nil {
			return 0, err
		}
		for i, id := range ids {
			if _, err := tx.ExecContext(ctx, "UPDATE items SET position = ? WHERE id = ?", i+1, id); err != nil {
				return 0, err
			}
		}
		return 0, nil
	default:
		return 0, invalid("Unknown operation type " + fmt.Sprintf("%q", op.Type))
	}
}

// ItemIDs returns the IDs of all items, or only checked ones.
func (s *Store) ItemIDs(ctx context.Context, checkedOnly bool) ([]int64, error) {
	q := "SELECT id FROM items"
	if checkedOnly {
		q += " WHERE checked = 1"
	}
	rows, err := s.db.QueryContext(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
