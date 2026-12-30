package core

import (
	"context"

	"agentplatform/internal/store"
)

// TaskSink 承接人工确认开工后的待办发布（预留接入后续任务调度平台）。
type TaskSink interface {
	Publish(ctx context.Context, items []store.ActionItem) error
}

// StoreTaskSink 是默认实现：待办已由引擎落库，无需额外发布动作。
type StoreTaskSink struct{}

var _ TaskSink = StoreTaskSink{}

// Publish 默认不做额外处理，直接返回 nil。
func (StoreTaskSink) Publish(ctx context.Context, items []store.ActionItem) error {
	return nil
}
