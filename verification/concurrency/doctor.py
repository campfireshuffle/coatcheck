"""Mutation doctor for sign-ins as files: a sign-in is its file, which nothing but its server reaches."""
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
scratch = pathlib.Path(tempfile.mkdtemp(prefix="coatcheck-concurrency-mutants-", dir=os.environ.get("COATCHECK_CONCURRENCY_SCRATCH")))
print("Mutation logs:", scratch, flush=True)
manager, source, health, server, operations, config = "internal/auth/manager.go", "internal/auth/source.go", "internal/auth/health.go", "internal/server/server.go", "internal/server/operations.go", "internal/config/config.go"
admin = "internal/server/admin.go"
committed = ["go", "test", "./internal/server", "-count=1", "-run", "^TestSecretIsWrittenInItsCommit$"]
live = ["go", "test", "./internal/server", "-count=1", "-run", "^TestSecretIsInPlaceWhenItsChangeGoesLive$"]
quoted = ["go", "test", "./internal/server", "-count=1", "-run", "^TestNoArgumentShapeEchoesASecret$"]
messages = ["go", "test", "./internal/server", "-count=1", "-run", "^TestNoMessageShapeEchoesASecret$"]
wellformed = ["go", "test", "./internal/server", "-count=1", "-run", "^TestWellFormedMessagesReachTheSDK$"]
mutants = [
    ("keep-file-on-sign-out", [(manager, "\tdefer a.mu.Unlock()\n\tif err := m.store.Delete(id); err != nil {", "\tdefer a.mu.Unlock()\n\tif err := error(nil); err != nil {")]),
    ("refresh-after-sign-out", [(source, "current := m.accounts[s.id] == a && a.gen == s.gen", "current := m.accounts[s.id] == a")]),
    ("move-signs-out", [(server, "case was != \"\" && vault.Origin(now) != vault.Origin(was):\n\t\t\tstranded = s.auth.Moved(id, now)", "case was != \"\":\n\t\t\tstranded = s.auth.SignOut(id + now[:0] + was[:0])")]),
    ("move-keeps-sign-in", [(server, "case was != \"\" && vault.Origin(now) != vault.Origin(was):", "case was == \"-\":"), (manager, "!ok || vault.Origin(rawURL) != a.origin {", "!ok || rawURL == \"-\" && a != nil {")]),
    ("sign-out-skipped", [(server, "\t\t\tstranded = s.auth.SignOut(id) != nil || stranded\n", "\t\t\t_ = id\n")]),
    ("drop-deletes", [(manager, "\t\t\tdelete(m.accounts, id)", "\t\t\tdelete(m.accounts, id)\n\t\t\tm.store.Delete(id)")]),
    ("drop-profile-deletes-server", [(config, "\tc.Profiles = slices.DeleteFunc(c.Profiles, func(q *Profile) bool { return q == p })\n",
        "\tc.Servers = slices.DeleteFunc(c.Servers, func(s *Server) bool { return slices.Contains(p.Servers, s.ID) })\n\tc.Profiles = slices.DeleteFunc(c.Profiles, func(q *Profile) bool { return q == p })\n")]),
    ("upstream-401-ends", [(health, "refused: {ended, same}, rejected: {backingOff, same},", "refused: {ended, same}, rejected: {ended, same},")]),
    ("renewed-401-ends", [(health, "accepted: {working, resets}, rejected: {backingOff, same},", "accepted: {working, resets}, rejected: {ended, same},")]),
    ("rejecting-never-recovers", [(health, "refused: {ended, same}, accepted: {working, same},", "refused: {ended, same},")]),
    ("401-renews-every-time", [(source, "case time.Now().Before(s.retryAt):", "case false:")]),
    ("accept-resets-wait", [(health, "\tcase resets:\n\t\ts.wait = 0", "\tcase resets:\n\t\ts.wait, s.retryAt = 0, time.Time{}")]),
    ("wait-only-backing-off", [(source, "case time.Now().Before(s.retryAt):", "case s.health.phase == backingOff && time.Now().Before(s.retryAt):")]),
    ("rewrite-unchanged-config", [(config, "\tif !rewrite {\n\t\treturn nil\n\t}\n", "\t_ = rewrite\n")]),
    # A server's secrets follow it (decision 001).
    ("duplicate-drops-client-secret", [(operations, "if from.ClientID != \"\" && s.auth.CopyClientSecret(", "if false && s.auth.CopyClientSecret(")]),
    ("duplicate-copies-api-key", [(operations, "if from.ClientID != \"\" && s.auth.CopyClientSecret(", "if s.auth.CopyClientSecret("),
        (manager, "\t\terr = m.store.SetSecret(to, o, vault.ClientSecret, secret)\n\t}\n", "\t\terr = m.store.SetSecret(to, o, vault.ClientSecret, secret)\n\t}\n\tif key, _ := m.store.Secret(from, o, vault.APIKey); key != \"\" {\n\t\tm.store.SetSecret(to, o, vault.APIKey, key)\n\t}\n")]),
    # Clearing api_key deletes its key through KeepSecrets: apikey-kept-without-api-key and apikey-deleted-by-apply in verification/auth/doctor.py.
    ("remove-keeps-secrets", [(server, "\t\t\tstranded = s.auth.ForgetSecrets(id) != nil || stranded\n", "")]),
    ("unsaved-secret-silent", [(operations, "\t\t\tunsaved = append(unsaved, ", "\t\t\t_ = append(unsaved, ")]),
    # A change's secrets are written in its commit, after its save. The
    # window is forced with the afterCommit hook, which only an in-package
    # test can set, so these name their test.
    ("secrets-after-commit", [(server, "\tdefer afterCommit()\n", "\tdefer func() {\n\t\tif err == nil && saved != nil {\n\t\t\tsaved()\n\t\t}\n\t}()\n\tdefer afterCommit()\n"),
        (server, "\tif saved != nil {\n\t\tsaved()\n\t}\n\ts.apply(cfg)", "\ts.apply(cfg)")], committed),
    ("secrets-before-save", [(server, "\tcfg.Listen = listen // the file", "\tif saved != nil {\n\t\tsaved()\n\t}\n\tcfg.Listen = listen // the file"),
        (server, "\tif saved != nil {\n\t\tsaved()\n\t}\n\ts.apply(cfg)", "\ts.apply(cfg)")], committed),
    # ...and before the change goes live: the afterSwap hook calls the server.
    ("secrets-after-apply", [(server, "\tif saved != nil {\n\t\tsaved()\n\t}\n\ts.apply(cfg)", "\ts.apply(cfg)\n\tif saved != nil {\n\t\tsaved()\n\t}")], live),
    ("copy-warning-dropped", [(operations, "\t\t\tout.Warning = \"the client secret could not be copied\"", "\t\t\t_ = out")], committed),
    # Arguments that are not an object never reach go-sdk's quoting (#44).
    ("non-object-arguments-quoted", [(admin, "len(raw) > 0 && raw[0] != '{' && string(raw) != \"null\"", "false")], quoted),
    # Nor does a message around them that the SDK would refuse quoting it.
    ("malformed-message-passed", [(admin, "\tif quoted(body) {", "\tif false && quoted(body) {")], messages),
    ("undecodable-message-passed", [(admin, "msg, err := jsonrpc.DecodeMessage(raw)\n\t\tif err != nil {\n\t\t\treturn true", "msg, err := jsonrpc.DecodeMessage(raw)\n\t\tif err != nil {\n\t\t\treturn false")], messages),
    ("non-object-params-passed", [(admin, "\t\tif params[0] != '{' {", "\t\tif false {")], messages),
    ("tool-call-params-unchecked", [(admin, "\t\tif req.Method == \"tools/call\" {", "\t\tif false {")], messages),
    # The check refuses nothing else: well-formed messages reach the SDK.
    ("batch-refused", [(admin, "if json.Unmarshal(body, &batch) != nil {\n\t\tbatch = []json.RawMessage{body}\n\t}", "batch = []json.RawMessage{body}")], wellformed),
    ("response-refused", [(admin, "if !ok {\n\t\t\tcontinue", "if !ok {\n\t\t\treturn true")], wellformed),
    ("null-params-refused", [(admin, "if len(params) == 0 || string(params) == \"null\" {", "if len(params) == 0 {")], wellformed),
    ("unread-body-passed", [(admin, "if err != nil {\n\t\t\thttp.Error(w, \"coatcheck: the request could not be read\"", "if false {\n\t\t\thttp.Error(w, \"coatcheck: the request could not be read\"")], wellformed),
]
run = ["verification/concurrency/run.sh", "-timeout", "300s"]
assert any(line.startswith("|") and "verification/concurrency/doctor.py" in line and line.split("|")[2].strip().strip("`").split()[0] == run[0] for line in (root / "CONTRIBUTING.md").read_text().splitlines()), "CONTRIBUTING.md's row doesn't run " + run[0]
for command in [run] + list({tuple(m[2]) for m in mutants if len(m) > 2}):
    reference = subprocess.run(list(command), cwd=root, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
    (scratch / "reference.log").open("a").write(reference.stdout)
    if reference.returncode != 0 or "no tests to run" in reference.stdout:
        sys.exit("Reference failed; inspect " + str(scratch / "reference.log"))
failed = []
for name, edits, *own in mutants:
    folder = scratch / name
    folder.mkdir()
    texts = {}
    for path, old, new in edits:
        text = texts.get(path, (root / path).read_text())
        assert text.count(old) == 1, (name, old, text.count(old))
        texts[path] = text.replace(old, new)
    replace = {}
    for path, text in texts.items():
        source = folder / pathlib.Path(path).name
        source.write_text(text)
        replace[str(root / path)] = str(source)
    overlay = folder / "overlay.json"
    overlay.write_text(json.dumps({"Replace": replace}))
    result = subprocess.run((own[0] if own else run) + ["-overlay", str(overlay)], cwd=root, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
    (folder / "test.log").write_text(result.stdout)
    killed = result.returncode != 0 and "--- FAIL: Test" in result.stdout and "panic: test timed out" not in result.stdout and "[build failed]" not in result.stdout
    print(name, "KILLED" if killed else "SURVIVED/SETUP", flush=True)
    if not killed:
        failed.append(name)
print("TOTAL", len(mutants), "KILLED", len(mutants) - len(failed), "MISSED", failed)
sys.exit(bool(failed))
