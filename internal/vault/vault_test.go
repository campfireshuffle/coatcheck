package vault

import (
	"os"
	"path/filepath"
	"testing"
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
		s, sessions := newStore(t)
		a, err := s.cipher()
		if err != nil {
			t.Fatal(err)
		}
		nonce := make([]byte, a.NonceSize())
		os.MkdirAll(sessions, 0o700)
		os.WriteFile(filepath.Join(sessions, serverID), a.Seal(nonce, nonce, []byte(raw), []byte(serverID)), 0o600)
		if session, err := s.Load(serverID); err == nil || session != nil {
			t.Errorf("Load(%q)=%+v,%v; want error", raw, session, err)
		}
	}
}
