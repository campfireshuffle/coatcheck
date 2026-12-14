package server

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/campfireshuffle/coatcheck/internal/icons"
	"github.com/zalando/go-keyring"
)

// An HTTP server with an auto icon shows its site's icon, served only for
// hosts the config has. Without ShowIcons nothing is fetched.
func TestFavicon(t *testing.T) {
	keyring.MockInit()
	cfg, path := credentialConfig(t, "https://mcp.example.com/mcp")
	s := New(path, cfg, nil)
	if fav := s.statusData().Servers[0].Favicon; fav != "" {
		t.Fatalf("favicon without ShowIcons: %q", fav)
	}
	s.icons = icons.With(t.TempDir(), func(context.Context, string) ([]byte, string, error) { return []byte("png"), "png", nil })
	var fav string
	for deadline := time.Now().Add(5 * time.Second); fav == "" && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		fav = s.statusData().Servers[0].Favicon
	}
	if !strings.HasPrefix(fav, "/v1/icons/mcp.example.com?v=") {
		t.Fatalf("favicon = %q", fav)
	}
	h := s.Handler()
	if w := credentialRequest(h, "GET", fav, ""); w.Code != http.StatusOK || w.Body.String() != "png" {
		t.Fatalf("GET %s = %d %q", fav, w.Code, w.Body)
	}
	if w := credentialRequest(h, "GET", "/v1/icons/other.example.com", ""); w.Code != http.StatusNotFound {
		t.Fatalf("an unconfigured host = %d", w.Code)
	}
	mustTool(t, h, "set_server", `{"server":"work","icon":"🧪"}`)
	if fav := s.statusData().Servers[0].Favicon; fav != "" {
		t.Fatalf("favicon over a chosen icon: %q", fav)
	}
}
