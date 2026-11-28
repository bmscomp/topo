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
