package config

import (
	"encoding/json"
	"flag"
	"fmt"
	"math"
	"math/big"
	"os"
	"strconv"
	"time"

	"github.com/caarlos0/env/v11"
)

// Config holds server settings from JSON, command-line flags, and environment variables.
type Config struct {
	Address                string `env:"SERVER_ADDRESS" json:"server_address,omitempty"`
	BasicShortenAddress    string `env:"BASE_URL" json:"base_url,omitempty"`
	FilePath               string `env:"FILE_STORAGE_PATH" json:"file_storage_path,omitempty"`
	DatabaseURL            string `env:"DATABASE_DSN" json:"database_dsn,omitempty"`
	SecretKey              string `env:"SECRET_KEY" json:"secret_key,omitempty"`
	MaxShortURLsAttempts   int    `env:"MAX_SHORTEN_ATTEMPTS" json:"max_shorten_attempts,omitempty"`
	DeleteBatchConcurrency int    `env:"DELETE_BATCH_CONCURRENCY" json:"delete_batch_concurrency,omitempty"`
	DeleteBatchSize        int    `env:"DELETE_BATCH_SIZE" json:"delete_batch_size,omitempty"`
	DeletionTimeout        int    `env:"DELETION_TIMEOUT" json:"deletion_timeout,omitempty"`
	AuditFile              string `env:"AUDIT_FILE" json:"audit_file,omitempty"`
	AuditURL               string `env:"AUDIT_URL" json:"audit_url,omitempty"`
	EnableHTTPS            bool   `env:"ENABLE_HTTPS" json:"enable_https,omitempty"`
	ConfigFile             string `json:"-"`
	TrustedSubnet          string `env:"TRUSTED_SUBNET" json:"trusted_subnet,omitempty"`
	TrustedProxySubnet     string `env:"TRUSTED_PROXY_SUBNET" json:"trusted_proxy_subnet,omitempty"`
}

// New parses configuration and rejects invalid batch and timeout settings.
func New() (*Config, error) {
	var config Config
	var configFile string
	var legacyConcurrency *int64
	flag.StringVar(&config.Address, "a", "localhost:8080", "address of service")
	flag.StringVar(&config.BasicShortenAddress, "b", "http://localhost:8080", "basic address for short url")
	flag.StringVar(&config.FilePath, "f", "", "path to the storage file")
	flag.StringVar(&config.DatabaseURL, "d", "", "database url")
	flag.StringVar(&config.SecretKey, "k", "secret_key", "secret key for jwt")
	flag.IntVar(&config.MaxShortURLsAttempts, "m", 5, "max attempts to generate unique short url")
	flag.IntVar(&config.DeleteBatchConcurrency, "dbc", 10, "delete batch concurrency")
	flag.IntVar(&config.DeleteBatchSize, "db", 100, "delete batch size")
	flag.IntVar(&config.DeletionTimeout, "dt", 10, "deletion timeout in seconds")
	flag.StringVar(&config.AuditFile, "audit-file", "", "path to the audit log file")
	flag.StringVar(&config.AuditURL, "audit-url", "", "url for audit log")
	flag.BoolVar(&config.EnableHTTPS, "s", false, "enable https in service")
	flag.StringVar(&configFile, "config", "", "path to config file")
	flag.StringVar(&config.TrustedSubnet, "t", "", "trusted stats client subnet in CIDR notation")
	flag.StringVar(&config.TrustedProxySubnet, "trusted-proxy-subnet", "", "trusted stats proxy subnet in CIDR notation")
	flag.Func("c", "config file path (use -config for numeric filenames); a legacy integer sets delete batch concurrency, use -dbc flag instead", func(value string) error {

		if _, numeric := new(big.Int).SetString(value, 0); !numeric {
			configFile = value
			return nil
		}
		concurrency, err := strconv.ParseInt(value, 0, strconv.IntSize)
		if err != nil {
			return err
		}
		legacyConcurrency = &concurrency
		return nil
	})

	defaults := config
	if err := flag.CommandLine.Parse(os.Args[1:]); err != nil {
		return nil, err
	}

	flagValues := make(map[string]string)
	flag.CommandLine.Visit(func(f *flag.Flag) {
		if f.Name != "c" && f.Name != "config" {
			flagValues[f.Name] = f.Value.String()
		}
	})
	_, baseURLFlagSet := flagValues["b"]

	path := os.Getenv("CONFIG")
	if path == "" {
		path = configFile
	}
	var baseURLFileSet bool
	if path != "" {
		config = defaults
		var err error
		baseURLFileSet, err = readConfigFile(path, &config)
		if err != nil {
			return nil, err
		}
		for name, value := range flagValues {
			if err := flag.CommandLine.Set(name, value); err != nil {
				return nil, err
			}
		}
	}
	config.ConfigFile = path

	if legacyConcurrency != nil {
		fmt.Fprintf(flag.CommandLine.Output(), "warning: numeric -c is deprecated; use -dbc %d instead\n", *legacyConcurrency)
		if _, set := flagValues["dbc"]; !set {
			config.DeleteBatchConcurrency = int(*legacyConcurrency)
		}
	}

	if err := env.Parse(&config); err != nil {
		return nil, err
	}

	if config.EnableHTTPS && !baseURLFileSet && !baseURLFlagSet && os.Getenv("BASE_URL") == "" {
		config.BasicShortenAddress = "https://localhost:8080"
	}

	for _, setting := range []struct {
		name  string
		value int
	}{
		{"MAX_SHORTEN_ATTEMPTS", config.MaxShortURLsAttempts},
		{"DELETE_BATCH_CONCURRENCY", config.DeleteBatchConcurrency},
		{"DELETE_BATCH_SIZE", config.DeleteBatchSize},
		{"DELETION_TIMEOUT", config.DeletionTimeout},
	} {
		if setting.value <= 0 {
			return nil, fmt.Errorf("%s must be positive", setting.name)
		}
	}
	if int64(config.DeletionTimeout) > math.MaxInt64/int64(time.Second) {
		return nil, fmt.Errorf("DELETION_TIMEOUT exceeds time.Duration range")
	}
	return &config, nil
}

func readConfigFile(path string, config *Config) (bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return false, fmt.Errorf("read config file %q: %w", path, err)
	}

	file := &struct {
		*Config
		BaseURL *string `json:"base_url"`
	}{Config: config}
	if err := json.Unmarshal(data, &file); err != nil {
		return false, fmt.Errorf("parse config file %q: %w", path, err)
	}
	if file == nil {
		return false, fmt.Errorf("parse config file %q: expected JSON object", path)
	}
	if file.BaseURL != nil {
		config.BasicShortenAddress = *file.BaseURL
	}
	return file.BaseURL != nil, nil
}
