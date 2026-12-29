package agentkit_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"
)

// leftOpen is a session whose process stopped with something of every kind
// open, and what the process after it finds.
type leftOpen struct {
	store agentsession.Store
	// first is the store as the first process has it, cut for good as it stops.
	first *cutStore
	id    string
	// far is where the work of the tool remote runs, which outlives the process,
	// and finish lets it end.
	far    *agenttool.LocalTasks
	finish chan struct{}
	looks  int
}

// kit is a kit over the session, with a model of the turns.
func (l *leftOpen) kit(t *testing.T, opened agentkit.Option, turns ...func(*openresponses.Emitter) error) (*agentkit.Kit, *agentkit.Control, *scriptModel) {
	t.Helper()
	model := &scriptModel{turns: turns}
	schema := json.RawMessage(`{"type":"object"}`)
	hands := func(where *agenttool.LocalTasks) func(context.Context, agenttool.Call) (agenttool.Result, error) {
		return func(ctx context.Context, _ agenttool.Call) (agenttool.Result, error) {
			task, err := where.Start(ctx, func(ctx context.Context) (agenttool.Result, error) {
				select {
				case <-l.finish:
					return agenttool.Text("the far work is done"), nil
				case <-ctx.Done():
					return agenttool.Result{}, ctx.Err()
				}
			})
			res := agenttool.Text("started")
			res.Task = task
			return res, err
		}
	}
	job := func(ctx context.Context, call agenttool.Call) (agenttool.Result, error) {
		return agenttool.Text("started"), agenttool.BackgroundStart(ctx, "job", string(call.Args))
	}
	kit, err := agentkit.New(t.Context(),
		agentkit.WithModel(model, "test-model"), agentkit.WithTasks(), opened,
		agentkit.WithTools(
			agenttool.NewFunc("remote", "work elsewhere", schema, hands(l.far), agenttool.WithTaskResumer(func(_ context.Context, started agenttool.Background) (agenttool.Task, error) {
				if task, ok := l.far.Get(started.ID); ok {
					return task, nil
				}
				return nil, agenttool.ErrTaskLost
			})),
			agenttool.NewFunc("local", "work here", schema, hands(&agenttool.LocalTasks{})),
			agenttool.NewFunc("job", "work that is no task", schema, job),
			agenttool.NewFunc("look", "may run twice", schema, func(context.Context, agenttool.Call) (agenttool.Result, error) {
				l.looks++
				if l.looks == 1 {
					l.first.cut.Store(true)
				}
				return agenttool.Text("seen"), nil
			}, agenttool.WithReplay(func(context.Context, json.RawMessage) agenttool.Replay { return agenttool.ReplaySafe })),
		))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { kit.Close() })
	agent := agentturn.New(kit.Config(), kit.AgentOptions()...)
	t.Cleanup(kit.Attach(agent))
	ctl, err := kit.Control(agent)
	if err != nil {
		t.Fatal(err)
	}
	return kit, ctl, model
}

func newLeftOpen(t *testing.T) *leftOpen {
	t.Helper()
	ctx := t.Context()
	l := &leftOpen{store: agentsession.NewMemoryStore(), far: &agenttool.LocalTasks{}, finish: make(chan struct{})}
	l.first = &cutStore{Store: l.store}
	said := textTurn("ok")
	kit, ctl, _ := l.kit(t, agentkit.WithSession(l.first, agentsession.Header{}),
		said,
		callTurnID("call-left", "job", `{"n":"left"}`), said,
		callTurnID("call-remote", "remote", `{}`), callTurnID("call-local", "local", `{}`),
		callTurnID("call-job", "job", `{"n":"here"}`), callTurnID("call-look", "look", `{}`))
	l.id = kit.SessionID()
	if _, err := ctl.Prompt(ctx, openresponses.UserText("begin")); err != nil {
		t.Fatal(err)
	}
	fork := kit.Session().Leaf()
	if _, err := ctl.Prompt(ctx, openresponses.UserText("this way")); err != nil {
		t.Fatal(err)
	}
	if err := ctl.ContinueFrom(ctx, fork); err != nil {
		t.Fatal(err)
	}
	if err := agenttool.SourceStart(agenttool.ContextWithRecorder(ctx, kit.Recorder().RecordFunc()), "source", "a server", ""); err != nil {
		t.Fatal(err)
	}
	// It dies as look runs.
	_, _ = ctl.Prompt(ctx, openresponses.UserText("that way"))
	if l.looks != 1 {
		t.Fatal("the process did not get to its end")
	}
	return l
}

// open is what the session's record says is started and not ended.
func (l *leftOpen) open(t *testing.T) []string {
	t.Helper()
	last := map[string]bool{}
	for _, e := range openSession(t, l.store, l.id).Entries() {
		var b agenttool.Background
		if c, ok := e.(*agentsession.CustomEntry); ok && c.NS == agenttool.BackgroundNS && json.Unmarshal(c.Data, &b) == nil {
			id := b.ID
			if b.Kind == agenttool.BackgroundKindTask {
				id = "" // the store's own
			}
			last[strings.TrimSpace(fmt.Sprintf("%s %s %s", c.CallID, b.Kind, id))] = b.Phase == agenttool.BackgroundStarted
		}
	}
	var out []string
	for name, open := range last {
		if open {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

func TestTakeUp(t *testing.T) {
	l := newLeftOpen(t)
	before := []string{`call-job job {"n":"here"}`, `call-left job {"n":"left"}`, "call-local task", "call-remote task", "source source"}
	if got := l.open(t); !slices.Equal(got, before) {
		t.Fatalf("left open: %q, want %q", got, before)
	}

	_, ctl, model := l.kit(t, agentkit.WithResumedSession(l.store, l.id))
	answers, err := ctl.TakeUp(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "the lost task's end", func() bool { return len(l.open(t)) == 1 })
	if got := l.open(t); !slices.Equal(got, []string{"call-remote task"}) {
		t.Errorf("open after it: %q, want the task its tool found", got)
	}
	if len(model.requests()) != 0 || l.looks != 1 {
		t.Errorf("it asked the model %d times and ran look %d times", len(model.requests()), l.looks)
	}
	if len(answers) != 1 || answers[0].CallID != "call-look" || answers[0].Output != nil || answers[0].Reason != agentturn.RunAgainSafeReason {
		t.Fatalf("answers %+v, want look run again", answers)
	}
	if _, err := ctl.TakeUp(t.Context()); err == nil {
		t.Error("it was done twice: a second one would end what this process runs")
	}

	if _, err := ctl.Resume(t.Context(), answers...); err != nil {
		t.Fatal(err)
	}
	if l.looks != 2 {
		t.Errorf("look ran %d times, want again", l.looks)
	}
	close(l.finish)
	eventually(t, "the far work's result", func() bool {
		sent := model.requests()
		b, err := json.Marshal(sent[len(sent)-1])
		return err == nil && strings.Contains(string(b), "the far work is done")
	})
	eventually(t, "nothing open", func() bool { return len(l.open(t)) == 0 && !ctl.State().Running })
}

// One step that fails leaves the others to be done.
func TestTakeUpGoesOnPastAFailure(t *testing.T) {
	l := newLeftOpen(t)
	failing := &failingStore{Store: l.store, match: func(e agentsession.Entry) bool {
		c, ok := e.(*agentsession.CustomEntry)
		return ok && c.NS == agenttool.BackgroundNS && strings.Contains(string(c.Data), `"kind":"source"`)
	}}
	_, ctl, _ := l.kit(t, agentkit.WithResumedSession(failing, l.id))
	if _, err := ctl.TakeUp(t.Context()); err == nil || !strings.Contains(err.Error(), "the sources watched before") {
		t.Errorf("err = %v, want the source's", err)
	}
	eventually(t, "the rest's end", func() bool { return slices.Equal(l.open(t), []string{"call-remote task", "source source"}) })
}

// A record that cannot be read leaves everything as it was, to be tried again.
// The one read that may fail is that of the session a fork was made from.
func TestTakeUpAgainAfterAFailedRead(t *testing.T) {
	l := newLeftOpen(t)
	var at string
	for _, e := range openSession(t, l.store, l.id).Entries() {
		if item, ok := e.(*agentsession.ItemEntry); ok {
			if call, ok := item.Item.(*openresponses.FunctionCall); ok && call.CallID == "call-look" {
				at = item.ID
			}
		}
	}
	fork, err := l.store.Create(t.Context(), agentsession.Header{ParentSession: l.id, Base: at})
	if err != nil {
		t.Fatal(err)
	}
	l.id = fork.ID()
	store := &unreadStore{Store: l.store}
	_, ctl, _ := l.kit(t, agentkit.WithResumedSession(store, l.id))
	before := l.open(t)

	store.away.Store(true)
	if _, err := ctl.TakeUp(t.Context()); err == nil || !strings.Contains(err.Error(), "store away") {
		t.Fatalf("err = %v, want the read's", err)
	}
	if got := l.open(t); !slices.Equal(got, before) {
		t.Errorf("open after the failed read: %q, want %q", got, before)
	}

	store.away.Store(false)
	if _, err := ctl.TakeUp(t.Context()); err != nil {
		t.Fatalf("the second try: %v", err)
	}
	eventually(t, "the lost work's end", func() bool { return slices.Equal(l.open(t), []string{"call-remote task"}) })
}

// unreadStore fails to read a session, as [agentsession.Reader], while away.
type unreadStore struct {
	agentsession.Store
	away atomic.Bool
}

func (s *unreadStore) Read(ctx context.Context, id string) (*agentsession.Session, error) {
	if s.away.Load() {
		return nil, errors.New("store away")
	}
	return s.Store.(agentsession.Reader).Read(ctx, id)
}

// A task this process started is open on the record as one left open is.
func TestTakeUpRefusesOnceATaskRuns(t *testing.T) {
	l := newLeftOpen(t)
	_, ctl, _ := l.kit(t, agentkit.WithSession(l.store, agentsession.Header{}),
		callTurnID("call-own", "remote", `{}`), textTurn("ok"), textTurn("ok"))
	if _, err := ctl.Prompt(t.Context(), openresponses.UserText("begin")); err != nil {
		t.Fatal(err)
	}
	if _, err := ctl.TakeUp(t.Context()); err == nil || !strings.Contains(err.Error(), "running already") {
		t.Errorf("err = %v, want it refused", err)
	}
	close(l.finish)
}

type failingStore struct {
	agentsession.Store
	match func(agentsession.Entry) bool
}

func (s *failingStore) Append(ctx context.Context, id string, e agentsession.Entry) (string, error) {
	if s.match(e) {
		return "", errors.New("store away")
	}
	return s.Store.Append(ctx, id, e)
}

func TestTakeUpWithNothingToTakeUp(t *testing.T) {
	kit, err := agentkit.New(t.Context(), agentkit.WithModel(&scriptModel{}, "m"))
	if err != nil {
		t.Fatal(err)
	}
	defer kit.Close()
	ctl, err := kit.Control(agentturn.New(kit.Config()))
	if err != nil {
		t.Fatal(err)
	}
	if answers, err := ctl.TakeUp(t.Context()); answers != nil || err != nil {
		t.Errorf("a kit that records nothing: %v, %v", answers, err)
	}
}

func eventually(t *testing.T, what string, done func() bool) {
	t.Helper()
	for range 1000 {
		if done() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("not within five seconds: %s", what)
}
