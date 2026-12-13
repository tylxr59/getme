package server

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/tylxr59/getme/internal/store"
)

const sessionCookie = "getme_session"

type ctxKey struct{}

// actor is who is making a request: nobody on an open list, a signed-in
// browser, or an app with an API token.
type actor struct {
	user  *store.User
	token *store.Token
}

func (a actor) signedIn() bool { return a.user != nil }
func (a actor) admin() bool    { return a.user != nil && a.user.Admin }

// label records who added an item, like "alice" or "alice via Pebble".
func (a actor) label() string {
	switch {
	case a.user == nil:
		return ""
	case a.token != nil:
		return a.user.Username + " via " + a.token.Name
	}
	return a.user.Username
}

type reqInfo struct {
	state
	actor
}

func infoFrom(ctx context.Context) reqInfo { return ctx.Value(ctxKey{}).(reqInfo) }
func stateFrom(ctx context.Context) state  { return infoFrom(ctx).state }

func with(r *http.Request, st state, a actor) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), ctxKey{}, reqInfo{st, a}))
}

// page guards an HTML page: setup must be done, and when sign-in is on the
// browser needs a session.
func (s *Server) page(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		st, err := s.state(r.Context())
		if err != nil {
			s.serverError(w, err)
			return
		}
		if !st.setupDone {
			redirect(w, "setup")
			return
		}
		if r.Method != http.MethodGet && !sameOrigin(r, true) {
			http.Error(w, "Cross-site request blocked", http.StatusForbidden)
			return
		}
		var a actor
		if st.protected {
			user, ok, err := s.store.SessionUser(r.Context(), sessionValue(r))
			if err != nil {
				s.serverError(w, err)
				return
			}
			if !ok {
				redirect(w, "login")
				return
			}
			a.user = &user
		}
		next(w, with(r, st, a))
	}
}

// api guards a JSON endpoint. When sign-in is on, it accepts an API token
// (Authorization: Bearer getme_...) or a signed-in browser session.
func (s *Server) api(next func(http.ResponseWriter, *http.Request) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cors(w)
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		st, err := s.state(r.Context())
		if err != nil {
			writeError(w, err)
			return
		}
		if !st.setupDone {
			writeError(w, &store.Error{Status: 503, Code: "setup_required", Message: "Finish setting up getme in a browser first"})
			return
		}
		var a actor
		bearer, hasBearer := bearerToken(r)
		if st.protected && hasBearer {
			token, user, ok, err := s.store.TokenUser(r.Context(), bearer)
			if err != nil {
				writeError(w, err)
				return
			}
			if !ok {
				unauthorized(w, "Invalid API token")
				return
			}
			a = actor{&user, &token}
		} else {
			// Without a verified token this may be a browser, carrying a
			// cookie or (on an open list) nothing at all. Make sure the
			// request came from getme's own pages, not another site, unless
			// the list is open and cross-site writes were allowed.
			crossSiteOK := st.allowCrossSite && !st.protected
			if r.Method != http.MethodGet && !crossSiteOK && !sameOrigin(r, false) {
				writeError(w, &store.Error{Status: 403, Code: "forbidden", Message: "Cross-site request blocked"})
				return
			}
			if st.protected {
				user, ok, err := s.store.SessionUser(r.Context(), sessionValue(r))
				if err != nil {
					writeError(w, err)
					return
				}
				if !ok {
					unauthorized(w, "Sign in or send an API token")
					return
				}
				a.user = &user
			}
		}
		if err := next(w, with(r, st, a)); err != nil {
			writeError(w, err)
		}
	}
}

func unauthorized(w http.ResponseWriter, message string) {
	w.Header().Set("WWW-Authenticate", `Bearer realm="getme"`)
	writeError(w, &store.Error{Status: 401, Code: "unauthorized", Message: message})
}

func bearerToken(r *http.Request) (string, bool) {
	h := r.Header.Get("Authorization")
	if h == "" {
		return "", false
	}
	scheme, token, _ := strings.Cut(h, " ")
	if !strings.EqualFold(scheme, "Bearer") {
		return "", true // present but unusable: reject rather than fall back
	}
	return strings.TrimSpace(token), true
}

func cors(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Access-Control-Allow-Origin", "*")
	h.Set("Access-Control-Allow-Methods", "GET, POST, PATCH, DELETE, OPTIONS")
	h.Set("Access-Control-Allow-Headers", "Authorization, Content-Type, Idempotency-Key, If-None-Match")
	h.Set("Access-Control-Expose-Headers", "ETag")
	h.Set("Access-Control-Max-Age", "86400")
}

func (s *Server) preflight(w http.ResponseWriter, r *http.Request) {
	cors(w)
	w.WriteHeader(http.StatusNoContent)
}

// sameOrigin rejects browser requests sent from another site. Requests with
// no Origin or Referer (curl, scripts, watch apps) pass. In strict mode an
// opaque origin ("null") is rejected too; the API lets it through because
// some embedded app runtimes send one.
func sameOrigin(r *http.Request, strict bool) bool {
	switch r.Header.Get("Sec-Fetch-Site") {
	case "same-origin", "none":
		return true
	case "cross-site", "same-site":
		return false
	}
	origin := r.Header.Get("Origin")
	if origin == "" {
		origin = r.Header.Get("Referer")
	}
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return !strict
	}
	return strings.EqualFold(u.Host, r.Host)
}

func sessionValue(r *http.Request) string {
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return ""
	}
	return c.Value
}

func secureRequest(r *http.Request) bool {
	return r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

func (s *Server) startSession(w http.ResponseWriter, r *http.Request, userID int64) error {
	token, expires, err := s.store.CreateSession(r.Context(), userID)
	if err != nil {
		return err
	}
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: token, Path: "/", Expires: expires,
		HttpOnly: true, Secure: secureRequest(r), SameSite: http.SameSiteLaxMode,
	})
	return nil
}

func clearSession(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: "", Path: "/", MaxAge: -1,
		HttpOnly: true, Secure: secureRequest(r), SameSite: http.SameSiteLaxMode,
	})
}

func (s *Server) loginPage(w http.ResponseWriter, r *http.Request) {
	st, err := s.state(r.Context())
	if err != nil {
		s.serverError(w, err)
		return
	}
	if !st.setupDone {
		redirect(w, "setup")
		return
	}
	if _, ok, _ := s.store.SessionUser(r.Context(), sessionValue(r)); !st.protected || ok {
		redirect(w, "./")
		return
	}
	s.render(w, "login", http.StatusOK, map[string]any{"Name": st.listName})
}

func (s *Server) loginSubmit(w http.ResponseWriter, r *http.Request) {
	st, err := s.state(r.Context())
	if err != nil {
		s.serverError(w, err)
		return
	}
	if !st.setupDone || !st.protected {
		redirect(w, "./")
		return
	}
	if !sameOrigin(r, true) {
		http.Error(w, "Cross-site request blocked", http.StatusForbidden)
		return
	}
	username := strings.TrimSpace(r.PostFormValue("username"))
	fail := func(status int, message string) {
		s.render(w, "login", status, map[string]any{"Name": st.listName, "Error": message, "Username": username})
	}
	ip := clientIP(r)
	if wait := s.limiter.blocked(ip); wait > 0 {
		fail(http.StatusTooManyRequests, "Too many tries. Wait "+humanWait(wait)+" and try again.")
		return
	}
	user, ok, err := s.store.Authenticate(r.Context(), username, r.PostFormValue("password"))
	if err != nil {
		s.serverError(w, err)
		return
	}
	if !ok {
		s.limiter.fail(ip)
		fail(http.StatusUnauthorized, "That username and password don't match.")
		return
	}
	s.limiter.reset(ip)
	if err := s.startSession(w, r, user.ID); err != nil {
		s.serverError(w, err)
		return
	}
	redirect(w, "./")
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r, true) {
		http.Error(w, "Cross-site request blocked", http.StatusForbidden)
		return
	}
	if token := sessionValue(r); token != "" {
		if err := s.store.DeleteSession(r.Context(), token); err != nil {
			s.serverError(w, err)
			return
		}
	}
	clearSession(w, r)
	redirect(w, "login")
}

func humanWait(d time.Duration) string {
	if d < time.Minute {
		return "a few seconds"
	}
	if d < 2*time.Minute {
		return "a minute"
	}
	return "a few minutes"
}

// limiter slows password guessing: after 5 failures from one address, each
// further failure locks it out for twice as long, up to 15 minutes. Behind a
// reverse proxy every client shares the proxy's address, which still caps
// the guessing rate; signed-in browsers are unaffected.
type limiter struct {
	mu   sync.Mutex
	now  func() time.Time
	byIP map[string]*attempts
}

type attempts struct {
	fails int
	until time.Time
	last  time.Time
}

func newLimiter() *limiter { return &limiter{now: time.Now, byIP: map[string]*attempts{}} }

func (l *limiter) blocked(ip string) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	if a := l.byIP[ip]; a != nil {
		return a.until.Sub(l.now())
	}
	return 0
}

func (l *limiter) fail(ip string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if len(l.byIP) > 10000 {
		for k, a := range l.byIP {
			if now.Sub(a.last) > time.Hour {
				delete(l.byIP, k)
			}
		}
	}
	a := l.byIP[ip]
	if a == nil || now.Sub(a.last) > time.Hour {
		a = &attempts{}
		l.byIP[ip] = a
	}
	a.fails++
	a.last = now
	if a.fails >= 5 {
		lock := 30 * time.Second << min(a.fails-5, 5)
		a.until = now.Add(min(lock, 15*time.Minute))
	}
}

func (l *limiter) reset(ip string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.byIP, ip)
}
