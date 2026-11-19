package config

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"gopkg.in/yaml.v3"
)

// Config описывает корневую конфигурацию сервиса Artifact Registry.
type Config struct {
	Server   ServerConfig   `yaml:"server"`
	Database DatabaseConfig `yaml:"database"`
	Storage  StorageConfig  `yaml:"storage"`
	Security SecurityConfig `yaml:"security"`
	Modules  ModulesConfig  `yaml:"modules"`
}

// ServerConfig содержит параметры встроенного HTTP-сервера.
type ServerConfig struct {
	Host         string        `yaml:"host"`
	Port         int           `yaml:"port"`
	ReadTimeout  time.Duration `yaml:"read_timeout"`
	WriteTimeout time.Duration `yaml:"write_timeout"`
}

// DatabaseConfig содержит параметры подключения к PostgreSQL.
type DatabaseConfig struct {
	Host         string `yaml:"host"`
	Port         int    `yaml:"port"`
	User         string `yaml:"user"`
	Password     string `yaml:"password"`
	DBName       string `yaml:"dbname"`
	SSLMode      string `yaml:"sslmode"`
	MaxOpenConns int    `yaml:"max_open_conns"`
	MaxIdleConns int    `yaml:"max_idle_conns"`
}

type StorageConfig struct {
	Driver        string               `yaml:"driver"`
	GCInterval    time.Duration        `yaml:"gc_interval"`
	GCGracePeriod time.Duration        `yaml:"gc_grace_period"`
	Filesystem    FilesystemStorageCfg `yaml:"filesystem"`
	S3            S3StorageCfg         `yaml:"s3"`
}

// FilesystemStorageCfg содержит настройки локального POSIX-хранилища.
type FilesystemStorageCfg struct {
	BasePath string `yaml:"base_path"`
}

// S3StorageCfg содержит настройки подключения к S3-совместимому хранилищу.
type S3StorageCfg struct {
	Endpoint  string `yaml:"endpoint"`
	AccessKey string `yaml:"access_key"`
	SecretKey string `yaml:"secret_key"`
	Bucket    string `yaml:"bucket"`
	UseSSL    bool   `yaml:"use_ssl"`
}

// SecurityConfig управляет политиками доступа, GPG-подписанием и первичной инициализацией администратора.
type SecurityConfig struct {
	AllowAnonymousRead bool              `yaml:"allow_anonymous_read"`
	GPGKeyPath         string            `yaml:"gpg_key_path"`
	BootstrapAdmin     BootstrapAdminCfg `yaml:"bootstrap_admin"`
}

// BootstrapAdminCfg задает учетные данные администратора по умолчанию при первом запуске.
type BootstrapAdminCfg struct {
	Enabled  bool   `yaml:"enabled"`
	Username string `yaml:"username"`
	Password string `yaml:"password"`
	Email    string `yaml:"email"`
}

// ModulesConfig управляет динамическим включением подключаемых форматов репозиториев.
type ModulesConfig struct {
	Docker bool `yaml:"docker"`
	NPM    bool `yaml:"npm"`
	PyPI   bool `yaml:"pypi"`
	NuGet  bool `yaml:"nuget"`
	Helm   bool `yaml:"helm"`
	Maven  bool `yaml:"maven"`
	APT    bool `yaml:"apt"`
	RPM    bool `yaml:"rpm"`
}

// Load читает YAML-файл конфигурации и заполняет отсутствующие параметры значениями по умолчанию.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path) // #nosec G304 -- Путь к файлу конфигурации передается администратором при запуске сервиса
	if err != nil {
		return nil, fmt.Errorf("read config file: %w", err)
	}

	var cfg Config
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parse yaml config: %w", err)
	}
	if cfg.Storage.GCInterval == 0 {
		cfg.Storage.GCInterval = 12 * time.Hour
	}
	if cfg.Storage.GCGracePeriod == 0 {
		cfg.Storage.GCGracePeriod = 24 * time.Hour
	}
	if cfg.Server.Host == "" {
		cfg.Server.Host = "127.0.0.1"
	}
	if cfg.Server.Port == 0 {
		cfg.Server.Port = 8080
	}
	if cfg.Server.ReadTimeout == 0 {
		cfg.Server.ReadTimeout = 30 * time.Second
	}
	if cfg.Server.WriteTimeout == 0 {
		cfg.Server.WriteTimeout = 5 * time.Minute
	}
	if cfg.Storage.Driver == "" {
		cfg.Storage.Driver = "filesystem"
	}
	if cfg.Storage.Filesystem.BasePath == "" {
		cfg.Storage.Filesystem.BasePath = "/var/lib/artifact-registry/blobs"
	}
	if cfg.Security.GPGKeyPath == "" {
		cfg.Security.GPGKeyPath = filepath.Join(cfg.Storage.Filesystem.BasePath, "keys", "repository-signing.asc")
	}

	return &cfg, nil
}
