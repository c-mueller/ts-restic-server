package cmd

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/c-mueller/ts-restic-server/internal/config"
	"github.com/labstack/echo/v5"
	"tailscale.com/client/local"
)

func TestBuildIPExtractor_XForwardedForOnlyFromTrustedProxies(t *testing.T) {
	tests := []struct {
		name string
		acl  *config.ACLConfig
		want string
	}{
		{"no acl", nil, "192.168.1.20"},
		{"acl without trusted proxies", &config.ACLConfig{}, "192.168.1.20"},
		{"peer is a trusted proxy", &config.ACLConfig{TrustedProxies: []string{"192.168.1.0/24"}}, "10.0.0.5"},
		{"peer is not a trusted proxy", &config.ACLConfig{TrustedProxies: []string{"172.16.0.0/12"}}, "192.168.1.20"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			extract, err := buildIPExtractor(&config.Config{ListenMode: "plain", ACL: tt.acl})
			if err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest(http.MethodGet, "/config", nil)
			req.RemoteAddr = "192.168.1.20:40000"
			req.Header.Set(echo.HeaderXForwardedFor, "10.0.0.5")
			if got := extract(req); got != tt.want {
				t.Errorf("client IP = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestBuildWhoIsFunc(t *testing.T) {
	tailscaled := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch addr := r.URL.Query().Get("addr"); {
		case strings.HasPrefix(addr, "100.64.0.1:"):
			w.Write([]byte(`{"Node": {"Name": "host.example.ts.net.", "Addresses": ["100.64.0.1/32", "fd7a:115c:a1e0::1/128"]}}`))
		case strings.HasPrefix(addr, "100.64.0.2:"):
			http.Error(w, "no match for IP:port", http.StatusNotFound)
		default:
			http.Error(w, "broken", http.StatusInternalServerError)
		}
	}))
	defer tailscaled.Close()
	whoIs := buildWhoIsFunc(&local.Client{
		OmitAuth: true,
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, tailscaled.Listener.Addr().String())
		},
	})

	known, err := whoIs(t.Context(), "100.64.0.1:1234")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"100.64.0.1", "fd7a:115c:a1e0::1"}; !slices.Equal(known.Addrs, want) {
		t.Errorf("addresses = %v, want %v", known.Addrs, want)
	}
	if _, err := whoIs(t.Context(), "100.64.0.2:1234"); err != nil {
		t.Errorf("an unknown peer is an answer, not a failed lookup: %v", err)
	}
	if _, err := whoIs(t.Context(), "100.64.0.3:1234"); err == nil {
		t.Error("a failed lookup must be reported")
	}
}
