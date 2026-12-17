//go:build integration

package engine

import (
	"context"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
	"netenv/internal/store"
)

// Test the production desktop and its managed profile with a tiny loopback
// website. The offline guard permits no usable connection outside the fixture.
func TestProfileRoundTrip(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "profiles"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 180*time.Second)
	defer cancel()
	s, err := Connect(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	makeProfile := func() store.Env {
		v := store.Env{Name: "profile-test", ID: store.ID(), Engine: s.ID, Generation: 1, Operation: store.ID(), Volume: store.ID(), Identity: "clash:fixture"}
		if e := s.volume(ctx, v, true, false); e != nil {
			t.Fatal(e)
		}
		return v
	}
	a, b := makeProfile(), makeProfile()
	defer func() {
		for _, v := range []store.Env{a, b} {
			if e := s.volume(context.Background(), v, false, true); e != nil {
				t.Error(e)
			}
		}
	}()
	run := func(v store.Env, action, want string) {
		t.Helper()
		net, err := s.bridge(ctx, v)
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			c, cancel := context.WithTimeout(context.Background(), 50*time.Second)
			defer cancel()
			if e := s.Clean(c, v); e != nil {
				t.Error(e)
			}
		}()
		g, err := s.launch(ctx, v, "guard", guardConfig("install", "192.0.2.1", "51820"), guardHost(net))
		if err != nil || waitGuard(ctx, s, v) != nil || !s.pinNamespaceResolver(ctx, g) {
			t.Fatal("guard")
		}
		app, h := s.browserTemplate(v, container.NetworkMode("container:"+g))
		id, err := s.launch(ctx, v, "browser", app, h)
		if err != nil {
			t.Fatal(err)
		}
		guard, err := s.guardOK(ctx, v)
		if err != nil {
			t.Fatal(err)
		}
		url, err := endpoint(guard)
		if err != nil {
			t.Fatal(err)
		}
		d, end := context.WithTimeout(ctx, 48*time.Second)
		defer end()
		if wait(d, func() bool { _, e := s.desktop(d, v, g, url); return e == nil }) != nil {
			t.Fatal("desktop")
		}
		call := func(script string) (string, error) {
			return s.exec(d, id, "1000", "sh", "-ec", `export HOME=/config DISPLAY=:0; `+script)
		}
		if wait(d, func() bool { _, e := call("xdotool search --onlyvisible --class chromium"); return e == nil }) != nil {
			x, _ := s.exec(ctx, id, "0", "sh", "-c", "ls /tmp/.X11-unix; ps -eo uid,comm|grep chromium|head")
			t.Fatal("no X window", x)
		}
		// A persistent mock login and local storage survive a full container replacement.
		start := `mkdir -p /tmp/site; cd /tmp/site; cat > index.html <<'EOF'
<title>checking</title>
<script>
if(location.hash==='#write'){
 document.cookie='mocklogin=ok; Max-Age=3600; SameSite=Strict';
 localStorage.fixture='ok';
}
const state=document.cookie.includes('mocklogin=ok')&&localStorage.fixture==='ok'?'present':(!document.cookie&&!localStorage.fixture?'empty':(document.cookie?'cookie-only':'storage-only'));
const pc=new RTCPeerConnection({iceServers:[]});
pc.createDataChannel('test');
let candidates=0;
pc.onicecandidate=e=>{if(e.candidate)candidates++};
pc.createOffer().then(o=>pc.setLocalDescription(o)).then(()=>setTimeout(()=>{document.title='NetEnv-'+state+'-ice-'+candidates;pc.close()},1600));
</script>
EOF
setsid python3 -m http.server 18971 --bind 127.0.0.1 </dev/null >/dev/null 2>&1 &
sleep 1
curl --silent --fail http://127.0.0.1:18971/ >/dev/null
/usr/bin/wrapped-chromium 'http://127.0.0.1:18971/#` + action + `'
sleep 3
xdotool search --onlyvisible --class chromium getwindowname %@`
		if first, e := call(start); e != nil {
			t.Fatal("fixture navigation failed")
		} else {
			t.Logf("initial: %.140s", first)
		}
		var title string
		if wait(d, func() bool {
			title, _ = call("xdotool search --onlyvisible --class chromium getwindowname %@")
			return strings.Contains(title, "NetEnv-")
		}) != nil {
			t.Fatalf("fixture title missing: %.90s", title)
		}
		if !strings.Contains(title, "NetEnv-"+want+"-ice-0") {
			t.Fatalf("storage/RTC mismatch: %.90s", title)
		}
		t.Log(action, want, "no local ICE candidates")
		if action == "write" {
			if _, e := call("xdotool search --onlyvisible --name NetEnv- windowfocus; xdotool key ctrl+d; sleep 1; xdotool key Return; sleep 3"); e != nil {
				t.Fatal("bookmark")
			}
		}
		_, book := call("grep -q '127.0.0.1:18971' /config/.config/chromium/Default/Bookmarks")
		if (book == nil) != (want == "present") {
			t.Fatal("bookmark isolation", action)
		}
		// Leave the real browser running. Cleanup must flush pending writes
		// without relying on a manual close in the desktop.
	}
	run(a, "write", "present")
	run(b, "check", "empty")
	a.Operation = store.ID()
	a.Generation++
	run(a, "check", "present")
}

func TestEmbeddedGuardBuild(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "builder"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 150*time.Second)
	defer cancel()
	s, err := Connect(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	tag := "netenv-guard:test-" + store.ID()
	if e := s.buildGuard(ctx, io.Discard, tag); e != nil {
		t.Fatal(e)
	}
	if _, e := s.c.ImageRemove(ctx, tag, client.ImageRemoveOptions{PruneChildren: false}); e != nil {
		t.Error(e)
	}
}
