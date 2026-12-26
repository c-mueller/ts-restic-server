package cmd

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/c-mueller/ts-restic-server/internal/acl"
	"github.com/c-mueller/ts-restic-server/internal/config"
	"github.com/c-mueller/ts-restic-server/internal/metrics"
	"github.com/c-mueller/ts-restic-server/internal/middleware"
	"github.com/c-mueller/ts-restic-server/internal/server"
	"github.com/c-mueller/ts-restic-server/internal/stats"
	"github.com/c-mueller/ts-restic-server/internal/storage"
	"github.com/c-mueller/ts-restic-server/internal/storage/filesystem"
	"github.com/c-mueller/ts-restic-server/internal/storage/instrumented"
	"github.com/c-mueller/ts-restic-server/internal/storage/memory"
	nfsbackend "github.com/c-mueller/ts-restic-server/internal/storage/nfs"
	rclonebackend "github.com/c-mueller/ts-restic-server/internal/storage/rclone"
	s3backend "github.com/c-mueller/ts-restic-server/internal/storage/s3"
	smbbackend "github.com/c-mueller/ts-restic-server/internal/storage/smb"
	"github.com/c-mueller/ts-restic-server/internal/storage/tracked"
	webdavbackend "github.com/c-mueller/ts-restic-server/internal/storage/webdav"
	"github.com/c-mueller/ts-restic-server/internal/tsauth"
	"github.com/c-mueller/ts-restic-server/internal/ui"
	"github.com/labstack/echo/v5"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"go.uber.org/zap"
	"tailscale.com/client/local"
	"tailscale.com/ipn"
	"tailscale.com/tsnet"
)

var serveCmd = &cobra.Command{
	Use:   "serve",
	Short: "Start the Restic REST server",
	RunE:  runServe,
}

func init() {
	rootCmd.AddCommand(serveCmd)

	serveCmd.Flags().String("listen", "", "listen address (default :8000)")
	serveCmd.Flags().String("listen-mode", "", "listener mode: plain or tailscale")
	serveCmd.Flags().Bool("append-only", false, "enable append-only mode")
	serveCmd.Flags().String("log-level", "", "log level: debug, info, warn, error")
	serveCmd.Flags().String("storage-backend", "", "storage backend: filesystem, s3, memory")
	serveCmd.Flags().String("storage-path", "", "path for filesystem backend")

	viper.BindPFlag("listen", serveCmd.Flags().Lookup("listen"))
	viper.BindPFlag("listen_mode", serveCmd.Flags().Lookup("listen-mode"))
	viper.BindPFlag("append_only", serveCmd.Flags().Lookup("append-only"))
	viper.BindPFlag("log_level", serveCmd.Flags().Lookup("log-level"))
	serveCmd.Flags().String("metrics-password", "", "password for /-/metrics endpoint (username: prometheus)")

	serveCmd.Flags().Bool("env-lenient", false, "allow unresolved ${VAR} placeholders in config values")

	serveCmd.Flags().Int("shutdown-timeout", 0, "graceful shutdown timeout in seconds (default 30)")
	viper.BindPFlag("shutdown_timeout", serveCmd.Flags().Lookup("shutdown-timeout"))

	serveCmd.Flags().Bool("tailscale-interactive-login", false, "allow a browser login URL when no Tailscale state and no auth key exist (default: fail, run init instead)")
	viper.BindPFlag("tailscale.interactive_login", serveCmd.Flags().Lookup("tailscale-interactive-login"))

	viper.BindPFlag("storage.backend", serveCmd.Flags().Lookup("storage-backend"))
	viper.BindPFlag("storage.path", serveCmd.Flags().Lookup("storage-path"))
	viper.BindPFlag("metrics.password", serveCmd.Flags().Lookup("metrics-password"))
}

func runServe(cmd *cobra.Command, args []string) error {
	if configErr != nil {
		return configErr
	}

	envLenient, _ := cmd.Flags().GetBool("env-lenient")
	cfg, err := config.Load(envLenient)
	if err != nil {
		return err
	}
	if err := cfg.ValidateForServe(); err != nil {
		return err
	}

	logger, err := buildLogger(cfg.LogLevel)
	if err != nil {
		return err
	}
	defer logger.Sync()

	if configFileUsed != "" {
		logger.Info("config loaded", zap.String("file", configFileUsed))
	} else {
		logger.Info("no config file found, using defaults and environment")
	}

	sigCtx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	// The Tailscale login watcher cancels ctx with a cause to abort serve.
	ctx, cancel := context.WithCancelCause(sigCtx)
	defer cancel(nil)

	// Create tsnet.Server early so WhoIs is available for identity middleware.
	var tsServer *tsnet.Server
	if cfg.ListenMode == "tailscale" {
		tsServer, err = startTailscale(ctx, cancel, cfg, logger)
		if err != nil {
			return err
		}
		defer func() {
			defer func() {
				if r := recover(); r != nil {
					logger.Warn("recovered panic during tsnet close", zap.Any("panic", r))
				}
			}()
			tsServer.Close()
		}()
	}

	if cfg.Metrics.Enabled {
		metrics.Init(cfg.Storage.Backend, cfg.Metrics.PerHostEnabled)
	}

	backend, err := buildBackend(cfg)
	if err != nil {
		return err
	}

	if cfg.Metrics.Enabled {
		backend = instrumented.New(backend, cfg.Storage.Backend)
	}

	var statsStore *stats.Store
	if cfg.Stats.Enabled {
		statsStore, err = stats.New(cfg.Stats.DBPath)
		if err != nil {
			logger.Warn("failed to open stats database, stats disabled", zap.Error(err))
		} else {
			defer statsStore.Close()
			backend = tracked.New(backend, statsStore)
			logger.Info("stats tracking enabled", zap.String("db_path", cfg.Stats.DBPath))
		}
	}

	aclEngine, err := buildACLEngine(cfg.ACL)
	if err != nil {
		return err
	}

	ipExtractor, err := buildIPExtractor(cfg)
	if err != nil {
		return err
	}

	identityMW := buildIdentityMiddleware(cfg, logger, tsServer)

	srv, err := server.New(cfg, backend, logger, aclEngine, ipExtractor, identityMW, tsServer)
	if err != nil {
		return err
	}

	if cfg.UI.Enabled {
		if err := ui.RegisterRoutes(srv.Echo(), statsStore, backend, logger, cfg.UI.Auth.Username, cfg.UI.Auth.Password); err != nil {
			logger.Warn("failed to initialize web UI", zap.Error(err))
		} else {
			logger.Info("web UI enabled at /-/ui/")
			if statsStore == nil {
				logger.Warn("web UI lists no repositories without stats; set stats.enabled: true")
			}
		}
	}

	if err := srv.Run(ctx); err != nil {
		return err
	}
	if cause := context.Cause(ctx); errors.Is(cause, tsauth.ErrNeedsLogin) {
		return cause
	}
	return nil
}

// startTailscale resolves the auth key, refuses to start without node state
// unless a key or interactive login is available, and starts tsnet. A watcher
// aborts serve via cancel if the node later asks for an interactive login
// that was not allowed (e.g. the node was removed from the tailnet).
func startTailscale(ctx context.Context, cancel context.CancelCauseFunc, cfg *config.Config, logger *zap.Logger) (*tsnet.Server, error) {
	key, err := tsauth.ResolveAuthKey(tsauth.Sources{
		Getenv:    os.Getenv,
		Config:    cfg.Tailscale.AuthKey,
		ConfigRaw: viper.GetString("tailscale.auth_key"),
	})
	if err != nil {
		return nil, err
	}

	stateDir := cfg.Tailscale.StateDir
	stateExists := tsauth.StateExists(stateDir)
	for _, w := range tsauth.ServeWarnings(stateExists, key) {
		logger.Warn(w)
	}
	interactive := cfg.Tailscale.InteractiveLogin
	if err := tsauth.CheckServeStartup(stateDir, stateExists, key, interactive); err != nil {
		return nil, err
	}

	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return nil, fmt.Errorf("create tailscale state directory %s: %w", stateDir, err)
	}
	tsServer := &tsnet.Server{
		Hostname: cfg.Tailscale.Hostname,
		Dir:      stateDir,
		AuthKey:  key.Value,
	}

	lc, err := tsServer.LocalClient() // starts tsnet
	if err != nil {
		tsServer.Close()
		return nil, fmt.Errorf("start tailscale: %w", err)
	}
	watcher, err := lc.WatchIPNBus(ctx, ipn.NotifyInitialState)
	if err != nil {
		tsServer.Close()
		return nil, fmt.Errorf("watch tailscale state: %w", err)
	}

	go func() {
		defer watcher.Close()
		err := tsauth.WaitRunning(watcher.Next, tsauth.WaitOptions{
			// With an auth key involved, keep tsnet's previous behavior.
			AllowInteractive: interactive || key.Value != "",
			OnNeedsMachineAuth: func() {
				logger.Warn("tailscale node is waiting for approval in the admin console")
			},
		})
		switch {
		case errors.Is(err, tsauth.ErrNeedsLogin):
			logger.Error("tailscale node needs to log in again", zap.String("state_dir", stateDir))
			cancel(fmt.Errorf("%w: node state in %s is no longer valid; run `ts-restic-server init` again", err, stateDir))
		case err != nil && ctx.Err() == nil:
			logger.Warn("tailscale state watcher stopped", zap.Error(err))
		case err == nil:
			logger.Info("tailscale node is running")
		}
	}()

	return tsServer, nil
}

func buildLogger(level string) (*zap.Logger, error) {
	zapCfg := zap.NewProductionConfig()

	switch level {
	case "debug":
		zapCfg.Level = zap.NewAtomicLevelAt(zap.DebugLevel)
	case "info":
		zapCfg.Level = zap.NewAtomicLevelAt(zap.InfoLevel)
	case "warn":
		zapCfg.Level = zap.NewAtomicLevelAt(zap.WarnLevel)
	case "error":
		zapCfg.Level = zap.NewAtomicLevelAt(zap.ErrorLevel)
	}

	return zapCfg.Build()
}

func buildACLEngine(cfg *config.ACLConfig) (*acl.Engine, error) {
	if cfg == nil {
		return nil, nil
	}

	defaultPerm, err := acl.ParsePermission(cfg.DefaultRole)
	if err != nil {
		return nil, err
	}

	rules := make([]acl.Rule, len(cfg.Rules))
	for i, r := range cfg.Rules {
		perm, err := acl.ParsePermission(r.Permission)
		if err != nil {
			return nil, err
		}
		rules[i] = acl.Rule{
			Paths:      r.Paths,
			Identities: r.Identities,
			Permission: perm,
		}
	}

	return acl.New(defaultPerm, rules)
}

func buildIPExtractor(cfg *config.Config) (echo.IPExtractor, error) {
	// X-Forwarded-For counts only from configured proxies: any other client
	// could set it. Tailscale connections are always direct.
	if cfg.ListenMode == "tailscale" || cfg.ACL == nil || len(cfg.ACL.TrustedProxies) == 0 {
		return echo.ExtractIPDirect(), nil
	}

	// Explicit trusted proxies: trust only the configured CIDRs.
	opts := []echo.TrustOption{
		echo.TrustLoopback(false),
		echo.TrustLinkLocal(false),
		echo.TrustPrivateNet(false),
	}
	for _, cidr := range cfg.ACL.TrustedProxies {
		_, ipNet, err := net.ParseCIDR(cidr)
		if err != nil {
			return nil, fmt.Errorf("parsing trusted proxy CIDR %q: %w", cidr, err)
		}
		opts = append(opts, echo.TrustIPRange(ipNet))
	}
	return echo.ExtractIPFromXFFHeader(opts...), nil
}

func buildIdentityMiddleware(cfg *config.Config, logger *zap.Logger, tsServer *tsnet.Server) echo.MiddlewareFunc {
	if cfg.ACL == nil {
		return middleware.PlainIdentity()
	}

	ttl := 600 * time.Second
	if cfg.ACL.RDNSCacheTTL > 0 {
		ttl = time.Duration(cfg.ACL.RDNSCacheTTL) * time.Second
	}

	cacheSize := 1000
	if cfg.ACL.IdentityCacheSize > 0 {
		cacheSize = cfg.ACL.IdentityCacheSize
	}

	// Tailscale: use WhoIs for tags + user + hostname
	if cfg.ListenMode == "tailscale" && tsServer != nil {
		lc, err := tsServer.LocalClient()
		if err != nil {
			logger.Warn("tailscale LocalClient failed, falling back to rDNS", zap.Error(err))
			return middleware.RDNSIdentity("100.100.100.100:53", ttl, true, cacheSize, logger)
		}
		return middleware.WhoIsIdentity(buildWhoIsFunc(lc), ttl, cacheSize, logger)
	}

	// Plain: rDNS as before
	var dnsServer string
	if cfg.ACL.DNSServer != "" {
		dnsServer = cfg.ACL.DNSServer
	}

	return middleware.RDNSIdentity(dnsServer, ttl, false, cacheSize, logger)
}

func buildWhoIsFunc(lc *local.Client) middleware.WhoIsFunc {
	return func(ctx context.Context, remoteAddr string) (*middleware.WhoIsResult, error) {
		resp, err := lc.WhoIs(ctx, remoteAddr)
		if errors.Is(err, local.ErrPeerNotFound) {
			return &middleware.WhoIsResult{}, nil
		}
		if err != nil {
			return nil, err
		}
		result := &middleware.WhoIsResult{}
		if resp.Node != nil {
			for _, addr := range resp.Node.Addresses {
				result.Addrs = append(result.Addrs, addr.Addr().String())
			}
			result.FQDN = strings.TrimSuffix(resp.Node.Name, ".")
			result.ShortName = resp.Node.ComputedName
			result.Tags = resp.Node.Tags
		}
		if resp.UserProfile != nil {
			result.LoginName = resp.UserProfile.LoginName
		}
		return result, nil
	}
}

func buildBackend(cfg *config.Config) (storage.Backend, error) {
	switch cfg.Storage.Backend {
	case "memory":
		return memory.New(cfg.Storage.MaxMemoryBytes), nil
	case "filesystem":
		return filesystem.New(cfg.Storage.Path)
	case "s3":
		return s3backend.New(context.Background(), cfg.Storage.S3.Bucket, cfg.Storage.S3.Prefix, cfg.Storage.S3.Region, cfg.Storage.S3.Endpoint, cfg.Storage.S3.AccessKey, cfg.Storage.S3.SecretKey)
	case "webdav":
		return webdavbackend.New(cfg.Storage.WebDAV.Endpoint, cfg.Storage.WebDAV.Username, cfg.Storage.WebDAV.Password, cfg.Storage.WebDAV.Prefix), nil
	case "rclone":
		return rclonebackend.New(cfg.Storage.Rclone.Endpoint, cfg.Storage.Rclone.Username, cfg.Storage.Rclone.Password), nil
	case "smb":
		return smbbackend.New(cfg.Storage.SMB.Server, cfg.Storage.SMB.Port, cfg.Storage.SMB.Share, cfg.Storage.SMB.Username, cfg.Storage.SMB.Password, cfg.Storage.SMB.Domain, cfg.Storage.SMB.BasePath)
	case "nfs":
		return nfsbackend.New(cfg.Storage.NFS.Server, cfg.Storage.NFS.Export, cfg.Storage.NFS.BasePath, cfg.Storage.NFS.UID, cfg.Storage.NFS.GID)
	default:
		return nil, &config.ValidationError{Field: "storage.backend", Value: cfg.Storage.Backend}
	}
}
