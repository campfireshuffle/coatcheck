"""Mutation doctor for sign-ins as files: a sign-in is its file, which nothing but its server reaches."""
import json
import os
import pathlib
import subprocess
import sys
import tempfile

root = pathlib.Path(__file__).resolve().parents[2]
scratch = pathlib.Path(tempfile.mkdtemp(prefix="coatcheck-concurrency-mutants-", dir=os.environ.get("COATCHECK_CONCURRENCY_SCRATCH")))
print("Mutation logs:", scratch, flush=True)
manager, server, operations, config = "internal/auth/manager.go", "internal/server/server.go", "internal/server/operations.go", "internal/config/config.go"
mutants = [
    ("keep-file-on-sign-out", [(manager, "\tif err := m.store.Delete(id); err != nil {\n\t\treturn storeUnavailable(err)\n\t}\n", "\tif err := error(nil); err != nil {\n\t\treturn storeUnavailable(err)\n\t}\n")]),
    ("refresh-after-sign-out", [(manager, "current := m.accounts[s.id] == a && a.gen == s.gen", "current := m.accounts[s.id] == a")]),
    ("refresh-after-remove", [(manager, "current := m.accounts[s.id] == a && a.gen == s.gen", "current := a.gen == s.gen")]),
    ("move-signs-out", [(server, "vault.Origin(srv.URL) != origin {", "vault.Origin(srv.URL) != origin || true {")]),
    ("move-keeps-sign-in", [(server, "vault.Origin(srv.URL) != origin {", "false {"), (manager, "!ok || vault.Origin(rawURL) != a.origin {", "!ok {")]),
    ("sign-out-first-skipped", [(server, "\t\t\tif err := s.auth.SignOut(id); err != nil {\n\t\t\t\treturn err\n\t\t\t}\n", "\t\t\t_ = s.auth\n")]),
    ("orphan-kept", [(manager, "\t\tif _, ok := targets[id]; !ok {\n\t\t\tm.remove(id)", "\t\tif false {\n\t\t\tm.remove(id)")]),
    ("removed-kept", [(manager, "\tfor id, a := range dropped {\n\t\ta.mu.Lock()\n\t\tm.remove(id)\n", "\tfor _, a := range dropped {\n\t\ta.mu.Lock()\n")]),
    ("drop-profile-deletes-server", [(config, "\tc.Profiles = slices.DeleteFunc(c.Profiles, func(q *Profile) bool { return q == p })\n",
        "\tc.Servers = slices.DeleteFunc(c.Servers, func(s *Server) bool { return slices.Contains(p.Servers, s.ID) })\n\tc.Profiles = slices.DeleteFunc(c.Profiles, func(q *Profile) bool { return q == p })\n")]),
    ("rewrite-unchanged-config", [(config, "\tif !rewrite {\n\t\treturn nil\n\t}\n", "")]),
]
run = ["verification/concurrency/run.sh", "-timeout", "300s"]
reference = subprocess.run(run, cwd=root, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
(scratch / "reference.log").write_text(reference.stdout)
if reference.returncode != 0:
    sys.exit("Reference failed; inspect " + str(scratch / "reference.log"))
failed = []
for name, edits in mutants:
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
    result = subprocess.run(run + ["-overlay", str(overlay)], cwd=root, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
    (folder / "test.log").write_text(result.stdout)
    killed = result.returncode != 0 and "--- FAIL: Test" in result.stdout and "panic: test timed out" not in result.stdout and "[build failed]" not in result.stdout
    print(name, "KILLED" if killed else "SURVIVED/SETUP", flush=True)
    if not killed:
        failed.append(name)
print("TOTAL", len(mutants), "KILLED", len(mutants) - len(failed), "MISSED", failed)
sys.exit(bool(failed))
