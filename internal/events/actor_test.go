package events

import (
	"context"
	"testing"
)

func TestActorFromContext(t *testing.T) {
	ctx := context.Background()
	if a := ActorFrom(ctx); a != ActorUser {
		t.Fatalf("no actor: %q, want user", a)
	}
	if a := ActorFrom(WithActor(ctx, ActorMCP)); a != ActorMCP {
		t.Fatalf("mcp: %q", a)
	}
	if a := ActorFrom(WithActor(WithActor(ctx, ActorMCP), ActorCLI)); a != ActorCLI {
		t.Fatalf("innermost wins: %q", a)
	}
	if a := ActorFrom(WithActor(ctx, "")); a != ActorUser {
		t.Fatalf("empty actor: %q, want user", a)
	}
}
