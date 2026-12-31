package main

import (
	"bytes"
	"errors"
	"fmt"
	"github.com/google/uuid"
	"gopkg.in/yaml.v3"
	"io"
	"os"
	"strings"
)

type script struct {
	ID          uuid.UUID     `yaml:"id"`
	Path        string        `yaml:"path,omitempty"`
	Inline      string        `yaml:"inline,omitempty"`
	Token       string        `yaml:"token,omitempty"`
	Concurrent  bool          `yaml:"concurrent"`
	Shell       string        `yaml:"shell"`
	UserNode    yaml.Node     `yaml:"user"`
	User        string        `yaml:"-"`
	Environment []environment `yaml:"environment"`
}

func (s *script) resolveUser() error {
	value := &s.UserNode
	for value.Kind == yaml.AliasNode {
		value = value.Alias
	}
	if value.Kind == 0 {
		return nil
	}
	if value.Kind != yaml.ScalarNode {
		return fmt.Errorf("line %d: user must be a string", s.UserNode.Line)
	}
	if value.ShortTag() == "!!null" || strings.TrimSpace(value.Value) == "" {
		return fmt.Errorf("line %d: user has no value", s.UserNode.Line)
	}
	if strings.TrimSpace(value.Value) != value.Value {
		return fmt.Errorf("line %d: user %q has leading or trailing spaces", s.UserNode.Line, value.Value)
	}
	s.User = value.Value
	return nil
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
	Scripts      []script      `yaml:"scripts"`
	Environment  []environment `yaml:"environment"`
}

func getConfig(configFile string) (configuration, error) {
	yamlFile, err := os.ReadFile(configFile)
	if err != nil {
		return configuration{}, err
	}

	c := configuration{}
	decoder := yaml.NewDecoder(bytes.NewReader(yamlFile))
	decoder.KnownFields(true)
	if err := decoder.Decode(&c); err != nil && !errors.Is(err, io.EOF) {
		return configuration{}, err
	}

	for i := range c.Scripts {
		if err := c.Scripts[i].resolveUser(); err != nil {
			return configuration{}, err
		}
	}

	for i, s := range c.Scripts {
		if !s.isValid() {
			return configuration{}, fmt.Errorf("invalid script #%d (id %s): exactly one of path or inline is required", i+1, s.ID)
		}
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
