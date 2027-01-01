import { ApiError, triggerUnauthorized } from "./client";
import type {
  ActionResult,
  AgentFleetEvent,
  ApiErrorPayload,
  LogLevel,
  LogSource,
  NormalizedAgentEvent,
  WorkspaceAction,
} from "./types";

export interface StreamActionCallbacks {
  onLog: (line: string) => void;
  onDone: (result: ActionResult) => void;
  onError: (message: string) => void;
}

interface ParsedSseEvent {
  event: string;
  data: string;
}

function parseSseFrames(buffer: string, onEvent: (evt: ParsedSseEvent) => void): string {
  const normalized = buffer.replace(/\r\n/g, "\n");
  const frames = normalized.split("\n\n");
  const remainder = frames.pop() ?? "";

  for (const frame of frames) {
    if (frame.trim().length === 0) {
      continue;
    }

    let event = "message";
    const dataLines: string[] = [];

    for (const rawLine of frame.split("\n")) {
      if (rawLine.startsWith(":")) {
        continue;
      }
      if (rawLine.startsWith("event:")) {
        event = rawLine.slice(6).trim();
      } else if (rawLine.startsWith("data:")) {
        const value = rawLine.slice(5);
        dataLines.push(value.startsWith(" ") ? value.slice(1) : value);
      }
    }

    if (dataLines.length > 0) {
      onEvent({ event, data: dataLines.join("\n") });
    }
  }

  return remainder;
}

/**
 * Streams a workspace lifecycle action (`start`, `stop`, `restart`, `rebuild`) via POST SSE,
 * sending the required `X-Dotdev-CSRF: 1` header. Gracefully falls back if the server returns JSON.
 */
export async function streamWorkspaceAction(
  workspaceName: string,
  action: WorkspaceAction,
  callbacks: StreamActionCallbacks,
  signal?: AbortSignal,
): Promise<void> {
  const path = `/api/workspaces/${encodeURIComponent(workspaceName)}/${action}`;
  const response = await fetch(path, {
    method: "POST",
    headers: {
      Accept: "text/event-stream",
      "X-Dotdev-CSRF": "1",
    },
    credentials: "same-origin",
    signal,
  });

  if (!response.ok) {
    let message = response.statusText || `Action failed (${response.status})`;
    try {
      const payload = (await response.json()) as Partial<ApiErrorPayload>;
      if (typeof payload.error === "string" && payload.error.trim().length > 0) {
        message = payload.error;
      }
    } catch {
      // Ignore parse failures on non-JSON error responses.
    }

    if (response.status === 401) {
      triggerUnauthorized();
    }

    throw new ApiError(response.status, message);
  }

  const contentType = response.headers.get("content-type") ?? "";
  if (contentType.includes("application/json")) {
    const result = (await response.json()) as ActionResult;
    if (result.output) {
      for (const line of result.output.split("\n")) {
        if (line.length > 0) {
          callbacks.onLog(line);
        }
      }
    }
    const ok = result.ok ?? result.status === "ok";
    callbacks.onDone({
      ok,
      status: result.status,
      message: result.message || `${action} completed`,
    });
    return;
  }

  if (!response.body) {
    callbacks.onError("Connection closed before action completed");
    return;
  }

  const reader = response.body.getReader();
  const decoder = new TextDecoder();
  let buffer = "";
  let settled = false;

  const handleEvent = (evt: ParsedSseEvent) => {
    try {
      const parsed = JSON.parse(evt.data) as Record<string, unknown>;
      if (evt.event === "log") {
        const line = typeof parsed.line === "string" ? parsed.line : evt.data;
        callbacks.onLog(line);
      } else if (evt.event === "done") {
        settled = true;
        const ok =
          typeof parsed.ok === "boolean"
            ? parsed.ok
            : typeof parsed.status === "string"
              ? parsed.status === "ok"
              : true;
        callbacks.onDone({
          ok,
          status: typeof parsed.status === "string" ? parsed.status : ok ? "ok" : "error",
          message: typeof parsed.message === "string" ? parsed.message : `${action} completed`,
        });
      } else if (evt.event === "error") {
        settled = true;
        callbacks.onError(typeof parsed.error === "string" ? parsed.error : "Action failed");
      }
    } catch {
      if (evt.event === "log" || evt.event === "message") {
        callbacks.onLog(evt.data);
      } else if (evt.event === "error") {
        settled = true;
        callbacks.onError(evt.data);
      } else if (evt.event === "done") {
        settled = true;
        callbacks.onDone({ ok: true, message: evt.data || `${action} completed` });
      }
    }
  };

  try {
    let done = false;
    while (!done) {
      const chunk = await reader.read();
      done = chunk.done;
      if (chunk.value) {
        buffer += decoder.decode(chunk.value, { stream: true });
        buffer = parseSseFrames(buffer, handleEvent);
      }
    }

    buffer += decoder.decode();
    if (buffer.trim().length > 0) {
      parseSseFrames(`${buffer}\n\n`, handleEvent);
    }

    if (!settled && !signal?.aborted) {
      callbacks.onError("Connection closed before action completed");
    }
  } finally {
    reader.releaseLock();
  }
}

export interface LogStreamOptions {
  workspace: string;
  source: LogSource;
  level: LogLevel;
  lines: number;
}

export interface LogStreamHandlers {
  onOpen?: () => void;
  onLog: (line: string) => void;
  onError: (message: string) => void;
}

export function buildLogsStreamUrl(options: LogStreamOptions): string {
  const params = new URLSearchParams();
  if (options.workspace.trim().length > 0) {
    params.set("workspace", options.workspace.trim());
  }
  if (options.source) {
    params.set("source", options.source);
  }
  if (options.level) {
    params.set("level", options.level);
  }
  params.set("lines", String(options.lines));
  return `/api/logs/stream?${params.toString()}`;
}

export function subscribeLogStream(
  options: LogStreamOptions,
  handlers: LogStreamHandlers,
): () => void {
  const url = buildLogsStreamUrl(options);
  const source = new EventSource(url);

  source.addEventListener("open", () => {
    handlers.onOpen?.();
  });

  source.addEventListener("log", (event: Event) => {
    const messageEvent = event as MessageEvent<string>;
    if (typeof messageEvent.data !== "string") {
      return;
    }
    try {
      const parsed = JSON.parse(messageEvent.data) as { line?: string };
      if (typeof parsed.line === "string") {
        handlers.onLog(parsed.line);
        return;
      }
    } catch {
      // Raw fallback when payload is not JSON.
    }
    handlers.onLog(messageEvent.data);
  });

  source.addEventListener("done", () => {
    source.close();
  });

  source.addEventListener("error", (event: Event) => {
    const messageEvent = event as MessageEvent<string>;
    if (typeof messageEvent.data === "string" && messageEvent.data.length > 0) {
      try {
        const parsed = JSON.parse(messageEvent.data) as { error?: string };
        handlers.onError(parsed.error ?? "Log stream error");
        return;
      } catch {
        handlers.onError(messageEvent.data);
        return;
      }
    }

    if (source.readyState === EventSource.CLOSED) {
      handlers.onError("Log stream closed by server");
    } else if (source.readyState === EventSource.CONNECTING) {
      handlers.onError("Connection lost — reconnecting...");
    }
  });

  return () => {
    source.close();
  };
}

export interface AgentSessionStreamHandlers {
  onOpen?: () => void;
  onEvent: (event: NormalizedAgentEvent) => void;
  onError?: (message: string, reconnecting: boolean) => void;
}

export function buildAgentSessionStreamUrl(
  workspace: string,
  sessionId: string,
  afterSeq?: number,
): string {
  const base = `/api/workspaces/${encodeURIComponent(workspace)}/agents/sessions/${encodeURIComponent(sessionId)}/stream`;
  if (afterSeq !== undefined && afterSeq > 0) {
    return `${base}?afterSeq=${encodeURIComponent(String(afterSeq))}`;
  }
  return base;
}

export function subscribeAgentSessionStream(
  workspace: string,
  sessionId: string,
  handlers: AgentSessionStreamHandlers,
  afterSeq?: number,
): () => void {
  if (typeof EventSource === "undefined") {
    return () => {};
  }

  const url = buildAgentSessionStreamUrl(workspace, sessionId, afterSeq);
  const source = new EventSource(url);

  source.addEventListener("open", () => {
    handlers.onOpen?.();
  });

  source.addEventListener("event", (raw: Event) => {
    const messageEvent = raw as MessageEvent<string>;
    if (typeof messageEvent.data !== "string" || messageEvent.data.length === 0) {
      return;
    }
    try {
      const parsed = JSON.parse(messageEvent.data) as NormalizedAgentEvent;
      if (parsed && typeof parsed.type === "string") {
        handlers.onEvent(parsed);
      }
    } catch {
      // Ignore malformed SSE payloads.
    }
  });

  source.addEventListener("error", (raw: Event) => {
    const messageEvent = raw as MessageEvent<string>;
    if (typeof messageEvent.data === "string" && messageEvent.data.length > 0) {
      try {
        const parsed = JSON.parse(messageEvent.data) as { error?: string };
        handlers.onError?.(parsed.error ?? "Agent stream error", false);
        return;
      } catch {
        handlers.onError?.(messageEvent.data, false);
        return;
      }
    }

    if (source.readyState === EventSource.CLOSED) {
      handlers.onError?.("Session stream closed by server", false);
    } else if (source.readyState === EventSource.CONNECTING) {
      handlers.onError?.("Connection lost — reconnecting…", true);
    }
  });

  return () => {
    source.close();
  };
}

export interface AgentFleetStreamHandlers {
  onOpen?: () => void;
  onFleet: (event: AgentFleetEvent) => void;
  onError?: (message: string, reconnecting: boolean) => void;
}

export function subscribeAgentFleetStream(handlers: AgentFleetStreamHandlers): () => void {
  if (typeof EventSource === "undefined") {
    return () => {};
  }

  const source = new EventSource("/api/agents/stream");

  source.addEventListener("open", () => {
    handlers.onOpen?.();
  });

  source.addEventListener("fleet", (raw: Event) => {
    const messageEvent = raw as MessageEvent<string>;
    if (typeof messageEvent.data !== "string" || messageEvent.data.length === 0) {
      return;
    }
    try {
      const parsed = JSON.parse(messageEvent.data) as AgentFleetEvent;
      if (parsed && typeof parsed.type === "string") {
        handlers.onFleet(parsed);
      }
    } catch {
      // Ignore malformed fleet SSE payloads.
    }
  });

  source.addEventListener("error", (raw: Event) => {
    const messageEvent = raw as MessageEvent<string>;
    if (typeof messageEvent.data === "string" && messageEvent.data.length > 0) {
      try {
        const parsed = JSON.parse(messageEvent.data) as { error?: string };
        handlers.onError?.(parsed.error ?? "Fleet stream error", false);
        return;
      } catch {
        handlers.onError?.(messageEvent.data, false);
        return;
      }
    }

    if (source.readyState === EventSource.CLOSED) {
      handlers.onError?.("Agent fleet stream closed", false);
    } else if (source.readyState === EventSource.CONNECTING) {
      handlers.onError?.("Reconnecting to agent fleet…", true);
    }
  });

  return () => {
    source.close();
  };
}
