package admin

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/zalando/go-keyring"

	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/campfireshuffle/coatcheck/internal/server"
)

// Through the real endpoint and the official SDK client, the secrets go in
// write-only: set_server's schema says so, status says only that each is
// set, and no listed tool, result or refusal carries one.
func TestSecretsAreWriteOnly(t *testing.T) {
	keyring.MockInit()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{Listen: ln.Addr().String()}
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	hs := &http.Server{Handler: server.New(path, cfg, nil).Handler()}
	go hs.Serve(ln)
	t.Cleanup(func() { hs.Close() })
	ctx := context.Background()
	client := mcp.NewClient(&mcp.Implementation{Name: "check", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: "http://" + cfg.Listen + "/v1/admin/mcp"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	const clientSecret, apiKey = "cs-through-the-endpoint", "ak-through-the-endpoint"
	var answers []string
	call := func(name string, args map[string]any) *mcp.CallToolResult {
		t.Helper()
		res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		raw, _ := json.Marshal(res)
		answers = append(answers, string(raw))
		return res
	}
	tools, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range tools.Tools {
		if tool.Name != "set_server" {
			continue
		}
		raw, _ := json.Marshal(tool.InputSchema)
		var schema struct {
			Properties map[string]struct{ Description string }
		}
		json.Unmarshal(raw, &schema)
		for _, field := range []string{"client_secret", "api_key_value"} {
			if !strings.HasPrefix(schema.Properties[field].Description, "Write-only:") {
				t.Errorf("%s = %+v", field, schema.Properties[field])
			}
		}
	}
	upstream := "http://127.0.0.1:1/mcp" // nothing answers there
	call("set_server", map[string]any{"name": "app", "url": upstream, "client_id": "app", "client_secret": clientSecret})
	call("set_server", map[string]any{"name": "keyed", "url": upstream, "api_key": "Authorization", "api_key_value": apiKey})
	if res := call("set_server", map[string]any{"name": "nope", "url": upstream, "client_secret": clientSecret}); !res.IsError {
		t.Fatal("a client secret without a client ID was taken")
	}
	if res := call("set_server", map[string]any{"server": "keyed", "client_id": "x", "api_key_value": apiKey}); !res.IsError {
		t.Fatal("a client ID beside api_key was taken")
	}
	call("duplicate_server", map[string]any{"server": "app"})
	call("duplicate_server", map[string]any{"server": "keyed"})
	res := call("status", map[string]any{})
	raw, _ := json.Marshal(res.StructuredContent)
	var st server.Status
	json.Unmarshal(raw, &st)
	set := map[string][2]bool{}
	for _, s := range st.Servers {
		set[s.Name] = [2]bool{s.ClientSecretSet, s.APIKeySet}
	}
	if set["app"] != [2]bool{true, false} || set["app-2"] != [2]bool{true, false} || set["keyed"] != [2]bool{false, true} || set["keyed-2"] != [2]bool{} {
		t.Fatalf("set: %v", set)
	}
	for _, answer := range answers {
		for _, secret := range []string{clientSecret, apiKey} {
			if strings.Contains(answer, secret) {
				t.Fatalf("%q shows in %s", secret, answer)
			}
		}
	}
}
