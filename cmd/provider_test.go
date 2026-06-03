package cmd

import (
	"io"
	"os"
	"strings"
	"testing"
)

func keepProviderEnv(t *testing.T) func() {
	t.Helper()
	orig := map[string]string{
		"SAG_PROVIDER":            os.Getenv("SAG_PROVIDER"),
		"ELEVENLABS_API_KEY":      os.Getenv("ELEVENLABS_API_KEY"),
		"SAG_API_KEY":             os.Getenv("SAG_API_KEY"),
		"ELEVENLABS_API_KEY_FILE": os.Getenv("ELEVENLABS_API_KEY_FILE"),
		"SAG_API_KEY_FILE":        os.Getenv("SAG_API_KEY_FILE"),
	}
	return func() {
		for k, v := range orig {
			_ = os.Setenv(k, v)
		}
	}
}

func captureStderrProvider(t *testing.T) (restore func(), read func() string) {
	t.Helper()
	orig := os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	os.Stderr = w
	return func() {
			_ = w.Close()
			os.Stderr = orig
		}, func() string {
			_ = w.Close()
			b, _ := io.ReadAll(r)
			return string(b)
		}
}

func TestEnsureProviderReadyFallsBackToEdgeWithoutKey(t *testing.T) {
	defer keepProviderEnv(t)()
	cfg.Provider = ""
	cfg.APIKey = ""
	cfg.APIKeyFile = ""
	_ = os.Unsetenv("SAG_PROVIDER")
	_ = os.Unsetenv("ELEVENLABS_API_KEY")
	_ = os.Unsetenv("SAG_API_KEY")
	_ = os.Unsetenv("ELEVENLABS_API_KEY_FILE")
	_ = os.Unsetenv("SAG_API_KEY_FILE")

	restore, read := captureStderrProvider(t)
	defer restore()

	if err := ensureProviderReady(); err != nil {
		t.Fatalf("ensureProviderReady error: %v", err)
	}
	if got := currentProvider(); got != providerEdge {
		t.Fatalf("expected provider %q, got %q", providerEdge, got)
	}
	if out := read(); !strings.Contains(out, "falling back to the free Edge provider") {
		t.Fatalf("expected fallback warning, got %q", out)
	}
}

func TestEnsureProviderReadyDoesNotFallbackWhenProviderExplicit(t *testing.T) {
	defer keepProviderEnv(t)()
	cfg.Provider = providerElevenLabs
	cfg.APIKey = ""
	cfg.APIKeyFile = ""
	_ = os.Unsetenv("SAG_PROVIDER")
	_ = os.Unsetenv("ELEVENLABS_API_KEY")
	_ = os.Unsetenv("SAG_API_KEY")
	_ = os.Unsetenv("ELEVENLABS_API_KEY_FILE")
	_ = os.Unsetenv("SAG_API_KEY_FILE")

	if err := ensureProviderReady(); err == nil {
		t.Fatalf("expected missing API key error for explicit elevenlabs provider")
	}
}

func TestEnsureProviderReadyDoesNotFallbackWhenKeyExists(t *testing.T) {
	defer keepProviderEnv(t)()
	cfg.Provider = ""
	cfg.APIKey = ""
	cfg.APIKeyFile = ""
	_ = os.Unsetenv("SAG_PROVIDER")
	_ = os.Setenv("ELEVENLABS_API_KEY", "test-key")
	_ = os.Unsetenv("SAG_API_KEY")
	_ = os.Unsetenv("ELEVENLABS_API_KEY_FILE")
	_ = os.Unsetenv("SAG_API_KEY_FILE")

	restore, read := captureStderrProvider(t)
	defer restore()

	if err := ensureProviderReady(); err != nil {
		t.Fatalf("ensureProviderReady error: %v", err)
	}
	if got := currentProvider(); got != providerElevenLabs {
		t.Fatalf("expected provider %q, got %q", providerElevenLabs, got)
	}
	if out := read(); strings.TrimSpace(out) != "" {
		t.Fatalf("expected no warning, got %q", out)
	}
}
