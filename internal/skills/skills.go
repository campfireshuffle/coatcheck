// Package skills serves a folder of Agent Skills over the MCP Skills
// extension (io.modelcontextprotocol/skills). The folder is read once, at
// Load; requests are answered from that snapshot, so the bytes served are the
// bytes hashed.
package skills

import (
	"crypto/sha256"
	"encoding/hex"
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

	"golang.org/x/text/unicode/norm"
	"gopkg.in/yaml.v3"
)

// Spec limits per skill, SKILL.md included.
const (
	maxFiles = 512
	maxBytes = 16 << 20
)

// Set is an immutable snapshot of every valid skill in one folder.
type Set struct {
	skills  []*skill
	skipped []string         // "folder: reason", in folder order
	files   map[string]*file // by URI
	handler http.Handler
}

type skill struct {
	URI         string         `json:"uri"`
	Frontmatter map[string]any `json:"frontmatter"`
	Resources   []resource     `json:"resources"`
}

type resource struct {
	URI    string `json:"uri"`
	Digest string `json:"digest"`
	Size   int    `json:"size"`
}

type file struct {
	uri, name, mime string
	data            []byte
}

// Load reads dir ("~" expands to the home folder) and fails unless it holds
// at least one valid skill. Invalid skills are skipped; Skipped says why.
func Load(dir string) (*Set, error) {
	root, err := expand(dir)
	if err != nil {
		return nil, err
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
	fsys := r.FS()
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", dir, err)
	}
	set := &Set{files: map[string]*file{}}
	for _, e := range entries {
		// Hidden folders (.git) are not meant to be skills, and loose files are not skills.
		if hidden(e.Name()) || !e.IsDir() && e.Type()&fs.ModeSymlink == 0 {
			continue
		}
		var s *skill
		var files []*file
		var err error
		if e.IsDir() {
			s, files, err = loadSkill(fsys, e.Name())
		} else {
			// A link could name any folder, so it is skipped like an invalid skill.
			err = errors.New("is a link, not a folder")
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
		for _, f := range files {
			set.files[f.uri] = f
		}
	}
	if len(set.skills) == 0 {
		if len(set.skipped) == 0 {
			return nil, fmt.Errorf("no valid skill in %s", dir)
		}
		return nil, fmt.Errorf("no valid skill in %s (%s)", dir, strings.Join(set.skipped[:min(2, len(set.skipped))], "; "))
	}
	return set, set.serve()
}

// Skipped lists the skills Load left out, each as "folder: reason".
func (s *Set) Skipped() []string { return s.skipped }

func expand(dir string) (string, error) {
	if dir == "~" || strings.HasPrefix(dir, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(home, dir[1:])
	}
	if !filepath.IsAbs(dir) {
		return "", fmt.Errorf("folder %s must be absolute or start with ~/", dir)
	}
	return dir, nil
}

func hidden(name string) bool { return strings.HasPrefix(name, ".") }

func loadSkill(fsys fs.FS, name string) (*skill, []*file, error) {
	// URIs carry the normalized name, which validate requires the frontmatter to match.
	prefix := "skill://" + norm.NFKC.String(name) + "/"
	s := &skill{URI: prefix + "SKILL.md"}
	var files []*file
	total := 0
	err := fs.WalkDir(fsys, name, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p != name && hidden(d.Name()) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		// A symlink could name a hidden or outside file, so a skill holding one is invalid.
		if !d.Type().IsRegular() {
			return fmt.Errorf("%s is not a regular file", p)
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if len(files) == maxFiles || total+int(info.Size()) > maxBytes {
			return fmt.Errorf("over %d files or %d bytes", maxFiles, maxBytes)
		}
		data, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		total += len(data)
		rel := strings.TrimPrefix(p, name+"/")
		f := &file{uri: prefix + escape(rel), name: rel, mime: mimeType(rel, data), data: data}
		files = append(files, f)
		sum := sha256.Sum256(data)
		s.Resources = append(s.Resources, resource{URI: f.uri, Digest: "sha256:" + hex.EncodeToString(sum[:]), Size: len(data)})
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	i := slices.IndexFunc(files, func(f *file) bool { return f.uri == s.URI })
	if i < 0 {
		return nil, nil, errors.New("no SKILL.md")
	}
	front, err := frontmatter(files[i].data)
	if err != nil {
		return nil, nil, err
	}
	if err := validate(front, name); err != nil {
		return nil, nil, err
	}
	s.Frontmatter = front
	return s, files, nil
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
		if c, ok := c.(string); !ok || len(c) > 500 {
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
	v, err := strict(doc.Content[0])
	if err != nil {
		return nil, err
	}
	front, ok := v.(map[string]any)
	if !ok {
		return nil, errors.New("frontmatter is not a mapping")
	}
	return front, nil
}

func strict(n *yaml.Node) (any, error) {
	if n.Kind == yaml.AliasNode || n.Anchor != "" || n.Style&(yaml.TaggedStyle|yaml.FlowStyle) != 0 {
		return nil, errors.New("frontmatter uses flow style, an anchor, an alias or a tag")
	}
	switch n.Kind {
	case yaml.SequenceNode:
		list := []any{}
		for _, c := range n.Content {
			v, err := strict(c)
			if err != nil {
				return nil, err
			}
			list = append(list, v)
		}
		return list, nil
	case yaml.MappingNode:
		m := map[string]any{}
		for i := 0; i < len(n.Content); i += 2 {
			k, err := strict(n.Content[i])
			key, ok := k.(string)
			if err != nil || !ok {
				return nil, errors.New("frontmatter key is not a plain string")
			}
			if _, dup := m[key]; dup {
				return nil, fmt.Errorf("frontmatter repeats key %s", key)
			}
			if m[key], err = strict(n.Content[i+1]); err != nil {
				return nil, err
			}
		}
		return m, nil
	}
	if n.Style&(yaml.SingleQuotedStyle|yaml.DoubleQuotedStyle|yaml.LiteralStyle|yaml.FoldedStyle) == 0 && strings.Contains(n.Value, tabMark) {
		return nil, errors.New("frontmatter has a tab outside a quoted or block scalar")
	}
	return strings.ReplaceAll(n.Value, tabMark, "\t"), nil
}

func escape(rel string) string {
	parts := strings.Split(rel, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return strings.Join(parts, "/")
}

func mimeType(name string, data []byte) string {
	switch {
	case path.Ext(name) == ".md":
		return "text/markdown"
	case utf8.Valid(data):
		return "text/plain"
	default:
		return "application/octet-stream"
	}
}
