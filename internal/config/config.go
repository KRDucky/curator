// Package config reads Curator's startup settings from the environment.
//
// Only what is needed before the database is open lives here. Everything a
// user configures is stored in the database and edited through forms.
package config

import (
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path"
	"strconv"
	"strings"
)

// Defaults. The container sets CURATOR_CONFIG_DIR=/config and mounts a volume
// there for tsnet state and logs. The database is PostgreSQL and has no
// default: DATABASE_URL must be set.
const (
	DefaultPort      = 5500 // 5000 is often taken on home servers
	DefaultBind      = "0.0.0.0"
	DefaultConfigDir = "/config"
	DefaultLogFormat = "text"
)

// Database is a parsed DATABASE_URL.
type Database struct {
	// URL is passed to the PostgreSQL driver unchanged.
	URL string
}

// Redacted returns the URL with any password hidden, for logs and errors.
func (d Database) Redacted() string { return redact(d.URL) }

// Config holds the settings read at startup.
type Config struct {
	Database  Database
	Port      int
	Bind      netip.Addr
	ConfigDir string
	LogFormat string // "text" or "json"
}

// Addr is the host:port the HTTP server listens on.
func (c Config) Addr() string {
	return netip.AddrPortFrom(c.Bind, uint16(c.Port)).String()
}

// Load reads the configuration from the process environment.
func Load() (Config, error) {
	return LoadFrom(os.LookupEnv)
}

// LookupFunc matches os.LookupEnv, so tests can supply their own environment.
type LookupFunc func(key string) (string, bool)

// LoadFrom reads the configuration through lookup. All problems are reported
// together, each naming the variable and what is wrong with it.
func LoadFrom(lookup LookupFunc) (Config, error) {
	var errs []error
	cfg := Config{Port: DefaultPort, ConfigDir: DefaultConfigDir, LogFormat: DefaultLogFormat}

	// get distinguishes "not set" (use the default) from "set but empty",
	// which is almost always a broken compose file and is reported.
	get := func(key string) (string, bool) {
		v, ok := lookup(key)
		if !ok {
			return "", false
		}
		v = strings.TrimSpace(v)
		if v == "" {
			errs = append(errs, fmt.Errorf("%s is set but empty; remove it to use the default or give it a value", key))
			return "", false
		}
		return v, true
	}

	if v, ok := get("DATABASE_URL"); ok {
		d, err := ParseDatabaseURL(v)
		if err != nil {
			errs = append(errs, fmt.Errorf("DATABASE_URL: %w", err))
		}
		cfg.Database = d
	} else if _, set := lookup("DATABASE_URL"); !set {
		errs = append(errs, errors.New("DATABASE_URL is not set; Curator needs PostgreSQL, e.g. postgres://curator:password@postgres:5432/curator"))
	}

	if v, ok := get("CURATOR_CONFIG_DIR"); ok {
		if !strings.HasPrefix(v, "/") {
			errs = append(errs, fmt.Errorf("CURATOR_CONFIG_DIR %q must be an absolute path", v))
		} else {
			cfg.ConfigDir = path.Clean(v)
		}
	}

	if v, ok := get("CURATOR_PORT"); ok {
		port, err := strconv.Atoi(v)
		if err != nil || port < 1 || port > 65535 {
			errs = append(errs, fmt.Errorf("CURATOR_PORT %q must be a whole number from 1 to 65535", v))
		} else {
			cfg.Port = port
		}
	}

	cfg.Bind = netip.MustParseAddr(DefaultBind)
	if v, ok := get("CURATOR_BIND"); ok {
		addr, err := netip.ParseAddr(v)
		if err != nil {
			errs = append(errs, fmt.Errorf("CURATOR_BIND %q must be an IP address such as 0.0.0.0, :: or 127.0.0.1", v))
		} else {
			cfg.Bind = addr
		}
	}

	if v, ok := get("CURATOR_LOG_FORMAT"); ok {
		switch v = strings.ToLower(v); v {
		case "text", "json":
			cfg.LogFormat = v
		default:
			errs = append(errs, fmt.Errorf("CURATOR_LOG_FORMAT %q must be text or json", v))
		}
	}

	if len(errs) > 0 {
		return Config{}, errors.Join(errs...)
	}
	return cfg, nil
}

// ParseDatabaseURL accepts postgres://… and postgresql://… URLs.
func ParseDatabaseURL(raw string) (Database, error) {
	scheme, rest, ok := strings.Cut(raw, "://")
	if !ok {
		return Database{}, fmt.Errorf("%q has no scheme; use postgres://user:password@host:5432/curator", redact(raw))
	}
	switch strings.ToLower(scheme) {
	case "postgres", "postgresql":
		if strings.TrimLeft(rest, "/") == "" {
			return Database{}, fmt.Errorf("%q has no host; use postgres://user:password@host:5432/curator", redact(raw))
		}
		return Database{URL: raw}, nil
	case "sqlite", "sqlite3":
		return Database{}, errors.New("SQLite is not supported; Curator needs PostgreSQL (postgres://user:password@host:5432/curator)")
	default:
		return Database{}, fmt.Errorf("scheme %q is not supported; use postgres://", scheme)
	}
}

// redact hides a password in a URL before it goes into a log or error.
func redact(raw string) string {
	scheme, rest, ok := strings.Cut(raw, "://")
	if !ok {
		if at := strings.LastIndex(raw, "@"); at >= 0 {
			return "…" + raw[at:]
		}
		return raw
	}
	userinfo, host, ok := strings.Cut(rest, "@")
	if !ok {
		return raw
	}
	user, _, hasPass := strings.Cut(userinfo, ":")
	if !hasPass {
		return raw
	}
	return scheme + "://" + user + ":xxxxx@" + host
}
