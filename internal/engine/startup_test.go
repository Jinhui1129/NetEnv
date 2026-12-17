package engine

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/moby/moby/client"

	"netenv/internal/network"
	"netenv/internal/store"
)

type fakeTransport func(*http.Request) (*http.Response, error)

func (f fakeTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

// No real HTTP calls. Simulate a pull stuck waiting for Docker's next update.
func TestCancelPullAndRetry(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	owner, e := store.Open(dir)
	if e != nil {
		t.Fatal(e)
	}
	defer owner.Close()
	other, e := store.Open(dir)
	if e != nil {
		t.Fatal(e)
	}
	defer other.Close()
	v, e := owner.Create("cancel-test")
	if e != nil {
		t.Fatal(e)
	}
	key := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{42}, 32))
	p, e := network.Parse([]byte("[Interface]\nAddress=10.1.1.1/32\nPrivateKey=" + key + "\n[Peer]\nPublicKey=" + key + "\nEndpoint=1.1.1.1:51820\nAllowedIPs=0.0.0.0/0\n"))
	if e != nil {
		t.Fatal(e)
	}
	if e = owner.Import(&v, p); e != nil {
		t.Fatal(e)
	}
	original := v.Config
	started := make(chan struct{})
	retry := false
	transport := fakeTransport(func(r *http.Request) (*http.Response, error) {
		resp := func(status int, b io.ReadCloser) (*http.Response, error) {
			return &http.Response{StatusCode: status, Status: http.StatusText(status), Header: http.Header{"Content-Type": {"application/json"}}, Body: b, Request: r}, nil
		}
		path := r.URL.Path
		switch {
		case strings.HasSuffix(path, "/images/create"):
			if retry {
				return resp(200, io.NopCloser(strings.NewReader("{\"errorDetail\":{\"message\":\"private-text\"}}")))
			}
			rd, wr := io.Pipe()
			go func() {
				defer wr.Close()
				fmt.Fprintln(wr, "{\"id\":\"sensitive-id\",\"status\":\"Downloading\",\"progressDetail\":{\"current\":1048576,\"total\":2097152}}")
				close(started)
				<-r.Context().Done()
			}()
			return resp(200, rd)
		case strings.Contains(path, "/images/") && strings.Contains(path, "chromium"):
			return resp(404, io.NopCloser(strings.NewReader("{\"message\":\"absent\"}")))
		case strings.Contains(path, "/images/"):
			return resp(200, io.NopCloser(strings.NewReader("{}")))
		default:
			t.Errorf("unexpected resource operation: %s", path)
			return nil, errors.New("unexpected request")
		}
	})
	c, e := client.New(client.WithAPIVersion("1.54"), client.WithHTTPClient(&http.Client{Transport: transport}))
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	s := Engine{db: owner, c: c, ID: "example-engine"}
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	var log bytes.Buffer
	result := make(chan error, 1)
	go func() { result <- s.Start(ctx, &v, &log) }()
	select {
	case <-started:
	case e := <-result:
		t.Fatalf("unexpected startup exit %v", e)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	current, e := other.Get("cancel-test")
	if e != nil {
		t.Fatal(e)
	}
	if current.Stage != "IMAGES" || current.Phase != store.Starting {
		t.Fatal("download not visible")
	}
	if e = other.RequestStop(current); e != nil {
		t.Fatal(e)
	}
	select {
	case e = <-result:
		if !errors.Is(e, context.Canceled) {
			t.Fatal(e)
		}
	case <-ctx.Done():
		t.Fatal("pull did not cancel")
	}
	if !strings.Contains(log.String(), "1.0 MiB") || strings.Contains(log.String(), "sensitive-id") {
		t.Fatal("bad download progress")
	}
	if v.Phase != store.Stopped || v.Failure != "CANCELLED" || v.Config != original || v.Stage != "" {
		t.Fatal("wrong rollback state")
	}
	retry = true
	if e = s.Start(ctx, &v, &log); !errors.Is(e, ImageFailed) {
		t.Fatalf("retry should reach pull, got %v", e)
	}
	if strings.Contains(log.String(), "private-text") || v.Generation != 2 || v.Phase != store.Stopped || v.Failure != "IMAGE_PULL_FAILED" {
		t.Fatal("failed pull not retryable")
	}
}
