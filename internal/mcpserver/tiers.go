package mcpserver

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// tier is a tool's safety tier (docs/MCP-PLAN.md §5.2, package doc).
type tier int

const (
	// tierR is read-only: no events.
	tierR tier = iota
	// tierU is an undoable entry or day write.
	tierU
	// tierC is a catalog or rule write (reversed by a compensating edit).
	tierC
	// tierG is gated: it locks, unlocks or cannot be reversed, and Claude
	// Code asks the user on every call.
	tierG
)

// metaRequiresUserInteraction is the tools/list _meta key that makes Claude
// Code prompt on every call (§6); its value must be the JSON true.
const metaRequiresUserInteraction = "anthropic/requiresUserInteraction"

// toolSpec describes one tool for [addTool].
type toolSpec struct {
	name        string
	title       string
	description string
	tier        tier
	// destructive marks a U-tier tool that soft-deletes (still undoable):
	// destructiveHint true instead of false.
	destructive bool
	// idempotent sets idempotentHint (meaningful for writes only).
	idempotent bool
	// ungated lets the tool run while mcp.enabled is off (status only).
	ungated bool
}

func boolPtr(b bool) *bool { return &b }

// annotations returns the MCP annotations of the spec's tier.
func (ts toolSpec) annotations() *mcp.ToolAnnotations {
	a := &mcp.ToolAnnotations{Title: ts.title, OpenWorldHint: boolPtr(false)}
	switch ts.tier {
	case tierR:
		a.ReadOnlyHint = true
	case tierU:
		a.DestructiveHint = boolPtr(ts.destructive)
		a.IdempotentHint = ts.idempotent
	case tierC:
		a.DestructiveHint = boolPtr(false)
		a.IdempotentHint = ts.idempotent
	case tierG:
		a.DestructiveHint = boolPtr(true)
		a.IdempotentHint = ts.idempotent
	}
	return a
}

// tool returns the mcp.Tool of the spec (input schema inferred by addTool).
func (ts toolSpec) tool() *mcp.Tool {
	t := &mcp.Tool{Name: ts.name, Title: ts.title, Description: ts.description, Annotations: ts.annotations()}
	if ts.tier == tierG {
		t.Meta = mcp.Meta{metaRequiresUserInteraction: true}
	}
	return t
}

// addTool registers a typed tool on srv. The input schema is inferred from
// In (descriptions from `jsonschema` tags; omitempty fields are optional).
// There is no output schema: the handler's result is sent as
// structuredContent and, because Claude Code reads content, as one JSON
// text block (the SDK adds it when the handler returns no content).
//
// Unless spec.ungated, the handler runs only while mcp.enabled is on. A
// returned error becomes an isError result whose text is the error's,
// unchanged; handlers return [toolError] values for daemon problems.
func addTool[In any](s *Server, srv *mcp.Server, spec toolSpec, h func(ctx context.Context, in In) (any, error)) {
	mcp.AddTool(srv, spec.tool(), func(ctx context.Context, _ *mcp.CallToolRequest, in In) (*mcp.CallToolResult, any, error) {
		if !spec.ungated {
			if err := s.gate(ctx); err != nil {
				return nil, nil, err
			}
		}
		out, err := h(ctx, in)
		if err != nil {
			return nil, nil, toolError(err)
		}
		return nil, out, nil
	})
}
