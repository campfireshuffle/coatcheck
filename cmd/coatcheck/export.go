package main

import (
	"bytes"
	"cmp"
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
	"strconv"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
	"golang.org/x/sys/unix"

	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/campfireshuffle/coatcheck/internal/files"
	"github.com/campfireshuffle/coatcheck/internal/server"
)

type exportCmd struct {
	server.ExportInput `embed:""`
	Path               string `type:"path" help:"Merge into the mcpServers in this file. Other keys stay; one with a CoatCheck server's name is an error."`
	DryRun             bool   `help:"Show the change to the file without writing it."`
}

func (c exportCmd) Run(d *admin) error {
	if c.DryRun && c.Path == "" {
		return errors.New("--dry-run needs --path")
	}
	var out server.ExportResult
	if err := d.call("export", c.ExportInput, &out); err != nil {
		return err
	}
	servers, err := ordered(out, d)
	if err != nil {
		return err
	}
	if c.Path == "" {
		_, err := os.Stdout.Write(document([]byte(`{"mcpServers": ` + string(object(servers)) + `}`)))
		return err
	}
	return exportFile(c.Path, d.listen, servers, c.DryRun)
}

// ordered is the exported servers in out's order, which must list each once:
// the file's CoatCheck entries left out of it would be removed. A daemon of
// another version may send another order, or none.
func ordered(out server.ExportResult, d *admin) ([]member, error) {
	var servers []member
	for _, name := range out.Order {
		entry, listed := out.MCPServers[name]
		if !listed {
			break
		}
		delete(out.MCPServers, name)
		value, err := json.Marshal(entry)
		if err != nil {
			return nil, err
		}
		servers = append(servers, member{name: name, value: value})
	}
	if len(out.MCPServers) > 0 || len(servers) != len(out.Order) {
		return nil, d.otherVersion("left everything unchanged; ")
	}
	return servers, nil
}

// member is one key of a JSON object, in file order, with its value and,
// from a file, its key as written.
type member struct {
	name, key string
	value     json.RawMessage
}

type change struct{ verb, name, note string }

func (c change) String() string { return c.verb + " " + c.name + c.note }

// exportFile puts servers into path's mcpServers. Entries with an endpoint
// of the daemon at address are CoatCheck's: those not exported are removed.
// Everything else stays as written unless an exported name takes its place.
func exportFile(path, address string, servers []member, dry bool) error {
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
	merged, changes, err := merge(existing, servers, address)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if raw, err = setRaw(raw, "mcpServers", object(merged)); err != nil {
		return err
	}
	if len(changes) == 0 {
		fmt.Println("no changes")
		return nil
	}
	if dry {
		// Fail as the write would, without writing.
		if err := explain(target, unix.Access(filepath.Dir(target), unix.W_OK|unix.X_OK)); err != nil {
			return err
		}
		for _, c := range changes {
			fmt.Println("would", c)
		}
		return nil
	}
	// Report changes only once they are on disk, in one rename, so readers
	// see the old file or the new one.
	data := document(raw)
	if err := explain(target, files.ReplaceWith(target, mode, func(f *os.File) error { return writeTemp(f, data) })); err != nil {
		return err
	}
	for _, c := range changes {
		c.verb = strings.TrimSuffix(c.verb, "e") + "ed"
		fmt.Println(c)
	}
	return nil
}

// merge returns the mcpServers members after the export: existing entries
// keep their place and new ones follow in order. An entry of CoatCheck's
// under another name stands for its server; it moves to the server's new
// name only if its key is the name CoatCheck gave it.
func merge(existing, servers []member, address string) ([]member, []change, error) {
	want := map[string]json.RawMessage{}
	bySuffix := map[string]string{}
	for _, s := range servers {
		want[s.name] = s.value
		segment, _, _ := endpoint(s.value, "")
		bySuffix[config.Suffix(segment)] = s.name
	}
	served := map[string]bool{} // the exported names that have an entry
	for _, m := range existing {
		served[m.name] = want[m.name] != nil
	}
	var out []member
	var changes []change
	for _, m := range existing {
		segment, onHost, onPort := endpoint(m.value, address)
		name := bySuffix[config.Suffix(segment)]
		// An entry for an exported server on another port was written before
		// the listen address changed.
		owned := onPort || onHost && name != ""
		// The key CoatCheck wrote is the name in the endpoint it wrote.
		ours := owned && segment == m.name+"-"+config.Suffix(segment)
		if want[m.name] != nil {
			name = m.name
		}
		switch {
		case !owned && want[m.name] != nil:
			// Never take over an entry someone else wrote.
			return nil, nil, foreign(m, address)
		case !owned:
			out = append(out, m)
			continue
		case name == "" || ours && name != m.name && served[name]:
			changes = append(changes, change{"remove", m.name, ""})
			continue
		}
		// Only type and url are CoatCheck's; other keys are the user's settings.
		updated, err := patch(m.value, want[name])
		if err != nil {
			return nil, nil, err
		}
		changed := !sameJSON(m.value, updated)
		if changed {
			m.value = updated
		}
		if ours && name != m.name {
			changes = append(changes, change{"rename", m.name, " → " + name})
			m.name, m.key = name, ""
		} else if changed {
			changes = append(changes, change{"update", m.name, ""})
		}
		served[name] = true
		out = append(out, m)
	}
	for _, s := range servers {
		if !served[s.name] {
			changes = append(changes, change{"add", s.name, ""})
			out = append(out, s)
		}
	}
	return out, changes, nil
}

// foreign says why export refuses to replace m, an entry with an exported
// server's name.
func foreign(m member, address string) error {
	why := "it has no url"
	if url := gjson.GetBytes(m.value, "url").String(); url != "" {
		why = fmt.Sprintf("its url %s isn't on CoatCheck at %s", url, address)
	}
	return fmt.Errorf("mcpServers has a %q that isn't CoatCheck's (%s); rename or remove it to export %[1]s", m.name, why)
}

// object writes members as one JSON object.
func object(ms []member) []byte {
	var fields []string
	for _, m := range ms {
		fields = append(fields, cmp.Or(m.key, strconv.Quote(m.name))+":"+string(m.value))
	}
	return []byte("{" + strings.Join(fields, ",") + "}")
}

// patch sets each key of fields in entry, leaving entry's other keys in place.
func patch(entry, fields json.RawMessage) ([]byte, error) {
	set, err := members(fields)
	for _, f := range set {
		if entry, err = setRaw(entry, gjson.Escape(f.name), f.value); err != nil {
			return nil, err
		}
	}
	return entry, err
}

// setRaw sets the value at a key path that exists or whose parent object does.
func setRaw(doc []byte, path string, value []byte) ([]byte, error) {
	if len(bytes.TrimSpace(doc)) == 0 {
		doc = []byte("{}")
	}
	return sjson.SetRawBytes(doc, path, value)
}

// endpoint returns the path segment of an entry's url that names a server,
// and whether the url is on the host and the port of the daemon at address.
// The daemon binds the address its config names, so localhost there is the
// loopback IP here: any loopback host is the daemon's host.
func endpoint(value json.RawMessage, address string) (segment string, onHost, onPort bool) {
	u, err := url.Parse(gjson.GetBytes(value, "url").String())
	if err != nil {
		return "", false, false
	}
	rest, found := strings.CutPrefix(u.Path, "/v1/mcp/")
	if u.Scheme != "http" || !found {
		return "", false, false
	}
	segment, _, _ = strings.Cut(rest, "/")
	host, port, err := net.SplitHostPort(address)
	onHost = err == nil && (strings.EqualFold(u.Hostname(), host) || loopback(u.Hostname()) && loopback(host))
	return segment, onHost, onHost && u.Port() == port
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

// explain words a failure to write target. It names target, never the
// temporary file.
func explain(target string, err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("folder %s not found", filepath.Dir(target))
	}
	var failed *fs.PathError
	if errors.As(err, &failed) {
		err = failed.Err
	}
	return fmt.Errorf("write %s: %w", target, err)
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
		out = append(out, member{key.String(), key.Raw, json.RawMessage(value.Raw)})
		return true
	})
	return out, err
}

// document is JSON as a file: 2-space indent and a trailing newline.
func document(raw []byte) []byte {
	var b bytes.Buffer
	json.Indent(&b, bytes.TrimSpace(raw), "", "  ") // raw is valid JSON
	b.WriteByte('\n')
	return b.Bytes()
}
