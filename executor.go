package main

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	log "github.com/sirupsen/logrus"
	"golang.org/x/sys/unix"
)

var loginEnvironmentTimeout = 30 * time.Second

const loginEnvironmentFailed = "reading the login environment failed"

const defaultPath = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"

func executeScript(scriptToRun script, globalEnvironment []environment) ([]byte, error) {
	shell, err := getShell(scriptToRun, "/etc/passwd")
	if err != nil {
		return nil, err
	}
	scriptPath := scriptToRun.Path

	if scriptToRun.Inline != "" {
		tempScript, err := createTemporaryScriptFromInline(scriptToRun)
		if err != nil {
			return nil, err
		}
		defer func(name string) {
			err := os.Remove(name)
			if err != nil {
				errorsTotal.Inc()
				log.Error(err)
			}
		}(tempScript)

		scriptPath = tempScript
	}

	cmd := exec.Command(shell, scriptPath)
	if scriptToRun.User != "" {
		err := injectUserInCmd(scriptToRun.User, cmd)
		if err != nil {
			return nil, fmt.Errorf("%w for %s", err, scriptToRun.User)
		}
	}

	injectEnvironmentVariables(scriptToRun.Environment, globalEnvironment, cmd)

	startTime := time.Now()
	output, err := cmd.Output()
	duration := time.Since(startTime)
	execsTotal.Inc()
	execDuration.WithLabelValues(scriptToRun.ID.String()).Observe(duration.Seconds())
	if err != nil {
		return nil, fmt.Errorf("%s%v", output, err)
	}
	log.WithFields(log.Fields{"output": string(output), "script": scriptPath, "duration": duration.String(), "script_id": scriptToRun.ID.String()}).Debug("Script output")
	log.WithFields(log.Fields{"script": scriptPath, "duration": duration.String(), "script_id": scriptToRun.ID.String()}).Info("Script executed")
	return output, nil
}

func hasPath(env []string) bool {
	return slices.ContainsFunc(env, func(entry string) bool { return strings.HasPrefix(entry, "PATH=") })
}

func injectEnvironmentVariables(scriptEnvironment []environment, globalEnvironment []environment, cmd *exec.Cmd) {
	if cmd.Env == nil {
		cmd.Env = os.Environ()
	}
	if !hasPath(cmd.Env) {
		cmd.Env = append([]string{"PATH=" + cmp.Or(os.Getenv("PATH"), defaultPath)}, cmd.Env...)
	}
	for _, env := range globalEnvironment {
		cmd.Env = append(cmd.Env, fmt.Sprintf("%s=%s", env.Key, env.Value))
	}

	for _, env := range scriptEnvironment {
		cmd.Env = append(cmd.Env, fmt.Sprintf("%s=%s", env.Key, env.Value))
	}
}

func getUser(scriptToRun script) string {
	if scriptToRun.User != "" {
		return scriptToRun.User
	}

	currentUser, err := user.Current()
	if err != nil {
		log.Errorf("Error fetching current user: %v. Using default (root)", err)
		return "root"
	}
	return currentUser.Username
}

func getEnvironmentVariables(username string) ([]string, error) {
	sudo, err := exec.LookPath("sudo")
	if err != nil {
		return nil, &detailedError{message: "sudo is required to run scripts as another user", cause: err, details: log.Fields{"error": err}}
	}
	cat, err := findCat()
	if err != nil {
		return nil, &detailedError{message: loginEnvironmentFailed, cause: err, details: log.Fields{"error": err}}
	}
	args := []string{cat, "/proc/self/cmdline", "/proc/self/environ"}

	ctx, cancel := context.WithTimeout(context.Background(), loginEnvironmentTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, sudo, append([]string{"-n", "-Hiu", username}, args...)...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	cmd.WaitDelay = time.Second
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return nil, &detailedError{message: loginEnvironmentFailed, cause: err, details: log.Fields{"error": err}}
	}
	waitForExitWithoutReaping(cmd.Process.Pid)
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	err = cmd.Wait()
	if err != nil && !errors.Is(err, exec.ErrWaitDelay) {
		details := log.Fields{"error": err, "stderr": strings.TrimSpace(stderr.String())}
		if ctx.Err() != nil {
			details["timeout"] = loginEnvironmentTimeout.String()
		}
		return nil, &detailedError{message: loginEnvironmentFailed, cause: err, details: details}
	}
	output := stdout.Bytes()
	return parseEnv(output, strings.Join(args, "\x00")+"\x00")
}

var standardCatPaths = []string{"/usr/bin/cat", "/bin/cat"}

func findCat() (string, error) {
	for _, path := range standardCatPaths {
		if _, err := os.Stat(path); err == nil {
			return path, nil
		}
	}
	cat, err := exec.LookPath("cat")
	if err != nil {
		return "", err
	}
	return filepath.Abs(cat)
}

func waitForExitWithoutReaping(pid int) {
	var info unix.Siginfo
	for {
		err := unix.Waitid(unix.P_PID, pid, &info, unix.WEXITED|unix.WNOWAIT, nil)
		if !errors.Is(err, unix.EINTR) {
			return
		}
	}
}

func truncate(text string, size int) string {
	if len(text) <= size {
		return text
	}
	return strings.ToValidUTF8(text[:size], "") + "..."
}

type detailedError struct {
	message string
	cause   error
	details log.Fields
}

func (e *detailedError) Unwrap() error {
	return e.cause
}

func (e *detailedError) Error() string {
	return e.message
}

func parseEnv(output []byte, marker string) ([]string, error) {
	_, env, found := strings.Cut(string(output), marker)
	if !found {
		beforeEnvironment, _, _ := strings.Cut(string(output), "\x00")
		return nil, &detailedError{message: loginEnvironmentFailed, details: log.Fields{"output": truncate(beforeEnvironment, 200)}}
	}
	end := strings.LastIndexByte(env, 0)
	if end < 0 {
		return nil, nil
	}
	var envVars []string
	for _, entry := range strings.Split(env[:end], "\x00") {
		if key, _, found := strings.Cut(entry, "="); found && key != "" {
			envVars = append(envVars, entry)
		}
	}
	return envVars, nil
}

func getUserEnvironment(u *user.User, accountsFile string) ([]string, error) {
	shell, found, err := loginShell(u.Username, accountsFile)
	if err != nil {
		return nil, err
	}
	if found && cannotRunCommands(shell) {
		return minimalEnvironment(u), nil
	}
	return getEnvironmentVariables(u.Username)
}

func minimalEnvironment(u *user.User) []string {
	return []string{
		"HOME=" + u.HomeDir,
		"USER=" + u.Username,
		"LOGNAME=" + u.Username,
		"PATH=" + defaultPath,
	}
}

func getShell(scriptToRun script, accountsFile string) (string, error) {
	if scriptToRun.Shell != "" {
		return scriptToRun.Shell, nil
	}
	if scriptToRun.User != "" {
		return detectDefaultShell(scriptToRun.User, accountsFile)
	}
	if shell := os.Getenv("SHELL"); isPOSIXShell(shell) {
		return shell, nil
	}
	shell, err := detectDefaultShell(getUser(scriptToRun), accountsFile)
	if err != nil {
		return fallbackShell(), nil
	}
	return shell, nil
}

func injectUserInCmd(username string, cmd *exec.Cmd) error {
	u, err := user.Lookup(username)
	if err != nil {
		return err
	}
	uid, err := strconv.ParseInt(u.Uid, 10, 32)
	if err != nil {
		return err
	}
	gid, err := strconv.ParseInt(u.Gid, 10, 32)
	if err != nil {
		return err
	}
	groups, err := u.GroupIds()
	if err != nil {
		return err
	}
	groupIDs := make([]uint32, len(groups))
	for i, group := range groups {
		gid, err := strconv.ParseInt(group, 10, 32)
		if err != nil {
			return err
		}
		groupIDs[i] = uint32(gid)
	}
	envVars, err := getUserEnvironment(u, "/etc/passwd")
	if err != nil {
		return err
	}
	if !hasPath(envVars) {
		envVars = append(envVars, "PATH="+defaultPath)
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{}
	cmd.Env = append([]string{}, envVars...)
	cmd.SysProcAttr.Credential = &syscall.Credential{Uid: uint32(uid), Gid: uint32(gid), Groups: groupIDs}
	return nil
}

func detectDefaultShell(user, accountsFile string) (string, error) {
	shell, found, err := loginShell(user, accountsFile)
	if err != nil {
		return "", err
	}
	if found && isPOSIXShell(shell) {
		return shell, nil
	}
	return fallbackShell(), nil
}

var bashPath = "/bin/bash"

func fallbackShell() string {
	if _, err := os.Stat(bashPath); err == nil {
		return bashPath
	}
	return "/bin/sh"
}

func cannotRunCommands(shell string) bool {
	switch filepath.Base(shell) {
	case "nologin", "false", "true", "sync", "git-shell", "shutdown", "halt", "rssh", "scponly", "sftp-server", "rbash", "rksh", "rzsh", "lshell":
		return true
	}
	return false
}

func isPOSIXShell(shell string) bool {
	switch filepath.Base(shell) {
	case "sh", "bash", "dash", "ash", "ksh", "mksh":
		return true
	}
	return false
}

func loginShell(user, accountsFile string) (string, bool, error) {
	file, err := os.Open(accountsFile)
	if err != nil {
		return "", false, err
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		fields := strings.Split(scanner.Text(), ":")
		if len(fields) >= 7 && fields[0] == user {
			if fields[6] == "" {
				return "/bin/sh", true, nil
			}
			return fields[6], true, nil
		}
	}
	if err := scanner.Err(); err != nil {
		return "", false, fmt.Errorf("reading %s: %w", accountsFile, err)
	}
	return "", false, nil
}
