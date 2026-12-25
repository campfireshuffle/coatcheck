package server

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/campfireshuffle/coatcheck/internal/auth"
	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/campfireshuffle/coatcheck/internal/skills"
	"github.com/campfireshuffle/coatcheck/internal/vault"
)

// signInError says why the sign-in to the server with this name failed; the
// sign_in tool sends why as structured content.
type signInError struct {
	name string
	why  *auth.Error
}

// Error is one line. A next step goes last, outside the detail's
// parentheses, and the line then names the server the step changes.
func (e signInError) Error() string {
	detail, next, _ := strings.Cut(e.why.Detail, "next: ")
	detail = strings.TrimSuffix(detail, "; ")
	line := "sign-in failed: " + e.why.Cause
	if detail != "" {
		line += " (" + detail + ")"
	} else if next != "" {
		line = e.why.Cause
	}
	if next != "" {
		line = e.name + ": " + line + "; next: " + next
	}
	return line
}

// failedSignIn is why a server's last sign-in to url, with these sign-in
// fields, failed. Its next step names the server, so it lasts only while
// the server keeps that name.
type failedSignIn struct {
	Name   string        `json:"name"`
	URL    string        `json:"url"`
	SignIn config.SignIn `json:"signIn"`
	Err    *auth.Error   `json:"error"`
}

// named is found, the entity ref names by name or ID, or a refusal about
// field when there is none, with the name of what had that ID.
func named[T any](s *Server, field, kind, ref string, found *T) (*T, error) {
	if found != nil {
		return found, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if name := s.gone[ref]; name != "" {
		return nil, refuse(field, fmt.Errorf("no %s %q: it was removed", kind, name))
	}
	return nil, refuse(field, fmt.Errorf("no %s %q", kind, ref))
}

func (s *Server) server(c *config.Config, ref string) (*config.Server, error) {
	return named(s, "server", "server", ref, c.Server(ref))
}

func (s *Server) profile(c *config.Config, ref string) (*config.Profile, error) {
	return named(s, "profile", "profile", ref, c.Profile(ref))
}

// profiles are the IDs of the profiles refs name in c.
func (s *Server) profiles(c *config.Config, refs []string) ([]string, error) {
	var ids []string
	for _, ref := range refs {
		p, err := named(s, "profiles", "profile", ref, c.Profile(ref))
		if err != nil {
			return nil, err
		}
		ids = append(ids, p.ID)
	}
	return ids, nil
}

// apply makes srv what in says. A new source replaces the old one and what
// belongs to it: only a command has env and cwd, only a URL signs in.
func (in ServerSpec) apply(srv *config.Server) error {
	was := *srv
	srv.Name, srv.Icon = cmp.Or(val(in.Name), was.Name), cmp.Or(in.Icon, was.Icon)
	bare := config.Server{ID: srv.ID, Name: srv.Name, Icon: srv.Icon}
	switch {
	case val(in.URL) != "":
		*srv = bare
		srv.URL, srv.SignIn = *in.URL, was.SignIn
	case val(in.Command) != "":
		*srv = bare
		srv.Command, srv.Env, srv.Cwd = *in.Command, was.Env, was.Cwd
	case val(in.Dir) != "":
		// Saving reads the folder again. A new folder must load; the one the
		// server has may stay unavailable, and keeps how the file writes it.
		dir, err := config.CanonicalDir(*in.Dir)
		if err != nil {
			return refuse("dir", err)
		}
		if current, _ := config.CanonicalDir(was.Dir); was.Dir != "" && current == dir {
			dir = was.Dir
		}
		*srv = bare
		srv.Dir = dir
		if srv.Skills, err = skills.Load(dir); err != nil {
			if dir != was.Dir {
				return refuse("dir", err)
			}
			srv.SkillsError = err.Error()
		}
	}
	in.SignInSpec.apply(srv)
	if in.Env != nil {
		srv.Env = in.Env
	}
	if len(srv.Env) == 0 {
		srv.Env = nil
	}
	if in.Cwd != nil {
		cwd, err := config.CanonicalDir(cmp.Or(*in.Cwd, "~"))
		if err != nil {
			return refuse("cwd", err)
		}
		if cwd == "~" {
			cwd = "" // home is the default, which the file leaves out
		}
		srv.Cwd = cwd
	}
	return nil
}

func (s *Server) setServer(_ context.Context, in SetServerInput) (ServerChange, error) {
	add := in.Server == nil
	var srv config.Server
	var changed, wasSignedIn bool
	var unsaved []string
	stranded, err := s.mutate(func(c *config.Config, _ *string) error {
		ref := val(in.Name)
		var before config.Server
		var tags []string
		if !add {
			previous, err := s.server(c, *in.Server)
			if err != nil {
				return err
			}
			ref, before, tags = previous.ID, *previous, c.ProfilesOf(previous)
			wasSignedIn, _, _ = s.auth.State(previous.ID)
		} else if c.Server(ref) != nil {
			return nameTaken(ref)
		}
		definition := before
		if err := in.ServerSpec.apply(&definition); err != nil {
			return err
		}
		if _, err := s.profiles(c, in.Profiles); err != nil {
			return err
		}
		set, err := c.ReplaceServer(ref, &definition, in.Profiles)
		if err != nil {
			return err
		}
		srv = *set
		changed = add || in.Dir != nil || in.ClientSecret != nil || in.APIKeyValue != nil ||
			!reflect.DeepEqual(srv, before) || !slices.Equal(c.ProfilesOf(set), tags)
		return needsField(set, in.SignInSpec, add)
	}, func() { unsaved = s.setSecrets(&srv, in.SignInSpec) })
	if err != nil {
		return ServerChange{}, err
	}
	if in.ClientSecret != nil && !slices.Contains(unsaved, "client secret") {
		s.secretSet(srv.ID)
	}
	// Other changes have no check to wait for.
	if srv.URL == "" || add || in.URL != nil {
		s.awaitCheck(&srv)
	}
	out := ServerChange{ServerStatus: s.view(srv.ID), Changed: changed}
	out.SignedOut = wasSignedIn && !out.SignedIn
	switch {
	case add:
		out.Message = out.added()
	case !changed:
		out.Message = "nothing to change"
	default:
		out.Message = out.edited(in.Name != nil)
	}
	if stranded {
		out.Warning = oldSignIn
	}
	if unsaved != nil {
		out.Warning = "the " + strings.Join(unsaved, " and ") + " could not be saved"
	}
	return out, nil
}

// edited says what a change to a server did: its endpoint, which follows a
// new name, and what ended its sign-in, api_key or a URL on another origin.
func (v *ServerChange) edited(renamed bool) string {
	message := "changed " + v.Name
	if renamed {
		message += "\n  " + v.Endpoint
	}
	switch {
	case v.SignedOut && v.APIKeyHeader != "":
		message += "\n  signed out: the server uses an API key"
		if v.Next != "" {
			message += "\n    next: " + v.Next
		}
	case v.SignedOut && v.URL != "":
		message += "\n  signed out: the URL is on another origin\n    next: " + v.signIn()
	case v.SignedOut:
		message += "\n  signed out"
	}
	if v.Unavailable != "" {
		message += "\n    " + v.Unavailable
	}
	return message
}

func nameTaken(name string) error {
	return refuse("name", fmt.Errorf("server names: %s is already used", name))
}

// setSecrets keeps the secrets in typed for srv, as the saved config has
// it, and names those it could not save.
func (s *Server) setSecrets(srv *config.Server, in SignInSpec) (unsaved []string) {
	for _, secret := range []struct {
		kind  vault.Secret
		value *string
	}{{vault.ClientSecret, in.ClientSecret}, {vault.APIKey, in.APIKeyValue}} {
		if secret.value != nil && s.auth.SetSecret(srv.ID, srv.URL, srv.ClientID, secret.kind, *secret.value) != nil {
			unsaved = append(unsaved, strings.ReplaceAll(string(secret.kind), "_", " "))
		}
	}
	return unsaved
}

// needsField refuses a secret for srv that no field of its config uses:
// a client secret needs a client_id, and an API key needs api_key, the
// header that carries it. Its next step is a change that can go through:
// it also clears the fields that field cannot go with (api_key excludes
// the OAuth fields). There is none for a server without a URL, which
// takes no sign-in field, or for an add, which leaves no server to change.
func needsField(srv *config.Server, in SignInSpec, add bool) error {
	var field, uses, problem, next string
	switch {
	case val(in.ClientSecret) != "" && srv.ClientID == "":
		field, uses, problem = "client_secret", "client_id", "a client secret needs a client ID"
		if srv.APIKey != "" {
			next = `--api-key-header="" `
		}
		next += "--client-id ID --client-secret"
	case val(in.APIKeyValue) != "" && srv.APIKey == "":
		field, uses, problem = "api_key_value", "api_key", "an API key needs the header that carries it"
		if srv.ClientID != "" {
			next = `--client-id="" `
		}
		if srv.Scopes != nil {
			next += `--scope="" `
		}
		if srv.AuthorizationServer != "" {
			next += `--authorization-server="" `
		}
		next += "--api-key"
	default:
		return nil
	}
	switch {
	case srv.URL == "":
		return refuse(field, fmt.Errorf("%s: %w", srv.Name, config.ErrNeedsURL))
	case add:
		return refuse(field, fmt.Errorf("%s: %s needs %s", srv.Name, field, uses))
	}
	return refuse(field, fmt.Errorf("%s: %s; next: coatcheck server edit --server %s %s", srv.Name, problem, srv.Name, next))
}

// oldSignIn is why a change that signed a server out left its file. The
// file is never read again: its server is gone or on another origin.
const oldSignIn = "the old sign-in could not be removed"

// awaitCheck waits for srv's check, if one runs, up to checkWait: status right
// after says whether the server needs a sign-in or starts, unless it is slow
// to say. The change is saved either way.
func (s *Server) awaitCheck(srv *config.Server) {
	done := s.stdio.Checked(srv.ID)
	if srv.URL != "" {
		s.mu.RLock()
		done = s.checking[srv.URL]
		s.mu.RUnlock()
	}
	if done == nil {
		return
	}
	select {
	case <-done:
	case <-time.After(checkWait):
	}
}

// checkWait bounds how long set_server waits for its check, well inside
// the CLI's timeout. Tests shorten it.
var checkWait = 3 * time.Second

// duplicateServer copies a server, signed out, into the same profiles.
func (s *Server) duplicateServer(_ context.Context, in DuplicateServerInput) (ServerChange, error) {
	var from, srv config.Server
	out := ServerChange{Changed: true}
	_, err := s.mutate(func(c *config.Config, _ *string) error {
		original, err := s.server(c, in.Server)
		if err != nil {
			return err
		}
		from = *original
		name := cmp.Or(in.Name, freeName(c, from.Name))
		if c.Server(name) != nil {
			return nameTaken(name)
		}
		copied := from
		copied.Name, copied.Env, copied.Scopes = name, maps.Clone(from.Env), slices.Clone(from.Scopes)
		set, err := c.ReplaceServer(name, &copied, c.ProfilesOf(original))
		if err == nil {
			srv = *set
		}
		return err
	}, func() {
		// The copy signs in as the same app, so it gets the client secret; an
		// API key is an account's, and a copy is for a second account.
		if from.ClientID != "" && s.auth.CopyClientSecret(from.ID, srv.ID, from.URL, from.ClientID) != nil {
			out.Warning = "the client secret could not be copied"
		}
	})
	if err != nil {
		return ServerChange{}, err
	}
	s.awaitCheck(&srv) // a copy starts its own check, of its command or its URL
	out.ServerStatus = s.view(srv.ID)
	out.Message = out.added()
	return out, nil
}

// freeName is name-2, name-3 and so on: the first name no server has.
func freeName(c *config.Config, name string) string {
	base := strings.TrimRightFunc(name, func(r rune) bool { return r >= '0' && r <= '9' })
	if base == name || !strings.HasSuffix(base, "-") {
		base = name + "-"
	}
	for n := 2; ; n++ {
		if candidate := base + strconv.Itoa(n); c.Server(candidate) == nil {
			return candidate
		}
	}
}

func (s *Server) removeServer(_ context.Context, in ServerInput) (out Removed, err error) {
	stranded, err := s.mutate(func(c *config.Config, _ *string) error {
		srv, err := s.server(c, in.Server)
		if err != nil {
			return err
		}
		out = Removed{"removed", srv.ID, srv.Name, Outcome{Message: "removed " + srv.Name}}
		return c.RemoveServer(srv.ID)
	}, nil)
	if stranded {
		out.Warning = oldSignIn
	}
	return out, err
}

// link puts a server in a profile or takes it out; nothing else about it changes.
func (s *Server) link(_ context.Context, in LinkInput) (out Result, err error) {
	_, err = s.mutate(func(c *config.Config, _ *string) error {
		srv, err := s.server(c, in.Server)
		if err != nil {
			return err
		}
		p, err := s.profile(c, in.Profile)
		if err != nil {
			return err
		}
		out = Result{"linked", Outcome{Message: "put " + srv.Name + " in " + p.Name}}
		if in.Unlink {
			out = Result{"unlinked", Outcome{Message: "took " + srv.Name + " out of " + p.Name}}
		}
		c.Link(p, srv, !in.Unlink)
		return nil
	}, nil)
	return out, err
}

func (s *Server) setProfile(_ context.Context, in SetProfileInput) (out ProfileChange, err error) {
	_, err = s.mutate(func(c *config.Config, _ *string) error {
		ref, verb := in.Name, "added "
		var before config.Profile
		if in.Profile != nil {
			previous, err := s.profile(c, *in.Profile)
			if err != nil {
				return err
			}
			ref, verb, before = previous.ID, "changed ", *previous
		} else if c.Profile(ref) != nil {
			return refuse("name", fmt.Errorf("profile names: %s is already used", ref))
		}
		p, err := c.SetProfile(ref, config.Profile{Name: in.Name, Icon: cmp.Or(in.Icon, before.Icon)})
		if err != nil {
			return err
		}
		out = ProfileChange{*p, p.Name != before.Name || p.Icon != before.Icon, Outcome{Message: verb + p.Name}}
		if !out.Changed {
			out.Message = "nothing to change"
		}
		return nil
	}, nil)
	return out, err
}

// setSettings changes the settings in the config file. A new listen
// address applies after a restart.
func (s *Server) setSettings(_ context.Context, in SettingsInput) (Result, error) {
	_, err := s.mutate(func(_ *config.Config, listen *string) error {
		if in.Listen != nil {
			*listen = cmp.Or(*in.Listen, config.DefaultListen)
		}
		return nil
	}, nil)
	return Result{"saved", Outcome{Message: "saved"}}, err
}

// removeProfile deletes a profile; its servers stay, with their sign-ins.
func (s *Server) removeProfile(_ context.Context, in ProfileInput) (out Removed, err error) {
	_, err = s.mutate(func(c *config.Config, _ *string) error {
		p, err := s.profile(c, in.Profile)
		if err != nil {
			return err
		}
		out = Removed{"removed", p.ID, p.Name, Outcome{Message: "removed " + p.Name}}
		_, err = c.RemoveProfile(p.ID)
		return err
	}, nil)
	return out, err
}

// export lists the servers in the chosen profiles, or all of them, as mcpServers entries.
func (s *Server) export(_ context.Context, in ExportInput) (ExportResult, error) {
	cfg := s.config()
	ids, err := s.profiles(cfg, in.Profiles)
	if err != nil {
		return ExportResult{}, err
	}
	out := ExportResult{MCPServers: map[string]ExportEntry{}, Order: []string{}}
	for _, srv := range cfg.Servers {
		if len(ids) == 0 || slices.ContainsFunc(cfg.ProfilesOf(srv), func(id string) bool { return slices.Contains(ids, id) }) {
			out.MCPServers[srv.Name] = ExportEntry{"http", cfg.Endpoint(srv)}
			out.Order = append(out.Order, srv.Name)
		}
	}
	byName(out.Order, func(name string) string { return name })
	return out, nil
}

func (s *Server) signIn(ctx context.Context, in ServerInput) (Result, error) {
	srv, err := s.server(s.config(), in.Server)
	if err != nil {
		return Result{}, err
	}
	did := func(result string) (Result, error) {
		return Result{result, Outcome{Message: srv.Name + ": " + result}}, nil
	}
	if srv.URL == "" {
		return did("no sign-in needed")
	}
	if srv.APIKey != "" {
		if set, err := s.auth.HasSecret(srv.ID, srv.URL, srv.ClientID, vault.APIKey); err != nil || !set {
			return Result{}, cmp.Or(err, fmt.Errorf("%s: needs an API key; next: coatcheck server edit --server %s --api-key", srv.Name, srv.Name))
		}
		return did("uses an API key")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	defer s.signingIn(srv.ID, cancel)()
	s.fail(srv, nil)
	err = s.auth.Login(ctx, srv.ID, srv.URL, auth.Client{Server: srv.Name, ID: srv.ClientID, Scopes: srv.Scopes, AuthorizationServer: srv.AuthorizationServer})
	switch {
	case err == nil:
		return did("signed in")
	case errors.Is(err, auth.ErrNoAuthNeeded):
		s.mu.Lock()
		if proxied(s.cfg, srv.URL) {
			s.upstreams[srv.URL] = nil
		}
		s.mu.Unlock()
		return did("no sign-in needed")
	}
	failed := &auth.Error{Cause: err.Error()}
	errors.As(err, &failed)
	slog.Warn("sign-in failed", "server", srv.Name, "cause", failed.Cause, "detail", failed.Detail)
	failed = explained(srv, failed)
	if ctx.Err() == nil {
		s.fail(srv, failed) // a canceled sign-in is no failure to show
	}
	return Result{}, signInError{srv.Name, failed}
}

// fail records why srv's sign-in failed, or clears it when err is nil. A
// failure of srv as it was before a change to its name, URL or sign-in
// fields is not recorded: keepFailures would have dropped it, and a
// restart would not show it.
func (s *Server) fail(srv *config.Server, err *auth.Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	failed := failedSignIn{srv.Name, srv.URL, srv.SignIn, err}
	switch {
	case err == nil:
		delete(s.failed, srv.ID)
	case signsIn(s.cfg, srv.ID, failed):
		s.failed[srv.ID] = failed
	default:
		return
	}
	s.saveNeeds()
}

// secretSet ends the failure of server id's sign-in when it is one a
// client secret set again may fix. No such failure is in needs.json.
func (s *Server) secretSet(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if failed, ok := s.failed[id]; ok && secretFixes(failed.SignIn.ClientID, failed.Err) {
		delete(s.failed, id)
	}
}

// signingIn records a sign-in in progress until the returned function runs, so
// a sign-out can cancel it. A newer sign-in cancels an older one.
func (s *Server) signingIn(key string, cancel context.CancelFunc) func() {
	s.signInsMu.Lock()
	defer s.signInsMu.Unlock()
	if previous := s.signIns[key]; previous != nil {
		(*previous)()
	}
	own := &cancel
	s.signIns[key] = own
	return func() {
		s.signInsMu.Lock()
		defer s.signInsMu.Unlock()
		if s.signIns[key] == own {
			delete(s.signIns, key)
		}
	}
}

func (s *Server) signOut(_ context.Context, in ServerInput) (Result, error) {
	srv, err := s.server(s.config(), in.Server)
	if err != nil {
		return Result{}, err
	}
	if srv.URL == "" {
		// A server hand-edited to a folder or command may still have a sign-in file.
		return Result{"no sign-in needed", Outcome{Message: srv.Name + ": no sign-in needed"}}, s.auth.SignOut(srv.ID)
	}
	s.fail(srv, nil)
	s.signInsMu.Lock()
	if cancel := s.signIns[srv.ID]; cancel != nil {
		(*cancel)()
	}
	s.signInsMu.Unlock()
	return Result{"signed out", Outcome{Message: "signed out of " + srv.Name}}, s.auth.SignOut(srv.ID)
}
