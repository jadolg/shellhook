package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConfigurationLoadsCorrectly(t *testing.T) {
	c, err := getConfig("config.yaml")
	require.NoError(t, err)
	scriptUUID, err := uuid.Parse("5e5adb92-0d04-11ee-97cf-4b6c30e50f6a")
	require.NoError(t, err)
	assert.Equal(t, "KXjk9waX9fqRLQ4t8sQf5IK94e2u1CXr8X4MscDc", c.DefaultToken)
	require.Len(t, c.Scripts, 4)
	assert.Empty(t, c.Scripts[1].Shell)
	assert.Empty(t, c.Scripts[1].User)
	assert.Equal(t, scriptUUID, c.Scripts[0].ID)
	assert.Equal(t, "./scripts/success.sh", c.Scripts[0].Path)
	assert.False(t, c.Scripts[0].Concurrent)
	assert.True(t, c.Scripts[1].Concurrent)
	assert.Equal(t, "YT9U08gqQ8yxa0Sk3PnDk6jpWu31bCyqa5SRQVFV8", c.Scripts[1].Token)
	assert.Equal(t, "echo \"Hello, world!\"\n", c.Scripts[2].Inline)
	assert.Equal(t, []environment{{Key: "NAME", Value: "Frodo"}}, c.Scripts[3].Environment)
}

func TestScriptDefaults(t *testing.T) {
	const config = `default_shell: /bin/bash
default_user: deploy
scripts:
  - path: build.sh
    shell: /bin/sh
  - path: publish.sh
    user: release
`
	path := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(path, []byte(config), 0600))

	c, err := getConfig(path)
	require.NoError(t, err)
	require.Len(t, c.Scripts, 2)
	assert.Equal(t, "/bin/sh", c.Scripts[0].Shell)
	assert.Equal(t, "deploy", c.Scripts[0].User)
	assert.Equal(t, "/bin/bash", c.Scripts[1].Shell)
	assert.Equal(t, "release", c.Scripts[1].User)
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
