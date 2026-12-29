package memorypass_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agentkit/memorypass"
	"github.com/ChristopherDavenport/agentmemory"
	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"
)

// model answers each request with the next of its calls, a tool's name and its
// arguments, and then with "done".
type model struct {
	mu    sync.Mutex
	calls [][2]string
	sent  []openresponses.Request
}

func (m *model) CreateStream(_ context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sent = append(m.sent, req)
	e := openresponses.NewEmitter(sink, openresponses.NewResponse(req))
	if err := e.Start(); err != nil {
		return err
	}
	if len(m.calls) > 0 {
		call := m.calls[0]
		m.calls = m.calls[1:]
		w, err := e.FunctionCall(fmt.Sprintf("call-%d", len(m.sent)), call[0])
		if err != nil {
			return err
		}
		if err := errors.Join(w.Arguments(call[1]), w.Close()); err != nil {
			return err
		}
		return e.Complete()
	}
	w, err := e.Message(openresponses.PhaseFinalAnswer)
	if err != nil {
		return err
	}
	if err := errors.Join(w.Text("done"), w.Close()); err != nil {
		return err
	}
	return e.Complete()
}

var said = openresponses.Items{openresponses.UserText("I like tabs"), openresponses.UserText("and vim")}

// host is a kit whose conversation passes run for, over store, with a memory
// that holds the person's "style".
func host(t *testing.T, opts ...agentkit.Option) (*agentkit.Kit, *agentmemory.MemStore, agentsession.Store) {
	t.Helper()
	store, sessions := agentmemory.NewMemStore(), agentsession.NewMemoryStore()
	if _, err := store.Put(t.Context(), agentmemory.Entry{Scope: "user", Name: "style", Content: "spaces"}); err != nil {
		t.Fatal(err)
	}
	kit, err := agentkit.New(t.Context(), append(opts,
		agentkit.WithModel(&model{}, "m"), agentkit.WithInstructions("THE AGENT'S OWN PROMPT"),
		agentkit.WithMemory(store, "user"), agentkit.WithMemoryArchive("old"),
		agentkit.WithSession(sessions, agentsession.Header{}))...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = kit.Close() })
	return kit, store, sessions
}

func passOf(store agentmemory.Store, m openresponses.Streamer) memorypass.Pass {
	return memorypass.Pass{
		Store: store, Scopes: []agentmemory.Scope{"user"}, Archives: []agentmemory.Scope{"old"},
		Key: "project-x", SpawnID: "the-pass", Config: agentturn.Config{Model: m, ModelName: "m"},
	}
}

func content(t *testing.T, store agentmemory.Store, name string) string {
	t.Helper()
	e, err := store.Get(t.Context(), "user", name)
	if errors.Is(err, agentmemory.ErrNotFound) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return e.Content
}

// A pass reads what was said and the memory block, writes in a subsession of
// the conversation, and its writes are one batch that Undo takes back; the
// next pass goes on in the same subsession and knows the entries passes wrote
// from the others.
func TestAPassWritesAndIsUndone(t *testing.T) {
	kit, store, sessions := host(t)
	m := &model{calls: [][2]string{
		{agentmemory.SaveTool, `{"scope":"user","name":"editor","content":"vim"}`},
		{agentmemory.InsertTool, `{"scope":"old","content":"a long story"}`},
	}}
	res, err := passOf(store, m).Run(t.Context(), kit, said)
	if err != nil || len(res.Changes) != 2 || res.Capped || res.End == nil || res.End.Reason != agentturn.ReasonDone {
		t.Fatalf("the pass: %+v, %v", res, err)
	}
	if got := content(t, store, "editor"); got != "vim" {
		t.Errorf("the entry = %q", got)
	}
	first := m.sent[0]
	if !strings.Contains(first.Instructions, "background memory pass") || !strings.Contains(first.Instructions, "spaces") || strings.Contains(first.Instructions, "THE AGENT'S OWN PROMPT") {
		t.Errorf("the pass's instructions:\n%s", first.Instructions)
	}
	if in, _ := json.Marshal(first.Input); !strings.Contains(string(in), "I like tabs") || !strings.Contains(string(in), "and vim") {
		t.Errorf("the pass's input: %s", in)
	}
	child, err := sessions.Open(t.Context(), agentsession.SpawnedSessionID(kit.SessionID(), "the-pass"))
	if err != nil || child.Header().ParentSession != kit.SessionID() {
		t.Fatalf("the pass's subsession: %v", err)
	}
	if s := res.Changes[0].Session; s != child.ID() {
		t.Errorf("the write names the session %q, want the pass's %q", s, child.ID())
	}

	// The next pass, which is told who wrote what it changes.
	m = &model{calls: [][2]string{
		{agentmemory.SaveTool, `{"scope":"user","name":"editor","content":"helix"}`},
		{agentmemory.SaveTool, `{"scope":"user","name":"style","content":"tabs"}`},
		{agentmemory.SaveTool, `{"scope":"user","name":"new","content":"x"}`},
		{agentmemory.SearchTool, `{"query":"vim"}`},
	}}
	p := passOf(store, m)
	var foreign, decided []string
	p.Decide = func(_ context.Context, c memorypass.Call) (*agentturn.ToolDecision, error) {
		decided = append(decided, c.Name)
		if c.Writes != (c.Call.Name == agentmemory.SaveTool) {
			t.Errorf("%s: Writes = %v", c.Call.Name, c.Writes)
		}
		if c.Foreign {
			foreign = append(foreign, c.Name)
			return &agentturn.ToolDecision{Action: agentturn.Block, Reason: "ask the person"}, nil
		}
		return nil, nil
	}
	if res, err = p.Run(t.Context(), kit, said); err != nil || len(res.Changes) != 2 {
		t.Fatalf("the second pass: %+v, %v", res, err)
	}
	if !slices.Equal(foreign, []string{"style"}) || !slices.Equal(decided, []string{"editor", "style", "new", ""}) {
		t.Errorf("foreign %q of %q", foreign, decided)
	}

	for i, want := range []string{"vim", "", ""} {
		undone, err := memorypass.Undo(t.Context(), store, "project-x")
		if err != nil || (undone.Batch == "") != (i == 2) {
			t.Fatalf("undo %d: %+v, %v", i, undone, err)
		}
		if got := content(t, store, "editor"); got != want {
			t.Errorf("after undo %d the entry = %q, want %q", i, got, want)
		}
	}
	if got := content(t, store, "style"); got != "spaces" {
		t.Errorf("the person's entry = %q", got)
	}
	if undone, err := memorypass.Undo(t.Context(), store, "project-y"); err != nil || undone.Batch != "" {
		t.Errorf("another project's undo: %+v, %v", undone, err)
	}
}

// A write lands only on the entry as it was when the host was asked about the
// call: one something changed while the answer was waited for is left, and the
// result says so once.
func TestAPassWritesOnlyOverWhatItRead(t *testing.T) {
	for _, call := range [][2]string{
		{agentmemory.SaveTool, `{"scope":"user","name":"style","content":"tabs"}`},
		{agentmemory.PatchTool, `{"scope":"user","name":"style","old_text":"spaces","new_text":"tabs"}`},
		{agentmemory.ForgetTool, `{"scope":"user","name":"style"}`},
	} {
		for _, change := range []string{"", "two spaces", "gone"} {
			kit, store, _ := host(t)
			p := passOf(store, &model{calls: [][2]string{call}})
			p.Decide = func(ctx context.Context, _ memorypass.Call) (*agentturn.ToolDecision, error) {
				var err error
				switch change {
				case "two spaces":
					_, err = store.Put(ctx, agentmemory.Entry{Scope: "user", Name: "style", Content: change})
				case "gone":
					_, err = store.Forget(ctx, "user", "style")
				}
				return nil, err
			}
			res, err := p.Run(t.Context(), kit, said)
			if err != nil {
				t.Fatal(err)
			}
			want, left := map[string]string{"": "tabs", "two spaces": change}[change], []string{"user/style"}
			if change == "" {
				left = nil
				if call[0] == agentmemory.ForgetTool {
					want = ""
				}
			}
			if call[0] == agentmemory.PatchTool && change == "gone" {
				left = nil // the tool finds nothing to patch and writes nothing
			}
			if got := content(t, store, "style"); got != want || !slices.Equal(res.Left, left) || (len(res.Changes) == 1) != (change == "") {
				t.Errorf("%s, changed to %q: the entry = %q, want %q; %+v", call[0], change, got, want, res)
			}
		}
	}
}

// A pass sends no request its cap leaves too little for, and each one it
// sends may write no more than what is left; a scope the block shows is held
// to what a block holds.
func TestAPassStaysWithinItsBounds(t *testing.T) {
	kit, store, _ := host(t)
	m := &model{}
	p := passOf(store, m)
	p.MaxTokens = 300
	if res, err := p.Run(t.Context(), kit, said); err != nil || !res.Capped || len(m.sent) != 0 {
		t.Fatalf("a cap of 300: %+v, %v, %d requests", res, err, len(m.sent))
	}
	long, _ := json.Marshal(strings.Repeat("x", agentmemory.DefaultMaxEntryBytes))
	for _, n := range []string{"a", "b", "c", "d", "e", "f", "g", "h"} {
		m.calls = append(m.calls, [2]string{agentmemory.SaveTool, `{"scope":"user","name":"` + n + `","content":` + string(long) + `}`})
	}
	p.MaxTokens, p.Config.MaxTurns = 1<<20, 20
	res, err := p.Run(t.Context(), kit, said)
	if err != nil {
		t.Fatal(err)
	}
	if out := m.sent[0].MaxOutputTokens; out == nil || *out >= p.MaxTokens {
		t.Errorf("the first request may write %v tokens", out)
	}
	if held := len(res.Changes) * agentmemory.DefaultMaxEntryBytes; len(res.Changes) == 0 || len(res.Changes) == 8 || held > agentmemory.DefaultMaxTotalBytes {
		t.Errorf("%d entries, %d bytes, were saved in a scope of %d", len(res.Changes), held, agentmemory.DefaultMaxTotalBytes)
	}
	m.sent = nil
	if res, err := p.Run(t.Context(), kit, nil); err != nil || res.End != nil || len(m.sent) != 0 {
		t.Errorf("a pass over nothing: %+v, %v", res, err)
	}
}

// scans counts the reads of the journal.
type scans struct {
	*agentmemory.MemStore
	n int
}

func (s *scans) Journal(ctx context.Context, after uint64) iter.Seq2[agentmemory.Change, error] {
	s.n++
	return s.MemStore.Journal(ctx, after)
}

// Who wrote an entry last is told from one read of the journal a pass: an
// entry of a pass's that the person saved since, to the same content too, or
// saves while the pass runs, is theirs, and one this pass wrote is not.
func TestAPassTellsWhoWroteAnEntryFromOneRead(t *testing.T) {
	kit, store, _ := host(t)
	save := func(name, content string) [2]string {
		return [2]string{agentmemory.SaveTool, `{"scope":"user","name":"` + name + `","content":"` + content + `"}`}
	}
	put := func(name, content string) {
		if _, err := store.Put(t.Context(), agentmemory.Entry{Scope: "user", Name: name, Content: content}); err != nil {
			t.Error(err)
		}
	}
	if _, err := passOf(store, &model{calls: [][2]string{save("kept", "1"), save("saved-again", "1"), save("during", "1")}}).Run(t.Context(), kit, said); err != nil {
		t.Fatal(err)
	}
	put("saved-again", "1")
	counted := &scans{MemStore: store}
	p := passOf(counted, &model{calls: [][2]string{save("kept", "2"), save("kept", "3"), save("saved-again", "2"), save("during", "2")}})
	got := map[string]bool{}
	p.Decide = func(_ context.Context, c memorypass.Call) (*agentturn.ToolDecision, error) {
		got[c.Name] = got[c.Name] || c.Foreign
		if c.Name == "saved-again" {
			put("during", "1")
		}
		return nil, nil
	}
	if _, err := p.Run(t.Context(), kit, said); err != nil {
		t.Fatal(err)
	}
	if want := map[string]bool{"kept": false, "saved-again": true, "during": true}; !maps.Equal(got, want) {
		t.Errorf("foreign: %v, want %v", got, want)
	}
	if counted.n != 1 {
		t.Errorf("the journal was read %d times, want once", counted.n)
	}
}

// A conversation the kit keeps the memory from has no pass, and a key that
// could begin another's is refused, as is its Undo.
func TestAPassThatMayNotRun(t *testing.T) {
	type caller struct{}
	kit, store, _ := host(t, agentkit.WithMemoryFilter(func(ctx context.Context) bool { return ctx.Value(caller{}) == nil }))
	m := &model{}
	if _, err := passOf(store, m).Run(context.WithValue(t.Context(), caller{}, true), kit, said); err == nil || len(m.sent) != 0 {
		t.Errorf("a pass for a caller: %v, %d requests", err, len(m.sent))
	}
	p := passOf(store, m)
	p.Key = "project-x/y"
	if _, err := p.Run(t.Context(), kit, said); err == nil || len(m.sent) != 0 {
		t.Errorf("a pass with the key %q: %v, %d requests", p.Key, err, len(m.sent))
	}
	if _, err := memorypass.Undo(t.Context(), store, p.Key); err == nil {
		t.Errorf("an undo of the key %q was tried", p.Key)
	}
	if _, err := passOf(store, m).Run(t.Context(), kit, said); err != nil || len(m.sent) != 1 {
		t.Errorf("a pass for the person: %v, %d requests", err, len(m.sent))
	}
}
