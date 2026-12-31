package main

import (
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"os"
	"path/filepath"
	"testing"
)

func TestConfigurationLoadsCorrectly(t *testing.T) {
	c, err := getConfig("config.yaml")
	require.NoError(t, err)
	scriptUUID, err := uuid.Parse("5e5adb92-0d04-11ee-97cf-4b6c30e50f6a")
	require.NoError(t, err)
	assert.Equal(t, "KXjk9waX9fqRLQ4t8sQf5IK94e2u1CXr8X4MscDc", c.DefaultToken)
	assert.Len(t, c.Scripts, 4)
	assert.Equal(t, scriptUUID, c.Scripts[0].ID)
	assert.Equal(t, "./scripts/success.sh", c.Scripts[0].Path)
	assert.False(t, c.Scripts[0].Concurrent)
	assert.True(t, c.Scripts[1].Concurrent)
	assert.Equal(t, "YT9U08gqQ8yxa0Sk3PnDk6jpWu31bCyqa5SRQVFV8", c.Scripts[1].Token)
	assert.Equal(t, "echo \"Hello, world!\"\n", c.Scripts[2].Inline)
	assert.Equal(t, []environment{{Key: "NAME", Value: "Frodo"}}, c.Scripts[3].Environment)
}

func TestConfigurationFailsOnInvalidScript(t *testing.T) {
	_, err := getConfig("bad_config.yaml")
	require.Error(t, err)
}

func TestConfigurationFailsOnMissingFile(t *testing.T) {
	_, err := getConfig("missing.yaml")
	require.Error(t, err)
}

func TestGetScript(t *testing.T) {
	c, err := getConfig("config.yaml")
	require.NoError(t, err)
	script, err := c.getScript("5e5adb92-0d04-11ee-97cf-4b6c30e50f6a")
	assert.NoError(t, err)
	assert.Equal(t, "5e5adb92-0d04-11ee-97cf-4b6c30e50f6a", script.ID.String())

	_, err = c.getScript("5e5adb92-0d04-11ee-97cf-4b6c30e50f6b;/bin/bash")
	assert.Error(t, err)
	assert.Equal(t, "invalid script ID: 5e5adb92-0d04-11ee-97cf-4b6c30e50f6b;/bin/bash", err.Error())

	_, err = c.getScript("")
	assert.Error(t, err)
	assert.Equal(t, "invalid script ID: ", err.Error())
}

func loadConfig(t *testing.T, content string) (configuration, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(path, []byte(content), 0600))
	return getConfig(path)
}

func TestInvalidScriptErrorDoesNotLeakSecrets(t *testing.T) {
	_, err := loadConfig(t, `scripts:
  - id: 5e5adb92-0d04-11ee-97cf-4b6c30e50f6a
    path: ./script.sh
    inline: echo inline-secret
    token: token-secret
    environment:
      - key: PASSWORD
        value: environment-secret
`)
	require.ErrorContains(t, err, "5e5adb92-0d04-11ee-97cf-4b6c30e50f6a")
	assert.NotContains(t, err.Error(), "secret")
}

func TestConfigurationRejectsMistakes(t *testing.T) {
	tests := []struct {
		name     string
		content  string
		expected string
	}{
		{"Unknown top level key", "default_usr: nobody\n", "default_usr"},
		{"Unknown script key", "scripts:\n  - inline: id\n    usr: nobody\n", "usr"},
		{"Default user", "default_user:\n", "field default_user not found"},
		{"Blank script user", "scripts:\n  - inline: id\n    user:\n", "line 3: user has no value"},
		{"Script user that is a list", "scripts:\n  - inline: id\n    user: [deploy]\n", "line 3: user must be a string"},
		{"Script user that is a mapping", "scripts:\n  - inline: id\n    user:\n      name: deploy\n", "line 4: user must be a string"},
		{"Second script is invalid", "scripts:\n  - inline: id\n  - inline: id\n    path: x.sh\n", "invalid script #2"},
		{"Null script user", "scripts:\n  - inline: id\n    user: ~\n", "line 3: user has no value"},
		{"Script user with trailing spaces", "scripts:\n  - inline: id\n    user: \"nobody \"\n", "line 3: user \"nobody \" has leading or trailing spaces"},
		{"Empty script user", "scripts:\n  - inline: id\n    user: \"\"\n", "line 3: user has no value"},
		{"Whitespace script user", "scripts:\n  - inline: id\n    user: '  '\n", "line 3: user has no value"},
		{"Top level user", "user:\n", "field user not found"},
		{"First unknown key is reported", "default_token: t\nfirst: 1\nsecond: 2\n", "line 2: field first not found"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := loadConfig(t, tt.content)
			require.ErrorContains(t, err, tt.expected)
		})
	}
}

func TestEmptyConfigurationIsValid(t *testing.T) {
	c, err := loadConfig(t, "")
	require.NoError(t, err)
	assert.Empty(t, c.Scripts)
}
