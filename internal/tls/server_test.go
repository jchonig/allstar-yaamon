package tls

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"allstar-yaamon/internal/config"
)

func TestNewTLSConfigDisabled(t *testing.T) {
	c, err := NewTLSConfig(&config.TLSConfig{Mode: "disabled"})
	if err != nil || c != nil {
		t.Fatalf("got %v, %v; want nil, nil", c, err)
	}
}

func TestNewTLSConfigUnknownMode(t *testing.T) {
	if _, err := NewTLSConfig(&config.TLSConfig{Mode: "bogus"}); err == nil ||
		!strings.Contains(err.Error(), "unknown TLS mode") {
		t.Fatalf("err = %v, want unknown TLS mode", err)
	}
}

func TestNewTLSConfigSelfSigned(t *testing.T) {
	c, err := NewTLSConfig(&config.TLSConfig{Mode: "self_signed"})
	if err != nil {
		t.Fatal(err)
	}
	if c.MinVersion != tls.VersionTLS12 {
		t.Errorf("MinVersion %x, want TLS 1.2", c.MinVersion)
	}
	if len(c.Certificates) != 1 {
		t.Fatalf("%d certificates, want 1", len(c.Certificates))
	}
	leaf, err := x509.ParseCertificate(c.Certificates[0].Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	if leaf.Subject.CommonName != "yaamon" {
		t.Errorf("CN %q, want yaamon", leaf.Subject.CommonName)
	}
	if err := leaf.VerifyHostname("localhost"); err != nil {
		t.Errorf("localhost: %v", err)
	}
	if err := leaf.VerifyHostname("127.0.0.1"); err != nil {
		t.Errorf("127.0.0.1: %v", err)
	}
}

// writeKeyPair writes a self-signed certificate and key as PEM files.
func writeKeyPair(t *testing.T) (certFile, keyFile string) {
	t.Helper()
	cert, err := generateSelfSigned()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	certFile = filepath.Join(dir, "cert.pem")
	keyFile = filepath.Join(dir, "key.pem")
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Certificate[0]})
	keyDER, err := x509.MarshalPKCS8PrivateKey(cert.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
	if err := os.WriteFile(certFile, certPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyFile, keyPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	return certFile, keyFile
}

func TestNewTLSConfigProvided(t *testing.T) {
	certFile, keyFile := writeKeyPair(t)
	c, err := NewTLSConfig(&config.TLSConfig{Mode: "provided", CertFile: certFile, KeyFile: keyFile})
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Certificates) != 1 || c.MinVersion != tls.VersionTLS12 {
		t.Fatalf("certificates %d, MinVersion %x", len(c.Certificates), c.MinVersion)
	}
}

func TestNewTLSConfigProvidedMissingFiles(t *testing.T) {
	dir := t.TempDir()
	_, err := NewTLSConfig(&config.TLSConfig{
		Mode:     "provided",
		CertFile: filepath.Join(dir, "missing.pem"),
		KeyFile:  filepath.Join(dir, "missing.key"),
	})
	if err == nil || !strings.Contains(err.Error(), "loading TLS certificate") {
		t.Fatalf("err = %v, want loading TLS certificate", err)
	}
}

func TestNewTLSConfigACME(t *testing.T) {
	c, err := NewTLSConfig(&config.TLSConfig{
		Mode:         "acme",
		ACMEDomain:   "yaamon.example.org",
		ACMECacheDir: t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if c == nil || c.GetCertificate == nil {
		t.Fatal("ACME config has no GetCertificate")
	}
	// Host policy: a certificate for another host is refused without
	// contacting the ACME server.
	if _, err := c.GetCertificate(&tls.ClientHelloInfo{ServerName: "other.example.org"}); err == nil {
		t.Fatal("certificate issued for a host outside the whitelist")
	}
}

func TestRedirectHandler(t *testing.T) {
	tests := []struct {
		name, host, uri string
		port            int
		want            string
	}{
		{"default port", "yaamon.example.org", "/dashboard?x=1", 443, "https://yaamon.example.org/dashboard?x=1"},
		{"strips http port", "yaamon.example.org:80", "/", 443, "https://yaamon.example.org/"},
		{"custom port", "yaamon.example.org:8080", "/login", 8443, "https://yaamon.example.org:8443/login"},
		{"IPv6 default port", "[::1]:80", "/", 443, "https://[::1]/"},
		{"IPv6 no port", "[::1]", "/", 443, "https://[::1]/"},
		{"IPv6 custom port", "[::1]:8080", "/", 8443, "https://[::1]:8443/"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, tt.uri, nil)
			r.Host = tt.host
			w := httptest.NewRecorder()
			RedirectHandler(tt.port).ServeHTTP(w, r)
			if w.Code != http.StatusMovedPermanently {
				t.Fatalf("status %d, want 301", w.Code)
			}
			if got := w.Header().Get("Location"); got != tt.want {
				t.Fatalf("Location %q, want %q", got, tt.want)
			}
		})
	}
}
