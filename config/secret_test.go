package config

import (
	"strings"
	"testing"

	"github.com/NanQiaoMi/auto-harness/secret"
)

func TestResolveSecretsReplacesReferences(t *testing.T) {
	t.Setenv("HARNESS_TEST_KEY", "sk-resolved-1234567890")
	cfg := &Config{
		APIKey: "secret://env/HARNESS_TEST_KEY",
		Web:    &WebConfig{Search: &WebSearchConfig{APIKey: "sk-plain"}},
	}
	redactor := secret.NewRedactor()
	if err := cfg.ResolveSecrets(redactor); err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if cfg.APIKey != "sk-resolved-1234567890" {
		t.Fatalf("api key = %q", cfg.APIKey)
	}
	if cfg.Web.Search.APIKey != "sk-plain" {
		t.Fatalf("a plain value must pass through: %q", cfg.Web.Search.APIKey)
	}
	if redactor.Len() != 1 {
		t.Fatalf("the resolved value was not registered for redaction")
	}
	if got := redactor.Redact("key is sk-resolved-1234567890"); strings.Contains(got, "sk-resolved") {
		t.Fatalf("redact = %q", got)
	}
}

func TestResolveSecretsFailsLoudly(t *testing.T) {
	cfg := &Config{APIKey: "secret://env/HARNESS_TEST_MISSING_KEY"}
	err := cfg.ResolveSecrets(secret.NewRedactor())
	if err == nil || !strings.Contains(err.Error(), "api_key") {
		t.Fatalf("err = %v", err)
	}
	if !strings.HasPrefix(cfg.APIKey, "secret://") {
		t.Fatalf("a failed resolution must not half-apply: %q", cfg.APIKey)
	}
}

func TestResolveSecretsNilConfig(t *testing.T) {
	var cfg *Config
	if err := cfg.ResolveSecrets(nil); err != nil {
		t.Fatalf("err = %v", err)
	}
}
