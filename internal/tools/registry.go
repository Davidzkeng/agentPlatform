package tools

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
)

// Registry 是并发安全的工具插件注册表。
type Registry struct {
	mu      sync.RWMutex
	plugins map[string]Plugin
}

// NewRegistry 创建空的插件注册表。
func NewRegistry() *Registry {
	return &Registry{plugins: make(map[string]Plugin)}
}

// Register 注册插件；空类型、nil 或重名返回错误。
func (r *Registry) Register(p Plugin) error {
	if p == nil {
		return fmt.Errorf("tools: 插件不能为空")
	}
	toolType := strings.TrimSpace(p.Descriptor().Type)
	if toolType == "" {
		return fmt.Errorf("tools: 插件类型不能为空")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.plugins == nil {
		r.plugins = make(map[string]Plugin)
	}
	if _, exists := r.plugins[toolType]; exists {
		return fmt.Errorf("tools: 插件类型 %q 已注册", toolType)
	}
	r.plugins[toolType] = p
	return nil
}

// Get 按类型获取插件。
func (r *Registry) Get(toolType string) (Plugin, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	p, ok := r.plugins[strings.TrimSpace(toolType)]
	return p, ok
}

// List 返回按 type 升序稳定排序的插件描述符。
func (r *Registry) List() []Descriptor {
	r.mu.RLock()
	defer r.mu.RUnlock()
	descriptors := make([]Descriptor, 0, len(r.plugins))
	for _, p := range r.plugins {
		d := p.Descriptor()
		d.Type = strings.TrimSpace(d.Type)
		descriptors = append(descriptors, normalizeDescriptor(d))
	}
	sort.Slice(descriptors, func(i, j int) bool {
		return descriptors[i].Type < descriptors[j].Type
	})
	return descriptors
}

func normalizeDescriptor(d Descriptor) Descriptor {
	if d.ConfigFields == nil {
		d.ConfigFields = []ConfigField{}
	}
	if len(bytes.TrimSpace(d.DefaultConfig)) == 0 {
		d.DefaultConfig = json.RawMessage("{}")
	}
	if d.Presets == nil {
		d.Presets = []Preset{}
	}
	if d.Capabilities == nil {
		d.Capabilities = []Capability{}
	}
	for i := range d.Capabilities {
		if d.Capabilities[i].InputSchema == nil {
			d.Capabilities[i].InputSchema = map[string]any{
				"type":       "object",
				"properties": map[string]any{},
			}
		}
	}
	return d
}

// ValidateConfig 校验并规范化指定类型的工具配置；空类型默认按 llm 处理。
func (r *Registry) ValidateConfig(toolType string, raw json.RawMessage) (json.RawMessage, error) {
	toolType = strings.TrimSpace(toolType)
	if toolType == "" {
		toolType = "llm"
	}
	p, ok := r.Get(toolType)
	if !ok {
		return nil, fmt.Errorf("未知的工具类型 %q", toolType)
	}
	normalized, err := p.ValidateConfig(raw)
	if err != nil {
		return nil, fmt.Errorf("工具类型 %q 配置无效: %w", toolType, err)
	}
	normalized = bytes.TrimSpace(normalized)
	if len(normalized) == 0 {
		normalized = json.RawMessage("{}")
	}
	if !json.Valid(normalized) {
		return nil, fmt.Errorf("工具类型 %q 配置无效: 规范化结果不是合法 JSON", toolType)
	}
	return json.RawMessage(normalized), nil
}

// Build 按 Agent 快照构建可调用工具；空类型默认按 llm 处理。
func (r *Registry) Build(spec AgentSpec) (Tool, error) {
	toolType := strings.TrimSpace(spec.ToolType)
	if toolType == "" {
		toolType = "llm"
	}
	spec.ToolType = toolType
	p, ok := r.Get(toolType)
	if !ok {
		return nil, fmt.Errorf("未知的工具类型 %q", toolType)
	}
	tool, err := p.Build(spec)
	if err != nil {
		return nil, fmt.Errorf("构建工具类型 %q 失败: %w", toolType, err)
	}
	if tool == nil {
		return nil, fmt.Errorf("构建工具类型 %q 失败: 插件返回空工具", toolType)
	}
	return tool, nil
}
