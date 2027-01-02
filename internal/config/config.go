// Package config reads Curator's startup settings from the environment.
//
// Only what is needed before the database is open lives here. Everything a
// user configures is stored in the database and edited through forms.
package config

import (
	"errors"
	"fmt"
	"log/slog"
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
	TrustedProxies []netip.Prefix
	Database       Database
	Port           int
	Bind           netip.Addr
	ConfigDir      string
	LogFormat      string // "text" or "json"
	LogFormatSet   bool   // by CURATOR_LOG_FORMAT, which wins over the saved one
	// SecretOverrides holds provider keys set through the environment, by
	// variable name (see SecretEnvVars). They win over keys stored in the
	// database. Printing it shows only which variables are set.
	SecretOverrides SecretOverrides
}

// SecretEnvVars are the environment variables that can supply a secret
// instead of the stored value. The secrets package maps each to its name.
var SecretEnvVars = []string{"CURATOR_TMDB_API_KEY", "CURATOR_TVDB_API_KEY", "CURATOR_TVDB_PIN"}

// SecretOverrides maps an environment variable to its value. Its String and
// LogValue list only the variable names, so a value can't reach a log.
type SecretOverrides map[string]string

func (s SecretOverrides) String() string {
	names := make([]string, 0, len(s))
	for _, k := range SecretEnvVars {
		if _, ok := s[k]; ok {
			names = append(names, k)
		}
	}
	return "[" + strings.Join(names, " ") + "]"
}

// LogValue keeps values out of structured logs.
func (s SecretOverrides) LogValue() slog.Value { return slog.StringValue(s.String()) }

// GoString keeps values out of %#v.
func (s SecretOverrides) GoString() string { return s.String() }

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

	if v, ok := get("CURATOR_TRUSTED_PROXIES"); ok {
		for _, item := range strings.Split(v, ",") {
			p, ok := ParseProxy(item)
			if !ok {
				errs = append(errs, errors.New("CURATOR_TRUSTED_PROXIES needs comma-separated proxy IPs or network CIDRs"))
				break
			}
			cfg.TrustedProxies = append(cfg.TrustedProxies, p)
		}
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
			cfg.LogFormat, cfg.LogFormatSet = v, true
		default:
			errs = append(errs, fmt.Errorf("CURATOR_LOG_FORMAT %q must be text or json", v))
		}
	}

	for _, k := range SecretEnvVars {
		if v, ok := get(k); ok {
			if cfg.SecretOverrides == nil {
				cfg.SecretOverrides = SecretOverrides{}
			}
			cfg.SecretOverrides[k] = v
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

// redact hides passwords in a database URL before it goes into a log or
// error: the userinfo password (which may itself contain '@'), password and
// sslpassword query values, and anything after the scheme of a string that
// isn't a URL at all, since it could be a mistyped password.
func redact(raw string) string {
	scheme, rest, ok := strings.Cut(raw, "://")
	if !ok {
		if s, _, found := strings.Cut(raw, ":"); found && !strings.ContainsAny(s, " =@/") {
			return s + ":xxxxx"
		}
		return "xxxxx"
	}
	base, query, hasQuery := strings.Cut(rest, "?")
	// The host follows the last '@': a raw '@' in a password is common even
	// though it should be written %40.
	if at := strings.LastIndex(base, "@"); at >= 0 {
		if user, _, hasPass := strings.Cut(base[:at], ":"); hasPass {
			base = user + ":xxxxx" + base[at:]
		}
	}
	if !hasQuery {
		return scheme + "://" + base
	}
	params := strings.Split(query, "&")
	for i, p := range params {
		k, _, _ := strings.Cut(p, "=")
		switch strings.ToLower(k) {
		case "password", "sslpassword":
			params[i] = k + "=xxxxx"
		}
	}
	return scheme + "://" + base + "?" + strings.Join(params, "&")
}

// ParseProxy reads the IP address or network of a reverse proxy. All addresses
// at once, or a network with host bits, is refused.
func ParseProxy(raw string) (netip.Prefix, bool) {
	raw = strings.TrimSpace(raw)
	if ip, err := netip.ParseAddr(raw); err == nil && ip.Zone() == "" {
		ip = ip.Unmap()
		return netip.PrefixFrom(ip, ip.BitLen()), true
	}
	p, err := netip.ParsePrefix(raw)
	return p, err == nil && p.Bits() > 0 && !p.Addr().Is4In6() && p.Masked() == p
}
