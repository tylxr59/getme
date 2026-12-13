package server

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/tylxr59/getme/internal/store"
)

func benchServer(b *testing.B, protected bool, itemCount int) (http.Handler, string, int64) {
	b.Helper()
	st, err := store.Open(filepath.Join(b.TempDir(), "getme.db"))
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { st.Close() })
	ctx := context.Background()
	if err := st.SetSetting(ctx, store.SettingSetupComplete, "1"); err != nil {
		b.Fatal(err)
	}
	if err := st.SetSetting(ctx, store.SettingListName, "Groceries"); err != nil {
		b.Fatal(err)
	}
	var token string
	if protected {
		u, err := st.CreateUser(ctx, "alice", "password123", true)
		if err != nil {
			b.Fatal(err)
		}
		token, err = st.CreateToken(ctx, u.ID, "Pebble")
		if err != nil {
			b.Fatal(err)
		}
	}
	ops := make([]store.Operation, itemCount)
	prints := make([]string, itemCount)
	for i := 0; i < itemCount; i++ {
		name := fmt.Sprintf("Grocery item %d", i+1)
		ops[i] = store.Operation{ID: fmt.Sprintf("seed:%d", i+1), Type: "add", Name: &name}
		prints[i] = store.Fingerprint(ops[i])
	}
	applied, err := st.Apply(ctx, ops, prints, nil, "")
	if err != nil {
		b.Fatal(err)
	}
	app, err := New(st, "bench")
	if err != nil {
		b.Fatal(err)
	}
	return app.Handler(), token, applied.Revision
}

func BenchmarkGetListOpen52(b *testing.B) {
	h, _, _ := benchServer(b, false, 52)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req := httptest.NewRequest("GET", "/api/list", nil)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != 200 {
			b.Fatalf("status=%d", w.Code)
		}
	}
}

func BenchmarkGetListToken52(b *testing.B) {
	h, token, _ := benchServer(b, true, 52)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req := httptest.NewRequest("GET", "/api/list", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != 200 {
			b.Fatalf("status=%d", w.Code)
		}
	}
}

func BenchmarkGetListIfNoneMatch52(b *testing.B) {
	h, token, rev := benchServer(b, true, 52)
	etag := fmt.Sprintf(`"rev-%d"`, rev)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req := httptest.NewRequest("GET", "/api/list", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("If-None-Match", etag)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != 200 && w.Code != 304 {
			b.Fatalf("status=%d", w.Code)
		}
	}
}

func BenchmarkPostOperationsToggle52(b *testing.B) {
	h, token, rev := benchServer(b, true, 52)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		checked := i%2 == 0
		body := fmt.Sprintf(`{"revision":%d,"operations":[{"id":"bench:%d","type":"set_checked","item_id":1,"checked":%t}]}`, rev, i, checked)
		req := httptest.NewRequest("POST", "/api/list/operations", bytes.NewBufferString(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != 200 {
			b.Fatalf("status=%d body=%s", w.Code, w.Body.String())
		}
		rev++
	}
}

func BenchmarkPostOperationsAdd52(b *testing.B) {
	h, token, rev := benchServer(b, true, 52)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		body := fmt.Sprintf(`{"revision":%d,"operations":[{"id":"add:%d","type":"add","name":"Milk %d"}]}`, rev, i, i)
		req := httptest.NewRequest("POST", "/api/list/operations", bytes.NewBufferString(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != 200 {
			b.Fatalf("status=%d body=%s", w.Code, w.Body.String())
		}
		rev++
	}
}
