// Package skills checks a dir server against the official MCP conformance
// suite's Skills scenarios and against the host-side loading rules Claude Code
// documents (MCP revision 2026-07-28, verified manifests).
package skills

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/campfireshuffle/coatcheck/internal/server"
)

const (
	listen      = "127.0.0.1:18108"
	conformance = "@modelcontextprotocol/conformance@0.2.0-alpha.12"
)

// start serves the fixture folder as dir server "team" in profile "work".
func start(t *testing.T) string {
	t.Helper()
	fixture, _ := filepath.Abs("fixture")
	path := filepath.Join(t.TempDir(), "config.toml")
	const work = "01900000-0000-7000-8000-00000000a001"
	os.WriteFile(path, []byte(fmt.Sprintf("listen = %q\n[[profiles]]\nid = %q\nname = \"work\"\nservers = [\"01900000-0000-7000-8000-00000000b001\"]\n"+
		"[[servers]]\nid = \"01900000-0000-7000-8000-00000000b001\"\nname = \"team\"\ndir = %q\n", listen, work, fixture)), 0o600)
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", listen)
	if err != nil {
		t.Fatal(err)
	}
	hs := &http.Server{Handler: server.New(path, cfg, nil).Handler()}
	go hs.Serve(ln)
	t.Cleanup(func() { hs.Close() })
	return "http://" + listen + "/v1/mcp/team-00000000b001"
}

func TestConformance(t *testing.T) {
	url := start(t)
	for _, version := range []string{"2025-11-25", "2026-07-28"} {
		for _, scenario := range []string{"sep-2640-skills-enumeration", "sep-2640-skills-manifest", "sep-2640-skills-directory"} {
			t.Run(version+"/"+scenario, func(t *testing.T) {
				out := t.TempDir()
				cmd := exec.Command("npx", "-y", conformance, "server", "--url", url, "--scenario", scenario, "--spec-version", version, "--force", "-o", out)
				log, err := cmd.CombinedOutput()
				if err != nil {
					t.Fatalf("conformance: %v\n%s", err, log)
				}
				checks := 0
				fs.WalkDir(os.DirFS(out), ".", func(p string, d fs.DirEntry, err error) error {
					if err != nil || d.Name() != "checks.json" {
						return err
					}
					data, _ := os.ReadFile(filepath.Join(out, p))
					var results []struct{ ID, Status, ErrorMessage string }
					if err := json.Unmarshal(data, &results); err != nil {
						t.Fatal(err)
					}
					for _, r := range results {
						checks++
						if r.Status != "SUCCESS" && r.Status != "SKIPPED" {
							t.Errorf("%s %s: %s", r.ID, r.Status, r.ErrorMessage)
						}
					}
					return nil
				})
				if checks == 0 {
					t.Fatalf("no checks recorded\n%s", log)
				}
			})
		}
	}
}

// host speaks the stateless 2026-07-28 wire, the revision Claude Code needs.
type host struct {
	t   *testing.T
	url string
}

func (h host) call(method string, params map[string]any) (map[string]any, map[string]any) {
	h.t.Helper()
	if params == nil {
		params = map[string]any{}
	}
	params["_meta"] = map[string]any{
		"io.modelcontextprotocol/protocolVersion":    "2026-07-28",
		"io.modelcontextprotocol/clientCapabilities": map[string]any{"extensions": map[string]any{"io.modelcontextprotocol/skills": map[string]any{}}},
		"io.modelcontextprotocol/clientInfo":         map[string]any{"name": "host-probe", "version": "1"},
	}
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	req, _ := http.NewRequest("POST", h.url, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("MCP-Protocol-Version", "2026-07-28")
	req.Header.Set("Mcp-Method", method)
	if uri, ok := params["uri"].(string); ok && method == "resources/read" {
		req.Header.Set("Mcp-Name", uri)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer resp.Body.Close()
	var msg struct{ Result, Error map[string]any }
	if err := json.NewDecoder(resp.Body).Decode(&msg); err != nil {
		h.t.Fatalf("%s: %v", method, err)
	}
	return msg.Result, msg.Error
}

// TestHostLoadsEveryListedSkill follows the documented loading path: discover
// the extension, list, then read each manifest file and accept it only if its
// size, SHA-256 digest and frontmatter match the entry. It also checks the
// manifest against the folder on disk, which the conformance suite cannot see.
func TestHostLoadsEveryListedSkill(t *testing.T) {
	h := host{t, start(t)}
	disc, _ := h.call("server/discover", nil)
	caps, _ := disc["capabilities"].(map[string]any)
	ext, _ := caps["extensions"].(map[string]any)
	if !strings.Contains(fmt.Sprint(disc["supportedVersions"]), "2026-07-28") || caps["resources"] == nil || ext["io.modelcontextprotocol/skills"] == nil {
		t.Fatalf("server/discover = %v", disc)
	}
	if _, ok := caps["tools"]; ok {
		t.Error("a dir server must not declare tools")
	}
	list, rerr := h.call("skills/list", nil)
	if rerr != nil {
		t.Fatal(rerr)
	}
	entries, _ := list["skills"].([]any)
	if len(entries) == 0 || len(entries) > 100 { // Claude Code shows up to 100 skills per server
		t.Fatalf("listed %d skills", len(entries))
	}
	served := map[string]bool{}
	for _, raw := range entries {
		e := raw.(map[string]any)
		front := e["frontmatter"].(map[string]any)
		name, _ := front["name"].(string)
		// The conformance suite checks SEP-2640 names; differential/ checks the intersection.
		if name == "" || e["uri"] != "skill://"+name+"/SKILL.md" || front["description"] == "" {
			t.Errorf("entry %v: name, uri or description invalid", e)
			continue
		}
		if got, _ := h.call("skills/get", map[string]any{"uri": e["uri"]}); !reflect.DeepEqual(got["skill"], raw) {
			t.Errorf("skills/get %s = %v, want the listed entry", e["uri"], got["skill"])
		}
		resources, _ := e["resources"].([]any)
		for _, r := range resources {
			r := r.(map[string]any)
			uri := r["uri"].(string)
			served[strings.TrimPrefix(uri, "skill://")] = true
			res, rerr := h.call("resources/read", map[string]any{"uri": uri})
			if rerr != nil {
				t.Errorf("read %s: %v", uri, rerr)
				continue
			}
			c := res["contents"].([]any)[0].(map[string]any)
			data := []byte(fmt.Sprint(c["text"]))
			if blob, ok := c["blob"].(string); ok {
				data, _ = base64.StdEncoding.DecodeString(blob)
			}
			sum := sha256.Sum256(data)
			if r["digest"] != "sha256:"+hex.EncodeToString(sum[:]) {
				t.Errorf("%s: digest %v does not match the bytes served", uri, r["digest"])
			}
			if int(r["size"].(float64)) != len(data) {
				t.Errorf("%s: size %v, served %d bytes", uri, r["size"], len(data))
			}
			if uri == e["uri"] {
				checkFrontmatter(t, uri, data, front)
			}
		}
	}
	onDisk := map[string]bool{}
	filepath.WalkDir("fixture", func(p string, d fs.DirEntry, err error) error {
		// café is skills-ref-valid but excluded by SEP-2640, not a served resource.
		if err == nil && p == filepath.Join("fixture", "café") {
			return filepath.SkipDir
		}
		if err == nil && !d.IsDir() {
			onDisk[filepath.ToSlash(strings.TrimPrefix(p, "fixture/"))] = true
		}
		return err
	})
	if !reflect.DeepEqual(served, onDisk) {
		t.Errorf("manifests %v, folder %v", served, onDisk)
	}
}

func checkFrontmatter(t *testing.T, uri string, data []byte, entry map[string]any) {
	t.Helper()
	parts := strings.SplitN(string(data), "---\n", 3)
	var file map[string]any
	if len(parts) != 3 || parts[0] != "" || yaml.Unmarshal([]byte(parts[1]), &file) != nil {
		t.Errorf("%s: no frontmatter", uri)
		return
	}
	a, _ := json.Marshal(file)
	b, _ := json.Marshal(entry)
	if !bytes.Equal(a, b) {
		t.Errorf("%s: frontmatter %s, entry %s", uri, a, b)
	}
}
