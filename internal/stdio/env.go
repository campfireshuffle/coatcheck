package stdio

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// StandardPath is the PATH a command gets when the login shell can't be read:
// Homebrew's, then the system's.
const StandardPath = "/opt/homebrew/bin:/opt/homebrew/sbin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin"

var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// ValidEnvName reports whether name can be an environment variable.
func ValidEnvName(name string) bool { return envName.MatchString(name) }

// ShellEnv is the environment a terminal would give a command: the user's
// login shell's, read on first use with a 10 second limit; the daemon reads
// it at start. Without it, commands get StandardPath and the basics.
var ShellEnv = sync.OnceValue(func() []string { return readEnv(loginShell(userShell), 10*time.Second) })

// loginShell is SHELL, or the user database's shell when SHELL is unset,
// as under launchd.
func loginShell(fromUsers func() (string, error)) string {
	if shell := os.Getenv("SHELL"); shell != "" {
		return shell
	}
	shell, err := fromUsers()
	if err != nil {
		slog.Warn("login shell not found", "error", err)
	}
	return shell
}

// userShell reads the current user's shell from Directory Services.
func userShell() (string, error) {
	me, err := user.Current()
	if err != nil {
		return "", err
	}
	out, err := exec.Command("/usr/bin/dscl", ".", "-read", filepath.Join("/Users", me.Username), "UserShell").Output()
	if err != nil {
		return "", err
	}
	shell, ok := strings.CutPrefix(strings.TrimSpace(string(out)), "UserShell: ")
	if !ok || !filepath.IsAbs(shell) {
		return "", fmt.Errorf("no UserShell for %s: %q", me.Username, out)
	}
	return shell, nil
}

// shellOnly are variables that describe the shell that printed the
// environment, not the one a command runs in.
var shellOnly = []string{"_", "OLDPWD", "PWD", "SHLVL"}

// The login shell starts from the basics, as in a new terminal, so the
// daemon's own environment never reaches a command.
func readEnv(shell string, limit time.Duration) []string {
	basics := basics(shell)
	if shell != "" {
		ctx, cancel := context.WithTimeout(context.Background(), limit)
		defer cancel()
		cmd := exec.CommandContext(ctx, shell, "-l", "-c", "/usr/bin/env -0")
		cmd.Env = basics
		cmd.WaitDelay = time.Second
		out, err := cmd.Output()
		if env := parseEnv(out); err == nil && env["PATH"] != "" {
			return list(env)
		}
		slog.Warn("login shell environment not read; commands get the standard PATH", "shell", shell, "error", err)
	}
	return basics
}

// basics is StandardPath and the daemon's HOME, USER, LOGNAME, SHELL, TMPDIR
// and LANG, with the home folder, the login shell and the temp folder when
// the daemon has none.
func basics(shell string) []string {
	env := map[string]string{"PATH": StandardPath}
	for _, name := range []string{"HOME", "USER", "LOGNAME", "SHELL", "TMPDIR", "LANG"} {
		if value, ok := os.LookupEnv(name); ok {
			env[name] = value
		}
	}
	if env["HOME"] == "" {
		env["HOME"], _ = os.UserHomeDir()
	}
	if env["SHELL"] == "" && shell != "" {
		env["SHELL"] = shell
	}
	if env["TMPDIR"] == "" {
		env["TMPDIR"] = os.TempDir()
	}
	return list(env)
}

// parseEnv reads env -0 output. Anything a profile printed first lands in
// the first entry's name and is dropped with it.
func parseEnv(out []byte) map[string]string {
	env := map[string]string{}
	for entry := range bytes.SplitSeq(out, []byte{0}) {
		name, value, ok := strings.Cut(string(entry), "=")
		if ok && ValidEnvName(name) && !slices.Contains(shellOnly, name) {
			env[name] = value
		}
	}
	return env
}

func list(env map[string]string) []string {
	var out []string
	for _, name := range slices.Sorted(maps.Keys(env)) {
		out = append(out, name+"="+env[name])
	}
	return out
}

// merge is base with the server's own variables on top.
func merge(base []string, own map[string]string) []string {
	env := map[string]string{}
	for _, entry := range base {
		if name, value, ok := strings.Cut(entry, "="); ok {
			env[name] = value
		}
	}
	maps.Copy(env, own)
	return list(env)
}

// lookPath finds file on the command's own PATH, not the daemon's.
func lookPath(file, path string) (string, error) {
	if strings.Contains(file, "/") {
		return file, nil
	}
	for _, dir := range filepath.SplitList(path) {
		candidate := filepath.Join(dir, file)
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() && info.Mode()&0o111 != 0 {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("command not found: %s", file)
}
