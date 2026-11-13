// Package mcpserver will hold `tally mcp`, the MCP server that lets the
// user's Claude read and edit their timesheet through the local HTTP API
// (docs/MCP-PLAN.md). It is a stub until wp/mcp-read: the blank import
// below only keeps the pinned go-sdk requirement in go.mod through
// `go mod tidy` (CCR MCP-1). Nothing imports this package yet, so the SDK
// is not linked into the tally binary and its package init does not run on
// `tally hook`.
package mcpserver

import _ "github.com/modelcontextprotocol/go-sdk/mcp" // pinned by CCR MCP-1; used from wp/mcp-read
