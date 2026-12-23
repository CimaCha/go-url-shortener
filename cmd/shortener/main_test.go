package main

import (
	"bytes"
	"flag"
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

func TestPrintBuildInfo(t *testing.T) {
	previousVersion, previousDate, previousCommit := buildVersion, buildDate, buildCommit
	defer func() { buildVersion, buildDate, buildCommit = previousVersion, previousDate, previousCommit }()

	for _, tt := range []struct {
		name, version, date, commit, want string
	}{
		{"empty", "", "", "", "Build version: N/A\nBuild date: N/A\nBuild commit: N/A\n"},
		{"set", "1.2.3", "2026-11-12", "abc123", "Build version: 1.2.3\nBuild date: 2026-11-12\nBuild commit: abc123\n"},
		{"partial", "1.2.3", "", "abc123", "Build version: 1.2.3\nBuild date: N/A\nBuild commit: abc123\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			buildVersion, buildDate, buildCommit = tt.version, tt.date, tt.commit
			var output bytes.Buffer
			printBuildInfo(&output)
			if got := output.String(); got != tt.want {
				t.Errorf("printBuildInfo() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestHTTPSStartupOnOccupiedPort(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer listener.Close()

	originalFlags, originalArgs := flag.CommandLine, os.Args
	t.Cleanup(func() { flag.CommandLine, os.Args = originalFlags, originalArgs })
	flag.CommandLine = flag.NewFlagSet(t.Name(), flag.ContinueOnError)
	os.Args = []string{"shortener", "-s", "-a", listener.Addr().String()}
	for _, name := range []string{
		"SERVER_ADDRESS", "DATABASE_DSN", "FILE_STORAGE_PATH", "AUDIT_FILE", "AUDIT_URL",
		"MAX_SHORTEN_ATTEMPTS", "DELETE_BATCH_CONCURRENCY", "DELETE_BATCH_SIZE", "DELETION_TIMEOUT", "CONFIG",
		"TRUSTED_SUBNET", "TRUSTED_PROXY_SUBNET",
	} {
		t.Setenv(name, "")
	}
	t.Setenv("ENABLE_HTTPS", "true")
	homeDir := t.TempDir()
	t.Setenv("HOME", homeDir)
	t.Setenv("USERPROFILE", homeDir)
	for _, name := range []string{"cert.pem", "private.pem"} {
		require.NoError(t, os.WriteFile(filepath.Join(homeDir, name), []byte(name), 0600))
	}

	err = run(*zap.NewNop())
	var listenErr *net.OpError
	if assert.ErrorAs(t, err, &listenErr) {
		assert.Equal(t, "listen", listenErr.Op)
	}
	for _, name := range []string{"cert.pem", "private.pem"} {
		content, err := os.ReadFile(filepath.Join(homeDir, name))
		require.NoError(t, err)
		assert.True(t, bytes.Equal([]byte(name), content), "%s was overwritten", name)
	}
}
