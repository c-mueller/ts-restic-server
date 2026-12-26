package config

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"os"
	"reflect"
	"slices"
	"strings"

	"github.com/c-mueller/ts-restic-server/internal/middleware"
	sizes "github.com/labstack/gommon/bytes"
	"github.com/spf13/viper"
	"gopkg.in/yaml.v3"
)

type Config struct {
	Listen             string        `mapstructure:"listen"`
	ListenMode         string        `mapstructure:"listen_mode"`
	AppendOnly         bool          `mapstructure:"append_only"`
	LogLevel           string        `mapstructure:"log_level"`
	ShutdownTimeout    int           `mapstructure:"shutdown_timeout"`
	Tailscale          Tailscale     `mapstructure:"tailscale"`
	Storage            Storage       `mapstructure:"storage"`
	ACLFile            string        `mapstructure:"acl_file"`
	ACL                *ACLConfig    `mapstructure:"acl"`
	MaxRequestBodySize string        `mapstructure:"max_request_body_size"`
	AllowedHosts       []string      `mapstructure:"allowed_hosts"`
	Metrics            MetricsConfig `mapstructure:"metrics"`
	Stats              StatsConfig   `mapstructure:"stats"`
	UI                 UIConfig      `mapstructure:"ui"`
}

type StatsConfig struct {
	Enabled bool   `mapstructure:"enabled"`
	DBPath  string `mapstructure:"db_path"`
}

type MetricsConfig struct {
	Enabled        bool   `mapstructure:"enabled"`
	Password       string `mapstructure:"password"`
	PerHostEnabled bool   `mapstructure:"per_host_enabled"`
	ACLEnabled     bool   `mapstructure:"acl_enabled"`
}

type UIConfig struct {
	Enabled bool   `mapstructure:"enabled"`
	Auth    UIAuth `mapstructure:"auth"`
}

type UIAuth struct {
	Username string `mapstructure:"username"`
	Password string `mapstructure:"password"`
}

type ACLConfig struct {
	DefaultRole       string    `mapstructure:"default_role" yaml:"default_role"`
	TrustedProxies    []string  `mapstructure:"trusted_proxies" yaml:"trusted_proxies"`
	DNSServer         string    `mapstructure:"dns_server" yaml:"dns_server"`
	RDNSCacheTTL      int       `mapstructure:"rdns_cache_ttl" yaml:"rdns_cache_ttl"`
	IdentityCacheSize int       `mapstructure:"identity_cache_size" yaml:"identity_cache_size"`
	VerboseDenials    bool      `mapstructure:"verbose_denials" yaml:"verbose_denials"`
	Rules             []ACLRule `mapstructure:"rules" yaml:"rules"`
}

type ACLRule struct {
	Paths      []string `mapstructure:"paths" yaml:"paths"`
	Identities []string `mapstructure:"identities" yaml:"identities"`
	Permission string   `mapstructure:"permission" yaml:"permission"`
}

type Tailscale struct {
	Hostname string `mapstructure:"hostname"`
	StateDir string `mapstructure:"state_dir"`
	// AuthKey is still honored but no longer recommended; use the init
	// command so the key never has to persist on the host.
	AuthKey string `mapstructure:"auth_key"`
	// InteractiveLogin lets serve fall back to a browser login URL when no
	// node state and no auth key exist, instead of failing.
	InteractiveLogin bool `mapstructure:"interactive_login"`
}

type Storage struct {
	Backend        string `mapstructure:"backend"`
	Path           string `mapstructure:"path"`
	MaxMemoryBytes int64  `mapstructure:"max_memory_bytes"`
	S3             S3     `mapstructure:"s3"`
	WebDAV         WebDAV `mapstructure:"webdav"`
	Rclone         Rclone `mapstructure:"rclone"`
	SMB            SMB    `mapstructure:"smb"`
	NFS            NFS    `mapstructure:"nfs"`
}

type Rclone struct {
	Endpoint string `mapstructure:"endpoint"`
	Username string `mapstructure:"username"`
	Password string `mapstructure:"password"`
}

type WebDAV struct {
	Endpoint string `mapstructure:"endpoint"`
	Username string `mapstructure:"username"`
	Password string `mapstructure:"password"`
	Prefix   string `mapstructure:"prefix"`
}

type S3 struct {
	Bucket    string `mapstructure:"bucket"`
	Prefix    string `mapstructure:"prefix"`
	Region    string `mapstructure:"region"`
	Endpoint  string `mapstructure:"endpoint"`
	AccessKey string `mapstructure:"access_key"`
	SecretKey string `mapstructure:"secret_key"`
}

type SMB struct {
	Server   string `mapstructure:"server"`
	Share    string `mapstructure:"share"`
	Username string `mapstructure:"username"`
	Password string `mapstructure:"password"`
	Domain   string `mapstructure:"domain"`
	Port     int    `mapstructure:"port"`
	BasePath string `mapstructure:"base_path"`
}

type NFS struct {
	Server   string `mapstructure:"server"`
	Export   string `mapstructure:"export"`
	BasePath string `mapstructure:"base_path"`
	UID      uint32 `mapstructure:"uid"`
	GID      uint32 `mapstructure:"gid"`
}

func SetDefaults() {
	viper.SetDefault("listen", ":8880")
	viper.SetDefault("listen_mode", "plain")
	viper.SetDefault("append_only", false)
	viper.SetDefault("log_level", "info")
	viper.SetDefault("tailscale.hostname", "restic-server")
	viper.SetDefault("tailscale.state_dir", "./ts-state")
	viper.SetDefault("tailscale.interactive_login", false)
	viper.SetDefault("storage.backend", "filesystem")
	viper.SetDefault("storage.path", "./restic_data")
	viper.SetDefault("storage.max_memory_bytes", 104857600) // 100MB
	viper.SetDefault("shutdown_timeout", 30)
	viper.SetDefault("max_request_body_size", "256MB")
	viper.SetDefault("storage.smb.port", 445)
	viper.SetDefault("storage.smb.domain", "WORKGROUP")
	viper.SetDefault("storage.nfs.uid", 65534)
	viper.SetDefault("storage.nfs.gid", 65534)
	viper.SetDefault("acl.identity_cache_size", 1000)
	viper.SetDefault("acl.verbose_denials", true)
	viper.SetDefault("metrics.enabled", true)
	viper.SetDefault("metrics.password", "")
	viper.SetDefault("metrics.per_host_enabled", true)
	viper.SetDefault("metrics.acl_enabled", false)
	viper.SetDefault("stats.enabled", false)
	viper.SetDefault("stats.db_path", "./stats.db")
	viper.SetDefault("ui.enabled", false)
}

// bindEnv makes viper look up every config key in the environment. On its own
// it does so only for keys with a default or a value in the config file.
//
// It returns the sections as empty maps. An empty section in the file ("ui:")
// has to become one, viper drops values from the environment below it.
func bindEnv(t reflect.Type, prefix string) (map[string]any, error) {
	sections := map[string]any{}
	for i := range t.NumField() {
		f := t.Field(i)
		ft := f.Type
		if ft.Kind() == reflect.Pointer {
			ft = ft.Elem()
		}
		tag := f.Tag.Get("mapstructure")
		if ft.Kind() != reflect.Struct {
			viper.BindEnv(prefix + tag)
			continue
		}
		if v := viper.Get(prefix + tag); v != nil && reflect.TypeOf(v).Kind() != reflect.Map {
			return nil, fmt.Errorf("%s must be a section with options, not %v", prefix+tag, v)
		}
		sub, err := bindEnv(ft, prefix+tag+".")
		if err != nil {
			return nil, err
		}
		sections[tag] = sub
	}
	return sections, nil
}

func Load(envLenient bool) (*Config, error) {
	// Before anything else adds keys. The second check finds an empty "acl:".
	aclInFile := viper.InConfig("acl") || slices.Contains(viper.AllKeys(), "acl")

	SetDefaults()
	sections, err := bindEnv(reflect.TypeFor[Config](), "")
	if err != nil {
		return nil, err
	}
	if err := viper.MergeConfigMap(sections); err != nil {
		return nil, err
	}

	var cfg Config
	// Exact: a misspelled key must not silently drop a setting.
	if err := viper.UnmarshalExact(&cfg); err != nil {
		return nil, fmt.Errorf("unmarshalling config: %w", err)
	}

	// Viper allocates the ACL struct even when no acl: block is present,
	// because acl.identity_cache_size and acl.verbose_denials have defaults.
	// Normalize to nil if none of the fields without a default are set. A
	// block in the file always counts, validation rejects an incomplete one.
	if !aclInFile && cfg.ACL != nil && cfg.ACL.DefaultRole == "" && len(cfg.ACL.Rules) == 0 && len(cfg.ACL.TrustedProxies) == 0 && cfg.ACL.DNSServer == "" && cfg.ACL.RDNSCacheTTL == 0 {
		cfg.ACL = nil
	}

	// Resolve ${VAR_NAME} placeholders in all string fields.
	if err := ResolveEnvVars(&cfg, envLenient); err != nil {
		return nil, fmt.Errorf("resolving env vars: %w", err)
	}

	// Load ACL from separate file if configured.
	if cfg.ACLFile != "" {
		if cfg.ACL != nil {
			return nil, fmt.Errorf("both acl_file and inline acl specified; use one or the other")
		}
		aclCfg, err := loadACLFile(cfg.ACLFile, envLenient)
		if err != nil {
			return nil, fmt.Errorf("loading acl file %q: %w", cfg.ACLFile, err)
		}
		cfg.ACL = aclCfg
	}

	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("validating config: %w", err)
	}

	return &cfg, nil
}

func loadACLFile(path string, envLenient bool) (*ACLConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	var aclCfg ACLConfig
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&aclCfg); err != nil {
		return nil, fmt.Errorf("parsing YAML: %w", err)
	}

	if err := ResolveEnvVars(&aclCfg, envLenient); err != nil {
		return nil, err
	}

	if err := aclCfg.Validate(); err != nil {
		return nil, err
	}

	return &aclCfg, nil
}

type ValidationError struct {
	Field string
	Value string
}

func (e *ValidationError) Error() string {
	return fmt.Sprintf("invalid value %q for %s", e.Value, e.Field)
}

func (c *Config) Validate() error {
	switch c.ListenMode {
	case "plain", "tailscale":
	default:
		return fmt.Errorf("invalid listen_mode %q: must be \"plain\" or \"tailscale\"", c.ListenMode)
	}

	if c.ShutdownTimeout <= 0 {
		return fmt.Errorf("shutdown_timeout must be a positive integer (got %d)", c.ShutdownTimeout)
	}

	switch c.Storage.Backend {
	case "filesystem", "s3", "memory", "webdav", "rclone", "smb", "nfs":
	default:
		return fmt.Errorf("invalid storage.backend %q: must be \"filesystem\", \"s3\", \"memory\", \"webdav\", \"rclone\", \"smb\", or \"nfs\"", c.Storage.Backend)
	}

	if c.Storage.Backend == "filesystem" && c.Storage.Path == "" {
		return fmt.Errorf("storage.path is required for filesystem backend")
	}

	if c.Storage.Backend == "s3" && c.Storage.S3.Bucket == "" {
		return fmt.Errorf("storage.s3.bucket is required for s3 backend")
	}

	if c.Storage.Backend == "s3" && c.Storage.S3.Endpoint != "" {
		if !strings.HasPrefix(c.Storage.S3.Endpoint, "http://") && !strings.HasPrefix(c.Storage.S3.Endpoint, "https://") {
			return fmt.Errorf("storage.s3.endpoint %q must include a scheme (http:// or https://)", c.Storage.S3.Endpoint)
		}
	}

	if c.Storage.Backend == "memory" && c.Storage.MaxMemoryBytes <= 0 {
		return fmt.Errorf("storage.max_memory_bytes must be positive for memory backend")
	}

	if c.Storage.Backend == "webdav" && c.Storage.WebDAV.Endpoint == "" {
		return fmt.Errorf("storage.webdav.endpoint is required for webdav backend")
	}

	if c.Storage.Backend == "webdav" && c.Storage.WebDAV.Endpoint != "" {
		if !strings.HasPrefix(c.Storage.WebDAV.Endpoint, "http://") && !strings.HasPrefix(c.Storage.WebDAV.Endpoint, "https://") {
			return fmt.Errorf("storage.webdav.endpoint %q must include a scheme (http:// or https://)", c.Storage.WebDAV.Endpoint)
		}
	}

	if c.Storage.Backend == "rclone" && c.Storage.Rclone.Endpoint == "" {
		return fmt.Errorf("storage.rclone.endpoint is required for rclone backend")
	}

	if c.Storage.Backend == "rclone" && c.Storage.Rclone.Endpoint != "" {
		if !strings.HasPrefix(c.Storage.Rclone.Endpoint, "http://") && !strings.HasPrefix(c.Storage.Rclone.Endpoint, "https://") {
			return fmt.Errorf("storage.rclone.endpoint %q must include a scheme (http:// or https://)", c.Storage.Rclone.Endpoint)
		}
	}

	if c.Storage.Backend == "smb" {
		if c.Storage.SMB.Server == "" {
			return fmt.Errorf("storage.smb.server is required for smb backend")
		}
		if c.Storage.SMB.Share == "" {
			return fmt.Errorf("storage.smb.share is required for smb backend")
		}
		if c.Storage.SMB.Port <= 0 || c.Storage.SMB.Port > 65535 {
			return fmt.Errorf("storage.smb.port must be between 1 and 65535 (got %d)", c.Storage.SMB.Port)
		}
	}

	if c.Storage.Backend == "nfs" {
		if c.Storage.NFS.Server == "" {
			return fmt.Errorf("storage.nfs.server is required for nfs backend")
		}
		if c.Storage.NFS.Export == "" {
			return fmt.Errorf("storage.nfs.export is required for nfs backend")
		}
	}

	if _, err := c.MaxRequestBodyBytes(); err != nil {
		return err
	}

	if c.ACL != nil {
		if err := c.ACL.Validate(); err != nil {
			return err
		}
	}

	return nil
}

// ValidateForServe rejects protection that is only half configured. The init
// command does not check it: a password may exist only in serve's environment.
func (c *Config) ValidateForServe() error {
	if c.Metrics.Enabled && c.Metrics.ACLEnabled && c.ACL == nil {
		return errors.New("metrics.acl_enabled needs an ACL (acl or acl_file)")
	}
	if c.UI.Enabled && (c.UI.Auth.Username == "") != (c.UI.Auth.Password == "") {
		return errors.New("ui.auth needs both username and password, or neither for a web UI without login")
	}
	return nil
}

// MaxRequestBodyBytes parses max_request_body_size (e.g. "256MB", "1GiB") into
// bytes. An empty value disables the limit and returns 0.
func (c *Config) MaxRequestBodyBytes() (int64, error) {
	if c.MaxRequestBodySize == "" {
		return 0, nil
	}
	n, err := sizes.Parse(c.MaxRequestBodySize)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("invalid max_request_body_size %q: must be a positive size such as 256MB or 1GiB", c.MaxRequestBodySize)
	}
	return n, nil
}

// ValidateForInit checks the settings the init command depends on. It runs on
// a config loaded with lenient env substitution, so placeholders left in the
// Tailscale fields are rejected here.
func (c *Config) ValidateForInit() error {
	if c.ListenMode != "tailscale" {
		return fmt.Errorf("init is only needed for listen_mode: tailscale (configured: %q)", c.ListenMode)
	}
	if c.Tailscale.Hostname == "" || strings.Contains(c.Tailscale.Hostname, "${") {
		return fmt.Errorf("tailscale.hostname must be set (got %q)", c.Tailscale.Hostname)
	}
	if c.Tailscale.StateDir == "" || strings.Contains(c.Tailscale.StateDir, "${") {
		return fmt.Errorf("tailscale.state_dir must be set (got %q)", c.Tailscale.StateDir)
	}
	return nil
}

var validPermissions = map[string]bool{
	"deny": true, "read-only": true, "append-only": true, "full-access": true,
}

func (a *ACLConfig) Validate() error {
	if !validPermissions[a.DefaultRole] {
		return fmt.Errorf("acl.default_role %q must be deny, read-only, append-only, or full-access", a.DefaultRole)
	}
	for i, cidr := range a.TrustedProxies {
		ip, ipNet, err := net.ParseCIDR(cidr)
		if err != nil {
			return fmt.Errorf("acl.trusted_proxies[%d] %q is not a valid CIDR: %w", i, cidr, err)
		}
		if !ip.Equal(ipNet.IP) {
			return fmt.Errorf("acl.trusted_proxies[%d] %q is a single address with a network mask: use %q for the network, or /32 (IPv6: /128) for the address", i, cidr, ipNet)
		}
	}
	if a.DNSServer != "" {
		if _, _, err := net.SplitHostPort(a.DNSServer); err != nil {
			return fmt.Errorf("acl.dns_server %q must be in host:port format: %w", a.DNSServer, err)
		}
	}
	for i, r := range a.Rules {
		if len(r.Paths) == 0 {
			return fmt.Errorf("acl.rules[%d].paths must not be empty", i)
		}
		if len(r.Identities) == 0 {
			return fmt.Errorf("acl.rules[%d].identities must not be empty", i)
		}
		for _, p := range r.Paths {
			if err := middleware.CheckRulePath(p); err != nil {
				return fmt.Errorf("acl.rules[%d].paths: %q can never match: %w", i, p, err)
			}
		}
		for _, id := range r.Identities {
			if strings.TrimSpace(id) == "" {
				return fmt.Errorf("acl.rules[%d].identities must not contain an empty value", i)
			}
			if id != "*" && strings.Contains(id, "*") {
				return fmt.Errorf("acl.rules[%d].identities: %q can never match: \"*\" stands only for all clients, not for part of a name", i, id)
			}
			if _, _, err := net.ParseCIDR(id); err == nil {
				return fmt.Errorf("acl.rules[%d].identities: %q can never match: networks are not supported, only single addresses", i, id)
			}
		}
		if !validPermissions[r.Permission] {
			return fmt.Errorf("acl.rules[%d].permission %q must be deny, read-only, append-only, or full-access", i, r.Permission)
		}
	}
	return nil
}
