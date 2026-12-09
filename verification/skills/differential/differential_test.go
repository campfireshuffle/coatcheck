// Package differential checks that skills.Load accepts only skills-ref and
// SEP-2640-valid skills, and does not reject ordinary skill shapes.
package differential

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/campfireshuffle/coatcheck/internal/skills"
)

// skillsRef pins the reference validator and the YAML library it resolves.
var skillsRef = []string{
	"run", "--no-project", "--python", "3.13",
	"--with", "skills-ref @ git+https://github.com/agentskills/agentskills@83021e2be457a9b6679148719c1f6074f0ad975e#subdirectory=skills-ref",
	"--with", "strictyaml==1.7.3", "--with", "click==8.3.1",
	"python", "oracle.py",
}

const seed = 12

type skillCase struct {
	folder string
	body   string
}

func skill(name, rest string) skillCase {
	return skillCase{name, "---\nname: " + name + "\ndescription: Valid.\n" + rest + "---\nInstructions.\n"}
}

// fixed holds known hard cases plus the edges of each rule.
func fixed() []skillCase {
	long := func(n int, s string) string { return strings.Repeat(s, n) }
	return []skillCase{
		skill("code-review", ""), skill("a", ""), skill("0", ""), skill("a-0", ""),
		skill("ｆｏｏ", ""),
		skill("bad--name", ""),
		skill("-lead", ""), skill("trail-", ""), skill("Upper", ""), skill("under_score", ""), skill("dot.name", ""),
		skill(long(64, "a"), ""), skill(long(65, "a"), ""), skill(long(64, "é"), ""), skill(long(65, "é"), ""),
		{"long-description", "---\nname: long-description\ndescription: " + long(1025, "é") + "\n---\n"},
		{"at-limits", "---\nname: at-limits\ndescription: " + long(1024, "é") + "\ncompatibility: " + long(500, "x") + "\n---\n"},
		skill("long-compatibility", "compatibility: "+long(501, "x")+"\n"),
		skill("unicode-compatibility", "compatibility: "+long(500, "é")+"\n"),
		skill("unicode-compatibility", "compatibility: "+long(501, "é")+"\n"),
		{"review", "---\nname: review\ndescription: \"\\x1c\\x1d\\x1e\\x1f\"\n---\n"},
		{"review", "---\nname: review\ndescription: Valid. \ue000\n---\n"},
		{"review", "---\nname: review\ndescription: 'Valid.\t\ue000'\n---\n"},
		{"ascii-limits", "---\nname: ascii-limits\ndescription: " + long(1024, "x") + "\ncompatibility: " + long(500, "x") + "\n---\n"},
		skill("empty-compatibility", "compatibility: ''\n"),
		skill("number-metadata", "metadata:\n  version: 1\n"),
		skill("nan-metadata", "metadata: {value: .nan}\n"),
		skill("nan-block", "metadata:\n  value: .nan\n"),
		skill("weight", "weight: .nan\n"),
		skill("café", ""), skill("日本語", ""), skill("данные", ""),
		{"cafe\u0301", "---\nname: café\ndescription: Valid.\n---\n"},
		{"café", "---\nname: cafe\u0301\ndescription: Valid.\n---\n"},
		{"ｆｏｏ", "---\nname: foo\ndescription: Valid.\n---\n"},
		{"ﬁle", "---\nname: file\ndescription: Valid.\n---\n"},
		skill("review", "allowed-tools: [Read, Write]\n"),
		skill("review", "allowed-tools: {tool: Read}\n"),
		skill("review", "license: [MIT]\n"),
		skill("review", "allowed-tools:\n  - Read\n  - Write\n"),
		skill("review", "allowed-tools: Read Write\nlicense: MIT\n"),
		{"review", "\ufeff---\r\nname: review\r\ndescription: Valid.\r\n---\r\nBody"},
		{"review", "---\r\nname: review\r\ndescription: Valid.\r\n---\r\nBody"},
		{"review", "---\rname: review\rdescription: Valid.\r---\rBody"},
		{"review", "---\nname: review\ndescription: \"Line\r\n  two.\"\n---\n"},
		{"review", "---\nname: review\ndescription: &desc Valid.\nmetadata: {note: *desc}\n---\n"},
		{"review", "---\nname: review\ndescription: Valid.\nmetadata:\n  <<: &defaults {author: me}\n  version: '1'\n---\n"},
		{"review", "---\nname: review\ndescription: first\ndescription: second\n---\n"},
		{"review", "---\nname: review\ndescription: Valid.\nmetadata: &loop {loop: *loop}\n---\n"},
		{"review", "---\nname: review\n---\n"},
		{"review", "---\nname: review\ndescription: null\n---\n"},
		{"review", "---\nname: review\ndescription: ~\n---\n"},
		{"review", "---\nname: review\ndescription:\n---\n"},
		{"review", "---\nname: review\ndescription: '   '\n---\n"},
		{"review", "---\nname: review\ndescription: Valid.\nmetadata: {1: value}\n---\n"},
		{"review", "---\nname: review\ndescription: Valid.\nmetadata:\n  1: value\n---\n"},
		{"review", "---\nname: review\ndescription: " + long(1<<20, "a") + "\n---\n"},
		{"review", "---\nname: review\ndescription: !!str Valid.\n---\n"},
		{"review", "---\nname: ' review '\ndescription: Valid.\n---\n"},
		{"review", "---\nname: review\ndescription: a---b\n---\n"},
		{"review", "---\nname: review\ndescription: Valid.\n"},
		{"review", "---\n---\n"},
		{"review", "---\n- name\n---\n"},
		{"review", "---\nname: review\ndescription:\n  - a\n---\n"},
		{"review", "---\nname: review\ndescription: |\n  Line one.\n  Line two.\n---\n"},
		{"review", "---\nname: review\ndescription: Valid.\n...\nx: y\n---\n"},
		{"review", "---\nname: review\ndescription:\tValid.\n---\n"},
		{"review", "---\nname: review\ndescription: \"\\x01\"\n---\n"},
		{"review", "---\nname: review\ndescription: Valid.\n---\n\xff"},
		{"review", "# no frontmatter\n"},
		{"review", "---\nname: review\ndescription: 'Tab\tquoted.'\n---\n"},
		{"review", "---\nname: review\ndescription: |\n  Tab\tblock.\n---\n"},
		{"review", "---\nname: review\ndescription: Valid. # tab\tcomment\n---\n"},
		{"review", "---\nname: review\ndescription: Tab\tplain.\n---\n"},
		{"review", "---\nname: review\ndescription: Valid.\t\n---\n"},
		{"123", "---\nname: 123\ndescription: 5\n---\n"},
		{"true", "---\nname: true\ndescription: yes\n---\n"},
		{"other", "---\nname: review\ndescription: Valid.\n---\n"},
		{"ⅷ", "---\nname: ⅷ\ndescription: Valid.\n---\n"},
		{"½", "---\nname: ½\ndescription: Valid.\n---\n"},
		{"ǆ", "---\nname: ǅ\ndescription: Valid.\n---\n"},
	}
}

// Pieces the random cases are built from: name characters across the rules
// (cased, uncased, combining, compatibility forms, punctuation), quoting
// styles, and field lines valid and not.
var (
	nameRunes = []string{"a", "b", "k", "z", "0", "9", "-", "a", "s", "e", "o", "r", "t", "n", "日", "д", "é", "e\u0301", "\u0301", "ß", "日", "д", "Д", "A", "ｆ", "ﬁ", "½", "٣", "ª", "_", ".", " ", "İ", "ǅ", "Ⅷ", "ⅷ", "²", "\u00a0"}
	quotes    = []func(string) string{
		func(s string) string { return s },
		func(s string) string { return "'" + s + "'" },
		func(s string) string { return fmt.Sprintf("%q", s) },
	}
	extraLines = []string{
		"license: MIT\n", "license: [MIT]\n", "license:\n  - MIT\n",
		"allowed-tools: Read\n", "allowed-tools: [Read]\n", "allowed-tools:\n  - Read\n",
		"compatibility: Needs git.\n", "compatibility: ''\n", "compatibility:\n  - git\n",
		"metadata:\n  author: me\n", "metadata: {a: b}\n", "metadata: plain\n", "metadata:\n  n: 1\n  deep:\n    k: v\n",
		"version: 1\n", "x: &a 1\n", "metadata:\n  k: !!int 1\n", "# comment\n", "# tab\tcomment\n", "license:\tMIT\n", "license: 'M\tIT'\n", "license: M\tIT\n", "", "", "",
	}
	descriptions = []string{"Valid.", "Valid.", "Valid.", "Does things.", "|\n  Tab\tinside.", "\"Tab\tquoted.\"", "Valid.\t", "", "' '", "a---b", "|\n  Block.", ">\n  Folded.", "\n  - list", "null", "5", "\"\\t\"", "# only comment", "Valid: colon"}
)

func random(r *rand.Rand) skillCase {
	var name strings.Builder
	runes := nameRunes
	if r.IntN(2) == 0 {
		runes = runes[:16] // letters, digits and hyphens only
	}
	for range 1 + r.IntN(8) {
		name.WriteString(runes[r.IntN(len(runes))])
	}
	if r.IntN(20) == 0 {
		name.WriteString(strings.Repeat("a", 60))
	}
	n := name.String()
	folder := n
	switch r.IntN(12) {
	case 0:
		folder = strings.ToUpper(n)
	case 1:
		folder = n + "x"
	}
	if strings.ContainsAny(folder, "/\x00") || folder == "." || folder == ".." || strings.TrimSpace(folder) == "" {
		folder = "f" + folder
		folder = strings.ReplaceAll(folder, "/", "")
	}
	var b strings.Builder
	b.WriteString("---\n")
	lines := []string{"name: " + quotes[r.IntN(len(quotes))](n) + "\n", "description: " + descriptions[r.IntN(len(descriptions))] + "\n"}
	for range r.IntN(3) {
		lines = append(lines, extraLines[r.IntN(len(extraLines))])
	}
	r.Shuffle(len(lines), func(i, j int) { lines[i], lines[j] = lines[j], lines[i] })
	if r.IntN(30) == 0 {
		lines = lines[1:]
	}
	b.WriteString(strings.Join(lines, ""))
	b.WriteString("---\nBody.\n")
	return skillCase{folder, b.String()}
}

// ordinary requires realistic instructions and optional-field shapes to load.
func ordinary() []skillCase {
	return []skillCase{
		skill("code-review", "license: MIT\nallowed-tools: Read Grep Glob\nmetadata:\n  author: platform-team\n  version: '1.0'\ncompatibility: Requires git and a POSIX shell.\n"),
		{"release-notes", "---\nname: release-notes\ndescription: >\n  Draft release notes from commits.\n  Use when preparing a release.\nlicense: Apache-2.0\n---\n# Release notes\n\n1. Read git log.\n2. Group changes by audience.\n"},
		{"data-analysis", "---\nname: data-analysis\ndescription: |\n  Inspect CSV files and summarize trends.\n  Report missing values before analysis.\nallowed-tools: Bash(python:*) Read\n---\nRun scripts/analyze.py on the provided input.\n"},
		skill("deploy", "compatibility: Requires Docker 24 or later and kubectl.\nmetadata:\n  team: infrastructure\n  repository: https://example.com/team/skills\n"),
	}
}

func TestSkillsRefSubsetAndOrdinaryAcceptance(t *testing.T) {
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.DiscardHandler))
	t.Cleanup(func() { slog.SetDefault(previous) })
	common := ordinary()
	edges := fixed()
	cases := append(common, edges...)
	r := rand.New(rand.NewPCG(seed, seed))
	for range 1000 {
		cases = append(cases, random(r))
	}
	corpus := t.TempDir()
	for i, c := range cases {
		dir := filepath.Join(corpus, fmt.Sprint(i), c.folder)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("case %d folder %q: %v", i, c.folder, err)
		}
		if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(c.body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command("uv", append(skillsRef, corpus)...)
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("skills-ref: %v", err)
	}
	var want map[string]struct{ Reference, SEP2640 bool }
	if err := json.Unmarshal(out, &want); err != nil || len(want) != len(cases) {
		t.Fatalf("skills-ref judged %d of %d cases: %v", len(want), len(cases), err)
	}
	accepted, referenceAccepted, nameRejected, served, ordinaryAccepted := 0, 0, 0, 0, 0
	for i, c := range cases {
		_, err := skills.Load(filepath.Join(corpus, fmt.Sprint(i)))
		verdict := want[fmt.Sprint(i)]
		ref := verdict.Reference && verdict.SEP2640
		if verdict.Reference {
			referenceAccepted++
			if !verdict.SEP2640 {
				nameRejected++
			}
		}
		if ref {
			accepted++
		}
		got := err == nil
		if got {
			served++
		}
		// Fixed ASCII cases protect every valid ASCII shape from earlier reviews.
		ascii := !strings.ContainsFunc(c.body+c.folder, func(r rune) bool { return r > 127 }) && !strings.Contains(c.body, `\x`)
		ordinary := i < len(common) || i < len(common)+len(edges) && ascii && ref
		if ordinary && got && ref {
			ordinaryAccepted++
		}
		if got && !ref || ordinary && (!got || !ref) {
			body := c.body
			if len(body) > 300 {
				body = body[:300] + "…"
			}
			t.Errorf("case %d: folder %q, skills-ref accepts=%v, SEP-2640 accepts=%v, Load error %v\n%q", i, c.folder, verdict.Reference, verdict.SEP2640, err, body)
		}
	}
	t.Logf("%d cases, %d accepted by skills-ref, %d excluded by SEP-2640, %d accepted by both, %d served, %d ordinary accepted", len(cases), referenceAccepted, nameRejected, accepted, served, ordinaryAccepted)
	if accepted == 0 || accepted == len(cases) || nameRejected == 0 {
		t.Fatal("corpus does not exercise both verdicts and their intersection")
	}
}
