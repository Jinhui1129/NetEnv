package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"netenv/internal/network"
	"netenv/internal/store"
)

type webFixture struct {
	*panel
	h     http.Handler
	t     *testing.T
	token string
}

func webTest(t *testing.T) *webFixture {
	t.Helper()
	t.Setenv("DOCKER_CONTEXT", "")
	t.Setenv("DOCKER_HOST", "tcp://remote.invalid:2375")
	db, err := store.Open(filepath.Join(t.TempDir(), "data"))
	if err != nil {
		t.Fatal(err)
	}
	p := newPanel(t.Context(), db, "127.0.0.1:31000")
	t.Cleanup(func() { p.quit(); p.wg.Wait(); db.Close() })
	return &webFixture{p, p.handler(), t, ""}
}

func (f *webFixture) request(method, path, body string, code int, options ...func(*http.Request)) string {
	f.t.Helper()
	r := httptest.NewRequest(method, f.origin+path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", f.origin)
	if f.token != "" {
		r.Header.Set("X-NetEnv-Session", f.token)
	}
	for _, apply := range options {
		apply(r)
	}
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	if w.Code != code {
		f.t.Fatalf("%s %s: got HTTP %d, want %d", method, path, w.Code, code)
	}
	if w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Access-Control-Allow-Origin") != "" || !strings.Contains(w.Header().Get("Content-Security-Policy"), "frame-ancestors 'none'") {
		f.t.Fatal("missing panel protections")
	}
	return w.Body.String()
}
func header(k, v string) func(*http.Request) {
	return func(r *http.Request) { r.Header.Set(k, v) }
}
func (f *webFixture) login() {
	f.t.Helper()
	ticket := header("X-NetEnv-Ticket", f.ticket)
	data := f.request("POST", "/api/v1/session", "", 200, ticket)
	var res struct{ Data struct{ Session string } }
	if err := json.Unmarshal([]byte(data), &res); err != nil || len(res.Data.Session) != 64 {
		f.t.Fatal("session exchange failed")
	}
	f.token = res.Data.Session
	f.request("POST", "/api/v1/session", "", 401, ticket)
}

const route = "/api/v1/environments"

func TestPanelSession(t *testing.T) {
	f := webTest(t)
	for _, path := range []string{"/", "/app.js", "/app.css", "/logo.svg"} {
		if b := f.request("GET", path, "", 200); len(b) == 0 || strings.Contains(b, f.ticket) {
			t.Fatal("bad embedded asset")
		}
	}
	f.request("GET", route, "", 401)
	f.request("POST", "/api/v1/session", "", 401)
	f.request("POST", "/api/v1/session", "", 403, header("Origin", "https://other.invalid"), header("X-NetEnv-Ticket", f.ticket))
	f.login()
	f.request("GET", route+"?session=should-not-work", "", 403)
	f.request("GET", route, "", 403, func(r *http.Request) { r.Host = "other.invalid" })
	f.request("GET", route, "", 403, header("Sec-Fetch-Site", "cross-site"))
	f.request("POST", route, `{"name":"a"}`, 403, header("Origin", ""))
	f.request("POST", route, `{"name":"a"}`, 403, header("Origin", "http://127.0.0.1:32000"))
	f.request("GET", route, "", 401, header("X-NetEnv-Session", "wrong"))
	if !strings.Contains(f.request("GET", route, "", 200), `"data":[]`) {
		t.Fatal("unexpected mutation")
	}
	f.expires = time.Now().Add(-1 * time.Minute)
	f.request("GET", route, "", 401)
}

func TestPanelImport(t *testing.T) {
	f := webTest(t)
	f.login()
	f.request("POST", route, `{"name":"a","program":"no"}`, 400)
	f.request("POST", route, `{"name":"-bad"}`, 400)
	f.request("POST", route, `{"name":"a"}`, 201)
	f.request("POST", route, `{"name":"a"}`, 409)
	url := route + "/a/network"
	file := header("Content-Type", "application/octet-stream")
	f.request("PUT", url, `{"path":"/tmp/local"}`, 400)
	f.request("PUT", url, strings.Repeat("x", network.MaxSize+1), 400, file)
	key := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{42}, 32))
	raw := "[Interface]\nPrivateKey=" + key + "\nAddress=10.8.0.2/32\n[Peer]\nPublicKey=" + key + "\nAllowedIPs=0.0.0.0/0\nEndpoint=1.1.1.1:51820\n"
	out := f.request("PUT", url, raw, 200, file)
	v, err := f.db.Get("a")
	if err != nil || v.Phase != store.Stopped {
		t.Fatal("missing imported profile")
	}
	out += f.request("PUT", url, raw+"PostUp="+key, 400, file)
	out += f.request("GET", route+"/a", "", 200)
	out += f.request("GET", route, "", 200)
	if strings.Contains(out, key) || strings.Contains(out, f.db.Root) || strings.Contains(out, "1.1.1.1") || strings.Contains(out, v.Config) {
		t.Fatal("profile data in panel response")
	}
	if current, err := f.db.Get("a"); err != nil || current != v {
		t.Fatal("bad upload replaced profile")
	}
	if _, err = os.Stat(f.db.ConfigFile(v)); err != nil {
		t.Fatal(err)
	}
	f.request("POST", route+"/a/desktop", `{"generation":0}`, 409)
	f.request("POST", route+"/a/password", `{"generation":0}`, 409)
	f.request("DELETE", route+"/a", `{"confirm":"wrong","plan":"wrong"}`, 409)
	f.request("POST", route+"/a/remove-preview", "", 200)
	if saved, err := f.db.Get("a"); err != nil || saved != v {
		t.Fatal("preview changed state")
	}
}

func TestPanelActions(t *testing.T) {
	f := webTest(t)
	f.login()
	f.request("POST", route, `{"name":"a"}`, 201)
	path := route + "/a/actions"
	retry := header("Idempotency-Key", store.ID())
	f.request("POST", path, `{"action":"start"}`, 400)
	f.request("POST", path, `{"action":"prepare"}`, 400, retry)
	f.request("POST", path, `{"action":"start","endpoint":"invalid"}`, 400, retry)
	submit := func() string {
		data := f.request("POST", path, `{"action":"start"}`, 202, retry)
		var result struct{ Data panelJob }
		if json.Unmarshal([]byte(data), &result) != nil || result.Data.ID == "" {
			t.Fatal("missing operation")
		}
		return result.Data.ID
	}
	id := submit()
	f.wg.Wait()
	if submit() != id {
		t.Fatal("duplicated a retry")
	}
	f.request("POST", path, `{"action":"stop"}`, 409, retry)
	job := f.request("GET", "/api/v1/operations/"+id, "", 200)
	if !strings.Contains(job, "STATE_CONFLICT") || !strings.Contains(job, `"done":true`) {
		t.Fatal("job missing terminal error")
	}
	f.request("GET", "/api/v1/operations/no-such-id", "", 404)
	f.request("POST", "/api/v1/quit", "", 200)
	f.request("GET", route, "", 401)
}

func TestPanelSubscription(t *testing.T) {
	f := webTest(t)
	f.login()
	list := "/api/v1/subscriptions"
	if got := f.request("GET", list, "", 200); !strings.Contains(got, `"nodes":[]`) {
		t.Fatal(got)
	}
	f.request("POST", list, `{"url":"http://plain.example.com/sub"}`, 400)
	f.request("POST", list, `{"url":"https://192.168.1.9/sub"}`, 400)
	f.request("PUT", list, `proxies: []`, 400)
	// A WireGuard profile is rejected with the format message, not a panic.
	f.request("POST", list, `[Interface]`, 400)
	file := header("Content-Type", "application/octet-stream")
	if b := f.request("POST", list, `{"url":"https://127.0.0.1/sub"}`, 400); !strings.Contains(b, "SUBSCRIPTION_URL") {
		t.Fatal("loopback subscription accepted", b)
	}
	// A new list is stored, so the same panel can choose from it right away.
	out := f.request("PUT", list, clashYAML, 200, file)
	for _, s := range []string{"secret-one", "secret-two", "8.8.4.4", "sg.example.org"} {
		if strings.Contains(out, s) {
			t.Fatal("preview leaked a node secret")
		}
	}
	var preview struct {
		Data struct {
			ID    string `json:"id"`
			Nodes []struct {
				Index int    `json:"index"`
				Name  string `json:"name"`
				Type  string `json:"type"`
			} `json:"nodes"`
			Saved   bool `json:"saved"`
			Skipped int  `json:"skipped"`
		} `json:"data"`
	}
	if json.Unmarshal([]byte(out), &preview) != nil || len(preview.Data.Nodes) != 2 || preview.Data.Skipped != 1 {
		t.Fatal("unexpected preview", out, preview.Data.Saved)
	}
	if got := f.request("GET", list, "", 200); !bytes.Contains([]byte(got), []byte(`"name":"JP-A"`)) || !bytes.Contains([]byte(got), []byte(`"saved":true`)) {
		t.Fatal("saved catalog not served from cache", got)
	}
	if preview.Data.Nodes[0].Name != "JP-A" || preview.Data.Nodes[1].Type != "trojan" {
		t.Fatal("nodes reordered")
	}
	// Choosing a node needs a live catalog id, and must not leak credentials.
	f.request("POST", route, `{"name":"a"}`, 201)
	choose := route + "/a/clash"
	f.request("PUT", choose, `{"index":0}`, 400)
	f.request("PUT", choose, `{"id":"stale","index":0}`, 400)
	// A saved list can be chosen from right away.
	body := f.request("PUT", choose, `{"id":"`+preview.Data.ID+`","index":1}`, 200)
	old := preview.Data.ID
	// Saving again issues a new id, so the replaced route cannot be selected again.
	saved := f.request("PUT", list, clashYAML, 200, file)
	if json.Unmarshal([]byte(saved), &preview) != nil || !preview.Data.Saved || preview.Data.ID == old {
		t.Fatal("catalog not saved", saved)
	}
	f.request("PUT", choose, `{"id":"`+old+`","index":0}`, 400)
	f.request("PUT", choose, `{"id":"`+preview.Data.ID+`"}`, 400)
	f.request("PUT", choose, `{"id":"`+preview.Data.ID+`","index":5}`, 400)
	body = f.request("PUT", choose, `{"id":"`+preview.Data.ID+`","index":1}`, 200)
	if !strings.Contains(body, `"node":"SG-B"`) || !strings.Contains(body, `"network":"clash"`) {
		t.Fatal(body)
	}
	v, err := f.db.Get("a")
	if err != nil || !v.IsClash() || !f.db.CheckConfig(v) {
		t.Fatal("node not stored")
	}
	// A reloaded panel reads the saved catalog so the choice still works out of order.
	cached := f.request("GET", list, "", 200)
	if !strings.Contains(cached, preview.Data.ID) || !strings.Contains(cached, "JP-A") {
		t.Fatal("catalog not restored from disk", cached)
	}
	out = f.request("PUT", choose, `{"id":"`+preview.Data.ID+`","index":0}`, 200)
	out += f.request("PUT", choose, `{"id":"`+preview.Data.ID+`","index":0}`, 200)
	for _, s := range []string{"secret-one", "secret-two", "8.8.4.4"} {
		if strings.Contains(out, s) {
			t.Fatal("status leaked a node secret")
		}
	}
	if x := f.request("GET", route+"/a", "", 200); !strings.Contains(x, "JP-A") {
		t.Fatal("status missing node", x)
	}
	if x := f.request("GET", route, "", 200); !strings.Contains(x, "JP-A") {
		t.Fatal("list missing node", x)
	}
	// A running environment must not silently change its route.
	v, _ = f.db.Get("a")
	v.Phase = store.Running
	if err = f.db.Save(&v); err != nil {
		t.Fatal(err)
	}
	f.request("PUT", choose, `{"id":"`+preview.Data.ID+`","index":1}`, 409)
	f.request("DELETE", list, "", 200)
	if got := f.request("GET", list, "", 200); !strings.Contains(got, `"nodes":[]`) || !strings.Contains(got, `"saved":false`) {
		t.Fatal(got)
	}
}

func TestPanelTUN(t *testing.T) {
	f := webTest(t)
	f.login()
	f.request("POST", route, `{"name":"a"}`, 201)
	path := route + "/a/prefs"
	f.request("PUT", path, `{"tun":true}`, 409)
	v, e := f.db.Get("a")
	if e != nil {
		t.Fatal(e)
	}
	c, e := network.ParseCatalog([]byte(clashYAML))
	if e != nil {
		t.Fatal(e)
	}
	if e = f.db.ImportNode(&v, c.Nodes[0]); e != nil {
		t.Fatal(e)
	}
	f.request("PUT", path, `{"tun":"yes"}`, 400)
	if x := f.request("PUT", path, `{"tun":true}`, 200); !strings.Contains(x, `"tun":true`) {
		t.Fatal(x)
	}
	f.request("PUT", path, `{"login":"on"}`, 200)
	v, e = f.db.Get("a")
	if e != nil || !v.Prefs.TUN || !v.Prefs.LoginOn() {
		t.Fatal("prefs did not persist", e)
	}
	if e = f.db.ImportNode(&v, c.Nodes[1]); e != nil || !v.Prefs.TUN {
		t.Fatal("lost TUN after change", e)
	}
	v.Phase = store.Running
	if e = f.db.Save(&v); e != nil {
		t.Fatal(e)
	}
	f.request("PUT", path, `{"tun":false}`, 409)
	v.Phase = store.Stopped
	if e = f.db.Save(&v); e != nil {
		t.Fatal(e)
	}
	f.request("PUT", path, `{"tun":false}`, 200)
	v, e = f.db.Get("a")
	if e != nil || v.Prefs.TUN || !v.Prefs.LoginOn() {
		t.Fatal("disable changed login", e)
	}
}

func TestPanelPrefsAndPolicy(t *testing.T) {
	f := webTest(t)
	f.login()
	f.request("POST", route, `{"name":"a"}`, 201)
	prefs := route + "/a/prefs"
	f.request("PUT", prefs, `{"login":"maybe"}`, 400)
	f.request("PUT", prefs, `{}`, 200)
	if x := f.request("PUT", prefs, `{"login":"on"}`, 200); !strings.Contains(x, `"login":"on"`) {
		t.Fatal(x)
	}
	if x := f.request("GET", route+"/a", "", 200); !strings.Contains(x, `"login":"on"`) {
		t.Fatal("status missing login", x)
	}
	// A running browser keeps the mode it was launched with.
	v, err := f.db.Get("a")
	if err != nil {
		t.Fatal(err)
	}
	v.Phase = store.Running
	if err = f.db.Save(&v); err != nil {
		t.Fatal(err)
	}
	f.request("PUT", prefs, `{"login":"off"}`, 409)
	// The search policy is written for the browser mount and holds no secret.
	path, err := f.db.PreferredSearch(v)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(raw, []byte("google.com/search")) || !bytes.Contains(raw, []byte(`"DefaultSearchProviderEnabled": true`)) {
		t.Fatal("policy is not Google", string(raw))
	}
	for _, secret := range []string{f.db.Root, "password", "token"} {
		if strings.Contains(strings.ToLower(string(raw)), secret) {
			t.Fatal("policy leaked", secret)
		}
	}
}

func TestPreviewSeparateFromSavedCatalog(t *testing.T) {
	f := webTest(t)
	f.login()
	const list = "/api/v1/subscriptions"
	file := header("Content-Type", "application/octet-stream")
	read := func(raw string, saved bool) string {
		t.Helper()
		var res struct {
			Data struct {
				ID    string
				Saved bool
				Nodes []nodeSummary
			}
		}
		if json.Unmarshal([]byte(raw), &res) != nil || res.Data.Saved != saved || len(res.Data.Nodes) != 2 || res.Data.ID == "" {
			t.Fatal("unexpected list state")
		}
		return res.Data.ID
	}
	f.request("POST", route, `{"name":"a"}`, 201)
	choose := route + "/a/clash"
	preview := read(f.request("POST", list, clashYAML, 200, file), false)
	f.request("PUT", choose, `{"id":"`+preview+`","index":1}`, 200)
	if c, e := f.db.ReadCatalog(); e != nil || len(c.Nodes) != 0 {
		t.Fatal("preview wrote other credentials")
	}
	saved := read(f.request("PUT", list, `{"id":"`+preview+`","previous":""}`, 200), true)
	// Another panel instance starts with no in-memory state.
	p := newPanel(t.Context(), f.db, "127.0.0.1:31001")
	defer p.quit()
	other := &webFixture{p, p.handler(), t, ""}
	other.login()
	if read(other.request("GET", list, "", 200), true) != saved {
		t.Fatal("restart lost saved catalog")
	}
	other.request("PUT", choose, `{"id":"`+saved+`","index":0}`, 200)
	fresh := read(f.request("POST", list, strings.ReplaceAll(clashYAML, "JP-A", "JP-C"), 200, file), false)
	if read(f.request("GET", list, "", 200), true) != saved {
		t.Fatal("preview replaced saved list")
	}
	newer := read(other.request("PUT", list, clashYAML, 200, file), true)
	f.request("PUT", list, `{"id":"`+fresh+`","previous":"`+saved+`"}`, 409)
	f.request("DELETE", list, `{"id":"`+saved+`"}`, 409)
	f.request("PUT", choose, `{"id":"`+saved+`","index":0}`, 400)
	if read(f.request("GET", list, "", 200), true) != newer {
		t.Fatal("stale catalog replaced another save")
	}
	if e := f.db.ForgetCatalog(); e != nil {
		t.Fatal(e)
	}
	if !strings.Contains(f.request("GET", list, "", 200), `"nodes":[]`) {
		t.Fatal("CLI clear not visible")
	}
}

func TestPanelTools(t *testing.T) {
	f := webTest(t)
	f.login()
	f.request("POST", route, `{"name":"example"}`, 201)
	f.request("POST", route+"/example/clone", `{"name":"copy"}`, 201)
	f.request("POST", route+"/example/clone", `{"name":"copy"}`, 409)
	f.request("GET", route+"/example/usage", "", 409)
	f.request("POST", "/api/v1/subscriptions/probe", `{"id":"wrong","index":0}`, 400)
	f.request("POST", "/api/v1/subscriptions", `{"id":"old","refresh":true}`, 409)
	if store.ProtectedStorage {
		cat, e := network.ParseCatalog([]byte(clashYAML))
		if e != nil {
			t.Fatal(e)
		}
		cat.Source = "https://provider.invalid/sub?secret=fixture-source"
		if e = f.db.SaveCatalog(cat, store.ID()); e != nil {
			t.Fatal(e)
		}
		b := f.request("GET", "/api/v1/subscriptions", "", 200)
		if strings.Contains(b, "fixture-source") || strings.Contains(b, "secret-one") || !strings.Contains(b, `"refreshable":true`) {
			t.Fatal("saved subscription disclosure")
		}
	}
}
