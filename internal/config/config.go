package config

import (
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/knadh/koanf/parsers/yaml"
	"github.com/knadh/koanf/providers/env"
	"github.com/knadh/koanf/providers/file"
	"github.com/knadh/koanf/v2"
)

// Config — корневая конфигурация приложения Artifact Registry.
type Config struct {
	Server   ServerConfig   `koanf:"server"`
	Database DatabaseConfig `koanf:"database"`
	Storage  StorageConfig  `koanf:"storage"`
	Security SecurityConfig `koanf:"security"`
	Outbound OutboundConfig `koanf:"outbound"`
	Logging  LoggingConfig  `koanf:"logging"`
}

type OutboundConfig struct {
	Timeout           time.Duration `koanf:"timeout"`
	DialTimeout       time.Duration `koanf:"dial_timeout"`
	AllowPrivateCIDRs []string      `koanf:"allow_private_cidrs"`
	AllowLoopback     bool          `koanf:"allow_loopback"`
	UserAgent         string        `koanf:"user_agent"`
}

type ServerConfig struct {
	Host              string        `koanf:"host"`
	Port              int           `koanf:"port"`
	BaseURL           string        `koanf:"base_url"`
	TrustedProxies    []string      `koanf:"trusted_proxies"`
	MetricsPublic     bool          `koanf:"metrics_public"`
	ReadHeaderTimeout time.Duration `koanf:"read_header_timeout"`
	IdleTimeout       time.Duration `koanf:"idle_timeout"`
	ShutdownTimeout   time.Duration `koanf:"shutdown_timeout"`
	TLS               TLSConfig     `koanf:"tls"`
	CORS              CORSConfig    `koanf:"cors"`
}

type TLSConfig struct {
	Enabled  bool   `koanf:"enabled"`
	CertFile string `koanf:"cert_file"`
	KeyFile  string `koanf:"key_file"`
}

type CORSConfig struct {
	Enabled          bool     `koanf:"enabled"`
	AllowedOrigins   []string `koanf:"allowed_origins"`
	AllowedMethods   []string `koanf:"allowed_methods"`
	AllowedHeaders   []string `koanf:"allowed_headers"`
	AllowCredentials bool     `koanf:"allow_credentials"`
}

type DatabaseConfig struct {
	DSN             string        `koanf:"dsn"`
	MaxConns        int32         `koanf:"max_conns"`
	MinConns        int32         `koanf:"min_conns"`
	MaxConnLifetime time.Duration `koanf:"max_conn_lifetime"`
	MaxConnIdleTime time.Duration `koanf:"max_conn_idle_time"`
}

type StorageConfig struct {
	DataDir              string `koanf:"data_dir"`
	DefaultBlobStoreName string `koanf:"default_blobstore_name"`
	DefaultBlobStorePath string `koanf:"default_blobstore_path"`
	FsyncWrites          bool   `koanf:"fsync_writes"`
}

type SecurityConfig struct {
	MasterKey               string        `koanf:"master_key"`
	JWTSecret               string        `koanf:"jwt_secret"`
	SessionTTL              time.Duration `koanf:"session_ttl"`
	CookieName              string        `koanf:"cookie_name"`
	CookieSecure            bool          `koanf:"cookie_secure"`
	CSRFEnabled             bool          `koanf:"csrf_enabled"`
	AllowAnonymousByDefault bool          `koanf:"allow_anonymous_by_default"`
	PasswordMinLength       int           `koanf:"password_min_length"`
}

type LoggingConfig struct {
	Level  string `koanf:"level"`
	Format string `koanf:"format"`
	File   string `koanf:"file"`
}

// Default возвращает конфигурацию по умолчанию.
func Default() *Config {
	return &Config{
		Server: ServerConfig{
			Host:              "0.0.0.0",
			Port:              8081,
			BaseURL:           "http://localhost:8081",
			TrustedProxies:    []string{"127.0.0.1/32", "::1/128"},
			MetricsPublic:     false,
			ReadHeaderTimeout: 15 * time.Second,
			IdleTimeout:       120 * time.Second,
			ShutdownTimeout:   30 * time.Second,
			CORS: CORSConfig{
				Enabled:          true,
				AllowedOrigins:   []string{"http://localhost:5173", "http://localhost:8081"},
				AllowedMethods:   []string{"GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS"},
				AllowedHeaders:   []string{"Accept", "Authorization", "Content-Type", "X-CSRF-Token", "X-NuGet-ApiKey"},
				AllowCredentials: true,
			},
		},
		Database: DatabaseConfig{
			DSN:             "postgres://registry:registry_dev_password@127.0.0.1:5432/artifact_registry?sslmode=disable",
			MaxConns:        25,
			MinConns:        2,
			MaxConnLifetime: 30 * time.Minute,
			MaxConnIdleTime: 5 * time.Minute,
		},
		Storage: StorageConfig{
			DataDir:              "./data",
			DefaultBlobStoreName: "default",
			DefaultBlobStorePath: "./data/blobs/default",
			FsyncWrites:          false,
		},
		Security: SecurityConfig{
			SessionTTL:              30 * time.Minute,
			CookieName:              "AR_SESSION",
			CookieSecure:            false,
			CSRFEnabled:             true,
			AllowAnonymousByDefault: false,
			PasswordMinLength:       8,
		},
		Outbound: OutboundConfig{
			Timeout:     60 * time.Second,
			DialTimeout: 15 * time.Second,
			UserAgent:   "Artifact-Registry/1.1.10-2",
		},
		Logging: LoggingConfig{
			Level:  "info",
			Format: "text",
		},
	}
}

// Load загружает конфигурацию по приоритету: Defaults -> YAML -> ENV (AR_*).
// Для вложенных ключей в ENV используется двойное подчёркивание, например AR_DATABASE__DSN или AR_SERVER__PORT.
func Load(configPath string) (*Config, error) {
	cfg := Default()
	k := koanf.New(".")

	if configPath != "" {
		if _, err := os.Stat(configPath); err != nil {
			return nil, fmt.Errorf("config file %q not accessible: %w", configPath, err)
		}
		if err := k.Load(file.Provider(configPath), yaml.Parser()); err != nil {
			return nil, fmt.Errorf("load yaml config %q: %w", configPath, err)
		}
	}

	// Переопределения из переменных окружения с префиксом AR_
	if err := k.Load(env.Provider("AR_", ".", func(s string) string {
		trimmed := strings.TrimPrefix(s, "AR_")
		return strings.ToLower(strings.ReplaceAll(trimmed, "__", "."))
	}), nil); err != nil {
		return nil, fmt.Errorf("load env config: %w", err)
	}

	if err := k.Unmarshal("", cfg); err != nil {
		return nil, fmt.Errorf("unmarshal config: %w", err)
	}

	if err := cfg.Validate(); err != nil {
		return nil, err
	}

	return cfg, nil
}

// Validate проверяет корректность обязательных полей конфигурации.
func (c *Config) Validate() error {
	if c.Server.Port < 1 || c.Server.Port > 65535 {
		return fmt.Errorf("invalid server.port: %d", c.Server.Port)
	}
	if c.Server.TLS.Enabled && (c.Server.TLS.CertFile == "" || c.Server.TLS.KeyFile == "") {
		return fmt.Errorf("server.tls.cert_file and server.tls.key_file are required when TLS is enabled")
	}
	if strings.TrimSpace(c.Database.DSN) == "" {
		return fmt.Errorf("database.dsn is required")
	}
	if strings.TrimSpace(c.Storage.DataDir) == "" {
		return fmt.Errorf("storage.data_dir is required")
	}
	if c.Storage.DefaultBlobStoreName == "" {
		c.Storage.DefaultBlobStoreName = "default"
	}
	if c.Storage.DefaultBlobStorePath == "" {
		c.Storage.DefaultBlobStorePath = filepath.Join(c.Storage.DataDir, "blobs", c.Storage.DefaultBlobStoreName)
	}
	if c.Security.SessionTTL <= 0 {
		c.Security.SessionTTL = 30 * time.Minute
	}
	if c.Security.PasswordMinLength < 6 {
		c.Security.PasswordMinLength = 6
	}
	if s := strings.TrimSpace(c.Security.JWTSecret); s != "" && len(s) < 32 {
		return fmt.Errorf("security.jwt_secret must be at least 32 characters long when explicitly set")
	}
	for _, raw := range c.Server.TrustedProxies {
		s := strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		if _, err := netip.ParsePrefix(s); err != nil {
			if _, ipErr := netip.ParseAddr(s); ipErr != nil {
				return fmt.Errorf("invalid server.trusted_proxies entry %q", raw)
			}
		}
	}
	return nil
}

// Addr возвращает адрес прослушивания вида host:port.
func (c *Config) Addr() string {
	return fmt.Sprintf("%s:%d", c.Server.Host, c.Server.Port)
}
