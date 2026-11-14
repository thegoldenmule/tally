package mcpserver

import (
	"context"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// The one prompt, review_day (docs/MCP-PLAN.md §5.5). It needs no daemon:
// it only words the request, and the tools it names do the work. Prompts
// are registered through the same registrars as tools.

func init() { registrars = append(registrars, (*Server).registerPrompts) }

func (s *Server) registerPrompts(srv *mcp.Server) {
	srv.AddPrompt(&mcp.Prompt{Name: "review_day", Title: "Review a day",
		Description: "Walk through one day of the timesheet (gaps, conflicts, suggestions that need a project or have low confidence) and propose fixes, without approving it.",
		Arguments: []*mcp.PromptArgument{{Name: "date", Title: "Date",
			Description: "Local day, YYYY-MM-DD (default: today)"}}},
		reviewDay)
}

// reviewDayText is the review_day request for date ("" for today).
func reviewDayText(date string) string {
	day, call := "today", "call get_day"
	if date != "" {
		day, call = date, "call get_day with date "+date
	}
	return "Review my timesheet for " + day + ": " + call + "; walk me through gaps, conflicts, needs-project and low-confidence suggestions; " +
		"propose concrete tool calls and wait for my go-ahead; do not approve the day unless I say so."
}

func reviewDay(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
	date, desc := strings.TrimSpace(req.Params.Arguments["date"]), "Review today"
	if date != "" {
		d, err := parseDate("date", date)
		if err != nil {
			return nil, err
		}
		date, desc = d.String(), "Review "+d.String()
	}
	return &mcp.GetPromptResult{Description: desc,
		Messages: []*mcp.PromptMessage{{Role: "user", Content: &mcp.TextContent{Text: reviewDayText(date)}}}}, nil
}
