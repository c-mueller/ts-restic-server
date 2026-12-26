package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/c-mueller/ts-restic-server/internal/metrics"
	"github.com/labstack/echo/v5"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

func TestMetrics_InvalidUTF8PathIsLogged(t *testing.T) {
	metrics.Init("memory", true)
	t.Cleanup(func() { metrics.Registry, metrics.PerHostEnabled = nil, false })
	core, logs := observer.New(zap.InfoLevel)
	logger := zap.New(core)
	e := echo.New()
	e.Pre(RepoPrefix())
	e.Use(Recover(logger), Logger(logger), Metrics())
	e.POST("/:type/:name", func(c *echo.Context) error { return c.NoContent(http.StatusOK) })

	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/host/%FF/data/abcd", nil))
	if rec.Code != http.StatusOK {
		t.Errorf("status = %d, want 200", rec.Code)
	}
	if logs.Len() != 1 || logs.All()[0].Message != "request" {
		t.Errorf("log = %v, want one access log entry", logs.All())
	}
}
