package skills

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const reviewSkill = "---\nname: code-review\ndescription: Review code.\nmetadata:\n  version: \"1.0\"\n---\n\nRead `references/checklist.md`.\n"

func write(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// fixture holds one valid skill and every kind of entry that must not be served.
func fixture(t *testing.T) string {
	t.Helper()
	root, outside := t.TempDir(), t.TempDir()
	write(t, outside, map[string]string{"secret.md": "secret", "away/SKILL.md": "---\nname: away\ndescription: d\n---\n"})
	write(t, root, map[string]string{
		"code-review/SKILL.md":                reviewSkill,
		"code-review/references/checklist.md": "# Checklist\n",
		"code-review/logo.bin":                "\xff\xfe\x00binary",
		"code-review/.env":                    "TOKEN=1",
		"code-review/.git/config":             "x",
		"wrong-name/SKILL.md":                 "---\nname: other\ndescription: d\n---\n",
		"no-description/SKILL.md":             "---\nname: no-description\n---\n",
		"no-front/SKILL.md":                   "# no frontmatter\n",
		"leaky/SKILL.md":                      "---\nname: leaky\ndescription: d\n---\n",
		".hidden/SKILL.md":                    "---\nname: .hidden\ndescription: d\n---\n",
		"inner-link/SKILL.md":                 "---\nname: inner-link\ndescription: d\n---\n",
		"README.md":                           "not a skill",
	})
	links := map[string]string{
		filepath.Join(outside, "secret.md"): filepath.Join(root, "leaky", "secret.md"),
		filepath.Join(outside, "away"):      filepath.Join(root, "away"),
		"SKILL.md":                          filepath.Join(root, "inner-link", "alias.md"),
	}
	for target, link := range links {
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

type rpcError struct {
	Code    int
	Message string
}

func post(body string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	return r
}

func rpc(t *testing.T, h http.Handler, method string, params any) (map[string]any, *rpcError) {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, post(string(body)))
	var out struct {
		Result map[string]any
		Error  *rpcError
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("%s: %v: %s", method, err, w.Body)
	}
	if strings.HasPrefix(method, "skills/") && out.Result != nil && (out.Result["resultType"] != "complete" || out.Result["ttlMs"] == nil || out.Result["cacheScope"] == nil) {
		t.Errorf("%s result lacks resultType/ttlMs/cacheScope: %v", method, out.Result)
	}
	return out.Result, out.Error
}

func read(t *testing.T, h http.Handler, uri string) []byte {
	t.Helper()
	res, rerr := rpc(t, h, "resources/read", map[string]string{"uri": uri})
	if rerr != nil {
		t.Fatalf("read %s: %v", uri, rerr)
	}
	c := res["contents"].([]any)[0].(map[string]any)
	if blob, ok := c["blob"].(string); ok {
		data, err := base64.StdEncoding.DecodeString(blob)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	return []byte(c["text"].(string))
}

func TestServesOnlyValidSkillsInsideTheFolder(t *testing.T) {
	set, err := Load(fixture(t))
	if err != nil {
		t.Fatal(err)
	}
	res, _ := rpc(t, set, "skills/list", nil)
	skills := res["skills"].([]any)
	if len(skills) != 1 {
		t.Fatalf("skills = %v, want only code-review", skills)
	}
	entry := skills[0].(map[string]any)
	if entry["uri"] != "skill://code-review/SKILL.md" {
		t.Errorf("uri = %v", entry["uri"])
	}
	front, _ := json.Marshal(entry["frontmatter"])
	if string(front) != `{"description":"Review code.","metadata":{"version":"1.0"},"name":"code-review"}` {
		t.Errorf("frontmatter = %s", front)
	}
	var uris []string
	for _, r := range entry["resources"].([]any) {
		r := r.(map[string]any)
		uri := r["uri"].(string)
		uris = append(uris, uri)
		data := read(t, set, uri)
		sum := sha256.Sum256(data)
		if r["digest"] != "sha256:"+hex.EncodeToString(sum[:]) || int(r["size"].(float64)) != len(data) {
			t.Errorf("%s manifest %v does not match the %d bytes served", uri, r, len(data))
		}
	}
	want := []string{"skill://code-review/SKILL.md", "skill://code-review/logo.bin", "skill://code-review/references/checklist.md"}
	slices.Sort(uris)
	if !slices.Equal(uris, want) {
		t.Errorf("manifest = %v, want %v", uris, want)
	}
	if got := read(t, set, "skill://code-review/logo.bin"); string(got) != "\xff\xfe\x00binary" {
		t.Errorf("binary file = %q", got)
	}
	got, _ := rpc(t, set, "skills/get", map[string]string{"uri": "skill://code-review/SKILL.md"})
	if fmt.Sprint(got["skill"]) != fmt.Sprint(entry) {
		t.Errorf("skills/get = %v, want the list entry", got["skill"])
	}
	for _, uri := range []string{"skill://code-review/.env", "skill://code-review/../leaky/secret.md", "skill://leaky/secret.md", "skill://away/SKILL.md", "skill://wrong-name/SKILL.md", "skill://inner-link/SKILL.md"} {
		if _, rerr := rpc(t, set, "resources/read", map[string]string{"uri": uri}); rerr == nil || rerr.Code != -32602 {
			t.Errorf("read %s = %v, want -32602", uri, rerr)
		}
		if _, rerr := rpc(t, set, "skills/get", map[string]string{"uri": uri}); rerr == nil || rerr.Code != -32602 {
			t.Errorf("get %s = %v, want -32602", uri, rerr)
		}
	}
}

func TestServesTheSnapshotTakenAtLoad(t *testing.T) {
	root := fixture(t)
	set, err := Load(root)
	if err != nil {
		t.Fatal(err)
	}
	write(t, root, map[string]string{"code-review/references/checklist.md": "# Changed after load\n", "code-review/new.md": "new"})
	if got := read(t, set, "skill://code-review/references/checklist.md"); string(got) != "# Checklist\n" {
		t.Errorf("served %q, want the bytes read at load", got)
	}
	if _, rerr := rpc(t, set, "resources/read", map[string]string{"uri": "skill://code-review/new.md"}); rerr == nil {
		t.Error("a file added after load was served")
	}
}

func TestLimitsPerSkill(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{"big/SKILL.md": "---\nname: big\ndescription: d\n---\n", "small/SKILL.md": "---\nname: small\ndescription: d\n---\n"}
	for i := range maxFiles {
		files[fmt.Sprintf("big/f%03d.md", i)] = "x"
	}
	write(t, root, files)
	write(t, root, map[string]string{"huge/SKILL.md": "---\nname: huge\ndescription: d\n---\n" + strings.Repeat("x", maxBytes)})
	set, err := Load(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(set.skills) != 1 || set.skills[0].Frontmatter["name"] != "small" {
		t.Errorf("served %d skills, want only small", len(set.skills))
	}
}

func TestLoadFailsWithOneLine(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	write(t, home, map[string]string{"team/review/SKILL.md": "---\nname: review\ndescription: d\n---\n", "empty/README.md": "x", "file": "x"})
	if _, err := Load("~/team"); err != nil {
		t.Errorf("~/team: %v", err)
	}
	for dir, want := range map[string]string{
		"~/missing":                    "folder ~/missing not found",
		"~/file":                       "~/file is a file, not a folder",
		"~/empty":                      "no valid skill in ~/empty",
		"team":                         "folder team must be absolute or start with ~/",
		filepath.Join(home, "missing"): "folder " + filepath.Join(home, "missing") + " not found",
	} {
		if _, err := Load(dir); err == nil || err.Error() != want {
			t.Errorf("Load(%q) = %v, want %q", dir, err, want)
		}
	}
}

func TestSaysWhichSkillsItSkipped(t *testing.T) {
	root := t.TempDir()
	write(t, root, map[string]string{
		"good/SKILL.md":      "---\nname: good\ndescription: d\n---\n",
		"claude/SKILL.md":    "---\nname: claude\ndescription: d\nargument-hint: x\n---\n",
		"versioned/SKILL.md": "---\nname: versioned\ndescription: d\nversion: 1\n---\n",
		// Hidden folders are not skills and are not reported.
		".git/HEAD":        "ref: refs/heads/main\n",
		".github/SKILL.md": "---\nname: github\ndescription: d\n---\n",
		"README.md":        "not a skill",
	})
	// A linked skill is not served, but is listed.
	if err := os.Symlink(filepath.Join(root, "good"), filepath.Join(root, "linked")); err != nil {
		t.Fatal(err)
	}
	set, err := Load(root)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"claude: unexpected frontmatter field argument-hint", "linked: is a link, not a folder", "versioned: unexpected frontmatter field version"}
	if !slices.Equal(set.Skipped(), want) {
		t.Errorf("Skipped() = %q, want %q", set.Skipped(), want)
	}
	os.RemoveAll(filepath.Join(root, "good"))
	_, err = Load(root)
	if err == nil || err.Error() != "no valid skill in "+root+" ("+strings.Join(want[:2], "; ")+")" {
		t.Errorf("all skipped: %v", err)
	}
}

// Folder resources change only on a reload, so clients may cache them privately.
func TestFolderResourcesCarryCacheHints(t *testing.T) {
	set, err := Load(fixture(t))
	if err != nil {
		t.Fatal(err)
	}
	listed, _ := rpc(t, set, "resources/list", nil)
	read, _ := rpc(t, set, "resources/read", map[string]string{"uri": "skill://code-review/SKILL.md"})
	for name, res := range map[string]map[string]any{"resources/list": listed, "resources/read": read} {
		if res["ttlMs"] != 60_000.0 || res["cacheScope"] != "private" {
			t.Errorf("%s ttlMs=%v cacheScope=%v, want 60000 private", name, res["ttlMs"], res["cacheScope"])
		}
	}
}

func TestProtocol(t *testing.T) {
	set, err := Load(fixture(t))
	if err != nil {
		t.Fatal(err)
	}
	init, _ := rpc(t, set, "initialize", map[string]any{"protocolVersion": "2025-06-18"})
	if init["protocolVersion"] != "2025-06-18" {
		t.Errorf("initialize negotiated %v", init["protocolVersion"])
	}
	init, _ = rpc(t, set, "initialize", map[string]any{"protocolVersion": "1999-01-01"})
	if init["protocolVersion"] != "2025-11-25" {
		t.Errorf("unknown version negotiated %v", init["protocolVersion"])
	}
	// server/discover and the 2026-07-28 headers are the SDK's; verification/skills runs them.
	caps, _ := json.Marshal(init["capabilities"])
	if string(caps) != `{"extensions":{"io.modelcontextprotocol/skills":{}},"resources":{}}` {
		t.Errorf("initialize capabilities = %s", caps)
	}
	if res, rerr := rpc(t, set, "ping", nil); rerr != nil || res == nil {
		t.Errorf("ping = %v %v", res, rerr)
	}
	if res, _ := rpc(t, set, "tools/list", nil); len(res["tools"].([]any)) != 0 {
		t.Errorf("tools/list = %v, want none", res)
	}
	res, _ := rpc(t, set, "resources/list", nil)
	first := res["resources"].([]any)[0].(map[string]any)
	if first["uri"] != "skill://code-review/SKILL.md" || first["name"] != "code-review" || first["description"] != "Review code." || first["mimeType"] != "text/markdown" {
		t.Errorf("SKILL.md resource = %v", first)
	}

	w := httptest.NewRecorder()
	set.ServeHTTP(w, post(`{"jsonrpc":"2.0","method":"notifications/initialized"}`))
	if w.Code != http.StatusAccepted || w.Body.Len() != 0 {
		t.Errorf("notification = %d %q, want 202 and no body", w.Code, w.Body)
	}
	w = httptest.NewRecorder()
	set.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))
	if w.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET = %d, want 405", w.Code)
	}
	w = httptest.NewRecorder()
	set.ServeHTTP(w, post(`{`))
	if w.Code != http.StatusBadRequest {
		t.Errorf("bad JSON = %d %s", w.Code, w.Body)
	}
}

func TestRejectsSymlinksInsideASkill(t *testing.T) {
	root := t.TempDir()
	write(t, root, map[string]string{"review/SKILL.md": "---\nname: review\ndescription: d\n---\n", ".private/secret.txt": "PRIVATE"})
	if err := os.Symlink("../.private/secret.txt", filepath.Join(root, "review", "public.txt")); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(root); err == nil {
		t.Fatal("served a skill holding a symlink to a hidden file")
	}
}

func TestServesExactBytesWhateverTheExtension(t *testing.T) {
	root := t.TempDir()
	write(t, root, map[string]string{"review/SKILL.md": "---\nname: review\ndescription: d\n---\n", "review/reference.md": "a\xffz"})
	set, err := Load(root)
	if err != nil {
		t.Fatal(err)
	}
	if got := read(t, set, "skill://review/reference.md"); string(got) != "a\xffz" {
		t.Errorf("served %x, want 61ff7a", got)
	}
}

func TestSkipsSkillsTheSpecificationRejects(t *testing.T) {
	for _, tc := range []struct{ name, front string }{
		{"bad--name", "description: d"},
		{"long-description", "description: " + strings.Repeat("é", 1025)},
		{"long-compatibility", "description: d\ncompatibility: " + strings.Repeat("x", 501)},
		{"flow-tools", "description: d\nallowed-tools: [Read, Write]"},
		{"flow-tools-map", "description: d\nallowed-tools: {tool: Read}"},
		{"flow-license", "description: d\nlicense: [MIT]"},
		{"anchor", "description: &d d\nmetadata:\n  note: *d"},
		{"tab-separator", "description:\td"},
		{"unknown-field", "description: d\nversion: '1'"},
		{"not-a-number", "description: d\nweight: .nan"},
		{"infinite", "description: d\nweight: .inf"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			write(t, root, map[string]string{tc.name + "/SKILL.md": "---\nname: " + tc.name + "\n" + tc.front + "\n---\n"})
			if _, err := Load(root); err == nil {
				t.Fatal("accepted invalid frontmatter")
			}
		})
	}
	root := t.TempDir()
	write(t, root, map[string]string{"at-limits/SKILL.md": "---\nname: at-limits\ndescription: " + strings.Repeat("x", 1024) + "\ncompatibility: " + strings.Repeat("x", 500) + "\n---\n"})
	if _, err := Load(root); err != nil {
		t.Errorf("rejected frontmatter at the limits: %v", err)
	}
}

func TestSkipsConservativeValidationEdgesWithOneLogLine(t *testing.T) {
	for name, front := range map[string]string{
		"description-bytes":     "description: Text " + strings.Repeat("é", 510),
		"compatibility-bytes":   "description: Valid.\ncompatibility: " + strings.Repeat("é", 251),
		"non-ascii-description": "description: 日本語",
		"separators":            "description: \"\\x1c\\x1d\\x1e\\x1f\"",
	} {
		t.Run(name, func(t *testing.T) {
			var log bytes.Buffer
			previous := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
			t.Cleanup(func() { slog.SetDefault(previous) })
			root := t.TempDir()
			write(t, root, map[string]string{name + "/SKILL.md": "---\nname: " + name + "\n" + front + "\n---\n"})
			if _, err := Load(root); err == nil || strings.Count(log.String(), "\n") != 1 {
				t.Fatalf("Load error %v; expected rejection and one skip line, got %q", err, log.String())
			}
		})
	}
}

// The reference validator (skills-ref) reads every scalar as a string.
func TestServesOrdinarySkillsRefAccepts(t *testing.T) {
	for _, tc := range []struct{ folder, body, uri, front string }{
		{"ｆｏｏ", "---\nname: foo\ndescription: d\n---\n", "skill://foo/SKILL.md", `{"description":"d","name":"foo"}`},
		{"a", "---\nname: a\ndescription: d\n---\n", "skill://a/SKILL.md", `{"description":"d","name":"a"}`},
		{"review", "---\nname: review\ndescription: d\nallowed-tools: Read Write\nlicense: MIT\nmetadata:\n  version: 1\n---\n", "skill://review/SKILL.md",
			`{"allowed-tools":"Read Write","description":"d","license":"MIT","metadata":{"version":"1"},"name":"review"}`},
	} {
		t.Run(tc.folder, func(t *testing.T) {
			root := t.TempDir()
			write(t, root, map[string]string{tc.folder + "/SKILL.md": tc.body})
			set, err := Load(root)
			if err != nil {
				t.Fatal(err)
			}
			res, _ := rpc(t, set, "skills/list", nil)
			entry := res["skills"].([]any)[0].(map[string]any)
			front, _ := json.Marshal(entry["frontmatter"])
			if entry["uri"] != tc.uri || string(front) != tc.front {
				t.Errorf("entry %v %s, want %s %s", entry["uri"], front, tc.uri, tc.front)
			}
			if got := read(t, set, tc.uri); string(got) != tc.body {
				t.Errorf("served %q", got)
			}
		})
	}
}

func TestSkipsNamesOutsideSEP2640WithOneLogLine(t *testing.T) {
	var log bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	for _, name := range []string{"café", "日本語", "cafe\u0301", "ｆｏｏ", " review "} {
		t.Run(name, func(t *testing.T) {
			log.Reset()
			root := t.TempDir()
			write(t, root, map[string]string{"valid/SKILL.md": "---\nname: valid\ndescription: d\n---\n"})
			folder := strings.TrimSpace(name)
			write(t, root, map[string]string{folder + "/SKILL.md": "---\nname: '" + name + "'\ndescription: d\n---\n"})
			set, err := Load(root)
			if err != nil || len(set.skills) != 1 || set.skills[0].Frontmatter["name"] != "valid" || log.Len() == 0 {
				t.Fatalf("Load = %v, %v; log %q", set, err, log.String())
			}
			if strings.Count(log.String(), "\n") != 1 || !strings.Contains(log.String(), folder) || !strings.Contains(log.String(), "SEP-2640") {
				t.Errorf("want one skip line naming the folder and SEP-2640 reason, got %q", log.String())
			}
		})
	}
}

func TestServesOneSkillPerNormalizedName(t *testing.T) {
	root := t.TempDir()
	write(t, root, map[string]string{
		"foo/SKILL.md":      "---\nname: foo\ndescription: d\n---\n",
		"ｆｏｏ/SKILL.md":      "---\nname: foo\ndescription: d\n---\n",
		"ｆｏｏ/fullwidth.txt": "x",
	})
	set, err := Load(root)
	if err != nil {
		t.Fatal(err)
	}
	listed, _ := rpc(t, set, "resources/list", nil)
	if files := listed["resources"].([]any); len(set.skills) != 1 || len(set.skills[0].Resources) != len(files) {
		t.Errorf("served %d skills and %d files for one name", len(set.skills), len(files))
	}
}
