package server

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/c-mueller/ts-restic-server/internal/config"
	"github.com/c-mueller/ts-restic-server/internal/storage/memory"
	"go.uber.org/zap"
)

func TestRun_GracefulShutdown(t *testing.T) {
	cfg := &config.Config{
		Listen:          "127.0.0.1:0",
		ListenMode:      "plain",
		ShutdownTimeout: 2,
		Storage:         config.Storage{Backend: "memory", MaxMemoryBytes: 1024},
		Metrics:         config.MetricsConfig{Enabled: false},
	}
	backend := memory.New(1024)
	logger := zap.NewNop()

	srv, err := New(cfg, backend, logger, nil, nil, nil, nil)
	if err != nil {
		t.Fatalf("new server: %v", err)
	}

	// Create a listener on an ephemeral port so Run() can start.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())

	errCh := make(chan error, 1)
	go func() {
		errCh <- srv.ServeOnListener(ln)
	}()

	// Give the server a moment to start serving.
	time.Sleep(50 * time.Millisecond)

	// Trigger shutdown via Server.Shutdown with the configured timeout.
	timeout := time.Duration(cfg.ShutdownTimeout) * time.Second
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), timeout)
	defer shutdownCancel()

	done := make(chan struct{})
	go func() {
		if err := srv.Shutdown(shutdownCtx); err != nil {
			t.Errorf("shutdown error: %v", err)
		}
		close(done)
	}()

	select {
	case <-done:
		// Shutdown completed within timeout.
	case <-time.After(5 * time.Second):
		t.Fatal("shutdown did not complete within 5s")
	}

	cancel()
	_ = ctx // avoid unused variable
}

func TestNew_AllowedHosts(t *testing.T) {
	srv, err := New(&config.Config{ListenMode: "plain", AllowedHosts: []string{"backup.example.com"}},
		memory.New(1024), zap.NewNop(), nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	for host, want := range map[string]int{
		"backup.example.com": http.StatusNotFound, // no such repository
		"other.example.com":  http.StatusMisdirectedRequest,
	} {
		req := httptest.NewRequest(http.MethodGet, "/config", nil)
		req.Host = host
		rec := httptest.NewRecorder()
		srv.Echo().ServeHTTP(rec, req)
		if rec.Code != want {
			t.Errorf("Host %s: got %d, want %d", host, rec.Code, want)
		}
	}
}
