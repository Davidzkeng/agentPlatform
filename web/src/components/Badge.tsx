import type { ReactNode } from "react";
import type {
  ActionItemStatus,
  MeetingStatus,
  PhaseStatus,
  Priority,
  Protocol,
} from "@/lib/protocol";
import {
  ACTION_ITEM_STATUS_TEXT,
  ACTION_ITEM_STATUS_TONE,
  MEETING_STATUS_TEXT,
  MEETING_STATUS_TONE,
  PHASE_STATUS_TEXT,
  PHASE_STATUS_TONE,
  PRIORITY_TEXT,
  PRIORITY_TONE,
  PROTOCOL_TEXT,
  type BadgeTone,
} from "@/lib/labels";

export function Badge({
  children,
  tone = "neutral",
  title,
}: {
  children: ReactNode;
  tone?: BadgeTone;
  title?: string;
}) {
  return (
    <span className={`badge badge-${tone}`} title={title}>
      {children}
    </span>
  );
}

export function MeetingStatusBadge({ status }: { status: MeetingStatus }) {
  return (
    <Badge tone={MEETING_STATUS_TONE[status] ?? "neutral"}>
      {MEETING_STATUS_TEXT[status] ?? status} {status}
    </Badge>
  );
}

export function ProtocolBadge({ protocol }: { protocol: Protocol }) {
  return (
    <Badge tone="accent">
      {PROTOCOL_TEXT[protocol] ?? protocol} {protocol}
    </Badge>
  );
}

export function PhaseStatusBadge({ status }: { status: PhaseStatus }) {
  return (
    <Badge tone={PHASE_STATUS_TONE[status] ?? "neutral"}>
      {PHASE_STATUS_TEXT[status] ?? status} {status}
    </Badge>
  );
}

export function ActionItemStatusBadge({ status }: { status: ActionItemStatus }) {
  return (
    <Badge tone={ACTION_ITEM_STATUS_TONE[status] ?? "neutral"}>
      {ACTION_ITEM_STATUS_TEXT[status] ?? status} {status}
    </Badge>
  );
}

export function PriorityBadge({ priority }: { priority: Priority }) {
  return (
    <Badge tone={PRIORITY_TONE[priority] ?? "neutral"}>
      {PRIORITY_TEXT[priority] ?? priority}
    </Badge>
  );
}
