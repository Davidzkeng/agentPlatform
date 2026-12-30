package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config 保存服务运行所需的全部环境变量配置。
type Config struct {
	Port               string
	DBPath             string
	LLMMode            string
	LLMBaseURL         string
	LLMAPIKey          string
	LLMModel           string
	LLMTimeout         time.Duration
	MaxContextMessages int
	SeedDemo           bool
}

const (
	DefaultPort               = "8080"
	DefaultDBPath             = "./data/agentplatform.db"
	DefaultLLMMode            = "auto"
	DefaultLLMBaseURL         = "https://api.openai.com/v1"
	DefaultLLMAPIKey          = ""
	DefaultLLMModel           = "gpt-4o-mini"
	DefaultLLMTimeout         = 120 * time.Second
	DefaultMaxContextMessages = 40
	DefaultSeedDemo           = true
)

// Load 从环境变量读取配置并校验，空值按默认值处理。
func Load() (*Config, error) {
	cfg := &Config{
		Port:       getEnv("PORT", DefaultPort),
		DBPath:     getEnv("DB_PATH", DefaultDBPath),
		LLMMode:    strings.ToLower(getEnv("LLM_MODE", DefaultLLMMode)),
		LLMBaseURL: getEnv("LLM_BASE_URL", DefaultLLMBaseURL),
		LLMAPIKey:  os.Getenv("LLM_API_KEY"),
		LLMModel:   getEnv("LLM_MODEL", DefaultLLMModel),
	}

	port, err := strconv.Atoi(cfg.Port)
	if err != nil || port < 1 || port > 65535 {
		return nil, fmt.Errorf("config: invalid PORT %q: must be an integer between 1 and 65535", cfg.Port)
	}

	timeoutStr := getEnv("LLM_TIMEOUT", DefaultLLMTimeout.String())
	timeout, err := time.ParseDuration(timeoutStr)
	if err != nil {
		return nil, fmt.Errorf("config: invalid LLM_TIMEOUT %q: %w", timeoutStr, err)
	}
	if timeout <= 0 {
		return nil, fmt.Errorf("config: invalid LLM_TIMEOUT %q: must be positive", timeoutStr)
	}
	cfg.LLMTimeout = timeout

	maxCtxStr := getEnv("MAX_CONTEXT_MESSAGES", strconv.Itoa(DefaultMaxContextMessages))
	maxCtx, err := strconv.Atoi(maxCtxStr)
	if err != nil {
		return nil, fmt.Errorf("config: invalid MAX_CONTEXT_MESSAGES %q: must be an integer", maxCtxStr)
	}
	if maxCtx < 1 {
		return nil, fmt.Errorf("config: invalid MAX_CONTEXT_MESSAGES %q: must be >= 1", maxCtxStr)
	}
	cfg.MaxContextMessages = maxCtx

	seedDemoStr := getEnv("SEED_DEMO", strconv.FormatBool(DefaultSeedDemo))
	seedDemo, err := strconv.ParseBool(seedDemoStr)
	if err != nil {
		return nil, fmt.Errorf("config: invalid SEED_DEMO %q: must be a boolean (true/false)", seedDemoStr)
	}
	cfg.SeedDemo = seedDemo

	switch cfg.LLMMode {
	case "auto", "mock":
		// valid
	case "live":
		if cfg.LLMAPIKey == "" {
			return nil, fmt.Errorf("config: LLM_MODE=live requires LLM_API_KEY to be set")
		}
	default:
		return nil, fmt.Errorf("config: invalid LLM_MODE %q: must be one of auto|live|mock", cfg.LLMMode)
	}

	return cfg, nil
}

func getEnv(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
