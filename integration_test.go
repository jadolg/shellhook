//go:build integration

package main

import (
	"context"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const integrationConfig = `default_token: integration

environment:
  - key: TITLE
    value: Mr.

scripts:
  - id: 0b6f1d2e-0000-4000-8000-000000000001
    user: nobody
    inline: |
      echo "user=$(id -un) env_user=$USER path=$PATH"
  - id: 0b6f1d2e-0000-4000-8000-000000000002
    inline: |
      echo "Hello, $TITLE $NAME! inherited=$INHERITED user=$(id -un)"
    environment:
      - key: NAME
        value: Frodo
  - id: 0b6f1d2e-0000-4000-8000-000000000005
    user: root
    inline: id
`

func integrationImage(t *testing.T) string {
	t.Helper()
	image := os.Getenv("SHELLHOOK_IMAGE")
	if image == "" {
		t.Fatal("SHELLHOOK_IMAGE must name the shellhook image to test")
	}
	return image
}

func docker(t *testing.T, ctx context.Context, args ...string) (string, error) {
	t.Helper()
	output, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput()
	return strings.TrimSpace(string(output)), err
}

func startShellhook(t *testing.T, config string, dockerArgs ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(path, []byte(config), 0644))

	args := append([]string{"run", "-d", "-p", "127.0.0.1::9081", "-v", path + ":/config.yaml:ro"}, dockerArgs...)
	args = append(args, integrationImage(t), "shellhook", "-config", "/config.yaml")
	id, err := docker(t, context.Background(), args...)
	require.NoError(t, err, id)

	t.Cleanup(func() {
		if t.Failed() {
			logs, _ := docker(t, context.Background(), "logs", id)
			t.Log(logs)
		}
		_, _ = docker(t, context.Background(), "rm", "-f", id)
	})
	return id
}

func callHook(t *testing.T, address, scriptID string) string {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, "http://"+address+"/hook?script="+scriptID, nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "integration")
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return string(body)
}

func waitForShellhook(t *testing.T, id string) string {
	t.Helper()
	address, err := docker(t, context.Background(), "port", id, "9081/tcp")
	require.NoError(t, err, address)
	require.Eventually(t, func() bool {
		resp, err := http.Get("http://" + address + "/health")
		if err != nil {
			return false
		}
		resp.Body.Close()
		return resp.StatusCode == http.StatusOK
	}, 30*time.Second, 200*time.Millisecond)
	return address
}

func TestIntegrationScripts(t *testing.T) {
	id := startShellhook(t, integrationConfig, "-e", "INHERITED=yes")
	address := waitForShellhook(t, id)

	tests := []struct {
		name     string
		scriptID string
		expected string
	}{
		{"Inline script runs as a user with a nologin shell and no sudo", "0b6f1d2e-0000-4000-8000-000000000001", "user=nobody env_user=nobody path=" + defaultPath},
		{"Scripts without a user inherit the environment and get the configured variables", "0b6f1d2e-0000-4000-8000-000000000002", "Hello, Mr. Frodo! inherited=yes user=root"},
		{"A user with a login shell needs sudo", "0b6f1d2e-0000-4000-8000-000000000005", "sudo is required to run scripts as another user"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Contains(t, callHook(t, address, tt.scriptID), tt.expected)
		})
	}
}

const loginEnvironmentConfig = `default_token: integration
scripts:
  - id: 0b6f1d2e-0000-4000-8000-000000000006
    user: deploy
    inline: |
      echo "user=$(id -un) home=$HOME profile=$FROM_PROFILE"
  - id: 0b6f1d2e-0000-4000-8000-000000000007
    user: fishuser
    inline: |
      x=posix; if [ "$x" = posix ]; then echo "user=$(id -un) runs=$x fish_profile=$FROM_FISH"; fi
`

const createDeployUser = `set -e
if command -v apk >/dev/null; then
  apk add --no-cache sudo fish >/dev/null
  adduser -D -s /bin/sh deploy
  adduser -D -s /usr/bin/fish fishuser
else
  apt-get update -qq >/dev/null
  apt-get install -y -qq sudo fish >/dev/null
  useradd -m -s /bin/sh deploy
  useradd -m -s /usr/bin/fish fishuser
fi
printf 'echo TERM=xterm\nprintf Welcome\nexport FROM_PROFILE=yes\n' > /home/deploy/.profile
mkdir -p /home/fishuser/.config/fish
echo 'set -gx FROM_FISH yes' > /home/fishuser/.config/fish/config.fish
chown -R fishuser /home/fishuser/.config
`

func TestIntegrationLoginEnvironment(t *testing.T) {
	id := startShellhook(t, loginEnvironmentConfig)
	output, err := docker(t, context.Background(), "exec", id, "sh", "-c", createDeployUser)
	require.NoError(t, err, output)
	address := waitForShellhook(t, id)

	output = callHook(t, address, "0b6f1d2e-0000-4000-8000-000000000006")
	assert.Contains(t, output, "user=deploy home=/home/deploy profile=yes")
	assert.NotContains(t, output, "Welcome")

	output = callHook(t, address, "0b6f1d2e-0000-4000-8000-000000000007")
	assert.Contains(t, output, "user=fishuser runs=posix fish_profile=yes")
}

func TestIntegrationRejectsConfigurationMistakes(t *testing.T) {
	tests := []struct {
		name     string
		config   string
		expected string
	}{
		{"Misspelled key", "scripts:\n  - id: 0b6f1d2e-0000-4000-8000-000000000003\n    inline: id\n    usr: nobody\n", "field usr not found"},
		{"Blank user", "scripts:\n  - id: 0b6f1d2e-0000-4000-8000-000000000004\n    inline: id\n    user:\n", "user has no value"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			id := startShellhook(t, tt.config)

			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			exitCode, err := docker(t, ctx, "wait", id)
			require.NoError(t, ctx.Err(), "shellhook started with an invalid configuration")
			require.NoError(t, err)
			assert.NotEqual(t, "0", exitCode)

			logs, err := docker(t, context.Background(), "logs", id)
			require.NoError(t, err)
			assert.Contains(t, logs, tt.expected)
		})
	}
}
