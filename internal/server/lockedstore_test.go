package server

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zalando/go-keyring"

	"github.com/campfireshuffle/coatcheck/internal/config"
)

// A credential store that can't be read shows as unavailable on a server
// whose row depends on a read of it, API key servers included: never a
// state, a next step or a "set" flag read from the failed read. Status,
// the proxy and sign_in say the same.
func TestALockedStoreIsUnavailableOnEveryMethod(t *testing.T) {
	keyring.MockInit()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{}}`))
	}))
	t.Cleanup(upstream.Close)
	cfg, path := credentialConfig(t, upstream.URL+"/mcp")
	s := New(path, cfg, nil)
	r := &recorder{t: t, h: s.Handler()}
	r.must("set_server", `{"server":"work","api_key":"X-Api-Key","api_key_value":"ak-1"}`)
	r.must("set_server", `{"name":"app","url":"`+upstream.URL+`/app","client_id":"cid","client_secret":"cs-1"}`)
	settle(s)
	if got := r.server("work"); got.SignInState != StateKeySet || !got.APIKeySet {
		t.Fatalf("setup: %+v", got)
	}
	if got := r.server("app"); !got.ClientSecretSet {
		t.Fatalf("setup: %+v", got.SignInView)
	}
	key, _ := keyring.Get("coatcheck", "key")
	keyring.MockInitWithError(errors.New("keychain locked"))
	defer keyring.MockInit()
	loaded, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	s = New(path, loaded, nil)
	s.CheckUpstreams()
	settle(s)
	h := s.Handler()
	r = &recorder{t: t, h: h}
	for _, name := range []string{"work", "app"} {
		got := r.server(name)
		if got.State != "unavailable" || got.Unavailable != "credential store unavailable" || got.SignInState != "" || got.Next != "" || got.APIKeySet || got.ClientSecretSet || got.Available || got.SignInOffered {
			t.Fatalf("%s with the store locked: state=%s unavailable=%q %+v", name, got.State, got.Unavailable, got.SignInView)
		}
	}
	if w := credentialRequest(h, "POST", xWorkPath, `{"jsonrpc":"2.0","id":1,"method":"ping"}`); !strings.Contains(w.Body.String(), "credential store unavailable") {
		t.Fatalf("proxy with the store locked: %d %s", w.Code, w.Body)
	}
	if _, err := r.call("sign_in", `{"server":"work"}`); err == nil || !strings.Contains(err.Error(), "credential store unavailable") {
		t.Fatalf("sign_in with the store locked: %v", err)
	}
	keyring.MockInit()
	keyring.Set("coatcheck", "key", key)
	if got := r.server("work"); got.State != "available" || got.SignInState != StateKeySet || !got.APIKeySet || got.Unavailable != "" {
		t.Fatalf("work once unlocked: %+v", got)
	}
	if got := r.server("app"); !got.ClientSecretSet || got.Unavailable != "" {
		t.Fatalf("app once unlocked: %+v", got)
	}
}
