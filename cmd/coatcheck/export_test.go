package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/campfireshuffle/coatcheck/internal/config"
)

// exportConfig saves notion and alpha (home), linear (work and home) and solo (no profile).
func exportConfig(t *testing.T) *config.Config {
	t.Helper()
	cfg := &config.Config{Listen: config.DefaultListen}
	for _, profile := range []string{"home", "work"} {
		if _, err := cfg.SetProfile(profile, config.Profile{}); err != nil {
			t.Fatal(err)
		}
	}
	for _, s := range []struct {
		name     string
		profiles []string
	}{{"notion", []string{"home"}}, {"alpha", []string{"home"}}, {"linear", []string{"work", "home"}}, {"solo", nil}} {
		if _, err := cfg.ReplaceServer(s.name, &config.Server{URL: "https://" + s.name + ".example.com/mcp"}, s.profiles); err != nil {
			t.Fatal(err)
		}
	}
	daemon(t, cfg)
	return cfg
}

func entry(cfg *config.Config, name string) string {
	return `{"type": "http", "url": "` + cfg.Endpoint(cfg.Server(name)) + `"}`
}

func runExport(t *testing.T, args ...string) (string, error) {
	t.Helper()
	return runCLI(t, append([]string{"export"}, args...)...)
}

func writeJSON(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

// parsed decodes a file's mcpServers and top-level keys.
func parsed(t *testing.T, path string) (map[string]json.RawMessage, map[string]json.RawMessage) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		t.Fatalf("written file is not JSON: %v\n%s", err, raw)
	}
	var servers map[string]json.RawMessage
	json.Unmarshal(top["mcpServers"], &servers)
	return servers, top
}

func TestExportPrints(t *testing.T) {
	cfg := exportConfig(t)
	out, err := runExport(t)
	want := "{\n  \"mcpServers\": {\n" +
		"    \"alpha\": {\n      \"type\": \"http\",\n      \"url\": \"" + cfg.Endpoint(cfg.Server("alpha")) + "\"\n    },\n" +
		"    \"linear\": {\n      \"type\": \"http\",\n      \"url\": \"" + cfg.Endpoint(cfg.Server("linear")) + "\"\n    },\n" +
		"    \"notion\": {\n      \"type\": \"http\",\n      \"url\": \"" + cfg.Endpoint(cfg.Server("notion")) + "\"\n    },\n" +
		"    \"solo\": {\n      \"type\": \"http\",\n      \"url\": \"" + cfg.Endpoint(cfg.Server("solo")) + "\"\n    }\n" +
		"  }\n}\n"
	if err != nil || out != want {
		t.Fatalf("export = %v\n%s\nwant\n%s", err, out, want)
	}

	// A server in two of the chosen profiles is listed once.
	out, err = runExport(t, "--profile", "work", "--profile", "home")
	if err != nil || strings.Contains(out, "solo") || strings.Count(out, `"linear"`) != 1 || !strings.Contains(out, `"alpha"`) || !strings.Contains(out, `"notion"`) {
		t.Fatalf("export --profile work --profile home = %v\n%s", err, out)
	}
	if out, err := runExport(t, "--profile", "nowhere"); err == nil || !strings.Contains(err.Error(), `no profile "nowhere"`) {
		t.Fatalf("unknown profile: %v %s", err, out)
	}
	if _, err := runExport(t, "--dry-run"); err == nil {
		t.Error("--dry-run without --path must fail")
	}
}

// Map order is random; with 40 servers a sorted print is never chance.
func TestExportSorts(t *testing.T) {
	cfg := &config.Config{Listen: config.DefaultListen}
	var names []string
	for i := range 40 {
		name := fmt.Sprintf("s%02d", (i*7)%40)
		names = append(names, name)
		if _, err := cfg.ReplaceServer(name, &config.Server{URL: "https://" + name + ".example.com/mcp"}, nil); err != nil {
			t.Fatal(err)
		}
	}
	daemon(t, cfg)
	out, err := runExport(t)
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(names)
	var got []string
	for _, line := range strings.Split(out, "\n") {
		if name, ok := strings.CutSuffix(strings.TrimSpace(line), `": {`); ok && name != `"mcpServers` {
			got = append(got, strings.TrimPrefix(name, `"`))
		}
	}
	if !slices.Equal(got, names) {
		t.Fatalf("order = %v", got)
	}
}

func TestExportEmpty(t *testing.T) {
	daemon(t, &config.Config{Listen: config.DefaultListen})
	if out, err := runExport(t); err != nil || out != "{\n  \"mcpServers\": {}\n}\n" {
		t.Fatalf("empty export = %v %q", err, out)
	}
}

func TestExportUpsert(t *testing.T) {
	cfg := exportConfig(t)
	stale := strings.Replace(cfg.Endpoint(cfg.Server("alpha")), "alpha-", "gone-", 1)
	// The same address with one more digit on the port is another daemon.
	u, _ := url.Parse(cfg.Endpoint(cfg.Server("alpha")))
	boundary := "http://" + u.Host + "0/v1/mcp/other-0123456789ab"
	file := filepath.Join(t.TempDir(), "mcp.json")
	other := `{"command": "npx", "args": ["-y", "pkg"], "env": {"N": 1.50, "U": "\u00e9 & <x>"}}`
	writeJSON(t, file, `{
	"theme": {"a": [1, 2.0, "\u2603"]},
	"mcpServers": {
		"local": `+other+`,
		"gone": {"type": "http", "url": "`+stale+`"},
		"notion": `+entry(cfg, "notion")+`,
		"elsewhere": {"type": "http", "url": "http://127.0.0.1:9/v1/mcp/default-000000000000/x-a58755c853a3"},
		"boundary": {"type": "http", "url": "`+boundary+`"}
	},
	"zeta": null
}`, 0o640)

	out, err := runExport(t, "--path", file, "--profile", "work", "--profile", "home")
	if err != nil {
		t.Fatal(err)
	}
	if out != "renamed gone → alpha\nadded linear\n" {
		t.Errorf("output:\n%s", out)
	}
	raw, _ := os.ReadFile(file)
	text := string(raw)
	for _, kept := range []string{`"boundary": {`, `"local": {`, `"N": 1.50`, `"U": "\u00e9 & <x>"`, `"a": [`, `"\u2603"`, `2.0`, `"zeta": null`} {
		if !strings.Contains(text, kept) {
			t.Errorf("lost %s:\n%s", kept, text)
		}
	}
	if !strings.HasSuffix(text, "}\n") || !strings.Contains(text, "\n  \"mcpServers\": {\n    \"local\": {\n") {
		t.Errorf("want 2-space JSON with a trailing newline:\n%s", text)
	}
	if strings.Index(text, `"theme"`) > strings.Index(text, `"mcpServers"`) || strings.Index(text, `"mcpServers"`) > strings.Index(text, `"zeta"`) {
		t.Errorf("top-level order changed:\n%s", text)
	}
	servers, _ := parsed(t, file)
	if len(servers) != 6 || servers["elsewhere"] == nil || servers["boundary"] == nil || !sameJSON(servers["linear"], json.RawMessage(entry(cfg, "linear"))) || !sameJSON(servers["local"], json.RawMessage(other)) || servers["gone"] != nil {
		t.Errorf("servers after upsert:\n%s", text)
	}
	if info, _ := os.Stat(file); info.Mode().Perm() != 0o640 {
		t.Errorf("mode = %v, want 0640", info.Mode().Perm())
	}

	// A second run finds nothing to do; a narrower one drops what --profile filters out.
	if out, err := runExport(t, "--path", file, "--profile", "work", "--profile", "home"); err != nil || out != "no changes\n" {
		t.Errorf("repeat = %v %q", err, out)
	}
	if out, err := runExport(t, "--path", file, "--profile", "work"); err != nil || out != "removed alpha\nremoved notion\n" {
		t.Errorf("filtered = %v %q", err, out)
	}
	if servers, _ := parsed(t, file); len(servers) != 4 || servers["local"] == nil || servers["linear"] == nil || servers["boundary"] == nil {
		t.Errorf("filtered servers: %v", servers)
	}
}

func TestExportUpdatesItsOwnEntries(t *testing.T) {
	cfg := exportConfig(t)
	file := filepath.Join(t.TempDir(), "mcp.json")
	old := strings.Replace(cfg.Endpoint(cfg.Server("linear")), "linear-", "renamed-", 1)
	writeJSON(t, file, `{"mcpServers": {"linear": {"alwaysAllow": ["search"], "type": "http", "url": "`+old+`", "disabled": false}}}`, 0o600)
	if out, err := runExport(t, "--path", file, "--profile", "work"); err != nil || out != "updated linear\n" {
		t.Fatalf("update = %v %q", err, out)
	}
	// The user's own settings in the entry stay, in their place.
	want := `{"alwaysAllow": ["search"], "type": "http", "url": "` + cfg.Endpoint(cfg.Server("linear")) + `", "disabled": false}`
	servers, _ := parsed(t, file)
	if !sameJSON(servers["linear"], json.RawMessage(want)) || !strings.HasPrefix(string(servers["linear"]), "{\n      \"alwaysAllow\"") {
		t.Errorf("entry = %s", servers["linear"])
	}
	if out, err := runExport(t, "--path", file, "--profile", "work"); err != nil || out != "no changes\n" {
		t.Errorf("repeat = %v %q", err, out)
	}
}

func TestExportDryRun(t *testing.T) {
	exportConfig(t)
	dir := t.TempDir()
	file := filepath.Join(dir, "mcp.json")
	const content = `{"mcpServers": {"local": {"command": "x"}}}`
	writeJSON(t, file, content, 0o600)
	out, err := runExport(t, "--path", file, "--dry-run", "--profile", "work")
	if err != nil || out != "would add linear\n" {
		t.Fatalf("dry run = %v %q", err, out)
	}
	if raw, _ := os.ReadFile(file); string(raw) != content {
		t.Errorf("dry run wrote: %s", raw)
	}
	missing := filepath.Join(dir, "new.json")
	if _, err := runExport(t, "--path", missing, "--dry-run"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(missing); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("dry run created the file: %v", err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Errorf("dry run left files: %v", entries)
	}

	// A dry run fails where the write would.
	absent := filepath.Join(dir, "nodir")
	if _, err := runExport(t, "--path", filepath.Join(absent, "x.json"), "--dry-run"); err == nil || err.Error() != "folder "+absent+" not found" {
		t.Errorf("dry run into a missing folder = %v", err)
	}
	locked := filepath.Join(dir, "locked")
	if err := os.Mkdir(locked, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(locked, 0o700) })
	if out, err := runExport(t, "--path", filepath.Join(locked, "mcp.json"), "--dry-run"); err == nil || err.Error() != "write "+filepath.Join(locked, "mcp.json")+": permission denied" || out != "" {
		t.Errorf("dry run into a read-only folder = %v %q", err, out)
	}
}

func TestExportCreatesFile(t *testing.T) {
	exportConfig(t)
	file := filepath.Join(t.TempDir(), "mcp.json")
	if out, err := runExport(t, "--path", file); err != nil || out != "added alpha\nadded linear\nadded notion\nadded solo\n" {
		t.Fatalf("create = %v %q", err, out)
	}
	if servers, _ := parsed(t, file); len(servers) != 4 {
		t.Errorf("created servers: %v", servers)
	}
}

func TestExportThroughSymlink(t *testing.T) {
	exportConfig(t)
	dir := t.TempDir()
	real := filepath.Join(dir, "dotfiles", "mcp.json")
	if err := os.Mkdir(filepath.Dir(real), 0o700); err != nil {
		t.Fatal(err)
	}
	writeJSON(t, real, `{"mcpServers": {}}`, 0o600)
	link := filepath.Join(dir, "mcp.json")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if _, err := runExport(t, "--path", link); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("link replaced by a file: %v", err)
	}
	if servers, _ := parsed(t, real); len(servers) != 4 {
		t.Errorf("target not updated: %v", servers)
	}
	if info, _ := os.Stat(real); info.Mode().Perm() != 0o600 {
		t.Errorf("target mode = %v", info.Mode().Perm())
	}

	broken := filepath.Join(dir, "broken.json")
	if err := os.Symlink(filepath.Join(dir, "absent.json"), broken); err != nil {
		t.Fatal(err)
	}
	if _, err := runExport(t, "--path", broken); err == nil {
		t.Error("want an error for a link to a missing file")
	}
	if info, err := os.Lstat(broken); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Errorf("broken link replaced: %v", err)
	}
}

func TestExportRefusesInvalidJSON(t *testing.T) {
	exportConfig(t)
	for _, content := range []string{`{"mcpServers": {`, `[]`, `{"mcpServers": []}`, `{"a": 1} {}`, `{"a": 1, "a": 2}`, `// comment
{}`} {
		file := filepath.Join(t.TempDir(), "mcp.json")
		writeJSON(t, file, content, 0o600)
		if out, err := runExport(t, "--path", file); err == nil || !strings.Contains(err.Error(), "left it unchanged") {
			t.Errorf("%q: want a refusal, got %v %q", content, err, out)
		}
		if raw, _ := os.ReadFile(file); string(raw) != content {
			t.Errorf("%q: file changed to %s", content, raw)
		}
	}
}

func TestExportWriteFailureKeepsFile(t *testing.T) {
	exportConfig(t)
	dir := t.TempDir()
	file := filepath.Join(dir, "mcp.json")
	const content = `{"mcpServers": {"local": {"command": "x"}}}`
	writeJSON(t, file, content, 0o600)
	previous := writeTemp
	writeTemp = func(f *os.File, data []byte) error {
		f.Write(data[:len(data)/2])
		return errors.New("disk full")
	}
	t.Cleanup(func() { writeTemp = previous })
	if _, err := runExport(t, "--path", file); err == nil || !strings.HasSuffix(err.Error(), "/mcp.json: disk full") {
		t.Fatalf("want the write error, got %v", err)
	}
	if raw, _ := os.ReadFile(file); string(raw) != content {
		t.Errorf("partial file: %s", raw)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Errorf("temp file left: %v", entries)
	}
}

func TestExportFlagOrder(t *testing.T) {
	exportConfig(t)
	file := filepath.Join(t.TempDir(), "mcp.json")
	out, err := runCLI(t, "export", "--path", file, "--dry-run", "--profile", "work")
	if err != nil || out != "would add linear\n" {
		t.Fatalf("export via the CLI = %v %q", err, out)
	}
}

func TestExportReportsOnlyWrittenChanges(t *testing.T) {
	exportConfig(t)
	dir := filepath.Join(t.TempDir(), "locked")
	if err := os.Mkdir(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o700) })
	out, err := runExport(t, "--path", filepath.Join(dir, "mcp.json"))
	if err == nil {
		t.Fatal("wrote into a read-only directory")
	}
	if msg := err.Error(); !strings.HasSuffix(msg, "/locked/mcp.json: permission denied") || strings.Contains(msg, ".mcp.json-") {
		t.Errorf("error = %v, want the file and the cause", err)
	}
	if out != "" {
		t.Errorf("reported changes that were not written:\n%s", out)
	}
}

// Names are keys, never paths: dots, digits and wildcards in a name edit only that entry.
func TestExportOddNames(t *testing.T) {
	cfg := exportConfig(t)
	stale := strings.Replace(cfg.Endpoint(cfg.Server("alpha")), "alpha-", "gone-", 1)
	file := filepath.Join(t.TempDir(), "mcp.json")
	writeJSON(t, file, `{"mcpServers": {"0": {"command": "x"}, "a.b": {"url": "`+stale+`"}, "*": {"command": "y"}}}`, 0o600)
	out, err := runExport(t, "--path", file, "--profile", "work")
	if err != nil || out != "removed a.b\nadded linear\n" {
		t.Fatalf("export = %v %q", err, out)
	}
	if servers, _ := parsed(t, file); len(servers) != 3 || servers["0"] == nil || servers["*"] == nil || servers["linear"] == nil {
		raw, _ := os.ReadFile(file)
		t.Errorf("file:\n%s", raw)
	}
}

// A key someone else wrote is never taken over, even spelled with an escape:
// the export fails and the file is left as it was.
func TestExportRefusesForeignKey(t *testing.T) {
	exportConfig(t)
	file := filepath.Join(t.TempDir(), "mcp.json")
	before := `{"mcpServers": {"\u006cinear": {"command": "mine"}}}`
	writeJSON(t, file, before, 0o600)
	out, err := runExport(t, "--path", file, "--profile", "work")
	if want := file + `: mcpServers has a "linear" that isn't CoatCheck's (it has no url); rename or remove it to export linear`; err == nil || err.Error() != want {
		t.Fatalf("export = %v %q, want %s", err, out, want)
	}
	if raw, _ := os.ReadFile(file); string(raw) != before {
		t.Errorf("file changed:\n%s", raw)
	}

	// An entry with a url says whose it is not.
	other := "http://192.0.2.1:7777/v1/mcp/linear-0123456789ab"
	writeJSON(t, file, `{"mcpServers": {"linear": {"url": "`+other+`"}}}`, 0o600)
	_, err = runExport(t, "--path", file, "--profile", "work")
	if want := "(its url " + other + " isn't on CoatCheck at " + config.DefaultListen + ")"; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("export = %v, want %s", err, want)
	}
}

// A leading colon is part of the name too: the entry reported removed is gone.
func TestExportColonNames(t *testing.T) {
	cfg := exportConfig(t)
	stale := strings.Replace(cfg.Endpoint(cfg.Server("alpha")), "alpha-", "gone-", 1)
	file := filepath.Join(t.TempDir(), "mcp.json")
	writeJSON(t, file, `{":top": 1, "mcpServers": {":x": {"url": "`+stale+`"}, ":1": {"command": "y"}}}`, 0o600)
	out, err := runExport(t, "--path", file, "--profile", "work")
	if err != nil || out != "removed :x\nadded linear\n" {
		t.Fatalf("export = %v %q", err, out)
	}
	if servers, top := parsed(t, file); len(servers) != 2 || servers[":1"] == nil || servers["linear"] == nil || top[":top"] == nil {
		t.Errorf("file: %v %v", top, servers)
	}
}

func TestExportMissingFolder(t *testing.T) {
	exportConfig(t)
	dir := filepath.Join(t.TempDir(), "nodir")
	_, err := runExport(t, "--path", filepath.Join(dir, "x.json"))
	if err == nil || err.Error() != "folder "+dir+" not found" {
		t.Fatalf("export = %v", err)
	}
}

// With listen on localhost the daemon reports the loopback IP it bound, and
// export still knows the entries it wrote: removed and renamed servers leave.
func TestExportOnLocalhost(t *testing.T) {
	cfg := &config.Config{Listen: "localhost:7777"}
	for _, name := range []string{"one", "two"} {
		if _, err := cfg.ReplaceServer(name, &config.Server{URL: "https://" + name + ".example.com/mcp"}, nil); err != nil {
			t.Fatal(err)
		}
	}
	daemon(t, cfg)
	file := filepath.Join(t.TempDir(), "mcp.json")
	mustCLI(t, "export", "--path", file)
	if out := mustCLI(t, "server", "remove", "--server", "two"); out != "removed two\n" {
		t.Fatalf("remove = %q", out)
	}
	if out := mustCLI(t, "export", "--path", file); out != "removed two\n" {
		t.Errorf("after remove = %q", out)
	}
	mustCLI(t, "server", "edit", "--server", "one", "--name", "uno")
	if out := mustCLI(t, "export", "--path", file); out != "renamed one → uno\n" {
		t.Errorf("after rename = %q", out)
	}
	if servers, _ := parsed(t, file); len(servers) != 1 || servers["uno"] == nil {
		t.Errorf("servers: %v", servers)
	}

	// Any loopback name on the daemon's port is the daemon, in any case.
	writeJSON(t, file, `{"mcpServers": {
		"upper": {"type": "http", "url": "http://LOCALHOST:7777/v1/mcp/gone-1"},
		"ipv6": {"type": "http", "url": "http://[::1]:7777/v1/mcp/gone-2"},
		"loop": {"type": "http", "url": "http://127.0.0.2:7777/v1/mcp/gone-3"}
	}}`, 0o600)
	if out := mustCLI(t, "export", "--path", file); out != "removed upper\nremoved ipv6\nremoved loop\nadded uno\n" {
		t.Errorf("loopback names = %q", out)
	}
}

// Every write ends the file in one newline, whatever it ended in before.
func TestExportEndsInOneNewline(t *testing.T) {
	exportConfig(t)
	file := filepath.Join(t.TempDir(), "mcp.json")
	writeJSON(t, file, "{\"mcpServers\": {}}\n\n \n", 0o600)
	for _, profile := range []string{"work", "home"} {
		mustCLI(t, "export", "--path", file, "--profile", profile)
		if raw, _ := os.ReadFile(file); !strings.HasSuffix(string(raw), "}\n") || strings.HasSuffix(string(raw), "\n\n") {
			t.Fatalf("after -p %s the file ends %q", profile, raw[max(0, len(raw)-6):])
		}
	}
}

// A renamed server keeps its entry, and the entry keeps the user's settings.
func TestExportFollowsRename(t *testing.T) {
	cfg := exportConfig(t)
	file := filepath.Join(t.TempDir(), "mcp.json")
	writeJSON(t, file, `{"mcpServers": {"local": {"command": "x"}, "solo": {"type": "http", "url": "`+cfg.Endpoint(cfg.Server("solo"))+`", "alwaysAllow": ["read"]}, "zz": {"command": "y"}}}`, 0o600)
	mustCLI(t, "server", "edit", "--server", "solo", "--name", "uno")
	out := mustCLI(t, "export", "--path", file)
	if out != "renamed solo → uno\nadded alpha\nadded linear\nadded notion\n" {
		t.Fatalf("export = %q", out)
	}
	raw, _ := os.ReadFile(file)
	if strings.Index(string(raw), `"local"`) > strings.Index(string(raw), `"uno"`) || strings.Index(string(raw), `"uno"`) > strings.Index(string(raw), `"zz"`) {
		t.Errorf("the renamed entry moved:\n%s", raw)
	}
	servers, _ := parsed(t, file)
	var uno struct {
		URL         string   `json:"url"`
		AlwaysAllow []string `json:"alwaysAllow"`
	}
	json.Unmarshal(servers["uno"], &uno)
	if servers["solo"] != nil || len(uno.AlwaysAllow) != 1 || !strings.Contains(uno.URL, "/uno-") {
		t.Errorf("file:\n%s", raw)
	}
	if out := mustCLI(t, "export", "--path", file); out != "no changes\n" {
		t.Errorf("repeat = %q", out)
	}
}

// A name the user gave a CoatCheck endpoint stays while its server is exported.
func TestExportKeepsAliases(t *testing.T) {
	cfg := exportConfig(t)
	file := filepath.Join(t.TempDir(), "mcp.json")
	writeJSON(t, file, `{"mcpServers": {"my-linear": {"type": "http", "url": "`+cfg.Endpoint(cfg.Server("linear"))+`", "headers": {"X": "1"}}}}`, 0o600)
	if out := mustCLI(t, "export", "--path", file, "--profile", "work"); out != "no changes\n" {
		t.Fatalf("export = %q", out)
	}
	mustCLI(t, "server", "edit", "--server", "linear", "--name", "lin")
	if out := mustCLI(t, "export", "--path", file, "--profile", "work"); out != "updated my-linear\n" {
		t.Fatalf("after rename = %q", out)
	}
	servers, _ := parsed(t, file)
	if len(servers) != 1 || !strings.Contains(string(servers["my-linear"]), `"headers"`) || !strings.Contains(string(servers["my-linear"]), "/lin-") {
		t.Errorf("servers: %v", servers)
	}
	mustCLI(t, "server", "remove", "--server", "lin")
	if out := mustCLI(t, "export", "--path", file, "--profile", "work"); out != "removed my-linear\n" {
		t.Errorf("after remove = %q", out)
	}
}

// Keys sort as status sorts names, numbers by value.
func TestExportNaturalOrder(t *testing.T) {
	cfg := &config.Config{Listen: config.DefaultListen}
	for _, name := range []string{"svc-10", "svc-2", "svc-1"} {
		if _, err := cfg.ReplaceServer(name, &config.Server{URL: "https://" + name + ".example.com/mcp"}, nil); err != nil {
			t.Fatal(err)
		}
	}
	daemon(t, cfg)
	out := mustCLI(t, "export")
	if a, b, c := strings.Index(out, `"svc-1"`), strings.Index(out, `"svc-2"`), strings.Index(out, `"svc-10"`); a > b || b > c {
		t.Errorf("order:\n%s", out)
	}
}

// Entries written before the listen address changed are still CoatCheck's,
// and move to the new address. Another daemon's entries stay as written.
func TestExportAfterListenChanges(t *testing.T) {
	cfg := exportConfig(t)
	file := filepath.Join(t.TempDir(), "mcp.json")
	moved := func(name, address string) string {
		return strings.Replace(cfg.Endpoint(cfg.Server(name)), config.DefaultListen, address, 1)
	}
	writeJSON(t, file, `{"mcpServers": {
		"linear": {"type": "http", "url": "`+moved("linear", "127.0.0.1:7000")+`"},
		"other": {"type": "http", "url": "http://127.0.0.1:7000/v1/mcp/other-0123456789ab"}
	}}`, 0o600)
	if out, err := runExport(t, "--path", file, "--profile", "work"); err != nil || out != "updated linear\n" {
		t.Fatalf("export = %v %q", err, out)
	}
	servers, _ := parsed(t, file)
	if !sameJSON(servers["linear"], json.RawMessage(entry(cfg, "linear"))) || servers["other"] == nil {
		t.Errorf("servers: %v", servers)
	}

	// The same server on another host is not this daemon's.
	writeJSON(t, file, `{"mcpServers": {"linear": {"type": "http", "url": "`+moved("linear", "192.0.2.1:7777")+`"}}}`, 0o600)
	if _, err := runExport(t, "--path", file, "--profile", "work"); err == nil || !strings.Contains(err.Error(), "isn't CoatCheck's") {
		t.Errorf("another host: %v", err)
	}
}

// olderDaemon makes the daemon's export answer carry order instead of the
// order it computed, or none when order is "", as a daemon before 0.4 does.
func olderDaemon(t *testing.T, order string) {
	t.Helper()
	served := http.DefaultTransport
	field := regexp.MustCompile(`,?"order":\[[^\]]*\]`)
	if order != "" {
		order = `,"order":` + order
	}
	http.DefaultTransport = routeTransport(func(r *http.Request) (*http.Response, error) {
		res, err := served.RoundTrip(r)
		if err != nil {
			return nil, err
		}
		body, err := io.ReadAll(res.Body)
		if err != nil {
			return nil, err
		}
		body = field.ReplaceAllLiteral(body, []byte(order))
		res.Body, res.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
		res.Header.Del("Content-Length")
		return res, nil
	})
	t.Cleanup(func() { http.DefaultTransport = served })
}

// Export never writes or prints from an answer whose order doesn't list
// each exported server once: it would remove the ones left out.
func TestExportNeedsTheOrder(t *testing.T) {
	for _, order := range []string{"", `[]`, `["alpha","linear","notion"]`, `["alpha","linear","notion","solo","solo"]`, `["alpha","linear","notion","solo","zed"]`} {
		cfg := exportConfig(t)
		olderDaemon(t, order)
		file := filepath.Join(t.TempDir(), "mcp.json")
		content := `{"mcpServers": {"notion": ` + entry(cfg, "notion") + `}}`
		writeJSON(t, file, content, 0o600)
		for _, args := range [][]string{nil, {"--path", file, "--dry-run"}, {"--path", file}} {
			out, err := runExport(t, args...)
			if err == nil || !strings.Contains(errorLine(err), "sent an export whose order doesn't list each server once, as an older version does; left everything unchanged; next: brew services restart coatcheck") || out != "" {
				t.Errorf("order %s, %v = %v %q", order, args, err, out)
			}
		}
		if raw, _ := os.ReadFile(file); string(raw) != content {
			t.Errorf("order %s: wrote %s", order, raw)
		}
	}
}
