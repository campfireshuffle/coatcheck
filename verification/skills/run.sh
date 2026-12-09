#!/bin/sh
# Reference run, then a product mutant that breaks one digest must fail.
set -eu
cd "$(dirname "$0")/../.."
go test ./verification/skills -count=1 "$@"

scratch=${COATCHECK_SKILLS_SCRATCH:-${TMPDIR:-/tmp}}
mkdir -p "$scratch"
copy=$(mktemp -d "$scratch/coatcheck-skills-mutant.XXXXXX")
trap 'rm -rf "$copy"' EXIT HUP INT TERM
rsync -a --exclude .git --exclude web/node_modules ./ "$copy"
python3 - "$copy/internal/skills/skills.go" <<'PY'
import pathlib, sys
p = pathlib.Path(sys.argv[1])
old = 'sum := sha256.Sum256(data)'
text = p.read_text()
assert text.count(old) == 1, 'mutant anchor moved'
p.write_text(text.replace(old, 'sum := sha256.Sum256(append(data[:len(data):len(data)], 0))'))
PY
if (cd "$copy" && go test ./verification/skills -count=1 -run TestHostLoadsEveryListedSkill >"$copy/mutant.log" 2>&1); then
	echo "FAIL: digest mutant passed"
	exit 1
fi
grep -q 'does not match the bytes served' "$copy/mutant.log" || { cat "$copy/mutant.log"; echo "FAIL: digest mutant failed for another reason"; exit 1; }
echo "ok: digest mutant rejected"
