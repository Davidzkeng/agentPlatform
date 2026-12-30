import {
  WS_CLIENT_MESSAGE_TYPES,
  WS_EVENT_TYPES,
  type ClientMessage,
  type ServerEvent,
} from "./protocol";

export type WSConnectionStatus = "connecting" | "open" | "closed";

export interface MeetingSocketOptions {
  onEvent: (event: ServerEvent) => void;
  onStatusChange?: (status: WSConnectionStatus) => void;
}

const KNOWN_EVENT_TYPES: ReadonlySet<string> = new Set(Object.values(WS_EVENT_TYPES));

function resolveWsUrl(): string {
  const explicit = process.env.NEXT_PUBLIC_WS_BASE;
  if (explicit && explicit.trim() !== "") {
    const trimmed = explicit.trim().replace(/\/+$/, "");
    try {
      const parsed = new URL(trimmed);
      if (parsed.pathname === "" || parsed.pathname === "/") {
        return `${trimmed}/ws`;
      }
    } catch {
      return trimmed;
    }
    return trimmed;
  }
  const apiBase = (process.env.NEXT_PUBLIC_API_BASE ?? "http://localhost:8080")
    .trim()
    .replace(/\/+$/, "");
  const wsBase = apiBase
    .replace(/^https:\/\//i, "wss://")
    .replace(/^http:\/\//i, "ws://");
  return `${wsBase}/ws`;
}

function isServerEvent(value: unknown): value is ServerEvent {
  if (typeof value !== "object" || value === null) {
    return false;
  }
  const record = value as Record<string, unknown>;
  return typeof record.type === "string" && KNOWN_EVENT_TYPES.has(record.type);
}

const INITIAL_RECONNECT_DELAY = 600;
const MAX_RECONNECT_DELAY = 8000;

export class MeetingSocket {
  private readonly options: MeetingSocketOptions;
  private socket: WebSocket | null = null;
  private meetingId = "";
  private closedByUser = false;
  private reconnectAttempts = 0;
  private reconnectTimer: ReturnType<typeof setTimeout> | null = null;
  private status: WSConnectionStatus = "connecting";
  private readyWaiters: Array<(ready: boolean) => void> = [];

  constructor(options: MeetingSocketOptions) {
    this.options = options;
    this.options.onStatusChange?.("connecting");
    this.open();
  }

  private setStatus(next: WSConnectionStatus): void {
    if (this.status === next) {
      return;
    }
    this.status = next;
    this.options.onStatusChange?.(next);
  }

  private flushReady(ready: boolean): void {
    const waiters = this.readyWaiters;
    this.readyWaiters = [];
    for (const resolve of waiters) {
      resolve(ready);
    }
  }

  private open(): void {
    if (this.closedByUser) {
      return;
    }
    let socket: WebSocket;
    try {
      socket = new WebSocket(resolveWsUrl());
    } catch {
      this.setStatus("closed");
      this.scheduleReconnect();
      return;
    }
    this.socket = socket;

    socket.onopen = () => {
      if (this.socket !== socket) {
        return;
      }
      this.reconnectAttempts = 0;
      this.setStatus("open");
      this.flushReady(true);
      if (this.meetingId) {
        this.send({
          type: WS_CLIENT_MESSAGE_TYPES.Subscribe,
          meetingId: this.meetingId,
        });
      }
    };

    socket.onmessage = (event: MessageEvent) => {
      if (this.socket !== socket) {
        return;
      }
      if (typeof event.data !== "string") {
        return;
      }
      let parsed: unknown;
      try {
        parsed = JSON.parse(event.data);
      } catch {
        return;
      }
      if (isServerEvent(parsed)) {
        this.options.onEvent(parsed);
      }
    };

    socket.onerror = () => {
      if (this.socket === socket) {
        try {
          socket.close();
        } catch {
          // 忽略关闭异常，交由 onclose 触发重连。
        }
      }
    };

    socket.onclose = () => {
      if (this.socket !== socket) {
        return;
      }
      this.socket = null;
      this.flushReady(false);
      if (this.closedByUser) {
        return;
      }
      this.setStatus("closed");
      this.scheduleReconnect();
    };
  }

  private scheduleReconnect(): void {
    if (this.closedByUser || this.reconnectTimer !== null) {
      return;
    }
    const delay = Math.min(
      INITIAL_RECONNECT_DELAY * 2 ** this.reconnectAttempts,
      MAX_RECONNECT_DELAY,
    );
    this.reconnectAttempts += 1;
    this.reconnectTimer = setTimeout(() => {
      this.reconnectTimer = null;
      this.open();
    }, delay);
  }

  private send(message: ClientMessage): void {
    if (!this.socket || this.socket.readyState !== WebSocket.OPEN) {
      return;
    }
    try {
      this.socket.send(JSON.stringify(message));
    } catch {
      // 发送失败时等待连接关闭后自动重连重订阅。
    }
  }

  subscribe(meetingId: string): void {
    const trimmed = meetingId.trim();
    if (!trimmed) {
      return;
    }
    this.meetingId = trimmed;
    if (this.socket && this.socket.readyState === WebSocket.OPEN) {
      this.send({ type: WS_CLIENT_MESSAGE_TYPES.Subscribe, meetingId: trimmed });
      this.flushReady(true);
      return;
    }
    if (!this.socket && !this.closedByUser && this.reconnectTimer === null) {
      this.open();
    }
  }

  unsubscribe(meetingId?: string): void {
    const target = meetingId ?? this.meetingId;
    if (target) {
      this.send({ type: WS_CLIENT_MESSAGE_TYPES.Unsubscribe, meetingId: target });
    }
    if (!meetingId || meetingId === this.meetingId) {
      this.meetingId = "";
    }
  }

  waitReady(timeoutMs: number): Promise<boolean> {
    if (
      this.status === "open" &&
      this.socket &&
      this.socket.readyState === WebSocket.OPEN
    ) {
      return Promise.resolve(true);
    }
    if (this.closedByUser) {
      return Promise.resolve(false);
    }
    return new Promise<boolean>((resolve) => {
      let settled = false;
      const finish = (ready: boolean) => {
        if (settled) {
          return;
        }
        settled = true;
        clearTimeout(timer);
        resolve(ready);
      };
      this.readyWaiters.push(finish);
      const timer = setTimeout(() => finish(false), timeoutMs);
    });
  }

  close(): void {
    this.closedByUser = true;
    this.flushReady(false);
    if (this.reconnectTimer !== null) {
      clearTimeout(this.reconnectTimer);
      this.reconnectTimer = null;
    }
    const socket = this.socket;
    this.socket = null;
    if (socket) {
      socket.onopen = null;
      socket.onmessage = null;
      socket.onerror = null;
      socket.onclose = null;
      try {
        socket.close();
      } catch {
        // 忽略关闭异常。
      }
    }
    this.status = "closed";
  }
}
