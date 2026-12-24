// Package skills serves a folder of Agent Skills over the MCP Skills
// extension (io.modelcontextprotocol/skills). The folder is read once, at
// Load; requests are answered from that snapshot, so the bytes served are the
// bytes hashed.
package skills

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/text/unicode/norm"
	"gopkg.in/yaml.v3"

	"github.com/campfireshuffle/coatcheck/internal/files"
)

// Spec limits per skill, SKILL.md included.
const (
	maxFiles = 512
	maxBytes = 16 << 20
)

// Set is an immutable snapshot of every valid skill in one folder.
type Set struct {
	skills  []*skill
	skipped []string // "folder: reason", in folder order
	handler http.Handler
}

type skill struct {
	URI         string         `json:"uri"`
	Frontmatter map[string]any `json:"frontmatter"`
	Resources   []resource     `json:"resources"`
}

type resource struct {
	URI      string `json:"uri"`
	Digest   string `json:"digest"`
	Size     int    `json:"size"`
	name     string // its path in the skill's folder
	contents *mcp.ResourceContents
}

// Load reads dir ("~" expands to the home folder) and fails unless it holds
// at least one valid skill. Invalid skills are skipped; Skipped says why.
func Load(dir string) (*Set, error) {
	root, err := files.ExpandHome(dir)
	if err != nil {
		return nil, err
	}
	if !filepath.IsAbs(root) {
		return nil, fmt.Errorf("folder %s must be absolute or start with ~/", dir)
	}
	info, err := os.Stat(root)
	if err != nil {
		return nil, fmt.Errorf("folder %s not found", dir)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%s is a file, not a folder", dir)
	}
	r, err := os.OpenRoot(root)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", dir, err)
	}
	defer r.Close()
	entries, err := fs.ReadDir(r.FS(), ".")
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", dir, err)
	}
	set := &Set{}
	for _, e := range entries {
		// Hidden folders (.git) are not meant to be skills, and loose files are not skills.
		if hidden(e.Name()) || !e.IsDir() && e.Type()&fs.ModeSymlink == 0 {
			continue
		}
		// A link could name any folder, so it is skipped like an invalid skill.
		s, err := (*skill)(nil), errors.New("is a link, not a folder")
		if e.IsDir() {
			s, err = loadSkill(r.FS(), e.Name())
		}
		if err == nil && slices.ContainsFunc(set.skills, func(x *skill) bool { return x.URI == s.URI }) {
			err = errors.New("another folder has the same normalized name")
		}
		if err != nil {
			slog.Warn("skipping skill", "folder", dir, "skill", e.Name(), "reason", err)
			set.skipped = append(set.skipped, e.Name()+": "+err.Error())
			continue
		}
		set.skills = append(set.skills, s)
	}
	if len(set.skills) > 0 {
		return set, set.serve()
	}
	why := ""
	if len(set.skipped) > 0 {
		why = " (" + strings.Join(set.skipped[:min(2, len(set.skipped))], "; ") + ")"
	}
	return nil, fmt.Errorf("no valid skill in %s%s", dir, why)
}

// Skipped lists the skills Load left out, each as "folder: reason".
func (s *Set) Skipped() []string { return s.skipped }

func hidden(name string) bool { return strings.HasPrefix(name, ".") }

func loadSkill(fsys fs.FS, name string) (*skill, error) {
	// URIs carry the normalized name, which validate requires the frontmatter to match.
	prefix := "skill://" + norm.NFKC.String(name) + "/"
	s := &skill{URI: prefix + "SKILL.md"}
	var front []byte
	total := 0
	err := fs.WalkDir(fsys, name, func(p string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case p != name && hidden(d.Name()) && d.IsDir():
			return fs.SkipDir
		case d.IsDir() || hidden(d.Name()):
			return nil
		// A symlink could name a hidden or outside file, so a skill holding one is invalid.
		case !d.Type().IsRegular():
			return fmt.Errorf("%s is not a regular file", p)
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if len(s.Resources) == maxFiles || total+int(info.Size()) > maxBytes {
			return fmt.Errorf("over %d files or %d bytes", maxFiles, maxBytes)
		}
		data, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		total += len(data)
		rel := strings.TrimPrefix(p, name+"/")
		if rel == "SKILL.md" {
			front = data
		}
		uri := prefix + strings.ReplaceAll(url.PathEscape(rel), "%2F", "/")
		sum := sha256.Sum256(data)
		s.Resources = append(s.Resources, resource{uri, fmt.Sprintf("sha256:%x", sum), len(data), rel, contents(uri, data)})
		return nil
	})
	if err != nil {
		return nil, err
	}
	if front == nil {
		return nil, errors.New("no SKILL.md")
	}
	if s.Frontmatter, err = frontmatter(front); err != nil {
		return nil, err
	}
	return s, validate(s.Frontmatter, name)
}

// fields are the frontmatter keys Agent Skills defines; any other key is invalid.
var fields = []string{"name", "description", "license", "allowed-tools", "metadata", "compatibility"}

var sep2640Name = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,62}[a-z0-9])?$`)

// validate accepts a conservative subset of skills-ref and MCP SEP-2640.
// Byte limits and visible ASCII in descriptions may skip rare valid skills.
func validate(front map[string]any, folder string) error {
	for k := range front {
		if !slices.Contains(fields, k) {
			return fmt.Errorf("unexpected frontmatter field %s", k)
		}
	}
	raw, _ := front["name"].(string)
	if !sep2640Name.MatchString(raw) || strings.Contains(raw, "--") {
		return errors.New("name must match the MCP SEP-2640 naming rule")
	}
	if raw != norm.NFKC.String(folder) {
		return fmt.Errorf("frontmatter name %s does not match the folder", raw)
	}
	if d, _ := front["description"].(string); len(d) > 1024 || !strings.ContainsFunc(d, func(r rune) bool { return r > ' ' && r < 0x7f }) {
		return errors.New("description must contain visible ASCII and be at most 1024 bytes")
	}
	if c, ok := front["compatibility"]; ok {
		if c, text := c.(string); !text || len(c) > 500 {
			return errors.New("compatibility must be at most 500 bytes")
		}
	}
	return nil
}

// tabMark stands in for tabs while parsing. StrictYAML allows a tab only
// inside a quoted or block scalar or a comment; yaml.v3 also takes tabs as
// separators, but not a printable character, so a mark left in a plain scalar,
// or a parse the mark breaks, was a tab StrictYAML rejects.
const tabMark = "\uE000"

// frontmatter reads SKILL.md as skills-ref does: the UTF-8 text between the
// first two "---", parsed as StrictYAML. Every scalar is a string; flow
// collections, anchors, aliases, tags, duplicate keys and further documents
// are errors.
func frontmatter(data []byte) (map[string]any, error) {
	if !utf8.Valid(data) {
		return nil, errors.New("SKILL.md is not UTF-8")
	}
	parts := strings.SplitN(string(data), "---", 3)
	if len(parts) < 3 || parts[0] != "" {
		return nil, errors.New("SKILL.md does not start with --- frontmatter")
	}
	if strings.Contains(parts[1], "\t") && strings.Contains(parts[1], tabMark) {
		return nil, errors.New("frontmatter holds both tabs and U+E000")
	}
	dec := yaml.NewDecoder(strings.NewReader(strings.ReplaceAll(parts[1], "\t", tabMark)))
	var doc, extra yaml.Node
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("frontmatter: %w", err)
	}
	if dec.Decode(&extra) != io.EOF {
		return nil, errors.New("frontmatter holds more than one document")
	}
	if doc.Content[0].Kind != yaml.MappingNode {
		return nil, errors.New("frontmatter is not a mapping")
	}
	if err := strict(&doc); err != nil {
		return nil, err
	}
	var front map[string]any
	if err := doc.Decode(&front); err != nil {
		return nil, errors.New("frontmatter: " + strings.Join(strings.Fields(err.Error()), " ")) // on one line
	}
	return front, nil
}

// strict refuses the YAML under n that StrictYAML does, and makes its
// scalars strings with their tabs back. Decoding refuses duplicate keys.
func strict(n *yaml.Node) error {
	if n.Kind == yaml.AliasNode || n.Anchor != "" || n.Style&(yaml.TaggedStyle|yaml.FlowStyle) != 0 {
		return errors.New("frontmatter uses flow style, an anchor, an alias or a tag")
	}
	if n.Kind == yaml.ScalarNode {
		if n.Style&(yaml.SingleQuotedStyle|yaml.DoubleQuotedStyle|yaml.LiteralStyle|yaml.FoldedStyle) == 0 && strings.Contains(n.Value, tabMark) {
			return errors.New("frontmatter has a tab outside a quoted or block scalar")
		}
		n.Tag, n.Value = "!!str", strings.ReplaceAll(n.Value, tabMark, "\t")
	}
	for i, c := range n.Content {
		if n.Kind == yaml.MappingNode && i%2 == 0 && c.Kind != yaml.ScalarNode {
			return errors.New("frontmatter key is not a plain string")
		}
		if err := strict(c); err != nil {
			return err
		}
	}
	return nil
}

// contents is the file at uri as resources/read serves it.
func contents(uri string, data []byte) *mcp.ResourceContents {
	c := &mcp.ResourceContents{URI: uri, MIMEType: "text/plain"}
	if utf8.Valid(data) {
		c.Text = string(data)
	} else {
		c.MIMEType, c.Blob = "application/octet-stream", data
	}
	if path.Ext(uri) == ".md" {
		c.MIMEType = "text/markdown"
	}
	return c
}
