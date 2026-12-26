package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/labstack/echo/v5"
)

func TestAllowedHosts(t *testing.T) {
	e := echo.New()
	e.Use(AllowedHosts([]string{"backup.example.com"}))
	e.GET("/", func(c *echo.Context) error { return c.NoContent(http.StatusOK) })

	for host, want := range map[string]int{
		"backup.example.com":       http.StatusOK,
		"Backup.Example.com.:8880": http.StatusOK,
		"localhost:8880":           http.StatusOK,
		"10.0.0.1:8880":            http.StatusOK,
		"[fd00::1]:8880":           http.StatusOK,
		"[fd00::1]":                http.StatusOK,
		"other.example.com:8880":   http.StatusMisdirectedRequest,
		"10.0.0.1.example.com":     http.StatusMisdirectedRequest,
	} {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Host = host
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Errorf("Host %s: got %d, want %d", host, rec.Code, want)
		}
	}
}
