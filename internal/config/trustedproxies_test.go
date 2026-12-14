package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestTrustedProxyPrefixes(t *testing.T) {
	got, err := ServerConfig{TrustedProxies: []string{
		"127.0.0.1", "10.1.2.3/8", " ::1 ", "", "fd00::/8", "::ffff:192.0.2.1",
	}}.TrustedProxyPrefixes()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"127.0.0.1/32", "10.0.0.0/8", "::1/128", "fd00::/8", "192.0.2.1/32"}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i, w := range want {
		if got[i].String() != w {
			t.Errorf("entry %d = %s, want %s", i, got[i], w)
		}
	}

	if _, err := (ServerConfig{TrustedProxies: []string{"proxy.example"}}).TrustedProxyPrefixes(); err == nil {
		t.Error("hostname accepted; want an error")
	}
}

func loadYAML(t *testing.T, body string) (*Config, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	return Load(path)
}

func TestLoad_TrustedProxiesDefaultsToLoopback(t *testing.T) {
	cfg, err := loadYAML(t, "log:\n  level: info\n")
	if err != nil {
		t.Fatal(err)
	}
	got := cfg.Server.TrustedProxies
	if len(got) != 2 || got[0] != "127.0.0.0/8" || got[1] != "::1/128" {
		t.Errorf("default trusted_proxies = %v, want [127.0.0.0/8 ::1/128]", got)
	}
}

func TestLoad_TrustedProxiesFromEnv(t *testing.T) {
	t.Setenv("YAAMON_SERVER_TRUSTED_PROXIES", "172.16.0.0/12,10.0.0.0/8")
	cfg, err := loadYAML(t, "log:\n  level: info\n")
	if err != nil {
		t.Fatal(err)
	}
	got := cfg.Server.TrustedProxies
	if len(got) != 2 || got[0] != "172.16.0.0/12" || got[1] != "10.0.0.0/8" {
		t.Errorf("trusted_proxies from env = %v", got)
	}
}

func TestLoad_TrustedProxiesInvalid(t *testing.T) {
	if _, err := loadYAML(t, "server:\n  trusted_proxies: [\"not-an-ip\"]\n"); err == nil {
		t.Error("invalid trusted_proxies accepted")
	}
}
