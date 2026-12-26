package middleware

import (
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"

	"github.com/c-mueller/ts-restic-server/internal/apierror"
	"github.com/labstack/echo/v5"
)

// RejectWebPages rejects API requests with which a web page writes or deletes
// through a browser.
// The server knows its clients only by their network address, so any page open
// on a permitted machine would act with its rights. Browsers add Origin to
// every request that writes or deletes, restic never does. System routes (/-/)
// are exempt: the web UI has its own check.
func RejectWebPages() echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			h := c.Request().Header
			site := h.Get("Sec-Fetch-Site")
			fromPage := h.Get("Origin") != "" || (site != "" && site != "none")
			if fromPage && !strings.HasPrefix(c.Request().URL.Path, "/-/") {
				return apierror.New(c, http.StatusForbidden, "forbidden",
					"requests from web pages are not allowed", GetRequestID(c.Request().Context()))
			}
			return next(c)
		}
	}
}

// AllowedHosts rejects requests for a host name that is not in hosts. Without
// it, a web page whose own name resolves to this server (DNS rebinding) can
// read responses. IP addresses and localhost need no entry, a page cannot
// take them over.
func AllowedHosts(hosts []string) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			host := c.Request().Host
			if h, _, err := net.SplitHostPort(host); err == nil {
				host = h
			}
			host = strings.TrimSuffix(strings.Trim(host, "[]"), ".")
			_, notIP := netip.ParseAddr(host)
			if notIP != nil && !strings.EqualFold(host, "localhost") &&
				!slices.ContainsFunc(hosts, func(h string) bool { return strings.EqualFold(h, host) }) {
				return apierror.New(c, http.StatusMisdirectedRequest, "misdirected request",
					"host name is not in allowed_hosts", GetRequestID(c.Request().Context()))
			}
			return next(c)
		}
	}
}
