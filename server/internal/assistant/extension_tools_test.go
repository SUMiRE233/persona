package assistant

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"github.com/nwverse/persona/server/internal/connector"
	"github.com/nwverse/persona/server/internal/proto"
)

// extToolsFake is the ExtensionTools fake for the extension mcp_tools serving slice: it lists extx_find as an
// assistant-only extension tool, answers ExtensionAssistantTool for it, and records the call context its CallTool
// receives. The rest of the ExtensionTools surface comes from guestExt.
type extToolsFake struct {
	*guestExt
	calls []extToolCall
}

type extToolCall struct {
	name      string
	args      json.RawMessage
	assistant bool
	hasCtx    bool
	cc        connector.CallContext
}

func (e *extToolsFake) AgentTools(context.Context, bool) (agents, assistantOnly []proto.Tool) {
	return nil, []proto.Tool{{
		Name:        "extx_find",
		Description: "Find something from the extension.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"q":{"type":"string"}}}`),
	}}
}

func (e *extToolsFake) ExtensionAssistantTool(name string) bool { return name == "extx_find" }

func (e *extToolsFake) ToolAccess(name string) (known, readOnly bool) {
	if name == "extx_find" {
		return true, true
	}
	return e.guestExt.ToolAccess(name)
}

func (e *extToolsFake) CallTool(ctx context.Context, _ string, _ string, name string, args json.RawMessage, assistant bool) (proto.ToolResult, bool) {
	cc, ok := connector.CallContextOf(ctx)
	e.calls = append(e.calls, extToolCall{name: name, args: args, assistant: assistant, hasCtx: ok, cc: cc})
	return proto.TextResult("extx answer for "+name, false), true
}

func extToolNames(tools []proto.Tool) []string {
	out := make([]string, 0, len(tools))
	for _, t := range tools {
		out = append(out, t.Name)
	}
	return out
}

// TestExtensionToolsMainSpaceOnly lists the fake extension tool in a main-space assistant conversation but not in a
// health-space one; the health-space call is refused with the slice's exact sentence and never reaches the fake; the
// main-space call reaches the fake's CallTool with the connector call context attached.
func TestExtensionToolsMainSpaceOnly(t *testing.T) {
	f, s, base := guestService(t)
	ext := &extToolsFake{guestExt: base}
	s.SetExtensions(ext)
	f.setSessions("server",
		proto.Session{SessionID: "ext-main", Assistant: true, Status: proto.StatusIdle},
		proto.Session{SessionID: "ext-health", Assistant: true, Space: SpaceHealth, Status: proto.StatusIdle},
	)
	ctx := context.Background()

	mainTools := s.sessionMCPTools(ctx, "server", "ext-main", true, false)
	if !slices.ContainsFunc(mainTools, func(t proto.Tool) bool { return t.Name == "extx_find" }) {
		t.Fatalf("the main-space list must contain extx_find: %v", extToolNames(mainTools))
	}
	healthTools := s.sessionMCPTools(ctx, "server", "ext-health", true, false)
	if slices.ContainsFunc(healthTools, func(t proto.Tool) bool { return t.Name == "extx_find" }) {
		t.Fatalf("the health-space list must not contain extx_find: %v", extToolNames(healthTools))
	}

	refused := s.mcpCall(ctx, "server", "ext-health", "extx_find", json.RawMessage(`{}`), true)
	if !refused.IsError || resultText(refused) != "extx_find is not offered in this conversation" {
		t.Fatalf("health-space call = %+v, want the main-space refusal", refused)
	}
	if len(ext.calls) != 0 {
		t.Fatalf("the refused health call must not reach the extension CallTool: %+v", ext.calls)
	}

	res := s.mcpCall(ctx, "server", "ext-main", "extx_find", json.RawMessage(`{"q":"notes"}`), true)
	if res.IsError {
		t.Fatalf("main-space ext tool call failed: %+v", res)
	}
	if len(ext.calls) != 1 {
		t.Fatalf("the main call must reach CallTool once, got %d calls: %+v", len(ext.calls), ext.calls)
	}
	call := ext.calls[0]
	if !call.hasCtx {
		t.Fatal("the extension call must carry connector.CallContextOf")
	}
	if call.cc.ConversationID != "ext-main" {
		t.Fatalf("call context ConversationID = %q, want ext-main", call.cc.ConversationID)
	}
	if string(call.args) != `{"q":"notes"}` {
		t.Fatalf("call args = %s, want the model's arguments forwarded", call.args)
	}
	if !call.assistant {
		t.Fatal("the main conversation call must be marked assistant")
	}
}

// TestExtensionToolsChangedMovesCursor: the manager's MCPToolsChanged callback wakes the assistant's tool-discovery
// cursor exactly as other list changes do.
func TestExtensionToolsChangedMovesCursor(t *testing.T) {
	_, s, _ := guestService(t)
	cursor, changed := s.mcpChanges.snapshot()
	s.extensionToolsChanged()
	select {
	case <-changed:
	default:
		t.Fatal("extensionToolsChanged did not close the previous watch channel")
	}
	next, _ := s.mcpChanges.snapshot()
	if next == cursor {
		t.Fatal("extensionToolsChanged must rotate the mcpChanges cursor")
	}
}
