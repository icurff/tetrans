package safehttp

import (
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"testing"
)

func TestPublicIP(t *testing.T) {
	for _, tc := range []struct {
		ip   string
		want bool
	}{
		{"127.0.0.1", false}, {"10.0.0.1", false}, {"169.254.169.254", false},
		{"100.64.0.1", false}, {"::1", false}, {"::ffff:127.0.0.1", false},
		{"8.8.8.8", true}, {"2606:4700:4700::1111", true},
	} {
		if got := publicIP(netip.MustParseAddr(tc.ip)); got != tc.want {
			t.Errorf("%s: got %v", tc.ip, got)
		}
	}
}

func TestRedirectRemovesSensitiveHeadersAcrossOrigins(t *testing.T) {
	client := New()
	initial, _ := http.NewRequest("GET", "https://first.example/video", nil)
	next, _ := http.NewRequest("GET", "https://other.example/video", nil)
	for _, header := range []string{"Cookie", "Authorization", "Referer"} {
		next.Header.Set(header, "sensitive")
	}
	if err := client.CheckRedirect(next, []*http.Request{initial}); err != nil {
		t.Fatal(err)
	}
	for _, header := range []string{"Cookie", "Authorization", "Referer"} {
		if next.Header.Get(header) != "" {
			t.Errorf("%s leaked", header)
		}
	}
}

func TestClientRejectsLocalAddress(t *testing.T) {
	_, err := New().Get("http://127.0.0.1:12345/")
	if err == nil || !strings.Contains(err.Error(), "non-public") {
		t.Fatalf("expected blocked local address, got %v", err)
	}
}

func TestValidateURL(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want bool
	}{
		{"https://example.com/video.mp4", true}, {"file:///etc/passwd", false},
		{"http://user:pass@example.com/", false}, {"http:///nohost", false},
	} {
		u, err := url.Parse(tc.raw)
		if err != nil {
			t.Fatal(err)
		}
		if got := ValidateURL(u) == nil; got != tc.want {
			t.Errorf("%s: got %v", tc.raw, got)
		}
	}
}
