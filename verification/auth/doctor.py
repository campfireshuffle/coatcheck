"""Mutation doctor for credential durability, origin binding, and proxy policy."""
import json
import os
import pathlib
import subprocess
import sys
import tempfile

root = pathlib.Path(__file__).resolve().parents[2]
scratch = pathlib.Path(tempfile.mkdtemp(
    prefix="coatcheck-credential-mutants-",
    dir=os.environ.get("COATCHECK_AUTH_SCRATCH"),
))
print("Mutation logs:", scratch, flush=True)
mutants=[
('query-pass','internal/proxy/proxy.go','pr.Out.URL.RawQuery = pr.In.URL.RawQuery','pr.Out.URL.RawQuery = upstream.RawQuery','./internal/proxy','TestRawQueryPassthrough'),
('upstream-query','internal/config/config.go','u.RawQuery != "" {','u.RawQuery != "" && false {','./internal/config','TestUpstreamQueryRejected'),
('all-token-fields','internal/auth/manager.go','if string(raw) == s.last {','if tok.AccessToken == s.profile.session.Token.AccessToken {','./internal/auth','TestPersistEveryTokenField'),
('save-retry','internal/auth/manager.go','err = vault.Save(s.key, session)','s.last = string(raw)\n\terr = vault.Save(s.key, session)','./internal/auth','TestSaveFailureRetriesBeforeUse'),
('refresh-fence','internal/auth/manager.go','if !current {','if false && !current {','authcheck','TestLogoutDuringRefresh'),
('sign-out-cancels-sign-in','internal/server/operations.go','\t\t(*cancel)()\n\t}\n\ts.signInsMu.Unlock()\n\treturn s.mutateState(','\t\t_ = cancel\n\t}\n\ts.signInsMu.Unlock()\n\treturn s.mutateState(','authcheck','TestLogoutDuringLogin'),
('new-credential-per-sign-in','internal/auth/manager.go','id := vault.NewID()','id := fmt.Sprintf("%032x", len(origin))','authcheck','TestSameUpstreamProfileIsolation'),
('refresh-without-resource','internal/auth/resource.go','form.Set("resource", t.resource)','_ = t.resource','./internal/auth','TestRefreshSendsResource'),
('refused-sign-in-kept','internal/auth/manager.go','refused = true','refused = false','./internal/auth','TestRefusedSignInIsDeleted'),
('status-unavailable','internal/auth/manager.go','return a.source != nil, a.err','return a.source != nil, nil','./internal/server','TestCredentialStoreUnavailable'),
('status-cache','internal/auth/manager.go','return a.source != nil, a.err','session, err := vault.Load(id)\n\treturn session != nil, err','./internal/server','TestStatusUsesLoadedState'),
('origin-request','internal/auth/manager.go','if origin != vault.Origin(serverURL) {','if false && origin != vault.Origin(serverURL) {','./internal/auth','TestTokenSourceRejectsStaleOrigin'),
('invalid-origin','internal/auth/manager.go','if origin == "" {','if false {','./internal/auth','TestTokenSourceRejectsStaleOrigin'),
('origin-persisted','internal/auth/manager.go','if a.err != nil || a.session == nil || a.session.ResourceOrigin != origin {','if a.err != nil || a.session == nil {','./internal/server','TestRetargetOrigin/restart'),
('origin-reconfigure','internal/config/config.go','vault.Origin(definition.URL) != vault.Origin(s.URL)','false && vault.Origin(definition.URL) != vault.Origin(s.URL)','./internal/server','TestRetargetOrigin/api'),
('load-token-validation','internal/vault/vault.go','if s.Token == nil || s.Token.AccessToken == "" {','if false {','./internal/vault','TestLoadRejectsInvalidSession'),
('transient-cause','internal/proxy/proxy.go','return nil, errors.New("refresh upstream token: temporarily_unavailable")','return nil, errSignIn','./internal/server','TestRefreshFailureCause/transient'),
('rejected-grant','internal/proxy/proxy.go','rejected.ErrorCode == "invalid_grant"','false && rejected.ErrorCode == "invalid_grant"','./internal/server','TestRefreshFailureCause/rejected'),
('startup-preload','internal/server/server.go','s.configureAuth(cfg)\n\ts.operations =','s.operations =','./internal/server','TestStatusUsesLoadedState'),
('unavailable-retry','internal/auth/manager.go','a.err != nil && a.source == nil || a.origin','false && a.err != nil && a.source == nil || a.origin','./internal/server','TestCredentialStoreUnavailable'),
('cli-origin','internal/config/config.go','vault.Origin(definition.URL) != vault.Origin(s.URL)','false && vault.Origin(definition.URL) != vault.Origin(s.URL)','./cmd/coatcheck','TestAddOriginCredentials'),
('save-status','internal/auth/manager.go','s.profile.err = err','s.profile.err = nil','./internal/auth','TestSaveFailureRetriesBeforeUse'),
('pending-refresh-lifetime','internal/auth/manager.go','a.err != nil && a.source == nil || a.origin','a.err != nil || a.origin','./internal/auth','TestSaveFailureRetriesBeforeUse'),
('check-at-start','internal/server/server.go','\t\tif srv.Dir == "" {\n\t\t\ts.check(srv.URL)','\t\tif false {\n\t\t\ts.check(srv.URL)','./internal/server','TestReadyWithoutSignIn'),
('ready-after-sign-in','internal/server/operations.go','s.upstreams[srv.URL] = nil','_ = srv','./internal/server','TestReadyWithoutSignIn'),
('check-on-add','internal/server/server.go','srv.Dir == "" && !proxied(previous, srv.URL)','previous == nil','./internal/server','TestAddChecksUpstream'),
('add-waits-for-check','internal/server/operations.go','\t\t<-done\n','\t\t_ = done\n','./internal/server','TestAddChecksUpstream'),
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
('cli-sign-in-cause','cmd/coatcheck/main.go','if json.Unmarshal(msg, &failed) == nil && failed.Cause != "" {','if false {','./cmd/coatcheck','TestLoginSaysWhenBrowserOpens'),
('typed-unreachable','internal/auth/manager.go','\tcase op != nil:','\tcase false:','./internal/auth','TestFailureCause'),
('typed-timeout','internal/auth/manager.go','errors.Is(err, context.DeadlineExceeded), errors.As(err, &network) && network.Timeout()','network != nil','./internal/auth','TestCheckTimesOut'),
('failed-request-detail','internal/auth/manager.go','\tt.last = what','\tt.last = ""','./internal/auth','TestLoginFailure'),
('no-token-is-failure','internal/auth/manager.go','\tcase !committed:','\tcase committed && !committed:','./internal/auth','TestLoginWithoutTokenFails'),
('cli-add-next','cmd/coatcheck/main.go','case !s.Available && !s.SignedIn:','case !s.SignedIn:','./cmd/coatcheck','TestServerWithoutSignIn'),
('cli-browser-always','cmd/coatcheck/main.go','s != nil && !s.Available && s.Unavailable == ""','s != nil','./cmd/coatcheck','TestServerWithoutSignIn'),
('cli-browser-never','cmd/coatcheck/main.go','s != nil && !s.Available && s.Unavailable == ""','s == nil','./cmd/coatcheck','TestLoginSaysWhenBrowserOpens'),
('self-add','internal/config/config.go','if definition.Dir == "" && c.Self(definition.URL) {','if false {','./internal/server','TestSelfURLRefused'),
('self-cli','internal/config/config.go','if definition.Dir == "" && c.Self(definition.URL) {','if false {','./cmd/coatcheck','TestAddSelfURL'),
('self-port','internal/config/config.go','if err != nil || port != own {','if err != nil || port == own && false {','./internal/config','TestSelfURLRefused'),
('self-unspecified','internal/config/config.go','ip.IsLoopback() || ip.IsUnspecified()','ip.IsLoopback()','./internal/config','TestSelfURLRefused'),
('self-status','internal/server/server.go','case cfg.Self(srv.URL):','case false:','./internal/server','TestHandEditedSelfURL'),
('self-probe','internal/auth/manager.go','if reaches(req.Context(), g.Listen, req.URL) {','if false {','./internal/auth','TestCheckRefusesSelf'),
('self-resolve','internal/auth/manager.go','addrs, _ := net.DefaultResolver.LookupIPAddr(ctx, u.Hostname())','addrs := []net.IPAddr{{IP: net.ParseIP(u.Hostname())}}','./internal/auth','TestCheckRefusesSelf'),
('self-proxy','internal/proxy/proxy.go','auth.Guard{Listen: t.proxy.Config().Listen, Base: transport}.RoundTrip(req)','transport.RoundTrip(req)','./internal/server','TestHandEditedSelfURL'),
('registration-metadata','internal/auth/manager.go','SoftwareID:              "coatcheck",','SoftwareID:              "",','./internal/auth','TestRegistrationMetadata'),
('session-before-state','internal/auth/manager.go','\tif err := vault.Save(id, session); err != nil {\n\t\treturn nil, storeUnavailable(err)\n\t}\n\tif err := commit(id); err != nil {\n\t\trefused = true // the state never referred to id\n\t\treturn nil, err\n\t}\n','\tif err := commit(id); err != nil {\n\t\trefused = true // the state never referred to id\n\t\treturn nil, err\n\t}\n\tif err := vault.Save(id, session); err != nil {\n\t\treturn nil, storeUnavailable(err)\n\t}\n','./internal/auth','TestSessionSavedBeforeCommit'),
('profile-delete-keeps-server','internal/config/config.go','\tc.Profiles = slices.DeleteFunc(c.Profiles, func(q *Profile) bool { return q == p })\n','\tc.Servers = slices.DeleteFunc(c.Servers, func(s *Server) bool { return slices.Contains(p.Servers, s.ID) })\n\tc.Profiles = slices.DeleteFunc(c.Profiles, func(q *Profile) bool { return q == p })\n','authcheck','TestRemoveProfileKeepsServer'),
('profile-delete-keeps-sign-in','internal/config/config.go','\tc.Profiles = slices.DeleteFunc(c.Profiles, func(q *Profile) bool { return q == p })\n','\tfor _, s := range c.Servers {\n\t\tif slices.Contains(p.Servers, s.ID) {\n\t\t\ts.Credential = ""\n\t\t}\n\t}\n\tc.Profiles = slices.DeleteFunc(c.Profiles, func(q *Profile) bool { return q == p })\n','authcheck','TestRemoveProfileKeepsServer'),
('route-by-name','internal/config/config.go','if Suffix(s.ID) == suffix {','if s.Name+"-"+Suffix(s.ID) == segment {','./internal/server','TestEndpointsOutliveRenamesAndTags'),
('link-unknown','internal/config/config.go','if s := c.Server(id); s == nil || s.ID != id ||','if s := c.Server(id); false && s == nil ||','./internal/config','TestLinkValidation'),
('remove-keeps-links','internal/config/config.go','\t\tc.link(p, s, false)\n\t}\n\tc.Servers = slices.DeleteFunc','\t\t_ = p\n\t}\n\tc.Servers = slices.DeleteFunc','./internal/server','TestProfileCRUD'),
('sign-in-writes-config','internal/server/operations.go','\treturn s.mutateState(func(c *config.Config) error {\n\t\tif ctx.Err','\treturn s.mutate(func(c *config.Config) error {\n\t\tif ctx.Err','./internal/server','TestSignInsLeaveHandEdits'),
('sign-out-writes-config','internal/server/operations.go','\treturn s.mutateState(func(c *config.Config) error {\n\t\tif now','\treturn s.mutate(func(c *config.Config) error {\n\t\tif now','./internal/server','TestSignInsLeaveHandEdits'),
('save-running-listen','internal/server/server.go','\t\t\tcfg.Listen = listen // the file keeps its own','\t\t\t_ = listen // the file keeps its own','./internal/server','TestChangesKeepTheFilesListen'),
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
