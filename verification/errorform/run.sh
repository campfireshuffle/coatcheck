#!/bin/sh
# The error-form check. See README.md.
#   run.sh            run the check; exit 1 on a violation
#   run.sh --untag    also fail on the tagged (known) violations
#   run.sh --list     print every message checked
#   run.sh --mutants  run the check against each broken copy; each must fail
set -eu
cd "$(dirname "$0")/../.."
command -v go >/dev/null || { echo "go not found: brew install go"; exit 2; }

# Prints the violations, the tagged ones and the reach count; exits as go test does.
check() {
	log=$(mktemp)
	status=0
	go test ./cmd/coatcheck -run '^TestErrorForm$' -count=1 -v "$@" >"$log" 2>&1 || status=$?
	grep -v -e '^=== ' -e '^    --- PASS' -e ' INFO ' -e ' WARN ' -e 'errorform_test.go:[0-9]*: reach:' "$log" | awk 'f || /^reach:|VIOLATION|TAGGED|FAIL|^ok|panic|cannot|undefined/ {f=1} f' 
	rm -f "$log"
	return $status
}

case "${1:-}" in
"") check ;;
--untag) ERRORFORM_UNTAG=1 check ;;
--list) ERRORFORM_LIST=1 check ;;
--mutants)
	scratch=${COATCHECK_ERRORFORM_SCRATCH:-${TMPDIR:-/tmp}}
	mkdir -p "$scratch"
	copy=$(mktemp -d "$scratch/coatcheck-errorform-mutant.XXXXXX")
	trap 'rm -rf "$copy"' EXIT HUP INT TERM
	failed=0
	# name|file|old|new|the rule it must break
	while IFS='|' read -r name file old new rule; do
		[ -n "$name" ] || continue
		rm -rf "$copy" && mkdir -p "$copy"
		rsync -a --exclude .git --exclude web/node_modules ./ "$copy"
		python3 - "$copy/$file" "$old" "$new" <<'PY'
import pathlib, sys
p, old, new = pathlib.Path(sys.argv[1]), sys.argv[2], sys.argv[3]
text = p.read_text()
assert text.count(old) >= 1, f'mutant anchor moved in {p}: {old!r}'
p.write_text(text.replace(old, new))
PY
		if (cd "$copy" && go test ./cmd/coatcheck -run '^TestErrorForm$' -count=1 >"$copy/mutant.log" 2>&1); then
			echo "FAIL: mutant $name passed"
			failed=1
		elif grep -q "breaks: .*$rule" "$copy/mutant.log"; then
			echo "ok: mutant $name rejected ($rule)"
		else
			grep -E 'VIOLATION|breaks:|FAIL|error' "$copy/mutant.log" | head -20
			echo "FAIL: mutant $name failed for another reason"
			failed=1
		fi
	done <<'MUTANTS'
command-prefix|cmd/coatcheck/main.go|		return unprefixed(err)|		return err|command prefix
server-wording|internal/proxy/proxy.go|"coatcheck: %s: %s; next: coatcheck sign-in --server %s"|"coatcheck: server %s: %s; next: coatcheck sign-in --server %s"|"server <name>:" wording
bare-library-error|internal/stdio/stdio.go|		return nil, errors.New(`command has an unclosed quote, an unquoted ( or ), or a trailing \`)|		return nil, err|bare library error
capital-start|cmd/coatcheck/main.go|errors.New("not running; next:|errors.New("Not running; next:|capital start
next-prose|internal/proxy/proxy.go|"coatcheck: no such server; next: coatcheck status"|"coatcheck: no such server; next: see the endpoints in coatcheck status"|next: not followed by a coatcheck or brew command
next-trailing-prose|internal/proxy/proxy.go|"coatcheck: no such server; next: coatcheck status"|"coatcheck: no such server; next: coatcheck status to find the endpoint"|next: not followed by a coatcheck or brew command
next-not-a-command|internal/server/server.go|"coatcheck: no such endpoint; next: coatcheck status"|"coatcheck: no such endpoint; next: coatcheck endpoints"|next: not followed by a coatcheck or brew command
or-trailing-prose|cmd/coatcheck/main.go|(or stop and rerun coatcheck serve)"|(or stop and rerun coatcheck serve) to load this build"|next: not followed by a coatcheck or brew command
or-other-advice|cmd/coatcheck/main.go|(or stop and rerun coatcheck serve)"|(or restart it however you run it)"|next: not followed by a coatcheck or brew command
by-hand-after-upgrade|cmd/coatcheck/main.go|"upgrade this CLI", "brew upgrade coatcheck"|"upgrade this CLI", "brew upgrade coatcheck (or stop and rerun coatcheck serve)"|next: not followed by a coatcheck or brew command
secret-server-wording|internal/server/operations.go|fmt.Errorf("%s: %w", srv.Name, config.ErrNeedsURL)|fmt.Errorf("server %s: %w", srv.Name, config.ErrNeedsURL)|"server <name>:" wording
signin-command-prefix|cmd/coatcheck/main.go|errors.New("--client-secret and --api-key cannot be combined")|errors.New("server edit: --client-secret and --api-key cannot be combined")|command prefix
key-next-not-a-command|internal/proxy/proxy.go|needs an API key; next: coatcheck server edit --server %s --api-key"|needs an API key; next: coatcheck server edit --server %s --api-key KEY"|next: not followed by a coatcheck or brew command
signin-next-in-detail|cmd/coatcheck/main.go|strings.Cut(e.why.Detail, "next: ")|strings.Cut(e.why.Detail, "\x00")|next: not followed by a coatcheck or brew command
double-prefix|internal/server/operations.go|fmt.Errorf("no server %q"|fmt.Errorf("coatcheck: no server %q"|more than one coatcheck: prefix
MUTANTS
	exit $failed
	;;
*) echo "usage: $0 [--untag | --list | --mutants]" >&2; exit 2 ;;
esac
