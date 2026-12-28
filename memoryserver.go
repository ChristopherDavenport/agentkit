package agentkit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/ChristopherDavenport/agentmemory"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agenttool/mcpclient"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// WithMemoryServer is [WithMemory] over a store an MCP server holds,
// agentmemory's server. scopes, and those [WithMemoryReadScopes] and
// [WithMemoryArchive] name, are the ones the host takes of it, and what they
// say holds whatever the server allows: the block, the tools, a [Definition]'s
// choice, the notes, the budget and the record are the kit's as they are over
// a store, and the server's other scopes are not used. [New] fails when the
// server does not serve one of them, serves one to write read-only, or one to
// show as an archive. An archive it serves append-only takes memory_insert
// alone, though memory_save lists it too.
//
// The server is dialed as [WithMCPTransport] dials one, at New, when the agent
// has any memory. It is none of [Kit.MCPServers], and the model is shown no
// word of its own: not its instructions, a tool's description or a tool that
// is not agentmemory's. memory_read is always offered and memory_insert for
// each archive, and [WithMemoryTools], whose options would be the server's to
// keep, is an error. What a tool says of its flow and its replay is what
// mcpclient believes of the server: without [mcpclient.WithClaims] in opts,
// for a server the host started or trusts, memory_search counts as one that
// sends.
//
// The entries come from [agentmemory.SnapshotURI], read again wherever the kit
// reads a store again, and are held to what a store takes. An entry whose name,
// size or form no store would take, one a person edited past the limit among
// them, is left out of the block, which says how many are, and is not saved
// over or forgotten: a person must look at it. A snapshot whose
// scopes are at fault, with an entry of another scope or two of one name, is
// refused whole. When a later read fails, or takes longer than a few seconds,
// the agent goes on with the last good one, and is told once, by
// [Kit.MemoryNote], that it may be out of date. [WithMemoryFault] tells the host
// of each. A server that ends is started again when opts have
// [mcpclient.WithReconnect].
//
// Each write carries its session, and a memory_save or a memory_forget the
// hash of the entry as the model was shown it ([agentmemory.CallMeta]), so the
// server refuses one over a change the model has not seen. Over a store a save
// lands and reports the change.
func WithMemoryServer(t sdk.Transport, scopes []agentmemory.Scope, opts ...mcpclient.Option) Option {
	return func(s *settings) {
		// A store to build the tools over until the server is dialed.
		s.memStore = &servedMemory{MemStore: agentmemory.NewMemStore(), dial: mcpDial{transport: t, opts: opts}}
		s.memScopes = scopes
	}
}

// WithMemoryFault has fn called with what is wrong with what
// [WithMemoryServer]'s server gives, each time that changes: that it cannot be
// read, so the agents go on with what it last gave, or which entries are left
// out of the memory and why; and nil once nothing is. It is called on New's
// goroutine or a run's.
func WithMemoryFault(fn func(error)) Option {
	return func(s *settings) { s.memFault = fn }
}

// memoryReadTimeout bounds one read of a snapshot, which every turn waits for.
var memoryReadTimeout = 5 * time.Second

// servedMemory is the store of [WithMemoryServer] as the kit reads it, a
// snapshot at a time, [settings.readMemory]. MemStore is New's, which the
// tools' definitions are made of.
type servedMemory struct {
	*agentmemory.MemStore
	dial   mcpDial
	remote *mcpclient.Remote

	mu sync.Mutex
	// last is the last good snapshot, and turn the run's turn it was read or
	// kept for, which reads no other.
	last *memorySnapshot
	turn string
	// stale is set while the last read failed, outages counts how often that
	// began, and told is the outage each conversation was told of last.
	stale   bool
	outages int
	told    bounded[int]
}

// memorySnapshot is a snapshot of the scopes the agent has, as a store.
type memorySnapshot struct {
	*agentmemory.MemStore
	// left are the entries left out, by part ID, whose names may be the
	// server's own words, and why says what is wrong with each.
	left map[string]bool
	why  error
}

// leftOutText is what the model is told of n entries left out: how many.
func leftOutText(n int) string {
	switch n {
	case 0:
		return "No entry is left out as one a memory store would not take any more."
	case 1:
		return "1 entry is left out, since a memory store would not take it as it stands."
	}
	return fmt.Sprintf("%d entries are left out, since a memory store would not take them as they stand.", n)
}

var leftOutCount = regexp.MustCompile(`(\d+) entr(?:y is|ies are) left out, since a memory store`)

// leftOutIn is how many entries parts say are left out.
func leftOutIn(parts []Part) int {
	for _, p := range parts {
		if m := leftOutCount.FindStringSubmatch(p.Text); p.ID == PartMemoryUsage && m != nil {
			n, _ := strconv.Atoi(m[1])
			return n
		}
	}
	return 0
}

func (m *servedMemory) errorf(format string, args ...any) error {
	return fmt.Errorf("agentkit: the memory server %s: %w", transportLabel(m.dial.transport), fmt.Errorf(format, args...))
}

// dialMemory connects to [WithMemoryServer]'s server, reads its first snapshot
// and settles the memory options as they are over it.
func (k *Kit) dialMemory(ctx context.Context, s *settings) error {
	m, ok := s.memStore.(*servedMemory)
	if !ok {
		return nil
	}
	if len(s.memTools) > 0 {
		return errors.New("agentkit: WithMemoryTools beside WithMemoryServer; what the tools do is the server's")
	}
	d := m.dial
	d.opts = append(slices.Clone(d.opts), mcpclient.WithRecords(agentmemory.WriteNS), mcpclient.WithClientSetup(func(c *sdk.Client) error {
		c.AddSendingMiddleware(sendCallMeta)
		return nil
	}))
	remote, err := k.connectAs(ctx, d, -1, "the memory server "+transportLabel(d.transport))
	if err != nil {
		return err
	}
	m.remote, k.memServed = remote, m
	if _, err := s.readMemory(ctx); err != nil {
		return err
	}
	m.MemStore = m.last.MemStore
	s.memTools = append(s.memTools, agentmemory.WithRead())
	if a := s.archiveScopes(); len(a) > 0 {
		s.memTools = append(s.memTools, agentmemory.WithInsert(a...))
	}
	return nil
}

// sendCallMeta puts the [agentmemory.CallMeta] on a call's context in its
// _meta.
func sendCallMeta(next sdk.MethodHandler) sdk.MethodHandler {
	return func(ctx context.Context, method string, req sdk.Request) (sdk.Result, error) {
		if method == "tools/call" {
			meta := maps.Clone(req.GetParams().GetMeta())
			if meta == nil {
				meta = map[string]any{}
			}
			meta[agentmemory.CallMetaKey] = agentmemory.CallMetaFrom(ctx)
			req.GetParams().SetMeta(meta)
		}
		return next(ctx, method, req)
	}
}

// readMemory is the store one render reads: the store itself, or what the
// memory server's entries are at the run's turn, the last known when they
// cannot be read.
func (s *settings) readMemory(ctx context.Context) (agentmemory.Store, error) {
	m, ok := s.memStore.(*servedMemory)
	if !ok {
		return s.memStore, nil
	}
	turn := ""
	if run := agentturn.RunIDFromContext(ctx); run != "" {
		turn = fmt.Sprintf("%s/%d", run, agentturn.TurnFromContext(ctx))
	}
	m.mu.Lock()
	last, same := m.last, turn != "" && turn == m.turn
	m.mu.Unlock()
	if same {
		return last, nil
	}
	snap, err := m.read(ctx, s)
	if err != nil && (last == nil || ctx.Err() != nil) {
		return nil, err
	}
	m.mu.Lock()
	fault, changed := err, (err != nil) != m.stale
	if err != nil && changed {
		m.outages++
	}
	if err == nil {
		fault, changed = snap.why, changed || m.last == nil && snap.why != nil || m.last != nil && !maps.Equal(m.last.left, snap.left)
		m.last = snap
	}
	m.turn, m.stale, last = turn, err != nil, m.last
	m.mu.Unlock()
	if changed && s.memFault != nil {
		s.memFault(fault)
	}
	return last, nil
}

// read reads a snapshot of the scopes the agent has into a store, which holds
// each entry to what a store takes and leaves out what fails that: a name is a
// heading in the instructions and a word in a note, and the server is not the
// one to say what stands there. Scopes that are not as they should be refuse
// the snapshot whole.
func (m *servedMemory) read(ctx context.Context, s *settings) (*memorySnapshot, error) {
	ctx, cancel := context.WithTimeout(ctx, memoryReadTimeout)
	defer cancel()
	if state, _ := m.remote.State(); state != mcpclient.StateLive {
		// Restarts it under mcpclient.WithReconnect, and fails without.
		if err := m.remote.Refresh(ctx); err != nil {
			return nil, m.errorf("%w", err)
		}
	}
	res, err := m.remote.Session().ReadResource(ctx, &sdk.ReadResourceParams{URI: agentmemory.SnapshotURI})
	if err != nil {
		return nil, m.errorf("reading %s: %w", agentmemory.SnapshotURI, err)
	}
	var snap agentmemory.Snapshot
	if len(res.Contents) != 1 {
		return nil, m.errorf("%s has %d contents, want one", agentmemory.SnapshotURI, len(res.Contents))
	}
	if err := json.Unmarshal([]byte(res.Contents[0].Text), &snap); err != nil {
		return nil, m.errorf("reading %s: %w", agentmemory.SnapshotURI, err)
	}
	if snap.MaxEntryBytes <= 0 {
		return nil, m.errorf("it gives no size an entry may have")
	}
	served := map[agentmemory.Scope]agentmemory.SnapshotScope{}
	for _, sc := range snap.Scopes {
		if _, twice := served[sc.Scope]; twice {
			return nil, m.errorf("it serves the scope %q twice", sc.Scope)
		}
		served[sc.Scope] = sc
	}
	shown, archive := s.renderScopes(), s.archiveScopes()
	for _, scope := range slices.Concat(shown, archive, s.memArchiveRead) {
		sc, ok := served[scope]
		switch {
		case !ok:
			return nil, m.errorf("it does not serve the scope %q", scope)
		case sc.Archive && slices.Contains(shown, scope):
			return nil, m.errorf("the scope %q is an archive there, which it gives no entries of; name it in WithMemoryArchive", scope)
		case sc.Access != agentmemory.ReadWrite && slices.Contains(s.writableScopes(), scope) &&
			(sc.Access != agentmemory.AppendOnly || !slices.Contains(archive, scope)):
			return nil, m.errorf("it serves the scope %q as %q, not to be written; name it in WithMemoryReadScopes", scope, sc.Access)
		}
	}
	store := &memorySnapshot{MemStore: agentmemory.NewMemStore(agentmemory.WithMaxEntryBytes(snap.MaxEntryBytes)), left: map[string]bool{}}
	for _, scope := range shown {
		names := map[string]bool{}
		for _, e := range served[scope].Entries {
			if e.Scope != scope {
				return nil, m.errorf("it gives an entry of %q in the scope %q", e.Scope, scope)
			}
			if names[e.Name] {
				return nil, m.errorf("it gives the entry %q of the scope %q twice", e.Name, scope)
			}
			names[e.Name] = true
			if _, err := store.Put(ctx, e); err != nil {
				store.left[agentmemory.PartID(scope, e.Name)] = true
				store.why = errors.Join(store.why, m.errorf("left out: %w", err))
			}
		}
	}
	return store, nil
}

// tools are tools, agentmemory's over the scopes the agent has, each run by
// the server's of its name. The model reads agentmemory's words, a call is
// held to the scopes here, and what the server's tool does and may do is
// believed as far as mcpclient believes it.
func (m *servedMemory) tools(tools []agenttool.Tool) ([]agenttool.Tool, error) {
	out := slices.Clone(tools)
	for i, t := range tools {
		theirs := m.remote.Tools()
		at := slices.IndexFunc(theirs, func(r agenttool.Tool) bool { return r.Name() == m.remote.Name(t.Name()) })
		if at < 0 {
			return nil, m.errorf("it offers no %s", t.Name())
		}
		remote := theirs[at]
		opts := []agenttool.Option{
			agenttool.WithAnnotations(agenttool.AnnotationsOf(remote)),
			agenttool.WithReplay(func(ctx context.Context, args json.RawMessage) agenttool.Replay {
				return agenttool.ReplayOf(ctx, remote, args)
			}),
		}
		if flow, ok := agenttool.FlowOf(remote); ok {
			opts = append(opts, agenttool.WithFlow(flow))
		}
		out[i] = agenttool.NewFunc(t.Name(), t.Description(), t.Parameters(), func(ctx context.Context, call agenttool.Call) (agenttool.Result, error) {
			var err error
			if call.Args, _, err = heldToScopes(t, call.Args); err != nil {
				return agenttool.Result{}, err
			}
			res, err := remote.Execute(ctx, call)
			// The write as agentmemory's own tool returns it.
			if rec, _ := agenttool.RecordOf(res.Details); rec != nil && rec.NS == agentmemory.WriteNS {
				var w agentmemory.WriteRecord
				if json.Unmarshal(rec.Data, &w) == nil {
					res.Details = w
				}
			}
			return res, err
		}, opts...)
	}
	return out, nil
}

// heldToScopes is args with the scopes t takes of them written out, those left
// out among them, since the server's tool takes others. It is an error when a
// scope is none of t's.
func heldToScopes(t agenttool.Tool, args json.RawMessage) (json.RawMessage, []agentmemory.Scope, error) {
	takes, err := scopesOf(t)
	if err != nil {
		return nil, nil, err
	}
	var (
		all  map[string]json.RawMessage
		one  agentmemory.Scope
		some []agentmemory.Scope
		key  = "scope"
		into = any(&one)
	)
	if t.Name() == agentmemory.SearchTool {
		key, into = "scopes", &some
	}
	if err := json.Unmarshal(args, &all); err != nil {
		return nil, nil, fmt.Errorf("invalid arguments: %w", err)
	}
	if all == nil {
		return nil, nil, errors.New("invalid arguments: null")
	}
	if raw, ok := all[key]; ok {
		if err := json.Unmarshal(raw, into); err != nil {
			return nil, nil, fmt.Errorf("invalid arguments: %s: %w", key, err)
		}
	}
	switch {
	case one != "":
		some = []agentmemory.Scope{one}
	case len(some) == 0 && (key == "scopes" || len(takes) == 1):
		some = takes
	case len(some) == 0:
		return nil, nil, fmt.Errorf("scope is required: one of %q", takes)
	}
	for _, sc := range some {
		if !slices.Contains(takes, sc) {
			return nil, nil, fmt.Errorf("%s does not take the scope %q, only %q", t.Name(), sc, takes)
		}
	}
	if one = some[0]; key == "scopes" {
		into = some
	}
	if all[key], err = json.Marshal(into); err != nil {
		return nil, nil, err
	}
	args, err = json.Marshal(all)
	return args, some, err
}

// writeServed runs a served memory write under the render its call was composed
// from, r: what the model was shown of the entry is the call's base, and what
// the write left it as is what the model has been shown until the next render,
// as agentmemory's tools keep it in process.
func (k *Kit) writeServed(ctx context.Context, t agenttool.Tool, call agenttool.Call, r memoryRender) (agenttool.Result, error) {
	meta := agentmemory.CallMeta{Session: agentmemory.SessionFrom(ctx)}
	if t.Name() == agentmemory.SaveTool || t.Name() == agentmemory.ForgetTool {
		_, scopes, err := heldToScopes(t, call.Args)
		if err != nil {
			return agenttool.Result{}, err
		}
		var a struct {
			Name string `json:"name"`
		}
		_ = json.Unmarshal(call.Args, &a) // the server refuses what does not parse
		if k.leavesOut(agentmemory.PartID(scopes[0], a.Name)) {
			return agenttool.Result{}, fmt.Errorf("%s/%s exists, and is left out of what you are shown because a memory store would not take it as it stands; this would destroy what it holds unseen, so nothing was done: a person must look at that entry first", scopes[0], a.Name)
		}
		k.mu.Lock()
		meta.Base = r.shown(scopes[0], a.Name, t.Name() == agentmemory.ForgetTool)
		k.mu.Unlock()
	}
	res, err := t.Execute(agentmemory.WithCallMeta(ctx, meta), call)
	if err != nil {
		return res, err
	}
	if w, ok := res.Details.(agentmemory.WriteRecord); ok && r.own != nil {
		e := w.Change.Entry
		k.mu.Lock()
		r.own[agentmemory.PartID(e.Scope, e.Name)] = ownWrite{hash: e.Hash, deleted: e.Deleted}
		k.mu.Unlock()
	}
	k.noteOwnWrite(ctx, res)
	return res, nil
}

// shown is the hash the model was shown the entry at, and "" when it was not
// shown it. index counts an entry shown as its index heading. The caller holds
// the kit's mu.
func (r memoryRender) shown(scope agentmemory.Scope, name string, index bool) string {
	if w, ok := r.own[agentmemory.PartID(scope, name)]; ok {
		if w.deleted {
			return ""
		}
		return w.hash
	}
	for _, e := range r.man.Entries {
		if e.Scope == scope && e.Name == name {
			return e.Hash
		}
	}
	for _, e := range r.man.Omitted {
		if index && e.Reason == agentmemory.OmitIndex && e.Scope == scope && e.Name == name {
			return e.Hash
		}
	}
	return ""
}

// leavesOut reports whether the memory server's last snapshot left out the
// entry with the part ID id.
func (k *Kit) leavesOut(id string) bool {
	if k.memServed == nil {
		return false
	}
	k.memServed.mu.Lock()
	defer k.memServed.mu.Unlock()
	return k.memServed.last.left[id]
}

// staleNote tells the conversation on ctx, once each time, that the memory
// server cannot be read and its memory is what it last was. It reads the
// turn's snapshot, which the turn's render then takes.
func (k *Kit) staleNote(ctx context.Context, s *settings) (openresponses.Items, error) {
	m := k.memServed
	if c := k.runComposition(ctx); m == nil || c != nil && !c.want[PartMemory] {
		return nil, nil
	}
	if _, err := s.readMemory(ctx); err != nil {
		return nil, err
	}
	key := k.pinKey(ctx)
	m.mu.Lock()
	defer m.mu.Unlock()
	if told, _ := m.told.get(key); !m.stale || told == m.outages {
		return nil, nil
	}
	m.told.put(key, m.outages)
	item, err := agentturn.WithProvenance(openresponses.UserText("The memory store does not answer now. The memory you were shown is what it last held and may be out of date, and the memory tools may fail. Go on without them."), agentturn.Provenance{
		Layers: []agentturn.Layer{{ID: PartMemory, Source: SourceMemory}},
		Trust:  &agentturn.Trust{},
	})
	if err != nil {
		return nil, fmt.Errorf("agentkit: memory note: %w", err)
	}
	return openresponses.Items{item}, nil
}
