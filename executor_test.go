package main

import (
	"fmt"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func useBash(t *testing.T, exists bool) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "bash")
	if exists {
		require.NoError(t, os.WriteFile(path, nil, 0755))
	}
	original := bashPath
	bashPath = path
	t.Cleanup(func() { bashPath = original })
	return path
}

func TestDetectDefaultShell(t *testing.T) {
	passwd := filepath.Join(t.TempDir(), "passwd")
	require.NoError(t, os.WriteFile(passwd, []byte(`testuser:x:1000:1000:Test User:/home/testuser:/bin/sh
zsh:x:1005:1005::/home/zsh:/usr/bin/zsh
nologin:x:1001:1001::/nonexistent:/usr/sbin/nologin
disabled:x:1002:1002::/nonexistent:/bin/false
noshell:x:1003:1003::/home/noshell:
git:x:1004:1004::/home/git:/usr/bin/git-shell
fish:x:1006:1006::/home/fish:/usr/bin/fish
csh:x:1007:1007::/home/csh:/bin/tcsh
`), 0600))

	for _, bashExists := range []bool{true, false} {
		bash := useBash(t, bashExists)
		fallback := "/bin/sh"
		if bashExists {
			fallback = bash
		}
		tests := []struct {
			name     string
			user     string
			expected string
		}{
			{"POSIX login shell", "testuser", "/bin/sh"},
			{"zsh login shell", "zsh", fallback},
			{"Empty shell field", "noshell", "/bin/sh"},
			{"Non-existent user", "nonexistent", fallback},
			{"nologin shell", "nologin", fallback},
			{"false shell", "disabled", fallback},
			{"git-shell", "git", fallback},
			{"fish shell", "fish", fallback},
			{"tcsh shell", "csh", fallback},
		}
		for _, tt := range tests {
			t.Run(fmt.Sprintf("%s (bash installed: %v)", tt.name, bashExists), func(t *testing.T) {
				result, err := detectDefaultShell(tt.user, passwd)
				require.NoError(t, err)
				assert.Equal(t, tt.expected, result)
			})
		}
	}
}

func TestFindCatPrefersStandardPaths(t *testing.T) {
	standard := filepath.Join(t.TempDir(), "cat")
	require.NoError(t, os.WriteFile(standard, nil, 0755))
	original := standardCatPaths
	standardCatPaths = []string{filepath.Join(t.TempDir(), "missing"), standard}
	t.Cleanup(func() { standardCatPaths = original })
	t.Setenv("PATH", "/private/bin")

	cat, err := findCat()
	require.NoError(t, err)
	assert.Equal(t, standard, cat)
}

func TestGetShellFallsBackWhenTheAccountsFileIsMissing(t *testing.T) {
	bash := useBash(t, true)
	t.Setenv("SHELL", "/bin/zsh")
	shell, err := getShell(script{}, filepath.Join(t.TempDir(), "passwd"))
	require.NoError(t, err)
	assert.Equal(t, bash, shell)
}

func TestMissingAccountsFileIsAnErrorNotACrash(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "passwd")

	_, err := detectDefaultShell("service", missing)
	require.Error(t, err)

	_, err = getUserEnvironment(&user.User{Username: "service", HomeDir: "/srv/service"}, missing)
	require.Error(t, err)
}

func writePasswd(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "passwd")
	content := "rksh:x:1006:1006::/srv/rksh:/bin/rksh\nservice:x:1000:1000::/srv/service:/bin/sh\nlocked:x:1001:1001::/srv/locked:/usr/sbin/nologin\nposix:x:1002:1002::/srv/posix:/bin/ksh\nfishy:x:1003:1003::/srv/fishy:/usr/bin/fish\nbackup:x:1004:1004::/srv/backup:/usr/bin/rssh\nkiosk:x:1005:1005::/srv/kiosk:/bin/rbash\n"
	require.NoError(t, os.WriteFile(path, []byte(content), 0600))
	return path
}

func minimalEnvironmentFor(name, home string) []string {
	return []string{"HOME=" + home, "USER=" + name, "LOGNAME=" + name, "PATH=" + defaultPath}
}

func TestGetUserEnvironmentFailsWithoutSudo(t *testing.T) {
	useFakeSudo(t, "")
	_, err := getUserEnvironment(&user.User{Username: "service", HomeDir: "/srv/service"}, writePasswd(t))
	require.EqualError(t, err, "sudo is required to run scripts as another user")
	assert.ErrorIs(t, err, exec.ErrNotFound)
}

func TestGetUserEnvironmentForAccountsThatCannotRunCommands(t *testing.T) {
	useFakeSudo(t, "#!/bin/sh\necho 'This account is currently not available.'\nexit 1\n")
	passwd := writePasswd(t)
	for _, name := range []string{"locked", "backup", "kiosk", "rksh"} {
		t.Run(name, func(t *testing.T) {
			envVars, err := getUserEnvironment(&user.User{Username: name, HomeDir: "/srv/" + name}, passwd)
			require.NoError(t, err)
			assert.Equal(t, minimalEnvironmentFor(name, "/srv/"+name), envVars)
		})
	}
}

func TestGetUserEnvironmentUsesSudoForNonPOSIXLoginShells(t *testing.T) {
	useFakeSudo(t, "#!/bin/sh\n[ \"$3\" = fishy ] || exit 1\nshift 3\nexec /usr/bin/env -i FROM_FISH=yes \"$@\"\n")
	envVars, err := getUserEnvironment(&user.User{Username: "fishy", HomeDir: "/srv/fishy"}, writePasswd(t))
	require.NoError(t, err)
	assert.Equal(t, []string{"FROM_FISH=yes"}, envVars)
}

func TestReadingTheLoginEnvironmentUsesAnAbsoluteCat(t *testing.T) {
	useFakeSudo(t, "#!/bin/sh\ncase \"$4\" in /*) ;; *) exit 1 ;; esac\nshift 3\nexec /usr/bin/env -i A=1 \"$@\"\n")
	envVars, err := getUserEnvironment(&user.User{Username: "service", HomeDir: "/srv/service"}, writePasswd(t))
	require.NoError(t, err)
	assert.Equal(t, []string{"A=1"}, envVars)
}

func TestGetUserEnvironmentFailsWhenTheMarkerIsMissing(t *testing.T) {
	useFakeSudo(t, "#!/bin/sh\nprintf 'bat output\\0SECRET=x\\0'\n")
	_, err := getUserEnvironment(&user.User{Username: "service", HomeDir: "/srv/service"}, writePasswd(t))
	require.EqualError(t, err, "reading the login environment failed")
	var detailed *detailedError
	require.ErrorAs(t, err, &detailed)
	assert.Equal(t, "bat output", detailed.details["output"])
}

func TestBackgroundProcessesFromTheProfileAreKilled(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "pid")
	useFakeSudo(t, "#!/bin/sh\nshift 3\n/bin/sleep 30 &\necho $! > "+pidFile+"\nexec /usr/bin/env -i A=1 \"$@\"\n")
	envVars, err := getUserEnvironment(&user.User{Username: "service", HomeDir: "/srv/service"}, writePasswd(t))
	require.NoError(t, err)
	assert.Equal(t, []string{"A=1"}, envVars)

	pidText, err := os.ReadFile(pidFile)
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		stat, err := os.ReadFile("/proc/" + strings.TrimSpace(string(pidText)) + "/stat")
		return err != nil || strings.Contains(string(stat), ") Z ")
	}, 2*time.Second, 50*time.Millisecond)
}

func TestGetUserEnvironmentToleratesBackgroundProcessesHoldingOutput(t *testing.T) {
	useFakeSudo(t, "#!/bin/sh\nshift 3\n/bin/sleep 5 &\nexec /usr/bin/env -i A=1 \"$@\"\n")
	start := time.Now()
	envVars, err := getUserEnvironment(&user.User{Username: "service", HomeDir: "/srv/service"}, writePasswd(t))
	require.NoError(t, err)
	assert.Equal(t, []string{"A=1"}, envVars)
	assert.Less(t, time.Since(start), 4*time.Second)
}

func TestGetUserEnvironmentTimesOut(t *testing.T) {
	useFakeSudo(t, "#!/bin/sh\n/bin/sleep 10\necho done\n")
	original := loginEnvironmentTimeout
	loginEnvironmentTimeout = 100 * time.Millisecond
	t.Cleanup(func() { loginEnvironmentTimeout = original })

	start := time.Now()
	_, err := getUserEnvironment(&user.User{Username: "service", HomeDir: "/srv/service"}, writePasswd(t))
	require.EqualError(t, err, "reading the login environment failed")
	assert.Less(t, time.Since(start), 5*time.Second)
	var detailed *detailedError
	require.ErrorAs(t, err, &detailed)
	assert.Equal(t, "100ms", detailed.details["timeout"])
}

func TestTruncate(t *testing.T) {
	assert.Equal(t, "abc", truncate("abc", 3))
	assert.Equal(t, "ab...", truncate("abc", 2))
	assert.Equal(t, "a...", truncate("añ", 2))
}

func TestGetUserEnvironmentFailsWhenSudoFails(t *testing.T) {
	useFakeSudo(t, "#!/bin/sh\necho 'sudo: a password is required' >&2\nexit 1\n")

	_, err := getUserEnvironment(&user.User{Username: "service", HomeDir: "/srv/service"}, writePasswd(t))
	require.EqualError(t, err, "reading the login environment failed")

	var detailed *detailedError
	require.ErrorAs(t, err, &detailed)
	assert.Equal(t, "sudo: a password is required", detailed.details["stderr"])
}

func TestGetUserEnvironmentIgnoresProfileOutput(t *testing.T) {
	useFakeSudo(t, `#!/bin/sh
[ "$1 $2 $3" = "-n -Hiu service" ] || exit 1
shift 3
echo TERM=xterm
printf 'Welcome'
exec /usr/bin/env -i PATH=/usr/bin:/bin HOME=/home/login TERM=from-env 'BASH_FUNC_f%%=() {  echo hi
}' "$@"
`)
	envVars, err := getUserEnvironment(&user.User{Username: "service", HomeDir: "/srv/service"}, writePasswd(t))
	require.NoError(t, err)
	assert.Contains(t, envVars, "HOME=/home/login")
	assert.Contains(t, envVars, "TERM=from-env")
	assert.Contains(t, envVars, "BASH_FUNC_f%%=() {  echo hi\n}")
	for _, entry := range envVars {
		assert.NotContains(t, entry, "Welcome")
		assert.NotContains(t, entry, "TERM=xterm")
	}
}

const envMarker = "/usr/bin/cat\x00/proc/self/cmdline\x00/proc/self/environ\x00"

func TestParseEnv(t *testing.T) {
	tests := []struct {
		name     string
		output   string
		expected []string
	}{
		{"Only the marker", envMarker, nil},
		{"Multi-line value", envMarker + "A=1\x00B=x\ny=z\x00", []string{"A=1", "B=x\ny=z"}},
		{"Profile output before the marker", "Welcome\nTERM=xterm\nLast login" + envMarker + "A=1\x00", []string{"A=1"}},
		{"Exported function first", envMarker + "BASH_FUNC_f%%=() {  echo hi\n}\x00A=1\x00", []string{"BASH_FUNC_f%%=() {  echo hi\n}", "A=1"}},
		{"Entries without a key", envMarker + "noequals\x00=value\x00A=1\x00", []string{"A=1"}},
		{"Output after the environment", envMarker + "A=1\x00LANG=C\x00bye\n", []string{"A=1", "LANG=C"}},
		{"Output after the marker without an environment", envMarker + "bye", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			envVars, err := parseEnv([]byte(tt.output), envMarker)
			require.NoError(t, err)
			assert.Equal(t, tt.expected, envVars)
		})
	}
}

func TestParseEnvFailsWithoutMarker(t *testing.T) {
	_, err := parseEnv([]byte("A=1\x00"), envMarker)
	require.Error(t, err)
}

func TestGetShell(t *testing.T) {
	passwd := writePasswd(t)
	bash := useBash(t, true)
	tests := []struct {
		name     string
		script   script
		shellEnv string
		expected string
	}{
		{"Configured shell", script{Shell: "/bin/dash", User: "service"}, "/bin/zsh", "/bin/dash"},
		{"The user's POSIX login shell wins over SHELL", script{User: "posix"}, "/bin/zsh", "/bin/ksh"},
		{"A user with a non-POSIX login shell gets the fallback", script{User: "fishy"}, "/bin/zsh", bash},
		{"A user with a restricted bash gets the fallback", script{User: "kiosk"}, "/bin/zsh", bash},
		{"A user that can't log in gets the fallback", script{User: "locked"}, "/bin/zsh", bash},
		{"A user missing from the accounts file gets the fallback", script{User: "ldap-user"}, "/bin/zsh", bash},
		{"Without a user, a POSIX SHELL is used", script{}, "/bin/dash", "/bin/dash"},
		{"Without a user, a zsh SHELL is ignored", script{}, "/bin/zsh", bash},
		{"Without a user, a nologin SHELL is ignored", script{}, "/usr/sbin/nologin", bash},
		{"Without a user, a fish SHELL is ignored", script{}, "/usr/bin/fish", bash},
		{"Without a user, an empty SHELL is ignored", script{}, "", bash},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("SHELL", tt.shellEnv)
			shell, err := getShell(tt.script, passwd)
			require.NoError(t, err)
			assert.Equal(t, tt.expected, shell)
		})
	}
}

func TestScriptsWithoutAUserInheritTheEnvironment(t *testing.T) {
	t.Setenv("PATH", "/inherited/bin")
	t.Setenv("SHELLHOOK_INHERITED", "yes")
	cmd := exec.Command("true")
	injectEnvironmentVariables([]environment{{Key: "SCRIPT", Value: "1"}}, []environment{{Key: "GLOBAL", Value: "2"}}, cmd)
	assert.Contains(t, cmd.Env, "PATH=/inherited/bin")
	assert.Contains(t, cmd.Env, "SHELLHOOK_INHERITED=yes")
	assert.Equal(t, []string{"GLOBAL=2", "SCRIPT=1"}, cmd.Env[len(cmd.Env)-2:])
}

func TestScriptsWithoutAUserGetADefaultPathWhenUnset(t *testing.T) {
	t.Setenv("PATH", "")
	os.Unsetenv("PATH")
	cmd := exec.Command("true")
	injectEnvironmentVariables(nil, nil, cmd)
	assert.Contains(t, cmd.Env, "PATH="+defaultPath)
}

func TestEmptyLoginEnvironmentStillGetsPath(t *testing.T) {
	t.Setenv("PATH", "/inherited/bin")
	cmd := exec.Command("true")
	cmd.Env = []string{}
	injectEnvironmentVariables(nil, []environment{{Key: "TITLE", Value: "Mr."}}, cmd)
	assert.Equal(t, []string{"PATH=/inherited/bin", "TITLE=Mr."}, cmd.Env)
}

func TestLoginEnvironmentPathIsKept(t *testing.T) {
	cmd := exec.Command("true")
	cmd.Env = []string{"PATH=/home/deploy/bin"}
	injectEnvironmentVariables(nil, []environment{{Key: "TITLE", Value: "Mr."}}, cmd)
	assert.Equal(t, []string{"PATH=/home/deploy/bin", "TITLE=Mr."}, cmd.Env)
}

func TestScriptWithEnvironmentStillFindsCommandsInPath(t *testing.T) {
	output, err := executeScript(script{Inline: "env", Shell: "/bin/sh", Environment: []environment{{Key: "NAME", Value: "Frodo"}}}, nil)
	require.NoError(t, err)
	assert.Contains(t, string(output), "NAME=Frodo")
	assert.Contains(t, string(output), "PATH="+os.Getenv("PATH"))
}

func TestEmptyLoginEnvironmentDoesNotInheritShellhookEnvironment(t *testing.T) {
	current, err := user.Current()
	if err != nil {
		t.Skip("The current user can't be looked up")
	}
	if _, err := user.Lookup(current.Username); err != nil {
		t.Skip("The current user can't be looked up")
	}
	if shell, found, _ := loginShell(current.Username, "/etc/passwd"); found && cannotRunCommands(shell) {
		t.Skip("The current user's login shell can't run commands")
	}
	t.Setenv("SHELLHOOK_SECRET", "leaked")
	useFakeSudo(t, "#!/bin/sh\nshift 3\nexec /usr/bin/env -i \"$@\"\n")

	cmd := exec.Command("true")
	require.NoError(t, injectUserInCmd(current.Username, cmd))
	injectEnvironmentVariables(nil, nil, cmd)
	assert.NotContains(t, cmd.Env, "SHELLHOOK_SECRET=leaked")
	assert.Equal(t, []string{"PATH=" + defaultPath}, cmd.Env)
}

func useFakeSudo(t *testing.T, content string) {
	t.Helper()
	dir := t.TempDir()
	cat, err := exec.LookPath("cat")
	require.NoError(t, err)
	require.NoError(t, os.Symlink(cat, filepath.Join(dir, "cat")))
	if content != "" {
		require.NoError(t, os.WriteFile(filepath.Join(dir, "sudo"), []byte(content), 0700))
	}
	t.Setenv("PATH", dir)
}

func TestScriptsRunAsAnotherUser(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("Switching users requires root")
	}
	if _, err := user.Lookup("nobody"); err != nil {
		t.Skip("The nobody user doesn't exist")
	}

	output, err := executeScript(script{Inline: "id -un; echo $HOME", User: "nobody", Shell: "/bin/sh"}, nil)
	require.NoError(t, err)
	assert.Contains(t, string(output), "nobody\n")
}

func TestTemporaryScriptIsRemovedWhenUserDoesNotExist(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)

	_, err := createTemporaryScriptFromInline(script{Inline: "id", User: "this-user-does-not-exist"})
	require.ErrorContains(t, err, "error changing owner")

	files, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Empty(t, files)
}
