package ami

import (
	"bufio"
	"context"
	"errors"
	"net"
	"testing"
	"time"
)

// stubResolvers replaces the .local resolvers for one test.
func stubResolvers(t *testing.T, m func(context.Context, string) (net.IP, error), l func(context.Context, string) ([]string, error)) {
	t.Helper()
	oldM, oldL := resolveMDNS, lookupHost
	resolveMDNS, lookupHost = m, l
	t.Cleanup(func() { resolveMDNS, lookupHost = oldM, oldL })
}

func TestDialAMILocalHost(t *testing.T) {
	port := rawServer(t, func(net.Conn, *bufio.Reader) {})
	noMDNS := func(context.Context, string) (net.IP, error) { return nil, errors.New("no answer") }
	noDNS := func(context.Context, string) ([]string, error) { return nil, errors.New("no such host") }

	for name, tc := range map[string]struct {
		m      func(context.Context, string) (net.IP, error)
		l      func(context.Context, string) ([]string, error)
		wantOK bool
	}{
		"mdns": {
			m:      func(context.Context, string) (net.IP, error) { return net.IPv4(127, 0, 0, 1), nil },
			l:      noDNS,
			wantOK: true,
		},
		"system resolver": {
			m:      noMDNS,
			l:      func(context.Context, string) ([]string, error) { return []string{"127.0.0.1"}, nil },
			wantOK: true,
		},
		"no answer": {m: noMDNS, l: noDNS},
		"empty answer": {
			m: noMDNS,
			l: func(context.Context, string) ([]string, error) { return nil, nil },
		},
	} {
		t.Run(name, func(t *testing.T) {
			stubResolvers(t, tc.m, tc.l)
			conn, err := dialAMI(t.Context(), "node.local", port, time.Second)
			if tc.wantOK {
				if err != nil {
					t.Fatal(err)
				}
				_ = conn.Close()
				return
			}
			if err == nil {
				_ = conn.Close()
				t.Fatal("want an error")
			}
		})
	}
}
