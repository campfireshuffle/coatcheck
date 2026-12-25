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
    ("detached-exit-survives", host, "\t\tc.signal(syscall.SIGKILL)\n", "\t\tsyscall.Kill(-c.cmd.Process.Pid, syscall.SIGKILL)\n", "TestExitStopsDetached"),
    ("signal-no-retrace", host, "\tall := c.trace()\n\tsyscall.Kill(-c", "\tall := processes()\n\tsyscall.Kill(-c", "TestStopFindsLateDetached"),
    ("trace-slow", host, "\tall := processes()\n", "\ttime.Sleep(25 * time.Millisecond)\n\tall := processes()\n", "TestExitStopsBrieflyTraceable"),
    ("exit-not-stopped", host, "\t\tclose(c.exited)\n\t\tc.stop()\n", "\t\tclose(c.exited)\n", "TestExitStopsDetached"),
    ("tree-sigterm-skipped", host, "\t\t\tc.signal(syscall.SIGTERM)\n", "\t\t\tsyscall.Kill(-c.cmd.Process.Pid, syscall.SIGTERM)\n", "TestStopTermsDetached"),
    ("traced-after-stdin", host, "\t\tc.trace() // while", "\t\t// while", "TestStopsKillTheGroup"),
    ("descendants-skipped", host, "!inGroup && !found[p.parent] {", "!inGroup {", "TestStopsKillTheGroup"),
    ("one-level-only", host, "found[pid], more = true, true", "found[pid] = inGroup", "TestStopsKillTheGroup"),
    ("reused-pid-killed", host, "ok && p.start == start {", "ok || p.start == start {", "TestReusedPidSpared"),
    ("exit-via-pipe", host, "cmd.ProcessState, _ = cmd.Process.Wait()", "cmd.Wait()", "TestExitKeepsOutputForSlowReader"),
    ("stdout-cut-at-exit", host, "\t\tc.stdout.drain()\n", "\t\tc.stdout.Close()\n", "TestExitKeepsOutputForSlowReader"),
    ("pipe-not-drained", host, "\t\t\to.rest.Write(left[:max(n, 0)])\n", "\t\t\t_ = n\n", "TestExitKeepsOutputForSlowReader"),
    ("deadline-lifted", host, "\to.mu.Lock()\n\tdefer o.mu.Unlock()\n\tif raw", "\to.mu.Lock()\n\tdefer o.mu.Unlock()\n\to.file.SetReadDeadline(time.Time{})\n\tif raw", "TestExitKeepsOutputForSlowReader"),
    ("stderr-not-drained", host, "\t\tc.stderr.drain()\n", "", "TestExitWithHeldOutput"),
    ("read-not-interrupted", host, "\to.file.SetReadDeadline(time.Now())\n", "", "TestExitWithHeldOutput"),
    ("no-sigterm", host, "\t\t\tc.signal(syscall.SIGTERM)\n", "", "TestStopOrder"),
    ("stdin-kept", host, "\t\tc.stdin.Close()\n", "", "TestStopOrder"),
    ("check-outlives", host, "\tp.stopCheck(why)\n", "", "TestStopsChecks"),
    ("check-stop-uncaused", host, "h.stopLocked(p, ErrStopping)", "h.stopLocked(p, nil)", "TestStopsChecks"),
    ("check-not-awaited-at-close", host, "h.stopping.Go(func() {\n\t\tdefer cancel()", "new(sync.WaitGroup).Go(func() {\n\t\tdefer cancel()", "TestStopsChecks"),
    ("check-closes-first", host, "\tc.stop()\n\tif err == nil {\n\t\tsession.Close()\n\t}\n", "\tif err == nil {\n\t\tsession.Close()\n\t}\n\tc.stop()\n", "TestCheckLetsTheChildFinish"),
    ("line-capped", host, "MaxLineLength: -1", "MaxLineLength: 0", "TestLargeMessage"),
    ("stop-skips-calls", host, "\t\twhy := p.name + \": stopped\"\n", "\t\twhy := p.name + \": stopped\"\n\t\tif lost == nil {\n\t\t\ts.calls = nil\n\t\t}\n", "TestStopFailsCalls"),
    ("calls-hang", host, "s.up.Write(context.Background(), &jsonrpc.Response{ID: id, Error: failure})", "_, _ = id, failure", "TestCrashEndsTheSession"),
    ("session-outlives-child", host, "\t\tdelete(p.sessions, s.id)\n", "", "TestCrashEndsTheSession"),
    ("abandoned-kept", host, "answer.Written == 0 || answer.Code >= 300", "answer.Code >= 300", "TestAbandonedInitialize"),
    ("refusal-kept", host, "answer.Written == 0 || answer.Code >= 300", "answer.Written == 0", "TestRefusedInitialize"),
    ("sessionless-accepted", host, ' || req.Method != "initialize"', "", "TestClientFallsBackToInitialize"),
    ("no-backoff", host, "p.failures >= maxFailures && wait > 0", "false && wait > 0", "TestCrashLoopBacksOff"),
    ("backoff-flat", host, "2*p.backoff", "p.backoff", "TestCrashLoopBacksOff"),
    ("slow-exit-counts", host, "time.Since(s.started) < h.quick", "true", "TestAliveResets"),
    ("alive-not-reset", host, "\t\t\tp.failures, p.backoff = 0, 0\n", "", "TestAliveResets"),
    ("answer-resets", host, "s.answered, s.program.checkErr = true, nil", "s.answered, s.program.checkErr, s.program.failures = true, nil, 0", "TestCrashEndsTheSession"),
    ("answer-excuses", host, "time.Since(s.started) < h.quick", "!s.answered", "TestAliveResets"),
    ("stderr-unbounded", host, "\t\t\tp.stderr = p.stderr[max(0, len(p.stderr)-stderrLines):]\n", "", "TestCrashLoopBacksOff"),
    ("child-waits", host, "s.child.conn.Write(ctx, &jsonrpc.Response{ID: req.ID, Error: refusal})", "_ = refusal", "TestChildRequestWithoutStream"),
    ("rename-restarts", host, "ok && spec.same(p.spec) {", "ok && spec.same(p.spec) && spec.Name == p.name {", "TestRenameKeepsSessions"),
    ("change-keeps", host, "return s.Command == o.Command && maps.Equal(s.Env, o.Env) && s.Cwd == o.Cwd", "return s.Command == o.Command && maps.Equal(s.Env, s.Env)", "TestStopsKillTheGroup"),
    ("clean-exit-as-status", host, "\tcase c.byItself && c.cmd.ProcessState.Success():", "\tcase false:", "TestCheck"),
    ("operator-dropped", host, "case parser.Position >= 0:", "case false:", "TestWords"),
    ("variable-run", host, "ok && ValidEnvName(name) {", "ok && false {", "TestCheck"),
    ("tilde-literal", host, "if words[0], err = files.ExpandHome(words[0]); err != nil {", "if _, err = files.ExpandHome(words[0]); err != nil {", "TestCheck"),
    ("start-is-exit", host, "p.failLocked(\"can't start: \"", "p.failLocked(\"keeps exiting: \"", "TestCantStart"),
    ("daemon-path", host, 'program, err := lookPath(words[0], lookup(env, "PATH"))', "program, err := exec.LookPath(words[0])", "TestCheck"),
    ("no-start-check", host, "\th.Configure(specs)\n", "\tfor id, spec := range specs {\n\t\th.programs[id] = &program{spec: spec, sessions: map[string]*session{}}\n\t}\n", "TestCheck"),
    ("no-check", host, "\t\t\th.check(p)\n", "", "TestCheck"),
    ("shutdown-skips", host, "\t\th.stopLocked(p, ErrStopping)\n", "\t\t_ = p\n", "TestStopsKillTheGroup"),
    ("no-idle", host, "time.AfterFunc(h.idle, func() { h.expire(s) })", "time.AfterFunc(h.idle, func() {})", "TestStopsKillTheGroup"),
    ("idle-joins-unlocked", host, "\th.mu.Lock()\n\tdefer h.mu.Unlock()\n\tif !h.closed {\n\t\th.endSoon", "\tif true {\n\t\th.endSoon", "TestIdleAtClose", "-race"),
    ("idle-not-reset", host, "\t\ts.idle.Reset(h.idle)\n", "", "TestIdle"),
    ("stream-idles", host, "\ts.requests++\n\ts.idle.Stop()\n", "\ts.requests++\n\ts.idle.Reset(h.idle)\n", "TestIdle"),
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
    ("stdio-proxied", "internal/server/server.go", 'case srv != nil && srv.Command != "":', "case false:", "TestStdioServer"),
    ("change-not-applied", "internal/server/server.go", "\ts.stdio.Configure(commands(cfg))\n", "", "TestStdioServer"),
    ("shutdown-keeps", "internal/server/server.go", "stopped <- s.stdio.Close(ctx)", "stopped <- nil", "TestStdioServer"),
    ("check-not-awaited", "internal/server/operations.go", "done := s.stdio.Checked(srv.ID)", "done := (<-chan struct{})(nil)", "TestStdioCheckReportsBadCommand"),
    ("two-sources", "internal/config/config.go", "if len(sources) != 1 {", "if len(sources) == 0 {", "TestCommandServers"),
    ("env-without-command", "internal/config/config.go", 'if s.Command == "" && (s.Env != nil || s.Cwd != "") {', "if false {", "TestCommandServers"),
    ("no-eviction", host, "len(p.sessions) > h.most &&", "false &&", "TestSessionCap"),
    ("evicts-newest", host, "\t\toldest := p.quiet[0]\n\t\tp.quiet = p.quiet[1:]\n", "\t\toldest := p.quiet[len(p.quiet)-1]\n\t\tp.quiet = p.quiet[:len(p.quiet)-1]\n", "TestSessionCap"),
    ("evicts-busy", host, "\ts.idle.Stop()\n\tp.unquiet(s)\n", "\ts.idle.Stop()\n", "TestCapSparesBusySessions"),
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
