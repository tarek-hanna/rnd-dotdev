package agent

import (
	"encoding/json"
	"errors"
	"testing"
	"time"
)

func TestValidation(t *testing.T) {
	t.Run("ValidateAgentKind", func(t *testing.T) {
		valid := map[string]AgentKind{
			"opencode":   AgentOpenCode,
			" OpenCode ": AgentOpenCode,
			"agy":        AgentAgy,
			"AGY":        AgentAgy,
			"copilot":    AgentCopilot,
		}
		for in, want := range valid {
			got, err := ValidateAgentKind(in)
			if err != nil {
				t.Fatalf("ValidateAgentKind(%q) unexpected error: %v", in, err)
			}
			if got != want {
				t.Fatalf("ValidateAgentKind(%q) = %q, want %q", in, got, want)
			}
		}
		for _, bad := range []string{"", "claude", "bash", "../opencode", "opencode;id"} {
			if _, err := ValidateAgentKind(bad); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("ValidateAgentKind(%q) err = %v, want ErrInvalidInput", bad, err)
			}
		}
	})

	t.Run("ValidateSessionID", func(t *testing.T) {
		if err := ValidateSessionID("0123456789abcdef"); err != nil {
			t.Fatalf("expected valid session id, got %v", err)
		}
		for _, bad := range []string{"", "0123456789abcde", "0123456789abcdef0", "0123456789ABCDEF", "0123456789abcdeg", "../0123456789ab"} {
			if err := ValidateSessionID(bad); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("ValidateSessionID(%q) err = %v, want ErrInvalidInput", bad, err)
			}
		}
	})

	t.Run("ValidateWorkspace", func(t *testing.T) {
		for _, ok := range []string{"alpha", "my-ws_01", "a"} {
			if err := ValidateWorkspace(ok); err != nil {
				t.Fatalf("ValidateWorkspace(%q) unexpected error: %v", ok, err)
			}
		}
		for _, bad := range []string{"", "../etc", "a/b", "a\\b", "BadCaps", "-leading"} {
			if err := ValidateWorkspace(bad); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("ValidateWorkspace(%q) err = %v, want ErrInvalidInput", bad, err)
			}
		}
	})

	t.Run("ValidateWorkdir", func(t *testing.T) {
		cases := map[string]string{
			"":                         "/workspace",
			"/workspace":               "/workspace",
			"/workspace/":              "/workspace",
			"/workspace/projects/repo": "/workspace/projects/repo",
			"/workspace//projects/./a": "/workspace/projects/a",
		}
		for in, want := range cases {
			got, err := ValidateWorkdir(in)
			if err != nil {
				t.Fatalf("ValidateWorkdir(%q) unexpected error: %v", in, err)
			}
			if got != want {
				t.Fatalf("ValidateWorkdir(%q) = %q, want %q", in, got, want)
			}
		}

		badDirs := []string{
			"/etc",
			"/etc/passwd",
			"/workspace2",
			"/workspace/..",
			"/workspace/projects/../../etc",
			"/workspace/a/../b",
			"workspace/projects",
			" /workspace",
			"/workspace ",
			"/workspace\n/etc",
			"/workspace\tprojects",
			"/workspace\x00foo",
			"/workspace\\projects",
		}
		for _, bad := range badDirs {
			if got, err := ValidateWorkdir(bad); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("ValidateWorkdir(%q) = (%q, %v), want ErrInvalidInput", bad, got, err)
			}
		}
	})
}

func TestDriversConfigAndCommands(t *testing.T) {
	oc, err := DriverFor(AgentOpenCode)
	if err != nil {
		t.Fatalf("DriverFor(opencode): %v", err)
	}
	if got := oc.Command(false); len(got) != 2 || got[0] != "opencode" || got[1] != "acp" {
		t.Fatalf("opencode command = %v", got)
	}
	if got := oc.LoginCommand("demo"); got != "dotdev agent -w demo opencode" {
		t.Fatalf("opencode login(demo) = %q", got)
	}
	if got := oc.LoginCommand(""); got != "dotdev agent opencode" {
		t.Fatalf("opencode login('') = %q", got)
	}
	if got := oc.ResumeCommand("demo", "ses-1"); got != "dotdev agent -w demo opencode -s 'ses-1'" {
		t.Fatalf("opencode resume = %q", got)
	}
	if got := oc.ResumeCommand("", "ses-1"); got != "dotdev agent opencode -s 'ses-1'" {
		t.Fatalf("opencode resume(no ws) = %q", got)
	}
	if got := oc.ResumeCommand("demo", ""); got != "dotdev agent -w demo opencode" {
		t.Fatalf("opencode resume(no id) = %q", got)
	}

	agy, err := DriverFor(AgentAgy)
	if err != nil {
		t.Fatalf("DriverFor(agy): %v", err)
	}
	if got := agy.Command(false); len(got) != 3 || got[0] != "agy" || got[1] != "acp" || got[2] != "--stdio" {
		t.Fatalf("agy command(false) = %v", got)
	}
	if got := agy.Command(true); len(got) != 4 || got[3] != "--dangerously-skip-permissions" {
		t.Fatalf("agy command(true) = %v", got)
	}
	if got := agy.LoginCommand("demo"); got != "dotdev agent -w demo agy" {
		t.Fatalf("agy login(demo) = %q", got)
	}
	if got := agy.ResumeCommand("demo", "agy-9"); got != "dotdev agent -w demo agy -r 'agy-9'" {
		t.Fatalf("agy resume = %q", got)
	}
	if got := agy.ResumeCommand("", "agy-9"); got != "dotdev agent agy -r 'agy-9'" {
		t.Fatalf("agy resume(no ws) = %q", got)
	}
	if got := agy.ResumeCommand("demo", ""); got != "dotdev agent -w demo agy" {
		t.Fatalf("agy resume(no id) = %q", got)
	}

	cp, err := DriverFor(AgentCopilot)
	if err != nil {
		t.Fatalf("DriverFor(copilot): %v", err)
	}
	if got := cp.Command(false); len(got) != 2 || got[0] != "copilot" || got[1] != "--acp" {
		t.Fatalf("copilot command = %v", got)
	}
	if got := cp.LoginCommand("demo"); got != "dotdev agent -w demo copilot" {
		t.Fatalf("copilot login(demo) = %q", got)
	}
	if got := cp.ResumeCommand("demo", "cp-42"); got != "dotdev agent -w demo copilot --resume='cp-42'" {
		t.Fatalf("copilot resume = %q", got)
	}
	if got := cp.ResumeCommand("", "cp-42"); got != "dotdev agent copilot --resume='cp-42'" {
		t.Fatalf("copilot resume(no ws) = %q", got)
	}
	if got := cp.ResumeCommand("demo", ""); got != "dotdev agent -w demo copilot" {
		t.Fatalf("copilot resume(no id) = %q", got)
	}

	// Verify shell metacharacters in native session ID and workspace are safely single-quoted.
	maliciousID := "foo'; touch /tmp/pwn #"
	wantQuoted := `'foo'"'"'; touch /tmp/pwn #'`
	if got := oc.ResumeCommand("demo", maliciousID); got != "dotdev agent -w demo opencode -s "+wantQuoted {
		t.Fatalf("opencode shell-quoted resume = %q", got)
	}
	if got := agy.ResumeCommand("demo", maliciousID); got != "dotdev agent -w demo agy -r "+wantQuoted {
		t.Fatalf("agy shell-quoted resume = %q", got)
	}
	if got := cp.ResumeCommand("demo", maliciousID); got != "dotdev agent -w demo copilot --resume="+wantQuoted {
		t.Fatalf("copilot shell-quoted resume = %q", got)
	}
	if got := oc.LoginCommand("bad;ws"); got != "dotdev agent -w 'bad;ws' opencode" {
		t.Fatalf("opencode shell-quoted workspace = %q", got)
	}

	caps := cp.ClientCapabilities(true)
	elicit := asMap(caps["elicitation"])
	if elicit == nil || asMap(elicit["form"]) == nil {
		t.Fatalf("copilot elicitation.form missing: %#v", caps)
	}
	meta := asMap(caps["_meta"])
	ghMeta := asMap(meta["github.com/copilot"])
	if ghMeta == nil {
		t.Fatalf("copilot _meta[github.com/copilot] missing: %#v", caps)
	}
	if interactive, _ := ghMeta["interactive"].(bool); !interactive {
		t.Fatalf("expected interactive=true, got %#v", ghMeta)
	}
	if autoRO, _ := ghMeta["approveReadOnlyShellCommands"].(bool); !autoRO {
		t.Fatalf("expected approveReadOnlyShellCommands=true, got %#v", ghMeta)
	}
	events, ok := ghMeta["events"].([]string)
	if !ok || len(events) != 3 {
		t.Fatalf("expected 3 copilot events, got %#v", ghMeta["events"])
	}

	if _, err := DriverFor(AgentKind("unknown")); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for unknown driver, got %v", err)
	}
}

func TestDriverParseUsageAndAuthError(t *testing.T) {
	agy, _ := DriverFor(AgentAgy)
	oc, _ := DriverFor(AgentOpenCode)
	cp, _ := DriverFor(AgentCopilot)

	// 1. agy delta `_meta.antigravity.turnUsage`
	deltaRaw := map[string]any{
		"_meta": map[string]any{
			"antigravity": map[string]any{
				"turnUsage": map[string]any{
					"inputTokens":      float64(1200),
					"outputTokens":     float64(340),
					"cachedReadTokens": float64(500),
					"reasoningTokens":  float64(80),
					"contextUsed":      float64(12000),
					"contextLimit":     float64(200000),
					"costUsd":          0.0125,
					"model":            "gemini-2.5-pro",
				},
			},
		},
	}
	tm, mode, ok := agy.ParseUsage(deltaRaw)
	if !ok || mode != UsageModeDelta {
		t.Fatalf("agy ParseUsage = (%+v, %q, %v), want delta/true", tm, mode, ok)
	}
	if tm.InputTokens != 1200 || tm.OutputTokens != 340 || tm.CachedReadTokens != 500 || tm.ReasoningTokens != 80 {
		t.Fatalf("unexpected delta tokens: %+v", tm)
	}
	if tm.ContextUsed != 12000 || tm.ContextLimit != 200000 || !tm.CostReported || tm.CostUSD != 0.0125 || tm.Model != "gemini-2.5-pro" {
		t.Fatalf("unexpected delta fields: %+v", tm)
	}

	// 2. Cumulative `usage_update` with cost object
	cumRaw := map[string]any{
		"sessionUpdate": "usage_update",
		"used":          float64(25000),
		"size":          float64(128000),
		"cost": map[string]any{
			"amount":   0.045,
			"currency": "USD",
		},
		"usage": map[string]any{
			"inputTokens":  float64(20000),
			"outputTokens": float64(5000),
		},
	}
	tm, mode, ok = oc.ParseUsage(cumRaw)
	if !ok || mode != UsageModeCumulative {
		t.Fatalf("opencode ParseUsage = (%+v, %q, %v), want cumulative/true", tm, mode, ok)
	}
	if tm.InputTokens != 20000 || tm.OutputTokens != 5000 || tm.ContextUsed != 25000 || tm.ContextLimit != 128000 || !tm.CostReported || tm.CostUSD != 0.045 {
		t.Fatalf("unexpected cumulative fields: %+v", tm)
	}

	// 3. `session/prompt` usage without cost (honest CostReported=false)
	noCostRaw := map[string]any{
		"stopReason": "end_turn",
		"usage": map[string]any{
			"inputTokens":   float64(400),
			"outputTokens":  float64(120),
			"thoughtTokens": float64(30),
		},
	}
	tm, mode, ok = cp.ParseUsage(noCostRaw)
	if !ok || mode != UsageModeCumulative {
		t.Fatalf("copilot ParseUsage = (%+v, %q, %v), want cumulative/true", tm, mode, ok)
	}
	if tm.CostReported || tm.CostUSD != 0 || tm.ReasoningTokens != 30 {
		t.Fatalf("expected CostReported=false and ReasoningTokens=30, got %+v", tm)
	}

	// 4. Empty / non-usage payload
	if _, _, ok := cp.ParseUsage(map[string]any{"stopReason": "end_turn"}); ok {
		t.Fatalf("expected ok=false for payload without usage fields")
	}

	// 5. Auth error classification
	if needsLogin, cmd := cp.ClassifyAuthError("Error: 401 Unauthorized - run gh auth login", ""); !needsLogin || cmd == "" {
		t.Fatalf("expected auth error classification, got (%v, %q)", needsLogin, cmd)
	}
	if needsLogin, cmd := oc.ClassifyAuthError("", "API key not set for provider"); !needsLogin || cmd == "" {
		t.Fatalf("expected auth error classification for rpcMsg, got (%v, %q)", needsLogin, cmd)
	}
	if needsLogin, _ := agy.ClassifyAuthError("syntax error near line 5", "internal error"); needsLogin {
		t.Fatalf("unexpected auth error classification for normal error")
	}
}

func TestSessionDetailJSONShadowing(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	sum := SessionSummary{
		ID:                  "0123456789abcdef",
		Workspace:           "demo",
		Agent:               AgentCopilot,
		Title:               "test",
		Workdir:             "/workspace",
		Status:              StatusWaitingInput,
		PendingApprovals:    1,
		PendingElicitations: 1,
		CreatedAt:           now,
		UpdatedAt:           now,
	}
	sumBytes, err := json.Marshal(sum)
	if err != nil {
		t.Fatalf("marshal summary: %v", err)
	}
	var sumMap map[string]any
	if err := json.Unmarshal(sumBytes, &sumMap); err != nil {
		t.Fatalf("unmarshal summary map: %v", err)
	}
	if v, ok := sumMap["pendingElicitations"].(float64); !ok || v != 1 {
		t.Fatalf("SessionSummary pendingElicitations = %#v, want 1", sumMap["pendingElicitations"])
	}

	detail := SessionDetail{
		SessionSummary: sum,
		Events:         []NormalizedEvent{},
		PendingPermissions: []PendingPermission{
			{RequestID: "r1", Kind: "execute", Summary: "run tests", CreatedAt: now},
		},
		PendingElicitationList: []PendingElicitation{
			{RequestID: "e1", Message: "choose target", CreatedAt: now},
		},
		ConfigOptions: []ConfigOption{},
	}
	detBytes, err := json.Marshal(detail)
	if err != nil {
		t.Fatalf("marshal detail: %v", err)
	}
	var detMap map[string]any
	if err := json.Unmarshal(detBytes, &detMap); err != nil {
		t.Fatalf("unmarshal detail map: %v", err)
	}
	if arr, ok := detMap["pendingElicitations"].([]any); !ok || len(arr) != 1 {
		t.Fatalf("SessionDetail pendingElicitations = %#v, want 1-element array", detMap["pendingElicitations"])
	}
	if arr, ok := detMap["pendingPermissions"].([]any); !ok || len(arr) != 1 {
		t.Fatalf("SessionDetail pendingPermissions = %#v, want 1-element array", detMap["pendingPermissions"])
	}
}
