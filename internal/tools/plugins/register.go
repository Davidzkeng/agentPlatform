package plugins

import (
	"errors"

	"agentplatform/internal/llm"
	"agentplatform/internal/tools"
)

// 内置工具插件类型。
const (
	ToolTypeLLM    = "llm"
	ToolTypeCLI    = "cli"
	ToolTypeHTTP   = "http"
	ToolTypeRemote = "remote"
)

// RegisterAll 注册全部内置工具插件（llm/cli/http/remote）。
func RegisterAll(r *tools.Registry, client llm.Client) error {
	if r == nil {
		return errors.New("plugins: 工具注册表不能为空")
	}
	builtins := []tools.Plugin{
		NewLLMPlugin(client),
		NewCLIPlugin(),
		NewHTTPPlugin(),
		NewRemotePlugin(),
	}
	for _, p := range builtins {
		if err := r.Register(p); err != nil {
			return err
		}
	}
	return nil
}
