package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"

	"github.com/campfireshuffle/coatcheck/internal/server"
)

type exportCmd struct {
	server.ExportInput `embed:""`
	File               string `short:"f" type:"path" help:"Merge into the mcpServers in this file."`
	Overwrite          bool   `short:"o" help:"Replace the whole file with CoatCheck's servers."`
	DryRun             bool   `short:"d" help:"Show the change to the file without writing it."`
}

func (c exportCmd) Validate() error {
	if c.File == "" && (c.Overwrite || c.DryRun) {
		return errors.New("--overwrite and --dry-run need --file")
	}
	return c.ExportInput.Validate()
}

func (c exportCmd) Run(d *admin) error {
	var out server.ExportResult
	if err := d.call("export", c.ExportInput, &out); err != nil {
		return err
	}
	var servers []member
	for name, entry := range out.MCPServers {
		value, err := json.Marshal(entry)
		if err != nil {
			return err
		}
		servers = append(servers, member{name, value})
	}
	slices.SortFunc(servers, func(a, b member) int { return strings.Compare(a.name, b.name) })
	if c.File == "" {
		doc, _, err := merge([]byte(`{"mcpServers": {}}`), nil, servers, "", false)
		if err != nil {
			return err
		}
		_, err = os.Stdout.Write(document(doc))
		return err
	}
	return exportFile(c.File, d.listen, servers, c.Overwrite, c.DryRun)
}

// member is one key of a JSON object, in file order, with its value as written.
type member struct {
	name  string
	value json.RawMessage
}

type change struct{ verb, name, note string }

func (c change) String() string { return c.verb + " " + c.name + c.note }

// exportFile puts servers into path's mcpServers. Entries with an endpoint
// of the daemon at address are CoatCheck's: those not exported are removed.
// Everything else stays as written unless an exported name takes its place.
func exportFile(path, address string, servers []member, overwrite, dry bool) error {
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
	var dropped []change
	if overwrite {
		for _, m := range top {
			if m.name != "mcpServers" {
				dropped = append(dropped, change{"remove", m.name, " (top-level key)"})
				if raw, err = sjson.DeleteBytes(raw, key(m.name)); err != nil {
					return err
				}
			}
		}
	}
	if at < 0 {
		if raw, err = setRaw(raw, "mcpServers", []byte("{}")); err != nil {
			return err
		}
	}
	raw, changes, err := merge(raw, existing, servers, address, overwrite)
	if err != nil {
		return err
	}
	changes = append(changes, dropped...)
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
	if err := replace(target, mode, document(raw)); err != nil {
		return err
	}
	for _, c := range changes {
		c.verb = strings.TrimSuffix(c.verb, "e") + "ed"
		fmt.Println(c)
	}
	return nil
}

// merge edits doc's mcpServers: existing entries keep their place and new
// ones follow in order.
func merge(doc []byte, existing, servers []member, address string, overwrite bool) ([]byte, []change, error) {
	want := map[string]json.RawMessage{}
	for _, s := range servers {
		want[s.name] = s.value
	}
	var changes []change
	var err error
	done := map[string]bool{}
	for _, m := range existing {
		value, exported := want[m.name]
		path := "mcpServers." + key(m.name)
		switch {
		case exported && sameJSON(m.value, value):
		case exported && owned(m.value, address):
			// Only type and url are CoatCheck's; other keys are the user's settings.
			var updated []byte
			if updated, err = patch(m.value, value); err == nil && !sameJSON(m.value, updated) {
				changes = append(changes, change{"update", m.name, ""})
				doc, err = setRaw(doc, path, updated)
			}
		case exported:
			changes = append(changes, change{"replace", m.name, " (not CoatCheck's)"})
			doc, err = setRaw(doc, path, value)
		case overwrite || owned(m.value, address):
			changes = append(changes, change{"remove", m.name, ""})
			doc, err = sjson.DeleteBytes(doc, path)
		}
		if err != nil {
			return nil, nil, err
		}
		done[m.name] = true
	}
	for _, s := range servers {
		if !done[s.name] {
			changes = append(changes, change{"add", s.name, ""})
			if doc, err = setRaw(doc, "mcpServers."+key(s.name), s.value); err != nil {
				return nil, nil, err
			}
		}
	}
	return doc, changes, nil
}

// patch sets each key of fields in entry, leaving entry's other keys in place.
func patch(entry, fields json.RawMessage) ([]byte, error) {
	set, err := members(fields)
	for _, f := range set {
		if entry, err = setRaw(entry, key(f.name), f.value); err != nil {
			return nil, err
		}
	}
	return entry, err
}

// key is the sjson path of one literal object key. A leading colon is
// sjson's "force a key" modifier, so it is escaped like the rest.
func key(name string) string {
	escaped := gjson.Escape(name)
	if strings.HasPrefix(escaped, ":") {
		escaped = `\` + escaped
	}
	return escaped
}

// setRaw sets the value at a key path that exists or whose parent object does.
func setRaw(doc []byte, path string, value []byte) ([]byte, error) {
	if len(bytes.TrimSpace(doc)) == 0 {
		doc = []byte("{}")
	}
	return sjson.SetRawBytes(doc, path, value)
}

// owned says whether an entry is an endpoint of the daemon at address. The
// daemon binds the address its config names, so localhost there is the
// loopback IP here: any loopback host on the daemon's port is its own.
func owned(value json.RawMessage, address string) bool {
	var entry struct {
		URL string `json:"url"`
	}
	if json.Unmarshal(value, &entry) != nil {
		return false
	}
	u, err := url.Parse(entry.URL)
	if err != nil || u.Scheme != "http" || !strings.HasPrefix(u.Path, "/v1/mcp/") {
		return false
	}
	host, port, err := net.SplitHostPort(address)
	return err == nil && u.Port() == port && (strings.EqualFold(u.Hostname(), host) || loopback(u.Hostname()) && loopback(host))
}

func loopback(host string) bool {
	ip := net.ParseIP(host)
	return strings.EqualFold(host, "localhost") || ip != nil && ip.IsLoopback()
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

// replace swaps target for data in one rename, so readers see the old file
// or the new one. Its errors name target, never the temporary file.
func replace(target string, mode fs.FileMode, data []byte) error {
	err := swap(target, mode, data)
	var pathErr *fs.PathError
	var linkErr *os.LinkError
	switch {
	case err == nil:
		return nil
	case errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("folder %s not found", filepath.Dir(target))
	case errors.As(err, &pathErr):
		err = pathErr.Err
	case errors.As(err, &linkErr):
		err = linkErr.Err
	}
	return fmt.Errorf("write %s: %w", target, err)
}

func swap(target string, mode fs.FileMode, data []byte) error {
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
	if !gjson.ValidBytes(raw) {
		return nil, errors.New("invalid JSON")
	}
	object := gjson.ParseBytes(raw)
	if !object.IsObject() {
		return nil, errors.New("not a JSON object")
	}
	var out []member
	var err error
	object.ForEach(func(key, value gjson.Result) bool {
		if slices.ContainsFunc(out, func(m member) bool { return m.name == key.String() }) {
			err = fmt.Errorf("key %q appears twice", key.String())
			return false
		}
		out = append(out, member{key.String(), json.RawMessage(value.Raw)})
		return true
	})
	return out, err
}

// document is JSON as a file: 2-space indent and a trailing newline.
func document(raw []byte) []byte {
	var b bytes.Buffer
	json.Indent(&b, raw, "", "  ") // raw is valid JSON
	b.WriteByte('\n')
	return b.Bytes()
}
