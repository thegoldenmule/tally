package mcpserver

import "context"

// offText is the refusal of every tool but status while mcp.enabled is off.
const offText = "tally's MCP access is turned off (setting mcp.enabled is false), so this tool refuses. " +
	"Only the user can turn it back on: `tally claude mcp on`, or the MCP switch in tally's Settings → Integrations."

// gate is the server-side mcp.enabled switch (docs/MCP-PLAN.md §6): it
// reads GET /api/settings at most every 30 s and refuses when the setting
// is off. That covers manually configured clients the plugin renderer
// never sees. A fresh database reads true.
func (s *Server) gate(ctx context.Context) error {
	st, err := s.settings(ctx)
	if err != nil {
		return toolError(err)
	}
	if !st.MCP.Enabled {
		return errorf(offText)
	}
	return nil
}
