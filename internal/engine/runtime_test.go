package engine

import (
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
	"netenv/internal/store"
	"testing"
)

func TestTUNPermissions(t *testing.T) {
	for _, enabled := range []bool{true, false} {
		cfg, h := mihomoTemplate("container:guard", enabled)
		g := gatewayPlan{useTUN: enabled}
		if cfg.User != "65532:65532" || h.Privileged || len(h.CapAdd) != 0 || len(h.CapDrop) != 1 || h.CapDrop[0] != "ALL" {
			t.Fatal("unexpected proxy privileges")
		}
		for _, host := range []*container.HostConfig{h, g.guardHost("fixture")} {
			if (len(host.Devices) > 0) != enabled || enabled && (len(host.Devices) != 1 || host.Devices[0].PathOnHost != "/dev/net/tun") {
				t.Fatal("unexpected device mapping")
			}
		}
	}
}

func TestBoundary(t *testing.T) {
	for _, raw := range []string{"https://user:password@site.test", "https://127.0.0.1/", "https://[::1]/", "https://169.254.169.254/", "https://10.0.0.1/", "http://site.test", "https://site.test:22", "https://site.test/?token=x"} {
		if _, e := parseURL(raw); e == nil {
			t.Error(raw)
		}
	}
	if _, e := parseURL("https://check.example.org/ip"); e != nil {
		t.Fatal(e)
	}
	if _, e := validResponse("1.1.1.1\n"); e != nil {
		t.Fatal(e)
	}
	if _, e := validResponse("1.1.1.1 8.8.8.8"); e == nil {
		t.Fatal("not an IP")
	}
	for _, raw := range []string{"tcp://localhost:2375", "ssh://me@host", "npipe:////remote/pipe/docker_engine"} {
		if localEndpoint(raw, "windows") || localEndpoint(raw, "linux") {
			t.Fatal("remote engine accepted")
		}
	}
	if !localEndpoint("npipe:////./pipe/dockerDesktopLinuxEngine", "windows") || !localEndpoint("unix:///var/run/docker.sock", "linux") {
		t.Fatal("local engine rejected")
	}
	if !resolverOK("# DNS\nnameserver 127.0.0.1\n") || resolverOK("nameserver 127.0.0.1\nnameserver 127.0.0.11") || resolverOK("") {
		t.Fatal("unsafe DNS")
	}
	ports := network.PortMap{port: {{HostIP: loopback, HostPort: "41000"}}}
	x := container.InspectResponse{NetworkSettings: &container.NetworkSettings{Ports: ports}}
	if u, e := endpoint(x); e != nil || u != "https://127.0.0.1:41000/" {
		t.Fatal(u, e)
	}
	ports[port] = []network.PortBinding{{HostPort: "3001"}}
	if _, e := endpoint(x); e == nil {
		t.Fatal("wildcard binding accepted")
	}
}
func TestOwnership(t *testing.T) {
	s := &Engine{ID: "one", db: &store.DB{Install: "local"}}
	v := store.Env{ID: "env", Volume: "data", Engine: "one", Operation: "op", Generation: 1}
	l := s.labels(v, "vpn")
	if !s.owns(v, "vpn", l) {
		t.Fatal("missing ownership")
	}
	if s.owns(v, "browser", l) {
		t.Fatal("role mismatch")
	}
	profile := s.labels(v, "profile")
	v.Generation++
	if s.owns(v, "vpn", l) || !s.owns(v, "profile", profile) {
		t.Fatal("generation mismatch")
	}
	s.ID = "other"
	if s.owns(v, "profile", profile) {
		t.Fatal("foreign engine accepted")
	}
}

func TestTraceValidation(t *testing.T) {
	u, _ := parseURL(TraceURL)
	x, e := decodeExit(u, "ip=8.8.8.8\nloc=JP\n")
	if e != nil || x.IP != "8.8.8.8" || x.Country != "JP" {
		t.Fatal("trace parse")
	}
	for _, raw := range []string{"loc=JP", "ip=10.1.1.1", "ip=8.8.8.8\nip=1.1.1.1", "ip=1.1.1.1\nloc=malformed"} {
		if _, e := decodeExit(u, raw); e == nil {
			t.Fatal("bad trace accepted")
		}
	}
	v6, e := decodeExit(u, "ip=2606:4700:4700::1111\nloc=SG")
	if e != nil || v6.Country != "SG" {
		t.Fatal("valid remote IPv6 exit incorrectly rejected")
	}
	for _, ip := range []string{"::1", "fd00::1", "fe80::1", "2001:db8::2", "::ffff:127.0.0.1"} {
		if _, e := decodeExit(u, "ip="+ip); e == nil {
			t.Fatal("non-public IPv6 accepted")
		}
	}
	u, _ = parseURL("https://test.example.com/")
	if _, e := decodeExit(u, "ip=8.8.8.8\nloc=JP"); e == nil {
		t.Fatal("custom probe must stay strict")
	}
}
