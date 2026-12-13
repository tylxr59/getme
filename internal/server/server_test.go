package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/tylxr59/getme/internal/store"
)

type harness struct {
	t      *testing.T
	srv    *httptest.Server
	store  *store.Store
	client *http.Client // a browser: keeps cookies, doesn't follow redirects
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "getme.db"))
	if err != nil {
		t.Fatal(err)
	}
	app, err := New(st, "test")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(app.Handler())
	t.Cleanup(func() { srv.Close(); st.Close() })
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return &harness{t, srv, st, client}
}

func (h *harness) do(method, path, body string, headers ...string) (*http.Response, string) {
	h.t.Helper()
	req, _ := http.NewRequest(method, h.srv.URL+path, strings.NewReader(body))
	if strings.Contains(body, "=") && !strings.HasPrefix(body, "{") {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	resp, err := h.client.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp, string(b)
}

func (h *harness) expect(resp *http.Response, status int, location string) {
	h.t.Helper()
	if resp.StatusCode != status || resp.Header.Get("Location") != location {
		h.t.Fatalf("%s %s: got %d %q, want %d %q", resp.Request.Method, resp.Request.URL.Path,
			resp.StatusCode, resp.Header.Get("Location"), status, location)
	}
}

var tokenPattern = regexp.MustCompile(`getme_[A-Za-z0-9_-]{43}`)

func (h *harness) setup(form string) string {
	h.t.Helper()
	resp, body := h.do("POST", "/setup", form)
	h.expect(resp, 200, "")
	return tokenPattern.FindString(body)
}

func TestSetupWizard(t *testing.T) {
	h := newHarness(t)
	// Until setup is done, pages send you to it and the API refuses.
	resp, _ := h.do("GET", "/", "")
	h.expect(resp, 303, "setup")
	resp, _ = h.do("GET", "/settings", "")
	h.expect(resp, 303, "setup")
	resp, body := h.do("GET", "/api/list", "")
	if resp.StatusCode != 503 || !strings.Contains(body, "setup_required") {
		t.Fatalf("api before setup: %d %s", resp.StatusCode, body)
	}

	// Validation errors re-render the right step.
	resp, body = h.do("POST", "/setup", "name=&protect=password")
	if resp.StatusCode != 422 || !strings.Contains(body, `data-start="1"`) {
		t.Fatalf("blank name: %d", resp.StatusCode)
	}
	resp, body = h.do("POST", "/setup", "name=Groceries&protect=password&username=admin&password=short&confirm=short")
	if resp.StatusCode != 422 || !strings.Contains(body, `data-start="2"`) || !strings.Contains(body, "8 characters") {
		t.Fatalf("short password: %d", resp.StatusCode)
	}
	resp, _ = h.do("POST", "/setup", "name=Groceries&protect=password&username=admin&password=longenough&confirm=different")
	h.expect(resp, 422, "")
	resp, body = h.do("POST", "/setup", "name=Groceries&protect=password&username=bad name&password=longenough&confirm=longenough")
	if resp.StatusCode != 422 || !strings.Contains(body, "Usernames are") {
		t.Fatalf("bad username: %d", resp.StatusCode)
	}

	// A cross-site page can't complete someone's setup.
	resp, _ = h.do("POST", "/setup", "name=Evil&protect=open", "Origin", "https://evil.example")
	h.expect(resp, 403, "")

	token := h.setup("name=Groceries&protect=password&username=admin&password=longenough&confirm=longenough&pebble=on")
	if token == "" {
		t.Fatal("no Pebble token shown")
	}
	// The wizard signed this browser in.
	resp, body = h.do("GET", "/", "")
	h.expect(resp, 200, "")
	if !strings.Contains(body, "<title>Groceries</title>") || !strings.Contains(body, "Sign out") {
		t.Fatal("list page missing name or sign out")
	}
	// The wizard is gone once setup is done.
	resp, _ = h.do("GET", "/setup", "")
	h.expect(resp, 303, "./")
	resp, _ = h.do("POST", "/setup", "name=Again&protect=open")
	h.expect(resp, 303, "./")
	if name, _ := h.store.Setting(t.Context(), store.SettingListName); name != "Groceries" {
		t.Fatalf("setup ran twice: %q", name)
	}
}

func TestPasswordProtection(t *testing.T) {
	h := newHarness(t)
	token := h.setup("name=List&protect=password&username=admin&password=longenough&confirm=longenough&pebble=on")
	h.client.Jar, _ = cookiejar.New(nil) // a different browser

	resp, _ := h.do("GET", "/", "")
	h.expect(resp, 303, "login")
	resp, _ = h.do("GET", "/settings", "")
	h.expect(resp, 303, "login")
	resp, body := h.do("GET", "/api/list", "")
	if resp.StatusCode != 401 || resp.Header.Get("WWW-Authenticate") == "" || !strings.Contains(body, "unauthorized") {
		t.Fatalf("api without credentials: %d %s", resp.StatusCode, body)
	}

	// API tokens work without a session, wrong ones don't fall through.
	resp, _ = h.do("GET", "/api/list", "", "Authorization", "Bearer "+token)
	h.expect(resp, 200, "")
	resp, _ = h.do("GET", "/api/list", "", "Authorization", "Bearer getme_wrong")
	h.expect(resp, 401, "")
	resp, _ = h.do("GET", "/api/list", "", "Authorization", "Basic abc")
	h.expect(resp, 401, "")
	// A token isn't a session: it can't open pages.
	resp, _ = h.do("GET", "/settings", "", "Authorization", "Bearer "+token)
	h.expect(resp, 303, "login")

	resp, _ = h.do("POST", "/login", "username=admin&password=wrong")
	h.expect(resp, 401, "")
	resp, _ = h.do("POST", "/login", "username=admin&password=longenough")
	h.expect(resp, 303, "./")
	cookie := resp.Header.Get("Set-Cookie")
	if !strings.Contains(cookie, "HttpOnly") || !strings.Contains(cookie, "SameSite=Lax") {
		t.Fatalf("weak cookie: %s", cookie)
	}
	resp, _ = h.do("GET", "/", "")
	h.expect(resp, 200, "")
	resp, _ = h.do("GET", "/login", "")
	h.expect(resp, 303, "./")

	resp, _ = h.do("POST", "/logout", "")
	h.expect(resp, 303, "login")
	resp, _ = h.do("GET", "/", "")
	h.expect(resp, 303, "login")
}

func TestLoginLockout(t *testing.T) {
	h := newHarness(t)
	h.setup("name=List&protect=password&username=admin&password=longenough&confirm=longenough")
	h.client.Jar, _ = cookiejar.New(nil)
	for i := 0; i < 5; i++ {
		resp, _ := h.do("POST", "/login", "username=admin&password=wrong")
		h.expect(resp, 401, "")
	}
	// Locked out, even with the right password.
	resp, body := h.do("POST", "/login", "username=admin&password=longenough")
	if resp.StatusCode != 429 || !strings.Contains(body, "Too many tries") {
		t.Fatalf("no lockout: %d", resp.StatusCode)
	}
}

func TestOpenList(t *testing.T) {
	h := newHarness(t)
	if token := h.setup("name=Open&protect=open&pebble=on"); token != "" {
		t.Fatal("open list made a token")
	}
	h.client.Jar, _ = cookiejar.New(nil)
	resp, _ := h.do("GET", "/", "")
	h.expect(resp, 200, "")
	resp, _ = h.do("GET", "/login", "")
	h.expect(resp, 303, "./")
	resp, _ = h.do("POST", "/api/items", `{"name":"Milk"}`)
	h.expect(resp, 201, "")
	// Other sites still can't write to it from a visitor's browser.
	resp, _ = h.do("POST", "/api/items", `{"name":"Spam"}`, "Origin", "https://evil.example")
	h.expect(resp, 403, "")
	resp, _ = h.do("POST", "/api/items", `{"name":"Spam"}`, "Sec-Fetch-Site", "cross-site")
	h.expect(resp, 403, "")
	resp, _ = h.do("POST", "/settings", "action=signin_on&username=evil&password=longenough&confirm=longenough", "Origin", "https://evil.example")
	h.expect(resp, 403, "")
	// Same-origin browser requests and opaque app runtimes are fine.
	resp, _ = h.do("POST", "/api/items", `{"name":"Eggs"}`, "Origin", h.srv.URL)
	h.expect(resp, 201, "")
	resp, _ = h.do("POST", "/api/items", `{"name":"Bread"}`, "Origin", "null")
	h.expect(resp, 201, "")
}

func TestSettings(t *testing.T) {
	h := newHarness(t)
	h.setup("name=List&protect=password&username=admin&password=longenough&confirm=longenough")

	resp, _ := h.do("POST", "/settings", "action=name&name=  Hardware   store ")
	h.expect(resp, 303, "settings?saved=name")
	_, body := h.do("GET", "/settings?saved=name", "")
	if !strings.Contains(body, `value="Hardware store"`) || !strings.Contains(body, "List name saved") {
		t.Fatal("name not saved")
	}

	resp, body = h.do("POST", "/settings", "action=token_create&token_name=Shortcuts")
	token := tokenPattern.FindString(body)
	if resp.StatusCode != 200 || token == "" {
		t.Fatal("token not shown")
	}
	_, body = h.do("GET", "/settings", "")
	if strings.Contains(body, token) || !strings.Contains(body, "Shortcuts") {
		t.Fatal("token shown twice or not listed")
	}

	resp, _ = h.do("POST", "/settings", "action=password_change&current=wrong&password=newpassword&confirm=newpassword")
	h.expect(resp, 422, "")
	resp, _ = h.do("POST", "/settings", "action=password_change&current=longenough&password=newpassword&confirm=newpassword")
	h.expect(resp, 303, "settings?saved=password_new")
	// This browser stayed signed in, and the token still works.
	resp, _ = h.do("GET", "/settings", "")
	h.expect(resp, 200, "")
	resp, _ = h.do("GET", "/api/list", "", "Authorization", "Bearer "+token)
	h.expect(resp, 200, "")

	tokens, _ := h.store.Tokens(t.Context(), 0)
	resp, _ = h.do("POST", "/settings", "action=token_revoke&id="+itoa(tokens[0].ID))
	h.expect(resp, 303, "settings?saved=token_revoked")
	resp, _ = h.do("GET", "/api/list", "", "Authorization", "Bearer "+token)
	h.expect(resp, 401, "")

	// Turning sign-in off needs the password and leaves an open list.
	resp, _ = h.do("POST", "/settings", "action=signin_off&current=longenough")
	h.expect(resp, 422, "")
	resp, _ = h.do("POST", "/settings", "action=signin_off&current=newpassword")
	h.expect(resp, 303, "settings?saved=signin_off")
	h.client.Jar, _ = cookiejar.New(nil)
	resp, body = h.do("GET", "/settings", "")
	if resp.StatusCode != 200 || !strings.Contains(body, "Turn on sign-in") {
		t.Fatal("not open after sign-in off")
	}
	// And back on from the open list.
	resp, _ = h.do("POST", "/settings", "action=signin_on&username=newadmin&password=longenough&confirm=longenough")
	h.expect(resp, 303, "settings?saved=signin_on")
	resp, body = h.do("GET", "/settings", "")
	if resp.StatusCode != 200 || !strings.Contains(body, "Signed in as <strong>newadmin</strong> · admin") {
		t.Fatal("not signed in as the new admin")
	}
}

var passwordPattern = regexp.MustCompile(`id="newPassword">([^<]+)<`)

func TestPeople(t *testing.T) {
	admin := newHarness(t)
	admin.setup("name=Family&protect=password&username=alice&password=longenough&confirm=longenough")

	resp, body := admin.do("POST", "/settings", "action=user_add&username=bob")
	m := passwordPattern.FindStringSubmatch(body)
	if resp.StatusCode != 200 || m == nil {
		t.Fatalf("add user: %d", resp.StatusCode)
	}
	resp, body = admin.do("POST", "/settings", "action=user_add&username=BOB")
	if resp.StatusCode != 422 || !strings.Contains(body, "already has that username") {
		t.Fatal("duplicate username allowed")
	}

	// Bob signs in with the temporary password, in his own browser.
	bob := &harness{t, admin.srv, admin.store, &http.Client{CheckRedirect: admin.client.CheckRedirect}}
	bob.client.Jar, _ = cookiejar.New(nil)
	resp, _ = bob.do("POST", "/login", "username=bob&password="+url.QueryEscape(m[1]))
	bob.expect(resp, 303, "./")
	resp, body = bob.do("GET", "/settings", "")
	if resp.StatusCode != 200 || strings.Contains(body, `id="people"`) || strings.Contains(body, `value="name"`) {
		t.Fatal("non-admin sees admin settings")
	}
	for _, form := range []string{"action=name&name=Mine", "action=user_add&username=eve", "action=signin_off&current=x"} {
		resp, _ = bob.do("POST", "/settings", form)
		bob.expect(resp, 403, "")
	}

	// Bob's token credits his changes to him.
	_, body = bob.do("POST", "/settings", "action=token_create&token_name=Pebble")
	bobToken := tokenPattern.FindString(body)
	resp, body = bob.do("POST", "/api/items", `{"name":"Milk"}`, "Authorization", "Bearer "+bobToken)
	if resp.StatusCode != 201 || !strings.Contains(body, `"added_by":"bob via Pebble"`) {
		t.Fatalf("attribution: %s", body)
	}
	resp, body = bob.do("GET", "/api/me", "", "Authorization", "Bearer "+bobToken)
	if !strings.Contains(body, `"username":"bob"`) || !strings.Contains(body, `"name":"Pebble"`) {
		t.Fatalf("me: %s", body)
	}
	_, body = admin.do("GET", "/", "")
	if !strings.Contains(body, `title="Added by bob via Pebble"`) {
		t.Fatal("attribution not shown")
	}

	// Bob can't revoke Alice's token; Alice sees and can revoke Bob's.
	_, body = admin.do("POST", "/settings", "action=token_create&token_name=Mine")
	aliceToken := tokenPattern.FindString(body)
	aliceTokens, _ := admin.store.Tokens(t.Context(), 1)
	bob.do("POST", "/settings", "action=token_revoke&id="+itoa(aliceTokens[0].ID))
	resp, _ = bob.do("GET", "/api/list", "", "Authorization", "Bearer "+aliceToken)
	bob.expect(resp, 200, "")
	_, body = admin.do("GET", "/settings", "")
	if !strings.Contains(body, `<span class="pill">bob</span>`) {
		t.Fatal("admin can't see bob's token")
	}

	// Admins can't remove or demote themselves.
	resp, _ = admin.do("POST", "/settings", "action=user_remove&id=1")
	admin.expect(resp, 422, "")
	resp, _ = admin.do("POST", "/settings", "action=user_admin&id=1")
	admin.expect(resp, 422, "")

	// A reset signs Bob out and gives a new temporary password.
	resp, body = admin.do("POST", "/settings", "action=user_reset&id=2")
	if resp.StatusCode != 200 || passwordPattern.FindStringSubmatch(body) == nil {
		t.Fatal("reset failed")
	}
	resp, _ = bob.do("GET", "/", "")
	bob.expect(resp, 303, "login")

	// Promoted, then removed: his token stops working.
	resp, _ = admin.do("POST", "/settings", "action=user_admin&id=2&admin=on")
	admin.expect(resp, 303, "settings?saved=user_admin")
	if u, _ := admin.store.User(t.Context(), 2); !u.Admin {
		t.Fatal("not promoted")
	}
	resp, _ = admin.do("POST", "/settings", "action=user_remove&id=2")
	admin.expect(resp, 303, "settings?saved=user_removed")
	resp, _ = bob.do("GET", "/api/list", "", "Authorization", "Bearer "+bobToken)
	bob.expect(resp, 401, "")
}

func TestOpenListIgnoresTokensButNotOrigins(t *testing.T) {
	h := newHarness(t)
	h.setup("name=Open&protect=open")
	// A stale token from when sign-in was on doesn't lock an app out...
	resp, body := h.do("POST", "/api/items", `{"name":"Milk"}`, "Authorization", "Bearer getme_stale")
	if resp.StatusCode != 201 || strings.Contains(body, "added_by") {
		t.Fatalf("stale token on open list: %d %s", resp.StatusCode, body)
	}
	// ...and a header can't be used to skip the cross-site check.
	resp, _ = h.do("POST", "/api/items", `{"name":"Spam"}`, "Authorization", "Bearer getme_x", "Origin", "https://evil.example")
	h.expect(resp, 403, "")
	resp, body = h.do("GET", "/api/me", "")
	if !strings.Contains(body, `"sign_in_required":false`) || !strings.Contains(body, `"user":null`) {
		t.Fatalf("me on open list: %s", body)
	}
}

// What a browser sends with a fetch() from a page opened from disk.
var fromDisk = []string{"Origin", "null", "Sec-Fetch-Site", "cross-site"}

const diskAdd = `{"operations":[{"id":"d:1","type":"add","name":"Milk"}]}`

func TestCrossSiteOffByDefault(t *testing.T) {
	h := newHarness(t)
	// Ticking the box doesn't count when the list isn't left open.
	h.setup("name=List&protect=password&username=admin&password=longenough&confirm=longenough&cross_site=on")
	if v, _ := h.store.Setting(t.Context(), store.SettingAllowCrossSite); v != "" {
		t.Fatalf("protected setup stored cross-site setting %q", v)
	}

	h = newHarness(t)
	h.setup("name=Open&protect=open")
	resp, _ := h.do("POST", "/api/list/operations", diskAdd, fromDisk...)
	h.expect(resp, 403, "")
	resp, _ = h.do("POST", "/api/items", `{"name":"Spam"}`, "Origin", "https://other.example", "Sec-Fetch-Site", "cross-site")
	h.expect(resp, 403, "")
	// Reads were never blocked.
	resp, _ = h.do("GET", "/api/list", "", fromDisk...)
	h.expect(resp, 200, "")
	resp, body := h.do("GET", "/settings", "")
	if resp.StatusCode != 200 || !strings.Contains(body, "Allow other pages") {
		t.Fatalf("settings missing cross-site toggle: %d", resp.StatusCode)
	}
}

func TestCrossSiteAllowed(t *testing.T) {
	h := newHarness(t)
	h.setup("name=Open&protect=open&cross_site=on")

	// On an open list, any page can write through the API.
	resp, body := h.do("POST", "/api/list/operations", diskAdd, fromDisk...)
	if resp.StatusCode != 200 || !strings.Contains(body, `"Milk"`) {
		t.Fatalf("operations from disk: %d %s", resp.StatusCode, body)
	}
	resp, _ = h.do("POST", "/api/items", `{"name":"Eggs"}`, "Origin", "https://other.example", "Sec-Fetch-Site", "cross-site")
	h.expect(resp, 201, "")
	resp, body = h.do("GET", "/settings", "")
	if resp.StatusCode != 200 || !strings.Contains(body, "Block other pages") {
		t.Fatalf("settings missing cross-site toggle: %d", resp.StatusCode)
	}

	// HTML forms keep the strict check, so another page can't change the
	// setting or turn on sign-in.
	for _, form := range []string{"action=cross_site", "action=signin_on&username=evil&password=longenough&confirm=longenough"} {
		resp, _ = h.do("POST", "/settings", form, fromDisk...)
		h.expect(resp, 403, "")
		resp, _ = h.do("POST", "/settings", form, "Origin", "https://other.example")
		h.expect(resp, 403, "")
	}

	// Settings turns it off and on again.
	resp, _ = h.do("POST", "/settings", "action=cross_site", "Origin", h.srv.URL)
	h.expect(resp, 303, "settings?saved=cross_site_off#cross-site")
	resp, _ = h.do("POST", "/api/list/operations", diskAdd, fromDisk...)
	h.expect(resp, 403, "")
	resp, _ = h.do("POST", "/settings", "action=cross_site&allow=on", "Origin", h.srv.URL)
	h.expect(resp, 303, "settings?saved=cross_site_on#cross-site")
	resp, _ = h.do("POST", "/api/list/operations", diskAdd, fromDisk...)
	h.expect(resp, 200, "")

	// Turning on sign-in clears it: a browser session can't be used from
	// another page, and it stays off if sign-in is turned off again.
	resp, _ = h.do("POST", "/settings", "action=signin_on&username=admin&password=longenough&confirm=longenough", "Origin", h.srv.URL)
	h.expect(resp, 303, "settings?saved=signin_on")
	resp, _ = h.do("POST", "/api/list/operations", diskAdd, fromDisk...)
	h.expect(resp, 403, "")
	resp, _ = h.do("POST", "/api/items", `{"name":"Spam"}`, "Origin", "https://other.example", "Sec-Fetch-Site", "cross-site")
	h.expect(resp, 403, "")
	resp, _ = h.do("POST", "/api/items", `{"name":"Bread"}`, "Origin", h.srv.URL)
	h.expect(resp, 201, "")
	resp, _ = h.do("POST", "/settings", "action=cross_site&allow=on", "Origin", h.srv.URL)
	h.expect(resp, 303, "settings")
	resp, _ = h.do("POST", "/settings", "action=signin_off&current=longenough", "Origin", h.srv.URL)
	h.expect(resp, 303, "settings?saved=signin_off")
	resp, _ = h.do("POST", "/api/list/operations", diskAdd, fromDisk...)
	h.expect(resp, 403, "")
}

func itoa(n int64) string { b, _ := json.Marshal(n); return string(b) }

func TestAPI(t *testing.T) {
	h := newHarness(t)
	token := h.setup("name=Groceries&protect=password&username=admin&password=longenough&confirm=longenough&pebble=on")
	auth := []string{"Authorization", "Bearer " + token}
	call := func(method, path, body string, extra ...string) (int, map[string]any) {
		t.Helper()
		resp, raw := h.do(method, path, body, append(append([]string{}, auth...), extra...)...)
		var out map[string]any
		if err := json.Unmarshal([]byte(raw), &out); err != nil {
			t.Fatalf("%s %s: not JSON: %s", method, path, raw)
		}
		return resp.StatusCode, out
	}
	errCode := func(out map[string]any) string { return out["error"].(map[string]any)["code"].(string) }

	status, out := call("GET", "/api/list", "")
	if status != 200 || out["name"] != "Groceries" || out["revision"].(float64) != 0 {
		t.Fatalf("list: %d %v", status, out)
	}

	status, out = call("POST", "/api/items", `{"name":"<script>Milk</script>"}`)
	if status != 201 || out["item"].(map[string]any)["checked"] != false {
		t.Fatalf("add: %d %v", status, out)
	}
	for i := 0; i < 2; i++ {
		status, out = call("POST", "/api/items", `{"name":"Eggs"}`, "Idempotency-Key", "k1")
		if status != 201 || out["item"].(map[string]any)["id"].(float64) != 2 {
			t.Fatalf("idempotent add %d: %d %v", i, status, out)
		}
	}
	status, out = call("POST", "/api/items", `{"name":"Ham"}`, "Idempotency-Key", "k1")
	if status != 409 || errCode(out) != "operation_mismatch" {
		t.Fatalf("reused key: %d %v", status, out)
	}
	status, out = call("POST", "/api/items", `{"name":"Ham"}`, "Idempotency-Key", "no spaces")
	if status != 422 {
		t.Fatalf("bad key: %d %v", status, out)
	}

	status, out = call("PATCH", "/api/items/2", `{"checked":true,"name":"Brown eggs"}`)
	item := out["item"].(map[string]any)
	if status != 200 || item["checked"] != true || item["name"] != "Brown eggs" {
		t.Fatalf("patch: %d %v", status, out)
	}
	status, out = call("PATCH", "/api/items/2", `{}`)
	if status != 422 {
		t.Fatalf("empty patch: %d", status)
	}
	status, out = call("PATCH", "/api/items/99", `{"checked":false}`)
	if status != 404 || errCode(out) != "not_found" {
		t.Fatalf("missing patch: %d %v", status, out)
	}

	// The sync endpoint: conflicts, batches, retries.
	status, out = call("POST", "/api/list/operations", `{"revision":0,"operations":[{"id":"w:1","type":"add","name":"Late"}]}`)
	if status != 409 || errCode(out) != "conflict" {
		t.Fatalf("conflict: %d %v", status, out)
	}
	batch := `{"revision":3,"operations":[{"id":"w:2","type":"add","name":"Bread"},{"id":"w:3","type":"set_checked","item_id":1,"checked":1}]}`
	status, out = call("POST", "/api/list/operations", batch)
	if status != 200 || out["revision"].(float64) != 4 || len(out["results"].([]any)) != 2 {
		t.Fatalf("batch: %d %v", status, out)
	}
	status, out = call("POST", "/api/list/operations", batch)
	if status != 200 || out["revision"].(float64) != 4 {
		t.Fatalf("batch retry: %d %v", status, out)
	}
	for _, bad := range []string{`{bad`, `{"operations":[]}`, `{"revision":-1,"operations":[{"type":"add","name":"x"}]}`, `{"operations":[{"type":"edit","item_id":"x"}]}`} {
		if status, _ := call("POST", "/api/list/operations", bad); status != 400 && status != 422 {
			t.Fatalf("%s: %d", bad, status)
		}
	}

	status, out = call("DELETE", "/api/items", "")
	if status != 422 {
		t.Fatalf("bare clear: %d", status)
	}
	status, out = call("DELETE", "/api/items?checked=true", "")
	if status != 200 || out["deleted"].(float64) != 2 {
		t.Fatalf("clear checked: %d %v", status, out)
	}
	status, out = call("DELETE", "/api/items/3", "")
	if status != 200 {
		t.Fatalf("delete: %d %v", status, out)
	}
	status, out = call("DELETE", "/api/items?all=true", "")
	if status != 200 || out["deleted"].(float64) != 0 {
		t.Fatalf("clear all on empty list: %d %v", status, out)
	}
	if status, _ := call("GET", "/api/nope", ""); status != 404 {
		t.Fatalf("unknown endpoint: %d", status)
	}

	resp, _ := h.do("OPTIONS", "/api/list/operations", "")
	if resp.StatusCode != 204 || resp.Header.Get("Access-Control-Allow-Origin") != "*" ||
		!strings.Contains(resp.Header.Get("Access-Control-Allow-Headers"), "Authorization") {
		t.Fatalf("preflight: %d %v", resp.StatusCode, resp.Header)
	}
}

func TestPageRendering(t *testing.T) {
	h := newHarness(t)
	h.setup("name=Open&protect=open")
	h.do("POST", "/api/items", `{"name":"<script>alert(1)</script>"}`)
	resp, body := h.do("GET", "/", "")
	if !strings.Contains(body, "&lt;script&gt;alert(1)&lt;/script&gt;") || strings.Contains(body, "<script>alert") {
		t.Fatal("item name not escaped")
	}
	if !strings.Contains(resp.Header.Get("Content-Security-Policy"), "script-src 'self'") {
		t.Fatal("missing CSP")
	}
	// The embedded snapshot parses as JSON.
	m := regexp.MustCompile(`id="initialSnapshot">(.*?)</script>`).FindStringSubmatch(body)
	var snap store.Snapshot
	if m == nil || json.Unmarshal([]byte(m[1]), &snap) != nil || len(snap.Items) != 1 {
		t.Fatalf("snapshot: %v", m)
	}
	for _, asset := range []string{"/static/app.js?v=test", "/static/styles.css", "/healthz"} {
		resp, _ := h.do("GET", asset, "")
		h.expect(resp, 200, "")
	}
	resp, _ = h.do("GET", "/static/app.js?v=test", "")
	if !strings.Contains(resp.Header.Get("Cache-Control"), "immutable") {
		t.Fatal("versioned asset not cacheable")
	}
}

func TestLoginPasswordByteLimit(t *testing.T) {
	h := newHarness(t)
	password := strings.Repeat("é", store.MaxPassword/2)
	h.setup("name=List&protect=password&username=admin&password=" + password + "&confirm=" + password)
	resp, _ := h.do("POST", "/logout", "")
	h.expect(resp, 303, "login")
	resp, _ = h.do("POST", "/login", "username=admin&password="+password+"x")
	h.expect(resp, 401, "")
	resp, _ = h.do("POST", "/login", "username=admin&password="+password)
	h.expect(resp, 303, "./")
}

func TestInputValidation(t *testing.T) {
	h := newHarness(t)
	resp, _ := h.do("POST", "/setup", "protect=open&name=List&extra=%ZZ")
	h.expect(resp, 400, "")
	for _, name := range []string{"bad%00name", "bad%FFname"} {
		resp, _ := h.do("POST", "/setup", "protect=open&name="+name)
		h.expect(resp, 422, "")
	}
	h.setup("name=List&protect=password&username=admin&password=longenough&confirm=longenough")
	resp, body := h.do("POST", "/settings", "action=token_create&token_name=test%00watch")
	h.expect(resp, 422, "")
	if !strings.Contains(body, "control characters") || tokenPattern.MatchString(body) {
		t.Fatal("invalid token label was not rejected")
	}

	for _, tc := range []struct {
		path, body string
		status     int
	}{
		{"/api/items", "null", 400},
		{"/api/items", `{"name":"Tea"} {}`, 400},
		{"/api/items", `{"name":"Tea"}` + strings.Repeat(" ", 1<<20), 413},
		{"/api/items", `{"name":"` + "\xff" + `"}`, 400},
		{"/api/items", `{"name":"Tea\u0000bags"}`, 422},
		{"/api/list/operations", `{"operations":[{"id":"p:1","type":"add","name":"Tea"},{"type":"add","name":"a\u007fb"}]}`, 422},
	} {
		resp, _ := h.do("POST", tc.path, tc.body)
		h.expect(resp, tc.status, "")
	}
	snap, err := h.store.Read(t.Context())
	if err != nil || snap.Revision != 0 || len(snap.Items) != 0 {
		t.Fatalf("rejected request changed list: %+v, %v", snap, err)
	}

	const name = "John's <tea> & \"milk\" 🥛"
	data, _ := json.Marshal(map[string]string{"name": name})
	resp, _ = h.do("POST", "/api/items", " \n"+string(data)+"\t")
	h.expect(resp, 201, "")
	resp, _ = h.do("PATCH", "/api/items/1", `{"name":"a\nb","checked":1}`)
	h.expect(resp, 422, "")
	snap, err = h.store.Read(t.Context())
	if err != nil || len(snap.Items) != 1 || snap.Items[0].Name != name || snap.Items[0].Checked {
		t.Fatalf("unexpected stored text or partial patch: %+v, %v", snap, err)
	}
}

func TestGetListConditionalETag(t *testing.T) {
	h := newHarness(t)
	token := h.setup("name=Groceries&protect=password&username=alice&password=longenough&confirm=longenough&pebble=on")

	// Auth is still checked before conditional 304 (use a cookieless client).
	req, _ := http.NewRequest("GET", h.srv.URL+"/api/list", nil)
	req.Header.Set("If-None-Match", `"rev-0"`)
	unauthResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	unauthResp.Body.Close()
	h.expect(unauthResp, 401, "")

	resp, body := h.do("GET", "/api/list", "", "Authorization", "Bearer "+token)
	h.expect(resp, 200, "")
	if resp.Header.Get("ETag") != `"rev-0"` {
		t.Fatalf("got ETag %q, want %q", resp.Header.Get("ETag"), `"rev-0"`)
	}
	if !strings.Contains(body, `"revision":0`) {
		t.Fatalf("unexpected body: %s", body)
	}

	// Matching ETag returns 304 with empty body.
	resp, body = h.do("GET", "/api/list", "", "Authorization", "Bearer "+token, "If-None-Match", `"rev-0"`)
	h.expect(resp, 304, "")
	if body != "" || resp.Header.Get("ETag") != `"rev-0"` {
		t.Fatalf("unexpected 304 response: etag=%q body=%q", resp.Header.Get("ETag"), body)
	}

	// Weak ETag also matches.
	resp, body = h.do("GET", "/api/list", "", "Authorization", "Bearer "+token, "If-None-Match", `W/"rev-0"`)
	h.expect(resp, 304, "")

	// After a write, old ETag returns 200 with updated ETag and item.
	resp, _ = h.do("POST", "/api/items", `{"name":"Milk"}`, "Authorization", "Bearer "+token)
	h.expect(resp, 201, "")

	resp, body = h.do("GET", "/api/list", "", "Authorization", "Bearer "+token, "If-None-Match", `"rev-0"`)
	h.expect(resp, 200, "")
	if resp.Header.Get("ETag") != `"rev-1"` || !strings.Contains(body, "Milk") {
		t.Fatalf("expected updated list: etag=%q body=%s", resp.Header.Get("ETag"), body)
	}
}
