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

func TestWorkflow(t *testing.T) {
	root := t.TempDir()
	t.Setenv("NETENV_HOME", filepath.Join(root, "home"))
	t.Setenv("DOCKER_HOST", "tcp://remote.invalid:2375")
	t.Setenv("DOCKER_CONTEXT", "")
	key := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{37}, 32))
	config := filepath.Join(root, "user.conf")
	raw := "[Interface]\nPrivateKey=" + key + "\nAddress=10.1.1.1/32\n[Peer]\nPublicKey=" + key + "\nEndpoint=1.1.1.1:51820\nAllowedIPs=0.0.0.0/0\n"
	check := func(code int, args ...string) map[string]any {
		t.Helper()
		var out, logs bytes.Buffer
		rc := run(append(args, "--json"), &out, &logs)
		if strings.Contains(out.String()+logs.String(), key) || strings.Contains(out.String(), root) {
			t.Fatal("private data in result")
		}
		if rc != code {
			t.Fatalf("%s: got %d %s", args[0], rc, out.String())
		}
		var res map[string]any
		if e := json.Unmarshal(out.Bytes(), &res); e != nil || res["ok"] != (rc == 0) {
			t.Fatal("invalid response", e)
		}
		row, _ := res["data"].(map[string]any)
		return row
	}
	check(3, "doctor")
	check(3, "prepare")
	check(2, "prepare", "unexpected")
	check(2, "create", "../bad")
	check(0, "create", "a")
	check(2, "recover", "a", "--force")
	check(2, "recover", "a", "--dry-run", "extra")
	check(4, "recover", "absent")
	if x := check(0, "recover", "a", "--dry-run"); x["preview"] != true || x["recovery"] != "NONE" {
		t.Fatal("unexpected preview", x)
	}
	check(4, "create", "a")
	check(4, "start", "a")
	if e := os.WriteFile(config, []byte(raw), 0600); e != nil {
		t.Fatal(e)
	}
	check(0, "network", "import", "a", config)
	if x := check(0, "recover", "a"); x["state"] != "STOPPED" || x["recovery"] != "NONE" {
		t.Fatal("offline recovery changed stopped environment", x)
	}
	if e := os.WriteFile(config, []byte(raw+"PostUp="+key), 0600); e != nil {
		t.Fatal(e)
	}
	check(2, "network", "import", "a", config)
	if check(0, "status", "a")["state"] != "STOPPED" {
		t.Fatal("lost config")
	}
	check(3, "start", "a")
	check(0, "stop", "a")
	check(0, "list")
	check(0, "diagnose", "a")
	check(2, "open", "a", "--show-password")
	check(4, "check", "a", "--endpoint", "https://example.org/ip")
	plan := check(0, "remove", "a")["plan"].(string)
	check(4, "remove", "a", "--purge", "--confirm", "x", "--plan", plan)
	check(0, "remove", "a", "--purge", "--confirm", "a", "--plan", plan)
	check(4, "status", "a")
	check(0, "create", "a")
	check(4, "remove", "a", "--purge", "--confirm", "a", "--plan", plan)
	if _, err := os.Stat(config); err != nil {
		t.Fatal("removed user file")
	}
}
