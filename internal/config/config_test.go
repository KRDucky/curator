package config

import (
	"fmt"
	"strings"
	"testing"
)

const pgURL = "postgres://curator:secret@db:5432/curator?sslmode=disable"

func env(m map[string]string) LookupFunc {
	return func(k string) (string, bool) { v, ok := m[k]; return v, ok }
}

func TestLoadDefaults(t *testing.T) {
	cfg, err := LoadFrom(env(map[string]string{"DATABASE_URL": pgURL}))
	if err != nil {
		t.Fatalf("LoadFrom: %v", err)
	}
	if cfg.Port != 5500 || cfg.Bind.String() != "0.0.0.0" || cfg.ConfigDir != "/config" || cfg.LogFormat != "text" || cfg.LogFormatSet {
		t.Errorf("unexpected defaults: %+v", cfg)
	}
	if cfg.Database.URL != pgURL {
		t.Errorf("database URL = %q", cfg.Database.URL)
	}
	if cfg.Addr() != "0.0.0.0:5500" {
		t.Errorf("Addr() = %q", cfg.Addr())
	}
}

func TestLoad(t *testing.T) {
	tests := []struct {
		name    string
		env     map[string]string
		check   func(t *testing.T, c Config)
		wantErr []string // substrings that must all appear
	}{
		{
			name: "redacted url hides the password",
			env:  map[string]string{"DATABASE_URL": pgURL},
			check: func(t *testing.T, c Config) {
				if got := c.Database.Redacted(); strings.Contains(got, "secret") || !strings.Contains(got, "db:5432") {
					t.Errorf("Redacted() = %q", got)
				}
			},
		},
		{
			name: "postgresql scheme, config dir, port, ipv6 bind and json logs",
			env: map[string]string{"DATABASE_URL": "postgresql://db/curator", "CURATOR_CONFIG_DIR": "/data/curator/",
				"CURATOR_PORT": "8080", "CURATOR_BIND": "::", "CURATOR_LOG_FORMAT": "JSON"},
			check: func(t *testing.T, c Config) {
				if c.Addr() != "[::]:8080" || c.LogFormat != "json" || !c.LogFormatSet || c.ConfigDir != "/data/curator" {
					t.Errorf("addr=%q log=%q dir=%q", c.Addr(), c.LogFormat, c.ConfigDir)
				}
			},
		},
		{name: "database url missing", env: nil, wantErr: []string{"DATABASE_URL is not set", "PostgreSQL"}},
		{name: "sqlite says why", env: map[string]string{"DATABASE_URL": "sqlite:///config/curator.db"}, wantErr: []string{"SQLite is not supported"}},
		{name: "unknown scheme", env: map[string]string{"DATABASE_URL": "mysql://x/y"}, wantErr: []string{"DATABASE_URL", "mysql", "not supported"}},
		{name: "no scheme hides password", env: map[string]string{"DATABASE_URL": "user:hunter2@db/curator"}, wantErr: []string{"no scheme"}},
		{name: "postgres without host", env: map[string]string{"DATABASE_URL": "postgres://"}, wantErr: []string{"no host"}},
		{name: "port not a number", env: map[string]string{"DATABASE_URL": pgURL, "CURATOR_PORT": "web"}, wantErr: []string{"CURATOR_PORT", "1 to 65535"}},
		{name: "port out of range", env: map[string]string{"DATABASE_URL": pgURL, "CURATOR_PORT": "70000"}, wantErr: []string{"CURATOR_PORT"}},
		{name: "bind not an ip", env: map[string]string{"DATABASE_URL": pgURL, "CURATOR_BIND": "localhost"}, wantErr: []string{"CURATOR_BIND", "IP address"}},
		{name: "relative config dir", env: map[string]string{"DATABASE_URL": pgURL, "CURATOR_CONFIG_DIR": "config"}, wantErr: []string{"absolute"}},
		{name: "set but empty", env: map[string]string{"DATABASE_URL": " "}, wantErr: []string{"DATABASE_URL is set but empty"}},
		{
			name:    "all problems reported at once",
			env:     map[string]string{"CURATOR_PORT": "0", "CURATOR_BIND": "x", "CURATOR_LOG_FORMAT": "xml"},
			wantErr: []string{"DATABASE_URL", "CURATOR_PORT", "CURATOR_BIND", "CURATOR_LOG_FORMAT"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := LoadFrom(env(tt.env))
			if len(tt.wantErr) > 0 {
				if err == nil {
					t.Fatalf("expected an error, got config %+v", cfg)
				}
				for _, s := range tt.wantErr {
					if !strings.Contains(err.Error(), s) {
						t.Errorf("error %q does not mention %q", err, s)
					}
				}
				if strings.Contains(err.Error(), "hunter2") {
					t.Errorf("error leaks a password: %q", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("LoadFrom: %v", err)
			}
			tt.check(t, cfg)
		})
	}
}

func TestRedactNeverShowsThePassword(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"postgres://app:secret@db:5432/curator", "postgres://app:xxxxx@db:5432/curator"},
		{"postgres://app:pa@ss@db:5432/curator", "postgres://app:xxxxx@db:5432/curator"},
		{"postgres://app@db/curator?sslmode=disable&password=secret", "postgres://app@db/curator?sslmode=disable&password=xxxxx"},
		{"postgres://app@db/curator?SSLPassword=secret", "postgres://app@db/curator?SSLPassword=xxxxx"},
		{"postgres://db/curator", "postgres://db/curator"},
		{"postgres:secret", "postgres:xxxxx"},
		{"host=db password=secret", "xxxxx"},
	} {
		got := redact(c.in)
		if got != c.want {
			t.Errorf("redact(%q) = %q, want %q", c.in, got, c.want)
		}
		if strings.Contains(got, "secret") || strings.Contains(got, "ss@") {
			t.Errorf("redact(%q) leaks the password: %q", c.in, got)
		}
	}
	if _, err := ParseDatabaseURL("postgres:secret"); err == nil || strings.Contains(err.Error(), "secret") {
		t.Errorf("parse error leaks the password: %v", err)
	}
}

func TestSecretOverrides(t *testing.T) {
	const val = "tok-123456-secret-value"
	cfg, err := LoadFrom(env(map[string]string{
		"DATABASE_URL":         pgURL,
		"CURATOR_TMDB_API_KEY": " " + val + " ",
		"CURATOR_TVDB_PIN":     "4321-pin",
	}))
	if err != nil {
		t.Fatalf("LoadFrom: %v", err)
	}
	if cfg.SecretOverrides["CURATOR_TMDB_API_KEY"] != val || cfg.SecretOverrides["CURATOR_TVDB_PIN"] != "4321-pin" {
		t.Fatalf("overrides = %d entries", len(cfg.SecretOverrides))
	}
	if _, ok := cfg.SecretOverrides["CURATOR_TVDB_API_KEY"]; ok {
		t.Error("an unset variable became an override")
	}
	for _, out := range []string{
		fmt.Sprintf("%v", cfg), fmt.Sprintf("%+v", cfg), fmt.Sprintf("%#v", cfg.SecretOverrides),
		fmt.Sprint(cfg.SecretOverrides), cfg.SecretOverrides.LogValue().String(),
	} {
		if strings.Contains(out, val) || strings.Contains(out, "4321") {
			t.Errorf("printing the config shows a secret: %s", out)
		}
	}
	if got := cfg.SecretOverrides.String(); got != "[CURATOR_TMDB_API_KEY CURATOR_TVDB_PIN]" {
		t.Errorf("String() = %q", got)
	}

	_, err = LoadFrom(env(map[string]string{"DATABASE_URL": pgURL, "CURATOR_TVDB_API_KEY": "  "}))
	if err == nil || !strings.Contains(err.Error(), "CURATOR_TVDB_API_KEY is set but empty") {
		t.Fatalf("empty override: %v", err)
	}
}

func TestTrustedProxies(t *testing.T) {
	for _, raw := range []string{"0.0.0.0/0", "fd00::1/64", "proxy", "10.1.0.1,", "fe80::1%eth0"} {
		if _, err := LoadFrom(env(map[string]string{"DATABASE_URL": pgURL, "CURATOR_TRUSTED_PROXIES": raw})); err == nil {
			t.Fatal(raw)
		}
	}
	cfg, err := LoadFrom(env(map[string]string{"DATABASE_URL": pgURL, "CURATOR_TRUSTED_PROXIES": "10.1.0.1, fd00::/64"}))
	if err != nil || len(cfg.TrustedProxies) != 2 || cfg.TrustedProxies[0].Bits() != 32 {
		t.Fatal(cfg.TrustedProxies, err)
	}
}
