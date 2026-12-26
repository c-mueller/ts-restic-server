package server

import (
	"context"
	"net"
	"net/http"
	"time"

	"github.com/c-mueller/ts-restic-server/internal/acl"
	"github.com/c-mueller/ts-restic-server/internal/api"
	"github.com/c-mueller/ts-restic-server/internal/apierror"
	"github.com/c-mueller/ts-restic-server/internal/config"
	"github.com/c-mueller/ts-restic-server/internal/middleware"
	"github.com/c-mueller/ts-restic-server/internal/storage"
	"github.com/labstack/echo/v5"
	"go.uber.org/zap"
	"tailscale.com/tsnet"
)

type Server struct {
	cfg      *config.Config
	backend  storage.Backend
	logger   *zap.Logger
	echo     *echo.Echo
	http     *http.Server
	tsServer *tsnet.Server // nil in plain mode
}

func New(cfg *config.Config, backend storage.Backend, logger *zap.Logger, aclEngine *acl.Engine, ipExtractor echo.IPExtractor, identityMW echo.MiddlewareFunc, tsServer *tsnet.Server) (*Server, error) {
	maxBodyBytes, err := cfg.MaxRequestBodyBytes()
	if err != nil {
		return nil, err
	}

	e := echo.New()

	if ipExtractor != nil {
		e.IPExtractor = ipExtractor
	}

	e.HTTPErrorHandler = apierror.CustomHTTPErrorHandler(func(c *echo.Context) string {
		return middleware.GetRequestID(c.Request().Context())
	})

	verboseDenials := true
	if cfg.ACL != nil {
		verboseDenials = cfg.ACL.VerboseDenials
	}
	api.RegisterRoutes(e, backend, logger, cfg.AppendOnly, aclEngine, identityMW, cfg.ListenMode == "tailscale", cfg.Metrics, maxBodyBytes, verboseDenials)
	// Last, so that a rejection is logged.
	if len(cfg.AllowedHosts) > 0 {
		e.Use(middleware.AllowedHosts(cfg.AllowedHosts))
	}

	return &Server{
		cfg:      cfg,
		backend:  backend,
		logger:   logger,
		echo:     e,
		http:     &http.Server{Handler: e},
		tsServer: tsServer,
	}, nil
}

func (s *Server) Run(ctx context.Context) error {
	ln, cleanup, err := NewListener(ctx, s.cfg, s.logger, s.tsServer)
	if err != nil {
		return err
	}
	if cleanup != nil {
		defer cleanup()
	}

	s.logger.Info("server starting",
		zap.String("listen", s.cfg.Listen),
		zap.String("mode", s.cfg.ListenMode),
		zap.String("backend", s.cfg.Storage.Backend),
	)

	errCh := make(chan error, 1)
	go func() {
		errCh <- s.http.Serve(ln)
	}()

	select {
	case <-ctx.Done():
		s.logger.Info("shutting down server")
		timeout := time.Duration(s.cfg.ShutdownTimeout) * time.Second
		shutdownCtx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		if err := s.Shutdown(shutdownCtx); err != nil {
			s.logger.Warn("graceful shutdown incomplete", zap.Duration("timeout", timeout), zap.Error(err))
			return err
		}
		s.logger.Info("server stopped gracefully")
		return nil
	case err := <-errCh:
		return err
	}
}

func (s *Server) ServeOnListener(ln net.Listener) error {
	return s.http.Serve(ln)
}

// Shutdown gracefully stops the HTTP server, waiting for in-flight requests
// until ctx expires.
func (s *Server) Shutdown(ctx context.Context) error {
	return s.http.Shutdown(ctx)
}

func (s *Server) Echo() *echo.Echo {
	return s.echo
}
