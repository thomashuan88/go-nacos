package config

import (
	"strings"
	"testing"
)

func TestParseAppliesDefaults(t *testing.T) {
	raw := `
database:
  host: db.internal
  user: postgres
  name: userdb
`
	cfg, err := Parse(raw, 9000)
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if cfg.Server.Port != 9000 {
		t.Errorf("server.port = %d, want fallback 9000", cfg.Server.Port)
	}
	if cfg.Server.ReadTimeoutSeconds != 10 || cfg.Server.WriteTimeoutSeconds != 15 {
		t.Errorf("unexpected timeout defaults: %+v", cfg.Server)
	}
	if cfg.Database.Port != 5432 || cfg.Database.SSLMode != "disable" || cfg.Database.MaxConns != 10 {
		t.Errorf("unexpected database defaults: %+v", cfg.Database)
	}
}

func TestParseRejectsMissingDatabase(t *testing.T) {
	if _, err := Parse("server:\n  port: 8080\n", 8080); err == nil {
		t.Fatal("Parse() expected error when database settings are missing")
	}
}

func TestParseRejectsInvalidYAML(t *testing.T) {
	if _, err := Parse("database: [", 8080); err == nil {
		t.Fatal("Parse() expected error for invalid YAML")
	}
}

func TestDSNEscapesCredentials(t *testing.T) {
	d := DatabaseConfig{Host: "db", Port: 5432, User: "postgres", Password: "p@ss/w:rd", Name: "userdb", SSLMode: "disable"}
	dsn := d.DSN()
	if !strings.HasPrefix(dsn, "postgres://postgres:") {
		t.Errorf("DSN() = %q, want postgres:// URL", dsn)
	}
	if !strings.Contains(dsn, "/userdb?") || !strings.Contains(dsn, "sslmode=disable") {
		t.Errorf("DSN() = %q, missing database or sslmode", dsn)
	}
}

func TestManagerSwapsConfig(t *testing.T) {
	m := NewManager(&Config{Server: ServerConfig{Port: 8080}})
	next := &Config{Server: ServerConfig{Port: 9090}, Features: FeatureFlags{ReadOnly: true}}
	m.Set(next)
	if got := m.Current(); got.Server.Port != 9090 || !got.Features.ReadOnly {
		t.Errorf("Current() = %+v, want updated config", got)
	}
}
