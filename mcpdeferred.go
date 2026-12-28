package agentkit

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agenttool/mcpclient"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// DefaultMCPStartTimeout bounds one start of a [DeferredMCP] that names
// no Timeout.
const DefaultMCPStartTimeout = time.Minute

// DeferredMCP is an MCP server the kit starts at its first use.
type DeferredMCP struct {
	// Name labels it: "mcp:<Name>". Letters, digits, '-' and '_'.
	Name string
	// Prefix is what its tools are named under, as mcpclient.WithPrefix,
	// and the name the model loads it by; "mcp__<Name>" when empty.
	Prefix string
	// Description is the line the listing shows until it starts.
	Description string
	// Reads labels Description's text in the listing;
	// agenttool.LabelUntrusted when nil, nothing for a server
	// [WithTrustedMCPInstructions] names.
	Reads []agenttool.Label
	// Transport makes the connection's transport, at the start. ctx
	// ends when the kit closes, when the Timeout passes and when the
	// start is over. Transport runs on a goroutine of its own, and one
	// that has not returned when ctx ends is left behind: the start fails
	// with ctx's error, and a transport it returns later is dropped, never
	// connected. It may so still be running when a later start calls it
	// again, and it releases what it holds when ctx ends.
	Transport func(context.Context) (sdk.Transport, error)
	// Options are the connection's, as [WithMCPTransport] takes them.
	Options []mcpclient.Option
	// Timeout bounds one start; [DefaultMCPStartTimeout] when zero.
	Timeout time.Duration
	// OnStart is told how each start ended, the remote or the error,
	// after the server has joined the kit and its waiters were let go,
	// on a goroutine of its own with none of the kit's locks held. ctx
	// is the first caller's without its cancellation. For a start New
	// makes it may run before New has returned: a product that needs the
	// Kit there waits for its own signal. [Kit.Close] does not wait for
	// it, so it may run after Close has returned, and a start that failed
	// may be followed by another before its OnStart has run, so the calls
	// of two starts may arrive out of order.
	OnStart func(ctx context.Context, remote *mcpclient.Remote, err error)
}

// WithDeferredMCP gives the kit MCP servers it starts at their first use,
// and needs [WithToolSearch]. Until it starts, a server is one line of
// [PartToolSearch]'s listing, its Prefix and Description; a tool_search
// call that loads that name, or a tool under the Prefix and "__", starts
// it, and so does [Kit.StartMCP]. A keyword search starts nothing.
//
// From then on it is an MCP server like any other the kit holds, its
// label "mcp:<Name>", except that its tools are always held back,
// whatever WithToolSearch's function answers for them: a tool that joined
// the list without a load would move tool_search and every tool after it,
// and break the prefix a provider caches. The function's answer says what
// loading the server does: true lists its tools for the model to load
// those it needs, false loads them all. [DeferMCPTools] lists.
//
// A server has its place among the kit's sources from New, after the
// servers New dialed and ahead of those [Kit.AddMCP] connects, in the
// order given, so the order servers are started in changes no order of
// tools, listing or instructions.
//
// The policy's offer filter is applied to a server's Prefix, and to
// "<Prefix>__*" taken literally, as to a tool's name: a bare deny of
// either takes the server off the listing and refuses the load. A deny of
// the Prefix alone keeps the model from starting the server and denies
// none of its tools: once it runs, by [Kit.StartMCP] or a conversation
// whose policy allows it, they are listed and loadable. A deny of
// "<Prefix>__*" is what denies them. tool_search stays read-only and
// replay-safe: the policy's admitting the server's name is the permission
// to start it.
//
// A resumed conversation that has a loaded tool of a server has it
// started by New. That is after the parts of the instructions were sized,
// so under [WithInstructionBudget] its tools' lines in the listing can
// take the instructions past the budget the AGENTS.md files were sized
// for; the servers' instructions that find no room are omitted, and the
// memory block is sized again. A product that runs a conversation New did
// not open ([Kit.Attach], a served caller) calls
// Kit.ToolSearch().StartLoaded with that conversation's context before
// its run, outside any hook; without it the request goes out without
// those tools, and the model loads them again. A handoff team's agents
// ([Kit.Offer]) have no tool search, and are offered none of these
// servers' tools.
func WithDeferredMCP(servers ...DeferredMCP) Option {
	return func(s *settings) { s.deferredMCP = append(s.deferredMCP, servers...) }
}

// prefix is what the server's tools are named under.
func (d DeferredMCP) prefix() string {
	if d.Prefix != "" {
		return d.Prefix
	}
	return serverTool + d.Name
}

// StartMCP starts the [DeferredMCP] labelled label ahead of the model,
// and returns when it has joined the kit, or has not. It returns nil for
// a server that runs already, and an error for a label that names none.
// A start in flight is shared: a second call waits for it, and ctx ending
// ends the wait and not the start. The policy does not bound it: the
// start is the product's own.
func (k *Kit) StartMCP(ctx context.Context, label string) error {
	for _, dv := range k.deferredMCP {
		if dv.label == label {
			return k.startDeferred(ctx, dv)
		}
	}
	if _, ok := k.MCP(label); ok {
		return nil
	}
	return fmt.Errorf("agentkit: StartMCP: %q names no MCP server", label)
}

// deferredServer is a [DeferredMCP] the kit holds.
type deferredServer struct {
	d             DeferredMCP
	label, prefix string
	// remote is set once, when the server joins the kit, and cleared by
	// Close. The server's source reads it with no lock, since AddMCP
	// resolves every source under mcpMu.
	remote atomic.Pointer[mcpclient.Remote]

	// mu guards flight, the start in flight, nil with none.
	mu     sync.Mutex
	flight *mcpStart
}

// mcpStart is one start of a deferred server.
type mcpStart struct {
	// done is closed once the server has joined the kit or the start has
	// failed, with err set.
	done chan struct{}
	err  error
	// joined counts the callers that have waited for this start, under the
	// server's mu. Tests read it.
	joined int
}

// errStartAfterClose is a deferred server's start on a kit that has
// closed, before the start or during it.
var errStartAfterClose = errors.New("agentkit: an MCP server was started after Close")

// validServerName reports whether name may label a server: letters,
// digits, '-' and '_'.
func validServerName(name string) bool {
	return name != "" && !strings.ContainsFunc(name, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_')
	})
}

// deferredServers checks the servers WithDeferredMCP gave and makes the
// kit's state for them.
func deferredServers(s *settings) ([]*deferredServer, error) {
	if len(s.deferredMCP) > 0 && s.toolSearch == nil {
		return nil, errors.New("agentkit: WithDeferredMCP without WithToolSearch; tool_search is what starts the servers")
	}
	out := make([]*deferredServer, 0, len(s.deferredMCP))
	for _, d := range s.deferredMCP {
		if !validServerName(d.Name) {
			return nil, fmt.Errorf("agentkit: WithDeferredMCP: %q is not a server name; it takes letters, digits, '-' and '_'", d.Name)
		}
		if d.Transport == nil {
			return nil, fmt.Errorf("agentkit: WithDeferredMCP: the server %q has no Transport", d.Name)
		}
		prefix := d.prefix()
		dv := &deferredServer{d: d, label: "mcp:" + d.Name, prefix: prefix}
		for _, other := range out {
			switch {
			case other.label == dv.label:
				return nil, fmt.Errorf("agentkit: WithDeferredMCP: two servers named %q", d.Name)
			case other.prefix == prefix:
				return nil, fmt.Errorf("agentkit: WithDeferredMCP: the servers %q and %q both have the prefix %q", other.d.Name, d.Name, prefix)
			case strings.HasPrefix(other.prefix, prefix+"__") || strings.HasPrefix(prefix, other.prefix+"__"):
				return nil, fmt.Errorf("agentkit: WithDeferredMCP: the prefixes %q and %q overlap, so a tool's name would not say which server's it is", other.prefix, prefix)
			}
		}
		out = append(out, dv)
	}
	return out, nil
}

// deferredByLabel reports whether label is a deferred server's, whose
// tools are held whatever WithToolSearch's function answers.
func (k *Kit) deferredByLabel(label string) bool {
	return slices.ContainsFunc(k.deferredMCP, func(dv *deferredServer) bool { return dv.label == label })
}

// deferredSource is a deferred server's place in the union: nothing until
// it runs.
func (k *Kit) deferredSource(dv *deferredServer) source {
	return source{name: dv.label, deferredMCP: true, live: func(ctx context.Context) []agenttool.Tool {
		r := dv.remote.Load()
		if r == nil {
			return nil
		}
		return k.remoteSource(dv.label, r).live(ctx)
	}}
}

// allowsServer reports whether the policy offers the conversation on ctx
// the server: its offer filter, as over a tool, on the server's prefix and
// on "<prefix>__*", the name a deny of all its tools is written as.
func (k *Kit) allowsServer(ctx context.Context, dv *deferredServer) bool {
	if k.engine == nil {
		return true
	}
	names := []agenttool.Tool{offerName(dv.prefix), offerName(dv.prefix + "__*")}
	offered := k.engine.ToolProvider(func(context.Context) []agenttool.Tool { return names })(agentpolicy.ContextWithGrantScope(ctx, k.GrantScope(ctx)))
	return len(offered) == len(names)
}

// toolSearchServers is the deferred servers the conversation on ctx may
// load, as the kit's [ToolSearch] takes them.
func (k *Kit) toolSearchServers(ctx context.Context) []ToolSearchServer {
	if k.closed.Load() {
		return nil
	}
	var out []ToolSearchServer
	for _, dv := range k.deferredMCP {
		if !k.allowsServer(ctx, dv) {
			continue
		}
		out = append(out, ToolSearchServer{
			Name:        dv.prefix,
			Description: dv.d.Description,
			Started:     dv.remote.Load() != nil,
			Start: func(ctx context.Context) ([]string, error) {
				if err := k.startDeferred(ctx, dv); err != nil {
					return nil, err
				}
				return k.loadedAtOnce(ctx, dv), nil
			},
		})
	}
	return out
}

// loadedAtOnce is the tools a load of the running server dv loads: all of
// them when WithToolSearch's function would not hold them back, a small
// server's, and none otherwise.
func (k *Kit) loadedAtOnce(ctx context.Context, dv *deferredServer) []string {
	tools, origins, _ := k.tools.resolve(ctx)
	var own []agenttool.Tool
	for i, t := range tools {
		if origins[i].Source == dv.label {
			own = append(own, t)
		}
	}
	if len(own) == 0 || k.deferTool(dv.label, own) {
		return nil
	}
	names := make([]string, len(own))
	for i, t := range own {
		names[i] = t.Name()
	}
	return names
}

// startDeferred starts dv, or waits for the start in flight, until ctx
// ends; nil when it runs already.
func (k *Kit) startDeferred(ctx context.Context, dv *deferredServer) error {
	if k.closed.Load() {
		return errStartAfterClose
	}
	if dv.remote.Load() != nil {
		return nil
	}
	if k.tools == nil {
		return fmt.Errorf("agentkit: MCP server %s cannot start before New has built the tool set", dv.label)
	}
	dv.mu.Lock()
	// Close marks the kit closed before it looks for a flight under mu,
	// so no start begins that it does not see.
	if k.closed.Load() {
		dv.mu.Unlock()
		return errStartAfterClose
	}
	if dv.remote.Load() != nil {
		dv.mu.Unlock()
		return nil
	}
	f := dv.flight
	if f == nil {
		f = &mcpStart{done: make(chan struct{})}
		dv.flight = f
		go k.runStart(context.WithoutCancel(ctx), dv, f)
	}
	f.joined++
	dv.mu.Unlock()
	select {
	case <-f.done:
		return f.err
	case <-ctx.Done():
		return fmt.Errorf("agentkit: waiting for MCP server %s to start: %w", dv.label, ctx.Err())
	}
}

// runStart is the one start of dv in flight: it dials the server, adds it
// to the kit, lets the waiters go, and then tells OnStart, last so that
// OnStart may do what would wait for the start, resolve the tools or call
// StartMCP. ctx is the first caller's without its cancellation.
func (k *Kit) runStart(ctx context.Context, dv *deferredServer, f *mcpStart) {
	remote, err := k.dialDeferred(dv)
	if err == nil {
		err = k.publishDeferred(ctx, dv, remote)
	}
	if err != nil {
		if k.closed.Load() && !errors.Is(err, errStartAfterClose) {
			err = fmt.Errorf("%w: the kit closed while the server was starting: %w", errStartAfterClose, err)
		}
		remote = nil
	}
	dv.mu.Lock()
	f.err = err
	dv.flight = nil
	dv.mu.Unlock()
	close(f.done)
	if dv.d.OnStart != nil {
		dv.d.OnStart(ctx, remote, err)
	}
}

// dialDeferred makes dv's transport and connects over it, bounded by its
// Timeout and ended by Close rather than by any caller.
func (k *Kit) dialDeferred(dv *deferredServer) (*mcpclient.Remote, error) {
	timeout := dv.d.Timeout
	if timeout <= 0 {
		timeout = DefaultMCPStartTimeout
	}
	ctx, cancel := context.WithTimeout(k.closeCtx, timeout)
	defer cancel()
	t, err := transportWithin(ctx, dv.d.Transport)
	if err == nil && t == nil {
		err = errors.New("the Transport func returned none")
	}
	if err != nil {
		return nil, fmt.Errorf("agentkit: making the transport of MCP server %s: %w", dv.label, err)
	}
	// The prefix last, so it is the server's whatever Options say.
	opts := append(slices.Clone(dv.d.Options), mcpclient.WithPrefix(dv.prefix))
	return k.connectAs(ctx, mcpDial{transport: t, opts: opts}, -1, dv.label)
}

// transportWithin is what open returns, or ctx's error once ctx ends. open
// runs on a goroutine of its own, so one that ignores ctx holds no start: a
// transport it returns after ctx has ended is dropped, never connected.
func transportWithin(ctx context.Context, open func(context.Context) (sdk.Transport, error)) (sdk.Transport, error) {
	type opened struct {
		t   sdk.Transport
		err error
	}
	// Buffered, so a result nobody waits for does not keep the goroutine.
	result := make(chan opened, 1)
	go func() {
		t, err := open(ctx)
		result <- opened{t, err}
	}()
	select {
	case r := <-result:
		// Both may be ready, and select takes either.
		if r.err == nil && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return r.t, r.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// publishDeferred adds the connected server to the kit in its place,
// checked against what the kit offers now as [Kit.AddMCP] checks one, or
// closes it and says why not.
func (k *Kit) publishDeferred(ctx context.Context, dv *deferredServer, remote *mcpclient.Remote) error {
	k.mcpMu.Lock()
	if k.closed.Load() {
		k.mcpMu.Unlock()
		return errors.Join(fmt.Errorf("%w: the kit closed while the server was starting", errStartAfterClose), remote.Close())
	}
	sources := slices.Clone(k.tools.current())
	for i := range sources {
		if sources[i].deferredMCP && sources[i].name == dv.label {
			sources[i] = k.remoteSource(dv.label, remote)
		}
	}
	_, _, conflicts := k.tools.resolveSources(ctx, sources)
	var errs []error
	for _, c := range conflicts {
		if c.Kept == dv.label || c.Dropped == dv.label {
			errs = append(errs, c)
		}
	}
	if len(errs) > 0 {
		k.mcpMu.Unlock()
		return errors.Join(append(errs, remote.Close())...)
	}
	dv.remote.Store(remote)
	k.mcpMu.Unlock()
	return nil
}

// awaitStarts waits for the starts in flight, which Close has ended, to
// add their server or give it up, for mcpWaitDelay at most: one still
// connecting by then, over a transport that ignores its context, closes its
// own server when it has connected. A Transport func holds no start past
// its context (transportWithin).
func (k *Kit) awaitStarts() {
	var flights []*mcpStart
	for _, dv := range k.deferredMCP {
		dv.mu.Lock()
		if dv.flight != nil {
			flights = append(flights, dv.flight)
		}
		dv.mu.Unlock()
	}
	if len(flights) == 0 {
		return
	}
	limit := time.NewTimer(mcpWaitDelay)
	defer limit.Stop()
	for _, f := range flights {
		select {
		case <-f.done:
		case <-limit.C:
			return
		}
	}
}
