package vault

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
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

// A file that CoatCheck 0.4 wrote still loads: the nonce, then AES-256-GCM
// under the Keychain's hex key, bound to the server ID. What decrypts to no
// session is damaged.
func TestLoadRejectsInvalidSession(t *testing.T) {
	for raw, valid := range map[string]bool{
		`{"resource_origin":"https://example.com:443","client_id":"c","client_secret":"s","token":{"access_token":"a","refresh_token":"r"}}`: true,
		`{`: false, `{}`: false, `{"token":{}}`: false, `{"token":null}`: false,
	} {
		s, sessions := newStore(t)
		key := bytes.Repeat([]byte{7}, 32)
		keyring.Set("coatcheck", "key", hex.EncodeToString(key))
		block, _ := aes.NewCipher(key)
		gcm, _ := cipher.NewGCM(block)
		nonce := []byte("twelve bytes")
		os.MkdirAll(sessions, 0o700)
		os.WriteFile(filepath.Join(sessions, serverID), gcm.Seal(nonce, nonce, []byte(raw), []byte(serverID)), 0o600)
		session, err := s.Load(serverID)
		if valid && (err != nil || session.ClientID != "c" || session.Token.RefreshToken != "r") || !valid && (session != nil || !errors.Is(err, ErrDamaged)) {
			t.Errorf("Load(%q)=%+v,%v", raw, session, err)
		}
	}
}
