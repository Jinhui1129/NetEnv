//go:build integration

package engine

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
	"netenv/internal/store"
)

// TestHandshakeAttempt does not connect to a real VPN. A local UDP sink records
// the size of the first WireGuard packet. It never sends a handshake response.
func TestHandshakeAttempt(t *testing.T) {
	root := filepath.Join(t.TempDir(), "home")
	db, e := store.Open(root)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	s, e := Connect(ctx, db)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	v := store.Env{ID: store.ID(), Engine: s.ID, Operation: store.ID(), Generation: 1, Config: store.ID()}
	net, e := s.bridge(ctx, v)
	if e != nil {
		t.Fatal(e)
	}
	defer func() {
		c, cancel := context.WithTimeout(context.Background(), 40*time.Second)
		defer cancel()
		if e := s.Clean(c, v); e != nil {
			t.Error(e)
		}
	}()
	useInit := true
	peer, e := s.launch(ctx, v, "browser", &container.Config{
		Image: Guard, Entrypoint: []string{"sh", "-c"}, Cmd: []string{"nc -u -l -p 51820 > /tmp/message; sleep infinity"},
		Healthcheck: &container.HealthConfig{Test: []string{"NONE"}},
	}, &container.HostConfig{NetworkMode: container.NetworkMode(net), Init: &useInit, CapDrop: []string{"ALL"}})
	if e != nil {
		t.Fatal(e)
	}
	other, e := s.inspect(ctx, v, "browser")
	if e != nil {
		t.Fatal(e)
	}
	addr := other.NetworkSettings.Networks[name(v, "bridge")].IPAddress.String()
	priv, e := ecdh.X25519().GenerateKey(rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	remote, e := ecdh.X25519().GenerateKey(rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	conf := fmt.Sprintf("[Interface]\nPrivateKey = %s\nAddress = 10.119.0.3/32\n[Peer]\nPublicKey = %s\nEndpoint = %s:51820\nAllowedIPs = 0.0.0.0/0\nPersistentKeepalive = 5\n",
		base64.StdEncoding.EncodeToString(priv.Bytes()), base64.StdEncoding.EncodeToString(remote.PublicKey().Bytes()), addr)
	file := db.ConfigFile(v)
	if e = os.WriteFile(file, []byte(conf), 0600); e != nil {
		t.Fatal(e)
	}
	g, e := s.launch(ctx, v, "guard", guardConfig("install", addr, "51820"), guardHost(net))
	if e != nil {
		t.Fatal(e)
	}
	if e = waitGuard(ctx, s, v); e != nil {
		t.Fatal(e)
	}
	cfg, h := vpnTemplate(container.NetworkMode("container:"+g), file)
	id, e := s.launch(ctx, v, "vpn", cfg, h)
	if e != nil {
		t.Fatal(e)
	}
	c, stop := context.WithTimeout(ctx, 17*time.Second)
	defer stop()
	if e = wait(c, func() bool {
		_, e := s.exec(c, peer, "", "sh", "-c", "test $(wc -c < /tmp/message) -ge 148")
		return e == nil
	}); e != nil {
		t.Fatal("no WireGuard initiation observed")
	}
	if _, e = s.guardOK(ctx, v); e != nil {
		t.Fatal("policy changed after VPN launch", e)
	}
	if e = s.vpnOK(ctx, v, g); e == nil {
		t.Fatal("handshake attempt mistaken for connectivity")
	}
	if _, e = s.c.ContainerRemove(ctx, id, client.ContainerRemoveOptions{Force: true, RemoveVolumes: true}); e != nil {
		t.Fatal(e)
	}
	if _, e = s.guardOK(ctx, v); e != nil {
		t.Fatal("policy lost on VPN exit", e)
	}
}
