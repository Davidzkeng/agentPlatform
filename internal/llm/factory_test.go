package llm

import (
	"strings"
	"testing"
	"time"

	"agentplatform/internal/config"
)

func TestFactoryAutoWithoutKeyReturnsMock(t *testing.T) {
	c, err := New(config.Config{LLMMode: "auto"})
	if err != nil {
		t.Fatalf("New error: %v", err)
	}
	if _, ok := c.(*MockClient); !ok {
		t.Fatalf("client type = %T, want *MockClient", c)
	}
}

func TestFactoryAutoWithKeyReturnsOpenAI(t *testing.T) {
	c, err := New(config.Config{
		LLMMode:    "auto",
		LLMAPIKey:  "sk-test",
		LLMBaseURL: "https://example.com/v1",
		LLMModel:   "gpt-4o-mini",
		LLMTimeout: 30 * time.Second,
	})
	if err != nil {
		t.Fatalf("New error: %v", err)
	}
	oai, ok := c.(*OpenAIClient)
	if !ok {
		t.Fatalf("client type = %T, want *OpenAIClient", c)
	}
	if oai.baseURL != "https://example.com/v1" {
		t.Errorf("baseURL = %q, want https://example.com/v1", oai.baseURL)
	}
	if oai.apiKey != "sk-test" {
		t.Errorf("apiKey = %q, want sk-test", oai.apiKey)
	}
	if oai.model != "gpt-4o-mini" {
		t.Errorf("model = %q, want gpt-4o-mini", oai.model)
	}
	if oai.httpClient.Timeout != 30*time.Second {
		t.Errorf("timeout = %v, want 30s", oai.httpClient.Timeout)
	}
}

func TestFactoryLiveRequiresKey(t *testing.T) {
	_, err := New(config.Config{LLMMode: "live"})
	if err == nil {
		t.Fatal("expected error when LLM_MODE=live without LLM_API_KEY")
	}
	if !strings.Contains(err.Error(), "LLM_API_KEY") {
		t.Errorf("error should mention LLM_API_KEY: %v", err)
	}
}

func TestFactoryLiveWithKeyReturnsOpenAI(t *testing.T) {
	c, err := New(config.Config{
		LLMMode:    "live",
		LLMAPIKey:  "sk-live",
		LLMBaseURL: "https://example.com/v1/",
		LLMModel:   "gpt-4o-mini",
		LLMTimeout: time.Minute,
	})
	if err != nil {
		t.Fatalf("New error: %v", err)
	}
	if _, ok := c.(*OpenAIClient); !ok {
		t.Fatalf("client type = %T, want *OpenAIClient", c)
	}
}

func TestFactoryMockIgnoresKey(t *testing.T) {
	for _, cfg := range []config.Config{
		{LLMMode: "mock"},
		{LLMMode: "mock", LLMAPIKey: "sk-should-be-ignored"},
		{LLMMode: "MOCK", LLMAPIKey: "sk-should-be-ignored"},
	} {
		c, err := New(cfg)
		if err != nil {
			t.Fatalf("New(%+v) error: %v", cfg, err)
		}
		if _, ok := c.(*MockClient); !ok {
			t.Fatalf("New(%+v) type = %T, want *MockClient", cfg, c)
		}
	}
}

func TestFactoryUnknownModeReturnsError(t *testing.T) {
	_, err := New(config.Config{LLMMode: "bogus"})
	if err == nil {
		t.Fatal("expected error for unknown LLM_MODE")
	}
	if !strings.Contains(err.Error(), "bogus") {
		t.Errorf("error should mention invalid mode: %v", err)
	}
}

func TestFactoryEmptyModeDefaultsToAuto(t *testing.T) {
	c, err := New(config.Config{})
	if err != nil {
		t.Fatalf("New error: %v", err)
	}
	if _, ok := c.(*MockClient); !ok {
		t.Fatalf("client type = %T, want *MockClient", c)
	}
}
