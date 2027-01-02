import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { AgentSessionDetail, AgentSessionMetrics, NormalizedAgentEvent } from "../api/types";
import { AuthProvider } from "../context/AuthContext";
import { RouterProvider } from "../context/RouterContext";
import { ToastProvider } from "../context/ToastContext";
import {
  AgentSessionPage,
  applyStreamEvent,
  computeMetricsBaseline,
  mergeConfigUpdateSnapshot,
} from "./AgentSessionPage";

function makeMetrics(overrides: Partial<AgentSessionMetrics> = {}): AgentSessionMetrics {
  return {
    turns: 0,
    inputTokens: 0,
    outputTokens: 0,
    cachedReadTokens: 0,
    reasoningTokens: 0,
    contextUsed: 0,
    contextLimit: 0,
    costUsd: 0,
    costReported: false,
    durationMs: 0,
    toolCalls: 0,
    toolErrors: 0,
    ...overrides,
  };
}

function makeDetail(overrides: Partial<AgentSessionDetail> = {}): AgentSessionDetail {
  return {
    id: "sess-1",
    workspace: "api-service",
    agent: "opencode",
    title: "Test session",
    workdir: "/workspace/projects/api-service",
    status: "working",
    supportsSteering: true,
    pendingApprovals: 0,
    pendingPermissions: [],
    pendingElicitations: [],
    configOptions: [],
    events: [],
    metrics: makeMetrics(),
    createdAt: "2027-01-01T10:00:00Z",
    updatedAt: "2027-01-01T10:00:00Z",
    ...overrides,
  };
}

function makeMetricsEvent(
  seq: number,
  turnId: string,
  data: Record<string, unknown>,
): NormalizedAgentEvent {
  return {
    seq,
    type: "metrics.turn",
    timestamp: `2027-01-01T10:00:${String(seq).padStart(2, "0")}Z`,
    turnId,
    data: {
      turnId,
      ...data,
    },
  };
}

describe("AgentSessionPage live metrics.turn aggregation", () => {
  it("upserts snapshots per turnId and sums distinct cumulative turns instead of taking max or double-counting turns", () => {
    const initial = makeDetail();
    const baseline = computeMetricsBaseline(initial.metrics, initial.events);

    const events: NormalizedAgentEvent[] = [
      // Turn 1: mid-turn usage update, then finalization snapshot (500 input tokens)
      makeMetricsEvent(1, "turn-0001", {
        usageMode: "cumulative",
        inputTokens: 300,
        outputTokens: 60,
        cachedReadTokens: 100,
        reasoningTokens: 20,
        contextUsed: 360,
        contextLimit: 200000,
        costUsd: 0.01,
        costReported: true,
        durationMs: 0,
        toolCalls: 1,
        toolErrors: 0,
      }),
      makeMetricsEvent(2, "turn-0001", {
        usageMode: "cumulative",
        inputTokens: 500,
        outputTokens: 140,
        cachedReadTokens: 150,
        reasoningTokens: 35,
        contextUsed: 640,
        contextLimit: 200000,
        costUsd: 0.02,
        costReported: true,
        durationMs: 1200,
        toolCalls: 2,
        toolErrors: 0,
      }),
      // Turn 2: mid-turn usage update, then finalization snapshot (700 input tokens)
      makeMetricsEvent(3, "turn-0002", {
        usageMode: "cumulative",
        inputTokens: 420,
        outputTokens: 90,
        cachedReadTokens: 200,
        reasoningTokens: 10,
        contextUsed: 1150,
        contextLimit: 200000,
        costUsd: 0.015,
        costReported: true,
        durationMs: 0,
        toolCalls: 1,
        toolErrors: 0,
      }),
      makeMetricsEvent(4, "turn-0002", {
        usageMode: "cumulative",
        inputTokens: 700,
        outputTokens: 210,
        cachedReadTokens: 300,
        reasoningTokens: 50,
        contextUsed: 1550,
        contextLimit: 200000,
        costUsd: 0.03,
        costReported: true,
        durationMs: 2300,
        toolCalls: 3,
        toolErrors: 1,
      }),
    ];

    const finalDetail = events.reduce(
      (state, evt) => applyStreamEvent(state, evt, baseline),
      initial,
    );

    expect(finalDetail.metrics.turns).toBe(2);
    expect(finalDetail.metrics.inputTokens).toBe(1200);
    expect(finalDetail.metrics.outputTokens).toBe(350);
    expect(finalDetail.metrics.cachedReadTokens).toBe(450);
    expect(finalDetail.metrics.reasoningTokens).toBe(85);
    expect(finalDetail.metrics.contextUsed).toBe(1550);
    expect(finalDetail.metrics.contextLimit).toBe(200000);
    expect(finalDetail.metrics.costUsd).toBeCloseTo(0.05, 6);
    expect(finalDetail.metrics.costReported).toBe(true);
    expect(finalDetail.metrics.durationMs).toBe(3500);
    expect(finalDetail.metrics.toolCalls).toBe(5);
    expect(finalDetail.metrics.toolErrors).toBe(1);
  });

  it("does not double-count delta-mode multi-snapshot updates for the same turn", () => {
    const initial = makeDetail();

    const snap1 = makeMetricsEvent(1, "turn-0001", {
      usageMode: "delta",
      inputTokens: 450,
      outputTokens: 100,
      cachedReadTokens: 200,
      reasoningTokens: 40,
      contextUsed: 550,
      contextLimit: 128000,
      costUsd: 0,
      costReported: false,
      durationMs: 0,
      toolCalls: 1,
      toolErrors: 0,
    });
    const snap2 = makeMetricsEvent(2, "turn-0001", {
      usageMode: "delta",
      inputTokens: 600,
      outputTokens: 180,
      cachedReadTokens: 250,
      reasoningTokens: 75,
      contextUsed: 780,
      contextLimit: 128000,
      costUsd: 0,
      costReported: false,
      durationMs: 1850,
      toolCalls: 2,
      toolErrors: 1,
    });

    const after1 = applyStreamEvent(initial, snap1);
    const after2 = applyStreamEvent(after1, snap2);
    // Replaying an already-seen sequence number is also idempotent.
    const afterDup = applyStreamEvent(after2, snap2);

    expect(afterDup.metrics).toMatchObject({
      turns: 1,
      inputTokens: 600,
      outputTokens: 180,
      cachedReadTokens: 250,
      reasoningTokens: 75,
      contextUsed: 780,
      contextLimit: 128000,
      costUsd: 0,
      costReported: false,
      durationMs: 1850,
      toolCalls: 2,
      toolErrors: 1,
    });
  });

  it("preserves baseline turns already reflected in initial session detail without matching events", () => {
    const initial = makeDetail({
      events: [],
      metrics: makeMetrics({
        turns: 1,
        inputTokens: 500,
        outputTokens: 120,
        cachedReadTokens: 100,
        reasoningTokens: 15,
        contextUsed: 620,
        contextLimit: 200000,
        costUsd: 0.02,
        costReported: true,
        durationMs: 1000,
        toolCalls: 2,
        toolErrors: 0,
        toolCounts: { read: 2 },
      }),
    });
    const baseline = computeMetricsBaseline(initial.metrics, initial.events);

    const turn2Snap1 = makeMetricsEvent(10, "turn-0002", {
      usageMode: "cumulative",
      inputTokens: 700,
      outputTokens: 150,
      cachedReadTokens: 50,
      reasoningTokens: 25,
      contextUsed: 1470,
      contextLimit: 200000,
      costUsd: 0.03,
      costReported: true,
      durationMs: 0,
      toolCalls: 1,
      toolErrors: 0,
    });
    const turn2Snap2 = makeMetricsEvent(11, "turn-0002", {
      usageMode: "cumulative",
      inputTokens: 700,
      outputTokens: 200,
      cachedReadTokens: 80,
      reasoningTokens: 30,
      contextUsed: 0,
      contextLimit: 0,
      costUsd: 0.04,
      costReported: true,
      durationMs: 1600,
      toolCalls: 3,
      toolErrors: 1,
    });

    const after1 = applyStreamEvent(initial, turn2Snap1, baseline);
    const after2 = applyStreamEvent(after1, turn2Snap2, baseline);

    expect(after2.metrics.turns).toBe(2);
    expect(after2.metrics.inputTokens).toBe(1200);
    expect(after2.metrics.outputTokens).toBe(320);
    expect(after2.metrics.cachedReadTokens).toBe(180);
    expect(after2.metrics.reasoningTokens).toBe(45);
    expect(after2.metrics.contextUsed).toBe(1470);
    expect(after2.metrics.contextLimit).toBe(200000);
    expect(after2.metrics.costUsd).toBeCloseTo(0.06, 6);
    expect(after2.metrics.costReported).toBe(true);
    expect(after2.metrics.durationMs).toBe(2600);
    expect(after2.metrics.toolCalls).toBe(5);
    expect(after2.metrics.toolErrors).toBe(1);
    expect(after2.metrics.toolCounts).toEqual({ read: 2 });

    // Also verify standalone applyStreamEvent without explicit baseline produces identical totals.
    const standalone = applyStreamEvent(applyStreamEvent(initial, turn2Snap1), turn2Snap2);
    expect(standalone.metrics).toEqual(after2.metrics);
  });

  it("clears lastError, needsLogin, and loginCommand on recovery stream events", () => {
    const errored = makeDetail({
      status: "failed",
      lastError: "unknown model key MODEL_PLACEHOLDER_M532: model not found",
      needsLogin: true,
      loginCommand: "dotdev agent -w api-service agy",
    });

    const recoveredViaStatus = applyStreamEvent(errored, {
      seq: 5,
      type: "session.status",
      timestamp: "2027-01-01T10:02:00Z",
      data: {
        status: "idle",
        lastError: "",
        needsLogin: false,
        loginCommand: "",
      },
    });
    expect(recoveredViaStatus.status).toBe("idle");
    expect(recoveredViaStatus.lastError).toBe("");
    expect(recoveredViaStatus.needsLogin).toBe(false);
    expect(recoveredViaStatus.loginCommand).toBe("");

    const recoveredViaConfig = applyStreamEvent(
      makeDetail({
        status: "idle",
        lastError: "unknown model key MODEL_PLACEHOLDER_M532: model not found",
      }),
      {
        seq: 6,
        type: "config.updated",
        timestamp: "2027-01-01T10:03:00Z",
        data: {
          model: "gemini-4-neon",
          lastError: "",
          needsLogin: false,
          loginCommand: "",
        },
      },
    );
    expect(recoveredViaConfig.model).toBe("gemini-4-neon");
    expect(recoveredViaConfig.lastError).toBe("");
  });

  it("ignores stale PATCH config snapshots older than the current streamed event sequence", () => {
    const streamedWorking = makeDetail({
      status: "working",
      model: "gemini-4-neon",
      events: [
        { seq: 4, type: "config.updated", timestamp: "2027-01-01T10:01:00Z", data: {} },
        {
          seq: 5,
          type: "session.status",
          timestamp: "2027-01-01T10:01:05Z",
          data: { status: "working" },
        },
      ],
    });
    const stalePatchResponse = makeDetail({
      status: "idle",
      model: "gemini-4-neon",
      events: [{ seq: 4, type: "config.updated", timestamp: "2027-01-01T10:01:00Z", data: {} }],
    });

    const merged = mergeConfigUpdateSnapshot(streamedWorking, stalePatchResponse);
    expect(merged.status).toBe("working");
    expect(merged).toBe(streamedWorking);
  });
});

function resolveRequestUrl(input: RequestInfo | URL): string {
  if (typeof input === "string") {
    return input;
  }
  if (input instanceof URL) {
    return input.toString();
  }
  return input.url;
}

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

function mockMatchMedia(coarsePointer: boolean) {
  Object.defineProperty(window, "matchMedia", {
    writable: true,
    configurable: true,
    value: vi.fn().mockImplementation((query: string) => ({
      matches: query === "(pointer: coarse)" ? coarsePointer : false,
      media: query,
      onchange: null,
      addListener: vi.fn(),
      removeListener: vi.fn(),
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
      dispatchEvent: vi.fn(),
    })),
  });
}

function renderSessionPage() {
  return render(
    <RouterProvider>
      <AuthProvider>
        <ToastProvider>
          <AgentSessionPage workspaceName="api-service" sessionId="sess-1" />
        </ToastProvider>
      </AuthProvider>
    </RouterProvider>,
  );
}

describe("AgentSessionPage UI rendering, composer, and model selection", () => {
  beforeEach(() => {
    Element.prototype.scrollIntoView = vi.fn();
    mockMatchMedia(false);
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("renders assistant messages with Markdown (headings, bold, code block, GFM table)", async () => {
    const markdownReply = [
      "## Summary",
      "",
      "Updated **auth middleware** cleanly.",
      "",
      "```go",
      "func Handle() error { return nil }",
      "```",
      "",
      "| File | Result |",
      "| --- | --- |",
      "| auth.go | Passed |",
    ].join("\n");

    const session = makeDetail({
      status: "idle",
      events: [
        {
          seq: 1,
          type: "message.complete",
          timestamp: "2027-01-01T10:00:01Z",
          data: { role: "user", text: "Line one\nLine two" },
        },
        {
          seq: 2,
          type: "message.complete",
          timestamp: "2027-01-01T10:00:02Z",
          data: { role: "assistant", text: markdownReply },
        },
      ],
    });

    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = resolveRequestUrl(input);
      if (url.endsWith("/api/auth/me")) {
        return jsonResponse({
          authenticated: true,
          readOnly: false,
          hostCapabilities: { editors: false },
        });
      }
      if (url.endsWith("/api/workspaces/api-service/agents/sessions/sess-1")) {
        return jsonResponse(session);
      }
      if (url.endsWith("/api/workspaces/api-service/agents/sessions/sess-1/diff")) {
        return jsonResponse({
          workdir: session.workdir,
          status: "",
          diff: "",
          truncated: false,
          filesChanged: 0,
          linesAdded: 0,
          linesRemoved: 0,
        });
      }
      return jsonResponse({ error: `unexpected ${url}` }, 404);
    });

    renderSessionPage();

    expect(await screen.findByRole("heading", { level: 2, name: "Summary" })).toBeInTheDocument();
    expect(screen.getByText("auth middleware").tagName).toBe("STRONG");
    expect(screen.getByText("go")).toBeInTheDocument();
    expect(screen.getByText("func Handle() error { return nil }")).toBeInTheDocument();
    expect(screen.getByRole("table")).toBeInTheDocument();
    expect(screen.getByRole("cell", { name: "auth.go" })).toBeInTheDocument();
    expect(screen.getByRole("cell", { name: "Passed" })).toBeInTheDocument();
  });

  it("submits on Enter on desktop, keeps newline on Shift+Enter, and skips Enter submit on coarse pointer", async () => {
    const promptBodies: unknown[] = [];
    const session = makeDetail({ status: "idle" });

    vi.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
      const url = resolveRequestUrl(input);
      if (url.endsWith("/api/auth/me")) {
        return jsonResponse({
          authenticated: true,
          readOnly: false,
          hostCapabilities: { editors: false },
        });
      }
      if (url.endsWith("/api/workspaces/api-service/agents/sessions/sess-1")) {
        return jsonResponse(session);
      }
      if (url.endsWith("/api/workspaces/api-service/agents/sessions/sess-1/diff")) {
        return jsonResponse({
          workdir: session.workdir,
          status: "",
          diff: "",
          truncated: false,
          filesChanged: 0,
          linesAdded: 0,
          linesRemoved: 0,
        });
      }
      if (
        url.endsWith("/api/workspaces/api-service/agents/sessions/sess-1/prompt") &&
        init?.method === "POST"
      ) {
        promptBodies.push(JSON.parse(String(init.body)));
        return jsonResponse({ status: "ok", turnId: "turn-1" });
      }
      return jsonResponse({ error: `unexpected ${url}` }, 404);
    });

    renderSessionPage();

    const textarea = await screen.findByLabelText("Prompt message");

    // Shift+Enter should NOT submit on desktop
    fireEvent.change(textarea, { target: { value: "Line 1" } });
    fireEvent.keyDown(textarea, { key: "Enter", shiftKey: true });
    expect(promptBodies).toHaveLength(0);

    // Plain Enter submits on desktop
    fireEvent.keyDown(textarea, { key: "Enter" });
    await waitFor(() => {
      expect(promptBodies).toEqual([{ prompt: "Line 1" }]);
    });

    // Coarse pointer (mobile touch keyboard) lets plain Enter insert newline without submitting
    mockMatchMedia(true);
    fireEvent.change(textarea, { target: { value: "Mobile draft" } });
    fireEvent.keyDown(textarea, { key: "Enter" });
    expect(promptBodies).toHaveLength(1);
  });

  it("renders model selector in composer toolbar, flags unknown model, and patches config on switch", async () => {
    const patchBodies: unknown[] = [];
    const session = makeDetail({
      status: "failed",
      model: "MODEL_PLACEHOLDER_M532",
      lastError: "Unknown model: MODEL_PLACEHOLDER_M532",
      configOptions: [
        {
          id: "model",
          category: "model",
          label: "Model",
          currentValue: "MODEL_PLACEHOLDER_M532",
          options: [
            { value: "gemini-2.5-pro", label: "Gemini 2.5 Pro" },
            { value: "claude-sonnet-4", label: "Claude Sonnet 4" },
          ],
        },
        {
          id: "thought_level",
          category: "thought_level",
          label: "Thinking",
          currentValue: "medium",
          options: [
            { value: "low", label: "Low" },
            { value: "medium", label: "Medium" },
          ],
        },
        {
          id: "mode",
          category: "mode",
          label: "Mode",
          currentValue: "default",
          options: [
            { value: "default", label: "Default" },
            { value: "accept-edits", label: "Accept edits" },
            { value: "plan", label: "Plan" },
            { value: "dangerously-skip-permissions", label: "Skip permissions" },
          ],
        },
      ],
    });

    vi.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
      const url = resolveRequestUrl(input);
      if (url.endsWith("/api/auth/me")) {
        return jsonResponse({
          authenticated: true,
          readOnly: false,
          hostCapabilities: { editors: false },
        });
      }
      if (url.endsWith("/api/workspaces/api-service/agents/sessions/sess-1")) {
        return jsonResponse(session);
      }
      if (url.endsWith("/api/workspaces/api-service/agents/sessions/sess-1/diff")) {
        return jsonResponse({
          workdir: session.workdir,
          status: "",
          diff: "",
          truncated: false,
          filesChanged: 0,
          linesAdded: 0,
          linesRemoved: 0,
        });
      }
      if (
        url.endsWith("/api/workspaces/api-service/agents/sessions/sess-1/config") &&
        init?.method === "PATCH"
      ) {
        const body = JSON.parse(String(init.body)) as { configId: string; value: string };
        patchBodies.push(body);
        return jsonResponse({
          ...session,
          model: body.value,
          configOptions: session.configOptions.map((opt) =>
            opt.id === body.configId ? { ...opt, currentValue: body.value } : opt,
          ),
        });
      }
      return jsonResponse({ error: `unexpected ${url}` }, 404);
    });

    renderSessionPage();

    const quickBar = await screen.findByLabelText("Session quick settings");
    const textarea = screen.getByLabelText("Prompt message");
    expect(
      Boolean(textarea.compareDocumentPosition(quickBar) & Node.DOCUMENT_POSITION_FOLLOWING),
    ).toBe(true);
    expect(screen.queryByText("Session Configuration")).not.toBeInTheDocument();

    const modelSelect = within(quickBar).getByLabelText("Model") as HTMLSelectElement;

    expect(modelSelect.value).toBe("MODEL_PLACEHOLDER_M532");
    expect(modelSelect.className).toContain("border-amber-500/70");

    const unknownOption = within(modelSelect).getByRole("option", {
      name: "Unknown (MODEL_PLACEHOLDER_M532) — select a valid option",
    }) as HTMLOptionElement;
    expect(unknownOption.disabled).toBe(true);

    // Inline recovery hint should appear in the unknown-model error banner
    expect(
      screen.getByText("Pick a supported model in the selector below and resend your prompt."),
    ).toBeInTheDocument();

    // Switching even to the first valid option must trigger PATCH .../config
    fireEvent.change(modelSelect, { target: { value: "gemini-2.5-pro" } });

    await waitFor(() => {
      expect(patchBodies).toEqual([{ configId: "model", value: "gemini-2.5-pro" }]);
    });

    await waitFor(() => {
      expect(modelSelect.value).toBe("gemini-2.5-pro");
    });

    // Switching Mode to dangerously-skip-permissions applies caution styling and calls PATCH .../config
    const modeSelect = within(quickBar).getByLabelText("Mode") as HTMLSelectElement;
    fireEvent.change(modeSelect, { target: { value: "dangerously-skip-permissions" } });

    await waitFor(() => {
      expect(patchBodies).toContainEqual({
        configId: "mode",
        value: "dangerously-skip-permissions",
      });
    });
    await waitFor(() => {
      expect(modeSelect.value).toBe("dangerously-skip-permissions");
      expect(modeSelect.className).toContain("border-rose-500/60");
    });
  });
});
