"""Mutation doctor for coatcheck export: each mutant must fail its test."""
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
scratch = pathlib.Path(tempfile.mkdtemp(prefix="coatcheck-export-mutants-", dir=os.environ.get("COATCHECK_EXPORT_SCRATCH")))
print("Mutation logs:", scratch, flush=True)
source = "cmd/coatcheck/export.go"
mutants = [
    ("symlink-replaced", "target, err = filepath.EvalSymlinks(path)", "target, err = path, nil", "TestExportThroughSymlink"),
    ("foreign-dropped", "case overwrite || owned:", "case true:", "TestExportUpsert"),
    ("stale-kept", "case overwrite || owned:", "case overwrite:", "TestExportUpsert"),
    ("replace-unreported", '\t\t\tchanges = append(changes, change{"replace", m.name, " (not CoatCheck\'s)"})\n', "", "TestExportUpsert"),
    ("any-coatcheck-owned", "u.Port() == port && ", "port != \"\" && ", "TestExportUpsert"),
    ("localhost-not-own", "(strings.EqualFold(u.Hostname(), host) || loopback(u.Hostname()) && loopback(host))", "strings.EqualFold(u.Hostname(), host)", "TestExportOnLocalhost"),
    ("host-case-matters", 'strings.EqualFold(host, "localhost")', 'host == "localhost"', "TestExportOnLocalhost"),
    ("update-skipped", "case exported && sameJSON(m.value, value):", "case exported && owned:", "TestExportUpdatesItsOwnEntries"),
    ("settings-dropped", "\t\t\t\tm.value = updated\n", "\t\t\t\tm.value = value\n", "TestExportUpdatesItsOwnEntries"),
    ("settings-always-updated", "\t\t\tif !sameJSON(m.value, updated) {\n", "\t\t\tif true {\n", "TestExportUpdatesItsOwnEntries"),
    ("rename-by-key", "\t\tcase owned && routed:\n", "\t\tcase false:\n", "TestExportFollowsRename"),
    ("alias-renamed", "\t\t\tif ours {\n", "\t\t\tif true {\n", "TestExportKeepsAliases"),
    ("alias-not-standing", "\t\t\tserved[name] = true\n", "", "TestExportKeepsAliases"),
    ("byte-order", "order.CompareString(a.name, b.name)", "strings.Compare(a.name, b.name) + 0*order.CompareString(\"\", \"\")", "TestExportNaturalOrder"),
    ("newlines-pile-up", "json.Indent(&b, bytes.TrimSpace(raw), \"\", \"  \")", "json.Indent(&b, raw, \"\", \"  \")", "TestExportEndsInOneNewline"),
    ("overwrite-keeps-keys", "if raw, err = sjson.DeleteBytes(raw, key(m.name)); err != nil {", "if false {", "TestExportOverwrite"),
    ("colon-as-modifier", 'if strings.HasPrefix(escaped, ":") {', "if false {", "TestExportColonNames"),
    ("temp-name-shown", "\terr := swap(target, mode, data)\n", "\treturn swap(target, mode, data)\n\terr := swap(target, mode, data)\n", "TestExportReportsOnlyWrittenChanges"),
    ("missing-folder-unexplained", "\tcase errors.Is(err, fs.ErrNotExist):\n", "\tcase false:\n", "TestExportMissingFolder"),
    ("overwrite-drops-current", "\t\tvalue, exported := want[m.name]\n", "\t\tvalue, exported := want[m.name]\n\t\texported = exported && !overwrite\n", "TestExportOverwriteKeepsCurrentEntries"),
    ("in-place-write", 'os.CreateTemp(filepath.Dir(target), "."+filepath.Base(target)+".*")', "os.OpenFile(target, os.O_WRONLY|os.O_TRUNC, 0)", "TestExportWriteFailureKeepsFile"),
    ("mode-lost", "tmp.Chmod(mode)", "tmp.Chmod(0o600)", "TestExportUpsert"),
    ("dry-run-writes", "\t\t\tfmt.Println(\"would\", c)\n\t\t}\n\t\treturn nil\n", "\t\t\tfmt.Println(\"would\", c)\n\t\t}\n", "TestExportDryRun"),
    ("invalid-overwritten", '\tif err != nil {\n\t\treturn fmt.Errorf("%s: %w; left it unchanged", path, err)', '\tif false {\n\t\treturn fmt.Errorf("%s: %w; left it unchanged", path, err)', "TestExportRefusesInvalidJSON"),
    ("filter-ignored", 'd.call("export", c.ExportInput, &out)', 'd.call("export", server.ExportInput{}, &out)', "TestExportPrints"),
    ("unsorted", "\tslices.SortFunc(servers, func(a, b member) int { return order.CompareString(a.name, b.name) })\n", "\t_ = order\n", "TestExportSorts"),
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
