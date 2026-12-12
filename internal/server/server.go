// Package server serves the getme web app, its JSON API, and the setup,
// login, and settings pages.
package server

import (
	"context"
	"encoding/json"
	"errors"
	"html/template"
	"io/fs"
	"log"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/tylxr59/getme/internal/store"
	"github.com/tylxr59/getme/web"
)

type Server struct {
	store   *store.Store
	version string
	pages   map[string]*template.Template
	static  http.Handler
	limiter *limiter
}

func New(s *store.Store, version string) (*Server, error) {
	srv := &Server{store: s, version: version, limiter: newLimiter(), pages: map[string]*template.Template{}}
	funcs := template.FuncMap{
		"date": func(t any) string {
			switch v := t.(type) {
			case time.Time:
				return v.Format("Jan 2, 2006")
			case *time.Time:
				return v.Format("Jan 2, 2006")
			}
			return ""
		},
	}
	for _, page := range []string{"list", "login", "setup", "settings"} {
		t, err := template.New("").Funcs(funcs).ParseFS(web.FS, "templates/base.html", "templates/"+page+".html")
		if err != nil {
			return nil, err
		}
		srv.pages[page] = t
	}
	static, err := fs.Sub(web.FS, "static")
	if err != nil {
		return nil, err
	}
	srv.static = http.StripPrefix("/static/", http.FileServerFS(static))
	return srv, nil
}

// Handler returns the full HTTP handler.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.health)
	mux.HandleFunc("GET /static/", s.serveStatic)

	mux.HandleFunc("GET /setup", s.setupPage)
	mux.HandleFunc("POST /setup", form(s.setupSubmit))
	mux.HandleFunc("GET /login", s.loginPage)
	mux.HandleFunc("POST /login", form(s.loginSubmit))
	mux.HandleFunc("POST /logout", s.logout)
	mux.HandleFunc("GET /{$}", s.page(s.listPage))
	mux.HandleFunc("GET /settings", s.page(s.settingsPage))
	mux.HandleFunc("POST /settings", s.page(form(s.settingsSubmit)))

	mux.HandleFunc("GET /api/me", s.api(s.getMe))
	mux.HandleFunc("GET /api/list", s.api(s.getList))
	mux.HandleFunc("POST /api/list/operations", s.api(s.postOperations))
	mux.HandleFunc("POST /api/items", s.api(s.postItem))
	mux.HandleFunc("PATCH /api/items/{id}", s.api(s.patchItem))
	mux.HandleFunc("DELETE /api/items/{id}", s.api(s.deleteItem))
	mux.HandleFunc("DELETE /api/items", s.api(s.deleteItems))
	mux.HandleFunc("OPTIONS /api/", s.preflight)
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, &store.Error{Status: 404, Code: "not_found", Message: "Unknown API endpoint"})
	})
	return securityHeaders(mux)
}

// PostFormValue alone would silently accept a partially decoded form.
func form(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		if err := r.ParseForm(); err != nil {
			http.Error(w, "Invalid or oversized form", http.StatusBadRequest)
			return
		}
		next(w, r)
	}
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		if !strings.HasPrefix(r.URL.Path, "/api/") {
			h.Set("X-Frame-Options", "DENY")
			h.Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) serveStatic(w http.ResponseWriter, r *http.Request) {
	// Pages link assets with ?v=<version>, so release builds can cache them hard.
	if s.version != "dev" && r.URL.Query().Get("v") == s.version {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "no-cache")
	}
	s.static.ServeHTTP(w, r)
}

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	if err := s.store.Ping(ctx); err != nil {
		log.Printf("health check: %v", err)
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "unavailable", "version": s.version})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "version": s.version})
}

// state is what every request needs to know about the instance.
type state struct {
	setupDone bool
	protected bool // sign-in is on: at least one account exists
	listName  string
	// allowCrossSite skips the API's cross-site check on an open list.
	allowCrossSite bool
}

func (s *Server) state(ctx context.Context) (state, error) {
	done, err := s.store.Setting(ctx, store.SettingSetupComplete)
	if err != nil {
		return state{}, err
	}
	protected, err := s.store.HasUsers(ctx)
	if err != nil {
		return state{}, err
	}
	name, err := s.store.Setting(ctx, store.SettingListName)
	if err != nil {
		return state{}, err
	}
	if name == "" {
		name = "getme"
	}
	crossSite, err := s.store.Setting(ctx, store.SettingAllowCrossSite)
	if err != nil {
		return state{}, err
	}
	return state{setupDone: done != "", protected: protected, listName: name, allowCrossSite: crossSite != ""}, nil
}

// redirect sends a relative redirect so getme keeps working when a reverse
// proxy serves it under a subpath. Every page lives at the top level.
func redirect(w http.ResponseWriter, target string) {
	w.Header().Set("Location", target)
	w.WriteHeader(http.StatusSeeOther)
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, err error) {
	var apiErr *store.Error
	if !errors.As(err, &apiErr) {
		log.Printf("error: %v", err)
		apiErr = &store.Error{Status: 500, Code: "server_error", Message: "Something went wrong"}
	}
	writeJSON(w, apiErr.Status, map[string]any{"error": map[string]string{"code": apiErr.Code, "message": apiErr.Message}})
}

func (s *Server) render(w http.ResponseWriter, page string, status int, data map[string]any) {
	data["Version"] = s.version
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if err := s.pages[page].ExecuteTemplate(w, "base", data); err != nil {
		log.Printf("render %s: %v", page, err)
	}
}

func (s *Server) serverError(w http.ResponseWriter, err error) {
	log.Printf("error: %v", err)
	http.Error(w, "Something went wrong. Check the getme logs.", http.StatusInternalServerError)
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}
