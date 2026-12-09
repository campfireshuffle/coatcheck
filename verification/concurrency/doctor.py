"""Mutation doctor for sign-ins stored by reference: saving the state is the only commit point."""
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
state = "internal/config/state.go"
mutants = [
    ("keep-reference-on-sign-out", [(operations, '\t\t\tnow.Credential = ""\n', '\t\t\t_ = now\n')]),
    ("move-signs-out", [(config, "vault.Origin(definition.URL) != vault.Origin(s.URL) {", "vault.Origin(definition.URL) != vault.Origin(s.URL) || true {")]),
    ("block-on-delete-failure", [
        (manager, "func (m *Manager) Forget(ids []string) {", "func (m *Manager) Forget(ids []string) error {"),
        (manager, "\t\tif err != nil {\n\t\t\tslog.Warn(\"could not delete an unused sign-in\", \"item\", id, \"error\", err)\n\t\t}\n\t}\n}", "\t\tif err != nil {\n\t\t\tslog.Warn(\"could not delete an unused sign-in\", \"item\", id, \"error\", err)\n\t\t\treturn err\n\t\t}\n\t}\n\treturn nil\n}"),
        (manager, "\t\t\tm.Forget([]string{id})\n", "\t\t\t_ = m.Forget([]string{id})\n"),
        (server, "\ts.auth.Forget(slices.Collect(maps.Values(before.Credentials)))\n\treturn nil\n", "\tif err := s.auth.Forget(slices.Collect(maps.Values(before.Credentials))); err != nil {\n\t\treturn &operationError{http.StatusInternalServerError, \"could not forget sign-in\"}\n\t}\n\treturn nil\n"),
    ]),
    ("delete-before-save", [
        (server, "\t\t\terr = save(cfg, s.configPath)\n", "\t\t\ts.configureAuth(cfg)\n\t\t\ts.auth.Forget(slices.Collect(maps.Values(before.Credentials)))\n\t\t\terr = save(cfg, s.configPath)\n"),
    ]),
    ("delete-kept", [(manager, "\t\tif kept {\n\t\t\tcontinue\n\t\t}\n", "\t\tif false && kept {\n\t\t\tcontinue\n\t\t}\n")]),
    ("drop-profile-deletes-server", [(config, "\tc.Profiles = slices.DeleteFunc(c.Profiles, func(q *Profile) bool { return q == p })\n",
        "\tc.Servers = slices.DeleteFunc(c.Servers, func(s *Server) bool { return slices.Contains(p.Servers, s.ID) })\n\tc.Profiles = slices.DeleteFunc(c.Profiles, func(q *Profile) bool { return q == p })\n")]),
    ("sign-out-writes-config", [(config, "\treturn c.state().save(dir)\n}\n\n// encode is", "\tif raw, err := c.encode(); err == nil {\n\t\twriteFile(path, raw)\n\t}\n\treturn c.state().save(dir)\n}\n\n// encode is")]),
    ("prune-by-server", [
        (manager, "\t\tif kept {\n\t\t\tcontinue\n\t\t}\n", "\t\t_ = kept\n"),
        (server, "\ts.auth.Forget(slices.Collect(maps.Values(before.Credentials)))\n", "\tvar gone []string\n\tfor id, credential := range maps.All(before.Credentials) {\n\t\tif now := cfg.Server(id); now == nil || now.Credential != credential {\n\t\t\tgone = append(gone, credential)\n\t\t}\n\t}\n\ts.auth.Forget(gone)\n"),
    ]),
    ("prune-kept", [(state, "\t\tif s.Credential != \"\" {\n\t\t\tst.Credentials[s.ID] = s.Credential", "\t\tif s.Credential != \"\" && len(st.Credentials) == 0 {\n\t\t\tst.Credentials[s.ID] = s.Credential")]),
    ("no-key-lock", [(manager, "\t\tl.Lock()\n\t\terr := vault.Delete(id)\n\t\tl.Unlock()\n", "\t\terr := vault.Delete(id)\n\t\t_ = l\n")]),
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
