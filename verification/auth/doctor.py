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
('query-origin','internal/proxy/proxy.go','TokenSource(req.Context(), t.key, t.origin)','TokenSource(req.Context(), t.key, req.URL.String())','./internal/proxy','TestRawQueryDifferential'),
('query-pass','internal/proxy/proxy.go','pr.Out.URL.RawQuery = pr.In.URL.RawQuery','pr.Out.URL.RawQuery = upstream.RawQuery','./internal/proxy','TestRawQueryPassthrough'),
('upstream-query','internal/config/config.go','if u.RawQuery != "" {','if u.RawQuery != "" && false {','./internal/config','TestUpstreamQueryRejected'),
('all-token-fields','internal/auth/manager.go','if string(raw) != s.last {','if tok.AccessToken != s.account.session.Token.AccessToken {','./internal/auth','TestPersistEveryTokenField'),
('save-retry','internal/auth/manager.go','if err := vault.Save(s.key, session); err != nil {','s.last = string(raw)\n\t\tif err := vault.Save(s.key, session); err != nil {','./internal/auth','TestSaveFailureRetriesBeforeUse'),
('refresh-fence','internal/auth/manager.go','if m.accounts[s.key] != s.account {','if false {','authcheck','TestLogoutDuringRefresh'),
('login-fence','internal/auth/manager.go','if m.accounts[key] != a {','if false {','authcheck','TestLogoutDuringLogin'),
('status-unavailable','internal/auth/manager.go','return a.session != nil, a.err','return a.session != nil, nil','./internal/server','TestCredentialStoreUnavailable'),
('status-cache','internal/auth/manager.go','return a.session != nil, a.err','session, err := vault.Load(key)\n\treturn session != nil, err','./internal/server','TestStatusUsesLoadedState'),
('origin-request','internal/auth/manager.go','if a.origin != origin {','if false {','./internal/auth','TestTokenSourceRejectsStaleOrigin'),
('invalid-origin','internal/auth/manager.go','if origin == "" {','if false {','./internal/auth','TestTokenSourceRejectsStaleOrigin'),
('origin-persisted','internal/auth/manager.go','if a.err == nil && a.session != nil && a.session.ResourceOrigin != origin {','if false {','./internal/server','TestRetargetOrigin/restart'),
('origin-reconfigure','internal/auth/manager.go','!ok || vault.Origin(rawURL) != a.origin','!ok || false && vault.Origin(rawURL) != a.origin','./internal/server','TestRetargetOrigin/api'),
('load-token-validation','internal/vault/vault.go','if s.Token == nil || s.Token.AccessToken == "" {','if false {','./internal/vault','TestLoadRejectsInvalidSession'),
('transient-cause','internal/proxy/proxy.go','return nil, fmt.Errorf("refresh upstream token: %w", err)','return nil, errSignIn','./internal/server','TestRefreshFailureCause/transient'),
('rejected-grant','internal/proxy/proxy.go','rejected.ErrorCode == "invalid_grant"','false && rejected.ErrorCode == "invalid_grant"','./internal/server','TestRefreshFailureCause/rejected'),
('startup-preload','internal/server/server.go','s.configureAuth(cfg)\n\treturn s','return s','./internal/server','TestStatusUsesLoadedState'),
('unavailable-retry','internal/auth/manager.go','a.err != nil && a.handler == nil','false && a.err != nil && a.handler == nil','./internal/server','TestCredentialStoreUnavailable'),
('cli-origin','cmd/coatcheck/main.go','if previous != nil && vault.Origin(previous.URL) != vault.Origin(*rawURL) {','if false && previous != nil && vault.Origin(previous.URL) != vault.Origin(*rawURL) {','./cmd/coatcheck','TestAddOriginCredentials'),
('save-status','internal/auth/manager.go','s.account.err = err','s.account.err = nil','./internal/auth','TestSaveFailureRetriesBeforeUse'),
('pending-refresh-lifetime','internal/auth/manager.go','a.err != nil && a.handler == nil','a.err != nil','./internal/auth','TestSaveFailureRetriesBeforeUse'),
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
