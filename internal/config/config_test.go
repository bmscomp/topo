package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func writeFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestDefaultHasGroupBy(t *testing.T) {
	if got := Default().GroupBy[0]; got != "app.kubernetes.io/part-of" {
		t.Fatalf("GroupBy[0] = %q", got)
	}
}

func TestLoadExplicitMissingFileIsError(t *testing.T) {
	_, err := Load("/nope.yaml")
	if err == nil || !strings.Contains(err.Error(), "/nope.yaml") {
		t.Fatalf("err = %v, want error mentioning /nope.yaml", err)
	}
}

func TestLoadSearchOrderMissingIsDefault(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cfg, Default()) {
		t.Fatalf("got %+v, want Default()", cfg)
	}
}

func TestLoadOverridesOnlyGivenFields(t *testing.T) {
	cfg, err := Load(writeFile(t, "output: json\n"))
	if err != nil {
		t.Fatal(err)
	}
	want := Default()
	want.Output = "json"
	if !reflect.DeepEqual(cfg, want) {
		t.Fatalf("got %+v, want %+v", cfg, want)
	}
}

func TestLoadInvalidRolePattern(t *testing.T) {
	path := writeFile(t, "rolePatterns:\n  database: [\"(\"]\n")
	_, err := Load(path)
	if err == nil || !strings.Contains(err.Error(), path) {
		t.Fatalf("err = %v, want error mentioning %s", err, path)
	}
}

func TestLoadInvalidYAML(t *testing.T) {
	path := writeFile(t, "output: [unclosed\n")
	_, err := Load(path)
	if err == nil || !strings.Contains(err.Error(), path) {
		t.Fatalf("err = %v, want error mentioning %s", err, path)
	}
}

func TestLoadUnknownKeyIsError(t *testing.T) {
	path := writeFile(t, "excludeNamespace: [x]\n")
	_, err := Load(path)
	if err == nil || !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), "excludeNamespace") {
		t.Fatalf("err = %v, want error mentioning %s and excludeNamespace", err, path)
	}
}

// TestLoadREADMEExample loads the README's example config, so a documented key that Load rejects fails here.
func TestLoadREADMEExample(t *testing.T) {
	readme, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	_, rest, _ := strings.Cut(string(readme), "## Configuration")
	_, rest, _ = strings.Cut(rest, "```yaml\n")
	example, _, ok := strings.Cut(rest, "```")
	if !ok || !strings.Contains(example, "groupBy:") {
		t.Fatalf("README config example not found, got %q", example)
	}
	if _, err := Load(writeFile(t, example)); err != nil {
		t.Fatal(err)
	}
}

func TestLoadAcceptNeedsGlobAndReason(t *testing.T) {
	for body, want := range map[string]string{
		"compare:\n  accept: [{path: \"shop/[\", reason: r}]\n": "not a glob",
		"compare:\n  accept: [{reason: r}]\n":                   "not a glob",
		"compare:\n  accept: [{path: \"shop/*\"}]\n":            "reason is required",
	} {
		if _, err := Load(writeFile(t, body)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: err = %v, want %q", body, err, want)
		}
	}
	cfg, err := Load(writeFile(t, "compare:\n  accept: [{scope: component, path: \"shop/*/CronJob/*\", reason: prod only}]\n"))
	if err != nil || len(cfg.Compare.Accept) != 1 || cfg.Compare.Accept[0].Reason != "prod only" {
		t.Errorf("cfg.Compare.Accept = %+v, err = %v", cfg.Compare.Accept, err)
	}
}
