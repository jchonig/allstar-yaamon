package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoad_Defaults(t *testing.T) {
	cfg, err := loadYAML(t, "log:\n  level: debug\n")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Server.HTTPPort != 8080 || cfg.Server.HTTPSPort != 443 {
		t.Errorf("ports %d/%d, want 8080/443", cfg.Server.HTTPPort, cfg.Server.HTTPSPort)
	}
	if cfg.TLS.Mode != "disabled" {
		t.Errorf("tls.mode %q, want disabled", cfg.TLS.Mode)
	}
	if cfg.Log.Level != "debug" {
		t.Errorf("log.level %q, want debug", cfg.Log.Level)
	}
	if len(cfg.Commands.Commands) == 0 {
		t.Error("default commands not set")
	}
	if !strings.HasSuffix(cfg.ConfigFile(), "config.yaml") {
		t.Errorf("ConfigFile() = %q", cfg.ConfigFile())
	}
}

func TestLoad_CommandsReplaceDefaults(t *testing.T) {
	cfg, err := loadYAML(t, `commands:
  commands:
    - name: Uptime
      cmd: core show uptime
      role: readonly
`)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Commands.Commands) != 1 || cfg.Commands.Commands[0].Name != "Uptime" {
		t.Fatalf("commands %+v", cfg.Commands.Commands)
	}
}

func TestLoad_EnvOverride(t *testing.T) {
	t.Setenv("YAAMON_SERVER_HTTP_PORT", "9090")
	cfg, err := loadYAML(t, "server:\n  http_port: 8081\n")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Server.HTTPPort != 9090 {
		t.Errorf("http_port %d, want 9090 from the environment", cfg.Server.HTTPPort)
	}
}

func TestLoad_BasePathNormalised(t *testing.T) {
	for in, want := range map[string]string{
		"":         "",
		"/":        "",
		"yaamon":   "/yaamon",
		"/yaamon/": "/yaamon",
		"/a/b":     "/a/b",
	} {
		cfg, err := loadYAML(t, "server:\n  base_path: \""+in+"\"\n")
		if err != nil {
			t.Fatalf("base_path %q: %v", in, err)
		}
		if cfg.Server.BasePath != want {
			t.Errorf("base_path %q normalised to %q, want %q", in, cfg.Server.BasePath, want)
		}
	}
}

func TestLoad_MissingFile(t *testing.T) {
	if _, err := Load(filepath.Join(t.TempDir(), "missing.yaml")); err == nil {
		t.Fatal("no error for a missing config file given explicitly")
	}
}

func TestLoad_InvalidYAML(t *testing.T) {
	if _, err := loadYAML(t, "server: [unclosed\n"); err == nil ||
		!strings.Contains(err.Error(), "reading config") {
		t.Fatalf("err = %v, want reading config", err)
	}
}

func TestLoad_WrongType(t *testing.T) {
	if _, err := loadYAML(t, "server:\n  http_port: [1, 2]\n"); err == nil ||
		!strings.Contains(err.Error(), "parsing config") {
		t.Fatalf("err = %v, want parsing config", err)
	}
}

func TestLoad_NoConfigFile(t *testing.T) {
	// With no path given, Load searches /etc/yaamon and the working
	// directory, and falls back to defaults when neither has a config.
	dir := t.TempDir()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(wd) })
	if _, err := os.Stat("/etc/yaamon/config.yaml"); err == nil {
		t.Skip("/etc/yaamon/config.yaml exists")
	}
	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ConfigFile() != "" {
		t.Errorf("ConfigFile() = %q, want empty", cfg.ConfigFile())
	}
}

func TestValidate(t *testing.T) {
	tests := []struct {
		name, yaml, wantErr string
	}{
		{"bad tls mode", "tls:\n  mode: maybe\n", "tls.mode must be one of"},
		{"provided needs cert", "tls:\n  mode: provided\n  key_file: k\n", "tls.cert_file is required"},
		{"provided needs key", "tls:\n  mode: provided\n  cert_file: c\n", "tls.key_file is required"},
		{"acme needs domain", "tls:\n  mode: acme\n", "tls.acme_domain is required"},
		{"http port range", "server:\n  http_port: 70000\n", "server.http_port must be"},
		{"https port range", "tls:\n  mode: self_signed\nserver:\n  https_port: 0\n", "server.https_port must be"},
		{"command role", "commands:\n  commands:\n    - {name: x, cmd: y, role: god}\n", "commands.commands[0].role"},
		{"provided ok", "tls:\n  mode: provided\n  cert_file: c\n  key_file: k\n", ""},
		{"acme ok", "tls:\n  mode: acme\n  acme_domain: yaamon.example.org\n", ""},
		{"https port ignored when disabled", "server:\n  https_port: 0\n", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := loadYAML(t, tt.yaml)
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("err = %v, want %q", err, tt.wantErr)
			}
		})
	}
}
