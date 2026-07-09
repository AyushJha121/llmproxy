// Package config loads gateway configuration from an optional YAML file layered
// on top of built-in defaults, with ${ENV_VAR} expansion for secrets. With no
// config file present the gateway runs a mock provider and a seeded dev key, so
// it is demoable out of the box.
package config

import (
	"fmt"
	"os"
	"time"

	"gopkg.in/yaml.v3"
)

// DefaultDevKey is seeded when no API keys are configured, so the gateway is
// immediately usable in local development. It is logged with a warning.
const DefaultDevKey = "sk-llmproxy-dev"

// Duration is a time.Duration that unmarshals from human strings like "30s".
type Duration time.Duration

// UnmarshalYAML parses a duration string (e.g. "500ms", "30s", "2m").
func (d *Duration) UnmarshalYAML(value *yaml.Node) error {
	var s string
	if err := value.Decode(&s); err != nil {
		return err
	}
	parsed, err := time.ParseDuration(s)
	if err != nil {
		return fmt.Errorf("invalid duration %q: %w", s, err)
	}
	*d = Duration(parsed)
	return nil
}

// Std returns the value as a standard time.Duration.
func (d Duration) Std() time.Duration { return time.Duration(d) }

// Config is the fully-resolved gateway configuration.
type Config struct {
	Server    ServerConfig     `yaml:"server"`
	Database  DatabaseConfig   `yaml:"database"`
	Cache     CacheConfig      `yaml:"cache"`
	RateLimit RateLimitConfig  `yaml:"rate_limit"`
	Retry     RetryConfig      `yaml:"retry"`
	Providers []ProviderConfig `yaml:"providers"`
	Routes    []RouteConfig    `yaml:"routes"`
	Default   []string         `yaml:"default_providers"`
	APIKeys   []APIKeyConfig   `yaml:"api_keys"`

	// UsingDevKey is set when the seeded dev key was injected because no keys
	// were configured. Used to emit a startup warning.
	UsingDevKey bool `yaml:"-"`
}

type ServerConfig struct {
	Addr           string   `yaml:"addr"`
	RequestTimeout Duration `yaml:"request_timeout"`
}

type DatabaseConfig struct {
	// URL is a SQLite file path (default) or a postgres:// DSN.
	URL string `yaml:"url"`
}

type CacheConfig struct {
	Enabled bool     `yaml:"enabled"`
	TTL     Duration `yaml:"ttl"`
}

type RateLimitConfig struct {
	// DefaultRPM is applied to keys that don't set their own limit.
	DefaultRPM int `yaml:"default_rpm"`
	Burst      int `yaml:"burst"`
}

type RetryConfig struct {
	MaxAttempts int      `yaml:"max_attempts"`
	BaseBackoff Duration `yaml:"base_backoff"`
	MaxBackoff  Duration `yaml:"max_backoff"`
}

// ProviderConfig declares one upstream. Type selects the adapter; api_key
// supports ${ENV_VAR} expansion so secrets stay out of the file.
type ProviderConfig struct {
	Name    string   `yaml:"name"`
	Type    string   `yaml:"type"` // openai | anthropic | mock
	BaseURL string   `yaml:"base_url"`
	APIKey  string   `yaml:"api_key"`
	Timeout Duration `yaml:"timeout"`
}

// RouteConfig maps a model name (exact, or a "prefix-*" glob) to an ordered list
// of providers. The first is primary; the rest are failover targets.
type RouteConfig struct {
	Model     string   `yaml:"model"`
	Providers []string `yaml:"providers"`
}

// APIKeyConfig seeds a client API key into the store on startup.
type APIKeyConfig struct {
	Name string `yaml:"name"`
	Key  string `yaml:"key"`
	RPM  int    `yaml:"rpm"`
}

// Default returns a self-contained configuration that runs a mock provider and a
// seeded dev key with no external dependencies.
func Default() *Config {
	return &Config{
		Server:    ServerConfig{Addr: ":8080", RequestTimeout: Duration(120 * time.Second)},
		Database:  DatabaseConfig{URL: "llmproxy.db"},
		Cache:     CacheConfig{Enabled: true, TTL: Duration(60 * time.Second)},
		RateLimit: RateLimitConfig{DefaultRPM: 120, Burst: 20},
		Retry:     RetryConfig{MaxAttempts: 3, BaseBackoff: Duration(200 * time.Millisecond), MaxBackoff: Duration(5 * time.Second)},
		Providers: []ProviderConfig{{Name: "mock", Type: "mock"}},
		Default:   []string{"mock"},
	}
}

// Load reads configuration from path (if non-empty and present), layered on top
// of Default(). Environment variables in the file are expanded, and a few env
// overrides are honored. Missing required values are backfilled with defaults.
func Load(path string) (*Config, error) {
	cfg := Default()

	if path != "" {
		raw, err := os.ReadFile(path)
		if err != nil {
			if !os.IsNotExist(err) {
				return nil, fmt.Errorf("read config %q: %w", path, err)
			}
		} else {
			expanded := os.ExpandEnv(string(raw))
			// Reset slices so the file fully controls them when specified.
			cfg.Providers = nil
			cfg.Default = nil
			if err := yaml.Unmarshal([]byte(expanded), cfg); err != nil {
				return nil, fmt.Errorf("parse config %q: %w", path, err)
			}
		}
	}

	applyEnvOverrides(cfg)
	backfillDefaults(cfg)

	if err := cfg.validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

func applyEnvOverrides(cfg *Config) {
	if v := os.Getenv("LLMPROXY_ADDR"); v != "" {
		cfg.Server.Addr = v
	}
	if v := os.Getenv("DATABASE_URL"); v != "" {
		cfg.Database.URL = v
	}
}

func backfillDefaults(cfg *Config) {
	def := Default()
	if cfg.Server.Addr == "" {
		cfg.Server.Addr = def.Server.Addr
	}
	if cfg.Server.RequestTimeout == 0 {
		cfg.Server.RequestTimeout = def.Server.RequestTimeout
	}
	if cfg.Database.URL == "" {
		cfg.Database.URL = def.Database.URL
	}
	if cfg.Cache.TTL == 0 {
		cfg.Cache.TTL = def.Cache.TTL
	}
	if cfg.RateLimit.DefaultRPM == 0 {
		cfg.RateLimit.DefaultRPM = def.RateLimit.DefaultRPM
	}
	if cfg.RateLimit.Burst == 0 {
		cfg.RateLimit.Burst = def.RateLimit.Burst
	}
	if cfg.Retry.MaxAttempts == 0 {
		cfg.Retry.MaxAttempts = def.Retry.MaxAttempts
	}
	if cfg.Retry.BaseBackoff == 0 {
		cfg.Retry.BaseBackoff = def.Retry.BaseBackoff
	}
	if cfg.Retry.MaxBackoff == 0 {
		cfg.Retry.MaxBackoff = def.Retry.MaxBackoff
	}
	if len(cfg.Providers) == 0 {
		cfg.Providers = def.Providers
	}
	if len(cfg.Default) == 0 {
		// Fall back to the first configured provider.
		cfg.Default = []string{cfg.Providers[0].Name}
	}
	if len(cfg.APIKeys) == 0 {
		cfg.APIKeys = []APIKeyConfig{{Name: "dev", Key: DefaultDevKey, RPM: cfg.RateLimit.DefaultRPM}}
		cfg.UsingDevKey = true
	}
	for i := range cfg.APIKeys {
		if cfg.APIKeys[i].RPM == 0 {
			cfg.APIKeys[i].RPM = cfg.RateLimit.DefaultRPM
		}
	}
}

func (c *Config) validate() error {
	names := make(map[string]bool, len(c.Providers))
	for _, p := range c.Providers {
		if p.Name == "" {
			return fmt.Errorf("provider missing name")
		}
		if names[p.Name] {
			return fmt.Errorf("duplicate provider name %q", p.Name)
		}
		names[p.Name] = true
		switch p.Type {
		case "openai", "anthropic", "mock":
		default:
			return fmt.Errorf("provider %q has unknown type %q", p.Name, p.Type)
		}
	}
	for _, d := range c.Default {
		if !names[d] {
			return fmt.Errorf("default provider %q is not defined", d)
		}
	}
	for _, r := range c.Routes {
		for _, p := range r.Providers {
			if !names[p] {
				return fmt.Errorf("route %q references unknown provider %q", r.Model, p)
			}
		}
	}
	return nil
}
