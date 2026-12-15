package mcpserver

import "github.com/modelcontextprotocol/go-sdk/mcp"

// Tool annotations tell an MCP client what a tool does to its environment.
// Clients such as Claude Desktop use them to decide which calls need the
// user's approval, so a breaking change is confirmed even when the model
// does not ask first. Every tool must carry one of these;
// TestEveryToolIsAnnotated fails on a tool that does not.
//
// openWorldHint is false throughout: every tool talks only to capp-backend.

// readOnly marks a tool that only reads.
func readOnly(title string) *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{Title: title, ReadOnlyHint: true, OpenWorldHint: new(false)}
}

// additive marks a tool that writes but never removes or replaces what
// exists (a create, or adding a grant).
func additive(title string, idempotent bool) *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{
		Title:           title,
		DestructiveHint: new(false),
		IdempotentHint:  idempotent,
		OpenWorldHint:   new(false),
	}
}

// destructive marks a tool that deletes, replaces, moves traffic or discards
// state: a breaking change the user must approve.
func destructive(title string, idempotent bool) *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{
		Title:           title,
		DestructiveHint: new(true),
		IdempotentHint:  idempotent,
		OpenWorldHint:   new(false),
	}
}
