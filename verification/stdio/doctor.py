"""Mutation doctor for stdio servers: each mutant must fail the test it names."""
import json
import os
import pathlib
import shutil
import subprocess
import sys
import tempfile
import atexit

# Each mutation is a fresh build; keep them out of the shared Go build cache.
cache = tempfile.mkdtemp(prefix="coatcheck-doctor-gocache-")
os.environ["GOCACHE"] = cache
atexit.register(shutil.rmtree, cache, True)

root = pathlib.Path(__file__).resolve().parents[2]
scratch = pathlib.Path(tempfile.mkdtemp(prefix="coatcheck-stdio-mutants-", dir=os.environ.get("COATCHECK_STDIO_SCRATCH")))
print("Mutation logs:", scratch, flush=True)

host, env = "internal/stdio/stdio.go", "internal/stdio/env.go"
mutants = [
    ("no-process-group", host, "SysProcAttr: &syscall.SysProcAttr{Setpgid: true}", "SysProcAttr: &syscall.SysProcAttr{}", "TestStopsKillTheGroup"),
    ("group-survives", host, "\tsyscall.Kill(-c.cmd.Process.Pid, sig)\n", "", "TestStopsKillTheGroup"),
    ("detached-survive", host, "\t\t\tsyscall.Kill(pid, sig)\n", "", "TestStopsKillTheGroup"),
    ("detached-check-survives", host, "\t\t\tsyscall.Kill(pid, sig)\n", "", "TestStopsChecks"),
    ("detached-crash-survives", host, "\tc.signal(syscall.SIGKILL)\n", "\tsyscall.Kill(-c.cmd.Process.Pid, syscall.SIGKILL)\n", "TestCrashStopsDetached"),
    ("signal-no-retrace", host, "\tall := c.trace()\n\tsyscall.Kill(-c", "\tall := processes()\n\tsyscall.Kill(-c", "TestExitStopsDetached"),
    ("tree-sigterm-skipped", host, "\tc.signal(syscall.SIGTERM)\n", "\tsyscall.Kill(-c.cmd.Process.Pid, syscall.SIGTERM)\n", "TestStopTermsDetached"),
    ("traced-after-stdin", host, "\tc.trace() // while", "\t// while", "TestStopsKillTheGroup"),
    ("descendants-skipped", host, "\t\tnext = append(next, children[pid]...)\n", "", "TestStopsKillTheGroup"),
    ("reused-pid-killed", host, "ok && p.start == start {", "ok && (p.start == start || true) {", "TestReusedPidSpared"),
    ("exit-via-pipe", host, "\t\tcmd.Wait()\n", "\t\tcmd.Process.Wait()\n", "TestExitWithHeldOutput"),
    ("stdout-cut-at-exit", host, "\tc.stdout.count()\n", "\tc.stdout.Close()\n", "TestExitKeepsOutputForSlowReader"),
    ("pipe-not-counted", host, "unix.IoctlGetInt(int(fd), fionread)", "unix.IoctlGetInt(int(fd), 0)", "TestExitKeepsOutputForSlowReader"),
    ("deadline-after-exit", host, "o.file.SetReadDeadline(time.Time{})", "o.file.SetReadDeadline(time.Now().Add(grace))", "TestExitKeepsOutputForSlowReader"),
    ("count-ignored", host, "\t\tif o.left == 0 {\n", "\t\tif false {\n", "TestExitWithHeldOutput"),
    ("no-decrement", host, "\t\t\to.left -= n\n", "", "TestExitKeepsOutputForSlowReader"),
    ("no-cap", host, "\t\t\tb = b[:min(len(b), o.left)]\n", "", "TestExitKeepsOutputForSlowReader"),
    ("stderr-not-counted", host, "\tc.stderr.count()\n", "", "TestExitWithHeldOutput"),
    ("read-not-interrupted", host, "\to.file.SetReadDeadline(time.Now())\n", "", "TestExitWithHeldOutput"),
    ("no-sigterm", host, "\tc.signal(syscall.SIGTERM)\n", "", "TestStopOrder"),
    ("stdin-kept", host, "\tc.stdin.Close()\n\tif c.exitsWithin(grace)", "\tif c.exitsWithin(grace)", "TestStopOrder"),
    ("check-outlives-close", host, "h.closed = true\n\tfor _, p := range h.programs {\n\t\tp.stopCheck(ErrStopping)\n", "h.closed = true\n\tfor _, p := range h.programs {\n", "TestStopsChecks"),
    ("check-outlives-removal", host, "delete(h.programs, id)\n\t\tp.stopCheck(nil)\n", "delete(h.programs, id)\n", "TestStopsChecks"),
    ("check-stop-uncaused", host, "p.stopCheck(ErrStopping)", "p.stopCheck(nil)", "TestStopEndsCheckAsStopping"),
    ("check-not-awaited-at-close", host, "h.stopping.Go(func() {\n\t\tdefer cancel()", "new(sync.WaitGroup).Go(func() {\n\t\tdefer cancel()", "TestStopsChecks"),
    ("check-closes-first", host, "\tbyItself := c.stop()\n\tif err == nil {\n\t\tsession.Close()\n\t}\n", "\tif err == nil {\n\t\tsession.Close()\n\t}\n\tbyItself := c.stop()\n", "TestCheckLetsTheChildFinish"),
    ("line-capped", host, "MaxLineLength: -1", "MaxLineLength: 0", "TestLargeMessage"),
    ("stop-skips-calls", host, "\t\twhy := \"coatcheck: \" + name + \": stopped\"\n", "\t\twhy := \"coatcheck: \" + name + \": stopped\"\n\t\tif lost == nil {\n\t\t\ts.calls = nil\n\t\t}\n", "TestStopFailsCalls"),
    ("calls-hang", host, "s.up.Write(context.Background(), &jsonrpc.Response{ID: id, Error: failure})", "_, _ = id, failure", "TestCrashEndsTheSession"),
    ("session-outlives-child", host, "\t\tif s.program.sessions[s.id] == s {\n\t\t\tdelete", "\t\tif false {\n\t\t\tdelete", "TestCrashEndsTheSession"),
    ("abandoned-kept", host, "\tif !answer.wrote || answer.status >= 300 {\n", "\tif answer.status >= 300 {\n", "TestAbandonedInitialize"),
    ("late-answer-kept", host, "\tif !answer.wrote || answer.status >= 300 {\n", "\tif answer.status >= 300 {\n", "TestLateInitializeAnswer"),
    ("refusal-kept", host, "\tif !answer.wrote || answer.status >= 300 {\n", "\tif !answer.wrote {\n", "TestRefusedInitialize"),
    ("status-unseen", host, "\t\td.status = status\n", "", "TestRefusedInitialize"),
    ("answer-unseen", host, "\td.wrote = d.wrote || n > 0 && err == nil\n", "", "TestFidelity"),
    ("sessionless-accepted", host, " || !initialize(msg)", " || !initialize(msg) && false", "TestClientFallsBackToInitialize"),
    ("no-backoff", host, "p.failures >= maxFailures && wait > 0", "false && wait > 0", "TestCrashLoopBacksOff"),
    ("backoff-flat", host, "2*p.backoff", "p.backoff", "TestCrashLoopBacksOff"),
    ("slow-exit-counts", host, "quick := time.Since(s.started) < h.quick; quick", "quick := true; quick", "TestAliveResets"),
    ("alive-not-reset", host, "\t\ts.program.failures, s.program.backoff = 0, 0\n", "", "TestAliveResets"),
    ("answer-resets", host, "\tp.checkErr = nil\n}", "\tp.checkErr, p.failures = nil, 0\n}", "TestCrashEndsTheSession"),
    ("answer-excuses", host, "quick := time.Since(s.started) < h.quick; quick", "quick := !s.answered; quick", "TestQuickExitAfterAnswer"),
    ("stderr-unbounded", host, "\t\t\tp.stderr = p.stderr[max(0, len(p.stderr)-stderrLines):]\n", "", "TestCrashLoopBacksOff"),
    ("child-waits", host, "s.child.conn.Write(ctx, &jsonrpc.Response{ID: req.ID, Error: refusal})", "_ = refusal", "TestChildRequestWithoutStream"),
    ("rename-restarts", host, "ok && spec.same(p.spec) {", "ok && spec.same(p.spec) && spec.Name == p.spec.Name {", "TestRenameKeepsSessions"),
    ("change-keeps", host, "return s.Command == o.Command && maps.Equal(s.Env, o.Env) && s.Cwd == o.Cwd", "return s.Command == o.Command && maps.Equal(s.Env, s.Env)", "TestStopsKillTheGroup"),
    ("clean-exit-as-status", host, "\tcase byItself && c.cmd.ProcessState.Success():", "\tcase false:", "TestCheck"),
    ("operator-dropped", host, "case parser.Position >= 0:", "case false:", "TestWords"),
    ("variable-run", host, "ok && ValidEnvName(name) {", "ok && false {", "TestCheck"),
    ("tilde-literal", host, "if words[0], err = files.ExpandHome(words[0]); err != nil {", "if _, err = files.ExpandHome(words[0]); err != nil {", "TestTildeProgram"),
    ("start-is-exit", host, "p.trouble = \"can't start: \" + why", "p.trouble = \"keeps exiting: \" + why", "TestCantStart"),
    ("daemon-path", host, 'program, err := lookPath(words[0], lookup(env, "PATH"))', "program, err := exec.LookPath(words[0])", "TestCheck"),
    ("no-start-check", host, "\th.Configure(specs)\n", "\tfor id, spec := range specs {\n\t\th.programs[id] = &program{spec: spec, sessions: map[string]*session{}}\n\t}\n", "TestStartChecks"),
    ("no-check", host, "\t\t\th.check(p)\n", "", "TestCheck"),
    ("shutdown-skips", host, "h.closed = true\n\tfor _, p := range h.programs {", "h.closed = true\n\tfor _, p := range []*program{} {", "TestStopsKillTheGroup"),
    ("no-idle", host, "time.AfterFunc(h.idle, func() { h.expire(s) })", "time.AfterFunc(h.idle, func() {})", "TestStopsKillTheGroup"),
    ("idle-joins-unlocked", host, "\th.mu.Lock()\n\tdefer h.mu.Unlock()\n\tif !h.closed {\n\t\th.stopping.Go", "\tif true {\n\t\th.stopping.Go", "TestIdleAtClose", "-race"),
    ("idle-not-reset", host, "\tif s.open--; s.open == 0 {\n\t\ts.idle.Reset(h.idle)\n\t}\n", "\ts.open--\n", "TestRequestsResetIdle"),
    ("stream-idles", host, "\ts.open++\n\ts.idle.Stop()\n", "\ts.open++\n\ts.idle.Reset(h.idle)\n", "TestOpenStreamKeepsSession"),
    ("no-login-env", host, "env := slices.Clone(h.env())", "env := []string(nil)", "TestEnvironment"),
    ("own-env-first", host, "env = append(env, name+\"=\"+value)", "env = append([]string{name + \"=\" + value}, env...)", "TestEnvironment"),
    ("cwd-not-folder", host, "case !info.IsDir():", "case false && !info.IsDir():", "TestCheck"),
    ("cwd-ignored", host, "Env: env, Dir: dir,", "Env: env, Dir: os.Getenv(\"HOME\") + dir[:0],", "TestEnvironment"),
    ("shell-vars-kept", env, " && !slices.Contains(shellOnly, name)", "", "TestReadEnv"),
    ("daemon-env-leaks", env, "\t\tcmd.Env = basics\n", "", "TestReadEnv"),
    ("no-user-shell", env, "shell, err := fromUsers()", 'shell, err := "", error(nil)', "TestLoginShell"),
    ("shell-env-ignored", env, 'os.Getenv("SHELL"); shell != ""', 'os.Getenv("SHELL"); false', "TestLoginShell"),
    ("no-shell-basic", env, '"SHELL": shell, ', "", "TestBasicsWithoutEnv"),
    ("no-tmpdir-basic", env, ', "TMPDIR": os.TempDir()', "", "TestBasicsWithoutEnv"),
    ("no-standard-path", env, 'env := []string{"PATH=" + StandardPath}', "env := []string(nil)", "TestReadEnv"),
    ("stdio-proxied", "internal/server/server.go", 'if srv != nil && srv.Command != "" {', "if false {", "TestStdioServer"),
    ("change-not-applied", "internal/server/server.go", "\ts.stdio.Configure(commands(cfg))\n", "", "TestStdioServer"),
    ("shutdown-keeps", "internal/server/server.go", "stopped <- s.stdio.Close(ctx)", "stopped <- nil", "TestStdioServer"),
    ("check-not-awaited", "internal/server/operations.go", "done = s.stdio.Checked(id)", "done = nil", "TestStdioCheckReportsBadCommand"),
    ("two-sources", "internal/config/config.go", "})); set != 1 {", "})); set == 0 {", "TestCommandServers"),
    ("env-without-command", "internal/config/config.go", 'if s.Command == "" && (s.Env != nil || s.Cwd != "") {', "if false {", "TestCommandServers"),
    ("no-eviction", host, "\t\th.evictLocked(p, s)\n", "", "TestSessionCap"),
    ("evicts-newest", host, "used.Before(oldestUsed)", "oldestUsed.Before(used)", "TestSessionCap"),
    ("evicts-busy", host, "s != keep && idle && (", "s != keep && (idle || true) && (", "TestCapSparesBusySessions"),
]

packages = ["./internal/stdio", "./internal/server", "./internal/config"]
reference = subprocess.run(["go", "test", *packages, "-count=1", "-race"], cwd=root, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
(scratch / "reference.log").write_text(reference.stdout)
if reference.returncode != 0:
    sys.exit("Reference failed; inspect " + str(scratch / "reference.log"))

failed = []
for name, source, old, new, test, *flags in mutants:
    original = (root / source).read_text()
    assert original.count(old) == 1, (name, original.count(old))
    folder = scratch / name
    folder.mkdir()
    mutated = folder / pathlib.Path(source).name
    mutated.write_text(original.replace(old, new))
    overlay = folder / "overlay.json"
    overlay.write_text(json.dumps({"Replace": {str(root / source): str(mutated)}}))
    command = ["go", "test", "./" + str(pathlib.Path(source).parent), "-overlay", str(overlay), "-run", "^" + test + "$", "-count=1", "-v", *flags]
    result = subprocess.run(command, cwd=root, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True, timeout=300)
    (folder / "test.log").write_text(result.stdout)
    killed = result.returncode != 0 and "--- FAIL: " + test in result.stdout and "[build failed]" not in result.stdout
    print(name, "KILLED" if killed else "SURVIVED/SETUP", flush=True)
    if not killed:
        failed.append(name)
print("TOTAL", len(mutants), "KILLED", len(mutants) - len(failed), "MISSED", failed)
sys.exit(bool(failed))
