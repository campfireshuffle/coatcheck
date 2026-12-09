// Package admin checks the real admin endpoint with the pinned official MCP suite.
package admin

import (
	"encoding/json"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/campfireshuffle/coatcheck/internal/server"
	"github.com/zalando/go-keyring"
)

func TestConformance(t *testing.T) {
	keyring.MockInit()
	const listen = "127.0.0.1:18109"
	cfg := &config.Config{Listen: listen}
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", listen)
	if err != nil {
		t.Fatal(err)
	}
	hs := &http.Server{Handler: server.New(path, cfg, nil).Handler()}
	go hs.Serve(ln)
	t.Cleanup(func() { hs.Close() })
	for _, version := range []string{"2025-11-25", "2026-07-28"} {
		scenarios := []string{"tools-list", "resources-list", "dns-rebinding-protection", "sep-2640-skills-enumeration", "sep-2640-skills-manifest", "sep-2640-skills-directory"}
		if version == "2025-11-25" {
			scenarios = append(scenarios, "server-initialize", "ping")
		} else {
			scenarios = append(scenarios, "server-stateless", "caching", "http-header-validation", "sep-2164-resource-not-found")
		}
		for _, scenario := range scenarios {
			t.Run(version+"/"+scenario, func(t *testing.T) {
				out := t.TempDir()
				cmd := exec.Command("npx", "-y", "@modelcontextprotocol/conformance@0.2.0-alpha.12", "server", "--url", "http://"+listen+"/v1/admin/mcp", "--scenario", scenario, "--spec-version", version, "--force", "-o", out)
				log, err := cmd.CombinedOutput()
				commandError := err
				checks, unavailable := 0, 0
				err = fs.WalkDir(os.DirFS(out), ".", func(p string, d fs.DirEntry, err error) error {
					if err != nil {
						return err
					}
					if d.Name() != "checks.json" {
						return nil
					}
					data, err := os.ReadFile(filepath.Join(out, p))
					if err != nil {
						return err
					}
					var results []struct{ ID, Status, ErrorMessage string }
					if err := json.Unmarshal(data, &results); err != nil {
						return err
					}
					for _, r := range results {
						checks++
						if r.Status == "SUCCESS" || r.Status == "SKIPPED" || r.Status == "INFO" {
							continue
						}
						// These probes require extra fixture tools, forbidden by the seven-tool contract.
						fixture := map[string]string{
							"sep-2575-server-rejects-undeclared-capability":          "test_missing_capability",
							"sep-2575-missing-capability-http-400":                   "test_missing_capability",
							"sep-2575-http-server-no-independent-requests-on-stream": "test_streaming_elicitation",
							"sep-2575-server-no-log-without-loglevel":                "test_logging_tool",
						}[r.ID]
						if scenario == "server-stateless" && r.Status == "FAILURE" && fixture != "" && strings.HasPrefix(r.ErrorMessage, "Not testable: server does not list the diagnostic tool '"+fixture+"'") {
							unavailable++
							t.Logf("unavailable fixture probe %s: %s", r.ID, r.ErrorMessage)
							continue
						}
						t.Errorf("%s %s: %s", r.ID, r.Status, r.ErrorMessage)
					}
					return nil
				})
				if err != nil {
					t.Fatal(err)
				}
				if checks == 0 {
					t.Fatalf("no checks recorded\n%s", log)
				}
				if commandError != nil {
					exit, ok := commandError.(*exec.ExitError)
					if unavailable == 0 || !ok || exit.ExitCode() != 1 {
						t.Fatalf("conformance: %v\n%s", commandError, log)
					}
				}
				t.Logf("%d official checks; %d require prohibited fixture tools", checks, unavailable)
			})
		}
	}
}
