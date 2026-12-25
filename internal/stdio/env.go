package stdio

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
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
	out, err := exec.Command("/usr/bin/dscl", ".", "-read", "/Users/"+me.Username, "UserShell").Output()
	if err != nil {
		return "", err
	}
	shell := strings.TrimSpace(strings.TrimPrefix(string(out), "UserShell: "))
	if !filepath.IsAbs(shell) {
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
		if env := parseEnv(out); err == nil && lookup(env, "PATH") != "" {
			return env
		}
		slog.Warn("login shell environment not read; commands get the standard PATH", "shell", shell, "error", err)
	}
	return basics
}

// basics is StandardPath and the daemon's HOME, USER, LOGNAME, SHELL, TMPDIR
// and LANG, with the login shell and the temp folder when the daemon has
// none.
func basics(shell string) []string {
	env := []string{"PATH=" + StandardPath}
	fallback := map[string]string{"SHELL": shell, "TMPDIR": os.TempDir()}
	for _, name := range []string{"HOME", "USER", "LOGNAME", "SHELL", "TMPDIR", "LANG"} {
		if value := cmp.Or(os.Getenv(name), fallback[name]); value != "" {
			env = append(env, name+"="+value)
		}
	}
	return env
}

// parseEnv reads env -0 output. Anything a profile printed first lands in
// the first entry's name and is dropped with it.
func parseEnv(out []byte) []string {
	var env []string
	for entry := range strings.SplitSeq(string(out), "\x00") {
		name, _, ok := strings.Cut(entry, "=")
		if ok && ValidEnvName(name) && !slices.Contains(shellOnly, name) {
			env = append(env, entry)
		}
	}
	return env
}

// lookup is name's value in env, where the last of a name counts, as in
// exec.Cmd.
func lookup(env []string, name string) string {
	for _, entry := range slices.Backward(env) {
		if value, ok := strings.CutPrefix(entry, name+"="); ok {
			return value
		}
	}
	return ""
}

// lookPath finds file on the command's own PATH, not the daemon's.
func lookPath(file, path string) (string, error) {
	if strings.Contains(file, "/") {
		return file, nil
	}
	for _, dir := range filepath.SplitList(path) {
		if found, err := exec.LookPath(dir + "/" + file); err == nil {
			return found, nil
		}
	}
	return "", fmt.Errorf("command not found: %s", file)
}
