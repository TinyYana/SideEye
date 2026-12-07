package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadMissingFileIsZero(t *testing.T) {
	f, err := Load(filepath.Join(t.TempDir(), "missing.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Filter.IgnoreEnv) != 0 {
		t.Fatalf("IgnoreEnv = %v, want empty", f.Filter.IgnoreEnv)
	}
}

func TestLoadFilter(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte("[filter]\nignore_env = [\"ORCA_AGENT_SESSION_SPAWN_TOKEN\", \"WORKER_MARK\"]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(f.Filter.IgnoreEnv, ","); got != "ORCA_AGENT_SESSION_SPAWN_TOKEN,WORKER_MARK" {
		t.Fatalf("IgnoreEnv = %q", got)
	}
}

func TestLoadRejectsBadInput(t *testing.T) {
	for name, content := range map[string]string{
		"malformed":  "[filter\nignore_env = [",
		"empty name": "[filter]\nignore_env = [\"\"]\n",
		"oversize":   "[filter]\n# " + strings.Repeat("x", MaxConfigBytes) + "\n",
	} {
		path := filepath.Join(t.TempDir(), "config.toml")
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(path); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestPathsUseSideEyeHome(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("SIDEEYE_HOME", dir)
	t.Setenv("SIDEEYE_RUNTIME", "")
	if got := RuntimePath(); got != filepath.Join(dir, "runtime.json") {
		t.Fatalf("RuntimePath = %q", got)
	}
	if got := Path("config.toml"); got != filepath.Join(dir, "config.toml") {
		t.Fatalf("Path = %q", got)
	}
	t.Setenv("SIDEEYE_RUNTIME", "/tmp/custom.json")
	if got := RuntimePath(); got != "/tmp/custom.json" {
		t.Fatalf("RuntimePath override = %q", got)
	}
}

func TestLoadFilterTableBoundaries(t *testing.T) {
	cases := map[string]struct {
		config string
		want   string
	}{
		"array of tables leaves filter": {
			config: "[filter]\nignore_env = [\"YES\"]\n[[other]]\nignore_env = [\"NO\"]\n",
			want:   "YES",
		},
		"quoted table and key": {
			config: "[\"filter\"]\n\"ignore_env\" = [\"YES\"]\n['other']\n'ignore_env' = [\"NO\"]\n",
			want:   "YES",
		},
		"comments": {
			config: "[filter]\nignore_env = [\"YES\"] # \"NO1\" \"NO2\"\n[[other]]\nignore_env = [\"NO3\"]\n",
			want:   "YES",
		},
	}
	for name, c := range cases {
		path := filepath.Join(t.TempDir(), "config.toml")
		if err := os.WriteFile(path, []byte(c.config), 0o600); err != nil {
			t.Fatal(err)
		}
		f, err := Load(path)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := strings.Join(f.Filter.IgnoreEnv, ","); got != c.want {
			t.Errorf("%s: ignore_env = %q, want %q", name, got, c.want)
		}
	}
}
