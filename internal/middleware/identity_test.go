package middleware

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/c-mueller/ts-restic-server/internal/acl"
	"github.com/labstack/echo/v5"
	"go.uber.org/zap"
	"golang.org/x/net/dns/dnsmessage"
)

// identities runs one request from 100.64.0.1 through mw and returns the
// identities that the handler sees.
func identities(ctx context.Context, t *testing.T, mw echo.MiddlewareFunc) []string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/", nil).WithContext(ctx)
	req.RemoteAddr = "100.64.0.1:1234"
	var ids []string
	err := mw(func(c *echo.Context) error {
		ids = GetIdentity(c.Request().Context())
		return nil
	})(echo.New().NewContext(req, httptest.NewRecorder()))
	if err != nil {
		t.Fatal(err)
	}
	return ids
}

func TestWhoIsIdentity_ClientCannotCancelLookup(t *testing.T) {
	whoIs := func(ctx context.Context, _ string) (*WhoIsResult, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return &WhoIsResult{ShortName: "host", Tags: []string{"tag:untrusted"}}, nil
	}
	mw := WhoIsIdentity(whoIs, time.Minute, 10, zap.NewNop())
	canceled, cancel := context.WithCancel(context.Background())
	cancel()

	for _, ctx := range []context.Context{canceled, context.Background()} {
		if ids := identities(ctx, t, mw); !slices.Contains(ids, "tag:untrusted") {
			t.Errorf("identities = %v, want the tag", ids)
		}
	}
}

func TestWhoIsIdentity_AllAddressesCount(t *testing.T) {
	mw := WhoIsIdentity(func(context.Context, string) (*WhoIsResult, error) {
		return &WhoIsResult{Addrs: []string{"100.64.0.1", "fd7a:115c:a1e0::1"}, ShortName: "host"}, nil
	}, time.Minute, 10, zap.NewNop())
	want := []string{"100.64.0.1", "fd7a:115c:a1e0::1", "host"}
	if ids := identities(context.Background(), t, mw); !slices.Equal(ids, want) {
		t.Errorf("identities = %v, want %v", ids, want)
	}
}

func TestIdentity_FailedLookupIsMarked(t *testing.T) {
	want := []string{"100.64.0.1", acl.UnknownName}
	for name, mw := range map[string]echo.MiddlewareFunc{
		"whois": WhoIsIdentity(func(context.Context, string) (*WhoIsResult, error) {
			return nil, errors.New("timeout")
		}, time.Minute, 10, zap.NewNop()),
		// Nothing listens on port 1, so the lookup fails without an answer.
		"rdns": RDNSIdentity("127.0.0.1:1", time.Minute, true, 10, zap.NewNop()),
	} {
		for _, source := range []string{"lookup", "cache"} {
			if ids := identities(context.Background(), t, mw); !slices.Equal(ids, want) {
				t.Errorf("%s from %s: identities = %v, want %v", name, source, ids, want)
			}
		}
	}
}

func TestRDNSIdentity_ClientCannotCancelLookup(t *testing.T) {
	conn, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	go func() {
		buf := make([]byte, 512)
		for {
			n, addr, err := conn.ReadFrom(buf)
			if err != nil {
				return
			}
			var msg dnsmessage.Message
			if msg.Unpack(buf[:n]) != nil {
				continue
			}
			q := msg.Questions[0]
			reply, _ := (&dnsmessage.Message{
				Header:    dnsmessage.Header{ID: msg.ID, Response: true},
				Questions: msg.Questions,
				Answers: []dnsmessage.Resource{{
					Header: dnsmessage.ResourceHeader{Name: q.Name, Type: q.Type, Class: q.Class},
					Body:   &dnsmessage.PTRResource{PTR: dnsmessage.MustNewName("nas.example.com.")},
				}},
			}).Pack()
			conn.WriteTo(reply, addr)
		}
	}()
	canceled, cancel := context.WithCancel(context.Background())
	cancel()

	mw := RDNSIdentity(conn.LocalAddr().String(), time.Minute, false, 10, zap.NewNop())
	want := []string{"100.64.0.1", "nas.example.com"}
	if ids := identities(canceled, t, mw); !slices.Equal(ids, want) {
		t.Errorf("identities = %v, want %v", ids, want)
	}
}
