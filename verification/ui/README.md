# Shared UI regression check

Sync commit: `0faf94f` (server-first status; shared controls unchanged).

## Run

Requires Go, pnpm, Python 3, Node/npm, and the pinned browser tools below.
From the repository root:

```sh
verification/ui/run.sh 17990
verification/ui/run.sh --doctor 17991
```

The port is optional (default `17990`) and must be free on loopback. The normal
command builds the current checkout's web UI and Go binary in a temporary source
snapshot, starts its daemon with an empty scratch config, drives headless
Chromium, and exits nonzero on a violation or infrastructure error. It installs
web dependencies with `pnpm install --frozen-lockfile` if absent. It removes its
scratch files and stops only the daemon and isolated browser sessions it starts.
It does not change product sources, embedded assets, or Go module files.

The browser mocks `/api/status` with one server with a signed-out example account before the
first application navigation. The daemon has no configured servers, so this
check never reads or writes the real Keychain. It does not click Sign in,
Remove, or submit the form, and does not contact the example upstream.

## One-time browser install

Use `agent-browser` **0.45.0** and Chrome/Chromium **158.0.8127.108**. The runner
rejects other versions rather than silently testing a different browser.

```sh
npm install --global agent-browser@0.45.0
agent-browser install
```

`agent-browser install` downloads Chrome for Testing. If its current download
is not the pinned version, download version `158.0.8127.108` from the
[Chrome for Testing archive](https://googlechromelabs.github.io/chrome-for-testing/).
The archive URL pattern is
`https://storage.googleapis.com/chrome-for-testing-public/158.0.8127.108/PLATFORM/chrome-PLATFORM.zip`,
where `PLATFORM` is `mac-arm64`, `mac-x64`, or `linux64`. Extract it and set
`CHROMIUM` to the extracted Chrome executable. On Linux, install the required
browser system libraries too (`agent-browser install --with-deps`).

The runner uses `CHROMIUM` if set. Otherwise it checks `chromium`, `google-chrome`,
and the standard macOS Google Chrome application executable. It always passes
that executable explicitly to agent-browser and forces headless mode. Browser
sessions use no personal Chrome profile.

## Properties and coverage

Every shared control's effective hit area is at least 40 by 40 CSS pixels on fine
pointers and at least 44 by 44 CSS pixels on coarse pointers, without overlapping
neighbours. Under `prefers-reduced-motion`, the dialog does not scale or translate
on entry or exit. Shared buttons never use `transition: all`.

Covered product files:

- `web/src/components/ui/button.tsx`
- `web/src/components/ui/input.tsx`
- `web/src/components/ui/dialog.tsx`

This adopts the original fixer browser probe, rather than replacing it with
source-string assertions. It measures eight live shared controls: Add server,
Sign in, Remove example, three form inputs, Add, and dialog Close. Each target's
layout bounds must meet the size floor; four inset edge-midpoint hit tests must
reach that control; pairwise rectangles in each active surface must not overlap.
The modal is measured after entry animations finish. Background controls are
measured before opening the modal, since modal occlusion is intentional.

The fine-pointer case uses an 1100 by 850 viewport. The coarse-pointer case uses
agent-browser's iPhone 14 emulation with reduced motion. Both media queries are
asserted, so broken emulation cannot produce a pass. Computed button transition
properties must exclude `all`. A mutation observer captures the dialog's entry
and exit animation scale and translation parameters. Normal motion retains its
`.95` zoom; reduced motion uses scale `1` and zero translation deltas. Static
centering transforms are not animation deltas.

Coverage is the shared components as exercised by this fixture, not every
variant, arbitrary consumer override, or non-shared native control. Four edge
samples are not an exhaustive hit map. Coarse pointers are browser-emulated;
this check does not replace real-device touch testing or a visual design review.

## Doctor evidence

The doctor archives HEAD into scratch copies. It never checks out another
revision or mutates the worktree. The baseline restores only the three shared
controls from `648d545`, keeping the current API and app. Each property mutant
starts independently from HEAD. It rebuilds and reruns the browser check.
An infrastructure error cannot count as a successful rejection: each negative
case must exit `1` and print the expected property failure.

Observed output (normal run: 5 seconds; doctor: 22 seconds, warm caches):

```text
=== baseline: exit 1 ===
FAIL hit-area normal/Add server: 115.03125x32, floor 40, hits=True
FAIL transition normal/Add server: transition all
FAIL reduced-motion reduced: animation scale=['.95', '.95'], translation=['0', '0', '0', '0']
FAIL: 27 violated assertions
=== hit-area: exit 1 ===
FAIL hit-area reduced/Remove example: 40x40, floor 44, hits=True
FAIL: 8 violated assertions
=== reduced-motion: exit 1 ===
FAIL reduced-motion reduced: animation scale=['.95', '.95'], translation=['0', '0', '0', '0']
FAIL: 1 violated assertions
=== transition: exit 1 ===
FAIL transition normal/Add server: transition all
FAIL: 10 violated assertions
=== fixed: exit 0 ===
normal: 8 controls; floor 40; overlaps=0; scale=['.95', '.95']; translation=['0', '0', '0', '0']
reduced: 8 controls; floor 44; overlaps=0; scale=['1', '1']; translation=['0', '0', '0', '0']
PASS: 0 violated assertions
PASS doctor: baseline and three property mutants rejected; current product accepted (23s)
```

The hit-area mutant removes the coarse-pointer minimum dimensions from Button
and Input. The reduced-motion mutant removes `motion-safe:` from the two dialog
zoom classes. The transition mutant replaces Button's named transition list with
`transition-all`. Baseline failure output is abbreviated above; the doctor prints
all failing assertions when run.
