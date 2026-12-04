package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

var ctx = context.Background()

func open(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "getme.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func ops(t *testing.T, raw ...string) ([]Operation, []string) {
	t.Helper()
	msgs := make([]json.RawMessage, len(raw))
	for i, r := range raw {
		msgs[i] = json.RawMessage(r)
	}
	o, p, err := DecodeOperations(msgs)
	if err != nil {
		t.Fatal(err)
	}
	return o, p
}

func rev(n int64) *int64 { return &n }

func wantCode(t *testing.T, err error, code string) {
	t.Helper()
	var e *Error
	if !errors.As(err, &e) || e.Code != code {
		t.Fatalf("want %s error, got %v", code, err)
	}
}

func TestOpensGetme2Database(t *testing.T) {
	path := filepath.Join(t.TempDir(), "getme.db")
	old, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	// The schema getme 2.2 leaves behind, including its legacy column.
	_, err = old.Exec(`CREATE TABLE items (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL, checked INTEGER NOT NULL DEFAULT 0, position INTEGER NOT NULL DEFAULT 0, request_id TEXT);
		CREATE UNIQUE INDEX idx_items_request_id ON items(request_id);
		CREATE TABLE list_state (id INTEGER PRIMARY KEY CHECK(id = 1), revision INTEGER NOT NULL);
		INSERT INTO list_state VALUES (1, 7);
		CREATE TABLE operations (id TEXT PRIMARY KEY, fingerprint TEXT NOT NULL, result TEXT NOT NULL);
		INSERT INTO operations VALUES ('old', 'x', '{}');
		INSERT INTO items(id, name, checked, position) VALUES (42, 'Existing', 1, 3)`)
	if err != nil {
		t.Fatal(err)
	}
	old.Close()

	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	snap, err := s.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if snap.Revision != 7 || len(snap.Items) != 1 || snap.Items[0] != (Item{ID: 42, Name: "Existing", Checked: true, Position: 3}) {
		t.Fatalf("v2 data not preserved: %+v", snap)
	}
	// New items still get IDs after the old ones.
	o, p := ops(t, `{"id":"a","type":"add","name":"New"}`)
	applied, err := s.Apply(ctx, o, p, rev(7), "")
	if err != nil || applied.Results[0].ItemID != 43 {
		t.Fatalf("add after migration: %+v %v", applied, err)
	}
	// Receipts from getme 2 are pruned.
	if err := s.Prune(ctx, time.Hour); err != nil {
		t.Fatal(err)
	}
	var n int
	s.db.QueryRow("SELECT COUNT(*) FROM operations WHERE id = 'old'").Scan(&n)
	if n != 0 {
		t.Fatal("old receipt kept")
	}
	// Reopening is a no-op.
	s.Close()
	if s, err = Open(path); err != nil {
		t.Fatal(err)
	}
}

func TestApply(t *testing.T) {
	s := open(t)
	add, addPrint := ops(t, `{"id":"add-1","type":"add","name":" Milk "}`)
	one, err := s.Apply(ctx, add, addPrint, rev(0), "")
	if err != nil || one.Revision != 1 || one.Items[0].Name != "Milk" {
		t.Fatalf("add: %+v %v", one, err)
	}
	id := one.Results[0].ItemID

	// A lost response is retried with the same envelope, even with key order changed.
	retry, retryPrint := ops(t, `{"name":" Milk ","type":"add","id":"add-1"}`)
	two, err := s.Apply(ctx, retry, retryPrint, rev(0), "")
	if err != nil || two.Revision != 1 || two.Results[0] != one.Results[0] {
		t.Fatalf("retry: %+v %v", two, err)
	}

	changed, changedPrint := ops(t, `{"id":"add-1","type":"add","name":"Eggs"}`)
	_, err = s.Apply(ctx, changed, changedPrint, rev(1), "")
	wantCode(t, err, "operation_mismatch")

	stale, stalePrint := ops(t, `{"id":"stale","type":"add","name":"Stale"}`)
	_, err = s.Apply(ctx, stale, stalePrint, rev(0), "")
	wantCode(t, err, "conflict")

	// Without a revision there is no conflict check.
	if _, err := s.Apply(ctx, stale, stalePrint, nil, ""); err != nil {
		t.Fatal(err)
	}

	// Batches are all or nothing, receipts included.
	batch, batchPrint := ops(t, `{"id":"b1","type":"add","name":"Rollback"}`, `{"id":"b2","type":"edit","item_id":999,"name":"No"}`)
	_, err = s.Apply(ctx, batch, batchPrint, rev(2), "")
	wantCode(t, err, "not_found")
	snap, _ := s.Read(ctx)
	if snap.Revision != 2 || len(snap.Items) != 2 {
		t.Fatalf("batch not rolled back: %+v", snap)
	}
	var receipts int
	s.db.QueryRow("SELECT COUNT(*) FROM operations WHERE id = 'b1'").Scan(&receipts)
	if receipts != 0 {
		t.Fatal("rolled-back receipt stored")
	}

	check, checkPrint := ops(t, `{"id":"c","type":"set_checked","item_id":`+itoa(id)+`,"checked":1}`)
	if _, err := s.Apply(ctx, check, checkPrint, rev(2), ""); err != nil {
		t.Fatal(err)
	}
	clear, clearPrint := ops(t, `{"id":"clear","type":"delete_items","item_ids":[`+itoa(id)+`, 999]}`)
	cleared, err := s.Apply(ctx, clear, clearPrint, rev(3), "")
	if err != nil || len(cleared.Items) != 1 || cleared.Items[0].Name != "Stale" {
		t.Fatalf("clear explicit targets: %+v %v", cleared, err)
	}
}

func itoa(n int64) string { b, _ := json.Marshal(n); return string(b) }

func TestValidation(t *testing.T) {
	s := open(t)
	cases := map[string]string{
		`{"type":"add","name":"   "}`:                       "validation",
		`{"type":"add","name":"` + string(make161()) + `"}`: "validation",
		`{"type":"fly"}`:                                    "validation",
		`{"type":"edit","item_id":0,"name":"x"}`:            "validation",
		`{"type":"set_checked","item_id":1}`:                "validation",
		`{"id":"bad id!","type":"add","name":"x"}`:          "validation",
	}
	for raw, code := range cases {
		o, p := ops(t, raw)
		_, err := s.Apply(ctx, o, p, nil, "")
		wantCode(t, err, code)
	}
	_, _, err := DecodeOperations([]json.RawMessage{json.RawMessage(`{"type":"set_checked","item_id":1,"checked":"yes"}`)})
	wantCode(t, err, "validation")
	_, _, err = DecodeOperations(nil)
	wantCode(t, err, "validation")
	o, p := ops(t, `{"id":"d","type":"add","name":"x"}`, `{"id":"d","type":"add","name":"y"}`)
	_, err = s.Apply(ctx, o, p, nil, "")
	wantCode(t, err, "validation")
}

func make161() []byte {
	b := make([]byte, 161)
	for i := range b {
		b[i] = 'a'
	}
	return b
}

func TestAttribution(t *testing.T) {
	s := open(t)
	o, p := ops(t, `{"type":"add","name":"Milk"}`)
	applied, err := s.Apply(ctx, o, p, nil, "alice via Pebble")
	if err != nil || applied.Items[0].AddedBy != "alice via Pebble" {
		t.Fatalf("attribution: %+v %v", applied, err)
	}
	o, p = ops(t, `{"type":"add","name":"Eggs"}`)
	applied, _ = s.Apply(ctx, o, p, nil, "")
	if applied.Items[1].AddedBy != "" {
		t.Fatal("anonymous add attributed")
	}
}

func TestUsersSessionsAndTokens(t *testing.T) {
	s := open(t)
	if has, _ := s.HasUsers(ctx); has {
		t.Fatal("fresh database has users")
	}
	alice, err := s.CreateUser(ctx, "alice", "correct horse", true)
	if err != nil || !alice.Admin {
		t.Fatal(err)
	}
	if _, err := s.CreateUser(ctx, "ALICE", "whatever1", false); !errors.Is(err, ErrUsernameTaken) {
		t.Fatalf("case-insensitive duplicate: %v", err)
	}
	bob, _ := s.CreateUser(ctx, "bob", "battery staple", false)

	if u, ok, _ := s.Authenticate(ctx, "Alice", "correct horse"); !ok || u.ID != alice.ID {
		t.Fatal("sign-in rejected")
	}
	for _, c := range [][2]string{{"alice", "wrong"}, {"nobody", "correct horse"}, {"bob", "correct horse"}} {
		if _, ok, _ := s.Authenticate(ctx, c[0], c[1]); ok {
			t.Fatalf("accepted %v", c)
		}
	}

	session, _, _ := s.CreateSession(ctx, alice.ID)
	bobSession, _, _ := s.CreateSession(ctx, bob.ID)
	if u, ok, _ := s.SessionUser(ctx, session); !ok || u.Username != "alice" {
		t.Fatal("session rejected")
	}
	s.now = func() time.Time { return time.Now().Add(SessionLifetime + time.Hour) }
	if _, ok, _ := s.SessionUser(ctx, session); ok {
		t.Fatal("expired session accepted")
	}
	s.now = time.Now
	// A new password signs that user out, and nobody else.
	s.SetPassword(ctx, alice.ID, "another one")
	if _, ok, _ := s.SessionUser(ctx, session); ok {
		t.Fatal("session survived password change")
	}
	if _, ok, _ := s.SessionUser(ctx, bobSession); !ok {
		t.Fatal("other user's session ended")
	}

	token, err := s.CreateToken(ctx, bob.ID, "  Pebble  watch ")
	if err != nil {
		t.Fatal(err)
	}
	if tok, u, ok, _ := s.TokenUser(ctx, token); !ok || u.ID != bob.ID || tok.Name != "Pebble watch" {
		t.Fatal("token rejected")
	}
	if _, _, ok, _ := s.TokenUser(ctx, token+"x"); ok {
		t.Fatal("altered token accepted")
	}
	s.CreateToken(ctx, alice.ID, "Mine")
	all, _ := s.Tokens(ctx, 0)
	bobs, _ := s.Tokens(ctx, bob.ID)
	if len(all) != 2 || len(bobs) != 1 || bobs[0].LastUsedAt == nil || bobs[0].Hint != token[len(token)-4:] || bobs[0].Username != "bob" {
		t.Fatalf("token lists: %+v %+v", all, bobs)
	}
	var n int
	s.db.QueryRow("SELECT COUNT(*) FROM api_tokens WHERE token_hash = ?", token).Scan(&n)
	if n != 0 {
		t.Fatal("token stored in plain text")
	}
	// Someone else can't revoke bob's token; an admin (owner 0) can.
	s.DeleteToken(ctx, bobs[0].ID, alice.ID)
	if _, _, ok, _ := s.TokenUser(ctx, token); !ok {
		t.Fatal("token revoked by non-owner")
	}
	s.DeleteToken(ctx, bobs[0].ID, 0)
	if _, _, ok, _ := s.TokenUser(ctx, token); ok {
		t.Fatal("revoked token accepted")
	}

	// There is always an admin.
	if err := s.SetAdmin(ctx, alice.ID, false); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("demoted last admin: %v", err)
	}
	if err := s.DeleteUser(ctx, alice.ID); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("deleted last admin: %v", err)
	}
	if err := s.SetAdmin(ctx, bob.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteUser(ctx, alice.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteUser(ctx, bob.ID); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("deleted the only user: %v", err)
	}

	// Removing a user removes their sessions and tokens.
	carol, _ := s.CreateUser(ctx, "carol", "password1", false)
	carolToken, _ := s.CreateToken(ctx, carol.ID, "x")
	carolSession, _, _ := s.CreateSession(ctx, carol.ID)
	s.DeleteUser(ctx, carol.ID)
	if _, _, ok, _ := s.TokenUser(ctx, carolToken); ok {
		t.Fatal("deleted user's token works")
	}
	if _, ok, _ := s.SessionUser(ctx, carolSession); ok {
		t.Fatal("deleted user's session works")
	}

	s.DeleteAllUsers(ctx)
	if has, _ := s.HasUsers(ctx); has {
		t.Fatal("users remain")
	}
}
