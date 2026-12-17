package network

import (
	"encoding/base64"
	"fmt"
	"strings"
	"testing"
)

func testConfig() string {
	key := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("A", 32)))
	return "[Interface]\nAddress=10.7.0.3/32\nPrivateKey=" + key + "\n[Peer]\nPublicKey=" + key + "\nEndpoint=8.8.8.8:51820\nAllowedIPs=0.0.0.0/0\n"
}
func TestRoundtrip(t *testing.T) {
	v := testConfig() + "PersistentKeepalive=25\n# ignore\n"
	p, e := Parse([]byte("\ufeff" + strings.ReplaceAll(v, "\n", "\r\n")))
	if e != nil {
		t.Fatal(e)
	}
	q, e := Parse([]byte(p.INI()))
	if e != nil || p != q || len(p.Identity) != 64 || strings.Contains(p.INI(), "ignore") {
		t.Fatal("normalization failure")
	}
	if strings.Contains(fmt.Sprintf("%+v %#v", p, p), "QUFB") {
		t.Fatal("secret leaked")
	}
}
func TestInvalidProfiles(t *testing.T) {
	v := testConfig()
	for _, s := range []string{
		v + "PrivateKey=oops", v + "[Peer]\n", v + "AllowedIPs=0.0.0.0/0", v + "PersistentKeepalive=65536",
		"secret-value", v + "secret-value=123", v + "PostUp=secret-value",
		strings.Replace(v, "Address=", "PreUp=secret-value\nAddress=", 1),
		strings.Replace(v, "8.8.8.8", "::1", 1), strings.Replace(v, "8.8.8.8", "localhost", 1),
		strings.Replace(v, "10.7.0.3/32", "10.7.0.3/32,::/0", 1),
		strings.Replace(v, "0.0.0.0/0", "10.0.0.0/8", 1), strings.Replace(v, "51820", "0", 1),
		strings.Replace(v, "QUFB", "secret-value", 1), strings.Repeat("a", MaxSize+1),
	} {
		_, err := Parse([]byte(s))
		if err == nil || strings.Contains(err.Error(), "secret-value") || strings.Contains(err.Error(), "QUFB") {
			t.Fatalf("unsafe result %v", err)
		}
	}
	for _, bad := range strings.Fields("0.0.0.0 127.0.0.1 169.254.169.254 10.0.0.1 100.64.1.1 192.168.1.1 172.31.0.1 192.0.2.123 198.18.0.1 224.0.0.1 250.2.2.2") {
		if _, err := Parse([]byte(strings.Replace(v, "8.8.8.8", bad, 1))); err == nil {
			t.Error("reserved address", bad)
		}
	}
}
func FuzzParse(f *testing.F) {
	f.Add([]byte(testConfig()))
	f.Fuzz(func(t *testing.T, raw []byte) {
		if p, e := Parse(raw); e == nil {
			q, e := Parse([]byte(p.INI()))
			if e != nil || p != q {
				t.Fatal("not idempotent")
			}
		}
	})
}
