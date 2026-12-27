// Package mcp is a Model Context Protocol client that exposes a server's tools
// to an agent. It implements agents.MCPServer over the official
// modelcontextprotocol/go-sdk on any transport that SDK supports.
package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"math/rand/v2"
	"net"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/tracing"
)

// Options configures a Server.
type Options struct {
	// CacheToolsList caches legacy catalogs until a change notification or
	// InvalidateToolsCache. From 2026-07-28 the Go SDK handles each page's TTL
	// regardless of this setting. Filters still run on every ListTools.
	CacheToolsList bool

	// ToolFilter, when set, decides per call whether a tool is exposed. It
	// receives the original (unprefixed) tool name and may consult the run context.
	ToolFilter func(ctx context.Context, rc *agents.RunContext, agent *agents.Agent, toolName string) bool

	// ToolNamePrefix is prepended to every exposed tool name (e.g. "github_");
	// the server is still called with the original name.
	ToolNamePrefix string

	// RequireApproval, when set, decides per call whether an exposed MCP tool
	// needs human approval, receiving the run context, the current agent and
	// the tool's original (unprefixed) name. For the static case use ApproveTools:
	//
	//	mcp.Options{RequireApproval: mcp.ApproveTools("write_file")}
	RequireApproval func(ctx context.Context, rc *agents.RunContext, agent *agents.Agent, toolName string) bool

	// MaxRetryAttempts is how many times a failed list_tools or call_tool is
	// retried: 0 (default) never, -1 indefinitely. A call_tool is retried only
	// when the connection could not be made (spec §2.16).
	MaxRetryAttempts int

	// RetryBackoffBase is the base delay for exponential backoff between retries
	// (delay = RetryBackoffBase * 2^(attempt-1)). Defaults to one second when
	// retries are enabled and this is left zero.
	RetryBackoffBase time.Duration

	// UseStructuredContent sends a tool result's structuredContent exclusively,
	// ignoring the content blocks. Off by default.
	UseStructuredContent bool

	// Redial builds a fresh transport for a dead connection, one that can connect
	// NOW; ctx is the connection's own, so a subprocess bound to it lives as long
	// as the connection does. Nil: a dead connection is reported, not repaired.
	Redial func(ctx context.Context) (mcpsdk.Transport, error)

	// Logger receives the connection's own records: a death, a redial and why
	// one failed. Nil is silent (spec §2.11c).
	Logger *slog.Logger

	// ProtocolVersion pins the MCP protocol version this client speaks to the
	// server, one of ProtocolVersions(); empty is the go-sdk's latest (decisions §5.90).
	ProtocolVersion string
}

// ProtocolVersions lists the protocol versions Options.ProtocolVersion may
// name, newest first.
func ProtocolVersions() []string { return mcpsdk.SupportedProtocolVersions() }

// Server is a connected MCP server whose tools are exposed to an agent. It
// implements agents.MCPServer.
type Server struct {
	name string
	// session is swapped in place when a connection dies (see redial), so every
	// holder of this *Server recovers.
	session atomic.Pointer[mcpsdk.ClientSession]
	dialMu  sync.Mutex
	// lastDial, cooldown and lastHealed throttle healing; see redialCooldown.
	lastDial   time.Time
	cooldown   time.Duration
	lastHealed time.Time
	opts       Options
	log        *slog.Logger

	// closed flips in Close so later ListTools/CallTool report a clear error; a
	// long-lived run can hold a *Server past a reconfiguration that closed it.
	closed atomic.Bool

	// rpcCtx is the CONNECTION's context, ending only with Close — never a
	// caller's (spec §2.16); requestCeiling bounds one request on it.
	rpcCtx         context.Context
	rpcStop        context.CancelFunc
	requestCeiling time.Duration

	mu       sync.Mutex
	progress map[string]chan string
	cached   []cachedTool // populated lazily when CacheToolsList is set
	cacheGen uint64       // bumped by InvalidateToolsCache; guards a mid-fetch invalidation from being overwritten
}

// cachedTool pairs an adapted tool with its original (unprefixed) MCP name,
// which ToolFilter and RequireApproval are asked about.
type cachedTool struct {
	originalName string
	tool         *agents.Tool
}

// requestCeiling bounds a request whose caller has already left (decisions §5.20).
const requestCeiling = 30 * time.Minute

func newServer(name string, opts Options) *Server {
	s := &Server{name: name, opts: opts, requestCeiling: requestCeiling}
	s.log = slog.New(slog.DiscardHandler)
	if opts.Logger != nil {
		s.log = opts.Logger.With(slog.String("component", "mcp"), slog.String("mcp", name))
	}
	// Rooted at Background, not at whoever connects: this context outlives
	// every caller and must carry none of their deadlines.
	s.rpcCtx, s.rpcStop = context.WithCancel(context.Background())
	return s
}

// callSession runs fn on the connection's context and returns when EITHER it
// answers or the caller's ctx ends; a late answer is dropped (spec §2.16).
func callSession[T any](ctx context.Context, s *Server, fn func(context.Context) (T, error)) (T, error) {
	return callWithProgress(ctx, s, toolProgress{}, fn)
}

func callWithProgress[T any](ctx context.Context, s *Server, p toolProgress, fn func(context.Context) (T, error)) (T, error) {
	type answer struct {
		val T
		err error
	}
	// Buffered, so the request goroutine never blocks on a caller that left.
	ch := make(chan answer, 1)
	go func() {
		rctx, cancel := context.WithTimeout(s.rpcCtx, s.requestCeiling)
		defer cancel()
		val, err := fn(rctx)
		ch <- answer{val, err}
	}()
	for {
		select {
		case a := <-ch:
			// Deliver already queued updates before the final result.
			for range len(p.updates) {
				p.emit(ctx, <-p.updates)
			}
			return a.val, a.err
		case line := <-p.updates:
			p.emit(ctx, line)
		case <-ctx.Done():
			var zero T
			return zero, ctx.Err()
		}
	}
}

// redialCooldown is the base throttle on healing. It doubles up to
// redialMaxCooldown while connections die within redialStableAfter of being
// healed, so a server that accepts and drops connections cannot become a dial
// loop (spec §2.16).
const (
	redialCooldown    = 3 * time.Second
	redialMaxCooldown = 5 * time.Minute
	redialStableAfter = time.Minute
)

// redialConnectTimeout bounds one healing handshake: redial holds dialMu, so a
// black-holing endpoint would otherwise hold every failed caller with it.
const redialConnectTimeout = 30 * time.Second

func (s *Server) newClient() *mcpsdk.Client {
	return mcpsdk.NewClient(&mcpsdk.Implementation{Name: "agents-go", Version: "0.1.0"}, &mcpsdk.ClientOptions{
		ProgressNotificationHandler: s.notifyProgress,
		// Drop the cached tool list on notifications/tools/list_changed, so
		// CacheToolsList never serves a permanently stale list.
		ToolListChangedHandler: func(context.Context, *mcpsdk.ToolListChangedRequest) {
			s.InvalidateToolsCache()
		},
	})
}

// sessionOptions carries the pinned protocol version into a connect.
func (s *Server) sessionOptions() *mcpsdk.ClientSessionOptions {
	return &mcpsdk.ClientSessionOptions{ProtocolVersion: s.opts.ProtocolVersion}
}

func (s *Server) connect(ctx context.Context, transport mcpsdk.Transport) error {
	if v := s.opts.ProtocolVersion; v != "" && !slices.Contains(ProtocolVersions(), v) {
		return agents.Classify(agents.CodeMCP, fmt.Errorf("mcp: connecting to %q: protocol version %q is not one this client speaks (%s)", s.name, v, strings.Join(ProtocolVersions(), ", ")))
	}
	session, err := s.newClient().Connect(ctx, transport, s.sessionOptions())
	if err != nil {
		return agents.Classify(agents.CodeMCP, fmt.Errorf("mcp: connecting to %q: %w", s.name, err))
	}
	s.session.Store(session)
	s.watch(session)
	return nil
}

// watch heals the connection the moment it dies — one goroutine per live
// connection, ending with it (decisions §5.21). A death inside the redial
// cooldown is retried once after it, so the slot is not left dead for a caller to find.
func (s *Server) watch(session *mcpsdk.ClientSession) {
	if s.opts.Redial == nil {
		return
	}
	go func() {
		err := session.Wait() // returns when the connection is done, however it ended
		if s.closed.Load() {
			return
		}
		s.log.Warn("mcp connection lost", slog.Any("error", err))
		healed, retryAfter := s.redial(session)
		if healed || retryAfter == 0 {
			return
		}
		select {
		case <-time.After(retryAfter):
		case <-s.rpcCtx.Done():
			return
		}
		if s.closed.Load() || s.session.Load() != session {
			return
		}
		s.redial(session)
	}()
}

// redial replaces the dead session failed with a fresh one: healed reports a
// live session in the slot (this call's or a concurrent discoverer's — they
// dial once, decisions §5.21); retryAfter is what is left of the cooldown when
// the dial was skipped for it, zero otherwise.
func (s *Server) redial(failed *mcpsdk.ClientSession) (healed bool, retryAfter time.Duration) {
	if s.opts.Redial == nil || s.closed.Load() {
		return false, 0
	}
	s.dialMu.Lock()
	defer s.dialMu.Unlock()
	if s.session.Load() != failed {
		return true, 0 // somebody else already healed it; the caller should retry
	}
	if !s.lastDial.IsZero() {
		if left := s.cooldown - time.Since(s.lastDial); left > 0 {
			s.log.Debug("mcp redial throttled", slog.Duration("retry_after", left))
			return false, left
		}
	}
	// The cooldown after this dial: doubled while connections die within a
	// minute of being healed, back to the base once one lived longer.
	if !s.lastHealed.IsZero() && time.Since(s.lastHealed) < redialStableAfter {
		s.cooldown = min(s.cooldown*2, redialMaxCooldown)
	} else {
		s.cooldown = redialCooldown
	}
	s.lastDial = time.Now()
	// The transport gets the connection's context (a subprocess must outlive this
	// call); only the HANDSHAKE is bounded, because it runs under dialMu.
	transport, err := s.opts.Redial(s.rpcCtx)
	if err != nil {
		s.log.Warn("mcp redial failed", slog.String("stage", "transport"), slog.Any("error", err))
		return false, 0
	}
	hctx, cancel := context.WithTimeout(s.rpcCtx, redialConnectTimeout)
	defer cancel()
	session, err := s.newClient().Connect(hctx, transport, s.sessionOptions())
	if err != nil {
		s.log.Warn("mcp redial failed", slog.String("stage", "connect"), slog.Any("error", err))
		return false, 0
	}
	if failed != nil {
		_ = failed.Close()
	}
	s.session.Store(session)
	// Re-checked AFTER the store: Close marks closed, then closes the slot, so a
	// Close racing this swap is caught here rather than leaking the new session.
	if s.closed.Load() {
		_ = session.Close()
		return false, 0
	}
	s.watch(session)
	// A new session is a new server as far as tools go — it may have restarted
	// with a different set.
	s.InvalidateToolsCache()
	s.lastHealed = time.Now()
	s.log.Info("mcp connection redialed", slog.Duration("cooldown", s.cooldown))
	return true, 0
}

// dead reports whether err means the connection is gone; a server closed on
// purpose is never dead to heal.
func (s *Server) dead(err error) bool {
	return err != nil && !s.closed.Load() && errors.Is(err, mcpsdk.ErrConnectionClosed)
}

// redialWithin runs redial, waiting for its outcome only while ctx lives; the
// dial itself continues on the connection's context, for whoever asks next
// (spec §2.16). A caller that left is told of no heal.
func (s *Server) redialWithin(ctx context.Context, failed *mcpsdk.ClientSession) (healed bool, retryAfter time.Duration) {
	type outcome struct {
		healed     bool
		retryAfter time.Duration
	}
	// Buffered, so the dial never blocks on a caller that left.
	ch := make(chan outcome, 1)
	go func() {
		h, ra := s.redial(failed)
		ch <- outcome{h, ra}
	}()
	select {
	case o := <-ch:
		return o.healed, o.retryAfter
	case <-ctx.Done():
		return false, 0
	}
}

// healed reports whether err means the connection is gone and a fresh one
// replaced it, waiting no longer than ctx. A heal the throttle skipped is
// waited for — the watcher dials once the cooldown ends — rather than reported
// as a death (spec §2.16).
func (s *Server) healed(ctx context.Context, err error, failed *mcpsdk.ClientSession) bool {
	if !s.dead(err) {
		return false
	}
	healed, retryAfter := s.redialWithin(ctx, failed)
	// Worth a wait only at the base cooldown: a line in backoff is reported,
	// not waited minutes for.
	if healed || retryAfter == 0 || retryAfter > redialCooldown {
		return healed
	}
	select {
	case <-time.After(retryAfter):
	case <-ctx.Done():
		return false
	case <-s.rpcCtx.Done():
		return false
	}
	healed, _ = s.redialWithin(ctx, failed)
	return healed
}

// NewWithTransport connects to an MCP server over a go-sdk transport:
// mcpsdk.StreamableClientTransport, mcpsdk.CommandTransport (a stdio
// subprocess), or mcpsdk.NewInMemoryTransports for in-process tests.
func NewWithTransport(ctx context.Context, name string, transport mcpsdk.Transport, opts Options) (*Server, error) {
	s := newServer(name, opts)
	if err := s.connect(ctx, transport); err != nil {
		return nil, err
	}
	return s, nil
}

// Name implements agents.MCPServer.
func (s *Server) Name() string { return s.name }

// Close implements agents.MCPServer, closing the session. Subsequent
// ListTools/CallTool calls fail with a "closed" error.
func (s *Server) Close() error {
	// closed is set FIRST so the watcher never heals a deliberate shutdown;
	// rpcStop is nil-checked because the zero Server is reachable.
	s.closed.Store(true)
	if s.rpcStop != nil {
		// Before the session close: closing waits for in-flight requests, and ending
		// the connection's context is what lets an abandoned one unwind.
		s.rpcStop()
	}
	session := s.session.Load()
	if session == nil {
		return nil
	}
	return session.Close()
}

// ListTools implements agents.MCPServer, adapting the (possibly cached) tool
// list into agents.Tools that proxy to CallTool; ToolFilter runs on every
// call, so caching never hides a context-dependent decision.
func (s *Server) ListTools(ctx context.Context, rc *agents.RunContext, agent *agents.Agent) ([]*agents.Tool, error) {
	span, ctx := tracing.StartSpanFrom(ctx, "mcp.list_tools", tracing.SpanTypeMCP,
		map[string]any{"server": s.name})
	defer span.Finish()

	all, err := s.toolList(ctx)
	if err != nil {
		span.SetError(err.Error(), nil)
		return nil, err
	}
	span.Set("tools", len(all))
	var tools []*agents.Tool
	for _, ct := range all {
		if s.opts.ToolFilter != nil && !s.opts.ToolFilter(ctx, rc, agent, ct.originalName) {
			continue
		}
		tools = append(tools, s.bindApproval(ct, agent))
	}
	return tools, nil
}

// bindApproval wires RequireApproval with the agent captured per ListTools
// call, so the closure names whose turn it is; the cached base tool is untouched.
func (s *Server) bindApproval(ct cachedTool, agent *agents.Agent) *agents.Tool {
	if s.opts.RequireApproval == nil {
		return ct.tool
	}
	clone := *ct.tool
	name := ct.originalName
	fn := s.opts.RequireApproval
	clone.NeedsApprovalFunc = func(ctx context.Context, rc *agents.RunContext, _ string, _ string) (bool, error) {
		return fn(ctx, rc, agent, name), nil
	}
	return &clone
}

// ApproveTools returns a RequireApproval predicate that marks exactly the
// named tools (by their original, unprefixed names) as requiring human
// approval — the common static case.
func ApproveTools(names ...string) func(context.Context, *agents.RunContext, *agents.Agent, string) bool {
	set := make(map[string]bool, len(names))
	for _, n := range names {
		set[n] = true
	}
	return func(_ context.Context, _ *agents.RunContext, _ *agents.Agent, toolName string) bool {
		return set[toolName]
	}
}

// maxToolListPages bounds a tools/list pagination walk; a server with more
// pages than this is treated as misbehaving.
const maxToolListPages = 1000

// toolList returns the adapted tools, fetching them from the server (and caching
// when CacheToolsList is set) or reusing the cache.
func (s *Server) toolList(ctx context.Context) ([]cachedTool, error) {
	session := s.session.Load()
	if session == nil {
		return nil, agents.Classify(agents.CodeMCP, fmt.Errorf("mcp: server %q is not connected", s.name))
	}
	if s.closed.Load() {
		return nil, agents.Classify(agents.CodeMCP, fmt.Errorf("mcp: server %q: %w", s.name, errServerClosed))
	}
	// An outer cache would hide page expiry from the Go SDK (spec §2.16).
	legacyCache := s.opts.CacheToolsList && session.InitializeResult().ProtocolVersion < "2026-07-28"
	var gen uint64
	if legacyCache {
		s.mu.Lock()
		cached := s.cached
		gen = s.cacheGen
		s.mu.Unlock()
		if cached != nil {
			return cached, nil
		}
	}
	// Fetched outside s.mu (a slow RPC must not block InvalidateToolsCache), and
	// EVERY page: a truncated list would be cached as if it were complete.
	var tools []*mcpsdk.Tool
	fetch := func() error {
		tools = tools[:0]
		var params *mcpsdk.ListToolsParams
		// A server that repeats a cursor or never runs out of pages is a protocol
		// error, not an unbounded loop.
		seen := make(map[string]bool)
		for page := 0; ; page++ {
			if page >= maxToolListPages {
				return fmt.Errorf("tools/list exceeded %d pages without finishing", maxToolListPages)
			}
			res, e := callSession(ctx, s, func(rpc context.Context) (*mcpsdk.ListToolsResult, error) {
				return s.session.Load().ListTools(rpc, params)
			})
			if e != nil {
				return e
			}
			tools = append(tools, res.Tools...)
			if res.NextCursor == "" {
				return nil
			}
			if seen[res.NextCursor] {
				return fmt.Errorf("tools/list repeated cursor %q", res.NextCursor)
			}
			seen[res.NextCursor] = true
			params = &mcpsdk.ListToolsParams{Cursor: res.NextCursor}
		}
	}
	err := s.runWithRetries(ctx, fetch)
	if err != nil && s.healed(ctx, err, session) {
		// The list is idempotent, so ask again on the healed connection; the
		// redial never repeats a tool CALL (decisions §5.21).
		err = s.runWithRetries(ctx, fetch)
	}
	if err != nil {
		return nil, agents.Classify(agents.CodeMCP, fmt.Errorf("mcp: listing tools for %q: %w", s.name, err))
	}
	list := make([]cachedTool, 0, len(tools))
	for _, mt := range tools {
		list = append(list, cachedTool{originalName: mt.Name, tool: s.toolFor(mt, s.opts.ToolNamePrefix+mt.Name)})
	}
	if legacyCache {
		s.mu.Lock()
		// Prefer a list another goroutine published; cache ours only if no
		// InvalidateToolsCache ran mid-fetch (gen unchanged), else leave it empty.
		if s.cached != nil {
			list = s.cached
		} else if s.cacheGen == gen {
			s.cached = list
		}
		s.mu.Unlock()
	}
	return list, nil
}

// maxRetryBackoff caps the delay between retries — the same cap and the same
// equal jitter as the model-side RetryPolicy, so the two feel like one system.
const maxRetryBackoff = 30 * time.Second

// JSON-RPC codes meaning the request was understood and refused (spec §2.16),
// as numbers: the go-sdk exports them as error values from an internal package.
const (
	codeParseError     = -32700
	codeInvalidRequest = -32600
	codeMethodNotFound = -32601
	codeInvalidParams  = -32602
	codeClientClosing  = -32003
	codeRejected       = -32005
)

// errServerClosed marks a call made after Close.
var errServerClosed = errors.New("server is closed")

// retryable allows list retries on transport and server failures, including
// JSON-RPC internal errors. Tool calls use neverSent instead (spec §2.16).
func retryable(err error) bool {
	if errors.Is(err, errServerClosed) {
		return false
	}
	if wire, ok := errors.AsType[*jsonrpc.Error](err); ok {
		switch wire.Code {
		case codeRejected:
			return neverSent(err)
		case codeParseError, codeInvalidRequest, codeMethodNotFound,
			codeInvalidParams, codeClientClosing:
			return false
		}
	}
	return true
}

// neverSent reports whether err proves the request never left: the dial
// failed. Any other failure may have reached the server.
func neverSent(err error) bool {
	if errors.Is(err, errServerClosed) {
		return false
	}
	op, ok := errors.AsType[*net.OpError](err)
	return ok && op.Op == "dial"
}

// retryBackoff is the delay before the next attempt: base doubled per attempt,
// capped at maxRetryBackoff, jittered into [d/2, d] (spec §2.16).
func retryBackoff(base time.Duration, attempt int) time.Duration {
	d := float64(base) * math.Pow(2, float64(attempt-1))
	if d > float64(maxRetryBackoff) {
		d = float64(maxRetryBackoff)
	}
	half := d / 2
	return time.Duration(half + rand.Float64()*half)
}

// runWithRetries retries RETRYABLE failures up to MaxRetryAttempts times (-1
// indefinitely, 0 never) with retryBackoff between attempts.
func (s *Server) runWithRetries(ctx context.Context, fn func() error) error {
	return s.runWithRetriesIf(ctx, retryable, fn)
}

// runWithRetriesIf is runWithRetries with its own notion of a retryable error.
func (s *Server) runWithRetriesIf(ctx context.Context, retryIf func(error) bool, fn func() error) error {
	base := s.opts.RetryBackoffBase
	if base <= 0 {
		base = time.Second
	}
	attempts := 0
	for {
		err := fn()
		if err == nil {
			return nil
		}
		attempts++
		if !retryIf(err) {
			return err
		}
		if s.opts.MaxRetryAttempts != -1 && attempts > s.opts.MaxRetryAttempts {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(retryBackoff(base, attempts)):
		}
	}
}

// InvalidateToolsCache drops the legacy CacheToolsList cache. It cannot
// invalidate the Go SDK's protocol-managed page cache.
func (s *Server) InvalidateToolsCache() {
	s.mu.Lock()
	s.cached = nil
	s.cacheGen++
	s.mu.Unlock()
}

func (s *Server) toolFor(mt *mcpsdk.Tool, exposedName string) *agents.Tool {
	schema := schemaToMap(mt.InputSchema)
	required := requiredKeys(schema)
	originalName := mt.Name
	// The progress token belongs to the invocation, never to the catalog.
	staticMeta := maps.Clone(mt.Meta)
	delete(staticMeta, "progressToken")
	tool := &agents.Tool{
		Name:             exposedName,
		Description:      resolveToolDescription(mt),
		ParamsJSONSchema: schema,
		// The server's own readOnlyHint, recorded for consumers; the plan-mode
		// gate ignores it and admits MCP tools by name only (spec §2.12).
		ReadOnly: mt.Annotations != nil && mt.Annotations.ReadOnlyHint,
		// Failures (isError results included) feed back to the model, the SDK-wide
		// default; otherwise every MCP error would abort the run.
		FailureErrorFunction: agents.DefaultToolErrorFunction,
		OnInvoke: func(ctx context.Context, tc *agents.ToolContext, argsJSON string) (agents.ToolResult, error) {
			// Inspect keys without rounding numbers through float64. Some servers
			// require an explicit arguments object even for zero-argument calls.
			args := map[string]json.RawMessage{}
			if strings.TrimSpace(argsJSON) != "" {
				if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
					return agents.ToolResult{}, agents.Classify(agents.CodeModelBehavior, fmt.Errorf("mcp tool %q: invalid arguments: %w", exposedName, err))
				}
				if args == nil { // argsJSON was JSON null
					args = map[string]json.RawMessage{}
				}
			}
			// A missing required argument is a *agents.UserError before the
			// server is reached.
			if err := validateRequiredArgs(s.name, originalName, required, args); err != nil {
				return agents.ToolResult{}, err
			}
			// The server is always called with the original (unprefixed) name.
			params := &mcpsdk.CallToolParams{Name: originalName, Arguments: args, Meta: maps.Clone(staticMeta)}
			span, ctx := tracing.StartSpanFrom(ctx, "mcp.call_tool", tracing.SpanTypeMCP, map[string]any{
				"server": s.name, "tool": originalName,
			})
			defer span.Finish()

			// A call is repeated only when it never left (spec §2.16): a
			// failure after the dial may have run the tool.
			var result *mcpsdk.CallToolResult
			session := s.session.Load()
			if err := s.runWithRetriesIf(ctx, neverSent, func() error {
				var e error
				if s.closed.Load() {
					return agents.Classify(agents.CodeMCP, fmt.Errorf("mcp: server %q: %w", s.name, errServerClosed))
				}
				var progress toolProgress
				if tc.Streaming() {
					progress = s.trackProgress(tc, params)
					defer s.stopProgress(progress)
				}
				result, e = callWithProgress(ctx, s, progress, func(rpc context.Context) (*mcpsdk.CallToolResult, error) {
					return s.session.Load().CallTool(rpc, params)
				})
				return e
			}); err != nil {
				// Repair the connection but neither repeat the call nor wait for the
				// heal (decisions §5.21): the dial finishes for whoever asks next.
				if s.dead(err) {
					go s.redial(session)
				}
				span.SetError(err.Error(), nil)
				return agents.ToolResult{}, agents.Classify(agents.CodeMCP, fmt.Errorf("mcp tool %q call failed: %w", originalName, err))
			}
			span.Set("is_error", result.IsError)
			// An isError result is NOT a Go error: its content reaches the model
			// verbatim, marked IsError so a UI can render it as one.
			return agents.ToolResult{
				IsError: result.IsError,
				Content: resultOutput(result, s.opts.UseStructuredContent),
			}, nil
		},
	}
	return tool
}

// validateRequiredArgs reports a *agents.UserError when any schema-required
// argument is missing, before the request reaches the server.
func validateRequiredArgs(serverName, toolName string, required []string, args map[string]json.RawMessage) error {
	if len(required) == 0 {
		return nil
	}
	var missing []string
	for _, name := range required {
		if _, ok := args[name]; !ok {
			missing = append(missing, name)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	slices.Sort(missing)
	return agents.NewUserError("Failed to call tool %q on MCP server %q: missing required parameters: %s",
		toolName, serverName, strings.Join(missing, ", "))
}

// requiredKeys extracts the string entries of a JSON schema's "required" array.
func requiredKeys(schema map[string]any) []string {
	raw, ok := schema["required"].([]any)
	if !ok {
		return nil
	}
	var out []string
	for _, v := range raw {
		if s, ok := v.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// resolveToolDescription returns the model-facing description: description,
// else display title, else annotations title.
func resolveToolDescription(mt *mcpsdk.Tool) string {
	if mt.Description != "" {
		return mt.Description
	}
	if mt.Title != "" {
		return mt.Title
	}
	if mt.Annotations != nil && mt.Annotations.Title != "" {
		return mt.Annotations.Title
	}
	return ""
}

// schemaToMap normalizes the MCP input schema into a map this package owns:
// the "properties" fill-in must not write back into the go-sdk's tool object.
func schemaToMap(schema any) map[string]any {
	m, ok := schema.(map[string]any)
	if ok {
		m = deepCopySchema(m)
	} else {
		// Round-trip through JSON for other representations (e.g. json.RawMessage).
		raw, err := json.Marshal(schema)
		if err != nil {
			return emptyObjectSchema()
		}
		if err := json.Unmarshal(raw, &m); err != nil || m == nil {
			return emptyObjectSchema()
		}
	}
	// OpenAI requires object schemas to carry "properties"; some servers omit
	// it for no-argument tools.
	if _, ok := m["properties"]; !ok {
		m["properties"] = map[string]any{}
	}
	return m
}

func emptyObjectSchema() map[string]any {
	return map[string]any{"type": "object", "properties": map[string]any{}}
}

// deepCopySchema clones a schema map via a JSON round-trip.
func deepCopySchema(m map[string]any) map[string]any {
	raw, err := json.Marshal(m)
	if err != nil {
		return emptyObjectSchema()
	}
	var cp map[string]any
	if err := json.Unmarshal(raw, &cp); err != nil || cp == nil {
		return emptyObjectSchema()
	}
	return cp
}

// resultOutput renders a tool result as content parts: structuredContent alone
// (JSON text) when useStructured and it is non-empty, else one part per block.
func resultOutput(result *mcpsdk.CallToolResult, useStructured bool) []agents.ToolOutputContent {
	if useStructured && hasStructuredContent(result.StructuredContent) {
		if b, err := json.Marshal(result.StructuredContent); err == nil {
			return []agents.ToolOutputContent{agents.ToolOutputText{Text: string(b)}}
		}
		// A marshal failure is unexpected for JSON-decoded content; fall through
		// to the content blocks rather than emitting an empty result.
	}
	if len(result.Content) == 0 {
		return []agents.ToolOutputContent{agents.ToolOutputText{}}
	}
	parts := make([]agents.ToolOutputContent, 0, len(result.Content))
	for _, c := range result.Content {
		switch v := c.(type) {
		case *mcpsdk.TextContent:
			parts = append(parts, agents.ToolOutputText{Text: v.Text})
		case *mcpsdk.ImageContent:
			parts = append(parts, agents.ToolOutputImageFromBytes(v.MIMEType, v.Data))
		case *mcpsdk.EmbeddedResource:
			if r := v.Resource; r != nil && isImageMIME(r.MIMEType) && len(r.Blob) > 0 {
				parts = append(parts, agents.ToolOutputImageFromBytes(r.MIMEType, r.Blob))
				continue
			}
			parts = append(parts, jsonTextPart(c))
		default:
			parts = append(parts, jsonTextPart(c))
		}
	}
	return parts
}

// hasStructuredContent reports whether structuredContent holds a usable value:
// nil and an empty object/slice/string are absent; other scalars are present.
func hasStructuredContent(sc any) bool {
	switch v := sc.(type) {
	case nil:
		return false
	case map[string]any:
		return len(v) > 0
	case []any:
		return len(v) > 0
	case string:
		return v != ""
	default:
		return true
	}
}

func isImageMIME(mimeType string) bool {
	return strings.HasPrefix(mimeType, "image/")
}

// jsonTextPart JSON-encodes a content block into a text part so non-image,
// non-text blocks (audio, resource links, …) are preserved rather than dropped.
func jsonTextPart(c mcpsdk.Content) agents.ToolOutputText {
	if b, err := json.Marshal(c); err == nil {
		return agents.ToolOutputText{Text: string(b)}
	}
	return agents.ToolOutputText{Text: ""}
}

// Session exposes the underlying MCP client session, for protocol surface this
// package does not adapt — prompts, resources, and whatever the SDK grows
// next. It is nil until the server is connected.
func (s *Server) Session() *mcpsdk.ClientSession { return s.session.Load() }

var _ agents.MCPServer = (*Server)(nil)
