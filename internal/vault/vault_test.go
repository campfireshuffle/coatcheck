package vault

import (
	"testing"

	"github.com/zalando/go-keyring"
)

func TestOrigin(t *testing.T) {
	for _, tc := range []struct{ url, want string }{
		{"https://EXAMPLE.com/mcp?x=1", "https://example.com:443"},
		{"https://example.com:0443/other", "https://example.com:443"},
		{"http://localhost/mcp", "http://localhost:80"},
		{"http://[0:0:0:0:0:0:0:1]:8080/mcp", "http://[::1]:8080"},
		{"https://example.com:444/mcp", "https://example.com:444"},
		{"https://example.com:0/mcp", ""},
		{"https://example.com:65536/mcp", ""},
		{"https://example.com:bad/mcp", ""},
		{"/mcp", ""},
		{"ftp://example.com/mcp", ""},
	} {
		if got := Origin(tc.url); got != tc.want {
			t.Errorf("Origin(%q)=%q,want %q", tc.url, got, tc.want)
		}
	}
}

func TestLoadRejectsInvalidSession(t *testing.T) {
	for _, raw := range []string{`{`, `{}`, `{"token":{}}`, `{"token":null}`} {
		keyring.MockInit()
		if err := keyring.Set(service, "work/x", raw); err != nil {
			t.Fatal(err)
		}
		if session, err := Load("work/x"); err == nil || session != nil {
			t.Errorf("Load(%q)=%+v,%v; want error", raw, session, err)
		}
	}
}
