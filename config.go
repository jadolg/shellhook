package main

import (
	"cmp"
	"fmt"
	"os"

	"github.com/google/uuid"
	"gopkg.in/yaml.v3"
)

type script struct {
	ID          uuid.UUID     `yaml:"id"`
	Path        string        `yaml:"path,omitempty"`
	Inline      string        `yaml:"inline,omitempty"`
	Token       string        `yaml:"token,omitempty"`
	Concurrent  bool          `yaml:"concurrent"`
	Shell       string        `yaml:"shell"`
	User        string        `yaml:"user"`
	Environment []environment `yaml:"environment"`
}

type environment struct {
	Key   string `yaml:"key"`
	Value string `yaml:"value"`
}

func (s script) isValid() bool {
	return (s.Path != "" && s.Inline == "") || (s.Path == "" && s.Inline != "")
}

type configuration struct {
	DefaultToken string        `yaml:"default_token"`
	DefaultShell string        `yaml:"default_shell"`
	DefaultUser  string        `yaml:"default_user"`
	Scripts      []script      `yaml:"scripts"`
	Environment  []environment `yaml:"environment"`
}

func getConfig(configFile string) (configuration, error) {
	yamlFile, err := os.ReadFile(configFile)
	if err != nil {
		return configuration{}, err
	}
	c := configuration{}
	err = yaml.Unmarshal(yamlFile, &c)

	if err != nil {
		return configuration{}, err
	}

	for i, s := range c.Scripts {
		if !s.isValid() {
			return configuration{}, fmt.Errorf("invalid script: %v", s)
		}

		c.Scripts[i].Shell = cmp.Or(s.Shell, c.DefaultShell)
		c.Scripts[i].User = cmp.Or(s.User, c.DefaultUser)
	}

	return c, nil
}

func (c *configuration) getScript(scriptUUID string) (script, error) {
	scriptID, err := uuid.Parse(scriptUUID)

	if err != nil {
		return script{}, fmt.Errorf("invalid script ID: %s", scriptUUID)
	}

	for _, script := range c.Scripts {
		if script.ID == scriptID {
			return script, nil
		}
	}

	return script{}, fmt.Errorf("invalid script ID: %s", scriptUUID)
}
