"""Mutation doctor for sign-in files, origin binding, config watching and proxy policy."""
import json
import os
import pathlib
import subprocess
import sys
import tempfile

# Each mutation is a fresh build; keep them out of the shared Go build cache.
import atexit as _atexit, os as _os, shutil as _shutil, tempfile as _tempfile
_cache = _tempfile.mkdtemp(prefix="coatcheck-doctor-gocache-")
_os.environ["GOCACHE"] = _cache
_atexit.register(_shutil.rmtree, _cache, True)


root = pathlib.Path(__file__).resolve().parents[2]
scratch = pathlib.Path(tempfile.mkdtemp(
    prefix="coatcheck-credential-mutants-",
    dir=os.environ.get("COATCHECK_AUTH_SCRATCH"),
))
print("Mutation logs:", scratch, flush=True)
mutants=[
('query-pass','internal/proxy/proxy.go','pr.Out.URL.RawQuery = pr.In.URL.RawQuery','pr.Out.URL.RawQuery = upstream.RawQuery','./internal/proxy','TestRawQueryPassthrough'),
('upstream-query','internal/config/config.go','u.RawQuery != "" {','u.RawQuery != "" && false {','./internal/config','TestUpstreamQueryRejected'),
('all-token-fields','internal/auth/source.go','if string(raw) == s.last {','if last := (vault.Session{}); json.Unmarshal([]byte(s.last), &last) == nil && last.Token.AccessToken == tok.AccessToken {','./internal/auth','TestPersistEveryTokenField'),
('save-retry','internal/auth/source.go','err = m.store.Save(s.id, session)','s.last = string(raw)\n\terr = m.store.Save(s.id, session)','./internal/auth','TestUnsavedTokenIsSavedLater'),
('refresh-after-sign-out','internal/auth/source.go','current := m.accounts[s.id] == a && a.gen == s.gen','current := m.accounts[s.id] == a','./internal/auth','TestRefreshAfterSignOut'),
('refresh-after-remove','internal/auth/source.go','current := m.accounts[s.id] == a && a.gen == s.gen','current := a.gen == s.gen','./internal/auth','TestRefreshAfterSignOut/removed'),
('refresh-after-sign-out-live','internal/auth/source.go','current := m.accounts[s.id] == a && a.gen == s.gen','current := m.accounts[s.id] == a','authcheck','TestLogoutDuringRefresh'),
('sign-out-cancels-sign-in','internal/server/operations.go','\t\t(*cancel)()\n\t}\n\ts.signInsMu.Unlock()\n\treturn Result{Result: "signed out"}','\t\t_ = cancel\n\t}\n\ts.signInsMu.Unlock()\n\treturn Result{Result: "signed out"}','authcheck','TestLogoutDuringLogin'),
('sign-in-after-change','internal/auth/manager.go','\tcase !current:\n\t\treturn errServerChanged','\tcase !current && false:\n\t\treturn errServerChanged','./internal/auth','TestSignInAfterChangeIsRefused'),
('sign-in-in-place','internal/files/files.go','\treturn os.Rename(tmp.Name(), path)\n','\traw, _ := os.ReadFile(tmp.Name())\n\treturn os.WriteFile(path, raw, 0o600)\n','./internal/vault','TestSaveReplacesTheFile'),
('sweep-on-reload','internal/auth/manager.go','\t\t\tdelete(m.accounts, id)','\t\t\tdelete(m.accounts, id)\n\t\t\tm.store.Delete(id)','./internal/server','TestWatchKeepsWhatAnEditDrops'),
('mismatch-deletes','internal/auth/manager.go','\t\tsession = nil\n','\t\tm.store.Delete(id)\n\t\tsession = nil\n','./internal/auth','TestUnboundSessionRequiresSignIn'),
('empty-config-on-missing','internal/server/watch.go','cfg, err := config.Reread(s.configPath)','cfg, err := config.Read(s.configPath)','./internal/server','TestWatchKeepsConfigWhenTheFileGoes'),
('change-on-missing-config','internal/server/server.go','cfg, err := config.Reread(s.configPath)','cfg, err := config.Read(s.configPath)','./internal/server','TestChangeRefusedWithoutAConfig'),
('save-replaces-symlink','internal/config/state.go','} else if info, lerr := os.Lstat(path); lerr == nil && info.Mode()&fs.ModeSymlink != 0 {','} else if false {','./internal/config','TestSaveKeepsADanglingSymlink'),
('no-file-on-first-run','internal/server/watch.go','if _, err := os.Lstat(s.configPath); errors.Is(err, os.ErrNotExist) {','if _, err := os.Lstat(s.configPath); false && errors.Is(err, os.ErrNotExist) {','./internal/server','TestServerMutations'),
('cli-listen-from-config','cmd/coatcheck/main.go','raw, err := io.ReadAll(f)','cfg, err := config.Reread(path)\n\tif err != nil {\n\t\treturn "", err\n\t}\n\traw := []byte(cfg.Listen)','./cmd/coatcheck','TestConfigDoesNotLoad'),
('serve-without-lock','cmd/coatcheck/main.go','if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {','if err := error(nil); err != nil {','./cmd/coatcheck','TestOneDaemonPerState'),
('cli-stopped-daemon-file','cmd/coatcheck/main.go','\tif err == nil {\n\t\treturn "", errDaemonNotRunning\n\t}\n\tif !errors.Is(err, unix.EWOULDBLOCK) {','\tif err != nil && !errors.Is(err, unix.EWOULDBLOCK) {','./cmd/coatcheck','TestStoppedDaemonFile'),
('cli-other-state','cmd/coatcheck/main.go','if !sameDir(st.State, config.StateDir(path)) {','if false {','./cmd/coatcheck','TestDaemonOfAnotherState'),
('cli-not-coatcheck','cmd/coatcheck/main.go','err != nil && ctx.Err() == nil {','false {','./cmd/coatcheck','TestNotCoatCheck'),
('serve-keeps-address','cmd/coatcheck/main.go','\tdefer daemon.Truncate(0)\n','','./cmd/coatcheck','TestServeEmptiesTheDaemonFile'),
('cli-problems-to-stdout','cmd/coatcheck/main.go','fmt.Fprintln(os.Stderr, "coatcheck: "+st.ConfigError)','fmt.Println("coatcheck: "+st.ConfigError)','./cmd/coatcheck','TestStatusProblemsToStderr'),
('cli-no-timeout','cmd/coatcheck/main.go','ctx, cancel := context.WithTimeout(context.Background(), wait)','ctx, cancel := context.WithCancel(context.Background())','./cmd/coatcheck','TestCallTimesOut'),
('dir-as-typed','internal/server/operations.go','dir, err := config.CanonicalDir(in.Dir)','dir, err := in.Dir, error(nil)','./internal/server','TestDirWrittenUnderHome'),
('cli-dir-relative','internal/server/tools.go','*dir, err = config.CanonicalDir(*dir)','_, err = config.CanonicalDir(*dir)','./cmd/coatcheck','TestDirAsWritten'),
('dir-form-rewritten','internal/server/operations.go','definition.Dir != "" && current == dir {','false && current == dir {','./cmd/coatcheck','TestDirAsWritten'),
('server-icon-unchecked','internal/config/config.go','if err := IconError(s.Name, s.Icon); err != nil {','if err := IconError(s.Name, s.Icon); false && err != nil {','./internal/config','TestServerIconRule'),
('cli-server-icon-unchecked','internal/server/tools.go','if err := config.IconError(cmp.Or(in.Name, in.Server), in.Icon); err != nil {','if err := config.IconError(cmp.Or(in.Name, in.Server), in.Icon); false && err != nil {','./cmd/coatcheck','TestServerIconChecked'),
('listen-edit-silent','internal/server/watch.go','\tif listen != running {\n','\tif false {\n','./internal/server','TestWatchListenNeedsARestart'),
('missing-target-unwatched','internal/server/watch.go','\tfor range 40 {','\tfor range 0 {','./internal/server','TestWatchKeepsConfigWhenTheFileGoes/symlink'),
('watch-misses-relink','internal/server/watch.go','if info.Mode()&os.ModeSymlink == 0 {','if true {','./internal/server','TestWatchFollowsARetargetedLink'),
('watch-link-lexical','internal/server/watch.go','dir, err := filepath.EvalSymlinks(filepath.Dir(path))','dir, err := filepath.Dir(path), error(nil)','./internal/server','TestWatchFollowsARelativeLinkInALinkedFolder'),
('watch-no-poll','internal/server/watch.go','now != applied && quiet == nil {','false && now != applied && quiet == nil {','./internal/server','TestWatchAppliesEdits'),
('watch-bad-edit','internal/server/watch.go','\t\tif s.configError != err.Error() {','\t\tif true {','./internal/server','TestWatchKeepsConfigOnBadEdit'),
('watch-sign-out','internal/auth/manager.go','if rawURL, ok := targets[id]; !ok || vault.Origin(rawURL) != a.origin {','if _, ok := targets[id]; !ok || a == nil {','./internal/server','TestWatchKeepsWhatAnEditDrops'),
('redirect-method-change','internal/proxy/proxy.go',' || req.Method != via[0].Method {',' {','./internal/proxy','TestRedirectsAreFollowed'),
('refresh-without-resource','internal/auth/resource.go','form.Set("resource", t.resource)','_ = t.resource','./internal/auth','TestRefreshSendsResource'),
('status-unavailable','internal/auth/manager.go','return false, a.health.why, a.err','return false, a.health.why, nil','./internal/server','TestCredentialStoreUnavailable'),
('status-cache','internal/auth/manager.go','\tif a.source == nil {\n\t\treturn false, a.health.why, a.err\n\t}\n\tsignedIn, why := a.health.shown()','\tsession, err := m.store.Load(id)\n\treturn session != nil, nil, err\n\tsignedIn, why := a.health.shown()','./internal/server','TestStatusUsesLoadedState'),
('origin-request','internal/auth/manager.go','if a.origin == "" || a.origin != vault.Origin(serverURL) {','if a.origin == "" {','./internal/auth','TestTokenSourceRejectsStaleOrigin'),
('invalid-origin','internal/auth/manager.go','if a.origin == "" || a.origin != vault.Origin(serverURL) {','if a.origin != vault.Origin(serverURL) {','./internal/auth','TestTokenSourceRejectsStaleOrigin'),
('origin-persisted','internal/auth/manager.go','if err == nil && session != nil && session.ResourceOrigin != a.origin {','if false {','./internal/server','TestRetargetOrigin/restart'),
('origin-reconfigure','internal/auth/manager.go','if rawURL, ok := targets[id]; !ok || vault.Origin(rawURL) != a.origin {','if _, ok := targets[id]; !ok || a == nil {','./internal/server','TestRetargetOrigin/change'),
('load-token-validation','internal/vault/files.go','err != nil || session.Token == nil || session.Token.AccessToken == "" {','err != nil {','./internal/vault','TestLoadRejectsInvalidSession'),
('transient-cause','internal/proxy/proxy.go','return errors.New("refresh upstream token: temporarily_unavailable")','return errSignIn','./internal/server','TestRefreshFailureCause/transient'),
('rejected-grant','internal/proxy/proxy.go','\tif errors.Is(err, auth.ErrSignedOut) {\n\t\treturn err\n','\tif false {\n\t\treturn err\n','./internal/server','TestRefreshFailureCause/rejected'),
('startup-preload','internal/server/server.go','s.configureAuth(cfg)\n\treturn s\n','return s\n','./internal/server','TestStatusUsesLoadedState'),
('store-never-retried','internal/auth/manager.go','failed := a != nil && a.source == nil && a.err != nil','failed := false','./internal/server','TestCredentialStoreComesBack'),
('store-failure-logged-each-time','internal/auth/manager.go','if err != nil && a.err == nil && !errors.Is(err, vault.ErrDamaged) {','if err != nil && !errors.Is(err, vault.ErrDamaged) {','./internal/server','TestCredentialStoreComesBack'),
('save-status','internal/auth/source.go','\t\ta.unsaved = true\n','\t\ta.unsaved = false\n','./internal/proxy','TestUnsavedTokenIsUsed'),
('check-at-start','internal/server/server.go','\t\tif srv.URL != "" {\n\t\t\ts.check(srv.URL)','\t\tif false {\n\t\t\ts.check(srv.URL)','./internal/server','TestReadyWithoutSignIn'),
('ready-after-sign-in','internal/server/operations.go','s.upstreams[srv.URL] = nil','_ = srv','./internal/server','TestReadyWithoutSignIn'),
('check-on-add','internal/server/server.go','srv.URL != "" && !proxied(previous, srv.URL)','previous == nil','./internal/server','TestAddChecksUpstream'),
('add-waits-for-check','internal/server/operations.go','\twait := time.NewTimer(checkWait)\n','\twait := time.NewTimer(0)\n','./internal/server','TestAddChecksUpstream'),
('add-wait-unbounded','internal/server/operations.go','\tcase <-wait.C:\n','\tcase <-make(chan time.Time):\n','./internal/server','TestAddToHungUpstreamReplies'),
('retarget-forgets','internal/server/server.go','\t\t\tdelete(s.upstreams, rawURL)','\t\t\t_ = rawURL','./internal/server','TestRetargetForgetsCheck'),
('late-check-dropped','internal/server/server.go','\t\tif proxied(s.cfg, rawURL) {\n\t\t\ts.upstreams[rawURL] = err','\t\tif true {\n\t\t\ts.upstreams[rawURL] = err','./internal/server','TestCheckOfRemovedUpstreamIsDropped'),
('status-rechecks','internal/server/server.go','\t\t\trecheck = append(recheck, srv.URL)\n','','./internal/server','TestStatusRechecksUnavailableUpstream'),
('broken-is-ready','internal/auth/manager.go','if !errors.Is(err, ErrSignedOut) {\n\t\treturn err','if !errors.Is(err, ErrSignedOut) {\n\t\treturn ErrNoAuthNeeded','./internal/server','TestSignInToBrokenUpstream'),
('status-is-ready','internal/auth/manager.go','if resp.StatusCode/100 != 2 {','if false {','./internal/auth','TestCheck'),
('any-answer-is-mcp','internal/auth/manager.go','if !initialized(resp) {','if false {','./internal/auth','TestCheck'),
('any-challenge','internal/auth/manager.go','if strings.EqualFold(c.Scheme, "bearer") {','if c.Scheme != "" {','./internal/auth','TestCheck'),
('log-detail','internal/server/operations.go','"detail", failed.Detail','"detail", len(failed.Detail)','./internal/server','TestSignInToBrokenUpstream'),
('page-waits','internal/auth/manager.go','timeout := time.NewTimer(m.wait)','timeout := time.NewTimer(0)','./internal/auth','TestCallbackPageWaitsForResult'),
('page-wait-bounded','internal/auth/manager.go','case <-timeout.C:','case <-make(chan time.Time):','./internal/auth','TestCallbackPageWaitIsBounded'),
('store-error-private','internal/auth/manager.go','return &Error{Cause: "credential store unavailable"}','return &Error{Cause: "credential store unavailable", Detail: err.Error()}','./internal/server','TestCredentialErrorsNeverExposeTokens'),
('failure-on-row','internal/server/operations.go','s.fail(srv.ID, srv.URL, failed)','_ = failed','./internal/server','TestSignInToBrokenUpstream'),
('failure-forgotten','internal/server/server.go','if !signsIn(cfg, key, failed.url) {','if false && !signsIn(cfg, key, failed.url) {','./internal/server','TestSignInFailureLifetime'),
('cli-sign-in-cause','cmd/coatcheck/main.go','if json.Unmarshal(raw, &failed) == nil && failed.Cause != "" {','if false {','./cmd/coatcheck','TestSignIn'),
('cli-browser-line','cmd/coatcheck/main.go','fmt.Printf("Signing in to %s…\\n", s.Name)','_ = s','./cmd/coatcheck','TestSignIn'),
('typed-unreachable','internal/auth/manager.go','\tcase op != nil:','\tcase false:','./internal/auth','TestFailureCause'),
('typed-timeout','internal/auth/manager.go','errors.Is(err, context.DeadlineExceeded), errors.As(err, &network) && network.Timeout()','network != nil','./internal/auth','TestCheckTimesOut'),
('failed-request-detail','internal/auth/manager.go','\tt.last.Store(&what)','\tt.last.Store(new(string))','./internal/auth','TestLoginFailure'),
('no-token-is-failure','internal/auth/manager.go','\tcase issued == nil:','\tcase issued == nil && false:','./internal/auth','TestLoginWithoutTokenFails'),
('cli-add-next','cmd/coatcheck/main.go','case !s.Available && !s.SignedIn:','case !s.SignedIn:','./cmd/coatcheck','TestSignIn'),
('self-add','internal/config/config.go','if definition.URL != "" && c.Self(definition.URL) {','if false {','./internal/server','TestSelfURLRefused'),
('self-cli','internal/config/config.go','if definition.URL != "" && c.Self(definition.URL) {','if false {','./cmd/coatcheck','TestSelfURL'),
('self-field','internal/config/config.go','FieldError{"url", ErrSelf}','ErrSelf','./internal/server','TestRefusalNamesTheField'),
('no-profile-field','internal/config/config.go','FieldError{"profiles", fmt.Errorf("no profile %q", ref)}','fmt.Errorf("no profile %q", ref)','./internal/server','TestRefusalNamesTheField'),
('name-used-field','internal/config/config.go','FieldError{"name", fmt.Errorf("server names: %s is already used", s.Name)}','fmt.Errorf("server names: %s is already used", s.Name)','./internal/server','TestRefusalNamesTheField'),
('add-overwrites','internal/server/operations.go','\t\t\tif c.Server(in.Name) != nil {','\t\t\tif false {','./internal/server','TestRefusalNamesTheField'),
('self-port','internal/config/config.go','if err != nil || port != own {','if err != nil || port == own && false {','./internal/config','TestSelfURLRefused'),
('self-unspecified','internal/config/config.go','ip.IsLoopback() || ip.IsUnspecified()','ip.IsLoopback()','./internal/config','TestSelfURLRefused'),
('self-status','internal/server/server.go','case cfg.Self(srv.URL):','case false:','./internal/server','TestHandEditedSelfURL'),
('self-probe','internal/auth/manager.go','if reaches(req.Context(), g.Listen, req.URL) {','if false {','./internal/auth','TestCheckRefusesSelf'),
('self-resolve','internal/auth/manager.go','addrs, _ := net.DefaultResolver.LookupIPAddr(ctx, u.Hostname())','addrs := []net.IPAddr{{IP: net.ParseIP(u.Hostname())}}','./internal/auth','TestCheckRefusesSelf'),
('self-proxy','internal/proxy/proxy.go','auth.Guard{Listen: t.proxy.Config().Listen, Base: transport}.RoundTrip(req)','transport.RoundTrip(req)','./internal/server','TestHandEditedSelfURL'),
('registration-metadata','internal/auth/manager.go','SoftwareID:              "coatcheck",','SoftwareID:              "",','./internal/auth','TestRegistrationMetadata'),
('profile-delete-keeps-server','internal/config/config.go','\tc.Profiles = slices.DeleteFunc(c.Profiles, func(q *Profile) bool { return q == p })\n','\tc.Servers = slices.DeleteFunc(c.Servers, func(s *Server) bool { return slices.Contains(p.Servers, s.ID) })\n\tc.Profiles = slices.DeleteFunc(c.Profiles, func(q *Profile) bool { return q == p })\n','authcheck','TestRemoveProfileKeepsServer'),
('route-by-name','internal/config/config.go','if Suffix(s.ID) == suffix {','if s.Name+"-"+Suffix(s.ID) == segment {','./internal/server','TestEndpointsOutliveRenamesAndTags'),
('link-unknown','internal/config/config.go','if s := c.Server(id); s == nil || s.ID != id ||','if s := c.Server(id); false && s == nil ||','./internal/config','TestLinkValidation'),
('remove-keeps-links','internal/config/config.go','\t\tc.Link(p, s, false)\n\t}\n\tc.Servers = slices.DeleteFunc','\t\t_ = p\n\t}\n\tc.Servers = slices.DeleteFunc','./internal/server','TestProfileCRUD'),
('sign-out-writes-config','internal/server/operations.go','return Result{Result: "signed out"}, s.auth.SignOut(srv.ID)','_, err := s.mutate(func(*config.Config) error { return nil })\n\treturn Result{Result: "signed out"}, errors.Join(err, s.auth.SignOut(srv.ID))','./internal/server','TestSignOutLeavesTheConfig'),
('save-running-listen','internal/server/server.go','\tcfg.Listen = listen // the file keeps its own','\t_ = listen // the file keeps its own','./internal/server','TestChangesKeepTheFilesListen'),
('refresh-names-server-url','internal/auth/manager.go','resource = u.Query().Get("resource")','resource = serverURL + u.Query().Get("missing")','./internal/auth','TestRefreshNamesTheGrantedResource'),
('refresh-names-server-url-live','internal/auth/manager.go','resource = u.Query().Get("resource")','resource = serverURL + u.Query().Get("missing")','authcheck','TestRootMetadataRefresh'),
('save-before-success','internal/auth/manager.go','return oauth2.StaticTokenSource(tok), nil','return cfg.TokenSource(ctx, tok), nil','./internal/auth','TestSignInIsSavedOnlyOnSuccess'),
('issuer-unnamed','internal/auth/manager.go','case err != nil && coded >= 0 && trail.sent() == coded:','case err != nil && coded >= 0 && false:','./internal/auth','TestIssuerRefusalIsNamed'),
('recovered-404-kept','internal/auth/manager.go','\t\tt.last.Store(nil)\n','','./internal/auth','TestRecoveredDiscoveryIsNotTheCause'),
('provider-text-logged','internal/auth/resource.go','\t\treturn detail\n\t}\n\treturn err.Error()','\t\treturn detail + ": " + re.ErrorDescription\n\t}\n\treturn err.Error()','./internal/proxy','TestRefreshFailureIsLoggedByName'),
('refusal-not-kept','internal/auth/source.go','\tif s.health.phase == ended {\n\t\treturn nil, &Ended{s.health.why}','\tif false {\n\t\treturn nil, &Ended{s.health.why}','./internal/auth','TestRefusedRefreshNeedsSignIn'),
('refusal-handed-out','internal/auth/manager.go','\tif a.health.phase == ended {\n\t\treturn nil, &Ended{a.health.why}','\tif false {\n\t\treturn nil, &Ended{a.health.why}','./internal/auth','TestRefusedRefreshNeedsSignIn'),
('no-refresh-token-retried','internal/auth/source.go','\t\tif s.tok.RefreshToken == "" {\n\t\t\twhy = noRefreshToken','\t\tif false {\n\t\t\twhy = noRefreshToken','./internal/proxy','TestExpiryWithoutRefreshTokenNeedsSignIn'),
('backoff-ignored','internal/auth/source.go','case time.Now().Before(s.retryAt):','case false:','./internal/proxy','TestRejectedRenewedTokenIsBackedOff'),
('wait-only-backing-off','internal/auth/source.go','case time.Now().Before(s.retryAt):','case s.health.phase == backingOff && time.Now().Before(s.retryAt):','./internal/proxy','TestMixedCallsRenewOnce'),
('wait-only-backing-off-at-once','internal/auth/source.go','case time.Now().Before(s.retryAt):','case s.health.phase == backingOff && time.Now().Before(s.retryAt):','./internal/proxy','TestConcurrentMixedCallsRenewOnce'),
('renewal-opens-no-wait','internal/auth/source.go','\ts.on(renewing, nil)\n','','./internal/proxy','TestMixedCallsRenewOnce'),
('accept-resets-wait','internal/auth/health.go','\tcase resets:\n\t\ts.wait = 0','\tcase resets:\n\t\ts.wait, s.retryAt = 0, time.Time{}','./internal/proxy','TestRevokedAgainWaits'),
('rejected-token-taken-resets','internal/auth/health.go','refused: {ended, same}, accepted: {working, same},','refused: {ended, same}, accepted: {working, resets},','./internal/auth','TestRenewalBacksOff'),
('backoff-not-doubled','internal/auth/health.go','max(2*s.wait, firstWait)','max(s.wait, firstWait)','./internal/auth','TestRenewalBacksOff'),
('rejection-persisted','internal/auth/health.go','accepted: {working, resets}, rejected: {backingOff, same},','accepted: {working, resets}, rejected: {ended, same},','./internal/proxy','TestOneRejectedCallKeepsTheSignIn'),
('only-refusal-ends','internal/auth/health.go','refused: {ended, same}, rejected: {backingOff, same},','refused: {ended, same}, rejected: {ended, same},','./internal/proxy','TestOneRejectedCallKeepsTheSignIn'),
('no-refresh-token-401-persisted','internal/auth/source.go','\t\ts.on(rejected, rejectedLast)','\t\ts.on(refused, rejectedLast)','./internal/proxy','TestOneRejectedCallKeepsTheSignIn'),
('unproven-never-proven','internal/auth/health.go','accepted: {working, resets}, rejected:','rejected:','./internal/auth','TestRenewalBacksOff'),
('acceptance-ignored','internal/proxy/proxy.go','\t\tsrc.Accept(tok)\n','','./internal/proxy','TestLateServerKeepsTheSignIn'),
('failed-renewal-refreshes-again','internal/auth/source.go','\t\ts.src = s.cfg.TokenSource(s.ctx, tok)\n','','./internal/proxy','TestFailedRenewalBacksOff'),
('challenge-relayed','internal/proxy/proxy.go','resp.Header.Del("WWW-Authenticate")','resp.Header.Del("X-Unset")','./internal/proxy','TestRejectedRenewedTokenIsBackedOff'),
('delete-on-transient-origin','internal/server/server.go','stranded = s.auth.Moved(id, now) != nil || stranded','stranded = s.auth.SignOut(id) != nil || stranded','./internal/server','TestMoveBackKeepsTheSignIn'),
('moved-keeps-any','internal/auth/manager.go','case err == nil && session != nil && session.ResourceOrigin == vault.Origin(rawURL):','case session != nil || true:','./internal/server','TestMoveBackKeepsTheSignIn'),
('moved-unread-signs-out','internal/auth/manager.go','case err != nil && !errors.Is(err, vault.ErrDamaged):','case false:','./internal/server','TestMoveWithLockedStoreKeepsTheSignIn'),
('refusal-forgotten','internal/auth/manager.go','\tcase session.Refused != nil:\n','\tcase false:\n','./internal/proxy','TestRefusalSurvivesRestart'),
('damaged-is-store-failure','internal/auth/manager.go','\tcase errors.Is(err, vault.ErrDamaged):\n','\tcase false:\n','./internal/auth','TestDamagedSessionNeedsSignIn'),
('delete-before-save','internal/server/server.go','\tcfg.Listen = listen // the file keeps its own, even while the listener cannot move\n','\tfor id := range before {\n\t\tif proxiedURLs(cfg)[id] == "" {\n\t\t\ts.auth.SignOut(id)\n\t\t}\n\t}\n\tcfg.Listen = listen // the file keeps its own, even while the listener cannot move\n','./internal/server','TestRefusedChangeKeepsTheSignIn'),
('stranded-not-reported','internal/server/server.go','stranded = s.auth.SignOut(id) != nil || stranded','s.auth.SignOut(id)','./internal/server','TestUndeletableSignInIsReported'),
('refusal-signed-in','internal/auth/health.go','\tcase h.phase == ended:\n\t\treturn false, h.why','\tcase h.phase == ended:\n\t\treturn true, h.why','./internal/proxy','TestRefusedRenewNeedsSignIn'),
('renewal-failure-signed-out','internal/auth/health.go','\tcase h.phase == backingOff && h.why != nil:\n\t\treturn true,','\tcase h.phase == backingOff && h.why != nil:\n\t\treturn false,','./internal/proxy','TestRejectedRenewedTokenIsBackedOff'),
('refusal-not-shown','internal/server/server.go','\t\t\tview.SignInError = refused\n','\t\t\t_ = refused\n','authcheck','TestRootMetadataRefresh'),
('no-renew-on-401','internal/proxy/proxy.go','if resp.StatusCode != http.StatusUnauthorized {\n\t\tsrc.Accept(tok)','if true {\n\t\tsrc.Accept(tok)','./internal/proxy','TestRejectedTokenIsRenewed'),
('renew-not-single-flight','internal/auth/source.go','if err != nil || tok.AccessToken != stale.AccessToken {','if err != nil {','./internal/proxy','TestRenewIsSingleFlight'),
('location-relayed','internal/proxy/proxy.go','\tresp.Header.Del("Location")\n','\tif target, err := resp.Request.URL.Parse(location); err == nil {\n\t\tresp.Header.Set("Location", target.String())\n\t\treturn nil\n\t}\n','./internal/proxy','TestRedirectsAreFollowed'),
('redirect-not-followed','internal/proxy/proxy.go','if req.URL.Scheme != upstream.Scheme || req.URL.Host != upstream.Host || req.Method != via[0].Method {','if true {','./internal/proxy','TestRedirectsAreFollowed'),
('empty-body-chunked','internal/proxy/proxy.go','\t\t\t\tif len(body) == 0 {','\t\t\t\tif false {','./internal/proxy','TestEmptyBodyHasALength'),
('error-names-url','internal/proxy/proxy.go','\t\t\t\terr = inner.Err','\t\t\t\t_ = inner','./internal/proxy','TestUpstreamErrorKeepsTheQuery'),
('refusal-any-4xx','internal/auth/resource.go','if code := re.Response.StatusCode; code != http.StatusBadRequest && code != http.StatusUnauthorized {','if code := re.Response.StatusCode; code/100 != 4 {','./internal/proxy','TestOnlyOAuthErrorsEndASignIn'),
('refusal-without-code','internal/auth/resource.go','re.Response == nil || re.ErrorCode == "" || re.ErrorCode','re.Response == nil || re.ErrorCode','./internal/proxy','TestOnlyOAuthErrorsEndASignIn'),
('unsaved-token-refused','internal/auth/source.go','\t\ta.unsaved = true\n\t\treturn tok, nil','\t\ta.unsaved = true\n\t\treturn nil, err','./internal/proxy','TestUnsavedTokenIsUsed'),
('close-no-wait','internal/auth/manager.go','\t\t\ts.mu.Lock() // held for a whole refresh and its save\n\t\t\ts.mu.Unlock()\n','\t\t\t_ = s\n','./internal/proxy','TestCloseSavesARefreshInFlight'),
('close-refreshes-after','internal/auth/source.go','\tif s.manager.closing.Load() {','\tif false {','./internal/proxy','TestNoRefreshAfterClose'),
('serve-exits-at-once','cmd/coatcheck/main.go','\treturn srv.Close(closing)','\t_ = closing\n\treturn nil','./cmd/coatcheck','TestStopDuringRefreshKeepsTheSignIn'),
('sign-out-by-kind','internal/auth/manager.go','\tif a == nil {\n\t\tif err := m.store.Delete(id); err != nil {','\tif a == nil {\n\t\treturn nil\n\t\tif err := m.store.Delete(id); err != nil {','./internal/server','TestHandEditedFolderLosesTheSignIn'),
('removal-by-proxied','internal/server/server.go','\t\turls[srv.ID] = srv.URL\n','\t\tif srv.URL != "" {\n\t\t\turls[srv.ID] = srv.URL\n\t\t}\n','./internal/server','TestHandEditedFolderLosesTheSignIn'),
('guard-case-insensitive','internal/server/admin.go','json.DontMatchCaseInsensitiveStructFields','0','./internal/server','TestRequestGuards'),
('admin-sdk-host-check','internal/server/admin.go','JSONResponse: true, DisableLocalhostProtection: true}','JSONResponse: true}','./internal/server','TestHostGuardOnListener'),
('skills-sdk-host-check','internal/skills/mcp.go','JSONResponse: true, DisableLocalhostProtection: true}','JSONResponse: true}','./internal/server','TestHostGuardOnListener'),
('host-guard-everywhere','internal/server/server.go','if loopback && !localHost(r.Host) {','if _ = loopback; !localHost(r.Host) {','./internal/server','TestHostGuard'),
('host-guard-off','internal/server/server.go','if loopback && !localHost(r.Host) {','if _ = loopback; false {','./internal/server','TestHostGuard'),
('host-guard-any-ip','internal/server/server.go','return ip.IsLoopback() || ip.IsPrivate() || ip.IsUnspecified() || config.Own(ip)','return ip.IsValid()','./internal/server','TestHostGuard'),
('host-guard-no-private','internal/server/server.go','ip.IsLoopback() || ip.IsPrivate() ||','ip.IsLoopback() ||','./internal/server','TestHostGuard'),
('host-guard-no-unspecified','internal/server/server.go','|| ip.IsUnspecified() || config.Own(ip)','|| config.Own(ip)','./internal/server','TestHostGuard'),
('host-guard-no-own','internal/server/server.go','|| ip.IsUnspecified() || config.Own(ip)','|| ip.IsUnspecified()','./internal/server','TestHostGuard'),
('own-unmapped','internal/config/config.go','prefix.Addr().Unmap() == ip.Unmap() {','prefix.Addr().Unmap() == ip {','./internal/config','TestSelfOwnAddress'),
('host-guard-case','internal/server/server.go','\thost = strings.ToLower(host)\n','','./internal/server','TestHostGuard'),
('host-guard-no-hostname','internal/server/server.go','|| err == nil && host == strings.ToLower(name) {','|| err == nil && name == "" {','./internal/server','TestHostGuard'),
('host-guard-no-localhost','internal/server/server.go','host == "" || host == "localhost" ||','host == "" ||','./internal/server','TestHostGuard'),
('host-guard-no-empty','internal/server/server.go','host == "" || host == "localhost" ||','host == "localhost" ||','./internal/server','TestHostGuard'),
('host-guard-no-dot-localhost','internal/server/server.go','strings.HasSuffix(host, ".localhost") ||','','./internal/server','TestHostGuard'),
('host-guard-no-dot-local','internal/server/server.go','|| strings.HasSuffix(host, ".local") ||','||','./internal/server','TestHostGuard'),
('host-guard-no-dot-internal','internal/server/server.go','|| strings.HasSuffix(host, ".internal")','','./internal/server','TestHostGuard'),
('host-guard-suffix-unanchored','internal/server/server.go','strings.HasSuffix(host, ".local")','strings.Contains(host, "local")','./internal/server','TestHostGuard'),
('host-guard-port-kept','internal/server/server.go','\thost, _, err := net.SplitHostPort(hostport)\n\tif err != nil {','\thost, err := hostport, error(nil)\n\tif err != nil {','./internal/server','TestHostGuard'),
('host-guard-bare-ipv6','internal/server/server.go','strings.TrimSuffix(strings.TrimPrefix(hostport, "["), "]")','hostport','./internal/server','TestHostGuard'),
('icon-cross-site-served','internal/server/server.go','site != "" && site != "same-origin" && site != "none" {','site != "" && false {','./internal/server','TestIconOnlyForTheOwnUI'),
('icon-same-site-served','internal/server/server.go','site != "same-origin" && site != "none" {','site != "same-origin" && site != "none" && site != "same-site" {','./internal/server','TestIconOnlyForTheOwnUI'),
('icon-no-corp','internal/server/server.go','\tw.Header().Set("Cross-Origin-Resource-Policy", "same-origin")\n','','./internal/server','TestIconOnlyForTheOwnUI'),
('origin-any-on-network','internal/server/server.go','if o := r.Header.Get("Origin"); o != "" && !origins[','if o := r.Header.Get("Origin"); loopback && o != "" && !origins[','./internal/server','TestHostGuard'),
('loopback-listen-not-localhost','internal/config/config.go','return host == "localhost" || err == nil && ip.Unmap().IsLoopback()','return err == nil && ip.Unmap().IsLoopback()','./internal/server','TestHostGuard'),
('loopback-listen-any','internal/config/config.go','return host == "localhost" || err == nil && ip.Unmap().IsLoopback()','return true || err == nil && ip.Unmap().IsLoopback()','./internal/server','TestHostGuard'),
('endpoint-unspecified','internal/config/config.go','return "http://" + Local(c.Listen)','return "http://" + c.Listen','./internal/config','TestEndpointHost'),
('local-ipv4-only','internal/config/config.go','ipErr == nil && ip.IsUnspecified() {','ipErr == nil && ip == netip.IPv4Unspecified() {','./internal/config','TestEndpointHost'),
('daemon-file-unspecified','cmd/coatcheck/main.go','address := config.Local(l.Addr().String())','address := l.Addr().String()','./cmd/coatcheck','TestServeOnEveryAddress'),
('listen-hostname','internal/config/config.go','(host != "localhost" && ipErr != nil)','(host != "localhost" && ipErr != nil && host == "")','./internal/config','TestListenValidation'),
('listen-loopback-only','internal/config/config.go','(host != "localhost" && ipErr != nil)','(host != "localhost" && (ipErr != nil || !net.ParseIP(host).IsLoopback()))','./internal/config','TestListenValidation'),
('self-own-address','internal/config/config.go','ip.IsLoopback() || ip.IsUnspecified() || Own(ip))','ip.IsLoopback() || ip.IsUnspecified())','./internal/config','TestSelfOwnAddress'),
('settings-unchecked','internal/server/tools.go','return refuse("listen", config.ValidateListen(in.Listen))','return nil','./cmd/coatcheck','TestSettingsCheckedFirst'),
('settings-not-saved','internal/server/operations.go','\t\t*listen = cmp.Or(in.Listen, *listen)\n','','./internal/server','TestSetSettings'),
('settings-no-note','internal/server/server.go','\ts.wantListen(listen, current.Listen)\n','','./internal/server','TestSetSettings'),
('settings-applied-now','internal/server/server.go','\terr = cfg.Save(s.configPath)\n\tcfg.Listen = current.Listen\n','\terr = cfg.Save(s.configPath)\n','./internal/server','TestSetSettings'),
('status-admin-unspecified','internal/server/server.go','Admin: cfg.Base() + "/v1/admin/mcp"','Admin: "http://" + cfg.Listen + "/v1/admin/mcp"','./internal/server','TestStatusAdminURL'),
('status-restart-not-address','internal/server/watch.go','\t\trestart = listen\n','\t\trestart = "listen " + listen\n','./internal/server','TestSetSettings'),
('settings-read-writes','cmd/coatcheck/main.go','\tif given {\n\t\tif err := d.call("set_settings"','\tif true {\n\t\tif err := d.call("set_settings"','./cmd/coatcheck','TestSettings'),
('settings-shows-saved','cmd/coatcheck/main.go','fmt.Printf("listen %s\\n", st.Listen)','fmt.Printf("listen %s\\n", cmp.Or(st.Restart, st.Listen))','./cmd/coatcheck','TestSettings'),
('refresh-log-by-id','internal/proxy/proxy.go','"refresh failed", "server", t.name','"refresh failed", "server", t.server','./internal/proxy','TestRefreshFailureIsLoggedByName'),
]
for name, command in [
    ("product-reference", ["go", "test", "./internal/...", "./cmd/...", "-count=1"]),
    ("auth-reference", ["verification/auth/run.sh"]),
]:
    result = subprocess.run(command, cwd=root, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
    (scratch / (name + ".log")).write_text(result.stdout)
    if result.returncode != 0:
        sys.exit("Reference failed; inspect " + str(scratch / (name + ".log")))

failed = []
for name, path, old, new, package, test in mutants:
    original = (root / path).read_text()
    assert original.count(old) == 1, (name, original.count(old))
    folder = scratch / name
    folder.mkdir()
    source = folder / pathlib.Path(path).name
    source.write_text(original.replace(old, new))
    overlay = folder / "overlay.json"
    overlay.write_text(json.dumps({"Replace": {str(root / path): str(source)}}))
    command = ["verification/auth/run.sh"] if package == "authcheck" else ["go", "test", package]
    command += ["-overlay", str(overlay), "-run", "^" + test + "$", "-count=1", "-v"]
    result = subprocess.run(command, cwd=root, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
    (folder / "test.log").write_text(result.stdout)
    detector = "--- FAIL: " + test.split("/")[0]
    killed = result.returncode != 0 and detector in result.stdout and "[build failed]" not in result.stdout
    print(name, "KILLED" if killed else "SURVIVED/SETUP", flush=True)
    if not killed:
        failed.append(name)
print("TOTAL", len(mutants), "KILLED", len(mutants) - len(failed), "MISSED", failed)
sys.exit(bool(failed))
