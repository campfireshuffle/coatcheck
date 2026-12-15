"""Mutation doctor for coatcheck export: each mutant must fail its test in
the Export check, run as CONTRIBUTING.md's Checks table names it, and the
Export section must name each file the doctor mutates."""
import json
import os
import pathlib
import re
import shlex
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
cli, daemon, files, admin = "cmd/coatcheck/export.go", "internal/server/operations.go", "internal/files/files.go", "cmd/coatcheck/main.go"
mutants = [
    ("symlink-replaced", cli, "target, err = filepath.EvalSymlinks(path)", "target, err = path, nil", "TestExportThroughSymlink"),
    ("foreign-dropped", cli, "case owned:", "case true:", "TestExportUpsert"),
    ("stale-kept", cli, "case owned:", "case false:", "TestExportUpsert"),
    ("foreign-taken-over", cli, "\t\tcase exported:\n", "\t\tcase false:\n", "TestExportRefusesForeignKey"),
    ("any-port-owned", cli, "onHost && u.Port() == port", "onHost && port != \"\"", "TestExportUpsert"),
    ("old-listen-refused", cli, "owned := onPort || onHost && routed", "owned := onPort || onHost && false && routed", "TestExportAfterListenChanges"),
    ("any-host-owned", cli, "owned := onPort || onHost && routed", "owned := onPort || (onHost || true) && routed", "TestExportAfterListenChanges"),
    ("localhost-not-own", cli, "(strings.EqualFold(u.Hostname(), host) || loopback(u.Hostname()) && loopback(host))", "strings.EqualFold(u.Hostname(), host)", "TestExportOnLocalhost"),
    ("host-case-matters", cli, 'strings.EqualFold(host, "localhost")', 'host == "localhost"', "TestExportOnLocalhost"),
    ("update-skipped", cli, "case exported && sameJSON(m.value, value):", "case exported && owned:", "TestExportUpdatesItsOwnEntries"),
    ("settings-dropped", cli, "\t\t\t\tm.value = updated\n", "\t\t\t\tm.value = value\n", "TestExportUpdatesItsOwnEntries"),
    ("settings-always-updated", cli, "\t\t\tif !sameJSON(m.value, updated) {\n", "\t\t\tif true {\n", "TestExportUpdatesItsOwnEntries"),
    ("rename-by-key", cli, "\t\tcase owned && routed:\n", "\t\tcase false:\n", "TestExportFollowsRename"),
    ("alias-renamed", cli, "\t\t\tif ours {\n", "\t\t\tif true {\n", "TestExportKeepsAliases"),
    ("alias-not-standing", cli, "\t\t\tserved[name] = true\n", "", "TestExportKeepsAliases"),
    ("byte-order", daemon, "slices.SortFunc(out.Order, order.CompareString)", "slices.SortFunc(out.Order, func(a, b string) int { return strings.Compare(a, b) + 0*order.CompareString(a, b) })", "TestExportNaturalOrder"),
    ("newlines-pile-up", cli, "json.Indent(&b, bytes.TrimSpace(raw), \"\", \"  \")", "json.Indent(&b, raw, \"\", \"  \")", "TestExportEndsInOneNewline"),
    ("temp-name-shown", files, "\t\terr = failed.Err\n", "\t\t_ = failed\n", "TestExportReportsOnlyWrittenChanges"),
    ("missing-folder-unexplained", cli, "\tcase errors.Is(err, fs.ErrNotExist):\n", "\tcase false:\n", "TestExportMissingFolder"),
    ("in-place-write", files, 'os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+"-*")', "os.OpenFile(path, os.O_WRONLY|os.O_TRUNC, 0)", "TestExportWriteFailureKeepsFile"),
    ("mode-lost", files, "tmp.Chmod(mode)", "tmp.Chmod(0o600)", "TestExportUpsert"),
    ("dry-run-writes", cli, "\t\t\tfmt.Println(\"would\", c)\n\t\t}\n\t\treturn nil\n", "\t\t\tfmt.Println(\"would\", c)\n\t\t}\n", "TestExportDryRun"),
    ("invalid-overwritten", cli, '\tif err != nil {\n\t\treturn fmt.Errorf("%s: %w; left it unchanged", path, err)', '\tif false {\n\t\treturn fmt.Errorf("%s: %w; left it unchanged", path, err)', "TestExportRefusesInvalidJSON"),
    ("filter-ignored", cli, 'd.call("export", c.ExportInput, &out)', 'd.call("export", server.ExportInput{}, &out)', "TestExportPrints"),
    ("unsorted", daemon, "\tslices.SortFunc(out.Order, order.CompareString)\n", "\t_ = order\n", "TestExportSorts"),
    ("order-gaps-fail-open", cli, "len(listed) != len(out.Order) || len(listed) != len(out.MCPServers)", "len(listed) != len(out.Order)", "TestExportNeedsTheOrder"),
    ("order-repeats-fail-open", cli, "len(listed) != len(out.Order) || len(listed) != len(out.MCPServers)", "len(listed) != len(out.MCPServers)", "TestExportNeedsTheOrder"),
    ("no-trailing-newline", cli, "\tb.WriteByte('\\n')\n", "", "TestExportPrints"),
    ("answers-unchecked", admin, "\tif out != nil && !publishes(d.schemas[name], reflect.TypeOf(out).Elem()) {\n", "\tif false {\n", "TestOlderDaemonRefused"),
    ("items-unchecked", admin, 'return publishes(s["items"], t.Elem())', "return true", "TestOlderDaemonRefused"),
    ("omitempty-required", admin, '!strings.Contains(options, "omitempty") && !slices.Contains(required, any(name))', '!strings.Contains(options, "never") && !slices.Contains(required, any(name))', "TestDaemonOfThisVersion"),
    ("version-unchecked", admin, "released(version) && theirs.Version != version {", "released(version) && false {", "TestDaemonOfAnotherVersion"),
    ("dev-compared", admin, "theirs != nil && released(theirs.Version) && released(version) && theirs.Version != version {", "theirs != nil && theirs.Version != version {", "TestDaemonOfThisVersion"),
]

# The check is the Run cell of the row whose Doctor cell runs this file; the
# section is the prose under "### Export". The cell is run as a reader would
# copy it from the raw file, so it must not hold a table-escaped pipe.
contributing = (root / "CONTRIBUTING.md").read_text()
[row] = [line for line in contributing.splitlines() if line.startswith("|") and "verification/export/doctor.py" in line]
check = shlex.split(re.split(r"(?<!\\)\|", row)[2].strip().strip("`"))
section = contributing.split("\n### Export\n", 1)[1].split("\n#", 1)[0]
unnamed = sorted({source for _, source, *_ in mutants if "`" + source + "`" not in section})
assert not unnamed, ("CONTRIBUTING.md's Export section doesn't name", unnamed)
print("Check:", shlex.join(check), flush=True)

reference = subprocess.run(check + ["-count=1", "-race"], cwd=root, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
(scratch / "reference.log").write_text(reference.stdout)
if reference.returncode != 0:
    sys.exit("Reference failed; inspect " + str(scratch / "reference.log"))

failed = []
for name, source, old, new, test in mutants:
    original = (root / source).read_text()
    assert original.count(old) == 1, (name, original.count(old))
    folder = scratch / name
    folder.mkdir()
    mutated = folder / pathlib.Path(source).name
    mutated.write_text(original.replace(old, new))
    overlay = folder / "overlay.json"
    overlay.write_text(json.dumps({"Replace": {str(root / source): str(mutated)}}))
    command = check + ["-overlay", str(overlay), "-count=1", "-v"]
    result = subprocess.run(command, cwd=root, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True, timeout=300)
    (folder / "test.log").write_text(result.stdout)
    killed = result.returncode != 0 and "--- FAIL: " + test + " (" in result.stdout and "[build failed]" not in result.stdout
    print(name, "KILLED" if killed else "SURVIVED/SETUP", flush=True)
    if not killed:
        failed.append(name)
print("TOTAL", len(mutants), "KILLED", len(mutants) - len(failed), "MISSED", failed)
sys.exit(bool(failed))
