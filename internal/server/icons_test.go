package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/campfireshuffle/coatcheck/internal/config"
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
	// In a test binary ShowIcons, which serve calls, leaves icons off: no
	// test reaches a site.
	if s.ShowIcons(); s.icons != nil {
		t.Fatal("ShowIcons in a test turned on the fetch")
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
	if w := credentialRequest(h, "GET", "/v1/icons/other.example.com", ""); w.Code != http.StatusNotFound || w.Body.String() != "coatcheck: no site icon\n" {
		t.Fatalf("an unconfigured host = %d %q", w.Code, w.Body)
	}
	mustTool(t, h, "set_server", `{"server":"work","icon":"🧪"}`)
	if fav := s.statusData().Servers[0].Favicon; fav != "" {
		t.Fatalf("favicon over a chosen icon: %q", fav)
	}
}

// Only the daemon's own UI loads site icons: a page on another origin, even
// another port of the same machine, gets the same answer for every host, and a
// browser without Sec-Fetch-Site still won't hand it the image.
func TestIconOnlyForTheOwnUI(t *testing.T) {
	keyring.MockInit()
	cfg, path := credentialConfig(t, "https://mcp.example.com/mcp")
	s := New(path, cfg, nil)
	s.icons = icons.With(t.TempDir(), func(context.Context, string) ([]byte, string, error) { return []byte("png"), "png", nil })
	for deadline := time.Now().Add(5 * time.Second); s.statusData().Servers[0].Favicon == "" && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
	}
	h := s.Handler()
	get := func(host, site string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "http://"+config.DefaultListen+"/v1/icons/"+host, nil)
		if site != "" {
			r.Header.Set("Sec-Fetch-Site", site)
			r.Header.Set("Sec-Fetch-Mode", "no-cors")
			r.Header.Set("Sec-Fetch-Dest", "image")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	for _, site := range []string{"cross-site", "same-site"} {
		a, b := get("mcp.example.com", site), get("other.example.com", site)
		if a.Code != http.StatusForbidden || b.Code != http.StatusForbidden || a.Body.String() != b.Body.String() {
			t.Fatalf("%s: configured = %d %q, unconfigured = %d %q", site, a.Code, a.Body, b.Code, b.Body)
		}
		if a.Body.String() != "coatcheck: forbidden cross-origin request\n" {
			t.Fatalf("%s: %q", site, a.Body)
		}
	}
	for _, site := range []string{"same-origin", "none", ""} {
		w := get("mcp.example.com", site)
		if w.Code != http.StatusOK || w.Body.String() != "png" {
			t.Fatalf("%q: %d %q", site, w.Code, w.Body)
		}
		if corp := w.Header().Get("Cross-Origin-Resource-Policy"); corp != "same-origin" {
			t.Fatalf("%q: CORP = %q", site, corp)
		}
	}
}

// Every error under /v1/ has the CLI's form.
func TestV1NotFoundWording(t *testing.T) {
	keyring.MockInit()
	cfg, path := credentialConfig(t, "https://mcp.example.com/mcp")
	h := New(path, cfg, nil).Handler()
	for path, want := range map[string]string{
		"/v1/icons/mcp.example.com": "coatcheck: no site icon\n", // icons off
		"/v1/nope":                  "coatcheck: no such endpoint; next: coatcheck status\n",
		"/v1/mcp/zzz":               "coatcheck: no such server; next: coatcheck status\n",
	} {
		if w := credentialRequest(h, "GET", path, ""); w.Code != http.StatusNotFound || w.Body.String() != want {
			t.Errorf("GET %s = %d %q, want %q", path, w.Code, w.Body, want)
		}
	}
}
