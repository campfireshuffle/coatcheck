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

	"golang.org/x/text/collate"
	"golang.org/x/text/language"

	"github.com/campfireshuffle/coatcheck/internal/auth"
	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/campfireshuffle/coatcheck/internal/skills"
	"github.com/campfireshuffle/coatcheck/internal/vault"
)

// signInError says why a sign-in failed; the sign_in tool sends it as structured content.
type signInError struct{ why *auth.Error }

func (e signInError) Error() string { return "sign-in failed: " + e.why.Cause }

// failedSignIn is why a server's last sign-in to url, with these sign-in
// fields, failed. Its next step names the server, so it lasts only while
// the server keeps that name.
type failedSignIn struct {
	Name   string        `json:"name"`
	URL    string        `json:"url"`
	SignIn config.SignIn `json:"signIn"`
	Err    *auth.Error   `json:"error"`
}

func (s *Server) setServer(in SetServerInput) (ServerChange, error) {
	var id, rawURL string
	var signIn config.SignIn
	var changed, wasSignedIn bool
	var unsaved []string
	stranded, err := s.mutateThen(func(c *config.Config) error {
		ref, definition := in.Server, &config.Server{Name: in.Name}
		previous := c.Server(ref)
		var before config.Server
		var beforeProfiles []string
		if previous != nil {
			before, beforeProfiles = *previous, c.ProfilesOf(previous)
			wasSignedIn, _, _ = s.auth.State(previous.ID)
		}
		if ref == "" {
			if c.Server(in.Name) != nil {
				return refuse("name", fmt.Errorf("server names: %s is already used", in.Name))
			}
			ref, definition.Name = in.Name, ""
		} else if previous == nil {
			return refuse("server", fmt.Errorf("no server %q", ref))
		} else {
			definition.URL, definition.Dir, definition.Icon = previous.URL, previous.Dir, previous.Icon
			definition.Command, definition.Env, definition.Cwd = previous.Command, previous.Env, previous.Cwd
			definition.Skills, definition.SkillsError, definition.SignIn = previous.Skills, previous.SkillsError, previous.SignIn
		}
		definition.Icon = cmp.Or(in.Icon, definition.Icon)
		if in.URL != "" || in.Dir != "" {
			definition.Command, definition.Env, definition.Cwd = "", nil, ""
		}
		if in.Command != "" || in.Dir != "" {
			definition.SignIn = config.SignIn{} // only a URL signs in
		}
		definition.SignIn = in.signIn(definition.SignIn)
		if in.Command != "" {
			definition.URL, definition.Dir, definition.Skills, definition.SkillsError = "", "", nil, ""
			definition.Command = in.Command
		}
		if in.Env != nil {
			definition.Env = in.Env
		}
		if in.Cwd != "" {
			cwd, err := config.CanonicalDir(in.Cwd)
			if err != nil {
				return refuse("cwd", err)
			}
			if cwd == "~" {
				cwd = "" // home is the default, which the file leaves out
			}
			definition.Cwd = cwd
		}
		if in.URL != "" {
			definition.URL, definition.Dir, definition.Skills, definition.SkillsError = in.URL, "", nil, ""
		}
		if in.Dir != "" {
			// Saving reads the folder again. A new folder must load; the one
			// the server has may stay unavailable, and keeps how the file
			// writes it.
			dir, err := config.CanonicalDir(in.Dir)
			if err != nil {
				return refuse("dir", err)
			}
			if current, _ := config.CanonicalDir(definition.Dir); definition.Dir != "" && current == dir {
				dir = definition.Dir
			}
			set, err := skills.Load(dir)
			if err != nil && definition.Dir != dir {
				return refuse("dir", err)
			}
			definition.URL, definition.Dir, definition.Skills, definition.SkillsError = "", dir, set, ""
			if err != nil {
				definition.SkillsError = err.Error()
			}
		}
		srv, err := c.ReplaceServer(ref, definition, in.Profiles)
		if err != nil {
			return err
		}
		if err := needsField(srv, in.SignInSpec, previous == nil); err != nil {
			return err
		}
		id, rawURL, signIn = srv.ID, srv.URL, srv.SignIn
		changed = previous == nil || in.Dir != "" || srv.Name != before.Name || srv.URL != before.URL || srv.Dir != before.Dir ||
			srv.Command != before.Command || !maps.Equal(srv.Env, before.Env) || srv.Cwd != before.Cwd || srv.Icon != before.Icon ||
			!slices.Equal(c.ProfilesOf(srv), beforeProfiles) || !reflect.DeepEqual(srv.SignIn, before.SignIn) ||
			in.ClientSecret != nil || in.APIKeyValue != nil
		return nil
	}, func() { unsaved = s.setSecrets(id, rawURL, signIn.ClientID, in.SignInSpec) })
	if err != nil {
		return ServerChange{}, err
	}
	if in.ClientSecret != nil && !slices.Contains(unsaved, "client secret") {
		s.secretSet(id)
	}
	// Status right after an add, a new URL or a new command says whether the
	// server needs a sign-in or starts, unless the server is slow to say; the
	// change is saved either way. Other changes have nothing to wait for.
	var done <-chan struct{}
	switch {
	case rawURL == "":
		done = s.stdio.Checked(id)
	case in.Server == "" || in.URL != "":
		s.mu.RLock()
		done = s.checking[rawURL]
		s.mu.RUnlock()
	}
	awaitCheck(done)
	out := ServerChange{ServerStatus: s.view(id), Changed: changed}
	out.SignedOut = wasSignedIn && !out.SignedIn
	if stranded {
		out.Warning = oldSignIn
	}
	if unsaved != nil {
		out.Warning = "the " + strings.Join(unsaved, " and ") + " could not be saved"
	}
	return out, nil
}

// setSecrets keeps the secrets in typed for the server with this ID, as
// the saved config has it, and names those it could not save.
func (s *Server) setSecrets(id, rawURL, clientID string, in SignInSpec) (unsaved []string) {
	for _, secret := range []struct {
		kind  vault.Secret
		value *string
	}{{vault.ClientSecret, in.ClientSecret}, {vault.APIKey, in.APIKeyValue}} {
		if secret.value != nil && s.auth.SetSecret(id, rawURL, clientID, secret.kind, *secret.value) != nil {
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
	var keyClears, clientClears string // the flags that clear what each field excludes
	for _, oauth := range []struct {
		flag string
		set  bool
	}{{"--client-id", srv.ClientID != ""}, {"--scope", srv.Scopes != nil}, {"--authorization-server", srv.AuthorizationServer != ""}} {
		if oauth.set {
			keyClears += oauth.flag + `="" `
		}
	}
	if srv.APIKey != "" {
		clientClears = `--api-key-header="" `
	}
	for _, need := range []struct {
		field, uses   string
		secret        *string
		missing       bool
		problem, next string
	}{
		{"client_secret", "client_id", in.ClientSecret, srv.ClientID == "", "a client secret needs a client ID",
			clientClears + "--client-id ID --client-secret"},
		{"api_key_value", "api_key", in.APIKeyValue, srv.APIKey == "", "an API key needs the header that carries it",
			keyClears + "--api-key"},
	} {
		if need.secret == nil || *need.secret == "" || !need.missing {
			continue
		}
		switch {
		case srv.URL == "":
			return refuse(need.field, fmt.Errorf("%s: %w", srv.Name, config.ErrNeedsURL))
		case add:
			return refuse(need.field, fmt.Errorf("%s: %s needs %s", srv.Name, need.field, need.uses))
		default:
			return refuse(need.field, fmt.Errorf("%s: %s; next: coatcheck server edit --server %s %s", srv.Name, need.problem, srv.Name, need.next))
		}
	}
	return nil
}

// oldSignIn is why a change that signed a server out left its file. The
// file is never read again: its server is gone or on another origin.
const oldSignIn = "the old sign-in could not be removed"

// awaitCheck waits for done, a check's end, up to checkWait; nil is no check.
func awaitCheck(done <-chan struct{}) {
	if done == nil {
		return
	}
	wait := time.NewTimer(checkWait)
	defer wait.Stop()
	select {
	case <-done:
	case <-wait.C:
	}
}

// checkWait bounds how long set_server waits for its check, well inside
// the CLI's timeout. Tests shorten it.
var checkWait = 3 * time.Second

// duplicateServer copies a server, signed out, into the same profiles.
func (s *Server) duplicateServer(in DuplicateServerInput) (ServerChange, error) {
	var id string
	var from config.Server
	out := ServerChange{Changed: true}
	_, err := s.mutateThen(func(c *config.Config) error {
		original := c.Server(in.Server)
		if original == nil {
			return refuse("server", fmt.Errorf("no server %q", in.Server))
		}
		from = *original
		name := cmp.Or(in.Name, freeName(c, from.Name))
		if c.Server(name) != nil {
			return refuse("name", fmt.Errorf("server names: %s is already used", name))
		}
		copied := &config.Server{URL: from.URL, Dir: from.Dir, Command: from.Command, Env: maps.Clone(from.Env), Cwd: from.Cwd, Icon: from.Icon, Skills: from.Skills, SkillsError: from.SkillsError,
			SignIn: from.SignIn}
		copied.Scopes = slices.Clone(from.Scopes)
		srv, err := c.ReplaceServer(name, copied, c.ProfilesOf(original))
		if err == nil {
			id = srv.ID
		}
		return err
	}, func() {
		// The copy signs in as the same app, so it gets the client secret; an
		// API key is an account's, and a copy is for a second account.
		if from.ClientID != "" && s.auth.CopyClientSecret(from.ID, id, from.URL, from.ClientID) != nil {
			out.Warning = "the client secret could not be copied"
		}
	})
	if err != nil {
		return ServerChange{}, err
	}
	// A copy starts its own check, of its command or its URL.
	if from.URL == "" {
		awaitCheck(s.stdio.Checked(id))
	} else {
		s.mu.RLock()
		done := s.checking[from.URL]
		s.mu.RUnlock()
		awaitCheck(done)
	}
	out.ServerStatus = s.view(id)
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

// view is the status of the server with this ID.
func (s *Server) view(id string) ServerStatus {
	for _, v := range s.statusData().Servers {
		if v.ID == id {
			return v
		}
	}
	return ServerStatus{}
}

func (s *Server) removeServer(in ServerInput) (Removed, error) {
	var out Removed
	stranded, err := s.mutate(func(c *config.Config) error {
		if srv := c.Server(in.Server); srv != nil {
			out = Removed{Result: "removed", ID: srv.ID, Name: srv.Name}
		}
		return refuse("server", c.RemoveServer(in.Server))
	})
	if err != nil {
		return Removed{}, err
	}
	if stranded {
		out.Warning = oldSignIn
	}
	return out, nil
}

// link puts a server in a profile or takes it out; nothing else about it changes.
func (s *Server) link(in LinkInput) (Result, error) {
	_, err := s.mutate(func(c *config.Config) error {
		srv, p := c.Server(in.Server), c.Profile(in.Profile)
		if srv == nil {
			return refuse("server", fmt.Errorf("no server %q", in.Server))
		}
		if p == nil {
			return refuse("profile", fmt.Errorf("no profile %q", in.Profile))
		}
		c.Link(p, srv, !in.Unlink)
		return nil
	})
	if in.Unlink {
		return Result{Result: "unlinked"}, err
	}
	return Result{Result: "linked"}, err
}

func (s *Server) setProfile(in SetProfileInput) (ProfileChange, error) {
	var out ProfileChange
	_, err := s.mutate(func(c *config.Config) error {
		ref, definition := in.Profile, config.Profile{Name: in.Name, Icon: in.Icon}
		var before config.Profile
		if ref == "" {
			if c.Profile(in.Name) != nil {
				return refuse("name", fmt.Errorf("profile names: %s is already used", in.Name))
			}
			ref = in.Name
		} else if previous := c.Profile(ref); previous == nil {
			return refuse("profile", fmt.Errorf("no profile %q", ref))
		} else {
			before = *previous
			definition.Icon = cmp.Or(in.Icon, previous.Icon)
		}
		p, err := c.SetProfile(ref, definition)
		if err == nil {
			out = ProfileChange{Profile: *p, Changed: before.ID == "" || p.Name != before.Name || p.Icon != before.Icon}
		}
		return err
	})
	return out, err
}

// setSettings changes the settings in the config file. A new listen
// address applies after a restart.
func (s *Server) setSettings(in SettingsInput) (Result, error) {
	_, err := s.mutateFile(func(_ *config.Config, listen *string) error {
		*listen = cmp.Or(in.Listen, *listen)
		return nil
	}, noSecrets)
	return Result{Result: "saved"}, err
}

// removeProfile deletes a profile; its servers stay, with their sign-ins.
func (s *Server) removeProfile(in ProfileInput) (Removed, error) {
	var out Removed
	_, err := s.mutate(func(c *config.Config) error {
		if c.Profile(in.Profile) == nil {
			return refuse("profile", fmt.Errorf("no profile %q", in.Profile))
		}
		p, err := c.RemoveProfile(in.Profile)
		if err == nil {
			out = Removed{Result: "removed", ID: p.ID, Name: p.Name}
		}
		return err
	})
	if err != nil {
		return Removed{}, err
	}
	return out, nil
}

// export lists the servers in the chosen profiles, or all of them, as mcpServers entries.
func (s *Server) export(in ExportInput) (ExportResult, error) {
	cfg := s.config()
	var ids []string
	for _, ref := range in.Profiles {
		p := cfg.Profile(ref)
		if p == nil {
			return ExportResult{}, refuse("profiles", fmt.Errorf("no profile %q", ref))
		}
		ids = append(ids, p.ID)
	}
	out := ExportResult{MCPServers: map[string]ExportEntry{}, Order: []string{}}
	for _, srv := range cfg.Servers {
		if len(ids) == 0 || slices.ContainsFunc(cfg.ProfilesOf(srv), func(id string) bool { return slices.Contains(ids, id) }) {
			out.MCPServers[srv.Name] = ExportEntry{"http", cfg.Endpoint(srv)}
			out.Order = append(out.Order, srv.Name)
		}
	}
	// Names sort as status sorts them, numbers by value: svc-2 before svc-10.
	order := collate.New(language.Und, collate.Numeric)
	slices.SortFunc(out.Order, order.CompareString)
	return out, nil
}

func (s *Server) signIn(ctx context.Context, in ServerInput) (Result, error) {
	srv := s.config().Server(in.Server)
	if srv == nil {
		return Result{}, refuse("server", fmt.Errorf("no server %q", in.Server))
	}
	if srv.URL == "" {
		return Result{Result: "no sign-in needed"}, nil
	}
	if srv.APIKey != "" {
		if set, err := s.auth.HasSecret(srv.ID, srv.URL, srv.ClientID, vault.APIKey); err != nil || !set {
			return Result{}, cmp.Or(err, fmt.Errorf("%s: needs an API key; next: coatcheck server edit --server %s --api-key", srv.Name, srv.Name))
		}
		return Result{Result: "uses an API key"}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	defer s.signingIn(srv.ID, cancel)()
	s.fail(srv, nil)
	err := s.auth.Login(ctx, srv.ID, srv.URL, auth.Client{Server: srv.Name, ID: srv.ClientID, Scopes: srv.Scopes, AuthorizationServer: srv.AuthorizationServer})
	if errors.Is(err, auth.ErrNoAuthNeeded) {
		s.mu.Lock()
		if proxied(s.cfg, srv.URL) {
			s.upstreams[srv.URL] = nil
		}
		s.mu.Unlock()
		return Result{Result: "no sign-in needed"}, nil
	}
	if err != nil {
		failed := &auth.Error{Cause: err.Error()}
		errors.As(err, &failed)
		slog.Warn("sign-in failed", "server", srv.Name, "cause", failed.Cause, "detail", failed.Detail)
		failed = explained(srv, failed)
		if ctx.Err() == nil {
			s.fail(srv, failed) // a canceled sign-in is no failure to show
		}
		return Result{}, signInError{failed}
	}
	return Result{Result: "signed in"}, nil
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

func (s *Server) signOut(in ServerInput) (Result, error) {
	srv := s.config().Server(in.Server)
	if srv == nil {
		return Result{}, refuse("server", fmt.Errorf("no server %q", in.Server))
	}
	if srv.URL == "" {
		// A server hand-edited to a folder or command may still have a sign-in file.
		return Result{Result: "no sign-in needed"}, s.auth.SignOut(srv.ID)
	}
	s.fail(srv, nil)
	s.signInsMu.Lock()
	if cancel := s.signIns[srv.ID]; cancel != nil {
		(*cancel)()
	}
	s.signInsMu.Unlock()
	return Result{Result: "signed out"}, s.auth.SignOut(srv.ID)
}
