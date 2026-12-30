"use client";

import { useCallback, useEffect, useState } from "react";
import { api, getErrorMessage } from "@/lib/api";
import type { Agent, AgentRequest, ToolTypeDescriptor } from "@/lib/protocol";
import { toolTypeLabel } from "@/lib/labels";
import { Alert, EmptyBlock, ErrorBlock, LoadingBlock } from "@/components/Feedback";
import { Badge } from "@/components/Badge";
import AgentForm from "@/components/AgentForm";
import ConfirmDialog from "@/components/ConfirmDialog";

function summarize(text: string, maxLength: number): string {
  const trimmed = text.trim();
  if (!trimmed) {
    return "";
  }
  return trimmed.length > maxLength ? `${trimmed.slice(0, maxLength)}…` : trimmed;
}

function configString(config: Record<string, unknown>, key: string): string {
  const value = config[key];
  return typeof value === "string" ? value.trim() : "";
}

function summarizeCliArgs(value: unknown): string {
  if (!Array.isArray(value)) {
    return "";
  }
  return value
    .filter((item): item is string => typeof item === "string")
    .join(" ");
}

function summarizeToolConfig(agent: Agent): string {
  const config = agent.toolConfig ?? {};
  if (agent.toolType === "llm") {
    const model = agent.model?.trim() ?? "";
    return model ? `平台模型 · ${model}` : "平台模型";
  }
  if (agent.toolType === "cli") {
    const command = configString(config, "command");
    const args = summarizeCliArgs(config.args);
    const parts = [command, args].filter((part) => part !== "");
    return parts.length > 0 ? parts.join(" ") : "未配置命令";
  }
  if (agent.toolType === "http") {
    const model = configString(config, "model");
    const baseUrl = configString(config, "baseUrl");
    if (model && baseUrl) {
      return `${model} @ ${baseUrl}`;
    }
    return model || baseUrl || "未配置 HTTP 模型服务";
  }
  if (agent.toolType === "remote") {
    return configString(config, "baseUrl") || "未配置 Base URL";
  }
  try {
    const text = JSON.stringify(config);
    if (!text || text === "{}") {
      return "";
    }
    return summarize(text, 80);
  } catch {
    return "";
  }
}

type FormTarget = { mode: "create" } | { mode: "edit"; agent: Agent } | null;

export default function AgentsPage() {
  const [agents, setAgents] = useState<Agent[]>([]);
  const [toolTypes, setToolTypes] = useState<ToolTypeDescriptor[]>([]);
  const [toolTypesLoading, setToolTypesLoading] = useState(true);
  const [toolTypesError, setToolTypesError] = useState("");
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState("");
  const [formTarget, setFormTarget] = useState<FormTarget>(null);
  const [submitting, setSubmitting] = useState(false);
  const [submitError, setSubmitError] = useState("");
  const [deleteTarget, setDeleteTarget] = useState<Agent | null>(null);
  const [deleting, setDeleting] = useState(false);
  const [pageError, setPageError] = useState("");
  const [notice, setNotice] = useState("");

  const loadAgents = useCallback(async () => {
    setLoading(true);
    setLoadError("");
    try {
      setAgents(await api.listAgents());
    } catch {
      setLoadError("加载 Agent 列表失败，请重试");
    } finally {
      setLoading(false);
    }
  }, []);

  const loadToolTypes = useCallback(async () => {
    setToolTypesLoading(true);
    setToolTypesError("");
    try {
      const data = await api.listToolTypes();
      setToolTypes(data.toolTypes);
    } catch (err) {
      setToolTypesError(getErrorMessage(err));
    } finally {
      setToolTypesLoading(false);
    }
  }, []);

  useEffect(() => {
    void loadAgents();
    void loadToolTypes();
  }, [loadAgents, loadToolTypes]);

  async function handleSubmit(req: AgentRequest) {
    if (!formTarget) {
      return;
    }
    setSubmitting(true);
    setSubmitError("");
    setPageError("");
    setNotice("");
    try {
      if (formTarget.mode === "edit") {
        await api.updateAgent(formTarget.agent.id, req);
        setNotice("Agent 已更新");
      } else {
        await api.createAgent(req);
        setNotice("Agent 已创建");
      }
      setFormTarget(null);
      await loadAgents();
    } catch (err) {
      setSubmitError(getErrorMessage(err));
    } finally {
      setSubmitting(false);
    }
  }

  async function handleDelete() {
    if (!deleteTarget) {
      return;
    }
    setDeleting(true);
    setPageError("");
    setNotice("");
    try {
      await api.deleteAgent(deleteTarget.id);
      if (formTarget?.mode === "edit" && formTarget.agent.id === deleteTarget.id) {
        setFormTarget(null);
      }
      setDeleteTarget(null);
      setNotice("Agent 已删除");
      await loadAgents();
    } catch (err) {
      setPageError(getErrorMessage(err));
      setDeleteTarget(null);
    } finally {
      setDeleting(false);
    }
  }

  return (
    <div className="container">
      <header className="page-header">
        <div>
          <h1 className="page-title">Agent 库</h1>
          <p className="page-subtitle">
            集中维护智能体大脑的角色、分工与模型参数，可复用于多个环境与会议。
          </p>
        </div>
        <div className="page-actions">
          <button
            type="button"
            className="btn btn-primary"
            onClick={() => {
              setSubmitError("");
              setFormTarget({ mode: "create" });
            }}
          >
            新建 Agent
          </button>
        </div>
      </header>

      {pageError ? <Alert tone="error">{pageError}</Alert> : null}
      {notice ? <Alert tone="success">{notice}</Alert> : null}

      {formTarget ? (
        <AgentForm
          key={formTarget.mode === "edit" ? formTarget.agent.id : "new-agent"}
          initial={formTarget.mode === "edit" ? formTarget.agent : null}
          toolTypes={toolTypes}
          toolTypesLoading={toolTypesLoading}
          toolTypesError={toolTypesError}
          submitting={submitting}
          error={submitError}
          onSubmit={(req) => {
            void handleSubmit(req);
          }}
          onCancel={() => {
            setFormTarget(null);
            setSubmitError("");
          }}
        />
      ) : null}

      <section aria-label="Agent 列表">
        <div className="section-head">
          <h2 className="section-title">
            Agent
            <span className="section-count">共 {agents.length} 个</span>
          </h2>
        </div>
        {loading ? (
          <LoadingBlock text="加载 Agent 列表…" />
        ) : loadError ? (
          <ErrorBlock
            text={loadError}
            onRetry={() => {
              void loadAgents();
            }}
          />
        ) : agents.length === 0 ? (
          <EmptyBlock>还没有 Agent，点击「新建 Agent」创建第一个智能体角色。</EmptyBlock>
        ) : (
          <div className="agent-grid">
            {agents.map((agent) => {
              const responsibilities = summarize(agent.responsibilities, 150);
              const systemPrompt = summarize(agent.systemPrompt, 120);
              const hasModel = Boolean(agent.model && agent.model.trim());
              const hasTemperature = agent.temperature > 0;
              const configSummary = summarizeToolConfig(agent);
              return (
                <article key={agent.id} className="card agent-card">
                  <div className="agent-card-head">
                    <div>
                      <div className="agent-name">{agent.name}</div>
                      <div className="agent-role">{agent.role}</div>
                    </div>
                  </div>
                  <div className="agent-block">
                    <strong>工具类型</strong>
                    <div className="agent-meta-row">
                      <Badge tone={agent.toolType === "llm" ? "neutral" : "info"}>
                        {toolTypeLabel(agent.toolType, toolTypes)}
                      </Badge>
                      {configSummary ? (
                        <span className="agent-config-summary">{configSummary}</span>
                      ) : null}
                    </div>
                  </div>
                  <div className="agent-block">
                    <strong>分工/职责</strong>
                    {responsibilities || "未填写"}
                  </div>
                  <div className="agent-block">
                    <strong>System Prompt</strong>
                    {systemPrompt || "未填写"}
                  </div>
                  {hasModel || hasTemperature ? (
                    <div className="agent-meta-row">
                      {hasModel ? (
                        <span className="badge badge-info">模型 {agent.model}</span>
                      ) : null}
                      {hasTemperature ? (
                        <span className="badge badge-neutral">温度 {agent.temperature}</span>
                      ) : null}
                    </div>
                  ) : null}
                  <div className="agent-card-actions">
                    <button
                      type="button"
                      className="btn btn-secondary btn-sm"
                      onClick={() => {
                        setSubmitError("");
                        setFormTarget({ mode: "edit", agent });
                      }}
                    >
                      编辑
                    </button>
                    <button
                      type="button"
                      className="btn btn-danger btn-sm"
                      onClick={() => setDeleteTarget(agent)}
                    >
                      删除
                    </button>
                  </div>
                </article>
              );
            })}
          </div>
        )}
      </section>

      {deleteTarget ? (
        <ConfirmDialog
          title="删除 Agent"
          message="确认删除该 Agent？进行中或历史会议中的参与人快照不受影响。"
          confirmLabel="删除"
          busy={deleting}
          onCancel={() => setDeleteTarget(null)}
          onConfirm={() => {
            void handleDelete();
          }}
        />
      ) : null}
    </div>
  );
}
