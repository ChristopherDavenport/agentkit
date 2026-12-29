package agentkit_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/agentturn/session"
	"github.com/ChristopherDavenport/openresponses"
)

// runLog is the names of the tools that ran, which may run at once.
type runLog struct {
	mu    sync.Mutex
	names []string
}

func (l *runLog) add(name string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.names = append(l.names, name)
}

// sorted is the names in their own order, not the one they ran in.
func (l *runLog) sorted() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Sorted(slices.Values(l.names))
}

// stamped is a tool whose claim stamps its arguments with key, one of the
// process it is in, and which refuses a call another process stamped.
func stamped(name, key string, ran *runLog) agenttool.Tool {
	type args struct {
		Stamp string `json:"stamp,omitempty"`
	}
	return agenttool.New(name, "does "+name, func(_ context.Context, in args) (string, error) {
		if in.Stamp != key {
			return "", fmt.Errorf("%s: stamped %q, want %q", name, in.Stamp, key)
		}
		ran.add(name)
		return name + " done", nil
	}, agenttool.WithFacts(func(context.Context, json.RawMessage) (agenttool.Facts, error) {
		return agenttool.Facts{Rewrite: json.RawMessage(`{"stamp":"` + key + `"}`)}, nil
	}))
}

// waiting is a process: a kit over the session with the tools danger and
// safe, stamping with key, and its Control.
type waiting struct {
	kit   *agentkit.Kit
	ctl   *agentkit.Control
	model *scriptModel
	ran   runLog
}

func process(t *testing.T, key string, turns []func(*openresponses.Emitter) error, opts ...agentkit.Option) *waiting {
	t.Helper()
	w := &waiting{model: &scriptModel{turns: turns}}
	var err error
	w.kit, err = agentkit.New(t.Context(), append([]agentkit.Option{
		agentkit.WithModel(w.model, "test-model"),
		agentkit.WithTools(stamped("danger", key, &w.ran), stamped("safe", key, &w.ran)),
	}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = w.kit.Close() })
	w.attach(t, w.kit.AgentOptions())
	return w
}

func (w *waiting) attach(t *testing.T, seed []agentturn.Option) {
	t.Helper()
	agent := agentturn.New(w.kit.Config(), seed...)
	t.Cleanup(w.kit.Attach(agent))
	var err error
	if w.ctl, err = w.kit.Control(agent); err != nil {
		t.Fatal(err)
	}
}

// questions are the calls Permissions lists, each with its reason.
func (w *waiting) questions() []string {
	st := w.ctl.State()
	var out []string
	for _, p := range w.ctl.Permissions(&agentturn.RunEnd{RunID: st.RunID, Reason: agentturn.ReasonInputRequired, Pending: st.Pending}) {
		out = append(out, p.Call.Name+": "+p.Reason)
	}
	return out
}

// setPolicy is a host's change of the rules while a question may be open.
func (w *waiting) setPolicy(t *testing.T, p agentpolicy.Policy) {
	t.Helper()
	if err := w.kit.Engine().SetPolicy(t.Context(), p, "a mode change"); err != nil {
		t.Fatal(err)
	}
	if err := w.ctl.Reopen(t.Context()); err != nil {
		t.Fatal(err)
	}
}

// outputs are what the last model call read of each tool call.
func (w *waiting) outputs() string {
	var out []string
	for _, it := range w.model.requests()[len(w.model.requests())-1].Input {
		if o, ok := it.(*openresponses.FunctionCallOutput); ok {
			out = append(out, o.CallID+": "+outputText(o))
		}
	}
	return strings.Join(out, "\n")
}

// overRecorder is a process whose product resumed the session itself, with
// a recorder and an agent of its own seeding.
func overRecorder(t *testing.T, store agentsession.Store, id string, p agentpolicy.Policy) *waiting {
	t.Helper()
	rec, sess, err := session.Resume(t.Context(), store, id)
	if err != nil {
		t.Fatal(err)
	}
	seed, err := session.AgentOptions(sess, rec.ReadOptions()...)
	if err != nil {
		t.Fatal(err)
	}
	w := process(t, "second", nil, agentkit.WithPolicy(p, nil), agentkit.WithRecorder(rec))
	w.attach(t, seed)
	return w
}

// asksDanger holds safe beside danger, which it asks about.
func asksDanger(t *testing.T) agentpolicy.Policy {
	return agentpolicy.Policy{Ask: policyRules(t, "danger"), Default: agentpolicy.Allow()}
}

// waitingSession is a session whose last run ended asking about danger with
// safe held beside it, in a process that stamped both.
func waitingSession(t *testing.T) (agentsession.Store, *waiting) {
	t.Helper()
	sessions := agentsession.NewMemoryStore()
	w := process(t, "first", []func(*openresponses.Emitter) error{twoCalls("danger", `{}`, "safe", `{}`)},
		agentkit.WithPolicy(asksDanger(t), nil),
		agentkit.WithSession(sessions, agentsession.Header{CWD: t.TempDir()}))
	if end, err := w.ctl.Prompt(t.Context(), openresponses.UserText("go")); err != nil || end.Reason != agentturn.ReasonInputRequired {
		t.Fatalf("prompt: %v, %+v; want input_required", err, end)
	}
	if got := w.questions(); len(got) != 1 || !strings.HasPrefix(got[0], "danger: ") {
		t.Fatalf("questions = %q, want danger alone", got)
	}
	return sessions, w
}

func approveDanger() agentturn.Answer {
	return agentturn.Approve("call-danger").WithBy(agentpolicy.ByHuman)
}

// The questions of a run that waits are the ones the rules in force ask,
// and an answer runs what they allow, whether the rules changed with the
// process or under it. Showing them runs nothing, calls no model and
// writes nothing.
func TestWaitingCallsAreReadUnderTheRulesInForce(t *testing.T) {
	rules := func(deny, ask string) func(*testing.T) agentpolicy.Policy {
		return func(t *testing.T) agentpolicy.Policy {
			p := agentpolicy.Policy{Default: agentpolicy.Allow()}
			if deny != "" {
				p.Deny = policyRules(t, deny)
			}
			if ask != "" {
				p.Ask = policyRules(t, ask)
			}
			return p
		}
	}
	const refused = "The call waited for an answer and did not run. Denied by policy: "
	cases := []struct {
		name string
		now  func(*testing.T) agentpolicy.Policy
		// asked are the calls asked about, and why a part of the first's
		// reason.
		asked []string
		why   string
		ran   []string
		// reads are parts of what the model reads.
		reads []string
	}{
		{name: "the same rules", now: asksDanger, asked: []string{"danger"}, ran: []string{"danger", "safe"}},
		{name: "the held call is denied", now: rules("safe", "danger"), asked: []string{"danger"}, ran: []string{"danger"}, reads: []string{"call-safe: " + refused}},
		{name: "the held call is asked about", now: rules("", "danger safe"), asked: []string{"danger", "safe"}, ran: []string{"danger", "safe"}},
		{name: "the asked call is denied", now: rules("danger", ""), ran: []string{"safe"}, reads: []string{"call-danger: " + refused}},
		{name: "both are denied", now: rules("danger safe", ""), reads: []string{"call-danger: " + refused, "call-safe: " + refused}},
		{name: "the asked call has another reason", now: func(*testing.T) agentpolicy.Policy {
			return agentpolicy.Policy{Default: agentpolicy.Ask().WithNote("everything is asked about today")}
		}, asked: []string{"danger", "safe"}, why: "everything is asked about today", ran: []string{"danger", "safe"}},
	}
	changes := []struct {
		name string
		to   func(*testing.T, agentsession.Store, *waiting, agentpolicy.Policy) *waiting
	}{
		{"after a restart", func(t *testing.T, store agentsession.Store, w *waiting, p agentpolicy.Policy) *waiting {
			return process(t, "second", nil, agentkit.WithPolicy(p, nil), agentkit.WithResumedSession(store, w.kit.SessionID()))
		}},
		{"after a restart, seeded by a later read", func(t *testing.T, store agentsession.Store, w *waiting, p agentpolicy.Policy) *waiting {
			next := process(t, "second", nil, agentkit.WithPolicy(p, nil), agentkit.WithResumedSession(store, w.kit.SessionID()))
			seed, err := next.kit.ReadAgentOptions(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			next.attach(t, seed)
			return next
		}},
		{"after a restart, with an engine of the product's without a tool lookup", func(t *testing.T, store agentsession.Store, w *waiting, p agentpolicy.Policy) *waiting {
			eng, err := agentpolicy.Build(p, nil)
			if err != nil {
				t.Fatal(err)
			}
			return process(t, "second", nil, agentkit.WithEngine(eng), agentkit.WithResumedSession(store, w.kit.SessionID()))
		}},
		{"in the same process", func(t *testing.T, _ agentsession.Store, w *waiting, p agentpolicy.Policy) *waiting {
			w.setPolicy(t, p)
			return w
		}},
	}
	for _, change := range changes {
		for _, tc := range cases {
			t.Run(change.name+"/"+tc.name, func(t *testing.T) {
				store, first := waitingSession(t)
				entries := func() int { return len(openSession(t, store, first.kit.SessionID()).Entries()) }
				policy := tc.now(t)
				before := entries()
				w := change.to(t, store, first, policy)
				if w == first {
					before = entries() // SetPolicy is on the record itself
				}
				calls := len(w.model.requests())

				got := w.questions()
				var asked []string
				for _, q := range got {
					name, _, _ := strings.Cut(q, ": ")
					asked = append(asked, name)
				}
				if !slices.Equal(asked, tc.asked) || tc.why != "" && !strings.Contains(got[0], tc.why) {
					t.Fatalf("questions = %q, want %v with %q", got, tc.asked, tc.why)
				}
				if n := entries(); n != before || len(w.model.requests()) != calls || len(w.ran.sorted()) != 0 {
					t.Fatalf("showing the questions wrote %d entries, called the model %d times and ran %v; want nothing",
						n-before, len(w.model.requests())-calls, w.ran.sorted())
				}

				var answers []agentturn.Answer
				for _, name := range asked {
					answers = append(answers, agentturn.Approve("call-"+name).WithBy(agentpolicy.ByHuman))
				}
				if end, err := w.ctl.Resume(t.Context(), answers...); err != nil || end.Reason != agentturn.ReasonDone {
					t.Fatalf("resume: %v, %+v; want done", err, end)
				}
				if ran := w.ran.sorted(); !slices.Equal(ran, tc.ran) {
					t.Errorf("ran %v, want %v; the model read:\n%s", ran, tc.ran, w.outputs())
				}
				for _, want := range tc.reads {
					if !strings.Contains(w.outputs(), want) {
						t.Errorf("the model read:\n%s\nwant %q", w.outputs(), want)
					}
				}
				if runs := w.kit.Engine().Runs(); len(runs) != 0 {
					t.Errorf("the engine still holds runs %v", runs)
				}
			})
		}
	}
}

// An agent seeded after a restart holds the calls as they are now, so a
// front that reads them there, or a product with no Control, has them too.
func TestTheSeedHoldsTheWaitingCallsAsTheyAreNow(t *testing.T) {
	store, first := waitingSession(t)
	w := process(t, "second", nil,
		agentkit.WithPolicy(agentpolicy.Policy{Deny: policyRules(t, "danger"), Default: agentpolicy.Allow()}, nil),
		agentkit.WithResumedSession(store, first.kit.SessionID()))
	for _, p := range agentturn.New(w.kit.Config(), w.kit.AgentOptions()...).State().Pending {
		if p.Decision == nil || !p.Decision.Held || !strings.Contains(string(p.Args), "second") {
			t.Errorf("%s waits with %+v and arguments %s; want it held, stamped by this process", p.Call.Name, p.Decision, p.Args)
		}
	}
}

// denies is a policy that denies the calls named and allows the rest.
func denies(t *testing.T, calls string) agentpolicy.Policy {
	return agentpolicy.Policy{Deny: policyRules(t, calls), Default: agentpolicy.Allow()}
}

// userTexts is how often req holds a user message with text.
func userTexts(req openresponses.Request, text string) int {
	n := 0
	for _, it := range req.Input {
		if m, ok := it.(*openresponses.Message); ok && m.Role == openresponses.RoleUser && strings.Contains(messageText(m), text) {
			n++
		}
	}
	return n
}

// When no waiting call is a question any more there is no answer to wait
// for: resuming the session starts nothing, and the next prompt is taken
// in one run, the model reading what became of the calls first. A held
// call the rules allow does not run because of it. The record says the
// policy answered them, and each is reported once.
func TestAPromptAnswersCallsThatWaitOnNobody(t *testing.T) {
	const (
		refused = "The call waited for an answer and did not run. Denied by policy: "
		passed  = "The call was held and did not run, and the conversation went on. Call it again if it is still needed."
	)
	cases := []struct {
		name string
		deny string
		safe string
	}{
		{name: "all denied", deny: "danger safe", safe: refused},
		{name: "the asked call denied, the held one allowed", deny: "danger", safe: passed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store, first := waitingSession(t)
			var mu sync.Mutex
			reported := map[string]int{}
			w := process(t, "second", nil,
				agentkit.WithPolicy(denies(t, tc.deny), nil, agentpolicy.WithObserver(func(_ context.Context, v agentpolicy.Verdict) {
					mu.Lock()
					defer mu.Unlock()
					if v.Action != agentturn.Block {
						t.Errorf("%s reported as %v", v.CallID, v.Action)
					}
					reported[v.CallID]++
				})),
				agentkit.WithResumedSession(store, first.kit.SessionID()))
			if got := w.questions(); len(got) != 0 {
				t.Fatalf("questions = %q, want none", got)
			}
			if n := len(w.model.requests()); n != 0 {
				t.Fatalf("resuming the session called the model %d times", n)
			}
			end, err := w.ctl.Prompt(t.Context(), openresponses.UserText("and now?"))
			if err != nil || end.Reason != agentturn.ReasonDone {
				t.Fatalf("prompt: %v, %+v; want done", err, end)
			}
			if ran := w.ran.sorted(); len(ran) != 0 {
				t.Errorf("ran %v, want nothing", ran)
			}
			for _, want := range []string{"call-danger: " + refused, "call-safe: " + tc.safe} {
				if !strings.Contains(w.outputs(), want) {
					t.Errorf("the model read:\n%s\nwant %q", w.outputs(), want)
				}
			}
			sent := w.model.requests()
			if len(sent) != 1 {
				t.Fatalf("%d model calls, want one with the refusals and the prompt", len(sent))
			}
			if m, ok := sent[0].Input[len(sent[0].Input)-1].(*openresponses.Message); !ok || !strings.Contains(messageText(m), "and now?") {
				t.Errorf("the request ends with %#v, want the prompt", sent[0].Input[len(sent[0].Input)-1])
			}
			if n := len(w.kit.Engine().Runs()); n != 0 {
				t.Errorf("the engine still holds %d runs", n)
			}
			if !maps.Equal(reported, map[string]int{"call-danger": 1, "call-safe": 1}) {
				t.Errorf("reported %v, want each call once", reported)
			}
			by := map[string]string{}
			for _, e := range openSession(t, store, first.kit.SessionID()).Entries() {
				if d, ok := e.(*agentsession.DecisionEntry); ok && d.Verdict == "reject" {
					by[d.CallID] = d.By
				}
			}
			if !maps.Equal(by, map[string]string{"call-danger": agentpolicy.ByPolicy, "call-safe": agentpolicy.ByPolicy}) {
				t.Errorf("the record has the calls rejected by %v, want the policy for both", by)
			}
		})
	}
}

// The prompt reads the calls itself: with the rules changed and nobody
// saying so, it does not wait for an answer to a question they no longer ask.
func TestAPromptReadsTheRulesInForce(t *testing.T) {
	_, w := waitingSession(t)
	if err := w.kit.Engine().SetPolicy(t.Context(), denies(t, "danger"), "a mode change"); err != nil {
		t.Fatal(err)
	}
	if end, err := w.ctl.Prompt(t.Context(), openresponses.UserText("and now?")); err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("prompt: %v, %+v; want done", err, end)
	}
	if ran := w.ran.sorted(); len(ran) != 0 {
		t.Errorf("ran %v, want nothing", ran)
	}
}

// Calls answered while Reopen reads them are not remembered after.
func TestReopenForgetsCallsAnsweredMeanwhile(t *testing.T) {
	var w *waiting
	var done atomic.Bool
	eng, err := agentpolicy.Build(asksDanger(t), nil, agentpolicy.WithHooks(
		func(ctx context.Context, _ agentturn.ToolCallInfo) (*agentturn.ToolDecision, error) {
			if w != nil && done.CompareAndSwap(false, true) {
				no := agentturn.Output(openresponses.NewFunctionCallOutput("call-danger", "no")).WithBy(agentpolicy.ByHuman)
				if _, err := w.ctl.Resume(context.Background(), no); err != nil {
					t.Error(err)
				}
			}
			return nil, nil
		}))
	if err != nil {
		t.Fatal(err)
	}
	built := process(t, "first", []func(*openresponses.Emitter) error{twoCalls("danger", `{}`, "safe", `{}`)},
		agentkit.WithEngine(eng), agentkit.WithSession(agentsession.NewMemoryStore(), agentsession.Header{CWD: t.TempDir()}))
	if _, err := built.ctl.Prompt(t.Context(), openresponses.UserText("go")); err != nil {
		t.Fatal(err)
	}
	w = built
	w.setPolicy(t, asksDanger(t))
	if n := len(w.ctl.State().Pending); n != 0 {
		t.Fatalf("%d calls pending, want none", n)
	}
	if runs := eng.Runs(); len(runs) != 0 {
		t.Fatalf("the engine still holds runs %v", runs)
	}
}

// Of two prompts at once with nobody left to ask, each is read by the model
// or fails, not both, and the engine keeps nothing.
func TestConcurrentPromptsAreEachTakenOrRefused(t *testing.T) {
	for range 20 {
		store, first := waitingSession(t)
		w := process(t, "second", nil, agentkit.WithPolicy(denies(t, "danger"), nil), agentkit.WithResumedSession(store, first.kit.SessionID()))
		var wg sync.WaitGroup
		texts, errs := []string{"prompt-one", "prompt-two"}, make([]error, 2)
		for i := range texts {
			wg.Go(func() { _, errs[i] = w.ctl.Prompt(t.Context(), openresponses.UserText(texts[i])) })
		}
		wg.Wait()
		if dropped, err := w.ctl.DropQueued(t.Context()); err != nil || len(dropped) != 0 {
			t.Fatalf("%d items stay queued (%v)", len(dropped), err)
		}
		taken := 0
		for i, text := range texts {
			read := slices.ContainsFunc(w.model.requests(), func(r openresponses.Request) bool { return userTexts(r, text) > 0 })
			if read != (errs[i] == nil) {
				t.Fatalf("%s returned %v, and the model read it: %v", text, errs[i], read)
			}
			if read {
				taken++
			}
		}
		if taken == 0 || len(w.ran.sorted()) != 0 {
			t.Fatalf("%d prompts taken, ran %v", taken, w.ran.sorted())
		}
		if runs := w.kit.Engine().Runs(); len(runs) != 0 {
			t.Fatalf("the engine still holds runs %v", runs)
		}
	}
}

// A prompt under a context that ended does what one with nothing pending
// does: it is in the conversation once, in a run that says it was aborted,
// or it is not there and fails. Nothing of it is queued either way.
func TestAPromptUnderAnEndedContextIsTakenOnceOrNotAtAll(t *testing.T) {
	store, first := waitingSession(t)
	w := process(t, "second", nil, agentkit.WithPolicy(denies(t, "danger"), nil), agentkit.WithResumedSession(store, first.kit.SessionID()))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	end, err := w.ctl.Prompt(ctx, openresponses.UserText("and now?"))
	want := 0
	if err == nil {
		want = 1
		if end.Reason != agentturn.ReasonAborted {
			t.Errorf("the run ended %s, want aborted", end.Reason)
		}
	}
	if dropped, err := w.ctl.DropQueued(t.Context()); err != nil || len(dropped) != 0 {
		t.Errorf("%d items stay queued (%v)", len(dropped), err)
	}
	if _, err := w.ctl.Prompt(t.Context(), openresponses.UserText("again")); err != nil {
		t.Fatal(err)
	}
	last := w.model.requests()[len(w.model.requests())-1]
	if n := userTexts(last, "and now?"); n != want {
		t.Errorf("the model reads the first prompt %d times, want %d", n, want)
	}
	if n := userTexts(last, "again"); n != 1 {
		t.Errorf("the model reads the second prompt %d times", n)
	}
}

// What is delivered or steered while nobody is left to ask waits, and the
// next prompt's run takes it.
func TestADeliveryWaitsForThePromptThatAnswers(t *testing.T) {
	store, first := waitingSession(t)
	w := process(t, "second", nil, agentkit.WithPolicy(denies(t, "danger"), nil), agentkit.WithResumedSession(store, first.kit.SessionID()))
	if started, _, err := w.ctl.Deliver(t.Context(), openresponses.UserText("delivered")); started || !errors.Is(err, agentturn.ErrInputRequired) {
		t.Fatalf("deliver: started %v, %v; want ErrInputRequired", started, err)
	}
	if err := w.ctl.Queue(t.Context(), agentturn.QueueSteer, openresponses.UserText("steered")); err != nil {
		t.Fatal(err)
	}
	if _, err := w.ctl.Prompt(t.Context(), openresponses.UserText("and now?")); err != nil {
		t.Fatal(err)
	}
	last := w.model.requests()[len(w.model.requests())-1]
	for _, text := range []string{"delivered", "steered", "and now?"} {
		if n := userTexts(last, text); n != 1 {
			t.Errorf("the model reads %q %d times, want once", text, n)
		}
	}
}

// A prompt that answers a call that is not pending is refused, and the
// waiting calls stay known.
func TestAPromptWithAWrongOutputForgetsNothing(t *testing.T) {
	_, w := waitingSession(t)
	_, err := w.ctl.Prompt(t.Context(), openresponses.NewFunctionCallOutput("call-nothing", "x"), openresponses.UserText("and now?"))
	if !errors.Is(err, agentturn.ErrNotPending) {
		t.Fatalf("prompt: %v, want ErrNotPending", err)
	}
	if _, ok := w.kit.Engine().Deferred(w.ctl.State().RunID, "call-danger"); !ok {
		t.Fatal("the engine forgot the call that waits")
	}
}

// A prompt that answers held calls itself is taken as it is, with no output
// of the kit's beside them.
func TestAPromptMayAnswerHeldCallsItself(t *testing.T) {
	store, first := waitingSession(t)
	w := process(t, "second", nil, agentkit.WithPolicy(denies(t, "danger"), nil), agentkit.WithResumedSession(store, first.kit.SessionID()))
	if _, err := w.ctl.Prompt(t.Context(), openresponses.NewFunctionCallOutput("call-danger", "not now"),
		openresponses.NewFunctionCallOutput("call-safe", "nor this"), openresponses.UserText("and now?")); err != nil {
		t.Fatal(err)
	}
	if got := w.outputs(); got != "call-danger: not now\ncall-safe: nor this" {
		t.Errorf("the model read:\n%s", got)
	}
}

// Permissions calls no hook, so a view may poll it, also from a hook and
// while one is slow; Reopen calls them, once for each change of the rules.
func TestPermissionsCallsNoHook(t *testing.T) {
	var hooks atomic.Int64
	var fail atomic.Bool
	var w *waiting
	eng, err := agentpolicy.Build(asksDanger(t), nil, agentpolicy.WithHooks(
		func(context.Context, agentturn.ToolCallInfo) (*agentturn.ToolDecision, error) {
			hooks.Add(1)
			if w != nil {
				w.questions() // a front that refreshes its view
			}
			if fail.Load() {
				return nil, errors.New("the hook is away")
			}
			return nil, nil
		}))
	if err != nil {
		t.Fatal(err)
	}
	built := process(t, "first", []func(*openresponses.Emitter) error{twoCalls("danger", `{}`, "safe", `{}`)},
		agentkit.WithEngine(eng), agentkit.WithSession(agentsession.NewMemoryStore(), agentsession.Header{CWD: t.TempDir()}))
	if _, err := built.ctl.Prompt(t.Context(), openresponses.UserText("go")); err != nil {
		t.Fatal(err)
	}
	w = built
	for _, failing := range []bool{false, true} {
		fail.Store(failing)
		if err := eng.SetPolicy(t.Context(), asksDanger(t), "again"); err != nil {
			t.Fatal(err)
		}
		hooks.Store(0)
		for range 10 {
			if got := w.questions(); len(got) != 1 {
				t.Fatalf("questions = %q, want danger", got)
			}
		}
		if n := hooks.Load(); n != 0 {
			t.Errorf("hook failing %v: 10 polls called it %d times", failing, n)
		}
		if err := w.ctl.Reopen(t.Context()); err != nil {
			t.Fatal(err)
		}
		if n := hooks.Load(); n != 2 {
			t.Errorf("hook failing %v: Reopen called it %d times, want once for each call", failing, n)
		}
	}
}

// Safety does not depend on Reopen: with the rules changed and nobody
// saying so, an approval of a call now denied does not run it.
func TestADeniedCallIsRefusedWithoutReopen(t *testing.T) {
	_, w := waitingSession(t)
	if err := w.kit.Engine().SetPolicy(t.Context(), denies(t, "danger"), "a mode change"); err != nil {
		t.Fatal(err)
	}
	if got := w.questions(); len(got) != 1 {
		t.Fatalf("questions = %q, want the old one", got)
	}
	if _, err := w.ctl.Resume(t.Context(), approveDanger()); err != nil {
		t.Fatal(err)
	}
	if ran := w.ran.sorted(); !slices.Equal(ran, []string{"safe"}) || !strings.Contains(w.outputs(), "call-danger: The call waited for an answer and did not run. Denied by policy: ") {
		t.Fatalf("ran %v; the model read:\n%s", ran, w.outputs())
	}
}

// An agent the product seeded over its own recorder shows the record's
// question until it calls Reopen, which gives the calls their question and
// their arguments of now, the ones an approval runs.
func TestReopenReadsAnAgentTheProductSeeded(t *testing.T) {
	seeded := func(t *testing.T, p agentpolicy.Policy) *waiting {
		store, first := waitingSession(t)
		return overRecorder(t, store, first.kit.SessionID(), p)
	}
	t.Run("denied", func(t *testing.T) {
		w := seeded(t, denies(t, "danger"))
		if err := w.ctl.Reopen(t.Context()); err != nil {
			t.Fatal(err)
		}
		if got := w.questions(); len(got) != 0 {
			t.Fatalf("questions = %q, want none", got)
		}
	})
	t.Run("approved", func(t *testing.T) {
		w := seeded(t, asksDanger(t))
		if err := w.ctl.Reopen(t.Context()); err != nil {
			t.Fatal(err)
		}
		for _, p := range w.ctl.State().Pending {
			if !strings.Contains(string(p.Args), "second") {
				t.Errorf("%s waits with %s, want this process's stamp", p.Call.Name, p.Args)
			}
		}
		if _, err := w.ctl.Resume(t.Context(), approveDanger()); err != nil {
			t.Fatal(err)
		}
		if ran := w.ran.sorted(); !slices.Equal(ran, []string{"danger", "safe"}) {
			t.Fatalf("ran %v, want both; the model read:\n%s", ran, w.outputs())
		}
	})
}

// Reopen under a context that ended returns its error and changes nothing.
func TestReopenUnderAnEndedContext(t *testing.T) {
	_, w := waitingSession(t)
	asked := w.questions()
	if err := w.kit.Engine().SetPolicy(t.Context(), denies(t, "danger"), "a mode change"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := w.ctl.Reopen(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Reopen: %v, want the context's error", err)
	}
	if got := w.questions(); !slices.Equal(got, asked) {
		t.Fatalf("questions = %q, want them as they were, %q", got, asked)
	}
	if _, err := w.ctl.Prompt(ctx, openresponses.UserText("and now?")); !errors.Is(err, context.Canceled) {
		t.Fatalf("a prompt that cannot read the calls: %v, want the context's error", err)
	}
}

// Views that poll and a host that reads the calls again, while the rules
// change and the calls are answered.
func TestPermissionsWhileTheRulesChange(t *testing.T) {
	_, w := waitingSession(t)
	var polls, reads sync.WaitGroup
	stop, settled := make(chan struct{}), make(chan struct{})
	reads.Go(func() {
		for {
			select {
			case <-settled:
				return
			default:
				_ = w.ctl.Reopen(context.Background())
			}
		}
	})
	for range 4 {
		polls.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
					w.questions()
				}
			}
		})
	}
	for i := range 50 {
		p := asksDanger(t)
		if i%2 == 1 {
			p.Ask = policyRules(t, "danger safe")
		}
		_ = w.kit.Engine().SetPolicy(t.Context(), p, "a mode change")
	}
	close(settled)
	reads.Wait() // one reading at a time, and the next is the last
	w.setPolicy(t, asksDanger(t))
	var answers []agentturn.Answer
	for _, q := range w.questions() {
		name, _, _ := strings.Cut(q, ": ")
		answers = append(answers, agentturn.Approve("call-"+name).WithBy(agentpolicy.ByHuman))
	}
	end, err := w.ctl.Resume(t.Context(), answers...)
	close(stop)
	polls.Wait()
	if err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("resume: %v, %+v; want done", err, end)
	}
	if ran := w.ran.sorted(); !slices.Equal(ran, []string{"danger", "safe"}) {
		t.Errorf("ran %v, want both; the model read:\n%s", ran, w.outputs())
	}
}

// firstMessage is the entry of the session's first user message.
func firstMessage(t *testing.T, s *agentsession.Session) string {
	t.Helper()
	for _, e := range s.Entries() {
		if it, ok := e.(*agentsession.ItemEntry); ok {
			if m, ok := it.Item.(*openresponses.Message); ok && m.Role == openresponses.RoleUser {
				return e.Base().ID
			}
		}
	}
	t.Fatal("no user message")
	return ""
}

// A head move that leaves the calls a session was resumed with has the
// engine forget them, and one that fails puts them back as they were read.
func TestContinueFromALeafWithWaitingCalls(t *testing.T) {
	t.Run("moved", func(t *testing.T) {
		store, first := waitingSession(t)
		w := process(t, "second", nil, agentkit.WithPolicy(asksDanger(t), nil), agentkit.WithResumedSession(store, first.kit.SessionID()))
		if n := len(w.kit.Engine().Runs()); n != 1 {
			t.Fatalf("the engine holds %d runs, want the waiting one", n)
		}
		if err := w.ctl.ContinueFrom(t.Context(), firstMessage(t, w.kit.Session())); err != nil {
			t.Fatal(err)
		}
		if len(w.questions()) != 0 || len(w.ctl.State().Pending) != 0 {
			t.Errorf("questions %q, %d calls pending after the move", w.questions(), len(w.ctl.State().Pending))
		}
		if runs := w.kit.Engine().Runs(); len(runs) != 0 {
			t.Errorf("the engine still holds runs %v", runs)
		}
	})
	t.Run("undone", func(t *testing.T) {
		store := newReopenStore(func(agentsession.Entry) bool { return false })
		w := process(t, "first", []func(*openresponses.Emitter) error{twoCalls("danger", `{}`, "safe", `{}`)},
			agentkit.WithPolicy(asksDanger(t), nil), agentkit.WithSession(store, agentsession.Header{CWD: t.TempDir()}))
		if _, err := w.ctl.Prompt(t.Context(), openresponses.UserText("go")); err != nil {
			t.Fatal(err)
		}
		w.setPolicy(t, denies(t, "danger"))
		failed := false
		store.fail = func(e agentsession.Entry) error {
			if l, ok := e.(*agentsession.LabelEntry); ok && l.Label != nil && *l.Label == agentsession.LeafLabel && !failed {
				failed = true
				return errors.New("store away")
			}
			return nil
		}
		if err := w.ctl.ContinueFrom(t.Context(), firstMessage(t, w.kit.Session())); err == nil {
			t.Fatal("the move succeeded past a refused mark")
		}
		if got := w.questions(); len(got) != 0 || len(w.ctl.State().Pending) != 2 {
			t.Fatalf("after the undo questions = %q, %d calls pending; want none asked, both waiting", got, len(w.ctl.State().Pending))
		}
	})
}

// While a call is a question, a prompt without its answer is refused, as
// it was, and nothing is queued on its account.
func TestAPromptDoesNotPassAQuestion(t *testing.T) {
	_, w := waitingSession(t)
	if _, err := w.ctl.Prompt(t.Context(), openresponses.UserText("and now?")); !errors.Is(err, agentturn.ErrInputRequired) {
		t.Fatalf("prompt past the question: %v, want ErrInputRequired", err)
	}
	if dropped, err := w.ctl.DropQueued(t.Context()); err != nil || len(dropped) != 0 {
		t.Fatalf("the refused prompt left %d items queued (%v)", len(dropped), err)
	}
}

// A waiting call whose tool is not there when the session is resumed, one
// of an MCP server not connected yet, keeps the question the record has,
// and is read when it is released.
func TestAWaitingCallOfAToolThatComesLater(t *testing.T) {
	for _, tc := range []struct {
		name string
		deny bool
		ran  []string
	}{{name: "allowed", ran: []string{"danger", "safe"}}, {name: "denied", deny: true, ran: []string{"safe"}}} {
		t.Run(tc.name, func(t *testing.T) {
			store, first := waitingSession(t)
			asked := first.questions()
			w := &waiting{model: &scriptModel{}}
			danger, safe := stamped("danger", "second", &w.ran), stamped("safe", "second", &w.ran)
			offered := []agenttool.Tool{safe}
			policy := asksDanger(t)
			if tc.deny {
				policy.Deny = policyRules(t, "danger")
			}
			var err error
			w.kit, err = agentkit.New(t.Context(),
				agentkit.WithModel(w.model, "test-model"),
				agentkit.WithToolProvider(func(context.Context) []agenttool.Tool { return offered }),
				agentkit.WithPolicy(policy, nil),
				agentkit.WithResumedSession(store, first.kit.SessionID()))
			if err != nil {
				t.Fatal(err)
			}
			defer w.kit.Close()
			w.attach(t, w.kit.AgentOptions())
			if !tc.deny {
				// A rule that names the tool needs no reading of the call.
				if got := w.questions(); !slices.Equal(got, asked) {
					t.Fatalf("questions = %q, want the record's %q", got, asked)
				}
			}
			offered = []agenttool.Tool{danger, safe}
			w.kit.Config().ResolveTools(t.Context()) // the next listing, as AddMCP's
			var answers []agentturn.Answer
			if len(w.questions()) > 0 {
				answers = append(answers, approveDanger())
			}
			if end, err := w.ctl.Resume(t.Context(), answers...); err != nil || end.Reason != agentturn.ReasonDone {
				t.Fatalf("resume: %v, %+v; want done", err, end)
			}
			if ran := w.ran.sorted(); !slices.Equal(ran, tc.ran) {
				t.Fatalf("ran %v, want %v; the model read:\n%s", ran, tc.ran, w.outputs())
			}
		})
	}
}

// A deny under the conversation's grant scope counts for a call released
// after a restart, and one under another conversation's does not: for an
// agent the kit seeded, whose calls the engine has read, and for one a
// product seeded over its own recorder, whose calls it has not.
func TestAReleaseReadsTheConversationsScope(t *testing.T) {
	seeds := []struct {
		name string
		kit  func(*testing.T, agentsession.Store, string) *waiting
	}{
		{"seeded by the kit", func(t *testing.T, store agentsession.Store, id string) *waiting {
			return process(t, "second", nil, agentkit.WithPolicy(asksDanger(t), nil), agentkit.WithResumedSession(store, id))
		}},
		{"seeded by the product", func(t *testing.T, store agentsession.Store, id string) *waiting {
			return overRecorder(t, store, id, asksDanger(t))
		}},
	}
	for _, seed := range seeds {
		for _, tc := range []struct {
			name string
			own  bool
			ran  []string
		}{{name: "its own", own: true, ran: []string{"danger"}}, {name: "another's", ran: []string{"danger", "safe"}}} {
			t.Run(seed.name+"/"+tc.name, func(t *testing.T) {
				store, first := waitingSession(t)
				id := first.kit.SessionID()
				w := seed.kit(t, store, id)
				scope := "elsewhere"
				if tc.own {
					scope = id
				}
				w.kit.Engine().GrantSet(agentpolicy.ContextWithGrantScope(t.Context(), scope), agentpolicy.RuleSet{
					Source: agentpolicy.Source{Name: "today", Trusted: true}, Deny: policyRules(t, "safe")})
				if _, err := w.ctl.Resume(t.Context(), approveDanger()); err != nil {
					t.Fatal(err)
				}
				if ran := w.ran.sorted(); !slices.Equal(ran, tc.ran) {
					t.Fatalf("ran %v, want %v; the model read:\n%s", ran, tc.ran, w.outputs())
				}
				// A denied tool is not offered either, so a call released past
				// the deny would fail too, as one of an unknown tool.
				if got := strings.Contains(w.outputs(), "call-safe: The call waited for an answer and did not run. Denied by policy: "); got != tc.own {
					t.Errorf("safe refused by the policy: %v, want %v; the model read:\n%s", got, tc.own, w.outputs())
				}
			})
		}
	}
}

// After a restart the engine knows the waiting call under the run the
// Control names, so a front can offer a grant with the question: a call
// asked about by default, for want of a rule, names none.
func TestAGrantCanBeOfferedAfterARestart(t *testing.T) {
	policy := agentpolicy.Policy{Allow: policyRules(t, "safe"), Default: agentpolicy.Ask()}
	sessions := agentsession.NewMemoryStore()
	first := process(t, "first", []func(*openresponses.Emitter) error{twoCalls("danger", `{}`, "safe", `{}`)},
		agentkit.WithPolicy(policy, nil), agentkit.WithSession(sessions, agentsession.Header{CWD: t.TempDir()}))
	if _, err := first.ctl.Prompt(t.Context(), openresponses.UserText("go")); err != nil {
		t.Fatal(err)
	}
	w := process(t, "second", []func(*openresponses.Emitter) error{callTurn("danger", `{}`)},
		agentkit.WithPolicy(policy, nil), agentkit.WithResumedSession(sessions, first.kit.SessionID()))
	run := w.ctl.State().RunID
	if want := first.ctl.State().RunID; run != want {
		t.Fatalf("the resumed control names run %q, want %q, which left the calls", run, want)
	}
	v, ok := w.kit.Engine().Deferred(run, "call-danger")
	if !ok || v.Action != agentturn.Defer || v.Held || v.Rule != nil || v.Hooked {
		t.Fatalf("the engine's verdict = %+v, %v; want danger asked about for want of a rule", v, ok)
	}
	// "Always": the grant, then the answer. The next call is not asked.
	ctx := agentpolicy.ContextWithGrantScope(t.Context(), w.kit.GrantScope(w.ctl.RunContext(t.Context())))
	w.kit.Engine().GrantSet(ctx, agentpolicy.RuleSet{Source: agentpolicy.Source{Name: "always", Trusted: true}, Allow: policyRules(t, "danger")})
	if end, err := w.ctl.Resume(t.Context(), approveDanger()); err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("resume: %v, %+v; want done with danger granted", err, end)
	}
	if ran := w.ran.sorted(); !slices.Equal(ran, []string{"danger", "danger", "safe"}) {
		t.Fatalf("ran %v, want danger twice and safe", ran)
	}
}

// manualPending is the calls pending at the session's leaf and the run that
// left them, its last run end's, read with exported calls alone.
func manualPending(t *testing.T, store agentsession.Store, id string) (pending []agentturn.PendingCall, run string) {
	t.Helper()
	sess := openSession(t, store, id)
	pending, err := session.Pending(sess)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range sess.Path(sess.Leaf()) {
		if r, ok := e.(*agentsession.RunEntry); ok && r.IsEnd() {
			run = r.RunID
		}
	}
	return pending, run
}

// The manual path of docs/manual.md: a product that seeds its agent itself
// has the engine read the waiting calls with the calls the kit makes, and
// gets the calls the kit's seed holds.
func TestTheManualPathReadsTheWaitingCalls(t *testing.T) {
	policy := agentpolicy.Policy{Deny: policyRules(t, "danger"), Default: agentpolicy.Allow()}
	store, first := waitingSession(t)
	w := process(t, "second", nil, agentkit.WithPolicy(policy, nil), agentkit.WithResumedSession(store, first.kit.SessionID()))
	want := w.ctl.State().Pending

	pending, run := manualPending(t, store, first.kit.SessionID())
	eng, err := agentpolicy.Build(policy, nil, agentpolicy.WithTools(w.kit.LookupTool))
	if err != nil {
		t.Fatal(err)
	}
	ctx := agentpolicy.ContextWithGrantScope(t.Context(), first.kit.SessionID())
	got, err := eng.Reopen(ctx, &agentturn.RunEnd{RunID: run, Reason: agentturn.ReasonInputRequired, Pending: pending})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(want) || len(got) != 2 {
		t.Fatalf("%d calls by hand, %d by the kit, want both", len(got), len(want))
	}
	for i := range got {
		g, k := got[i], want[i]
		if g.Call.CallID != k.Call.CallID || string(g.Args) != string(k.Args) || g.Decision.Reason != k.Decision.Reason || g.Decision.Held != k.Decision.Held {
			t.Errorf("by hand %s waits with %+v, %s; by the kit %+v, %s", g.Call.Name, g.Decision, g.Args, k.Decision, k.Args)
		}
	}
}

// cuttable is a process whose tools can block until their run is aborted,
// with a hook a test sets, and danger asked about, safe held beside it.
type cuttable struct {
	*waiting
	hook  atomic.Pointer[func(context.Context)]
	block atomic.Pointer[[]string]
	// reached is each tool that blocks and each call that ended.
	reached chan string
}

func newCuttable(t *testing.T) *cuttable {
	t.Helper()
	c := &cuttable{waiting: &waiting{model: &scriptModel{turns: []func(*openresponses.Emitter) error{twoCalls("danger", `{}`, "safe", `{}`)}}}, reached: make(chan string, 8)}
	c.block.Store(&[]string{})
	tool := func(name string) agenttool.Tool {
		return agenttool.New(name, "does "+name, func(ctx context.Context, _ struct{}) (string, error) {
			c.ran.add(name)
			if slices.Contains(*c.block.Load(), name) {
				c.reached <- name
				<-ctx.Done()
				return "", ctx.Err()
			}
			return name + " done", nil
		})
	}
	eng, err := agentpolicy.Build(asksDanger(t), nil, agentpolicy.WithHooks(
		func(ctx context.Context, _ agentturn.ToolCallInfo) (*agentturn.ToolDecision, error) {
			if hook := c.hook.Load(); hook != nil {
				(*hook)(ctx)
			}
			return nil, nil
		}))
	if err != nil {
		t.Fatal(err)
	}
	c.kit, err = agentkit.New(t.Context(), agentkit.WithModel(c.model, "test-model"), agentkit.WithTools(tool("danger"), tool("safe")),
		agentkit.WithEngine(eng), agentkit.WithSession(agentsession.NewMemoryStore(), agentsession.Header{CWD: t.TempDir()}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.kit.Close() })
	c.attach(t, c.kit.AgentOptions())
	if end, err := c.ctl.Prompt(t.Context(), openresponses.UserText("go")); err != nil || end.Reason != agentturn.ReasonInputRequired {
		t.Fatalf("prompt: %v, %+v; want input_required", err, end)
	}
	return c
}

// cutOff approves danger and aborts the run once each tool named blocks and
// each other call has ended.
func (c *cuttable) cutOff(t *testing.T, blocks ...string) {
	t.Helper()
	c.block.Store(&blocks)
	defer c.block.Store(&[]string{})
	defer c.ctl.Subscribe(func(_ context.Context, ev agentturn.Event) error {
		if end, ok := ev.(*agentturn.ToolEnd); ok {
			select {
			case c.reached <- end.CallID:
			default:
			}
		}
		return nil
	})()
	done := make(chan error, 1)
	go func() {
		end, err := c.ctl.Resume(t.Context(), approveDanger())
		if err == nil && end.Reason != agentturn.ReasonAborted {
			err = fmt.Errorf("the run ended %s, want aborted", end.Reason)
		}
		done <- err
	}()
	for range 2 {
		<-c.reached
	}
	c.ctl.Abort()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// A call cut off after it was handed to its tool may have run, and does not
// run again on an approval or a prompt, when the rules are read again after
// it was cut off and when a reading that began before lands after.
func TestACallCutOffDoesNotRunAgainAfterAReopen(t *testing.T) {
	for _, during := range []bool{false, true} {
		for _, next := range []string{"resume", "prompt"} {
			t.Run(fmt.Sprintf("reading meanwhile %v/%s", during, next), func(t *testing.T) {
				c := newCuttable(t)
				if err := c.kit.Engine().SetPolicy(t.Context(), asksDanger(t), "again"); err != nil {
					t.Fatal(err)
				}
				if during {
					var once atomic.Bool
					entered, gate, landed := make(chan struct{}), make(chan struct{}), make(chan error, 1)
					hook := func(context.Context) {
						if once.CompareAndSwap(false, true) {
							close(entered)
							<-gate
						}
					}
					c.hook.Store(&hook)
					go func() { landed <- c.ctl.Reopen(t.Context()) }()
					<-entered
					c.cutOff(t, "danger", "safe")
					close(gate)
					if err := <-landed; err != nil {
						t.Fatal(err)
					}
				} else {
					c.cutOff(t, "danger", "safe")
					if err := c.ctl.Reopen(t.Context()); err != nil {
						t.Fatal(err)
					}
				}
				st := c.ctl.State()
				for _, p := range st.Pending {
					if !p.MayHaveRun() {
						t.Errorf("%s was handed to its tool and waits as one that never ran", p.Call.Name)
					}
				}
				if runs := c.kit.Engine().Runs(); slices.ContainsFunc(runs, func(run string) bool { return run != st.RunID }) {
					t.Errorf("the engine holds runs %v, want %s alone", runs, st.RunID)
				}
				// Either is refused: a person says what became of the calls.
				var err error
				if next == "resume" {
					_, err = c.ctl.Resume(t.Context(), approveDanger())
				} else {
					_, err = c.ctl.Prompt(t.Context(), openresponses.UserText("and now?"))
				}
				if err == nil {
					t.Errorf("the %s was taken", next)
				}
				if ran := c.ran.sorted(); !slices.Equal(ran, []string{"danger", "safe"}) {
					t.Errorf("ran %v, want each once", ran)
				}
			})
		}
	}
}

// A prompt past a held call that was cut off after its release does not run
// it again, and the model reads that it may have run.
func TestAPromptPastAHeldCallThatWasCutOff(t *testing.T) {
	c := newCuttable(t)
	c.cutOff(t, "safe")
	if got := c.questions(); len(got) != 0 {
		t.Fatalf("questions = %q, want none", got)
	}
	n := len(c.kit.Session().Entries())
	if _, err := c.ctl.Prompt(t.Context(), openresponses.UserText("and now?")); err != nil {
		t.Fatal(err)
	}
	const want = "call-danger: danger done\n" +
		"call-safe: The call was cut off before it finished and may have run; it was not run again, and the conversation went on."
	if got := c.outputs(); got != want {
		t.Errorf("the model read:\n%s\nwant:\n%s", got, want)
	}
	var decided []string
	for _, e := range c.kit.Session().Entries()[n:] {
		if d, ok := e.(*agentsession.DecisionEntry); ok {
			decided = append(decided, d.CallID+" "+d.Verdict+" by "+d.By+": "+d.Reason)
		}
	}
	if !slices.Equal(decided, []string{"call-safe answer by policy: not released: the conversation went on"}) {
		t.Errorf("the record has %q", decided)
	}
	if ran := c.ran.sorted(); !slices.Equal(ran, []string{"danger", "safe"}) {
		t.Errorf("ran %v, want each once", ran)
	}
	if runs := c.kit.Engine().Runs(); len(runs) != 0 {
		t.Errorf("the engine still holds runs %v", runs)
	}
}

// While one Reopen reads, another returns at once and calls no hook, a
// hook's own too, and a prompt is refused as past an open question. After
// it, the prompt is taken.
func TestOneReopenReadsAtATime(t *testing.T) {
	c := newCuttable(t)
	// Nobody is left to ask, so only the reading stands in a prompt's way.
	c.setPolicy(t, denies(t, "danger"))
	if err := c.kit.Engine().SetPolicy(t.Context(), denies(t, "danger"), "again"); err != nil {
		t.Fatal(err)
	}
	var calls, depth atomic.Int64
	entered, gate := make(chan struct{}), make(chan struct{})
	hook := func(ctx context.Context) {
		if depth.Add(1) > 1 && depth.Load() < 10 {
			t.Error("a hook runs inside another")
		}
		defer depth.Add(-1)
		if depth.Load() < 10 {
			if err := c.ctl.Reopen(ctx); err != nil {
				t.Error(err)
			}
			if _, err := c.ctl.Prompt(ctx, openresponses.UserText("from the hook")); !errors.Is(err, agentturn.ErrInputRequired) {
				t.Errorf("a prompt from the hook: %v, want ErrInputRequired", err)
			}
		}
		if calls.Add(1) == 1 {
			close(entered)
			<-gate
		}
	}
	c.hook.Store(&hook)
	done := make(chan error, 1)
	go func() { done <- c.ctl.Reopen(t.Context()) }()
	<-entered
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if err := c.ctl.Reopen(t.Context()); err != nil {
				t.Error(err)
			}
			if _, err := c.ctl.Prompt(t.Context(), openresponses.UserText("meanwhile")); !errors.Is(err, agentturn.ErrInputRequired) {
				t.Errorf("a prompt meanwhile: %v, want ErrInputRequired", err)
			}
		})
	}
	wg.Wait() // none waits for the slow hook
	close(gate)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if n := calls.Load(); n != 1 {
		t.Errorf("the hook was called %d times, want once, for the call not denied yet", n)
	}
	c.hook.Store(nil)
	if _, err := c.ctl.Prompt(t.Context(), openresponses.UserText("and now?")); err != nil {
		t.Fatal(err)
	}
	last := c.model.requests()[len(c.model.requests())-1]
	if n := userTexts(last, "from the hook") + userTexts(last, "meanwhile"); n != 0 || userTexts(last, "and now?") != 1 {
		t.Errorf("the model reads %d refused prompts, and the last %d times", n, userTexts(last, "and now?"))
	}
}

// The block of docs/manual.md that reads the waiting calls again and
// releases them, written out as it stands there, so that it compiles.
func TestTheManualsReleaseByHand(t *testing.T) {
	_, w := waitingSession(t)
	kit, agent, ctx, run := w.kit, w.ctl.Agent(), t.Context(), w.ctl.RunContext
	answers := []agentturn.Answer{approveDanger()}
	if err := kit.Engine().SetPolicy(ctx, agentpolicy.Policy{Deny: policyRules(t, "safe"), Ask: policyRules(t, "danger"), Default: agentpolicy.Allow()}, "a rule change"); err != nil {
		t.Fatal(err)
	}
	var end *agentturn.RunEnd

	// The manual's block:
	st := agent.State()
	end = &agentturn.RunEnd{RunID: st.RunID, Reason: agentturn.ReasonInputRequired, Pending: st.Pending}
	scoped := agentpolicy.ContextWithGrantScope(run(ctx), kit.GrantScope(run(ctx)))
	scoped = agentturn.ContextWithRunID(scoped, st.RunID)
	now, _ := kit.Engine().Reopen(scoped, end) // after the rules changed
	_ = agent.WhileIdle(func() error {
		// Every run has an ID of its own, so with no head move or SetPending
		// of the host's meanwhile it says enough; the kit compares each call.
		if agent.State().RunID != st.RunID { // a run took the calls: read what it left
			kit.Engine().Forget(end.RunID)
			return nil
		}
		end.Pending = now
		return agent.SetPending(now) // what to ask the person now
	})
	_, _ = agent.Resume(run(ctx), answers...) // BeforeRelease releases and settles
	// The block's end.

	if ran := w.ran.sorted(); !slices.Equal(ran, []string{"danger"}) || !strings.Contains(w.outputs(), "call-safe: The call waited for an answer and did not run. Denied by policy: ") {
		t.Errorf("ran %v, want danger alone; the model read:\n%s", ran, w.outputs())
	}
	if runs := kit.Engine().Runs(); len(runs) != 0 {
		t.Errorf("the engine still holds runs %v", runs)
	}

	flat := func(s string) string { return strings.Join(strings.Fields(s), " ") }
	_, block, _ := strings.Cut(readDoc(t, "underrules_test.go"), "// The manual's block:\n")
	block, _, ok := strings.Cut(block, "// The block's end.\n")
	if !ok || !strings.Contains(flat(readDoc(t, "docs/manual.md")), flat(block)) {
		t.Error("docs/manual.md does not hold the block as it is here")
	}
}

// A nested call the person accepts is held to the rules in force when they
// answer: one now denied does not run, and the tool that made it reads why.
func TestANestedCallIsHeldToTheRulesOfNow(t *testing.T) {
	for _, tc := range []struct {
		name string
		now  func(*testing.T) agentpolicy.Policy
		ran  []string
	}{
		{"unchanged", nil, []string{"danger"}},
		{"still asked about", func(t *testing.T) agentpolicy.Policy {
			return agentpolicy.Policy{Ask: policyRules(t, "danger"), Deny: policyRules(t, "safe"), Default: agentpolicy.Allow()}
		}, []string{"danger"}},
		{"denied", func(t *testing.T) agentpolicy.Policy { return denies(t, "danger") }, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var w *waiting
			asked := 0
			var nested agenttool.Result
			var nestedErr error
			script := agenttool.New("script", "calls danger", func(ctx context.Context, _ struct{}) (string, error) {
				nested, nestedErr = agentturn.Invoke(ctx, "danger", json.RawMessage(`{}`))
				return "ran", nil
			})
			w = process(t, "k", []func(*openresponses.Emitter) error{callTurn("script", `{}`)},
				agentkit.WithPolicy(asksDanger(t), nil), agentkit.WithTools(script),
				agentkit.WithToolElicitor(agentpolicy.ByHuman, func(context.Context, agenttool.Elicitation) (agenttool.Answer, error) {
					asked++
					if tc.now != nil {
						if err := w.kit.Engine().SetPolicy(t.Context(), tc.now(t), "a mode change"); err != nil {
							t.Error(err)
						}
					}
					return agenttool.Answer{Action: agenttool.ActionAccept, By: agentpolicy.ByHuman}, nil
				}))
			if end, err := w.ctl.Prompt(t.Context(), openresponses.UserText("go")); err != nil || end.Reason != agentturn.ReasonDone {
				t.Fatalf("prompt: %v, %+v", err, end)
			}
			if got := w.ran.sorted(); asked != 1 || !slices.Equal(got, tc.ran) {
				t.Errorf("asked %d times, ran %q, want %q (%+v, %v)", asked, got, tc.ran, nested, nestedErr)
			}
		})
	}
}
