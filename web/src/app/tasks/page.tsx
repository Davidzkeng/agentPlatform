"use client";

import Link from "next/link";
import { useCallback, useEffect, useMemo, useState } from "react";
import { api } from "@/lib/api";
import {
  ActionItemStatus,
  type ActionItem,
  type Agent,
} from "@/lib/protocol";
import { ActionItemStatusBadge, PriorityBadge } from "@/components/Badge";
import { EmptyBlock, ErrorBlock, LoadingBlock } from "@/components/Feedback";

interface FilterOption {
  value: ActionItemStatus | "";
  label: string;
}

const FILTER_OPTIONS: readonly FilterOption[] = [
  { value: "", label: "全部" },
  { value: ActionItemStatus.Open, label: "已开工 OPEN" },
  { value: ActionItemStatus.PendingConfirm, label: "待确认 PENDING_CONFIRM" },
  { value: ActionItemStatus.InProgress, label: "进行中 IN_PROGRESS" },
  { value: ActionItemStatus.Done, label: "已完成 DONE" },
];

const UNASSIGNED_KEY = "__unassigned__";

interface TaskGroup {
  key: string;
  title: string;
  items: ActionItem[];
}

export default function TasksPage() {
  const [filter, setFilter] = useState<ActionItemStatus | "">(ActionItemStatus.Open);
  const [items, setItems] = useState<ActionItem[]>([]);
  const [agents, setAgents] = useState<Agent[]>([]);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState("");

  const loadTasks = useCallback(async () => {
    setLoading(true);
    setLoadError("");
    try {
      const [actionItems, agentList] = await Promise.all([
        api.listActionItems({ status: filter }),
        api.listAgents(),
      ]);
      setItems(actionItems);
      setAgents(agentList);
    } catch {
      setLoadError("加载任务失败，请重试");
    } finally {
      setLoading(false);
    }
  }, [filter]);

  useEffect(() => {
    void loadTasks();
  }, [loadTasks]);

  const agentNameById = useMemo(() => {
    const map = new Map<string, string>();
    for (const agent of agents) {
      map.set(agent.id, agent.name);
    }
    return map;
  }, [agents]);

  const groups = useMemo<TaskGroup[]>(() => {
    const map = new Map<string, ActionItem[]>();
    for (const item of items) {
      const hasAgent = item.assigneeAgentId !== "" && agentNameById.has(item.assigneeAgentId);
      const key = hasAgent ? item.assigneeAgentId : UNASSIGNED_KEY;
      const existing = map.get(key);
      if (existing) {
        existing.push(item);
      } else {
        map.set(key, [item]);
      }
    }
    return Array.from(map.entries())
      .map(([key, groupItems]) => ({
        key,
        title:
          key === UNASSIGNED_KEY ? "未分配" : (agentNameById.get(key) ?? "未分配"),
        items: groupItems,
      }))
      .sort((a, b) => {
        if (a.key === UNASSIGNED_KEY) {
          return 1;
        }
        if (b.key === UNASSIGNED_KEY) {
          return -1;
        }
        return a.title.localeCompare(b.title, "zh-CN");
      });
  }, [items, agentNameById]);

  return (
    <div className="container">
      <header className="page-header">
        <div>
          <h1 className="page-title">开工任务看板</h1>
          <p className="page-subtitle">
            按负责人分组查看会议确认后开工的任务清单（MVP 仅展示，不执行具体任务）。
          </p>
        </div>
      </header>

      <div className="filter-row" role="group" aria-label="状态筛选">
        {FILTER_OPTIONS.map((option) => (
          <button
            key={option.value || "all"}
            type="button"
            className={`filter-btn${filter === option.value ? " active" : ""}`}
            aria-pressed={filter === option.value}
            onClick={() => setFilter(option.value)}
          >
            {option.label}
          </button>
        ))}
      </div>

      {loading ? (
        <LoadingBlock text="加载任务中…" />
      ) : loadError ? (
        <ErrorBlock
          text={loadError}
          onRetry={() => {
            void loadTasks();
          }}
        />
      ) : groups.length === 0 ? (
        <EmptyBlock>暂无开工任务，请先在会议室确认待办后开工。</EmptyBlock>
      ) : (
        <div className="task-groups">
          {groups.map((group) => (
            <section key={group.key} className="task-group" aria-label={`负责人：${group.title}`}>
              <div className="task-group-head">
                <h2 className="task-group-title">{group.title}</h2>
                <span className="task-group-count">{group.items.length} 项任务</span>
              </div>
              <div className="task-grid">
                {group.items.map((item) => (
                  <article key={item.id} className="task-card">
                    <div className="task-card-title">{item.title || "待办事项"}</div>
                    <p className="task-card-desc">{item.description || "暂无描述"}</p>
                    <div className="task-card-meta">
                      <PriorityBadge priority={item.priority} />
                      <ActionItemStatusBadge status={item.status} />
                    </div>
                    <div className="task-card-foot">
                      <span className="faint">所属会议</span>
                      <Link href={`/meetings/${item.meetingId}`} className="btn btn-secondary btn-sm">
                        查看所属会议
                      </Link>
                    </div>
                  </article>
                ))}
              </div>
            </section>
          ))}
        </div>
      )}
    </div>
  );
}
