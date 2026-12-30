package config

import (
	"testing"
	"time"
)

func clearEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{
		"PORT", "DB_PATH", "LLM_MODE", "LLM_BASE_URL", "LLM_API_KEY",
		"LLM_MODEL", "LLM_TIMEOUT", "MAX_CONTEXT_MESSAGES", "SEED_DEMO",
	} {
		t.Setenv(k, "")
	}
}

func TestLoadDefaults(t *testing.T) {
	clearEnv(t)

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() returned error: %v", err)
	}

	if cfg.Port != "8080" {
		t.Errorf("Port = %q, want %q", cfg.Port, "8080")
	}
	if cfg.DBPath != "./data/agentplatform.db" {
		t.Errorf("DBPath = %q, want %q", cfg.DBPath, "./data/agentplatform.db")
	}
	if cfg.LLMMode != "auto" {
		t.Errorf("LLMMode = %q, want %q", cfg.LLMMode, "auto")
	}
	if cfg.LLMBaseURL != "https://api.openai.com/v1" {
		t.Errorf("LLMBaseURL = %q, want %q", cfg.LLMBaseURL, "https://api.openai.com/v1")
	}
	if cfg.LLMAPIKey != "" {
		t.Errorf("LLMAPIKey = %q, want empty", cfg.LLMAPIKey)
	}
	if cfg.LLMModel != "gpt-4o-mini" {
		t.Errorf("LLMModel = %q, want %q", cfg.LLMModel, "gpt-4o-mini")
	}
	if cfg.LLMTimeout != 120*time.Second {
		t.Errorf("LLMTimeout = %v, want %v", cfg.LLMTimeout, 120*time.Second)
	}
	if cfg.MaxContextMessages != 40 {
		t.Errorf("MaxContextMessages = %d, want %d", cfg.MaxContextMessages, 40)
	}
	if cfg.SeedDemo != true {
		t.Errorf("SeedDemo = %v, want true", cfg.SeedDemo)
	}
}

func TestLoadCustomValues(t *testing.T) {
	clearEnv(t)
	t.Setenv("PORT", "9090")
	t.Setenv("DB_PATH", "./tmp/test.db")
	t.Setenv("LLM_MODE", "live")
	t.Setenv("LLM_BASE_URL", "http://localhost:11434/v1")
	t.Setenv("LLM_API_KEY", "sk-test")
	t.Setenv("LLM_MODEL", "gpt-4o")
	t.Setenv("LLM_TIMEOUT", "30s")
	t.Setenv("MAX_CONTEXT_MESSAGES", "20")
	t.Setenv("SEED_DEMO", "false")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() returned error: %v", err)
	}
	if cfg.Port != "9090" || cfg.DBPath != "./tmp/test.db" || cfg.LLMMode != "live" ||
		cfg.LLMBaseURL != "http://localhost:11434/v1" || cfg.LLMAPIKey != "sk-test" ||
		cfg.LLMModel != "gpt-4o" || cfg.LLMTimeout != 30*time.Second ||
		cfg.MaxContextMessages != 20 || cfg.SeedDemo != false {
		t.Errorf("unexpected config: %+v", cfg)
	}
}

func TestLoadLiveWithoutAPIKey(t *testing.T) {
	clearEnv(t)
	t.Setenv("LLM_MODE", "live")

	if _, err := Load(); err == nil {
		t.Fatal("Load() expected error when LLM_MODE=live without LLM_API_KEY, got nil")
	}
}

func TestLoadInvalidLLMMode(t *testing.T) {
	clearEnv(t)
	t.Setenv("LLM_MODE", "unknown")

	if _, err := Load(); err == nil {
		t.Fatal("Load() expected error for invalid LLM_MODE, got nil")
	}
}

func TestLoadInvalidValues(t *testing.T) {
	cases := []struct {
		name string
		key  string
		val  string
	}{
		{"invalid port", "PORT", "abc"},
		{"port out of range", "PORT", "70000"},
		{"invalid timeout", "LLM_TIMEOUT", "notaduration"},
		{"negative timeout", "LLM_TIMEOUT", "-5s"},
		{"invalid max context", "MAX_CONTEXT_MESSAGES", "abc"},
		{"zero max context", "MAX_CONTEXT_MESSAGES", "0"},
		{"invalid seed demo", "SEED_DEMO", "maybe"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clearEnv(t)
			t.Setenv(tc.key, tc.val)
			if _, err := Load(); err == nil {
				t.Fatalf("Load() expected error for %s=%q, got nil", tc.key, tc.val)
			}
		})
	}
}
