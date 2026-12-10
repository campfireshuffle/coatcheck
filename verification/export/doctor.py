"""Mutation doctor for coatcheck export: each mutant must fail its test."""
import json
import os
import pathlib
import subprocess
import sys
import tempfile

root = pathlib.Path(__file__).resolve().parents[2]
scratch = pathlib.Path(tempfile.mkdtemp(prefix="coatcheck-export-mutants-", dir=os.environ.get("COATCHECK_EXPORT_SCRATCH")))
print("Mutation logs:", scratch, flush=True)
source = "cmd/coatcheck/export.go"
mutants = [
    ("symlink-replaced", "target, err = filepath.EvalSymlinks(path)", "target, err = path, nil", "TestExportThroughSymlink"),
    ("foreign-dropped", "case overwrite || owned(m.value, address):", "case true:", "TestExportUpsert"),
    ("stale-kept", "case overwrite || owned(m.value, address):", "case overwrite:", "TestExportUpsert"),
    ("replace-unreported", '\t\t\tchanges = append(changes, change{"replace", m.name, " (not CoatCheck\'s)"})\n', "", "TestExportUpsert"),
    ("any-coatcheck-owned", "u.Port() == port && ", "port != \"\" && ", "TestExportUpsert"),
    ("localhost-not-own", "(strings.EqualFold(u.Hostname(), host) || loopback(u.Hostname()) && loopback(host))", "strings.EqualFold(u.Hostname(), host)", "TestExportOnLocalhost"),
    ("host-case-matters", 'strings.EqualFold(host, "localhost")', 'host == "localhost"', "TestExportOnLocalhost"),
    ("update-skipped", "case exported && sameJSON(m.value, value):", "case exported && owned(m.value, address):", "TestExportUpdatesItsOwnEntries"),
    ("settings-dropped", "doc, err = setRaw(doc, path, updated)", "doc, err = setRaw(doc, path, value)", "TestExportUpdatesItsOwnEntries"),
    ("settings-always-updated", " && !sameJSON(m.value, updated)", "", "TestExportUpdatesItsOwnEntries"),
    ("overwrite-keeps-keys", "if raw, err = sjson.DeleteBytes(raw, key(m.name)); err != nil {", "if false {", "TestExportOverwrite"),
    ("names-as-paths", 'path := "mcpServers." + key(m.name)', 'path := "mcpServers." + m.name', "TestExportOddNames"),
    ("colon-as-modifier", 'if strings.HasPrefix(escaped, ":") {', "if false {", "TestExportColonNames"),
    ("temp-name-shown", "\terr := swap(target, mode, data)\n", "\treturn swap(target, mode, data)\n\terr := swap(target, mode, data)\n", "TestExportReportsOnlyWrittenChanges"),
    ("missing-folder-unexplained", "\tcase errors.Is(err, fs.ErrNotExist):\n", "\tcase false:\n", "TestExportMissingFolder"),
    ("overwrite-drops-current", "\t\tvalue, exported := want[m.name]\n", "\t\tvalue, exported := want[m.name]\n\t\texported = exported && !overwrite\n", "TestExportOverwriteKeepsCurrentEntries"),
    ("in-place-write", 'os.CreateTemp(filepath.Dir(target), "."+filepath.Base(target)+".*")', "os.OpenFile(target, os.O_WRONLY|os.O_TRUNC, 0)", "TestExportWriteFailureKeepsFile"),
    ("mode-lost", "tmp.Chmod(mode)", "tmp.Chmod(0o600)", "TestExportUpsert"),
    ("dry-run-writes", "\t\t\tfmt.Println(\"would\", c)\n\t\t}\n\t\treturn nil\n", "\t\t\tfmt.Println(\"would\", c)\n\t\t}\n", "TestExportDryRun"),
    ("invalid-overwritten", '\tif err != nil {\n\t\treturn fmt.Errorf("%s: %w; left it unchanged", path, err)', '\tif false {\n\t\treturn fmt.Errorf("%s: %w; left it unchanged", path, err)', "TestExportRefusesInvalidJSON"),
    ("filter-ignored", 'd.call("export", c.ExportInput, &out)', 'd.call("export", server.ExportInput{}, &out)', "TestExportPrints"),
    ("unsorted", "\tslices.SortFunc(servers, func(a, b member) int { return strings.Compare(a.name, b.name) })\n", "", "TestExportSorts"),
    ("no-trailing-newline", "\tb.WriteByte('\\n')\n", "", "TestExportPrints"),
]

reference = subprocess.run(["go", "test", "./cmd/coatcheck", "-count=1", "-race"], cwd=root, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
(scratch / "reference.log").write_text(reference.stdout)
if reference.returncode != 0:
    sys.exit("Reference failed; inspect " + str(scratch / "reference.log"))

original = (root / source).read_text()
failed = []
for name, old, new, test in mutants:
    assert original.count(old) == 1, (name, original.count(old))
    folder = scratch / name
    folder.mkdir()
    mutated = folder / "export.go"
    mutated.write_text(original.replace(old, new))
    overlay = folder / "overlay.json"
    overlay.write_text(json.dumps({"Replace": {str(root / source): str(mutated)}}))
    command = ["go", "test", "./cmd/coatcheck", "-overlay", str(overlay), "-run", "^" + test + "$", "-count=1", "-v"]
    result = subprocess.run(command, cwd=root, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True, timeout=300)
    (folder / "test.log").write_text(result.stdout)
    killed = result.returncode != 0 and "--- FAIL: " + test in result.stdout and "[build failed]" not in result.stdout
    print(name, "KILLED" if killed else "SURVIVED/SETUP", flush=True)
    if not killed:
        failed.append(name)
print("TOTAL", len(mutants), "KILLED", len(mutants) - len(failed), "MISSED", failed)
sys.exit(bool(failed))
