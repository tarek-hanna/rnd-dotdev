package agent

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

var safeShellArgRe = regexp.MustCompile(`^[a-zA-Z0-9._-]+$`)

// shellQuote wraps s in POSIX single quotes, escaping embedded single quotes safely.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'"'"'`) + "'"
}

func safeWorkspaceArg(ws string) string {
	if safeShellArgRe.MatchString(ws) {
		return ws
	}
	return shellQuote(ws)
}

// Driver encapsulates the thin agent-specific ACP launch, capability, usage,
// and error classification behavior for opencode, agy, and copilot.
type Driver interface {
	Kind() AgentKind
	Command(autoApprove bool) []string
	ClientCapabilities(autoApprove bool) map[string]any
	ResumeCommand(workspace, nativeSessionID string) string
	LoginCommand(workspace string) string
	ParseUsage(raw map[string]any) (usage TurnMetrics, mode string, ok bool)
	ClassifyAuthError(stderr string, rpcMsg string) (needsLogin bool, loginCmd string)
}

// DriverFor returns the concrete Driver for the given validated AgentKind.
func DriverFor(kind AgentKind) (Driver, error) {
	switch kind {
	case AgentOpenCode:
		return openCodeDriver{}, nil
	case AgentAgy:
		return agyDriver{}, nil
	case AgentCopilot:
		return copilotDriver{}, nil
	default:
		return nil, fmt.Errorf("%w: unsupported agent %q", ErrInvalidInput, kind)
	}
}

type baseDriver struct {
	kind AgentKind
}

func (b baseDriver) Kind() AgentKind { return b.kind }

func (b baseDriver) LoginCommand(workspace string) string {
	ws := strings.TrimSpace(workspace)
	if ws == "" {
		return fmt.Sprintf("dotdev agent %s", b.kind)
	}
	return fmt.Sprintf("dotdev agent -w %s %s", safeWorkspaceArg(ws), b.kind)
}

func (b baseDriver) ClassifyAuthError(stderr string, rpcMsg string) (bool, string) {
	combined := strings.ToLower(stderr + "\n" + rpcMsg)
	authIndicators := []string{
		"unauthorized",
		"unauthenticated",
		"401",
		"not logged in",
		"login required",
		"please login",
		"please log in",
		"please sign in",
		"sign in required",
		"authentication required",
		"authentication failed",
		"auth required",
		"invalid api key",
		"missing api key",
		"api key not set",
		"no api key",
		"token expired",
		"expired token",
		"gh auth login",
		"copilot auth",
		"opencode auth",
		"agy login",
		"credentials not found",
		"no credentials",
	}
	for _, needle := range authIndicators {
		if strings.Contains(combined, needle) {
			return true, fmt.Sprintf("dotdev agent %s", b.kind)
		}
	}
	return false, ""
}

// openCodeDriver implements Driver for `opencode acp`.
type openCodeDriver struct{}

func (openCodeDriver) Kind() AgentKind { return AgentOpenCode }

func (openCodeDriver) Command(autoApprove bool) []string {
	return []string{"opencode", "acp"}
}

func (openCodeDriver) ClientCapabilities(autoApprove bool) map[string]any {
	return map[string]any{
		"fs": map[string]any{
			"readTextFile":  false,
			"writeTextFile": false,
		},
		"terminal": false,
	}
}

func (openCodeDriver) ResumeCommand(workspace, nativeSessionID string) string {
	ws := strings.TrimSpace(workspace)
	nid := strings.TrimSpace(nativeSessionID)
	if ws == "" {
		if nid != "" {
			return fmt.Sprintf("dotdev agent opencode -s %s", shellQuote(nid))
		}
		return "dotdev agent opencode"
	}
	wsArg := safeWorkspaceArg(ws)
	if nid != "" {
		return fmt.Sprintf("dotdev agent -w %s opencode -s %s", wsArg, shellQuote(nid))
	}
	return fmt.Sprintf("dotdev agent -w %s opencode", wsArg)
}

func (openCodeDriver) LoginCommand(workspace string) string {
	return baseDriver{kind: AgentOpenCode}.LoginCommand(workspace)
}

func (openCodeDriver) ClassifyAuthError(stderr string, rpcMsg string) (bool, string) {
	return baseDriver{kind: AgentOpenCode}.ClassifyAuthError(stderr, rpcMsg)
}

func (openCodeDriver) ParseUsage(raw map[string]any) (TurnMetrics, string, bool) {
	return parseCommonUsage(raw, UsageModeCumulative)
}

// agyDriver implements Driver for `agy acp --stdio`.
type agyDriver struct{}

func (agyDriver) Kind() AgentKind { return AgentAgy }

func (agyDriver) Command(autoApprove bool) []string {
	args := []string{"agy", "acp", "--stdio"}
	if autoApprove {
		args = append(args, "--dangerously-skip-permissions")
	}
	return args
}

func (agyDriver) ClientCapabilities(autoApprove bool) map[string]any {
	return map[string]any{
		"fs": map[string]any{
			"readTextFile":  false,
			"writeTextFile": false,
		},
		"terminal": false,
	}
}

func (agyDriver) ResumeCommand(workspace, nativeSessionID string) string {
	ws := strings.TrimSpace(workspace)
	nid := strings.TrimSpace(nativeSessionID)
	if ws == "" {
		if nid != "" {
			return fmt.Sprintf("dotdev agent agy -r %s", shellQuote(nid))
		}
		return "dotdev agent agy"
	}
	wsArg := safeWorkspaceArg(ws)
	if nid != "" {
		return fmt.Sprintf("dotdev agent -w %s agy -r %s", wsArg, shellQuote(nid))
	}
	return fmt.Sprintf("dotdev agent -w %s agy", wsArg)
}

func (agyDriver) LoginCommand(workspace string) string {
	return baseDriver{kind: AgentAgy}.LoginCommand(workspace)
}

func (agyDriver) ClassifyAuthError(stderr string, rpcMsg string) (bool, string) {
	return baseDriver{kind: AgentAgy}.ClassifyAuthError(stderr, rpcMsg)
}

func (agyDriver) ParseUsage(raw map[string]any) (TurnMetrics, string, bool) {
	return parseCommonUsage(raw, UsageModeCumulative)
}

// copilotDriver implements Driver for `copilot --acp`.
type copilotDriver struct{}

func (copilotDriver) Kind() AgentKind { return AgentCopilot }

func (copilotDriver) Command(autoApprove bool) []string {
	return []string{"copilot", "--acp"}
}

func (copilotDriver) ClientCapabilities(autoApprove bool) map[string]any {
	return map[string]any{
		"fs": map[string]any{
			"readTextFile":  false,
			"writeTextFile": false,
		},
		"terminal": false,
		"elicitation": map[string]any{
			"form": map[string]any{},
		},
		"_meta": map[string]any{
			"github.com/copilot": map[string]any{
				"interactive":                  true,
				"approveReadOnlyShellCommands": autoApprove,
				"events":                       []string{"assistant.turn_start", "assistant.idle", "session.idle"},
			},
		},
	}
}

func (copilotDriver) ResumeCommand(workspace, nativeSessionID string) string {
	ws := strings.TrimSpace(workspace)
	nid := strings.TrimSpace(nativeSessionID)
	if ws == "" {
		if nid != "" {
			return fmt.Sprintf("dotdev agent copilot --resume=%s", shellQuote(nid))
		}
		return "dotdev agent copilot"
	}
	wsArg := safeWorkspaceArg(ws)
	if nid != "" {
		return fmt.Sprintf("dotdev agent -w %s copilot --resume=%s", wsArg, shellQuote(nid))
	}
	return fmt.Sprintf("dotdev agent -w %s copilot", wsArg)
}

func (copilotDriver) LoginCommand(workspace string) string {
	return baseDriver{kind: AgentCopilot}.LoginCommand(workspace)
}

func (copilotDriver) ClassifyAuthError(stderr string, rpcMsg string) (bool, string) {
	return baseDriver{kind: AgentCopilot}.ClassifyAuthError(stderr, rpcMsg)
}

func (copilotDriver) ParseUsage(raw map[string]any) (TurnMetrics, string, bool) {
	return parseCommonUsage(raw, UsageModeCumulative)
}

// parseCommonUsage normalizes both delta (e.g. agy `_meta.antigravity.turnUsage` / `turnUsage`)
// and cumulative (`usage_update` / `session/prompt` `usage`) ACP payloads into TurnMetrics.
func parseCommonUsage(raw map[string]any, defaultMode string) (TurnMetrics, string, bool) {
	if len(raw) == 0 {
		return TurnMetrics{}, "", false
	}

	mode := defaultMode
	target := raw

	// 1. Check for agy `_meta.antigravity.turnUsage` (always per-turn delta).
	if meta := asMap(raw["_meta"]); meta != nil {
		if ag := asMap(meta["antigravity"]); ag != nil {
			if tu := asMap(ag["turnUsage"]); tu != nil {
				mode = UsageModeDelta
				target = tu
			}
		}
		if mode != UsageModeDelta {
			if tu := asMap(meta["turnUsage"]); tu != nil {
				mode = UsageModeDelta
				target = tu
			}
		}
	}

	// 2. Check for top-level `turnUsage` (per-turn delta).
	if mode != UsageModeDelta {
		if tu := asMap(raw["turnUsage"]); tu != nil {
			mode = UsageModeDelta
			target = tu
		}
	}

	// 3. Check explicit mode annotation on raw or target.
	for _, m := range []map[string]any{target, raw} {
		if explicit := strings.ToLower(strings.TrimSpace(firstString(m, "usageMode", "usage_mode", "mode"))); explicit == UsageModeDelta || explicit == UsageModeCumulative {
			mode = explicit
			break
		}
		if isDelta, ok := asBool(m["isDelta"]); ok && isDelta {
			mode = UsageModeDelta
			break
		}
	}

	// 4. If `sessionUpdate == "usage_update"` and no turnUsage delta was found, force cumulative.
	if su := strings.ToLower(strings.TrimSpace(firstString(raw, "sessionUpdate", "type"))); su == "usage_update" && mode != UsageModeDelta {
		mode = UsageModeCumulative
	}

	// 5. Inspect nested `usage` / `tokens` object if present alongside top-level fields.
	sources := []map[string]any{target}
	if nestedUsage := asMap(target["usage"]); nestedUsage != nil {
		sources = append([]map[string]any{nestedUsage}, sources...)
	}
	if nestedTokens := asMap(target["tokens"]); nestedTokens != nil {
		sources = append([]map[string]any{nestedTokens}, sources...)
	}
	if target != nil && raw != nil {
		sources = append(sources, raw)
	}

	var (
		out TurnMetrics
		hit bool
	)

	if v, ok := firstInt64(sources, "inputTokens", "input_tokens", "promptTokens", "prompt_tokens", "input"); ok {
		out.InputTokens = v
		hit = true
	}
	if v, ok := firstInt64(sources, "outputTokens", "output_tokens", "completionTokens", "completion_tokens", "output"); ok {
		out.OutputTokens = v
		hit = true
	}
	if v, ok := firstInt64(sources, "cachedReadTokens", "cached_read_tokens", "cacheReadTokens", "cache_read_tokens", "cachedTokens", "cached_tokens", "cacheRead"); ok {
		out.CachedReadTokens = v
		hit = true
	}
	if v, ok := firstInt64(sources, "reasoningTokens", "reasoning_tokens", "thoughtTokens", "thought_tokens", "thinkingTokens", "thinking_tokens", "reasoning"); ok {
		out.ReasoningTokens = v
		hit = true
	}
	if v, ok := firstInt64(sources, "contextUsed", "context_used", "used", "contextTokens", "context_tokens"); ok {
		out.ContextUsed = v
		hit = true
	}
	if v, ok := firstInt64(sources, "contextLimit", "context_limit", "size", "contextWindow", "context_window", "maxContextTokens"); ok {
		out.ContextLimit = v
		hit = true
	}
	if m := firstStringFromSources(sources, "model", "modelId", "model_id"); m != "" {
		out.Model = m
	}

	if costVal, ok := extractCostUSD(sources); ok {
		out.CostUSD = costVal
		out.CostReported = true
		hit = true
	}

	if !hit {
		return TurnMetrics{}, "", false
	}
	return out, mode, true
}

func extractCostUSD(sources []map[string]any) (float64, bool) {
	for _, src := range sources {
		if src == nil {
			continue
		}
		for _, k := range []string{"costUsd", "cost_usd", "totalCostUsd", "total_cost_usd"} {
			if raw, exists := src[k]; exists && raw != nil {
				if f, ok := asFloat64(raw); ok {
					return f, true
				}
			}
		}
		if rawCost, exists := src["cost"]; exists && rawCost != nil {
			if f, ok := asFloat64(rawCost); ok {
				return f, true
			}
			if cm := asMap(rawCost); cm != nil {
				currency := strings.ToUpper(strings.TrimSpace(firstString(cm, "currency")))
				if currency == "" || currency == "USD" {
					if f, ok := asFloat64(cm["amount"]); ok {
						return f, true
					}
					if f, ok := asFloat64(cm["usd"]); ok {
						return f, true
					}
				}
			}
		}
	}
	return 0, false
}

func asMap(v any) map[string]any {
	if v == nil {
		return nil
	}
	m, _ := v.(map[string]any)
	return m
}

func asBool(v any) (bool, bool) {
	b, ok := v.(bool)
	return b, ok
}

func asFloat64(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case int32:
		return float64(n), true
	case uint64:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	default:
		return 0, false
	}
}

func asInt64(v any) (int64, bool) {
	switch n := v.(type) {
	case int:
		return int64(n), true
	case int64:
		return n, true
	case int32:
		return int64(n), true
	case uint64:
		return int64(n), true
	case float64:
		return int64(n), true
	case float32:
		return int64(n), true
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return i, true
		}
		if f, err := n.Float64(); err == nil {
			return int64(f), true
		}
		return 0, false
	default:
		return 0, false
	}
}

func firstString(m map[string]any, keys ...string) string {
	if m == nil {
		return ""
	}
	for _, k := range keys {
		if s, ok := m[k].(string); ok && strings.TrimSpace(s) != "" {
			return s
		}
	}
	return ""
}

func firstStringFromSources(sources []map[string]any, keys ...string) string {
	for _, src := range sources {
		if s := firstString(src, keys...); s != "" {
			return s
		}
	}
	return ""
}

func firstInt64(sources []map[string]any, keys ...string) (int64, bool) {
	for _, src := range sources {
		if src == nil {
			continue
		}
		for _, k := range keys {
			if raw, exists := src[k]; exists && raw != nil {
				if v, ok := asInt64(raw); ok {
					return v, true
				}
			}
		}
	}
	return 0, false
}
