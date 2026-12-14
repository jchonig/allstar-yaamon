package server

import "testing"

func TestListenAddr(t *testing.T) {
	tests := []struct {
		bind string
		port int
		want string
	}{
		{"", 80, ":80"},
		{"0.0.0.0", 443, "0.0.0.0:443"},
		{"192.0.2.10", 8443, "192.0.2.10:8443"},
		{"::", 443, "[::]:443"},
		{"2001:db8::1", 80, "[2001:db8::1]:80"},
	}
	for _, tt := range tests {
		if got := listenAddr(tt.bind, tt.port); got != tt.want {
			t.Errorf("listenAddr(%q, %d) = %q, want %q", tt.bind, tt.port, got, tt.want)
		}
	}
}
