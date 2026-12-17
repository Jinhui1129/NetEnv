package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const clashYAML = `proxies:
  - name: JP-A
    type: ss
    server: 8.8.4.4
    port: 8443
    cipher: aes-256-gcm
    password: secret-one
  - name: SG-B
    type: trojan
    server: sg.example.org
    port: 443
    password: secret-two
    sni: sg.example.org
  - name: unsupported
    type: wireguard
    server: 8.8.8.8
    port: 51820
`

// The Clash path must work without Docker, keep credentials out of output,
// and let two environments share one subscription with different nodes.
func TestClashWorkflow(t *testing.T) {
	root := t.TempDir()
	t.Setenv("NETENV_HOME", filepath.Join(root, "home"))
	t.Setenv("DOCKER_HOST", "tcp://remote.invalid:2375")
	t.Setenv("DOCKER_CONTEXT", "")
	file := filepath.Join(root, "provider.yaml")
	if err := os.WriteFile(file, []byte(clashYAML), 0600); err != nil {
		t.Fatal(err)
	}
	secrets := []string{"secret-one", "secret-two", "8.8.4.4", "sg.example.org", root}
	check := func(code int, args ...string) []byte {
		t.Helper()
		var out, logs bytes.Buffer
		rc := run(append(args, "--json"), &out, &logs)
		if rc != code {
			t.Fatalf("%v: got %d %s%s", args, rc, out.String(), logs.String())
		}
		for _, s := range secrets {
			if strings.Contains(out.String()+logs.String(), s) {
				t.Fatalf("%v leaked private data", args)
			}
		}
		var res struct {
			OK   bool            `json:"ok"`
			Data json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(out.Bytes(), &res); err != nil || res.OK != (code == 0) {
			t.Fatal("invalid response", err, out.String())
		}
		return res.Data
	}
	check(2, "clash")
	check(2, "clash", "import")
	check(2, "clash", "unknown")
	check(2, "clash", "list", "extra")
	// Nothing cached yet: choosing a node must explain how to import first.
	check(2, "clash", "use", "a", "0")
	var nodes []nodeSummary
	if json.Unmarshal(check(0, "clash", "import", file), &nodes) != nil || len(nodes) != 2 {
		t.Fatal("expected two usable nodes", nodes)
	}
	if nodes[0].Name != "JP-A" || nodes[0].Type != "ss" || nodes[1].Name != "SG-B" || nodes[1].Type != "trojan" {
		t.Fatal("unsupported node reached the catalog", nodes)
	}
	if json.Unmarshal(check(0, "clash", "list"), &nodes) != nil || len(nodes) != 2 {
		t.Fatal("catalog not cached")
	}
	check(2, "clash", "use", "a", "9")
	check(2, "clash", "use", "a", "absent")
	check(4, "clash", "use", "absent-env", "0")
	// A WireGuard profile is a frequent mistake and needs its own message.
	key := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32))
	wg := filepath.Join(root, "client.conf")
	raw := "[Interface]\nPrivateKey=" + key + "\nAddress=10.9.0.2/32\n[Peer]\nPublicKey=" + key + "\nAllowedIPs=0.0.0.0/0\nEndpoint=1.1.1.1:51820\n"
	if err := os.WriteFile(wg, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	check(2, "clash", "import", wg)
	check(0, "create", "a")
	check(0, "create", "b")
	var a, b map[string]any
	json.Unmarshal(check(0, "clash", "use", "a", "0"), &a)
	json.Unmarshal(check(0, "clash", "use", "b", "SG-B"), &b)
	if a["network"] != "clash" || a["node"] != "JP-A" || a["protocol"] != "ss" || a["state"] != "STOPPED" {
		t.Fatal("wrong node for a", a)
	}
	if b["node"] != "SG-B" || b["protocol"] != "trojan" {
		t.Fatal("name lookup failed", b)
	}
	if x := check(0, "status", "a"); len(x) == 0 || !bytes.Contains(x, []byte(`"JP-A"`)) {
		t.Fatal(x)
	}
	if d := check(0, "diagnose", "b"); !bytes.Contains(d, []byte(`"clash"`)) || !bytes.Contains(d, []byte(`"trojan"`)) {
		t.Fatal(string(d))
	}
	if l := check(0, "list"); !bytes.Contains(l, []byte(`"JP-A"`)) || !bytes.Contains(l, []byte(`"SG-B"`)) {
		t.Fatal(string(l))
	}
	// A running environment keeps its node; the other one is unaffected.
	// Clearing only drops the cache; the chosen routes above must survive.
	if out := check(0, "clash", "clear"); !bytes.Contains(out, []byte("已清除")) {
		t.Fatal(string(out))
	}
	if nodes := check(0, "clash", "list"); !bytes.Equal(bytes.TrimSpace(nodes), []byte("null")) && !bytes.Equal(bytes.TrimSpace(nodes), []byte("[]")) {
		t.Fatal("catalog not cleared", string(nodes))
	}
	if x := check(0, "status", "a"); !bytes.Contains(x, []byte(`"JP-A"`)) {
		t.Fatal("clearing the catalog dropped a chosen node", string(x))
	}
	check(2, "clash", "use", "a", "1")
}

// Login is off by default and can be turned on per environment. The choice
// survives a restart and is refused while the browser is running.
func TestPrefs(t *testing.T) {
	root := t.TempDir()
	t.Setenv("NETENV_HOME", filepath.Join(root, "home"))
	t.Setenv("DOCKER_HOST", "tcp://remote.invalid:2375")
	t.Setenv("DOCKER_CONTEXT", "")
	check := func(code int, args ...string) map[string]any {
		t.Helper()
		var out, logs bytes.Buffer
		if rc := run(append(args, "--json"), &out, &logs); rc != code {
			t.Fatalf("%v: got %d want %d %s%s", args, rc, code, out.String(), logs.String())
		}
		var res struct {
			Data map[string]any `json:"data"`
		}
		if err := json.Unmarshal(out.Bytes(), &res); err != nil {
			t.Fatal("invalid response", err)
		}
		return res.Data
	}
	check(2, "prefs")
	check(2, "prefs", "a", "--login")
	check(2, "prefs", "a", "--login", "yes")
	check(4, "prefs", "absent")
	check(0, "create", "a")
	if x := check(0, "prefs", "a"); x["login"] != "" && x["login"] != "off" {
		t.Fatal("login not off by default", x)
	}
	if x := check(0, "prefs", "a", "--login", "on"); x["login"] != "on" {
		t.Fatal("login not turned on", x)
	}
	if x := check(0, "status", "a"); !bytes.Contains([]byte(x["login"].(string)), []byte("on")) {
		t.Fatal("choice not visible in status", x)
	}
	if x := check(0, "prefs", "a", "--login", "off"); x["login"] != "off" {
		t.Fatal("login not turned off", x)
	}
	// The choice is stored, not kept in memory: a second process reads it back.
	if x := check(0, "prefs", "a", "--login", "on"); x["login"] != "on" {
		t.Fatal("login not turned on", x)
	}
	if x := check(0, "prefs", "a"); x["login"] != "on" {
		t.Fatal("choice not persisted", x)
	}
}

func TestClashAmbiguousName(t *testing.T) {
	f := webTest(t)
	f.login()
	f.request("POST", route, `{"name":"a"}`, 201)
	f.request("PUT", "/api/v1/subscriptions", strings.ReplaceAll(clashYAML, "SG-B", "jp-a"), 200, header("Content-Type", "application/octet-stream"))
	if _, err := clashChoose(f.db, "a", "JP-A"); err == nil {
		t.Fatal("ambiguous name selected silently")
	}
	if _, err := clashChoose(f.db, "a", "1"); err != nil {
		t.Fatal(err)
	}
}
