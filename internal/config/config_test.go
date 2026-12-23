package config

import (
	"bytes"
	"flag"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestNew(t *testing.T) {
	originalCommandLine, originalArgs := flag.CommandLine, os.Args
	t.Cleanup(func() {
		flag.CommandLine = originalCommandLine
		os.Args = originalArgs
	})

	tests := []struct {
		name         string
		args         []string
		envAddress   string
		envBaseURL   string
		envFilePath  string
		envDatabase  string
		envSecret    string
		wantAddress  string
		wantBaseURL  string
		wantFilePath string
		wantDatabase string
		wantSecret   string
	}{
		{name: "defaults", wantAddress: "localhost:8080", wantBaseURL: "http://localhost:8080", wantSecret: "secret_key"},
		{name: "flags", args: []string{"-a", "cli:8080", "-b", "http://cli:8080", "-f", "/tmp/cli-storage.json", "-d", "postgres://cli", "-k", "cli-secret"}, wantAddress: "cli:8080", wantBaseURL: "http://cli:8080", wantFilePath: "/tmp/cli-storage.json", wantDatabase: "postgres://cli", wantSecret: "cli-secret"},
		{name: "environment overrides flags", args: []string{"-a", "cli:8080", "-b", "http://cli:8080", "-f", "/tmp/cli-storage.json", "-d", "postgres://cli", "-k", "cli-secret"}, envAddress: "env:9090", envBaseURL: "http://env:9090", envFilePath: "/tmp/env-storage.json", envDatabase: "postgres://env", envSecret: "env-secret", wantAddress: "env:9090", wantBaseURL: "http://env:9090", wantFilePath: "/tmp/env-storage.json", wantDatabase: "postgres://env", wantSecret: "env-secret"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			isolateConfig(t, tt.args)
			t.Setenv("SERVER_ADDRESS", tt.envAddress)
			t.Setenv("BASE_URL", tt.envBaseURL)
			t.Setenv("FILE_STORAGE_PATH", tt.envFilePath)
			t.Setenv("DATABASE_DSN", tt.envDatabase)
			t.Setenv("SECRET_KEY", tt.envSecret)

			cfg, err := New()
			if err != nil {
				t.Fatal(err)
			}
			if cfg.Address != tt.wantAddress {
				t.Errorf("Address = %q, want %q", cfg.Address, tt.wantAddress)
			}
			if cfg.BasicShortenAddress != tt.wantBaseURL {
				t.Errorf("BasicShortenAddress = %q, want %q", cfg.BasicShortenAddress, tt.wantBaseURL)
			}
			if cfg.FilePath != tt.wantFilePath {
				t.Errorf("FilePath = %q, want %q", cfg.FilePath, tt.wantFilePath)
			}
			if cfg.DatabaseURL != tt.wantDatabase {
				t.Errorf("DatabaseURL = %q, want %q", cfg.DatabaseURL, tt.wantDatabase)
			}
			if cfg.SecretKey != tt.wantSecret {
				t.Errorf("SecretKey = %q, want %q", cfg.SecretKey, tt.wantSecret)
			}
		})
	}
}

func isolateConfig(t *testing.T, args []string) {
	t.Helper()
	originalFlags, originalArgs := flag.CommandLine, os.Args
	t.Cleanup(func() { flag.CommandLine, os.Args = originalFlags, originalArgs })
	flag.CommandLine = flag.NewFlagSet(t.Name(), flag.ContinueOnError)
	flag.CommandLine.SetOutput(io.Discard)
	os.Args = append([]string{"shortener"}, args...)
	for _, name := range []string{
		"SERVER_ADDRESS", "BASE_URL", "FILE_STORAGE_PATH", "DATABASE_DSN", "SECRET_KEY",
		"MAX_SHORTEN_ATTEMPTS", "DELETE_BATCH_CONCURRENCY", "DELETE_BATCH_SIZE",
		"DELETION_TIMEOUT", "AUDIT_FILE", "AUDIT_URL", "ENABLE_HTTPS", "CONFIG",
		"TRUSTED_SUBNET", "TRUSTED_PROXY_SUBNET",
	} {
		t.Setenv(name, "")
	}
}

func TestHTTPSConfig(t *testing.T) {
	tests := []struct {
		name        string
		args        []string
		envHTTPS    string
		envBaseURL  string
		wantSecured bool
		wantBaseURL string
	}{
		{name: "default HTTP", wantBaseURL: "http://localhost:8080"},
		{name: "HTTPS flag", args: []string{"-s"}, wantSecured: true, wantBaseURL: "https://localhost:8080"},
		{name: "HTTPS environment", envHTTPS: "true", wantSecured: true, wantBaseURL: "https://localhost:8080"},
		{name: "environment disables HTTPS", args: []string{"-s"}, envHTTPS: "false", wantBaseURL: "http://localhost:8080"},
		{name: "explicit HTTP base URL", args: []string{"-s", "-b", "http://localhost:8080"}, wantSecured: true, wantBaseURL: "http://localhost:8080"},
		{name: "explicit empty base URL", args: []string{"-s", "-b", ""}, wantSecured: true},
		{name: "explicit HTTP base URL from environment", args: []string{"-s"}, envBaseURL: "http://localhost:8080", wantSecured: true, wantBaseURL: "http://localhost:8080"},
		{name: "environment overrides base URL flag", args: []string{"-s", "-b", "https://flag.example"}, envBaseURL: "http://localhost:8080", wantSecured: true, wantBaseURL: "http://localhost:8080"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			isolateConfig(t, tt.args)
			t.Setenv("ENABLE_HTTPS", tt.envHTTPS)
			t.Setenv("BASE_URL", tt.envBaseURL)

			cfg, err := New()
			require.NoError(t, err)
			require.Equal(t, tt.wantSecured, cfg.EnableHTTPS)
			require.Equal(t, tt.wantBaseURL, cfg.BasicShortenAddress)
		})
	}
}

func TestNumericConfig(t *testing.T) {
	for _, field := range []struct {
		flag, env    string
		get          func(*Config) int
		defaultValue int
	}{
		{"-m", "MAX_SHORTEN_ATTEMPTS", func(c *Config) int { return c.MaxShortURLsAttempts }, 5},
		{"-dbc", "DELETE_BATCH_CONCURRENCY", func(c *Config) int { return c.DeleteBatchConcurrency }, 10},
		{"-db", "DELETE_BATCH_SIZE", func(c *Config) int { return c.DeleteBatchSize }, 100},
		{"-dt", "DELETION_TIMEOUT", func(c *Config) int { return c.DeletionTimeout }, 10},
	} {
		t.Run(field.env, func(t *testing.T) {
			t.Run("default", func(t *testing.T) {
				isolateConfig(t, nil)
				cfg, err := New()
				require.NoError(t, err)
				require.Equal(t, field.defaultValue, field.get(cfg))
			})
			t.Run("flag", func(t *testing.T) {
				isolateConfig(t, []string{field.flag, "3"})
				cfg, err := New()
				require.NoError(t, err)
				require.Equal(t, 3, field.get(cfg))
			})
			t.Run("environment overrides flag", func(t *testing.T) {
				isolateConfig(t, []string{field.flag, "3"})
				t.Setenv(field.env, "7")
				cfg, err := New()
				require.NoError(t, err)
				require.Equal(t, 7, field.get(cfg))
			})
			for _, value := range []string{"0", "-1", "invalid", "999999999999999999999999"} {
				t.Run("invalid environment "+value, func(t *testing.T) {
					isolateConfig(t, nil)
					t.Setenv(field.env, value)
					_, err := New()
					require.Error(t, err)
				})
			}
			for _, value := range []string{"0", "-1", "invalid", "999999999999999999999999"} {
				t.Run("invalid flag "+value, func(t *testing.T) {
					isolateConfig(t, []string{field.flag, value})
					_, err := New()
					require.Error(t, err)
				})
			}
		})
	}
	t.Run("duration overflow", func(t *testing.T) {
		isolateConfig(t, []string{"-dt", "9223372037"})
		_, err := New()
		require.Error(t, err)
	})
}

func TestAuditURLConfig(t *testing.T) {
	isolateConfig(t, []string{"--audit-url", "http://cli.example/audit"})
	t.Setenv("AUDIT_URL", "http://env.example/audit")

	cfg, err := New()

	require.NoError(t, err)
	require.Equal(t, "http://env.example/audit", cfg.AuditURL)
}

func TestConfigShortFlagCompatibility(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, path := range []string{"10", "settings.json", "999999999999999999999999.json"} {
		require.NoError(t, os.WriteFile(path, []byte(`{"delete_batch_concurrency": 3}`), 0600))
	}

	for _, tt := range []struct {
		name        string
		args        []string
		env         string
		want        int
		path        string
		replacement string
		wantError   string
	}{
		{name: "legacy value even when numeric file exists", args: []string{"-c", "10"}, want: 10, replacement: "-dbc 10"},
		{name: "legacy value in equals form", args: []string{"-c=7"}, want: 7, replacement: "-dbc 7"},
		{name: "legacy integer syntax", args: []string{"-c", "0x10"}, want: 16, replacement: "-dbc 16"},
		{name: "JSON path", args: []string{"-c", "settings.json"}, want: 3, path: "settings.json"},
		{name: "filename with a long numeric prefix", args: []string{"-c", "999999999999999999999999.json"}, want: 3, path: "999999999999999999999999.json"},
		{name: "numeric filename with long flag", args: []string{"-config", "10"}, want: 3, path: "10"},
		{name: "numeric filename with path prefix", args: []string{"-c", "./10"}, want: 3, path: "./10"},
		{name: "legacy value overrides JSON", args: []string{"-c", "7", "-config", "settings.json"}, want: 7, path: "settings.json", replacement: "-dbc 7"},
		{name: "new flag wins regardless of order", args: []string{"-dbc", "20", "-c", "7", "-config", "settings.json"}, want: 20, path: "settings.json", replacement: "-dbc 7"},
		{name: "environment overrides flags", args: []string{"-c", "7", "-dbc", "20"}, env: "30", want: 30, replacement: "-dbc 7"},
		{name: "legacy zero fails validation", args: []string{"-c", "0"}, wantError: "DELETE_BATCH_CONCURRENCY must be positive"},
		{name: "legacy negative fails validation", args: []string{"-c=-1"}, wantError: "DELETE_BATCH_CONCURRENCY must be positive"},
		{name: "legacy overflow fails validation", args: []string{"-c", "999999999999999999999999"}, wantError: "value out of range"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			isolateConfig(t, tt.args)
			t.Setenv("DELETE_BATCH_CONCURRENCY", tt.env)
			var output bytes.Buffer
			flag.CommandLine.SetOutput(&output)

			cfg, err := New()
			if tt.wantError != "" {
				require.ErrorContains(t, err, tt.wantError)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.want, cfg.DeleteBatchConcurrency)
			require.Equal(t, tt.path, cfg.ConfigFile)
			if tt.replacement != "" {
				require.Contains(t, output.String(), tt.replacement)
			} else {
				require.Empty(t, output.String())
			}
		})
	}
}

func TestConfigFile(t *testing.T) {
	path := writeConfig(t, `{
		"server_address": "localhost:9000",
		"base_url": "https://short.example",
		"file_storage_path": "/tmp/urls",
		"database_dsn": "postgres://db/urls",
		"secret_key": "test-key",
		"max_shorten_attempts": 7,
		"delete_batch_concurrency": 3,
		"delete_batch_size": 20,
		"deletion_timeout": 4,
		"audit_file": "/tmp/audit",
		"audit_url": "https://audit.example",
		"trusted_subnet": "192.0.2.0/24",
		"trusted_proxy_subnet": "198.51.100.10/32",
		"enable_https": true
	}`)
	want := &Config{
		Address: "localhost:9000", BasicShortenAddress: "https://short.example",
		FilePath: "/tmp/urls", DatabaseURL: "postgres://db/urls", SecretKey: "test-key",
		MaxShortURLsAttempts: 7, DeleteBatchConcurrency: 3, DeleteBatchSize: 20, DeletionTimeout: 4,
		AuditFile: "/tmp/audit", AuditURL: "https://audit.example", EnableHTTPS: true, ConfigFile: path,
		TrustedSubnet: "192.0.2.0/24", TrustedProxySubnet: "198.51.100.10/32",
	}

	for _, source := range []string{"-c", "-config", "CONFIG"} {
		t.Run(source, func(t *testing.T) {
			if source == "CONFIG" {
				isolateConfig(t, []string{"-c", filepath.Join(t.TempDir(), "missing.json")})
				t.Setenv(source, path)
			} else {
				isolateConfig(t, []string{source, path})
			}
			cfg, err := New()
			require.NoError(t, err)
			require.Equal(t, want, cfg)
		})
	}
}

func TestTrustedSubnetSources(t *testing.T) {
	path := writeConfig(t, `{"trusted_subnet":"192.0.2.0/24","trusted_proxy_subnet":"192.0.2.10/32"}`)
	for _, tt := range []struct {
		name, env, proxyEnv, want, wantProxy string
	}{
		{"flag overrides file", "", "", "198.51.100.0/24", "198.51.100.10/32"},
		{"environment overrides flag", "203.0.113.0/24", "203.0.113.10/32", "203.0.113.0/24", "203.0.113.10/32"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			isolateConfig(t, []string{"-config", path, "-t", "198.51.100.0/24", "-trusted-proxy-subnet", "198.51.100.10/32"})
			t.Setenv("TRUSTED_SUBNET", tt.env)
			t.Setenv("TRUSTED_PROXY_SUBNET", tt.proxyEnv)
			cfg, err := New()
			require.NoError(t, err)
			require.Equal(t, tt.want, cfg.TrustedSubnet)
			require.Equal(t, tt.wantProxy, cfg.TrustedProxySubnet)
		})
	}
}

func TestConfigFileOverrides(t *testing.T) {
	path := writeConfig(t, `{
		"server_address": "file:9000",
		"base_url": "https://file.example",
		"database_dsn": "postgres://db/urls",
		"max_shorten_attempts": 0,
		"enable_https": true
	}`)
	isolateConfig(t, []string{"-c", path, "-a", "cli:9000", "-d=", "-m", "5", "-s=false"})
	t.Setenv("SERVER_ADDRESS", "env:9000")

	cfg, err := New()
	require.NoError(t, err)
	require.Equal(t, "env:9000", cfg.Address)
	require.Equal(t, "https://file.example", cfg.BasicShortenAddress)
	require.Empty(t, cfg.DatabaseURL)
	require.Equal(t, 5, cfg.MaxShortURLsAttempts)
	require.False(t, cfg.EnableHTTPS)
	require.Equal(t, 10, cfg.DeleteBatchConcurrency)
}

func TestConfigFileHTTPSBaseURL(t *testing.T) {
	for _, tt := range []struct {
		name, json, want string
	}{
		{"omitted", `{"enable_https": true}`, "https://localhost:8080"},
		{"explicit default HTTP address", `{"enable_https": true, "base_url": "http://localhost:8080"}`, "http://localhost:8080"},
		{"explicit empty address", `{"enable_https": true, "base_url": ""}`, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			isolateConfig(t, []string{"-c", writeConfig(t, tt.json)})
			cfg, err := New()
			require.NoError(t, err)
			require.Equal(t, tt.want, cfg.BasicShortenAddress)
		})
	}
}

func TestConfigFileErrors(t *testing.T) {
	t.Run("missing file", func(t *testing.T) {
		isolateConfig(t, []string{"-c", filepath.Join(t.TempDir(), "missing.json")})
		cfg, err := New()
		require.ErrorIs(t, err, os.ErrNotExist)
		require.Nil(t, cfg)
	})
	for _, tt := range []struct {
		name, json, wantError string
	}{
		{"invalid JSON", `{"server_address":`, "parse config file"},
		{"wrong type", `{"enable_https": "true"}`, "parse config file"},
		{"null instead of object", `null`, "expected JSON object"},
		{"invalid value", `{"delete_batch_size": 0}`, "DELETE_BATCH_SIZE must be positive"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			isolateConfig(t, []string{"-c", writeConfig(t, tt.json)})
			cfg, err := New()
			require.ErrorContains(t, err, tt.wantError)
			require.Nil(t, cfg)
		})
	}
}

func writeConfig(t *testing.T, data string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	require.NoError(t, os.WriteFile(path, []byte(data), 0600))
	return path
}
