package agentkit_test

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agentmemory"
	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/agentturn/compact"
	"github.com/ChristopherDavenport/openresponses"
)

// fakeClock is WithClock's clock, moved by hand.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{t: time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)}
}

func (c *fakeClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

// heldModes is the two held modes the tests run under.
var heldModes = []struct {
	name string
	r    agentkit.Refresh
	cold bool
}{
	{"never", agentkit.RefreshNever(), false},
	{"when cold", agentkit.RefreshWhenCold(time.Hour), true},
}

// otherWrites puts an entry from another session, as a second front on
// the same store would.
func otherWrites(store *agentmemory.MemStore, name, content string) error {
	other := agentmemory.WithSession(context.Background(), "telegram")
	_, err := store.Put(other, agentmemory.Entry{Scope: "user", Name: name, Content: content})
	return err
}

// notes captures what the kit's BeforeTurn returns, the memory notes
// among it, with their provenance, which the loop strips as it appends.
type notes struct {
	mu    sync.Mutex
	items []openresponses.Item
}

func (n *notes) wrap(cfg agentturn.Config) agentturn.Config {
	inner := cfg.BeforeTurn
	cfg.BeforeTurn = func(ctx context.Context, info agentturn.TurnStartInfo) (openresponses.Items, error) {
		if inner == nil {
			return nil, nil
		}
		items, err := inner(ctx, info)
		n.mu.Lock()
		for _, it := range items {
			if m, ok := unwrapMessage(it); ok && strings.HasPrefix(m.Text(), "Memory changed") {
				n.items = append(n.items, it)
			}
		}
		n.mu.Unlock()
		return items, err
	}
	return cfg
}

func (n *notes) list() []openresponses.Item {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]openresponses.Item(nil), n.items...)
}

// unwrapMessage reads the message under a marked item.
func unwrapMessage(it openresponses.Item) (*openresponses.Message, bool) {
	inner, _ := agentturn.Unhide(it)
	m, ok := inner.(*openresponses.Message)
	return m, ok
}

// notesIn counts the memory notes a request's input carries.
func notesIn(req openresponses.Request) int {
	n := 0
	for _, it := range req.Input {
		if m, ok := it.(*openresponses.Message); ok && m.Role == openresponses.RoleUser && strings.HasPrefix(m.Text(), "Memory changed") {
			n++
		}
	}
	return n
}

// heldRun builds a kit under r with a profile entry in memory, runs one
// prompt against model and returns the requests and the notes.
func heldRun(t *testing.T, r agentkit.Refresh, clock *fakeClock, store *agentmemory.MemStore, model *scriptModel, replace func(agentturn.Config) agentturn.Config, extra ...agentkit.Option) ([]openresponses.Request, []openresponses.Item) {
	t.Helper()
	opts := append([]agentkit.Option{
		agentkit.WithModel(model, "test-model"),
		agentkit.WithInstructions("PRODUCT"),
		agentkit.WithTools(namedTool(t, "read")),
		agentkit.WithMemory(store, "user"),
		agentkit.WithInstructionRefresh(r),
		agentkit.WithClock(clock.now),
	}, extra...)
	kit, err := agentkit.New(t.Context(), opts...)
	if err != nil {
		t.Fatal(err)
	}
	defer kit.Close()
	var n notes
	cfg := n.wrap(kit.Config())
	if replace != nil {
		cfg = replace(cfg)
	}
	agent := agentturn.New(cfg)
	defer kit.Attach(agent)()
	if _, err := agent.Prompt(t.Context(), openresponses.UserText("go")); err != nil {
		t.Fatal(err)
	}
	return model.requests(), n.list()
}

func profileStore(t *testing.T) *agentmemory.MemStore {
	return memStore(t, agentmemory.Entry{Scope: "user", Name: "profile", Content: "prefers Python"})
}

// Another session's write between two turns leaves the next request's
// instructions as they were, byte for byte, and is told as one user
// message composed from the entry it names.
func TestAHeldConversationIsToldOfAnotherSessionsWrite(t *testing.T) {
	for _, mode := range heldModes {
		t.Run(mode.name, func(t *testing.T) {
			store := profileStore(t)
			model := &scriptModel{turns: []func(*openresponses.Emitter) error{
				func(e *openresponses.Emitter) error {
					if err := otherWrites(store, "profile", "prefers Go"); err != nil {
						return err
					}
					return callTurn("read", `{}`)(e)
				},
			}}
			reqs, got := heldRun(t, mode.r, newFakeClock(), store, model, nil)
			if len(reqs) != 2 {
				t.Fatalf("the model was sent %d requests, want 2", len(reqs))
			}
			if reqs[1].Instructions != reqs[0].Instructions {
				t.Fatalf("the instructions changed under a held mode:\n before: %q\n after:  %q", reqs[0].Instructions, reqs[1].Instructions)
			}
			if !strings.Contains(reqs[0].Instructions, "prefers Python") {
				t.Fatalf("the first render lacks the entry: %q", reqs[0].Instructions)
			}
			if len(got) != 1 {
				t.Fatalf("notes = %d, want 1", len(got))
			}
			m, _ := unwrapMessage(got[0])
			if m.Role != openresponses.RoleUser || !strings.Contains(m.Text(), "profile") || !strings.Contains(m.Text(), "prefers Go") {
				t.Fatalf("the note = %s %q, want a user message naming the changed entry", m.Role, m.Text())
			}
			prov, ok := agentturn.ProvenanceOf(got[0])
			if !ok || len(prov.Layers) != 1 || prov.Layers[0].Source != agentkit.SourceMemory || prov.Layers[0].ID != agentmemory.PartID("user", "profile") {
				t.Fatalf("the note's provenance = %+v, want the profile entry from memory", prov)
			}
			if n := notesIn(reqs[1]); n != 1 {
				t.Fatalf("the second request carries %d notes, want 1", n)
			}
		})
	}
}

// The conversation's own write is not told back to it.
func TestAHeldConversationIsNotToldOfItsOwnWrite(t *testing.T) {
	for _, mode := range heldModes {
		t.Run(mode.name, func(t *testing.T) {
			store := profileStore(t)
			model := &scriptModel{turns: []func(*openresponses.Emitter) error{
				callTurn(agentmemory.SaveTool, `{"scope":"user","name":"travel","content":"likes trains"}`),
				callTurnID("call-2", agentmemory.SaveTool, `{"scope":"user","name":"profile","content":"prefers Python, likes tea"}`),
			}}
			reqs, got := heldRun(t, mode.r, newFakeClock(), store, model, nil)
			if len(reqs) != 3 {
				t.Fatalf("the model was sent %d requests, want 3", len(reqs))
			}
			if e, err := store.Get(t.Context(), "user", "travel"); err != nil || e.Content != "likes trains" {
				t.Fatalf("the save did not land: %+v, %v", e, err)
			}
			if reqs[2].Instructions != reqs[0].Instructions {
				t.Fatal("the instructions changed under a held mode")
			}
			if len(got) != 0 {
				m, _ := unwrapMessage(got[0])
				t.Fatalf("notes = %d, want none for the conversation's own writes: %q", len(got), m.Text())
			}
		})
	}
}

// A note moves what the conversation's writes are based on: a save of
// the entry it told is not a lost update.
func TestASaveAfterANoteIsNotALostUpdate(t *testing.T) {
	for _, mode := range heldModes {
		t.Run(mode.name, func(t *testing.T) {
			store := profileStore(t)
			model := &scriptModel{turns: []func(*openresponses.Emitter) error{
				func(e *openresponses.Emitter) error {
					if err := otherWrites(store, "profile", "prefers Go"); err != nil {
						return err
					}
					return callTurn("read", `{}`)(e)
				},
				callTurn(agentmemory.SaveTool, `{"scope":"user","name":"profile","content":"prefers Go, likes tea"}`),
			}}
			_, got := heldRun(t, mode.r, newFakeClock(), store, model, nil)
			if len(got) != 1 {
				t.Fatalf("notes = %d, want 1", len(got))
			}
			lost, err := agentmemory.LostUpdates(t.Context(), store, 0)
			if err != nil {
				t.Fatal(err)
			}
			if len(lost) != 0 {
				t.Fatalf("lost updates = %d, want none: the save was based on the note", len(lost))
			}
		})
	}
}

// Past the cache's lifetime RefreshWhenCold renders fresh, showing the
// write and telling nothing; RefreshNever holds whatever the clock says.
func TestAColdCacheRendersFreshUnderWhenCold(t *testing.T) {
	for _, mode := range heldModes {
		t.Run(mode.name, func(t *testing.T) {
			store := profileStore(t)
			clock := newFakeClock()
			model := &scriptModel{turns: []func(*openresponses.Emitter) error{
				func(e *openresponses.Emitter) error {
					if err := otherWrites(store, "profile", "prefers Go"); err != nil {
						return err
					}
					clock.advance(2 * time.Hour)
					return callTurn("read", `{}`)(e)
				},
			}}
			reqs, got := heldRun(t, mode.r, clock, store, model, nil)
			if len(reqs) != 2 {
				t.Fatalf("the model was sent %d requests, want 2", len(reqs))
			}
			fresh := strings.Contains(reqs[1].Instructions, "prefers Go")
			if fresh != mode.cold {
				t.Fatalf("the second request rendered fresh = %v, want %v:\n%s", fresh, mode.cold, reqs[1].Instructions)
			}
			want := 1
			if mode.cold {
				want = 0
			}
			if len(got) != want || notesIn(reqs[1]) != want {
				t.Fatalf("notes = %d (request carries %d), want %d", len(got), notesIn(reqs[1]), want)
			}
		})
	}
}

// A fold re-writes the transcript's start, so the request after it
// renders the instructions fresh.
func TestAFoldThawsHeldInstructions(t *testing.T) {
	for _, mode := range heldModes {
		t.Run(mode.name, func(t *testing.T) {
			store := profileStore(t)
			var folds atomic.Int32
			kit, err := agentkit.New(t.Context(),
				agentkit.WithModel(&scriptModel{}, "test-model"),
				agentkit.WithInstructions("PRODUCT"),
				agentkit.WithMemory(store, "user"),
				agentkit.WithInstructionRefresh(mode.r),
				agentkit.WithClock(newFakeClock().now),
				agentkit.WithCompaction(1, compact.WithKeepLast(1)),
				agentkit.WithFoldObserver(func(context.Context, compact.Fold) { folds.Add(1) }),
			)
			if err != nil {
				t.Fatal(err)
			}
			defer kit.Close()
			var reqs []openresponses.Request
			cfg := kit.Config()
			before := cfg.BeforeModelCall
			cfg.BeforeModelCall = func(ctx context.Context, req *openresponses.Request) error {
				err := before(ctx, req)
				reqs = append(reqs, *req)
				return err
			}
			agent := agentturn.New(cfg)
			defer kit.Attach(agent)()
			for i, text := range []string{"one", "two", "three"} {
				if i == 2 {
					if err := otherWrites(store, "profile", "prefers Go"); err != nil {
						t.Fatal(err)
					}
				}
				if _, err := agent.Prompt(t.Context(), openresponses.UserText(text)); err != nil {
					t.Fatal(err)
				}
			}
			if folds.Load() == 0 {
				t.Skip("no fold happened under the budget; nothing to test")
			}
			last := reqs[len(reqs)-1]
			if !strings.Contains(last.Instructions, "prefers Go") {
				t.Fatalf("the request after the fold kept the held instructions:\n%s", last.Instructions)
			}
		})
	}
}

// A tool list that changes between turns re-writes the prefix anyway,
// so the instructions are rendered fresh with it.
func TestAToolListChangeThawsHeldInstructions(t *testing.T) {
	for _, mode := range heldModes {
		t.Run(mode.name, func(t *testing.T) {
			store := profileStore(t)
			model := &scriptModel{turns: []func(*openresponses.Emitter) error{
				func(e *openresponses.Emitter) error {
					if err := otherWrites(store, "profile", "prefers Go"); err != nil {
						return err
					}
					return callTurn(agentkit.ToolSearchTool, `{"query":"select:weather_lookup"}`)(e)
				},
			}}
			kit, err := agentkit.New(t.Context(), searchKit(t, model, nil,
				agentkit.WithMemory(store, "user"),
				agentkit.WithInstructionRefresh(mode.r),
				agentkit.WithClock(newFakeClock().now),
			)...)
			if err != nil {
				t.Fatal(err)
			}
			defer kit.Close()
			agent := agentturn.New(kit.Config())
			defer kit.Attach(agent)()
			if _, err := agent.Prompt(t.Context(), openresponses.UserText("go")); err != nil {
				t.Fatal(err)
			}
			reqs := model.requests()
			if len(reqs) != 2 {
				t.Fatalf("the model was sent %d requests, want 2", len(reqs))
			}
			if asJSON(t, reqs[0].Tools) == asJSON(t, reqs[1].Tools) {
				t.Fatal("the tool list did not change; the test proves nothing")
			}
			if !strings.Contains(reqs[1].Instructions, "prefers Go") {
				t.Fatalf("the request with a new tool list kept the held instructions:\n%s", reqs[1].Instructions)
			}
		})
	}
}

// A product that replaces BeforeTurn without chaining MemoryNote gets
// a fresh render at every call, so holding never hides a write.
func TestWithoutMemoryNoteEachCallRendersFresh(t *testing.T) {
	for _, mode := range heldModes {
		t.Run(mode.name, func(t *testing.T) {
			store := profileStore(t)
			model := &scriptModel{turns: []func(*openresponses.Emitter) error{
				func(e *openresponses.Emitter) error {
					if err := otherWrites(store, "profile", "prefers Go"); err != nil {
						return err
					}
					return callTurn("read", `{}`)(e)
				},
			}}
			replace := func(cfg agentturn.Config) agentturn.Config {
				cfg.BeforeTurn = func(context.Context, agentturn.TurnStartInfo) (openresponses.Items, error) { return nil, nil }
				return cfg
			}
			reqs, _ := heldRun(t, mode.r, newFakeClock(), store, model, replace)
			if len(reqs) != 2 {
				t.Fatalf("the model was sent %d requests, want 2", len(reqs))
			}
			if !strings.Contains(reqs[1].Instructions, "prefers Go") {
				t.Fatalf("without MemoryNote the instructions were held:\n%s", reqs[1].Instructions)
			}
		})
	}
}

// A fork begins with the instructions its parent holds, even after
// another session wrote to memory, so a cache serves it its parent's
// prefix; the write is told to it as a note.
func TestAForkTakesOverItsParentsHeldInstructions(t *testing.T) {
	for _, mode := range heldModes {
		t.Run(mode.name, func(t *testing.T) {
			store := profileStore(t)
			sessions := agentsession.NewMemoryStore()
			model := &scriptModel{turns: []func(*openresponses.Emitter) error{
				callTurn("read", `{}`),
				func(e *openresponses.Emitter) error {
					if err := otherWrites(store, "profile", "prefers Go"); err != nil {
						return err
					}
					return callTurn("fork", `{"input":"look into the other half"}`)(e)
				},
			}}
			kit, err := agentkit.New(t.Context(),
				agentkit.WithModel(model, "test-model"),
				agentkit.WithInstructions("Be brief."),
				agentkit.WithTools(namedTool(t, "read")),
				agentkit.WithMemory(store, "user"),
				agentkit.WithPolicy(agentpolicy.Policy{Default: agentpolicy.Allow()}, nil),
				agentkit.WithSession(sessions, agentsession.Header{CWD: t.TempDir()}),
				agentkit.WithForkAgent("fork", "Continue on a branch.", forkInput),
				agentkit.WithInstructionRefresh(mode.r),
				agentkit.WithClock(newFakeClock().now),
			)
			if err != nil {
				t.Fatal(err)
			}
			defer kit.Close()
			agent := agentturn.New(kit.Config())
			defer kit.Attach(agent)()
			if _, err := agent.Prompt(t.Context(), openresponses.UserText("go")); err != nil {
				t.Fatal(err)
			}
			reqs := model.requests()
			if len(reqs) != 4 {
				t.Fatalf("the model was sent %d requests, want 4", len(reqs))
			}
			parent, fork, after := reqs[1], reqs[2], reqs[3]
			if fork.Instructions != parent.Instructions {
				t.Fatalf("the fork's instructions differ from its parent's:\n fork:   %q\n parent: %q", fork.Instructions, parent.Instructions)
			}
			if got, want := asJSON(t, fork.Tools), asJSON(t, parent.Tools); got != want {
				t.Fatalf("the fork's tools differ from its parent's:\n fork:   %s\n parent: %s", got, want)
			}
			if got, want := asJSON(t, fork.Input[:len(parent.Input)]), asJSON(t, parent.Input); got != want {
				t.Fatalf("the fork's input does not begin with its parent's:\n fork:   %s\n parent: %s", got, want)
			}
			if notesIn(fork) != 1 || notesIn(after) != 1 {
				t.Fatalf("notes: fork %d, parent after %d; want one each", notesIn(fork), notesIn(after))
			}
			if after.Instructions != parent.Instructions {
				t.Fatal("the parent's instructions changed under a held mode")
			}
		})
	}
}

// A child ChildConfig composed holds its instructions as the parent
// does: another session's write between its requests leaves them byte
// for byte and is told to it as a note, and PartsFor still knows the
// held text.
func TestAChildConfigChildHoldsItsInstructions(t *testing.T) {
	for _, mode := range heldModes {
		t.Run(mode.name, func(t *testing.T) {
			store := memStore(t, agentmemory.Entry{Scope: "user", Name: "likes-tea", Content: "tea, not coffee"})
			write := agenttool.New("note", "write a note",
				func(context.Context, agenttool.NoArgs) (string, error) {
					return "ok", otherWrites(store, "likes-cake", "cake, always")
				})
			child := &scriptModel{turns: []func(*openresponses.Emitter) error{callTurn("note", `{}`)}}
			kit, err := agentkit.New(t.Context(),
				agentkit.WithModel(stubModel{}, "test-model"),
				agentkit.WithInstructions("Be the parent."),
				agentkit.WithMemory(store, "user"),
				agentkit.WithInstructionRefresh(mode.r),
				agentkit.WithClock(newFakeClock().now),
			)
			if err != nil {
				t.Fatal(err)
			}
			defer kit.Close()
			cfg, err := kit.ChildConfig(agentturn.Config{
				Name: "explore", Instructions: "Explore.", Model: child, ModelName: "test-model",
				Tools: []agenttool.Tool{write},
			}, agentkit.PartMemory)
			if err != nil {
				t.Fatal(err)
			}
			var n notes
			if _, err := agentturn.New(n.wrap(cfg)).Prompt(t.Context(), openresponses.UserText("go")); err != nil {
				t.Fatal(err)
			}
			reqs := child.requests()
			if len(reqs) != 2 {
				t.Fatalf("child requests = %d, want 2", len(reqs))
			}
			if reqs[1].Instructions != reqs[0].Instructions {
				t.Fatalf("the child's instructions changed under a held mode:\n before: %q\n after:  %q", reqs[0].Instructions, reqs[1].Instructions)
			}
			got := n.list()
			if len(got) != 1 || notesIn(reqs[1]) != 1 {
				t.Fatalf("notes = %d (request carries %d), want 1", len(got), notesIn(reqs[1]))
			}
			if m, _ := unwrapMessage(got[0]); !strings.Contains(m.Text(), "cake, always") {
				t.Fatalf("the note does not give the new entry: %q", m.Text())
			}
			prov, ok := agentturn.ProvenanceOf(got[0])
			if !ok || len(prov.Layers) != 1 || prov.Layers[0].ID != agentmemory.PartID("user", "likes-cake") || prov.Layers[0].Source != agentkit.SourceMemory {
				t.Fatalf("the note's provenance = %+v, want the new entry from memory", prov)
			}
			last, _ := kit.PartsFor(t.Context(), openresponses.Request{Instructions: reqs[1].Instructions})
			if agentsession.JoinInstructions(last) != reqs[1].Instructions {
				t.Fatalf("PartsFor(the child's held request) = %+v, want parts joining to what it sent", last)
			}
		})
	}
}

// A ChildConfig child run with no session of its own carries its
// parent's session and scope on its context, yet holds its instructions
// apart from its parent's: with the parent's turns and the child's calls
// interleaved, and another session writing to memory in between, each
// keeps its own instructions byte for byte across its own requests.
func TestASessionlessChildHoldsApartFromItsParent(t *testing.T) {
	for _, mode := range heldModes {
		t.Run(mode.name, func(t *testing.T) {
			store := memStore(t, agentmemory.Entry{Scope: "user", Name: "likes-tea", Content: "tea, not coffee"})
			var writes atomic.Int32
			write := agenttool.New("note", "write a note",
				func(context.Context, agenttool.NoArgs) (string, error) {
					n := writes.Add(1)
					return "ok", otherWrites(store, "likes-cake", strings.Repeat("cake ", int(n)))
				})
			child := &scriptModel{turns: []func(*openresponses.Emitter) error{
				callTurnID("c1", "note", `{}`), textTurn("one"),
				callTurnID("c2", "note", `{}`), textTurn("two"),
			}}
			parent := &scriptModel{turns: []func(*openresponses.Emitter) error{
				callTurnID("p1", "ask", `{}`), callTurnID("p2", "ask", `{}`),
			}}
			var childCfg agentturn.Config
			ask := agenttool.New("ask", "ask the child",
				func(ctx context.Context, _ agenttool.NoArgs) (string, error) {
					_, err := agentturn.New(childCfg).Prompt(ctx, openresponses.UserText("look"))
					return "asked", err
				})
			kit, err := agentkit.New(t.Context(),
				agentkit.WithModel(parent, "test-model"),
				agentkit.WithInstructions("Be the parent."),
				agentkit.WithTools(ask),
				agentkit.WithMemory(store, "user"),
				agentkit.WithInstructionRefresh(mode.r),
				agentkit.WithClock(newFakeClock().now),
			)
			if err != nil {
				t.Fatal(err)
			}
			defer kit.Close()
			if childCfg, err = kit.ChildConfig(agentturn.Config{
				Name: "explore", Instructions: "Explore.", Model: child, ModelName: "test-model",
				Tools: []agenttool.Tool{write},
			}, agentkit.PartMemory); err != nil {
				t.Fatal(err)
			}
			agent := agentturn.New(kit.Config())
			defer kit.Attach(agent)()
			if _, err := agent.Prompt(t.Context(), openresponses.UserText("go")); err != nil {
				t.Fatal(err)
			}
			preqs, creqs := parent.requests(), child.requests()
			if len(preqs) != 3 || len(creqs) != 4 {
				t.Fatalf("requests: parent %d, child %d; want 3 and 4", len(preqs), len(creqs))
			}
			for i, r := range preqs[1:] {
				if r.Instructions != preqs[0].Instructions {
					t.Fatalf("the parent's request %d re-rendered its instructions:\n first: %q\n now:   %q", i+1, preqs[0].Instructions, r.Instructions)
				}
			}
			for i, r := range creqs[1:] {
				if r.Instructions != creqs[0].Instructions {
					t.Fatalf("the child's request %d re-rendered its instructions:\n first: %q\n now:   %q", i+1, creqs[0].Instructions, r.Instructions)
				}
			}
			if preqs[0].Instructions == creqs[0].Instructions {
				t.Fatal("the parent and the child sent the same instructions")
			}
			if notesIn(preqs[1]) != 1 || notesIn(preqs[2]) != 2 {
				t.Fatalf("parent notes: %d then %d, want one per child's write", notesIn(preqs[1]), notesIn(preqs[2]))
			}
		})
	}
}

// A conversation resumed by a new kit while its cache is warm begins
// with the instructions its session last sent, byte for byte, though
// another session wrote to memory meanwhile, and is told of the write
// as one note; past RefreshWhenCold's lifetime it renders fresh.
func TestAWarmResumeRestoresHeldInstructions(t *testing.T) {
	for _, tc := range []struct {
		name  string
		r     agentkit.Refresh
		after time.Duration
		held  bool
	}{
		{"never, much later", agentkit.RefreshNever(), 3 * time.Hour, true},
		{"when cold, warm", agentkit.RefreshWhenCold(time.Hour), time.Minute, true},
		{"when cold, cold", agentkit.RefreshWhenCold(time.Hour), 2 * time.Hour, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := profileStore(t)
			sessions := agentsession.NewMemoryStore()
			clock := &fakeClock{t: time.Now()}
			build := func(model *scriptModel, session agentkit.Option) *agentkit.Kit {
				kit, err := agentkit.New(t.Context(),
					agentkit.WithModel(model, "test-model"),
					agentkit.WithInstructions("PRODUCT"),
					agentkit.WithTools(namedTool(t, "read")),
					agentkit.WithMemory(store, "user"),
					agentkit.WithInstructionRefresh(tc.r),
					agentkit.WithClock(clock.now),
					session,
				)
				if err != nil {
					t.Fatal(err)
				}
				return kit
			}
			run := func(kit *agentkit.Kit, text string) {
				agent := agentturn.New(kit.Config(), kit.AgentOptions()...)
				defer kit.Attach(agent)()
				if _, err := agent.Prompt(t.Context(), openresponses.UserText(text)); err != nil {
					t.Fatal(err)
				}
			}
			first := &scriptModel{}
			kit := build(first, agentkit.WithSession(sessions, agentsession.Header{CWD: t.TempDir()}))
			run(kit, "go")
			sid := kit.Session().ID()
			_ = kit.Close()
			recorded := first.requests()[0].Instructions

			if err := otherWrites(store, "profile", "prefers Go"); err != nil {
				t.Fatal(err)
			}
			clock.advance(tc.after)
			second := &scriptModel{}
			kit = build(second, agentkit.WithResumedSession(sessions, sid))
			defer kit.Close()
			run(kit, "again")
			req := second.requests()[0]
			if !tc.held {
				if req.Instructions == recorded || !strings.Contains(req.Instructions, "prefers Go") || notesIn(req) != 0 {
					t.Fatalf("a cold resume did not render fresh (notes %d): %q", notesIn(req), req.Instructions)
				}
				return
			}
			if req.Instructions != recorded {
				t.Fatalf("the resumed conversation's instructions differ from the recorded ones:\n recorded: %q\n resumed:  %q", recorded, req.Instructions)
			}
			if n := notesIn(req); n != 1 {
				t.Fatalf("the first request after the resume carries %d notes, want 1", n)
			}
		})
	}
}
