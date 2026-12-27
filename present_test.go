package agentkit_test

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/agentturn/compact"
	"github.com/ChristopherDavenport/agentturn/session"
	"github.com/ChristopherDavenport/openresponses"
)

// presenterModel is a model behind an adapter that takes one output per
// call: it runs openresponses.Present under its issuer on each request,
// reports what it made, and keeps what it was handed and what it sent.
// It calls the tool it is given on "go", the fork on "forkit", and says
// something on anything else.
type presenterModel struct {
	tool string
	// next, when set, decides the turn from the last input item sent,
	// ahead of the rest.
	next func(last openresponses.Item) func(*openresponses.Emitter) error

	mu     sync.Mutex
	handed [][]openresponses.Presentation
	sent   []openresponses.Items
}

func (m *presenterModel) CreateStream(_ context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	handed, err := openresponses.RequestPresentations(req)
	if err != nil {
		return err
	}
	sentReq, made, err := openresponses.Present(req, "echo")
	if err != nil {
		return err
	}
	m.mu.Lock()
	m.handed = append(m.handed, handed)
	m.sent = append(m.sent, slices.Clone(sentReq.Input))
	m.mu.Unlock()
	resp := openresponses.NewResponse(req)
	openresponses.SetResponsePresentations(resp, made)
	e := openresponses.NewEmitter(sink, resp)
	if err := e.Start(); err != nil {
		return err
	}
	if m.next != nil {
		if turn := m.next(sentReq.Input[len(sentReq.Input)-1]); turn != nil {
			return finish(e, turn)
		}
	}
	if msg, ok := sentReq.Input[len(sentReq.Input)-1].(*openresponses.Message); ok {
		switch msg.Text() {
		case "go":
			return finish(e, callTurn(m.tool, `{}`))
		case "forkit":
			return finish(e, callTurn("fork", `{"input":"branch"}`))
		}
	}
	return finish(e, textTurn("seen"))
}

func finish(e *openresponses.Emitter, turn func(*openresponses.Emitter) error) error {
	if err := turn(e); err != nil {
		return err
	}
	return e.Complete()
}

// handedFor is what the request whose last input item is the user's
// message text was handed back and sent, the last such request.
func (m *presenterModel) handedFor(t *testing.T, text string) ([]openresponses.Presentation, openresponses.Items) {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := len(m.sent) - 1; i >= 0; i-- {
		if msg, ok := m.sent[i][len(m.sent[i])-1].(*openresponses.Message); ok && msg.Text() == text {
			return m.handed[i], m.sent[i]
		}
	}
	t.Fatalf("no request ended with %q", text)
	return nil, nil
}

// slowTask answers "started" at once, as a task, and its work answers
// "the answer is 42" once release is closed.
func slowTask(release <-chan struct{}) agenttool.Tool {
	return agenttool.NewFunc("slow", "slow work", nil, func(ctx context.Context, _ agenttool.Call) (agenttool.Result, error) {
		return agenttool.RunAsTask(ctx, agenttool.Result{Output: openresponses.FunctionCallOutputData{Text: "started"}}, func(ctx context.Context) (agenttool.Result, error) {
			select {
			case <-release:
				return agenttool.Result{Output: openresponses.FunctionCallOutputData{Text: "the answer is 42"}}, nil
			case <-ctx.Done():
				return agenttool.Result{}, ctx.Err()
			}
		})
	})
}

// emitTool emits an event through its call's inbox before it returns.
func emitTool() agenttool.Tool {
	return agenttool.NewFunc("emit", "emits an event", nil, func(ctx context.Context, _ agenttool.Call) (agenttool.Result, error) {
		if sink, ok := agenttool.EventsFrom(ctx); ok {
			_ = sink.Emit(ctx, agenttool.EventOccurrence{ID: "e1", Name: "file.changed", Data: json.RawMessage(`{"path":"a.go"}`)})
		}
		return agenttool.Text("emitted"), nil
	})
}

func customLateFrame(l agentturn.LateResult) (openresponses.Item, error) {
	text := ""
	if l.State.Result != nil {
		text = l.State.Result.Output.Text
	}
	return openresponses.UserText("CUSTOM-LATE " + text), nil
}

func customEventFrame(de agentturn.DeliveredEvent) (openresponses.Item, error) {
	return openresponses.UserText("CUSTOM-EVENT " + de.Event.Name), nil
}

// presentRig is a kit with a recorder whose agent has run "go": a task
// whose late result was delivered, or an event, under an adapter that
// presents.
type presentRig struct {
	kit   *agentkit.Kit
	agent *agentturn.Agent
	model *presenterModel
	store agentsession.Store
}

// newPresentRig runs the first prompt of kind "task" or "event". extra
// options come after the rig's.
func newPresentRig(t *testing.T, kind string, extra ...agentkit.Option) *presentRig {
	t.Helper()
	release := make(chan struct{})
	model := &presenterModel{}
	store := agentsession.NewMemoryStore()
	opts := []agentkit.Option{
		agentkit.WithModel(model, "m"),
		agentkit.WithSession(store, agentsession.Header{CWD: t.TempDir()}),
		agentkit.WithForkAgent("fork", "Continue on a branch.", forkInput),
	}
	switch kind {
	case "task":
		model.tool = "slow"
		opts = append(opts, agentkit.WithTools(slowTask(release)), agentkit.WithTasks(), agentkit.WithLateResultFrame(customLateFrame))
	case "event":
		model.tool = "emit"
		opts = append(opts, agentkit.WithTools(emitTool()), agentkit.WithEvents(), agentkit.WithEventFrame(customEventFrame))
	}
	kit, err := agentkit.New(t.Context(), append(opts, extra...)...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { kit.Close() })
	agent := agentturn.New(kit.Config(), kit.AgentOptions()...)
	t.Cleanup(kit.Attach(agent))
	if end, err := agent.Prompt(t.Context(), openresponses.UserText("go")); err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("prompt: %v, %+v", err, end)
	}
	if kind == "task" {
		close(release)
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		if err := agent.WaitForTasks(ctx); err != nil {
			t.Fatal(err)
		}
	}
	return &presentRig{kit: kit, agent: agent, model: model, store: store}
}

// presentations lists the presentation entries of the session id, and
// whether its path holds the late output or the event item.
func (g *presentRig) presentations(t *testing.T, id, kind string) (ps []*agentsession.PresentationEntry, item bool) {
	t.Helper()
	s := openSession(t, g.store, id)
	for _, e := range s.Path(s.Leaf()) {
		switch e := e.(type) {
		case *agentsession.PresentationEntry:
			ps = append(ps, e)
		case *agentsession.ItemEntry:
			if _, late := agentsession.LateOf(e.Item); late && kind == "task" {
				item = true
			}
			if e.Item.ItemType() == agenttool.EventItemType && kind == "event" {
				item = true
			}
		}
	}
	return ps, item
}

func wantFrame(kind string) string {
	if kind == "task" {
		return "CUSTOM-LATE the answer is 42"
	}
	return "CUSTOM-EVENT file.changed"
}

func textOf(item openresponses.Item) string {
	if m, ok := item.(*openresponses.Message); ok {
		return m.Text()
	}
	return ""
}

// The kit gives the agent the recorder's hook, so a late output or an
// event the model was sent as a frame is recorded with its presentation
// and handed back, as the same bytes, with the next request: with the
// tasks and the events on or off.
func TestTheKitHandsBackWhatTheAdapterPresented(t *testing.T) {
	for _, kind := range []string{"task", "event"} {
		t.Run(kind, func(t *testing.T) {
			g := newPresentRig(t, kind)
			ps, item := g.presentations(t, g.kit.SessionID(), kind)
			if !item {
				t.Fatalf("the session holds no %s item", kind)
			}
			if len(ps) != 1 || ps[0].By != "echo" || len(ps[0].Items) != 1 || textOf(ps[0].Items[0]) != wantFrame(kind) {
				t.Fatalf("presentations = %+v, want one by echo holding the custom frame", ps)
			}
			if end, err := g.agent.Prompt(t.Context(), openresponses.UserText("again")); err != nil || end.Reason != agentturn.ReasonDone {
				t.Fatalf("prompt: %v, %+v", err, end)
			}
			handed, sent := g.model.handedFor(t, "again")
			if len(handed) != 1 || handed[0].By != "echo" {
				t.Fatalf("handed back = %+v, want the presentation by echo", handed)
			}
			if got := textOf(sent[handed[0].Of[0]]); got != wantFrame(kind) {
				t.Errorf("position %d of what was sent holds %q, want %q", handed[0].Of[0], got, wantFrame(kind))
			}
		})
	}
}

// A fork continues its parent's conversation, so its input holds the
// parent's late output or event item: it is handed the parent's
// presentation, and where it was handed none it offers the parent's
// frame, not the default, because ForkConfig keeps both frames. It
// starts no task and takes no event of its own.
func TestAForkIsHandedBackItsParentsPresentations(t *testing.T) {
	for _, kind := range []string{"task", "event"} {
		t.Run(kind, func(t *testing.T) {
			g := newPresentRig(t, kind)
			if end, err := g.agent.Prompt(t.Context(), openresponses.UserText("forkit")); err != nil || end.Reason != agentturn.ReasonDone {
				t.Fatalf("prompt: %v, %+v", err, end)
			}
			handed, sent := g.model.handedFor(t, "branch")
			if len(handed) != 1 || handed[0].By != "echo" {
				t.Fatalf("the fork was handed %+v, want its parent's presentation by echo", handed)
			}
			if got := textOf(sent[handed[0].Of[0]]); got != wantFrame(kind) {
				t.Errorf("the fork was sent %q in the item's place, want the parent's frame %q", got, wantFrame(kind))
			}
			// The fork's own session records no presentation of its own for
			// the parent's item: the parent's entry is in force on its path.
			ps, item := g.presentations(t, agentsession.SubsessionID(g.kit.SessionID(), "call-fork"), kind)
			if !item || len(ps) != 1 {
				t.Errorf("the fork's path holds the item %v and %d presentations, want its parent's one", item, len(ps))
			}
		})
	}
}

// A fork offers its parent's frames even when the recorded presentation
// is not handed back to it, as its parent's request would be built: the
// frames are in its configuration though its tasks and events are off.
func TestAForkKeepsItsParentsFramesAndStartsNothing(t *testing.T) {
	kit, err := agentkit.New(t.Context(),
		agentkit.WithModel(stubModel{}, "m"),
		agentkit.WithTasks(), agentkit.WithEvents(),
		agentkit.WithLateResultFrame(customLateFrame), agentkit.WithEventFrame(customEventFrame),
		agentkit.WithSession(agentsession.NewMemoryStore(), agentsession.Header{}),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer kit.Close()
	own := kit.Config()
	fork := agentkit.ForkConfig(own)
	if fork.FrameLateResult == nil || fork.FrameEvent == nil || fork.PresentRequest == nil {
		t.Errorf("the fork lost a frame or the presentation hook: late %v, event %v, present %v", fork.FrameLateResult != nil, fork.FrameEvent != nil, fork.PresentRequest != nil)
	}
	if fork.Tasks || fork.Events || fork.Consent != nil || fork.RedeliverLate != nil || fork.KeepTasksOnAbort {
		t.Error("the fork starts tasks or takes events")
	}
	if own.PresentRequest == nil {
		t.Error("the kit's configuration has no PresentRequest under a session")
	}
}

// Without a session there is nothing to hand back; a host's own hook
// is the whole of it, and with a session it runs after the recorder's,
// on the request the recorder's hook has put the presentations on.
func TestWithPresentRequestRunsAfterTheRecorders(t *testing.T) {
	kit, err := agentkit.New(t.Context(), agentkit.WithModel(stubModel{}, "m"))
	if err != nil {
		t.Fatal(err)
	}
	// The hook is always set; with no recorder on the context or the kit
	// it does nothing.
	if hook := kit.Config().PresentRequest; hook == nil {
		t.Error("a kit with no session sets no PresentRequest")
	} else {
		req := openresponses.Request{Model: "m"}
		hook(t.Context(), &req)
		if req.Extra != nil {
			t.Errorf("with no recorder the hook changed the request: %+v", req.Extra)
		}
	}
	kit.Close()

	var order []string
	host := func(name string) agentkit.Option {
		return agentkit.WithPresentRequest(func(_ context.Context, req *openresponses.Request) {
			ps, _ := openresponses.RequestPresentations(*req)
			order = append(order, name+":"+string(rune('0'+len(ps))))
		})
	}
	kit, err = agentkit.New(t.Context(), agentkit.WithModel(stubModel{}, "m"), host("a"), agentkit.WithPresentRequest(nil), host("b"))
	if err != nil {
		t.Fatal(err)
	}
	kit.Config().PresentRequest(t.Context(), &openresponses.Request{})
	kit.Close()
	if strings := strings.Join(order, " "); strings != "a:0 b:0" {
		t.Errorf("hooks ran %q, want a then b", strings)
	}

	// With a session, the host's hook sees the presentations the
	// recorder handed back.
	var seen []int
	g := newPresentRig(t, "task", agentkit.WithPresentRequest(func(_ context.Context, req *openresponses.Request) {
		ps, _ := openresponses.RequestPresentations(*req)
		seen = append(seen, len(ps))
	}))
	if _, err := g.agent.Prompt(t.Context(), openresponses.UserText("again")); err != nil {
		t.Fatal(err)
	}
	if len(seen) == 0 || seen[len(seen)-1] != 1 {
		t.Errorf("the host's hook saw %v presentations per request, want the recorder's one on the last", seen)
	}
}

// A child agent the kit runs under a recorder is handed its own
// session's presentations: the hook takes the writer from the child's
// run. Here the child takes an event of its own, is shown its frame,
// and on its next request is handed the presentation recorded for it
// in the child's session; the parent's own hook is not the child's.
func TestAChildAgentIsHandedItsOwnPresentations(t *testing.T) {
	noop := agenttool.NewFunc("noop", "does nothing", nil, func(context.Context, agenttool.Call) (agenttool.Result, error) {
		return agenttool.Text("ok"), nil
	})
	kid := &presenterModel{next: func(last openresponses.Item) func(*openresponses.Emitter) error {
		switch it := last.(type) {
		case *openresponses.Message:
			switch {
			case it.Text() == "go":
				return callTurn("emit", `{}`)
			case strings.HasPrefix(it.Text(), "CUSTOM-EVENT"):
				return callTurn("noop", `{}`)
			}
		}
		return nil
	}}
	root := &presenterModel{next: func(last openresponses.Item) func(*openresponses.Emitter) error {
		if m, ok := last.(*openresponses.Message); ok && m.Text() == "go" {
			return callTurn("kid", `{"input":"go"}`)
		}
		return nil
	}}
	child := agentturn.Config{
		Name: "kid", Description: "a child", Model: kid, ModelName: "k",
		Tools: []agenttool.Tool{emitTool(), noop}, Events: true, FrameEvent: customEventFrame,
	}
	store := agentsession.NewMemoryStore()
	var hostCalls int
	kit, err := agentkit.New(t.Context(),
		agentkit.WithModel(root, "m"),
		agentkit.WithSession(store, agentsession.Header{CWD: t.TempDir()}),
		agentkit.WithChildAgent(child),
		agentkit.WithPresentRequest(func(context.Context, *openresponses.Request) { hostCalls++ }),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer kit.Close()
	agent := agentturn.New(kit.Config(), kit.AgentOptions()...)
	defer kit.Attach(agent)()
	if end, err := agent.Prompt(t.Context(), openresponses.UserText("go")); err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("prompt: %v, %+v", err, end)
	}
	if child.PresentRequest != nil {
		t.Fatal("the kit changed the product's configuration")
	}
	kid.mu.Lock()
	defer kid.mu.Unlock()
	n := len(kid.sent)
	if n < 3 {
		t.Fatalf("the child was sent %d requests, want at least 3", n)
	}
	last := kid.handed[n-1]
	if len(last) != 1 || last[0].By != "echo" {
		t.Fatalf("the child's last request was handed %+v, want its own session's presentation", last)
	}
	if got := textOf(kid.sent[n-1][last[0].Of[0]]); got != "CUSTOM-EVENT file.changed" {
		t.Errorf("the child was sent %q in the event's place", got)
	}
	s := openSession(t, store, agentsession.SubsessionID(kit.SessionID(), "call-kid"))
	var recorded int
	for _, e := range s.Path(s.Leaf()) {
		if _, ok := e.(*agentsession.PresentationEntry); ok {
			recorded++
		}
	}
	if recorded != 1 {
		t.Errorf("the child's session holds %d presentation entries, want 1", recorded)
	}
	if hostCalls == 0 {
		t.Error("the host's hook was not run on the parent's requests")
	}
}

// A fold's request holds the event and offers the host's frame for it, which
// the kit hands the compaction: a transform called outside the loop frames events as the
// requests do, both folding locally and through a compactor.
func TestACompactionFramesEventsWithTheHostsFrame(t *testing.T) {
	event := agenttool.EventItem(agenttool.EventOccurrence{ID: "e1", Name: "file.changed", Data: json.RawMessage(`{}`)})
	tr := agentturn.Transcript{
		openresponses.UserText("one"), event, openresponses.UserText("two"), openresponses.UserText("three"),
	}
	hasFrame := func(input openresponses.Items, extra map[string]any) bool {
		offers, err := openresponses.RequestOffers(openresponses.Request{Extra: extra})
		if err != nil {
			t.Fatal(err)
		}
		return len(input) > 1 && input[1].ItemType() == agenttool.EventItemType && len(offers) == 1 &&
			slices.Equal(offers[0].Of, []int{1}) && len(offers[0].Items) == 1 && textOf(offers[0].Items[0]) == "CUSTOM-EVENT file.changed"
	}

	t.Run("local", func(t *testing.T) {
		summary := &scriptModel{turns: []func(*openresponses.Emitter) error{textTurn("a summary")}}
		kit, err := agentkit.New(t.Context(),
			agentkit.WithModel(stubModel{}, "m"),
			agentkit.WithCompactionModel(summary),
			agentkit.WithEvents(), agentkit.WithEventFrame(customEventFrame),
			agentkit.WithCompaction(1, compact.WithKeepLast(1), compact.WithMinFold(1)),
		)
		if err != nil {
			t.Fatal(err)
		}
		defer kit.Close()
		if _, err := kit.Config().Transform(t.Context(), tr); err != nil {
			t.Fatal(err)
		}
		reqs := summary.requests()
		if len(reqs) != 1 || !hasFrame(reqs[0].Input, reqs[0].Extra) {
			t.Fatalf("the summary model was sent %d requests; %s, want the event with the host's frame offered for it", len(reqs), asJSON(t, reqs))
		}
	})

	t.Run("compactor", func(t *testing.T) {
		c := &captureCompactor{}
		kit, err := agentkit.New(t.Context(),
			agentkit.WithModel(stubModel{}, "m"),
			agentkit.WithEvents(), agentkit.WithEventFrame(customEventFrame),
			agentkit.WithCompactor(c, 1, compact.WithKeepLast(1), compact.WithMinFold(1)),
		)
		if err != nil {
			t.Fatal(err)
		}
		defer kit.Close()
		if _, err := kit.Config().Transform(t.Context(), tr); err != nil {
			t.Fatal(err)
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		if len(c.reqs) != 1 || !hasFrame(c.reqs[0].Input, c.reqs[0].Extra) {
			t.Fatalf("the compactor was sent %s, want the event with the host's frame offered for it", asJSON(t, c.reqs))
		}
	})
}

// taskTool is a task named name that answers "started" at once and
// text when release is closed.
func taskTool(name, text string, release <-chan struct{}) agenttool.Tool {
	return agenttool.NewFunc(name, "slow work", nil, func(ctx context.Context, _ agenttool.Call) (agenttool.Result, error) {
		return agenttool.RunAsTask(ctx, agenttool.Result{Output: openresponses.FunctionCallOutputData{Text: "started"}}, func(ctx context.Context) (agenttool.Result, error) {
			select {
			case <-release:
				return agenttool.Result{Output: openresponses.FunctionCallOutputData{Text: text}}, nil
			case <-ctx.Done():
				return agenttool.Result{}, ctx.Err()
			}
		})
	})
}

// conversation is an agent over a kit's configuration, recorded by rec
// when it is not the kit's own, run under ContextWithRecorder.
type conversation struct {
	agent *agentturn.Agent
	rec   *session.Recorder
	ctx   context.Context
}

// converse starts an agent over kit's configuration in a conversation
// of its own, recorded into rec in store, which the agent's runs carry on
// their context.
func converse(t *testing.T, kit *agentkit.Kit, store agentsession.Store) *conversation {
	t.Helper()
	rec, _, err := session.Start(t.Context(), store, agentsession.Header{CWD: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	cfg := kit.Config()
	// What a product serving conversations by context records through.
	cfg.ToolRecorder, cfg.RedeliverLate = rec.RecordFunc(), rec.Redeliver
	agent := agentturn.New(cfg)
	t.Cleanup(rec.Attach(agent))
	return &conversation{agent: agent, rec: rec, ctx: agentkit.ContextWithRecorder(t.Context(), rec)}
}

func (c *conversation) prompt(t *testing.T, text string) {
	t.Helper()
	if end, err := c.agent.Prompt(c.ctx, openresponses.UserText(text)); err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("prompt %q: %v, %+v", text, err, end)
	}
}

func (c *conversation) wait(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := c.agent.WaitForTasks(ctx); err != nil {
		t.Fatal(err)
	}
}

func presentationEntries(t *testing.T, store agentsession.Store, id string) []*agentsession.PresentationEntry {
	t.Helper()
	s := openSession(t, store, id)
	var out []*agentsession.PresentationEntry
	for _, e := range s.Path(s.Leaf()) {
		if p, ok := e.(*agentsession.PresentationEntry); ok {
			out = append(out, p)
		}
	}
	return out
}

// presentByPrompt decides the turn by the user's prompt: "goA" starts
// task slowA, "goB" slowB, and anything else is answered.
func presentByPrompt(last openresponses.Item) func(*openresponses.Emitter) error {
	if m, ok := last.(*openresponses.Message); ok {
		switch m.Text() {
		case "goA":
			return callTurn("slowA", `{}`)
		case "goB":
			return callTurn("slowB", `{}`)
		}
	}
	return nil
}

// A kit with no recorder of its own serves conversations through
// ContextWithRecorder: the presentation of a late output is recorded in
// that conversation's session and handed back on its next request.
func TestAKitWithNoRecorderHandsBackThroughTheContextsRecorder(t *testing.T) {
	release := make(chan struct{})
	model := &presenterModel{next: presentByPrompt}
	kit, err := agentkit.New(t.Context(),
		agentkit.WithModel(model, "m"),
		agentkit.WithTools(taskTool("slowA", "result A", release)),
		agentkit.WithTasks(), agentkit.WithLateResultFrame(customLateFrame),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer kit.Close()
	if kit.Recorder() != nil {
		t.Fatal("the kit has a recorder of its own")
	}
	store := agentsession.NewMemoryStore()
	c := converse(t, kit, store)
	c.prompt(t, "goA")
	close(release)
	c.wait(t)
	if ps := presentationEntries(t, store, c.rec.SessionID()); len(ps) != 1 || textOf(ps[0].Items[0]) != "CUSTOM-LATE result A" {
		t.Fatalf("the conversation's session holds presentations %+v, want one with the custom frame", ps)
	}
	c.prompt(t, "again")
	handed, sent := model.handedFor(t, "again")
	if len(handed) != 1 || textOf(sent[handed[0].Of[0]]) != "CUSTOM-LATE result A" {
		t.Fatalf("the next request was handed %+v, want the presentation of the late output", handed)
	}
}

// A kit with a recorder of its own serving a second conversation through
// a context recorder hands each conversation only its own presentation.
func TestEachConversationIsHandedItsOwnPresentation(t *testing.T) {
	release := make(chan struct{})
	model := &presenterModel{next: presentByPrompt}
	ownStore := agentsession.NewMemoryStore()
	kit, err := agentkit.New(t.Context(),
		agentkit.WithModel(model, "m"),
		agentkit.WithTools(taskTool("slowA", "result A", release), taskTool("slowB", "result B", release)),
		agentkit.WithTasks(), agentkit.WithLateResultFrame(customLateFrame),
		agentkit.WithSession(ownStore, agentsession.Header{CWD: t.TempDir()}),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer kit.Close()
	// Conversation A is the kit's own, under its own recorder; B is
	// served through a context recorder.
	own := agentturn.New(kit.Config(), kit.AgentOptions()...)
	defer kit.Attach(own)()
	otherStore := agentsession.NewMemoryStore()
	other := converse(t, kit, otherStore)

	if end, err := own.Prompt(t.Context(), openresponses.UserText("goA")); err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("prompt A: %v, %+v", err, end)
	}
	other.prompt(t, "goB")
	close(release)
	other.wait(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := own.WaitForTasks(ctx); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		store agentsession.Store
		id    string
		want  string
	}{
		{"own", ownStore, kit.SessionID(), "CUSTOM-LATE result A"},
		{"context", otherStore, other.rec.SessionID(), "CUSTOM-LATE result B"},
	} {
		ps := presentationEntries(t, tc.store, tc.id)
		if len(ps) != 1 || textOf(ps[0].Items[0]) != tc.want {
			t.Fatalf("%s: session presentations %+v, want only %q", tc.name, ps, tc.want)
		}
	}
	if end, err := own.Prompt(t.Context(), openresponses.UserText("againA")); err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("again A: %v, %+v", err, end)
	}
	other.prompt(t, "againB")
	for _, tc := range []struct{ prompt, want string }{{"againA", "CUSTOM-LATE result A"}, {"againB", "CUSTOM-LATE result B"}} {
		handed, sent := model.handedFor(t, tc.prompt)
		if len(handed) != 1 || textOf(sent[handed[0].Of[0]]) != tc.want {
			t.Errorf("%s was handed %+v, want its own presentation %q alone", tc.prompt, handed, tc.want)
		}
	}
}
