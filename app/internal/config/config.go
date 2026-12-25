package config

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync/atomic"

	"gopkg.in/yaml.v3"
)

// Bootstrap holds the minimum settings required to reach Nacos before the
// application configuration has been fetched from it. Everything else
// (HTTP port, database credentials, feature flags) lives in Nacos.
type Bootstrap struct {
	NacosServer    string
	NacosNamespace string
	NacosGroup     string
	NacosDataID    string
	NacosUsername  string
	NacosPassword  string
	ServiceName    string
	ServiceGroup   string
	ClusterName    string
	PodIP          string
	Port           int
	LogLevel       string
}

// LoadBootstrap reads bootstrap settings from environment variables supplied
// by the Helm chart (downward API + values).
func LoadBootstrap() Bootstrap {
	return Bootstrap{
		NacosServer:    env("NACOS_SERVER", "nacos-cs.nacos.svc.cluster.local:8848"),
		NacosNamespace: env("NACOS_NAMESPACE", ""),
		NacosGroup:     env("NACOS_GROUP", "DEFAULT_GROUP"),
		NacosDataID:    env("NACOS_DATA_ID", "user-api.yaml"),
		NacosUsername:  env("NACOS_USERNAME", ""),
		NacosPassword:  env("NACOS_PASSWORD", ""),
		ServiceName:    env("NACOS_SERVICE_NAME", "user-api"),
		ServiceGroup:   env("NACOS_SERVICE_GROUP", "DEFAULT_GROUP"),
		ClusterName:    env("NACOS_CLUSTER_NAME", "DEFAULT"),
		PodIP:          env("POD_IP", ""),
		Port:           envInt("APP_PORT", 8080),
		LogLevel:       env("LOG_LEVEL", "info"),
	}
}

func env(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func envInt(key string, fallback int) int {
	v, err := strconv.Atoi(strings.TrimSpace(os.Getenv(key)))
	if err != nil || v <= 0 {
		return fallback
	}
	return v
}

// Config is the application configuration stored in Nacos under
// dataId=user-api.yaml, group=DEFAULT_GROUP.
type Config struct {
	Server   ServerConfig   `yaml:"server"`
	Database DatabaseConfig `yaml:"database"`
	Features FeatureFlags   `yaml:"features"`
}

type ServerConfig struct {
	Port                int `yaml:"port"`
	ReadTimeoutSeconds  int `yaml:"read_timeout_seconds"`
	WriteTimeoutSeconds int `yaml:"write_timeout_seconds"`
}

type DatabaseConfig struct {
	Host     string `yaml:"host"`
	Port     int    `yaml:"port"`
	User     string `yaml:"user"`
	Password string `yaml:"password"`
	Name     string `yaml:"name"`
	SSLMode  string `yaml:"sslmode"`
	MaxConns int32  `yaml:"max_conns"`
}

type FeatureFlags struct {
	// ReadOnly is a hot-reloadable flag (via Nacos config listener) that makes
	// the API reject write requests. Useful for demonstrating dynamic config.
	ReadOnly bool `yaml:"read_only"`
}

// DSN builds a PostgreSQL connection URL for pgx.
func (d DatabaseConfig) DSN() string {
	u := url.URL{
		Scheme: "postgres",
		User:   url.UserPassword(d.User, d.Password),
		Host:   net.JoinHostPort(d.Host, strconv.Itoa(d.Port)),
		Path:   d.Name,
	}
	q := u.Query()
	q.Set("sslmode", d.SSLMode)
	u.RawQuery = q.Encode()
	return u.String()
}

// Parse unmarshals the YAML fetched from Nacos and applies safe defaults.
func Parse(raw string, fallbackPort int) (*Config, error) {
	var c Config
	if err := yaml.Unmarshal([]byte(raw), &c); err != nil {
		return nil, fmt.Errorf("parse config yaml: %w", err)
	}
	if c.Server.Port <= 0 {
		c.Server.Port = fallbackPort
	}
	if c.Server.ReadTimeoutSeconds <= 0 {
		c.Server.ReadTimeoutSeconds = 10
	}
	if c.Server.WriteTimeoutSeconds <= 0 {
		c.Server.WriteTimeoutSeconds = 15
	}
	if c.Database.Port <= 0 {
		c.Database.Port = 5432
	}
	if c.Database.SSLMode == "" {
		c.Database.SSLMode = "disable"
	}
	if c.Database.MaxConns <= 0 {
		c.Database.MaxConns = 10
	}
	if c.Database.Host == "" || c.Database.Name == "" || c.Database.User == "" {
		return nil, errors.New("database.host, database.name and database.user are required")
	}
	return &c, nil
}

// Manager holds the currently active configuration. It is safe for concurrent
// use; Nacos config change callbacks swap the whole snapshot atomically.
type Manager struct {
	current atomic.Pointer[Config]
}

func NewManager(c *Config) *Manager {
	m := &Manager{}
	m.current.Store(c)
	return m
}

func (m *Manager) Current() *Config {
	return m.current.Load()
}

func (m *Manager) Set(c *Config) {
	m.current.Store(c)
}
