"use client";

import Link from "next/link";
import { useParams } from "next/navigation";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { api, ApiClientError, getErrorMessage } from "@/lib/api";
import { MeetingSocket, type WSConnectionStatus } from "@/lib/ws";
import {
  MeetingStatus,
  PROTOCOL_SOURCE_LABELS,
  type ConfirmPayload,
  type MeetingDetail,
  type MeetingParticipant,
  type MessageDeltaEvent,
  type PhaseKey,
  type ServerEvent,
  type ToolStatus,
} from "@/lib/protocol";
import {
  formatDateTime,
  MEETING_STATUS_TEXT,
  PROTOCOL_TEXT,
  ROLE_MODE_TEXT,
  ROLE_SOURCE_TEXT,
  TOOL_STATUS_TEXT,
  TOOL_STATUS_TONE,
  toolTypeLabel,
} from "@/lib/labels";
import { Alert, EmptyBlock, ErrorBlock, LoadingBlock } from "@/components/Feedback";
import {
  Badge,
  MeetingStatusBadge,
  PhaseStatusBadge,
  ProtocolBadge,
} from "@/components/Badge";
import PhaseStepper from "@/components/PhaseStepper";
import PhaseArtifactCard from "@/components/PhaseArtifactCard";
import MessageBubble from "@/components/MessageBubble";
import SummaryPanel from "@/components/SummaryPanel";

interface StreamingEntry {
  messageId: string;
  phaseKey: PhaseKey;
  phaseIndex: number;
  round: number;
  agentId: string;
  senderName: string;
  role: string;
  content: string;
}

interface ToolRuntimeState {
  status: ToolStatus;
  capability: string;
  error: string;
  phaseKey: PhaseKey;
  name: string;
  toolType: string;
}

function toolStateKey(agentId: string, name: string): string {
  return agentId || name;
}

type ActionKind = "start" | "stop" | "retry" | "confirm" | "export" | "refresh";

function sortParticipants(
  participants: MeetingParticipant[],
  hostAgentId: string,
): MeetingParticipant[] {
  const ordered = [...participants].sort((a, b) => a.speakOrder - b.speakOrder);
  if (!hostAgentId) {
    return ordered;
  }
  const hostIndex = ordered.findIndex(
    (participant) => participant.agentId !== "" && participant.agentId === hostAgentId,
  );
  if (hostIndex >= 0 && hostIndex !== ordered.length - 1) {
    const [host] = ordered.splice(hostIndex, 1);
    ordered.push(host);
  }
  return ordered;
}

function resolveStreamingSpeaker(
  detail: MeetingDetail | null,
  event: MessageDeltaEvent,
): { senderName: string; role: string } {
  if (!detail) {
    return { senderName: "智能体", role: "" };
  }
  const direct = detail.participants.find(
    (participant) => participant.agentId !== "" && participant.agentId === event.agentId,
  );
  if (direct) {
    return { senderName: direct.name, role: direct.role };
  }
  const ordered = sortParticipants(detail.participants, detail.hostAgentId);
  if (ordered.length === 0) {
    return { senderName: "智能体", role: "" };
  }
  const created = detail.messages.filter(
    (message) =>
      message.senderType === "agent" &&
      message.phaseIndex === event.phaseIndex &&
      message.round === event.round,
  ).length;
  const candidate = ordered[created % ordered.length];
  return { senderName: candidate.name, role: candidate.role };
}

export default function MeetingRoomPage() {
  const params = useParams();
  const meetingId = typeof params.id === "string" ? params.id : "";

  const [detail, setDetail] = useState<MeetingDetail | null>(null);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState("");
  const [actionError, setActionError] = useState("");
  const [notice, setNotice] = useState("");
  const [actionLoading, setActionLoading] = useState<ActionKind | null>(null);
  const [wsStatus, setWsStatus] = useState<WSConnectionStatus>("connecting");
  const [streaming, setStreaming] = useState<Record<string, StreamingEntry>>({});
  const [toolStates, setToolStates] = useState<Record<string, ToolRuntimeState>>({});
  const [showJumpButton, setShowJumpButton] = useState(false);

  const detailRef = useRef<MeetingDetail | null>(null);
  const wsRef = useRef<MeetingSocket | null>(null);
  const refetchTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const messagesContainerRef = useRef<HTMLDivElement | null>(null);
  const autoScrollRef = useRef(true);
  const handleEventRef = useRef<(event: ServerEvent) => void>(() => {});
  const fetchDetailRef = useRef<(mode: "initial" | "silent" | "manual") => Promise<void>>(
    async () => {},
  );

  const applyDetail = useCallback((next: MeetingDetail) => {
    detailRef.current = next;
    setDetail(next);
    setStreaming((prev) => {
      if (next.status !== MeetingStatus.Running) {
        return Object.keys(prev).length > 0 ? {} : prev;
      }
      let changed = false;
      const copy: Record<string, StreamingEntry> = { ...prev };
      for (const message of next.messages) {
        if (copy[message.id]) {
          delete copy[message.id];
          changed = true;
        }
      }
      return changed ? copy : prev;
    });
  }, []);

  const fetchDetail = useCallback(
    async (mode: "initial" | "silent" | "manual") => {
      if (!meetingId) {
        setLoading(false);
        setLoadError("会议不存在或已删除");
        return;
      }
      if (mode === "initial") {
        setLoading(true);
        setLoadError("");
      }
      try {
        const next = await api.getMeeting(meetingId);
        applyDetail(next);
      } catch (err) {
        if (mode === "initial") {
          if (err instanceof ApiClientError && err.status === 404) {
            setLoadError(err.message);
          } else {
            setLoadError("加载会议失败，请重试");
          }
        } else if (mode === "manual") {
          setActionError(getErrorMessage(err));
        }
      } finally {
        if (mode === "initial") {
          setLoading(false);
        }
      }
    },
    [meetingId, applyDetail],
  );

  fetchDetailRef.current = fetchDetail;

  useEffect(() => {
    detailRef.current = null;
    setDetail(null);
    setStreaming({});
    setToolStates({});
    setActionError("");
    setNotice("");
    setLoadError("");
    void fetchDetail("initial");
  }, [fetchDetail]);

  useEffect(() => {
    return () => {
      if (refetchTimerRef.current !== null) {
        clearTimeout(refetchTimerRef.current);
        refetchTimerRef.current = null;
      }
    };
  }, [meetingId]);

  const scheduleRefetch = useCallback(
    (delay = 280) => {
      if (!meetingId || refetchTimerRef.current !== null) {
        return;
      }
      refetchTimerRef.current = setTimeout(() => {
        refetchTimerRef.current = null;
        void fetchDetailRef.current("silent");
      }, delay);
    },
    [meetingId],
  );

  const handleServerEvent = useCallback(
    (event: ServerEvent) => {
      if (!meetingId || event.meetingId !== meetingId) {
        return;
      }
      switch (event.type) {
        case "message.delta": {
          const speaker = resolveStreamingSpeaker(detailRef.current, event);
          setStreaming((prev) => {
            const existing = prev[event.messageId];
            if (existing) {
              return {
                ...prev,
                [event.messageId]: {
                  ...existing,
                  content: existing.content + event.delta,
                },
              };
            }
            return {
              ...prev,
              [event.messageId]: {
                messageId: event.messageId,
                phaseKey: event.phaseKey,
                phaseIndex: event.phaseIndex,
                round: event.round,
                agentId: event.agentId,
                senderName: speaker.senderName,
                role: speaker.role,
                content: event.delta,
              },
            };
          });
          break;
        }
        case "message.created": {
          const message = event.message;
          setStreaming((prev) => {
            if (!(message.id in prev)) {
              return prev;
            }
            const copy = { ...prev };
            delete copy[message.id];
            return copy;
          });
          setDetail((prev) => {
            if (!prev) {
              return prev;
            }
            const exists = prev.messages.some((item) => item.id === message.id);
            const messages = exists
              ? prev.messages.map((item) => (item.id === message.id ? message : item))
              : [...prev.messages, message];
            const next: MeetingDetail = { ...prev, messages };
            detailRef.current = next;
            return next;
          });
          break;
        }
        case "tool.status": {
          const key = toolStateKey(event.agentId, event.name);
          setToolStates((prev) => ({
            ...prev,
            [key]: {
              status: event.status,
              capability: event.capability ?? "",
              error: event.error ?? "",
              phaseKey: event.phaseKey,
              name: event.name ?? "",
              toolType: event.toolType ?? "",
            },
          }));
          break;
        }
        case "phase.artifact": {
          setDetail((prev) => {
            if (!prev) {
              return prev;
            }
            const phases = prev.phases.map((phase) =>
              phase.phaseKey === event.phaseKey
                ? { ...phase, artifact: event.artifact }
                : phase,
            );
            const next: MeetingDetail = { ...prev, phases };
            detailRef.current = next;
            return next;
          });
          scheduleRefetch();
          break;
        }
        case "meeting.phase": {
          setDetail((prev) => {
            if (!prev) {
              return prev;
            }
            const phases = prev.phases.map((phase) =>
              phase.phaseKey === event.phaseKey
                ? { ...phase, status: event.status }
                : phase,
            );
            const next: MeetingDetail = {
              ...prev,
              phases,
              currentPhaseKey:
                event.status === "RUNNING" ? event.phaseKey : prev.currentPhaseKey,
            };
            detailRef.current = next;
            return next;
          });
          scheduleRefetch();
          break;
        }
        case "meeting.status": {
          setDetail((prev) => {
            if (!prev) {
              return prev;
            }
            const next: MeetingDetail = {
              ...prev,
              status: event.status,
              currentPhaseKey:
                event.currentPhaseKey !== undefined
                  ? event.currentPhaseKey
                  : prev.currentPhaseKey,
            };
            detailRef.current = next;
            return next;
          });
          if (event.status !== MeetingStatus.Running) {
            setStreaming({});
          }
          scheduleRefetch();
          break;
        }
        case "meeting.summary": {
          setDetail((prev) => {
            if (!prev) {
              return prev;
            }
            const next: MeetingDetail = {
              ...prev,
              summary: event.summary ?? prev.summary,
              keyPoints: event.keyPoints ?? [],
              decisions: event.decisions ?? [],
              unresolvedIssues: event.unresolvedIssues ?? [],
              completionCheck: event.completionCheck ?? [],
              actionItems: event.actionItems ?? prev.actionItems,
            };
            detailRef.current = next;
            return next;
          });
          scheduleRefetch();
          break;
        }
        case "action_items.updated": {
          setDetail((prev) => {
            if (!prev) {
              return prev;
            }
            const next: MeetingDetail = {
              ...prev,
              actionItems: event.actionItems ?? prev.actionItems,
            };
            detailRef.current = next;
            return next;
          });
          break;
        }
        case "error": {
          setActionError(event.message || "会议执行出现错误");
          scheduleRefetch();
          break;
        }
        default:
          break;
      }
    },
    [meetingId, scheduleRefetch],
  );

  handleEventRef.current = handleServerEvent;

  // WS 连接、订阅与自动重连；重连成功后重新拉取详情补齐数据。
  useEffect(() => {
    if (!meetingId) {
      return;
    }
    let openedOnce = false;
    const client = new MeetingSocket({
      onEvent: (event) => handleEventRef.current(event),
      onStatusChange: (status) => {
        setWsStatus(status);
        if (status === "open") {
          if (openedOnce) {
            void fetchDetailRef.current("silent");
          }
          openedOnce = true;
        }
      },
    });
    wsRef.current = client;
    client.subscribe(meetingId);
    return () => {
      wsRef.current = null;
      client.close();
    };
  }, [meetingId]);

  // RUNNING / SUMMARIZING 期间轮询详情兜底，避免快速 Mock 下漏状态。
  const currentStatus = detail?.status;
  useEffect(() => {
    if (!meetingId || !currentStatus) {
      return;
    }
    if (
      currentStatus !== MeetingStatus.Running &&
      currentStatus !== MeetingStatus.Summarizing
    ) {
      return;
    }
    let cancelled = false;
    const timer = setInterval(() => {
      api
        .getMeeting(meetingId)
        .then((next) => {
          if (!cancelled) {
            applyDetail(next);
          }
        })
        .catch(() => {
          // 轮询失败不打断页面，继续等待下一次。
        });
    }, 900);
    return () => {
      cancelled = true;
      clearInterval(timer);
    };
  }, [meetingId, currentStatus, applyDetail]);

  const messageCount = detail?.messages.length ?? 0;
  const streamingList = useMemo(() => Object.values(streaming), [streaming]);
  const streamingLength = useMemo(
    () => streamingList.reduce((total, entry) => total + entry.content.length, 0),
    [streamingList],
  );

  const scrollToBottom = useCallback((smooth: boolean) => {
    const element = messagesContainerRef.current;
    if (!element) {
      return;
    }
    if (smooth) {
      element.scrollTo({ top: element.scrollHeight, behavior: "smooth" });
    } else {
      element.scrollTop = element.scrollHeight;
    }
    autoScrollRef.current = true;
    setShowJumpButton(false);
  }, []);

  useEffect(() => {
    if (autoScrollRef.current) {
      scrollToBottom(false);
    }
  }, [messageCount, streamingList.length, streamingLength, scrollToBottom]);

  function handleMessagesScroll() {
    const element = messagesContainerRef.current;
    if (!element) {
      return;
    }
    const nearBottom =
      element.scrollHeight - element.scrollTop - element.clientHeight < 80;
    autoScrollRef.current = nearBottom;
    setShowJumpButton(!nearBottom);
  }

  async function ensureSocketReady() {
    const client = wsRef.current;
    if (!client) {
      return;
    }
    try {
      await client.waitReady(1500);
    } catch {
      // 连接超时则由轮询兜底。
    }
  }

  async function handleStart() {
    if (actionLoading) {
      return;
    }
    setActionLoading("start");
    setActionError("");
    setNotice("");
    try {
      await ensureSocketReady();
      await api.startMeeting(meetingId);
      await fetchDetail("silent");
    } catch (err) {
      setActionError(getErrorMessage(err));
    } finally {
      setActionLoading(null);
    }
  }

  async function handleStop() {
    if (actionLoading) {
      return;
    }
    setActionLoading("stop");
    setActionError("");
    setNotice("");
    try {
      await api.stopMeeting(meetingId);
      await fetchDetail("silent");
    } catch (err) {
      setActionError(getErrorMessage(err));
    } finally {
      setActionLoading(null);
    }
  }

  async function handleRetrySummary() {
    if (actionLoading) {
      return;
    }
    setActionLoading("retry");
    setActionError("");
    setNotice("");
    try {
      await api.retrySummary(meetingId);
      await fetchDetail("silent");
    } catch (err) {
      setActionError(getErrorMessage(err));
    } finally {
      setActionLoading(null);
    }
  }

  async function handleConfirm(payload: ConfirmPayload) {
    if (actionLoading) {
      return;
    }
    setActionLoading("confirm");
    setActionError("");
    setNotice("");
    try {
      await api.confirmMeeting(meetingId, payload);
      await fetchDetail("silent");
      setNotice("已确认开工");
    } catch (err) {
      setActionError(getErrorMessage(err));
    } finally {
      setActionLoading(null);
    }
  }

  async function handleExport() {
    if (actionLoading) {
      return;
    }
    setActionLoading("export");
    setActionError("");
    try {
      const data = await api.exportMeeting(meetingId);
      const blob = new Blob([JSON.stringify(data, null, 2)], {
        type: "application/json",
      });
      const url = URL.createObjectURL(blob);
      const link = document.createElement("a");
      link.href = url;
      link.download = `meeting-${meetingId}.json`;
      document.body.appendChild(link);
      link.click();
      document.body.removeChild(link);
      URL.revokeObjectURL(url);
    } catch (err) {
      setActionError(getErrorMessage(err));
    } finally {
      setActionLoading(null);
    }
  }

  async function handleRefresh() {
    if (actionLoading) {
      return;
    }
    setActionLoading("refresh");
    setActionError("");
    await fetchDetail("manual");
    setActionLoading(null);
  }

  if (loading) {
    return (
      <div className="container">
        <LoadingBlock text="加载会议中…" />
      </div>
    );
  }

  if (loadError || !detail) {
    return (
      <div className="container">
        <div className="breadcrumb">
          <Link href="/">总览</Link>
          <span>/</span>
          <span>会议室</span>
        </div>
        <ErrorBlock
          text={loadError || "加载会议失败，请重试"}
          onRetry={() => {
            void fetchDetail("initial");
          }}
        />
      </div>
    );
  }

  const orderedPhases = [...detail.phases].sort((a, b) => a.orderIndex - b.orderIndex);
  const orderedTools = [...(detail.tools ?? [])].sort((a, b) => a.orderIndex - b.orderIndex);
  const participants = sortParticipants(detail.participants, detail.hostAgentId);
  const isAwaiting = detail.status === MeetingStatus.AwaitingConfirmation;
  const isConfirmed = detail.status === MeetingStatus.Confirmed;
  const discussionEmpty =
    detail.messages.length === 0 && streamingList.length === 0;

  return (
    <div className="container">
      <div className="breadcrumb">
        <Link href={`/environments/${detail.environmentId}`}>← 返回环境</Link>
        <span>/</span>
        <Link href="/">总览</Link>
        <span>/</span>
        <span>会议室</span>
      </div>

      <header className="card meeting-header">
        <div className="meeting-title-row">
          <h1>{detail.topic}</h1>
          <MeetingStatusBadge status={detail.status} />
          <ProtocolBadge protocol={detail.protocol} />
          <Badge tone="neutral">
            {PROTOCOL_SOURCE_LABELS[detail.protocolSource] ?? detail.protocolSource}
          </Badge>
        </div>

        <div className="meeting-meta-grid">
          <div className="meta-item">
            <span className="meta-label">协议理由</span>
            <span className="meta-value">{detail.protocolReason || "—"}</span>
          </div>
          <div className="meta-item">
            <span className="meta-label">角色模式 / 每阶段轮数</span>
            <span className="meta-value">
              {ROLE_MODE_TEXT[detail.roleMode] ?? detail.roleMode}
              {detail.roleMode === "auto"
                ? `（自动角色数 ${detail.autoRoleCount}）`
                : ""}
              {" · "}每阶段 {detail.phaseRounds} 轮
            </span>
          </div>
          <div className="meta-item">
            <span className="meta-label">创建时间</span>
            <span className="meta-value">{formatDateTime(detail.createdAt)}</span>
          </div>
          {detail.agenda ? (
            <div className="meta-item">
              <span className="meta-label">议程</span>
              <span className="meta-value">{detail.agenda}</span>
            </div>
          ) : null}
        </div>

        <div className="field-label">参与人</div>
        {participants.length === 0 ? (
          <p className="faint">暂无参与人</p>
        ) : (
          <div className="chips">
            {participants.map((participant) => {
              const isHost =
                participant.agentId !== "" &&
                participant.agentId === detail.hostAgentId;
              return (
                <span
                  key={participant.id}
                  className={`chip${isHost ? " chip-host" : ""}`}
                >
                  <strong>{participant.name}</strong>
                  <span>{participant.role}</span>
                  <span>· {ROLE_SOURCE_TEXT[participant.roleSource] ?? participant.roleSource}</span>
                  {isHost ? <span>· 主持人</span> : null}
                </span>
              );
            })}
          </div>
        )}

        {orderedTools.length > 0 ? (
          <>
            <div className="field-label mt-12">
              工具（不占参与人席位，由 Agent 发言时自主调用）
            </div>
            <div className="tool-list" aria-label="会议工具">
              {orderedTools.map((tool) => {
                const key = toolStateKey(tool.agentId || "", tool.name || "");
                const state = toolStates[key];
                const calledCount = detail.messages.filter(
                  (message) =>
                    message.senderType === "tool" &&
                    (tool.agentId
                      ? message.senderAgentId === tool.agentId
                      : message.senderName === tool.name),
                ).length;
                const typeLabel = toolTypeLabel(tool.toolType);
                return (
                  <div key={tool.id} className="tool-item">
                    <div className="tool-item-main">
                      <span className="tool-item-name">{tool.name || "未命名工具"}</span>
                      <span className="tool-item-role">{tool.role || "未设置角色"}</span>
                      <Badge tone="info">{typeLabel}</Badge>
                      {typeLabel !== tool.toolType ? (
                        <span className="tool-type-raw">{tool.toolType}</span>
                      ) : null}
                    </div>
                    <div className="tool-item-status">
                      {state ? (
                        <>
                          <Badge tone={TOOL_STATUS_TONE[state.status] ?? "neutral"}>
                            {TOOL_STATUS_TEXT[state.status] ?? state.status} {state.status}
                          </Badge>
                          {state.capability ? (
                            <span className="tool-capability">能力 {state.capability}</span>
                          ) : null}
                          {state.phaseKey ? (
                            <span className="tool-capability">阶段 {state.phaseKey}</span>
                          ) : null}
                          {state.status === "failed" && state.error ? (
                            <span className="tool-error">错误：{state.error}</span>
                          ) : null}
                        </>
                      ) : calledCount > 0 ? (
                        <Badge tone="success">已调用 {calledCount} 次</Badge>
                      ) : (
                        <Badge tone="neutral">待调用</Badge>
                      )}
                    </div>
                  </div>
                );
              })}
            </div>
          </>
        ) : null}

        <div className="meeting-actions">
          {detail.status === MeetingStatus.Draft ? (
            <button
              type="button"
              className="btn btn-primary"
              onClick={() => {
                void handleStart();
              }}
              disabled={actionLoading !== null}
            >
              {actionLoading === "start" ? "提交中…" : "开始会议"}
            </button>
          ) : null}
          {detail.status === MeetingStatus.Running ? (
            <button
              type="button"
              className="btn btn-primary"
              onClick={() => {
                void handleStop();
              }}
              disabled={actionLoading !== null}
            >
              {actionLoading === "stop" ? "提交中…" : "结束并总结"}
            </button>
          ) : null}
          {detail.status === MeetingStatus.Failed ? (
            <button
              type="button"
              className="btn btn-primary"
              onClick={() => {
                void handleRetrySummary();
              }}
              disabled={actionLoading !== null}
            >
              {actionLoading === "retry" ? "正在重试总结…" : "重试总结"}
            </button>
          ) : null}
          {isAwaiting || isConfirmed ? (
            <button
              type="button"
              className="btn btn-secondary"
              onClick={() => {
                void handleExport();
              }}
              disabled={actionLoading !== null}
            >
              {actionLoading === "export" ? "导出中…" : "导出 JSON"}
            </button>
          ) : null}
          <button
            type="button"
            className="btn btn-secondary"
            onClick={() => {
              void handleRefresh();
            }}
            disabled={actionLoading !== null}
          >
            {actionLoading === "refresh" ? "刷新中…" : "刷新详情"}
          </button>
          <span className="ws-indicator">
            <span className={`ws-dot ${wsStatus}`} aria-hidden="true" />
            {wsStatus === "open"
              ? "实时连接已连接"
              : wsStatus === "connecting"
                ? "实时连接中…"
                : "实时连接已断开"}
          </span>
        </div>
      </header>

      {wsStatus === "closed" ? (
        <div className="ws-banner" role="status">
          实时连接已断开，正在重连…
        </div>
      ) : null}

      {actionError ? <Alert tone="error">{actionError}</Alert> : null}
      {notice ? <Alert tone="success">{notice}</Alert> : null}

      <section className="panel section" aria-label="阶段进度">
        <div className="section-head">
          <h2 className="section-title">
            阶段进度
            <span className="section-count">
              {MEETING_STATUS_TEXT[detail.status] ?? detail.status}
            </span>
          </h2>
        </div>
        <PhaseStepper phases={orderedPhases} currentPhaseKey={detail.currentPhaseKey} />
      </section>

      <section className="panel section" aria-label="讨论记录">
        <div className="section-head">
          <h2 className="section-title">
            讨论记录
            <span className="section-count">
              {detail.messages.length} 条已落库
              {streamingList.length > 0 ? ` · ${streamingList.length} 条正在发言` : ""}
            </span>
          </h2>
        </div>

        {discussionEmpty && detail.status === MeetingStatus.Draft ? (
          <EmptyBlock>
            会议尚未开始，点击「开始会议」后各参与人将按四阶段依次发言。
          </EmptyBlock>
        ) : discussionEmpty && detail.status === MeetingStatus.Failed ? (
          <EmptyBlock>该阶段暂无发言记录。</EmptyBlock>
        ) : (
          <div className="messages-wrap">
            <div
              className="messages"
              ref={messagesContainerRef}
              onScroll={handleMessagesScroll}
            >
              {orderedPhases.map((phase) => {
                const phaseMessages = detail.messages.filter(
                  (message) => message.phaseKey === phase.phaseKey,
                );
                const phaseStreaming = streamingList.filter(
                  (entry) => entry.phaseKey === phase.phaseKey,
                );
                const showArtifact =
                  Boolean(phase.artifact) ||
                  phase.status === "DONE" ||
                  phase.status === "SKIPPED";
                return (
                  <section
                    key={phase.id}
                    className="phase-block"
                    aria-label={`${phase.phaseName} 发言`}
                  >
                    <div className="phase-block-head">
                      <span className="phase-block-title">{phase.phaseName}</span>
                      <Badge tone="neutral">{phase.phaseKey}</Badge>
                      <PhaseStatusBadge status={phase.status} />
                      {detail.currentPhaseKey === phase.phaseKey ? (
                        <Badge tone="accent">当前阶段</Badge>
                      ) : null}
                    </div>

                    {phaseMessages.length === 0 && phaseStreaming.length === 0 ? (
                      <div className="phase-empty">该阶段暂无发言记录。</div>
                    ) : (
                      <>
                        {phaseMessages.map((message, index) => {
                          const showRound =
                            index === 0 ||
                            phaseMessages[index - 1].round !== message.round;
                          return (
                            <div key={message.id}>
                              {showRound ? (
                                <div className="round-divider">第 {message.round} 轮</div>
                              ) : null}
                              <MessageBubble
                                senderName={message.senderName}
                                role={message.role}
                                content={message.content}
                                phaseKey={message.phaseKey}
                                round={message.round}
                                senderType={message.senderType}
                                createdAt={message.createdAt}
                              />
                            </div>
                          );
                        })}
                        {phaseStreaming.map((entry) => (
                          <div key={entry.messageId} className="mt-8">
                            <MessageBubble
                              senderName={entry.senderName}
                              role={entry.role}
                              content={entry.content}
                              phaseKey={entry.phaseKey}
                              round={entry.round}
                              senderType="agent"
                              streaming
                            />
                          </div>
                        ))}
                      </>
                    )}

                    {showArtifact ? (
                      <div className="mt-8">
                        <PhaseArtifactCard phase={phase} />
                      </div>
                    ) : null}
                  </section>
                );
              })}
            </div>
            {showJumpButton ? (
              <button
                type="button"
                className="btn btn-secondary btn-sm jump-bottom"
                onClick={() => scrollToBottom(true)}
              >
                回到底部
              </button>
            ) : null}
          </div>
        )}
      </section>

      {detail.status === MeetingStatus.Summarizing ? (
        <section className="section" aria-label="总结生成中">
          <div className="panel">
            <LoadingBlock text="正在生成总结…" />
          </div>
        </section>
      ) : null}

      {detail.status === MeetingStatus.Failed ? (
        <section className="section" aria-label="会议失败">
          <Alert tone="error">会议总结失败，可点击「重试总结」重新生成。</Alert>
        </section>
      ) : null}

      {isAwaiting || isConfirmed ? (
        <section className="section" aria-label="总结与确认">
          <div className="section-head">
            <h2 className="section-title">
              {isConfirmed ? "开工任务清单" : "总结确认"}
              <span className="section-count">
                {isConfirmed ? "已确认开工" : "人工确认前可编辑总结、未决问题与待办"}
              </span>
            </h2>
          </div>
          <SummaryPanel
            meeting={detail}
            submitting={actionLoading === "confirm"}
            submitError=""
            onConfirm={(payload) => {
              void handleConfirm(payload);
            }}
          />
        </section>
      ) : null}

    </div>
  );
}
