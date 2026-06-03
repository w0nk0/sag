package cmd

import (
	"fmt"
	"os"
	"strings"
)

const (
	providerElevenLabs = "elevenlabs"
	providerEdge       = "edge"
)

func currentProvider() string {
	provider := strings.ToLower(strings.TrimSpace(cfg.Provider))
	if provider == "" {
		provider = strings.ToLower(strings.TrimSpace(os.Getenv("SAG_PROVIDER")))
	}
	if provider == "" {
		return providerElevenLabs
	}
	return provider
}

func ensureProviderReady() error {
	if !hasExplicitProviderSelection() && !hasAnyElevenLabsCredentialHint() {
		cfg.Provider = providerEdge
		fmt.Fprintln(os.Stderr, "warning: no ElevenLabs API key found; falling back to the free Edge provider")
		return nil
	}

	switch currentProvider() {
	case providerElevenLabs:
		return ensureAPIKey()
	case providerEdge:
		return nil
	default:
		return fmt.Errorf("unknown provider %q; choose %s or %s", currentProvider(), providerElevenLabs, providerEdge)
	}
}

func hasExplicitProviderSelection() bool {
	if strings.TrimSpace(cfg.Provider) != "" {
		return true
	}
	return strings.TrimSpace(os.Getenv("SAG_PROVIDER")) != ""
}

func hasAnyElevenLabsCredentialHint() bool {
	if strings.TrimSpace(cfg.APIKey) != "" {
		return true
	}
	if strings.TrimSpace(cfg.APIKeyFile) != "" {
		return true
	}
	for _, envName := range []string{
		"ELEVENLABS_API_KEY",
		"SAG_API_KEY",
		"ELEVENLABS_API_KEY_FILE",
		"SAG_API_KEY_FILE",
	} {
		if strings.TrimSpace(os.Getenv(envName)) != "" {
			return true
		}
	}
	return false
}
