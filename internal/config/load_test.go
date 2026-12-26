package config

import (
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/spf13/pflag"
	"github.com/spf13/viper"
)

// Regression: ACL defaults (identity_cache_size, verbose_denials) made viper
// allocate an ACL struct even without an acl: block, so Load failed with
// "acl.default_role must be ..." and serve could not start without ACL.
func TestLoad_WithoutACLBlock_ACLDisabled(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)

	cfg, err := Load(false)
	if err != nil {
		t.Fatalf("Load without acl block: %v", err)
	}
	if cfg.ACL != nil {
		t.Fatalf("ACL should be nil without acl block, got %+v", cfg.ACL)
	}
}

func TestLoad_WithACLBlock_ACLEnabledWithDefaults(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)
	viper.Set("acl.default_role", "deny")

	cfg, err := Load(false)
	if err != nil {
		t.Fatalf("Load with acl block: %v", err)
	}
	if cfg.ACL == nil {
		t.Fatal("ACL should be enabled when acl.default_role is set")
	}
	if cfg.ACL.IdentityCacheSize != 1000 || !cfg.ACL.VerboseDenials {
		t.Fatalf("ACL defaults not applied: %+v", cfg.ACL)
	}
}

// loadYAML loads content the way the commands do, with RESTIC_* variables.
func loadYAML(t *testing.T, content string) (*Config, error) {
	t.Helper()
	readYAML(t, content)
	return Load(false)
}

func readYAML(t *testing.T, content string) {
	t.Helper()
	viper.Reset()
	t.Cleanup(viper.Reset)
	viper.SetEnvPrefix("RESTIC")
	viper.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	viper.SetConfigType("yaml")
	if err := viper.ReadConfig(strings.NewReader(content)); err != nil {
		t.Fatal(err)
	}
}

func TestLoad_Priority(t *testing.T) {
	t.Setenv("RESTIC_LOG_LEVEL", "warn")
	const file = "log_level: error"
	cfg, err := loadYAML(t, file)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.LogLevel != "warn" {
		t.Errorf("log level = %q, want the environment to beat the file", cfg.LogLevel)
	}

	flags := pflag.NewFlagSet("", pflag.ContinueOnError)
	flags.String("log-level", "info", "")
	if err := flags.Parse([]string{"--log-level=debug"}); err != nil {
		t.Fatal(err)
	}
	readYAML(t, file)
	if err := viper.BindPFlag("log_level", flags.Lookup("log-level")); err != nil {
		t.Fatal(err)
	}
	if cfg, err = Load(false); err != nil {
		t.Fatal(err)
	}
	if cfg.LogLevel != "debug" {
		t.Errorf("log level = %q, want the flag to beat the environment", cfg.LogLevel)
	}
}

func TestLoad_EveryKeyFromEnvironment(t *testing.T) {
	// Values that pass validation. Every other key gets a value by its type.
	values := map[string]string{
		"listen_mode":           "tailscale",
		"storage.backend":       "smb",
		"storage.smb.port":      "1445",
		"max_request_body_size": "1MB",
		"acl.default_role":      "deny",
		"acl.trusted_proxies":   "10.0.0.1/32,10.1.0.0/16",
		"acl.dns_server":        "10.0.0.1:53",
	}
	var keys []string
	var setEnv func(reflect.Type, string)
	setEnv = func(typ reflect.Type, prefix string) {
		for i := range typ.NumField() {
			f := typ.Field(i)
			key := prefix + f.Tag.Get("mapstructure")
			ft := f.Type
			if ft.Kind() == reflect.Pointer {
				ft = ft.Elem()
			}
			if ft.Kind() == reflect.Struct {
				setEnv(ft, key+".")
				continue
			}
			if key == "acl_file" || key == "acl.rules" {
				continue // acl_file excludes acl, rules need a file
			}
			if values[key] == "" {
				switch ft.Kind() {
				case reflect.Bool:
					values[key] = "true"
				case reflect.String, reflect.Slice:
					values[key] = "value-" + key
				default:
					values[key] = "7"
				}
			}
			keys = append(keys, key)
			t.Setenv("RESTIC_"+strings.ToUpper(strings.ReplaceAll(key, ".", "_")), values[key])
		}
	}
	setEnv(reflect.TypeFor[Config](), "")

	cfg, err := loadYAML(t, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range keys {
		v := reflect.ValueOf(*cfg)
		for _, part := range strings.Split(key, ".") {
			v = reflect.Indirect(v)
			v = v.FieldByIndex(fieldByKey(v.Type(), part))
		}
		got := fmt.Sprint(v.Interface())
		if v.Kind() == reflect.Slice {
			got = strings.Join(v.Interface().([]string), ",")
		}
		if got != values[key] {
			t.Errorf("%s = %q, want %q from the environment", key, got, values[key])
		}
	}
}

func fieldByKey(typ reflect.Type, key string) []int {
	for i := range typ.NumField() {
		if typ.Field(i).Tag.Get("mapstructure") == key {
			return []int{i}
		}
	}
	return nil
}

func TestLoad_ACLFileFromEnvironment(t *testing.T) {
	t.Setenv("RESTIC_ACL_FILE", writeACLFile(t, "default_role: deny"))
	cfg, err := loadYAML(t, "")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ACL == nil || cfg.ACL.DefaultRole != "deny" {
		t.Errorf("ACL = %+v, want the one from RESTIC_ACL_FILE", cfg.ACL)
	}
}

func TestLoad_SectionsKeepTheirValues(t *testing.T) {
	t.Setenv("RESTIC_ACL", "something else")
	t.Setenv("RESTIC_UI_AUTH", "something else")
	for range 20 { // viper reads the keys in random order
		cfg, err := loadYAML(t, "acl: {default_role: deny}\nui: {auth: {username: admin}}")
		if err != nil {
			t.Fatal(err)
		}
		if cfg.ACL == nil || cfg.UI.Auth.Username != "admin" {
			t.Fatalf("a variable named like a section hides it: ACL %v, UI %v", cfg.ACL, cfg.UI)
		}
	}

	t.Setenv("RESTIC_ACL_DEFAULT_ROLE", "deny")
	t.Setenv("RESTIC_UI_AUTH_USERNAME", "admin")
	t.Setenv("RESTIC_METRICS_PASSWORD", "secret")
	for range 20 {
		cfg, err := loadYAML(t, "acl:\nui:\nmetrics:\n")
		if err != nil {
			t.Fatal(err)
		}
		if cfg.ACL == nil || cfg.UI.Auth.Username != "admin" || cfg.Metrics.Password == "" {
			t.Fatalf("an empty section hides the environment: ACL %v, UI %v, metrics %v", cfg.ACL, cfg.UI, cfg.Metrics)
		}
	}
}

func TestLoad_RejectsWhatWouldBeIgnored(t *testing.T) {
	t.Setenv("EMPTY", "")
	for name, content := range map[string]string{
		"unknown top-level key": "append_onyl: true",
		"unknown nested key":    "ui: {auth: {user: admin}}",
		"unknown rule key":      "acl: {default_role: deny, rules: [{path: [/], paths: [/], identities: ['*'], permission: deny}]}",
		"unknown acl file key":  "acl_file: " + writeACLFile(t, "default_role: deny\nrule: []"),
		"empty variable":        "acl_file: ${EMPTY}",
		"proxy with host bits":  "acl: {default_role: deny, trusted_proxies: [10.0.0.1/8]}",
		"empty rule path":       "acl: {default_role: deny, rules: [{paths: [''], identities: ['*'], permission: deny}]}",
		"unmatchable rule path": "acl: {default_role: deny, rules: [{paths: [/a/../b], identities: ['*'], permission: deny}]}",
		"empty identity":        "acl: {default_role: deny, rules: [{paths: [/], identities: [''], permission: deny}]}",
		"wildcard in identity":  "acl: {default_role: deny, rules: [{paths: [/], identities: ['*.example.com'], permission: deny}]}",
		"value for a section":   "ui: true",
		"network as identity":   "acl: {default_role: deny, rules: [{paths: [/], identities: [10.0.0.0/8], permission: deny}]}",
		"acl without role":      "acl: {verbose_denials: false}",
		"acl without options":   "acl: {}",
		"empty acl":             "acl:",
		"acl and acl_file":      "acl:\nacl_file: " + writeACLFile(t, "default_role: deny"),
	} {
		if _, err := loadYAML(t, content); err == nil {
			t.Errorf("%s: want an error for %q", name, content)
		}
	}
}

func TestValidateForServe(t *testing.T) {
	aclFile := writeACLFile(t, "default_role: deny")
	for content, ok := range map[string]bool{
		"metrics: {acl_enabled: true}":                                  false,
		"metrics: {acl_enabled: true}\nacl: {default_role: deny}":       true,
		"metrics: {acl_enabled: true}\nacl_file: " + aclFile:            true,
		"metrics: {enabled: false, acl_enabled: true}":                  true,
		"ui: {enabled: true, auth: {password: value}}":                  false,
		"ui: {enabled: true, auth: {username: admin}}":                  false,
		"ui: {enabled: true, auth: {username: admin, password: value}}": true,
		"ui: {enabled: true}":                                           true,
		"ui: {auth: {username: admin}}":                                 true,
	} {
		cfg, err := loadYAML(t, content)
		if err != nil {
			t.Fatalf("%q: %v", content, err)
		}
		if err := cfg.ValidateForServe(); (err == nil) != ok {
			t.Errorf("%q: error = %v, want valid = %v", content, err, ok)
		}
	}
}

func TestLoad_ExampleConfig(t *testing.T) {
	example, err := os.ReadFile("../../config.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := loadYAML(t, string(example)); err != nil {
		t.Errorf("config.example.yaml: %v", err)
	}
}
