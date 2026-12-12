package server

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/tylxr59/getme/internal/store"
)

const maxListName = 40

func (s *Server) listPage(w http.ResponseWriter, r *http.Request) {
	st := stateFrom(r.Context())
	snap, err := s.store.Read(r.Context())
	if err != nil {
		s.serverError(w, err)
		return
	}
	done := 0
	for _, it := range snap.Items {
		if it.Checked {
			done++
		}
	}
	left := len(snap.Items) - done
	summary := "Your list is empty"
	switch {
	case len(snap.Items) == 0:
	case left == 0:
		summary = "All done"
	default:
		summary = strconv.Itoa(left) + " to get"
		if done > 0 {
			summary += " · " + strconv.Itoa(done) + " done"
		}
	}
	progress := 0
	if len(snap.Items) > 0 {
		progress = done * 100 / len(snap.Items)
	}
	s.render(w, "list", http.StatusOK, map[string]any{
		"Name": st.listName, "Protected": st.protected, "Snapshot": snap,
		"Summary": summary, "Progress": progress,
	})
}

func cleanListName(raw string) (string, string) {
	name := strings.Join(strings.Fields(raw), " ")
	if name == "" {
		return "", "Give your list a name."
	}
	if !store.PlainText(name) {
		return "", "List names must be UTF-8 text without control characters."
	}
	if utf8.RuneCountInString(name) > maxListName {
		return "", "Keep the name under 40 characters."
	}
	return name, ""
}

// setupPage is the first-run wizard. It only exists until setup finishes.
func (s *Server) setupPage(w http.ResponseWriter, r *http.Request) {
	st, err := s.state(r.Context())
	if err != nil {
		s.serverError(w, err)
		return
	}
	if st.setupDone {
		redirect(w, "./")
		return
	}
	snap, err := s.store.Read(r.Context())
	if err != nil {
		s.serverError(w, err)
		return
	}
	s.render(w, "setup", http.StatusOK, map[string]any{
		"Name": "getme", "Protect": true, "Pebble": false, "CrossSite": false, "Step": 1, "Username": "",
		"Existing": len(snap.Items),
	})
}

func (s *Server) setupSubmit(w http.ResponseWriter, r *http.Request) {
	st, err := s.state(r.Context())
	if err != nil {
		s.serverError(w, err)
		return
	}
	if st.setupDone {
		redirect(w, "./")
		return
	}
	if !sameOrigin(r, true) {
		http.Error(w, "Cross-site request blocked", http.StatusForbidden)
		return
	}
	ctx := r.Context()
	protect := r.PostFormValue("protect") != "open"
	pebble := protect && r.PostFormValue("pebble") == "on"
	crossSite := !protect && r.PostFormValue("cross_site") == "on"
	username := strings.TrimSpace(r.PostFormValue("username"))
	data := map[string]any{"Name": r.PostFormValue("name"), "Protect": protect, "Pebble": pebble, "CrossSite": crossSite, "Username": username}
	fail := func(step int, message string) {
		data["Step"], data["Error"] = step, message
		s.render(w, "setup", http.StatusUnprocessableEntity, data)
	}
	name, problem := cleanListName(r.PostFormValue("name"))
	if problem != "" {
		fail(1, problem)
		return
	}
	password := r.PostFormValue("password")
	if protect {
		if problem := store.ValidateUsername(username); problem != "" {
			fail(2, problem)
			return
		}
		if problem := store.ValidatePassword(password, r.PostFormValue("confirm")); problem != "" {
			fail(2, problem)
			return
		}
	}

	if err := s.store.SetSetting(ctx, store.SettingListName, name); err != nil {
		s.serverError(w, err)
		return
	}
	if crossSite {
		if err := s.store.SetSetting(ctx, store.SettingAllowCrossSite, "1"); err != nil {
			s.serverError(w, err)
			return
		}
	}
	token := ""
	if protect {
		admin, err := s.store.CreateUser(ctx, username, password, true)
		if err != nil {
			s.serverError(w, err)
			return
		}
		if pebble {
			if token, err = s.store.CreateToken(ctx, admin.ID, "getme for Pebble"); err != nil {
				s.serverError(w, err)
				return
			}
		}
		if err := s.startSession(w, r, admin.ID); err != nil {
			s.serverError(w, err)
			return
		}
	}
	if err := s.store.SetSetting(ctx, store.SettingSetupComplete, "1"); err != nil {
		s.serverError(w, err)
		return
	}
	s.render(w, "setup", http.StatusOK, map[string]any{
		"Done": true, "Name": name, "Protect": protect, "Token": token,
	})
}

var notices = map[string]string{
	"name":           "List name saved.",
	"signin_on":      "Sign-in is on, and you're the admin. Add the people who share this list below.",
	"signin_off":     "Sign-in is off. Anyone with the link can use your list.",
	"cross_site_on":  "Other pages can now change your list through the API.",
	"cross_site_off": "Only getme's own pages can change your list from a browser.",
	"password_new":   "Password changed. Your other signed-in browsers were signed out.",
	"token_revoked":  "Token revoked. Apps using it can no longer reach your list.",
	"user_removed":   "Removed. Their sessions and API tokens no longer work.",
	"user_admin":     "Admin access updated.",
}

func (s *Server) settingsData(r *http.Request) (map[string]any, error) {
	info := infoFrom(r.Context())
	data := map[string]any{
		"Name": info.listName, "Protected": info.protected, "Me": info.user, "Admin": info.admin(),
		"CanRename": !info.protected || info.admin(),
		"CrossSite": info.allowCrossSite,
		"Notice":    notices[r.URL.Query().Get("saved")], "Errors": map[string]string{},
	}
	if !info.signedIn() {
		return data, nil
	}
	owner := info.user.ID
	if info.admin() {
		owner = 0 // admins see everyone's tokens
		users, err := s.store.Users(r.Context())
		if err != nil {
			return nil, err
		}
		data["Users"] = users
	}
	tokens, err := s.store.Tokens(r.Context(), owner)
	if err != nil {
		return nil, err
	}
	data["Tokens"] = tokens
	return data, nil
}

func (s *Server) settingsPage(w http.ResponseWriter, r *http.Request) {
	data, err := s.settingsData(r)
	if err != nil {
		s.serverError(w, err)
		return
	}
	s.render(w, "settings", http.StatusOK, data)
}

func (s *Server) settingsSubmit(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	info := infoFrom(ctx)
	data, err := s.settingsData(r)
	if err != nil {
		s.serverError(w, err)
		return
	}
	data["Notice"] = ""
	fail := func(section, message string) {
		data["Errors"].(map[string]string)[section] = message
		s.render(w, "settings", http.StatusUnprocessableEntity, data)
	}
	forbidden := func() { http.Error(w, "Only an admin can do that", http.StatusForbidden) }
	// rerender shows a one-time secret (a token or temporary password).
	rerender := func(key string, value any) {
		if data, err = s.settingsData(r); err != nil {
			s.serverError(w, err)
			return
		}
		data[key] = value
		s.render(w, "settings", http.StatusOK, data)
	}
	// checkCurrent verifies the signed-in user's password, with the same
	// lockout as sign-in so a stolen session can't be used to guess it.
	checkCurrent := func(section string) bool {
		ip := clientIP(r)
		if wait := s.limiter.blocked(ip); wait > 0 {
			fail(section, "Too many tries. Wait "+humanWait(wait)+" and try again.")
			return false
		}
		_, ok, err := s.store.Authenticate(ctx, info.user.Username, r.PostFormValue("current"))
		if err != nil {
			s.serverError(w, err)
			return false
		}
		if !ok {
			s.limiter.fail(ip)
			fail(section, "Your current password isn't right.")
			return false
		}
		s.limiter.reset(ip)
		return true
	}
	formID := func() int64 {
		id, _ := strconv.ParseInt(r.PostFormValue("id"), 10, 64)
		return id
	}

	action := r.PostFormValue("action")
	switch action {
	case "name":
		if info.protected && !info.admin() {
			forbidden()
			return
		}
		name, problem := cleanListName(r.PostFormValue("name"))
		if problem != "" {
			fail("name", problem)
			return
		}
		if err := s.store.SetSetting(ctx, store.SettingListName, name); err != nil {
			s.serverError(w, err)
			return
		}
		redirect(w, "settings?saved=name")
		return
	case "cross_site":
		// Only an open list has this setting; sign-in turns it off.
		if info.protected {
			redirect(w, "settings")
			return
		}
		value, saved := "", "cross_site_off"
		if r.PostFormValue("allow") == "on" {
			value, saved = "1", "cross_site_on"
		}
		if err := s.store.SetSetting(ctx, store.SettingAllowCrossSite, value); err != nil {
			s.serverError(w, err)
			return
		}
		redirect(w, "settings?saved="+saved+"#cross-site")
		return
	case "signin_on":
		if info.protected {
			redirect(w, "settings")
			return
		}
		username := strings.TrimSpace(r.PostFormValue("username"))
		if problem := store.ValidateUsername(username); problem != "" {
			fail("signin", problem)
			return
		}
		password := r.PostFormValue("password")
		if problem := store.ValidatePassword(password, r.PostFormValue("confirm")); problem != "" {
			fail("signin", problem)
			return
		}
		// Cross-site writes only apply to open lists. Clear the setting so
		// turning sign-in off later doesn't quietly bring them back.
		if err := s.store.SetSetting(ctx, store.SettingAllowCrossSite, ""); err != nil {
			s.serverError(w, err)
			return
		}
		admin, err := s.store.CreateUser(ctx, username, password, true)
		if err != nil {
			s.serverError(w, err)
			return
		}
		if err := s.startSession(w, r, admin.ID); err != nil {
			s.serverError(w, err)
			return
		}
		redirect(w, "settings?saved=signin_on")
		return
	}

	// Everything below belongs to a signed-in account.
	if !info.signedIn() {
		redirect(w, "settings")
		return
	}
	me := info.user
	switch action {
	case "password_change":
		if !checkCurrent("password") {
			return
		}
		password := r.PostFormValue("password")
		if problem := store.ValidatePassword(password, r.PostFormValue("confirm")); problem != "" {
			fail("password", problem)
			return
		}
		if err := s.store.SetPassword(ctx, me.ID, password); err != nil {
			s.serverError(w, err)
			return
		}
		// Changing a password signs out all your sessions; keep this one.
		if err := s.startSession(w, r, me.ID); err != nil {
			s.serverError(w, err)
			return
		}
		redirect(w, "settings?saved=password_new")
	case "token_create":
		token, err := s.store.CreateToken(ctx, me.ID, r.PostFormValue("token_name"))
		var problem *store.Error
		if errors.As(err, &problem) {
			fail("tokens", problem.Message)
			return
		}
		if err != nil {
			s.serverError(w, err)
			return
		}
		// Rendered rather than redirected: this is the only time it's shown.
		rerender("NewToken", token)
	case "token_revoke":
		owner := me.ID
		if me.Admin {
			owner = 0
		}
		if err := s.store.DeleteToken(ctx, formID(), owner); err != nil {
			s.serverError(w, err)
			return
		}
		redirect(w, "settings?saved=token_revoked")
	case "user_add", "user_reset", "user_admin", "user_remove", "signin_off":
		if !me.Admin {
			forbidden()
			return
		}
		s.adminAction(w, r, action, me, fail, rerender, checkCurrent, formID())
	default:
		http.Error(w, "Unknown settings action", http.StatusBadRequest)
	}
}

// adminAction handles people management. Admins can't demote or remove
// themselves, which also guarantees an admin always remains.
func (s *Server) adminAction(w http.ResponseWriter, r *http.Request, action string, me *store.User,
	fail func(string, string), rerender func(string, any), checkCurrent func(string) bool, id int64) {
	ctx := r.Context()
	if id == me.ID && (action == "user_admin" || action == "user_remove") {
		fail("people", "You can't change your own admin access or remove yourself. Ask another admin.")
		return
	}
	switch action {
	case "user_add":
		username := strings.TrimSpace(r.PostFormValue("username"))
		if problem := store.ValidateUsername(username); problem != "" {
			fail("people", problem)
			return
		}
		password := store.TemporaryPassword()
		user, err := s.store.CreateUser(ctx, username, password, r.PostFormValue("admin") == "on")
		if errors.Is(err, store.ErrUsernameTaken) {
			fail("people", "Someone already has that username.")
			return
		}
		if err != nil {
			s.serverError(w, err)
			return
		}
		rerender("NewPassword", map[string]string{"Username": user.Username, "Password": password, "Added": "1"})
	case "user_reset":
		user, err := s.store.User(ctx, id)
		if err != nil {
			fail("people", "That person no longer exists.")
			return
		}
		password := store.TemporaryPassword()
		if err := s.store.SetPassword(ctx, id, password); err != nil {
			s.serverError(w, err)
			return
		}
		if id == me.ID {
			if err := s.startSession(w, r, me.ID); err != nil {
				s.serverError(w, err)
				return
			}
		}
		rerender("NewPassword", map[string]string{"Username": user.Username, "Password": password})
	case "user_admin":
		if err := s.store.SetAdmin(ctx, id, r.PostFormValue("admin") == "on"); err != nil {
			s.serverError(w, err)
			return
		}
		redirect(w, "settings?saved=user_admin")
	case "user_remove":
		if err := s.store.DeleteUser(ctx, id); err != nil {
			s.serverError(w, err)
			return
		}
		redirect(w, "settings?saved=user_removed")
	case "signin_off":
		if !checkCurrent("signin_off") {
			return
		}
		if err := s.store.DeleteAllUsers(ctx); err != nil {
			s.serverError(w, err)
			return
		}
		clearSession(w, r)
		redirect(w, "settings?saved=signin_off")
	}
}
