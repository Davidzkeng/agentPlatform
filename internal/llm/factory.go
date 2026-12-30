package llm

import (
	"fmt"
	"strings"

	"agentplatform/internal/config"
)

// New 根据配置选择 LLM 客户端实现。
func New(cfg config.Config) (Client, error) {
	mode := strings.ToLower(strings.TrimSpace(cfg.LLMMode))
	if mode == "" {
		mode = config.DefaultLLMMode
	}

	switch mode {
	case "mock":
		return NewMockClient(), nil
	case "live":
		if strings.TrimSpace(cfg.LLMAPIKey) == "" {
			return nil, fmt.Errorf("llm: LLM_MODE=live requires LLM_API_KEY to be set")
		}
		return NewOpenAIClient(cfg.LLMBaseURL, cfg.LLMAPIKey, cfg.LLMModel, cfg.LLMTimeout), nil
	case "auto":
		if strings.TrimSpace(cfg.LLMAPIKey) != "" {
			return NewOpenAIClient(cfg.LLMBaseURL, cfg.LLMAPIKey, cfg.LLMModel, cfg.LLMTimeout), nil
		}
		return NewMockClient(), nil
	default:
		return nil, fmt.Errorf("llm: unsupported LLM_MODE %q: must be one of auto|live|mock", cfg.LLMMode)
	}
}
