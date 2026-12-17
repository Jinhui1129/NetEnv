//go:build integration

package engine

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/moby/moby/client"
	"netenv/internal/store"
)

// This test is opt-in, even in integration builds. Never open the user's DB,
// run their environments, or emit addresses, node names, config or credentials.
func TestPublicPair(t *testing.T) {
	home := os.Getenv("NETENV_TEST_CATALOG_HOME")
	pair := strings.Split(os.Getenv("NETENV_TEST_PAIR"), ",")
	if home == "" || len(pair) != 2 || os.Getenv("NETENV_TEST_PUBLIC") != "yes" {
		t.Skip("explicit public test consent and two indices required")
	}
	c, err := (&store.DB{Root: home}).ReadCatalog()
	if err != nil {
		t.Fatal("cannot read test catalog")
	}
	db, err := store.Open(filepath.Join(t.TempDir(), "pair"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	s, err := Connect(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var envs [2]store.Env
	for i, raw := range pair {
		index, e := strconv.Atoi(raw)
		if e != nil || index < 0 || index >= len(c.Nodes) || pair[0] == pair[1] {
			t.Fatal("invalid index")
		}
		if i == 0 {
			probe, bad := s.TestNode(ctx, c.Nodes[index])
			if bad != nil {
				t.Errorf("node probe failed %v", bad)
			} else {
				t.Logf("node probe region=%s, latency=%vms", probe["country"], probe["latency_ms"])
			}
		}
		v := &envs[i]
		*v, e = db.Create("check-" + strconv.Itoa(i))
		if e != nil {
			t.Fatal(e)
		}
		v.Prefs.Login = store.LoginOn
		if e = db.ImportNode(v, c.Nodes[index]); e != nil {
			t.Fatal("test node import failed")
		}
		defer func() {
			cleanup, stop := context.WithTimeout(context.Background(), 65*time.Second)
			defer stop()
			if v.Engine != "" && v.Operation != "" {
				if e := s.Clean(cleanup, *v); e != nil {
					t.Error("cleanup", e)
					return
				}
			}
			if v.Volume != "" {
				if e := s.volume(cleanup, *v, false, true); e != nil {
					t.Error("volume", e)
				}
			}
		}()
		if e = s.Start(ctx, v, io.Discard); e != nil {
			t.Fatalf("temporary environment %d failed %v", i, e)
		}
		t.Logf("temporary environment %d running", i)
	}
	target := TraceURL
	var exits [2]string
	for i, v := range envs {
		x, e := s.Check(ctx, v, target, false)
		if e != nil {
			diag, _ := s.exec(ctx, v.Runtime.Browser, "1000", "sh", "-c", `curl --disable --silent --max-time 12 --proxy http://127.0.0.1:17890 --noproxy "" -o /dev/null --write-out "%{http_code},%{exitcode}" https://www.cloudflare.com/cdn-cgi/trace; true`)
			t.Errorf("environment %d HTTPS failed %v %v", i, e, diag)
			continue
		}
		exits[i] = x["exit_ip"].(string)
		t.Logf("environment %d HTTPS ok, region=%v, IPv6 exit=%v", i, x["country"], strings.Contains(exits[i], ":"))
	}
	u, _ := parseURL(target)
	h, e := hostProbe(ctx, u)
	if e != nil {
		t.Error("host HTTPS failed")
	} else if exits[0] != "" && exits[1] != "" {
		if exits[0] == exits[1] || exits[0] == h.IP || exits[1] == h.IP {
			t.Error("three distinct exits required for this test; review provider routing and host tunnel")
		}
		t.Logf("host region=%s, A != B: %v, A != host: %v, B != host: %v", h.Country, exits[0] != exits[1], exits[0] != h.IP, exits[1] != h.IP)
	}
	a, b := envs[0], envs[1]
	usage, e := s.Usage(ctx, b)
	if e != nil || usage.Memory == 0 || usage.RX == 0 || usage.TX == 0 {
		t.Error("stats unavailable", e, usage)
	} else {
		t.Log("verified memory and traffic", usage)
	}
	checkIsolation := func() {
		const script = `import socket
for family,host,port in [(socket.AF_INET6,'2606:4700:4700::1111',443),(socket.AF_INET,'1.1.1.1',53)]:
 s=socket.socket(family,socket.SOCK_STREAM)
 s.settimeout(1)
 if s.connect_ex((host,port))==0: print("unexpected TCP",family)
 s.close()
for target in ['127.0.0.11','1.1.1.1']:
 s=socket.socket(socket.AF_INET,socket.SOCK_DGRAM)
 s.settimeout(1)
 try:
  s.sendto(bytes.fromhex('ab0101000001000000000000076578616d706c6503636f6d0000010001'),(target,53))
  s.recv(2048)
  print("unexpected DNS",target)
 except OSError: pass
 s.close()
print("blocked")`
		out, e := s.exec(ctx, a.Runtime.Browser, "1000", "python3", "-c", script)
		if e != nil || out != "blocked" {
			t.Error("DNS/IPv6 isolation check failed", out, e)
		} else {
			t.Log("direct IPv6 and DNS checks blocked")
		}
	}
	checkIsolation()
	if _, e = s.c.ContainerRemove(ctx, a.Runtime.VPN, client.ContainerRemoveOptions{Force: true, RemoveVolumes: true}); e != nil {
		t.Fatal("failed to interrupt A")
	}
	checkIsolation()
	if _, e = s.appProbe(ctx, a, u); e == nil {
		t.Error("A reached public service after disruption")
	}
	if _, e = s.guardOK(ctx, a); e != nil {
		t.Error("A lost guard")
	}
	if _, e = s.exec(ctx, a.Runtime.Browser, "1000", "curl", "--disable", "--silent", "--max-time", "3", "--noproxy", "*", "https://1.1.1.1/cdn-cgi/trace"); e == nil {
		t.Error("A direct traffic allowed")
	}
	if _, e = s.Check(ctx, b, target, false); e != nil {
		t.Error("B unavailable after disruption")
	} else {
		t.Log("B still online after A interrupted")
	}
}
