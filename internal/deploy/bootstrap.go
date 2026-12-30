package deploy

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"go.yaml.in/yaml/v3"
)

func LoadHost(p string) (HostConfig, error) {
	var c HostConfig
	err := ReadJSON(p, &c)
	if err == nil {
		err = c.Validate()
	}
	return c, err
}
func LoadClient(p string) (ClientConfig, error) {
	var c ClientConfig
	raw, err := os.ReadFile(p)
	if err != nil {
		return c, err
	}
	if len(raw) > MaxFileBytes {
		return c, errors.New("configuration file too large")
	}
	decoder := yaml.NewDecoder(bytes.NewReader(raw))
	decoder.KnownFields(true)
	if err = decoder.Decode(&c); err != nil {
		return c, fmt.Errorf("invalid deploy.yaml: %w", err)
	}
	var extra any
	if err = decoder.Decode(&extra); err != io.EOF {
		return c, errors.New("deploy.yaml must contain exactly one YAML document")
	}
	if c.Version != Protocol {
		return c, VersionError(c.Version)
	}
	if len(c.Targets) == 0 {
		return c, errors.New("deploy.yaml contains no targets")
	}
	base, err := filepath.Abs(filepath.Dir(p))
	if err != nil {
		return c, err
	}
	for alias, e := range c.Targets {
		if e.User == "" {
			e.User = "Administrator"
		}
		if _, err := TargetFor(alias); err != nil {
			return c, err
		}
		for _, ref := range []*string{&e.KnownHosts, &e.KeyFile, &e.PublicKeyFile, &e.AgentBinary} {
			if *ref != "" && !filepath.IsAbs(*ref) {
				*ref = filepath.Join(base, *ref)
			}
		}
		if e.Host != nil {
			if e.Host.Target != "" && e.Host.Target != alias {
				return c, errors.New("host target must match its YAML target key")
			}
			e.Host.Target = alias
			e.Host.Version = c.Version
		}
		c.Targets[alias] = e
	}
	return c, nil
}
