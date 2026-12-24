package bridge

import (
	"context"
	"encoding/json"
	"maps"
	"sync"
	"time"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/cmd/agents-server/internal/attachments"
	"github.com/zzir/agents-go/cmd/agents-server/internal/logging"
	"github.com/zzir/agents-go/cmd/agents-server/internal/protocol"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
	"github.com/zzir/agents-go/tracing"
)

// liveSpanDataJSON bounds what goes over the WEBSOCKET (the browser keeps a
// session's worth); the row's own bound is per element, applied by the store.
const liveSpanDataJSON = 256 << 10

const liveOmitted = "[omitted from the live update — reopen this trace to load it]"

// attachmentResolver turns the attachment ids a span's payload references
// into the refs the client renders.
type attachmentResolver func(ctx context.Context, ids []string) []protocol.AttachmentRef

// wsProcessor streams spans to the client unbatched: a pending version on
// start, the full version on end (the only one persisted).
type wsProcessor struct {
	// ctx is what span persistence runs under (the hooks take none), detached
	// from the run's cancellation.
	ctx    context.Context
	send   func(string, any)
	writer *store.SpanWriter
	runID  string
	// parentRunID is the run's lineage (a wake-up run's spawning run), stamped
	// on every span so the trace itself carries it (a fork does not).
	parentRunID string
	resolve     attachmentResolver
	// OnStart registers by enclosing function span ("" at the root).
	// The new agent span takes the binding for all its generations.
	agentIDs sync.Map
}

// newWSProcessor returns the processor of one run; elemCap is the run's
// resolved trace_span_data_kb in bytes, read once.
func newWSProcessor(ctx context.Context, send func(string, any), traces *store.TraceStore, sessionID, runID, parentRunID string, elemCap int, resolve attachmentResolver) *wsProcessor {
	return &wsProcessor{
		ctx:         context.WithoutCancel(ctx),
		send:        send,
		writer:      traces.NewSpanWriter(sessionID, elemCap),
		runID:       runID,
		parentRunID: parentRunID,
		resolve:     resolve,
	}
}

// cleanSpanData copies data without the redundant "name" key (span.Name is on
// the envelope); nil when nothing is left.
func cleanSpanData(data map[string]any) map[string]any {
	if len(data) == 0 {
		return nil
	}
	cleaned := make(map[string]any, len(data))
	maps.Copy(cleaned, data)
	delete(cleaned, "name")
	// The SDK records settings only when sensitive tracing is enabled.
	// Replay needs the body options, while HTTP headers and query stay private.
	if ms, ok := cleaned["model_settings"].(agents.ModelSettings); ok {
		cleaned["model_settings"] = ModelSettings{ModelSettings: ms, ExtraBody: ms.ExtraBody}
	}
	if len(cleaned) == 0 {
		return nil
	}
	return cleaned
}

// liveSpanData bounds the data for the wire: past liveSpanDataJSON the bulky
// payload fields are replaced with liveOmitted. Reports whether any was.
func liveSpanData(data map[string]any) (map[string]any, bool) {
	cleaned := cleanSpanData(data)
	if cleaned == nil {
		return nil, false
	}
	b, err := json.Marshal(cleaned)
	if err != nil || len(b) <= liveSpanDataJSON {
		return cleaned, false
	}
	omitted := false
	for _, k := range store.PayloadFields {
		if _, ok := cleaned[k]; ok {
			cleaned[k] = liveOmitted
			omitted = true
		}
	}
	return cleaned, omitted
}

// spanDataJSON is the row's data document: cleaned and whole — the store
// splits its payload out and caps the elements.
func spanDataJSON(data map[string]any) string {
	cleaned := cleanSpanData(data)
	if cleaned == nil {
		return ""
	}
	b, err := json.Marshal(cleaned)
	if err != nil {
		return ""
	}
	return string(b)
}

// spanMessage is what the CLIENT gets: bounded for the wire.
func (p *wsProcessor) spanMessage(span *tracing.Span) protocol.TraceSpan {
	data, omitted := liveSpanData(span.Data)
	ts := protocol.TraceSpan{
		RunID:          p.runID,
		ParentRunID:    p.parentRunID,
		TraceID:        span.TraceID,
		SpanID:         span.SpanID,
		ParentID:       span.ParentID,
		Name:           span.Name,
		Type:           span.Type,
		StartedAt:      span.StartedAt.Format(time.RFC3339Nano),
		Data:           data,
		PayloadOmitted: omitted,
	}
	if span.Error != nil {
		ts.Error = span.Error.Message
	}
	if !span.EndedAt.IsZero() {
		ts.EndedAt = span.EndedAt.Format(time.RFC3339Nano)
	}
	return ts
}

func (p *wsProcessor) OnTraceStart(*tracing.Trace) {}
func (p *wsProcessor) OnTraceEnd(*tracing.Trace)   {}

// The SDK hands the new span to this processor before returning it to the
// runner. Stamp the ID once so both live updates and the row agree.
func (p *wsProcessor) OnSpanStart(span *tracing.Span) {
	switch span.Type {
	case tracing.SpanTypeAgent:
		if id, ok := p.agentIDs.LoadAndDelete(span.ParentID); ok {
			p.agentIDs.Store(span.SpanID, id)
		}
	case tracing.SpanTypeGeneration:
		if id, ok := p.agentIDs.Load(span.ParentID); ok {
			span.Data["agent_config_id"] = id
		}
	}
	p.send(protocol.EventTraceSpan, p.spanMessage(span))
}

// OnSpanEnd pushes the finished span (same span_id; the client replaces the
// pending one) and persists it, each bounded on its own; the live event carries
// its images resolved (invariant 70).
func (p *wsProcessor) OnSpanEnd(span *tracing.Span) {
	if span.Type == tracing.SpanTypeAgent {
		p.agentIDs.Delete(span.SpanID)
	}
	ts := p.spanMessage(span)
	data := spanDataJSON(span.Data)
	if ids := store.TraceAttachmentIDs(data); len(ids) > 0 {
		ts.Attachments = p.resolve(p.ctx, ids)
	}
	p.send(protocol.EventTraceSpan, ts)
	te := &store.TraceEvent{
		RunID:       p.runID,
		ParentRunID: p.parentRunID,
		Kind:        "span",
		SpanID:      span.SpanID,
		ParentID:    span.ParentID,
		Name:        span.Name,
		Detail:      span.Type,
		Error:       ts.Error,
		Data:        data,
		StartedAt:   ts.StartedAt,
		EndedAt:     ts.EndedAt,
	}
	if err := p.writer.Insert(p.ctx, te); err != nil {
		logging.Ctx(p.ctx).Warn("failed to persist trace span", "error", err)
	}
}

var _ tracing.Processor = (*wsProcessor)(nil)

type traceAgentKey struct{}

// OnStart precedes the entry agent's and each handoff target's first turn.
// Agents in different scopes can share a name even in the same run.
func traceAgent(id string) func(context.Context, *agents.RunContext) error {
	return func(ctx context.Context, _ *agents.RunContext) error {
		if ids, ok := ctx.Value(traceAgentKey{}).(*sync.Map); ok {
			parentID := ""
			if parent := tracing.SpanFrom(ctx); parent != nil {
				parentID = parent.Span.SpanID
			}
			ids.Store(parentID, id)
		}
		return nil
	}
}

func newTracer(ctx context.Context, send func(string, any), traces *store.TraceStore, sessionID, runID, parentRunID string, elemCap int, resolve attachmentResolver) (context.Context, *tracing.Tracer) {
	p := newWSProcessor(ctx, send, traces, sessionID, runID, parentRunID, elemCap, resolve)
	return context.WithValue(ctx, traceAgentKey{}, &p.agentIDs), tracing.NewTracer(p)
}

// traceAttachmentRefs is the runs' attachmentResolver: ids to the refs run
// events carry, against the current public base; a missing row drops off.
func (r *Runner) traceAttachmentRefs(ctx context.Context, ids []string) []protocol.AttachmentRef {
	meta, err := r.Deps.Attachments.MetaBatch(ctx, ids)
	if err != nil {
		logging.Ctx(ctx).Warn("resolving a trace span's attachments", "error", err)
		return nil
	}
	base := r.Deps.SettingReader.S3Config(ctx).PublicBaseURL
	refs := make([]protocol.AttachmentRef, 0, len(ids))
	for _, id := range ids {
		if a, ok := meta[id]; ok {
			refs = append(refs, protocol.AttachmentRef{ID: a.ID, URL: attachments.PublicURL(base, a.Key)})
		}
	}
	return refs
}
