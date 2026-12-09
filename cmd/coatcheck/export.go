package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/campfireshuffle/coatcheck/internal/config"
)

// listFlag collects every use of a repeatable option.
type listFlag []string

func (l *listFlag) String() string     { return strings.Join(*l, ",") }
func (l *listFlag) Set(v string) error { *l = append(*l, v); return nil }

func export(args []string) error {
	fs := newFlags("export", "Print MCP JSON for your servers, or write it into a harness's file.", "export --file ~/.cursor/mcp.json -p work")
	var profiles listFlag
	fs.Var(&profiles, "profile", "Only servers in `profile`; repeat for more")
	fs.alias("profile", "p")
	file := fs.String("file", "", "Merge into the mcpServers in `path`")
	fs.alias("file", "f")
	overwrite := fs.Bool("overwrite", false, "Replace the whole file with CoatCheck's servers")
	fs.alias("overwrite", "o")
	dry := dryRunFlag(fs)
	if err := fs.parse(args); err != nil {
		return err
	}
	if *file == "" && (*overwrite || *dry) {
		return errors.New("--overwrite and --dry-run need --file")
	}
	_, cfg, err := loadConfig()
	if err != nil {
		return err
	}
	servers, err := exported(cfg, profiles)
	if err != nil {
		return err
	}
	if *file == "" {
		_, err = os.Stdout.Write(document([]member{{"mcpServers", object(servers)}}))
		return err
	}
	return exportFile(*file, "http://"+cfg.Listen+"/v1/mcp/", servers, *overwrite, *dry)
}

// member is one key of a JSON object, in file order, with its value as written.
type member struct {
	name  string
	value json.RawMessage
}

// exported lists the servers in the chosen profiles (all when none), sorted by name.
func exported(cfg *config.Config, profiles []string) ([]member, error) {
	var ids []string
	for _, ref := range profiles {
		p := cfg.Profile(ref)
		if p == nil {
			return nil, fmt.Errorf("no profile %q", ref)
		}
		ids = append(ids, p.ID)
	}
	var out []member
	for _, s := range cfg.Servers {
		if len(ids) > 0 && !slices.ContainsFunc(cfg.ProfilesOf(s), func(id string) bool { return slices.Contains(ids, id) }) {
			continue
		}
		value, err := json.Marshal(struct {
			Type string `json:"type"`
			URL  string `json:"url"`
		}{"http", cfg.Endpoint(s)})
		if err != nil {
			return nil, err
		}
		out = append(out, member{s.Name, value})
	}
	slices.SortFunc(out, func(a, b member) int { return strings.Compare(a.name, b.name) })
	return out, nil
}

type change struct{ verb, name, note string }

func (c change) String() string { return c.verb + " " + c.name + c.note }

// exportFile puts servers into path's mcpServers. Entries whose url starts
// with base are CoatCheck's: those not exported are removed. Everything else
// stays as written unless an exported name takes its place.
func exportFile(path, base string, servers []member, overwrite, dry bool) error {
	target, mode, raw, err := readTarget(path)
	if err != nil {
		return err
	}
	top, err := members(raw)
	if err != nil {
		return fmt.Errorf("%s: %w; left it unchanged", path, err)
	}
	at := slices.IndexFunc(top, func(m member) bool { return m.name == "mcpServers" })
	var existing []member
	if at >= 0 {
		if existing, err = members(top[at].value); err != nil {
			return fmt.Errorf("%s: mcpServers: %w; left it unchanged", path, err)
		}
	}
	merged, changes := merge(existing, servers, base, overwrite)
	if overwrite {
		for _, m := range top {
			if m.name != "mcpServers" {
				changes = append(changes, change{"remove", m.name, " (top-level key)"})
			}
		}
		top = nil
	}
	if at >= 0 && !overwrite {
		top[at].value = object(merged)
	} else {
		top = append(top, member{"mcpServers", object(merged)})
	}
	if len(changes) == 0 {
		fmt.Println("no changes")
		return nil
	}
	if dry {
		for _, c := range changes {
			fmt.Println("would", c)
		}
		return nil
	}
	// Report changes only once they are on disk.
	if err := replace(target, mode, document(top)); err != nil {
		return err
	}
	for _, c := range changes {
		c.verb = strings.TrimSuffix(c.verb, "e") + "ed"
		fmt.Println(c)
	}
	return nil
}

// merge keeps existing entries in place and appends new ones in order.
func merge(existing, servers []member, base string, overwrite bool) ([]member, []change) {
	want := map[string]json.RawMessage{}
	for _, s := range servers {
		want[s.name] = s.value
	}
	var out []member
	var changes []change
	done := map[string]bool{}
	for _, m := range existing {
		value, exported := want[m.name]
		switch {
		case exported && sameJSON(m.value, value):
		case exported && owned(m.value, base):
			changes = append(changes, change{"update", m.name, ""})
			m.value = value
		case exported:
			changes = append(changes, change{"replace", m.name, " (not CoatCheck's)"})
			m.value = value
		case overwrite || owned(m.value, base):
			changes = append(changes, change{"remove", m.name, ""})
			continue
		}
		done[m.name] = true
		out = append(out, m)
	}
	for _, s := range servers {
		if !done[s.name] {
			changes = append(changes, change{"add", s.name, ""})
			out = append(out, s)
		}
	}
	return out, changes
}

func owned(value json.RawMessage, base string) bool {
	var entry struct {
		URL string `json:"url"`
	}
	return json.Unmarshal(value, &entry) == nil && strings.HasPrefix(entry.URL, base)
}

func sameJSON(a, b json.RawMessage) bool {
	var x, y any
	return json.Unmarshal(a, &x) == nil && json.Unmarshal(b, &y) == nil && reflect.DeepEqual(x, y)
}

// readTarget follows symlinks to the file that will be replaced. A missing
// file reads as empty, with the mode a new file gets.
func readTarget(path string) (target string, mode fs.FileMode, raw []byte, err error) {
	target, err = filepath.EvalSymlinks(path)
	if errors.Is(err, fs.ErrNotExist) {
		if _, lerr := os.Lstat(path); lerr == nil {
			return "", 0, nil, fmt.Errorf("%s is a link to a missing file", path)
		}
		return path, 0o644, nil, nil
	}
	if err != nil {
		return "", 0, nil, err
	}
	info, err := os.Stat(target)
	if err != nil {
		return "", 0, nil, err
	}
	raw, err = os.ReadFile(target)
	return target, info.Mode().Perm(), raw, err
}

// writeTemp is replaced in tests to fail partway through.
var writeTemp = func(f *os.File, data []byte) error {
	_, err := f.Write(data)
	return err
}

// replace swaps target for data in one rename, so readers see the old file or the new one.
func replace(target string, mode fs.FileMode, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(target), "."+filepath.Base(target)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := writeTemp(tmp, data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), target)
}

// members reads a JSON object's keys in order. Blank input is an empty object.
func members(raw []byte) ([]member, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil, errors.New("not a JSON object")
	}
	var out []member
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return nil, fmt.Errorf("invalid JSON: %w", err)
		}
		name := t.(string)
		if slices.ContainsFunc(out, func(m member) bool { return m.name == name }) {
			return nil, fmt.Errorf("key %q appears twice", name)
		}
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return nil, fmt.Errorf("invalid JSON: %w", err)
		}
		out = append(out, member{name, value})
	}
	if _, err := dec.Token(); err != nil {
		return nil, fmt.Errorf("invalid JSON: %w", err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("invalid JSON: data after the object")
	}
	return out, nil
}

// object writes members compactly; document indents the result.
func object(ms []member) json.RawMessage {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, m := range ms {
		if i > 0 {
			b.WriteByte(',')
		}
		enc := json.NewEncoder(&b)
		enc.SetEscapeHTML(false)
		enc.Encode(m.name) // a string always encodes
		b.WriteByte(':')
		b.Write(m.value)
	}
	b.WriteByte('}')
	return b.Bytes()
}

// document is an object as a file: 2-space indent and a trailing newline.
func document(ms []member) []byte {
	var b bytes.Buffer
	json.Indent(&b, object(ms), "", "  ") // object is valid JSON
	b.WriteByte('\n')
	return b.Bytes()
}
