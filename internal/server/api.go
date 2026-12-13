package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/tylxr59/getme/internal/store"
)

type listResponse struct {
	Name string `json:"name"`
	store.Snapshot
}

// getMe tells an app who its credentials belong to, so it can check a token
// works. user is null on an open list.
func (s *Server) getMe(w http.ResponseWriter, r *http.Request) error {
	info := infoFrom(r.Context())
	out := map[string]any{"list": info.listName, "sign_in_required": info.protected, "user": nil, "token": nil}
	if info.user != nil {
		out["user"] = map[string]any{"username": info.user.Username, "admin": info.user.Admin}
	}
	if info.token != nil {
		out["token"] = map[string]any{"name": info.token.Name}
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

// parseIfNoneMatch extracts a revision from an If-None-Match header such as
// `"rev-12"` or `W/"rev-12"`. Returns -1 when absent or not a revision tag.
func parseIfNoneMatch(header string) int64 {
	for _, part := range strings.Split(header, ",") {
		tag := strings.TrimSpace(part)
		tag = strings.TrimPrefix(tag, "W/")
		if len(tag) >= 7 && tag[0] == '"' && tag[len(tag)-1] == '"' && strings.HasPrefix(tag[1:], "rev-") {
			if rev, err := strconv.ParseInt(tag[5:len(tag)-1], 10, 64); err == nil && rev >= 0 {
				return rev
			}
		}
	}
	return -1
}

func (s *Server) getList(w http.ResponseWriter, r *http.Request) error {
	known := parseIfNoneMatch(r.Header.Get("If-None-Match"))
	snap, changed, err := s.store.ReadIfChanged(r.Context(), known)
	if err != nil {
		return err
	}
	w.Header().Set("ETag", fmt.Sprintf(`"rev-%d"`, snap.Revision))
	if !changed {
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusNotModified)
		return nil
	}
	writeJSON(w, http.StatusOK, listResponse{stateFrom(r.Context()).listName, snap})
	return nil
}

// decode reads a JSON object body into dst. Content-Type isn't enforced so
// quick scripts work; browser requests are already origin-checked.
func decode(r *http.Request, dst any) error {
	// The API middleware caps the body at 1 MiB. Read through EOF so
	// trailing bytes count toward the limit and cannot hide a second value.
	body, err := io.ReadAll(r.Body)
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			return &store.Error{Status: 413, Code: "bad_request", Message: "Request body is too large"}
		}
		return &store.Error{Status: 400, Code: "bad_request", Message: "Could not read request body"}
	}
	if !utf8.Valid(body) || !bytes.HasPrefix(bytes.TrimLeft(body, " \t\r\n"), []byte("{")) {
		return &store.Error{Status: 400, Code: "bad_request", Message: "Expected a UTF-8 JSON object"}
	}
	if err := json.Unmarshal(body, dst); err != nil {
		var apiErr *store.Error
		if errors.As(err, &apiErr) {
			return apiErr
		}
		var typeErr *json.UnmarshalTypeError
		if errors.As(err, &typeErr) {
			return &store.Error{Status: 422, Code: "validation", Message: typeErr.Field + " has the wrong type"}
		}
		return &store.Error{Status: 400, Code: "bad_request", Message: "Malformed JSON"}
	}
	return nil
}

// postOperations is the sync endpoint: a batch of operations, applied all
// or nothing. revision (optional) turns on conflict detection.
func (s *Server) postOperations(w http.ResponseWriter, r *http.Request) error {
	var body struct {
		Revision   *int64            `json:"revision"`
		Operations []json.RawMessage `json:"operations"`
	}
	if err := decode(r, &body); err != nil {
		return err
	}
	if body.Revision != nil && *body.Revision < 0 {
		return &store.Error{Status: 422, Code: "validation", Message: "revision must not be negative"}
	}
	ops, prints, err := store.DecodeOperations(body.Operations)
	if err != nil {
		return err
	}
	applied, err := s.store.Apply(r.Context(), ops, prints, body.Revision, infoFrom(r.Context()).label())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, applied)
	return nil
}

// apply runs one server-built operation without conflict detection.
func (s *Server) apply(r *http.Request, op store.Operation) (store.Applied, error) {
	return s.store.Apply(r.Context(), []store.Operation{op}, []string{store.Fingerprint(op)}, nil, infoFrom(r.Context()).label())
}

type itemResponse struct {
	Item     store.Item `json:"item"`
	Revision int64      `json:"revision"`
}

func findItem(snap store.Snapshot, id int64) (store.Item, bool) {
	for _, it := range snap.Items {
		if it.ID == id {
			return it, true
		}
	}
	return store.Item{}, false
}

// postItem adds one item. An Idempotency-Key header makes retries safe.
func (s *Server) postItem(w http.ResponseWriter, r *http.Request) error {
	var body struct {
		Name *string `json:"name"`
	}
	if err := decode(r, &body); err != nil {
		return err
	}
	op := store.Operation{Type: "add", Name: body.Name}
	if key := r.Header.Get("Idempotency-Key"); key != "" {
		op.ID = "key:" + key
		if !store.ValidOperationID(op.ID) {
			return &store.Error{Status: 422, Code: "validation", Message: "Idempotency-Key must be 1-96 letters, digits, or . _ : -"}
		}
	}
	applied, err := s.apply(r, op)
	if err != nil {
		return err
	}
	item, ok := findItem(applied.Snapshot, applied.Results[0].ItemID)
	if !ok {
		// A retried key whose item has since been deleted.
		return store.ErrNotFound
	}
	writeJSON(w, http.StatusCreated, itemResponse{item, applied.Revision})
	return nil
}

func pathID(r *http.Request) (int64, error) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 1 {
		return 0, store.ErrNotFound
	}
	return id, nil
}

// patchItem renames and/or checks an item. Both changes commit together.
func (s *Server) patchItem(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r)
	if err != nil {
		return err
	}
	var body struct {
		Name    *string     `json:"name"`
		Checked *store.Bool `json:"checked"`
	}
	if err := decode(r, &body); err != nil {
		return err
	}
	var ops []store.Operation
	if body.Name != nil {
		ops = append(ops, store.Operation{Type: "edit", ItemID: &id, Name: body.Name})
	}
	if body.Checked != nil {
		ops = append(ops, store.Operation{Type: "set_checked", ItemID: &id, Checked: body.Checked})
	}
	if len(ops) == 0 {
		return &store.Error{Status: 422, Code: "validation", Message: "Send name and/or checked"}
	}
	prints := make([]string, len(ops))
	for i := range ops {
		prints[i] = store.Fingerprint(ops[i])
	}
	applied, err := s.store.Apply(r.Context(), ops, prints, nil, infoFrom(r.Context()).label())
	if err != nil {
		return err
	}
	item, _ := findItem(applied.Snapshot, id)
	writeJSON(w, http.StatusOK, itemResponse{item, applied.Revision})
	return nil
}

type revisionResponse struct {
	Revision int64 `json:"revision"`
}

func (s *Server) deleteItem(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r)
	if err != nil {
		return err
	}
	applied, err := s.apply(r, store.Operation{Type: "delete", ItemID: &id})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, revisionResponse{applied.Revision})
	return nil
}

// deleteItems clears the list: ?checked=true for checked items, ?all=true
// for everything. One of them is required so a bare DELETE can't wipe it.
func (s *Server) deleteItems(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	checkedOnly := q.Get("checked") == "true"
	if !checkedOnly && q.Get("all") != "true" {
		return &store.Error{Status: 422, Code: "validation", Message: "Add ?checked=true or ?all=true"}
	}
	ids, err := s.store.ItemIDs(r.Context(), checkedOnly)
	if err != nil {
		return err
	}
	if len(ids) == 0 {
		snap, err := s.store.Read(r.Context())
		if err != nil {
			return err
		}
		writeJSON(w, http.StatusOK, map[string]int64{"revision": snap.Revision, "deleted": 0})
		return nil
	}
	applied, err := s.apply(r, store.Operation{Type: "delete_items", ItemIDs: &ids})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]int64{"revision": applied.Revision, "deleted": int64(len(ids))})
	return nil
}
