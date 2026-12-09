#!/bin/sh
# Subset/ordinary checks, then reference and SEP-2640 rejection mutants.
set -eu
cd "$(dirname "$0")/../../.."
go test ./verification/skills/differential -count=1 "$@"

scratch=${COATCHECK_SKILLS_SCRATCH:-${TMPDIR:-/tmp}}
mkdir -p "$scratch"
copy=$(mktemp -d "$scratch/coatcheck-skills-differential.XXXXXX")
trap 'rm -rf "$copy"' EXIT HUP INT TERM
rsync -a --exclude .git --exclude web/node_modules ./ "$copy"
cp "$copy/internal/skills/skills.go" "$copy/skills.original"
python3 - "$copy/internal/skills/skills.go" <<'PY'
import pathlib, sys
p = pathlib.Path(sys.argv[1])
old = '''\tfor k := range front {
\t\tif !slices.Contains(fields, k) {
\t\t\treturn fmt.Errorf("unexpected frontmatter field %s", k)
\t\t}
\t}
'''
text = p.read_text()
assert text.count(old) == 1, "mutant anchor moved"
p.write_text(text.replace(old, ""))
PY
if (cd "$copy" && go test ./verification/skills/differential -count=1 >"$copy/reference-mutant.log" 2>&1); then
	echo "FAIL: unknown-field mutant passed"
	exit 1
fi
grep -q 'skills-ref accepts=false, SEP-2640 accepts=true, Load error <nil>' "$copy/reference-mutant.log" || { cat "$copy/reference-mutant.log"; echo "FAIL: unknown-field mutant failed for another reason"; exit 1; }
echo "ok: unknown-field mutant rejected by subset differential"
cp "$copy/skills.original" "$copy/internal/skills/skills.go"
python3 - "$copy/internal/skills/skills.go" <<'PY'
import pathlib, sys
p = pathlib.Path(sys.argv[1])
old = '''\tif !sep2640Name.MatchString(raw) || strings.Contains(raw, "--") {
\t\treturn errors.New("name must match the MCP SEP-2640 naming rule")
\t}
'''
text = p.read_text()
assert text.count(old) == 1, "mutant anchor moved"
p.write_text(text.replace(old, ""))
PY
if (cd "$copy" && go test ./verification/skills -count=1 -run TestConformance >"$copy/mutant.log" 2>&1); then
	echo "FAIL: missing SEP-2640 mutant passed"
	exit 1
fi
grep -q 'Error: skill://café/SKILL.md: name "café"' "$copy/mutant.log" &&
	grep -q -- '- sep-2640-name-naming-rules:' "$copy/mutant.log" || { cat "$copy/mutant.log"; echo "FAIL: missing SEP-2640 mutant failed for another reason"; exit 1; }
echo "ok: missing SEP-2640 mutant rejected by conformance"
