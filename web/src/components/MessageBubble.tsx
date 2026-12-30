import type { PhaseKey, SenderType } from "@/lib/protocol";
import { formatTime, PHASE_KEY_TEXT } from "@/lib/labels";
import { Badge } from "./Badge";

export interface MessageBubbleProps {
  senderName: string;
  role?: string;
  content: string;
  phaseKey: PhaseKey;
  round: number;
  senderType?: SenderType;
  createdAt?: string;
  streaming?: boolean;
}

export default function MessageBubble({
  senderName,
  role,
  content,
  phaseKey,
  round,
  senderType = "agent",
  createdAt,
  streaming = false,
}: MessageBubbleProps) {
  const isSystem = senderType === "system";
  const isTool = senderType === "tool";
  const isStreaming = streaming && !isTool;
  const displayName = senderName.trim() || (isSystem ? "系统" : isTool ? "工具" : "智能体");
  const avatarText = displayName.slice(0, 1);
  const time = formatTime(createdAt);

  return (
    <div
      className={`msg${isSystem ? " msg-system" : ""}${isTool ? " msg-tool" : ""}${isStreaming ? " msg-streaming" : ""}`}
    >
      <span className="avatar" aria-hidden="true">
        {avatarText}
      </span>
      <div className="msg-body">
        <div className="msg-head">
          <span className="msg-name">{displayName}</span>
          {isTool ? <Badge tone="info">工具</Badge> : null}
          {role ? <span className="msg-role">{role}</span> : null}
          <Badge tone="neutral">
            {PHASE_KEY_TEXT[phaseKey] ?? phaseKey} {phaseKey}
          </Badge>
          <Badge tone="neutral">第 {round} 轮</Badge>
          {isStreaming ? <span className="typing-label">正在发言…</span> : null}
          {time ? <span className="msg-time">{time}</span> : null}
        </div>
        <div className="msg-content">
          {content}
          {isStreaming && content === "" ? <span className="muted">等待发言内容…</span> : null}
        </div>
      </div>
    </div>
  );
}
