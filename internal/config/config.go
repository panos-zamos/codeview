// Package config reads the codeview config file.
//
// The file is JSON. It names the root directories and, as an option, the
// listen address. codeview listens on a loopback address only.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
)

// DefaultListen is the listen address when the config file gives none (D009).
const DefaultListen = "127.0.0.1:7810"

// Config is the content of the config file.
type Config struct {
	// Roots are absolute directories. codeview finds the git repositories below them.
	Roots []string `json:"roots"`
	// Listen is a loopback host and a port, for example 127.0.0.1:7810.
	Listen string `json:"listen,omitempty"`
}

// DefaultPath returns the config path below the user config directory,
// for example ~/.config/codeview/config.json.
func DefaultPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "codeview", "config.json"), nil
}

// Load reads and checks the config file at path.
func Load(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("cannot read the config file: %w", err)
	}
	home, _ := os.UserHomeDir()
	return Parse(data, home)
}

// Parse decodes and checks config data. A root that starts with ~/ is
// expanded with home.
func Parse(data []byte, home string) (Config, error) {
	var c Config
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return Config{}, fmt.Errorf("the config file is not valid: %w", err)
	}
	if c.Listen == "" {
		c.Listen = DefaultListen
	}
	if err := checkLoopback(c.Listen); err != nil {
		return Config{}, err
	}
	if len(c.Roots) == 0 {
		return Config{}, errors.New("the config file names no roots: add one or more directories to \"roots\"")
	}
	for i, r := range c.Roots {
		if r == "~" || strings.HasPrefix(r, "~/") {
			if home == "" {
				return Config{}, fmt.Errorf("root %q starts with ~, but the home directory is not known", r)
			}
			r = filepath.Join(home, strings.TrimPrefix(r, "~"))
		}
		if !filepath.IsAbs(r) {
			return Config{}, fmt.Errorf("root %q is not an absolute path", r)
		}
		c.Roots[i] = filepath.Clean(r)
	}
	return c, nil
}

// checkLoopback returns an error if addr is not a loopback IP and a port.
func checkLoopback(addr string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil || port == "" {
		return fmt.Errorf("listen address %q is not host:port", addr)
	}
	ip := net.ParseIP(host)
	if host == "localhost" {
		return fmt.Errorf("listen address %q uses a name: use 127.0.0.1 or ::1", addr)
	}
	if ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("listen address %q is not a loopback address: codeview listens on a loopback address only", addr)
	}
	return nil
}
