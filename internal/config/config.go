// Package config loads the kubectl-topo config file over built-in defaults.
package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	slashpath "path" // gap paths use /; filepath.Match splits on \ on Windows
	"path/filepath"
	"regexp"

	"sigs.k8s.io/yaml"

	"github.com/bmscomp/topo/internal/model"
)

type Config struct {
	GroupBy           []string                `json:"groupBy"` // ordered label/annotation keys
	ExcludeNamespaces []string                `json:"excludeNamespaces"`
	RolePatterns      map[model.Role][]string `json:"rolePatterns"` // role → image regexes
	InferCalls        bool                    `json:"inferCalls"`
	Output            string                  `json:"output"`
	Compare           CompareOptions          `json:"compare"`
}

type CompareOptions struct {
	IgnoreTags     bool     `json:"ignoreTags"`
	IgnoreReplicas bool     `json:"ignoreReplicas"`
	MatchByName    bool     `json:"matchByName"`
	IgnoreKinds    []string `json:"ignoreKinds"`
	Ports          bool     `json:"ports"` // compare component ports; off by default, so iso results stay as before
	Accept         []Accept `json:"accept"`
}

// Accept is a gap that does not break iso: Path is a path.Match glob over the gap path, Scope
// (empty: any) its scope, and Reason why the difference is intended.
type Accept struct {
	Scope  string `json:"scope"`
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

// Default returns a fresh copy of the built-in configuration.
func Default() Config {
	return Config{
		GroupBy: []string{
			"app.kubernetes.io/part-of",
			"meta.helm.sh/release-name",
			"app.kubernetes.io/instance",
			"app.kubernetes.io/name",
			"app",
		},
		ExcludeNamespaces: []string{"kube-system", "kube-public", "kube-node-lease"},
		RolePatterns: map[model.Role][]string{
			model.RoleDatabase: {"postgres|mysql|mariadb|mongo|cassandra|cockroach"},
			model.RoleCache:    {"redis|memcached|valkey"},
			model.RoleQueue:    {"kafka|rabbitmq|nats|pulsar|activemq"},
			model.RoleFrontend: {"nginx|httpd|envoy|traefik|haproxy"}, // only applied to exposed workloads
		},
		InferCalls: true,
		Output:     "table",
	}
}

// Load reads path (or the default location when path is "") over Default().
// A missing file at the default location is not an error; a missing explicit path is.
func Load(path string) (Config, error) {
	cfg := Default()
	explicit := path != ""
	if !explicit {
		path = defaultPath()
		if path == "" {
			return cfg, nil
		}
	}
	data, err := os.ReadFile(path)
	if !explicit && errors.Is(err, fs.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return Config{}, fmt.Errorf("read config %s: %w", path, err)
	}
	// Unmarshalling over the defaults keeps every field the file does not set; strict rejects unknown keys.
	// shortcut: keys match case-insensitively (encoding/json), so groupby still sets groupBy; decode with
	// sigs.k8s.io/json (already in go.mod, indirect) if case-exact keys are wanted.
	if err := yaml.UnmarshalStrict(data, &cfg); err != nil {
		return Config{}, fmt.Errorf("parse config %s: %w", path, err)
	}
	for role, ps := range cfg.RolePatterns {
		for _, p := range ps {
			if _, err := regexp.Compile(p); err != nil {
				return Config{}, fmt.Errorf("config %s: rolePatterns.%s: %w", path, role, err)
			}
		}
	}
	for i, a := range cfg.Compare.Accept {
		if _, err := slashpath.Match(a.Path, ""); err != nil || a.Path == "" {
			return Config{}, fmt.Errorf("config %s: compare.accept[%d]: path %q is not a glob", path, i, a.Path)
		}
		if a.Reason == "" {
			return Config{}, fmt.Errorf("config %s: compare.accept[%d]: a reason is required", path, i)
		}
	}
	return cfg, nil
}

// defaultPath is $XDG_CONFIG_HOME/kubectl-topo/config.yaml, else ~/.config/kubectl-topo/config.yaml.
func defaultPath() string {
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "kubectl-topo", "config.yaml")
}
