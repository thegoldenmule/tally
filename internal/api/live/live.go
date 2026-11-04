// Package live is the live-tracking and server-sent-events API slice
// (contract C4; the SSE hub is WP D's, the handlers are wired in Phase 3
// H0, PLAN.md §9). Without dependencies getLive returns 501 (spec generation).
//
// GET /api/stream is the single EventSource per tab. Each event's id is the
// event-store seq, so a reconnect with Last-Event-ID resumes; on any event
// the UI invalidates the matching TanStack queries.
package live

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/sse"

	"github.com/thegoldenmule/tally/internal/api/apitypes"
	"github.com/thegoldenmule/tally/internal/model"
)

// Deps are the handler dependencies; Phase 3 (H0) adds fields here.
type Deps struct {
	// Hub is the SSE hub (WP D). Without one, /api/stream sends a single
	// "not implemented" toast and ends (the Phase 1 stub behaviour).
	Hub *Hub
	// Live returns the live view (internal/app/daymodel.Builder.Live). Nil
	// leaves getLive a 501 stub (spec generation).
	Live func(ctx context.Context) (model.LiveModel, error)
}

// StreamEvents maps each SSE event name to its data type (PLAN.md §9).
var StreamEvents = map[string]any{
	"day.changed":         apitypes.DayChangedEvent{},
	"days.changed":        apitypes.DaysChangedEvent{},
	"live.changed":        apitypes.LiveChangedEvent{},
	"integration.changed": apitypes.IntegrationChangedEvent{},
	"update.status":       apitypes.UpdateStatus{},
	"toast":               apitypes.ToastEvent{},
}

// Register registers the slice's operations on api.
func Register(api huma.API, d Deps) {
	h := &handlers{d: d}
	tag := []string{apitypes.TagLive}
	huma.Register(api, huma.Operation{OperationID: "getLive", Method: http.MethodGet, Path: "/api/live", Tags: tag,
		Summary: "Open sessions and current turns"}, h.getLive)
	sse.Register(api, huma.Operation{OperationID: "stream", Method: http.MethodGet, Path: "/api/stream", Tags: tag,
		Summary: "Server-sent events: day.changed, days.changed, live.changed, integration.changed, update.status, toast"}, StreamEvents, h.stream)
}

type handlers struct{ d Deps }

// LiveOutput is the getLive response.
type LiveOutput struct {
	Body model.LiveModel
}

// StreamInput resumes a stream.
type StreamInput struct {
	LastEventID string `header:"Last-Event-ID" required:"false" doc:"Last seq the client saw"`
}

func (h *handlers) getLive(ctx context.Context, _ *struct{}) (*LiveOutput, error) {
	if h.d.Live == nil {
		return nil, apitypes.NotImplemented("getLive")
	}
	m, err := h.d.Live(ctx)
	if err != nil {
		return nil, err
	}
	if m.Sessions == nil {
		m.Sessions = []model.LiveSession{}
	}
	return &LiveOutput{Body: m}, nil
}

// stream serves the hub until the client disconnects. Without a hub it is
// the stub: one toast, then the stream ends (an SSE response cannot carry a
// 501 status once it has started).
func (h *handlers) stream(ctx context.Context, in *StreamInput, send sse.Sender) {
	if h.d.Hub == nil {
		_ = send.Data(apitypes.ToastEvent{Level: "warning", Message: "stream is not implemented yet"})
		return
	}
	h.d.Hub.Serve(ctx, in.LastEventID, send)
}
