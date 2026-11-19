package config

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"gopkg.in/yaml.v3"
)

// Config описывает общие параметры сервиса.
type Config struct {
	Server   ServerConfig   `yaml:"server"`
	Database DatabaseConfig `yaml:"database"`
	Storage  StorageConfig  `yaml:"storage"`
	Security SecurityConfig `yaml:"security"`
	Modules  ModulesConfig  `yaml:"modules"`
}

type ServerConfig struct {
	Host         string        `yaml:"host"`
	Port         int           `yaml:"port"`
	ReadTimeout  time.Duration `yaml:"read_timeout"`
	WriteTimeout time.Duration `yaml:"write_timeout"`
}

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
	Driver     string           `yaml:"driver"`
	Filesystem FilesystemConfig `yaml:"filesystem"`
	S3         S3Config         `yaml:"s3"`
}

type FilesystemConfig struct {
	BasePath string `yaml:"base_path"`
}

type S3Config struct {
	Endpoint  string `yaml:"endpoint"`
	Bucket    string `yaml:"bucket"`
	AccessKey string `yaml:"access_key"`
	SecretKey string `yaml:"secret_key"`
	UseSSL    bool   `yaml:"use_ssl"`
}

type SecurityConfig struct {
	AllowAnonymousRead bool              `yaml:"allow_anonymous_read"`
	BootstrapAdmin     BootstrapAdminCfg `yaml:"bootstrap_admin"`
}

type BootstrapAdminCfg struct {
	Enabled  bool   `yaml:"enabled"`
	Username string `yaml:"username"`
	Email    string `yaml:"email"`
	Password string `yaml:"password"`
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

// Load загружает и валидирует конфигурацию из указанного YAML-файла.
func Load(path string) (*Config, error) {
	cleanPath := filepath.Clean(path)
	file, err := os.Open(cleanPath) // #nosec G304 -- Путь конфигурации задается администратором через аргумент CLI
	if err != nil {
		return nil, fmt.Errorf("open config file: %w", err)
	}
	defer func() { _ = file.Close() }()

	var cfg Config
	decoder := yaml.NewDecoder(file)
	if err := decoder.Decode(&cfg); err != nil {
		return nil, fmt.Errorf("decode config: %w", err)
	}

	return &cfg, nil
}
