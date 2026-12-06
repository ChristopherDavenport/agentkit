package agentkit_test

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agentmemory"
	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agentskill"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/agentturn/session"
	"github.com/ChristopherDavenport/openresponses"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

type noArgs struct{}

func policyRules(t *testing.T, s string) []agentpolicy.Rule {
	t.Helper()
	r, err := agentpolicy.ParseRules(s)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// controlled builds a kit that records into a memory store, the agent
// over it attached, and its Control.
func controlled(t *testing.T, opts ...agentkit.Option) (*agentkit.Kit, *agentkit.Control, agentsession.Store) {
	t.Helper()
	store := agentsession.NewMemoryStore()
	opts = append(opts, agentkit.WithSession(store, agentsession.Header{Records: agentsession.AllRecords}))
	kit, err := agentkit.New(t.Context(), opts...)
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
	return kit, ctl, store
}

// counting is a tool that counts its runs.
func counting(name string, ran *atomic.Int32) agenttool.Tool {
	return agenttool.New(name, "does "+name, func(context.Context, noArgs) (string, error) {
		ran.Add(1)
		return name + " done", nil
	})
}

// Of two calls in a batch the policy asks about one; the engine holds
// the other. Permissions lists the asked one alone, with the policy's
// question, and one Resume answering it releases both.
func TestControlReleasesTheCallTheEngineHeld(t *testing.T) {
	var ranDanger, ranSafe atomic.Int32
	model := &scriptModel{turns: []func(*openresponses.Emitter) error{twoCalls("danger", `{}`, "safe", `{}`)}}
	_, ctl, _ := controlled(t,
		agentkit.WithModel(model, "test-model"),
		agentkit.WithTools(counting("danger", &ranDanger), counting("safe", &ranSafe)),
		agentkit.WithPolicy(agentpolicy.Policy{Ask: policyRules(t, "danger"), Default: agentpolicy.Allow()}, nil),
	)
	end, err := ctl.Prompt(t.Context(), openresponses.UserText("go"))
	if err != nil {
		t.Fatal(err)
	}
	if end.Reason != agentturn.ReasonInputRequired || len(end.Pending) != 2 {
		t.Fatalf("end = %q with %d pending, want input_required with both held", end.Reason, len(end.Pending))
	}
	perms := ctl.Permissions(end)
	if len(perms) != 1 || perms[0].Call.Name != "danger" || perms[0].Reason == "" {
		t.Fatalf("permissions = %+v, want danger alone, with the policy's question", perms)
	}
	end, err = ctl.Resume(t.Context(), agentturn.Approve(perms[0].Call.CallID).WithBy(agentpolicy.ByHuman))
	if err != nil {
		t.Fatal(err)
	}
	if end.Reason != agentturn.ReasonDone || ranDanger.Load() != 1 || ranSafe.Load() != 1 {
		t.Fatalf("end = %q, danger ran %d, safe ran %d; want done with both run once", end.Reason, ranDanger.Load(), ranSafe.Load())
	}
}

// Permissions reads the question, its part and the held mark from the
// decision that deferred each call, so an end the engine never saw (one
// read back, or from a wire) lists the same calls as one it decided.
func TestPermissionsReadTheDeferringDecision(t *testing.T) {
	model := &scriptModel{}
	_, ctl, _ := controlled(t,
		agentkit.WithModel(model, "test-model"),
		agentkit.WithPolicy(agentpolicy.Policy{Default: agentpolicy.Allow()}, nil),
	)
	call := func(id string) *openresponses.FunctionCall {
		return &openresponses.FunctionCall{CallID: id, Name: "bash", Arguments: `{}`}
	}
	end := &agentturn.RunEnd{RunID: "run-elsewhere", Reason: agentturn.ReasonInputRequired, Pending: []agentturn.PendingCall{
		{Call: call("asked"), Reason: agentturn.PendingDeferred, Decision: &agentturn.ToolDecision{Action: agentturn.Defer, Reason: "approval required by bash(rm:*)", Subject: "rm -rf build"}},
		{Call: call("held"), Reason: agentturn.PendingDeferred, Decision: &agentturn.ToolDecision{Action: agentturn.Defer, Reason: "held beside another call", Held: true}},
	}}
	perms := ctl.Permissions(end)
	if len(perms) != 1 || perms[0].Call.CallID != "asked" || perms[0].Reason != "approval required by bash(rm:*)" || perms[0].Subject != "rm -rf build" {
		t.Fatalf("permissions = %+v, want the asked call alone, with its question and subject", perms)
	}
}

// A session resumed after a restart reads each pending call's hold back
// from the record: Permissions lists the asked call alone, and one
// Resume answering it releases the call the engine held beside it,
// though this process's engine never saw either (agentkit#91). A hold
// recorded before agentturn/session v0.0.23, without its held mark,
// reads it from the kit's verdict entry.
func TestControlReleasesAfterARestart(t *testing.T) {
	for _, tc := range []struct {
		name string
		old  bool
	}{{name: "recorded with the hold's members"}, {name: "recorded before them", old: true}} {
		t.Run(tc.name, func(t *testing.T) {
			sessions := agentsession.NewMemoryStore()
			var ranDanger, ranSafe atomic.Int32
			build := func(model agentturn.Model, sess agentkit.Option) (*agentkit.Kit, *agentkit.Control) {
				kit, err := agentkit.New(t.Context(),
					agentkit.WithModel(model, "test-model"),
					agentkit.WithTools(counting("danger", &ranDanger), counting("safe", &ranSafe)),
					agentkit.WithPolicy(agentpolicy.Policy{Ask: policyRules(t, "danger"), Default: agentpolicy.Allow()}, nil),
					sess,
				)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = kit.Close() })
				agent := agentturn.New(kit.Config(), kit.AgentOptions()...)
				t.Cleanup(kit.Attach(agent))
				ctl, err := kit.Control(agent)
				if err != nil {
					t.Fatal(err)
				}
				return kit, ctl
			}
			first, ctl := build(&scriptModel{turns: []func(*openresponses.Emitter) error{twoCalls("danger", `{}`, "safe", `{}`)}},
				agentkit.WithSession(sessions, agentsession.Header{CWD: t.TempDir()}))
			if end, err := ctl.Prompt(t.Context(), openresponses.UserText("go")); err != nil || end.Reason != agentturn.ReasonInputRequired {
				t.Fatalf("prompt: %v, %+v; want input_required", err, end)
			}
			if tc.old {
				// The memory store's Open is the live session: strip
				// the hold's members as an older recorder never wrote
				// them.
				live, err := sessions.Open(t.Context(), first.SessionID())
				if err != nil {
					t.Fatal(err)
				}
				stripped := 0
				for _, e := range live.Entries() {
					if d, ok := e.(*agentsession.DecisionEntry); ok {
						for _, m := range []string{session.HeldMember, session.SubjectMember} {
							if _, ok := d.Unknown[m]; ok {
								delete(d.Unknown, m)
								stripped++
							}
						}
					}
				}
				if stripped == 0 {
					t.Fatal("no hold member to strip")
				}
			}

			_, ctl = build(&scriptModel{}, agentkit.WithResumedSession(sessions, first.SessionID()))
			end := &agentturn.RunEnd{Reason: agentturn.ReasonInputRequired, Pending: ctl.State().Pending}
			perms := ctl.Permissions(end)
			if len(perms) != 1 || perms[0].Call.Name != "danger" || perms[0].Reason == "" {
				t.Fatalf("permissions after the restart = %+v, want danger alone, with the policy's question", perms)
			}
			if end, err := ctl.Resume(t.Context(), agentturn.Approve(perms[0].Call.CallID).WithBy(agentpolicy.ByHuman)); err != nil || end.Reason != agentturn.ReasonDone {
				t.Fatalf("resume after the restart: %v, %+v; want done", err, end)
			}
			if ranDanger.Load() != 1 || ranSafe.Load() != 1 {
				t.Fatalf("danger ran %d, safe ran %d; want both once", ranDanger.Load(), ranSafe.Load())
			}
		})
	}
}

// An agent seeded with a session's pending calls reports no run until
// its first, so the kit names the run that left them pending from the
// session's run end: an engine shared with the kit that deferred them
// releases and forgets them under that run, and keeps nothing.
func TestControlSettlesASeededAgentsCallsUnderTheirRun(t *testing.T) {
	sessions := agentsession.NewMemoryStore()
	eng, err := agentpolicy.Build(agentpolicy.Policy{Ask: policyRules(t, "danger"), Default: agentpolicy.Allow()}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var ranDanger, ranSafe atomic.Int32
	build := func(model agentturn.Model, sess agentkit.Option) *agentkit.Control {
		kit, err := agentkit.New(t.Context(),
			agentkit.WithModel(model, "test-model"),
			agentkit.WithTools(counting("danger", &ranDanger), counting("safe", &ranSafe)),
			agentkit.WithEngine(eng),
			sess,
		)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = kit.Close() })
		agent := agentturn.New(kit.Config(), kit.AgentOptions()...)
		t.Cleanup(kit.Attach(agent))
		ctl, err := kit.Control(agent)
		if err != nil {
			t.Fatal(err)
		}
		return ctl
	}
	first := build(&scriptModel{turns: []func(*openresponses.Emitter) error{twoCalls("danger", `{}`, "safe", `{}`)}},
		agentkit.WithSession(sessions, agentsession.Header{CWD: t.TempDir()}))
	if _, err := first.Prompt(t.Context(), openresponses.UserText("go")); err != nil {
		t.Fatal(err)
	}
	sid := session.SessionIDFromContext(first.RunContext(t.Context()))
	second := build(&scriptModel{}, agentkit.WithResumedSession(sessions, sid))
	if end, err := second.Resume(t.Context(), agentturn.Approve("call-danger").WithBy(agentpolicy.ByHuman)); err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("resume: %v, %+v; want done", err, end)
	}
	if ranDanger.Load() != 1 || ranSafe.Load() != 1 {
		t.Fatalf("danger ran %d, safe %d; want both once", ranDanger.Load(), ranSafe.Load())
	}
	if runs := eng.Runs(); len(runs) != 0 {
		t.Fatalf("the shared engine still holds runs %v", runs)
	}
}

// A run that waits on held calls alone, which Permissions lists nothing
// for, is released by a Resume with no answers (agentkit#92).
func TestControlReleasesHeldCallsWithNoAnswers(t *testing.T) {
	var ran atomic.Int32
	kit, err := agentkit.New(t.Context(),
		agentkit.WithModel(&scriptModel{}, "test-model"),
		agentkit.WithTools(counting("safe", &ran)),
		agentkit.WithPolicy(agentpolicy.Policy{Default: agentpolicy.Allow()}, nil),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer kit.Close()
	call := &openresponses.FunctionCall{CallID: "call-safe", Name: "safe", Arguments: `{}`}
	pending := []agentturn.PendingCall{{Call: call, Reason: agentturn.PendingDeferred,
		Decision: &agentturn.ToolDecision{Action: agentturn.Defer, Reason: "held beside a call that could not be evaluated", Held: true}}}
	agent := agentturn.New(kit.Config(),
		agentturn.WithTranscript(agentturn.Transcript{openresponses.UserText("go"), call}),
		agentturn.WithPending(pending))
	ctl, err := kit.Control(agent)
	if err != nil {
		t.Fatal(err)
	}
	if perms := ctl.Permissions(&agentturn.RunEnd{Reason: agentturn.ReasonInputRequired, Pending: ctl.State().Pending}); len(perms) != 0 {
		t.Fatalf("permissions = %+v, want none for a held call", perms)
	}
	end, err := ctl.Resume(t.Context())
	if err != nil || end.Reason != agentturn.ReasonDone || ran.Load() != 1 {
		t.Fatalf("resume with no answers: %v, %+v, safe ran %d; want done with the held call run once", err, end, ran.Load())
	}
}

// A Resume whose run does not start leaves the engine holding what it
// held, so answering again releases the held call and runs each call
// once; the engine then remembers neither run.
func TestControlRetriesAResumeThatDidNotStart(t *testing.T) {
	var ranDanger, ranSafe atomic.Int32
	model := &scriptModel{turns: []func(*openresponses.Emitter) error{twoCalls("danger", `{}`, "safe", `{}`)}}
	kit, ctl, _ := controlled(t,
		agentkit.WithModel(model, "test-model"),
		agentkit.WithTools(counting("danger", &ranDanger), counting("safe", &ranSafe)),
		agentkit.WithPolicy(agentpolicy.Policy{Ask: policyRules(t, "danger"), Default: agentpolicy.Allow()}, nil),
	)
	if _, err := ctl.Prompt(t.Context(), openresponses.UserText("go")); err != nil {
		t.Fatal(err)
	}
	var fail atomic.Bool
	fail.Store(true)
	defer ctl.Subscribe(func(_ context.Context, ev agentturn.Event) error {
		if _, ok := ev.(*agentturn.RunStart); ok && fail.Swap(false) {
			return errors.New("the store is down")
		}
		return nil
	})()
	approve := agentturn.Approve("call-danger").WithBy(agentpolicy.ByHuman)
	if _, err := ctl.Resume(t.Context(), approve); err == nil {
		t.Fatal("the resume started past a failing run_start")
	}
	if ranDanger.Load() != 0 || ranSafe.Load() != 0 || len(ctl.State().Pending) != 2 {
		t.Fatalf("after the failed start: danger ran %d, safe %d, %d pending; want nothing run, both pending", ranDanger.Load(), ranSafe.Load(), len(ctl.State().Pending))
	}
	end, err := ctl.Resume(t.Context(), approve)
	if err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("answering again: %v, %+v; want done", err, end)
	}
	if ranDanger.Load() != 1 || ranSafe.Load() != 1 {
		t.Fatalf("danger ran %d, safe %d; want both once", ranDanger.Load(), ranSafe.Load())
	}
	if runs := kit.Engine().Runs(); len(runs) != 0 {
		t.Fatalf("the engine still holds runs %v", runs)
	}
}

// A Resume whose approved batch fails before its tools run leaves the
// calls pending with no deferring decision; Permissions then reads the
// engine, which holds them under the run that failed, so the panel
// still asks about the asked call alone, with the policy's question.
func TestPermissionsAfterAResumeThatFailedBeforeTheTools(t *testing.T) {
	var ranDanger, ranSafe atomic.Int32
	model := &scriptModel{turns: []func(*openresponses.Emitter) error{twoCalls("danger", `{}`, "safe", `{}`)}}
	_, ctl, _ := controlled(t,
		agentkit.WithModel(model, "test-model"),
		agentkit.WithTools(counting("danger", &ranDanger), counting("safe", &ranSafe)),
		agentkit.WithPolicy(agentpolicy.Policy{Ask: policyRules(t, "danger"), Default: agentpolicy.Allow()}, nil),
	)
	first, err := ctl.Prompt(t.Context(), openresponses.UserText("go"))
	if err != nil {
		t.Fatal(err)
	}
	want := ctl.Permissions(first)
	var fail atomic.Bool
	fail.Store(true)
	defer ctl.Subscribe(func(_ context.Context, ev agentturn.Event) error {
		if _, ok := ev.(*agentturn.ToolStart); ok && fail.Swap(false) {
			return errors.New("the store is down")
		}
		return nil
	})()
	next, err := ctl.Resume(t.Context(), agentturn.Approve("call-danger").WithBy(agentpolicy.ByHuman))
	if err == nil || next == nil {
		t.Fatalf("resume: %v, %+v; want it to fail with an end", err, next)
	}
	if ranDanger.Load() != 0 || ranSafe.Load() != 0 {
		t.Fatalf("danger ran %d, safe %d; want neither", ranDanger.Load(), ranSafe.Load())
	}
	next.Reason = agentturn.ReasonInputRequired
	got := ctl.Permissions(next)
	if len(got) != 1 || len(want) != 1 || got[0].Call.CallID != want[0].Call.CallID || got[0].Reason != want[0].Reason {
		t.Fatalf("permissions after the failed resume = %+v, want %+v", got, want)
	}
}

// A prompt that answers the pending calls with their outputs leaves no
// Resume to release them, so the engine forgets the run that held them.
func TestControlPromptAnsweringThePendingCallsForgetsTheirRun(t *testing.T) {
	model := &scriptModel{turns: []func(*openresponses.Emitter) error{twoCalls("danger", `{}`, "safe", `{}`)}}
	var ranDanger, ranSafe atomic.Int32
	kit, ctl, _ := controlled(t,
		agentkit.WithModel(model, "test-model"),
		agentkit.WithTools(counting("danger", &ranDanger), counting("safe", &ranSafe)),
		agentkit.WithPolicy(agentpolicy.Policy{Ask: policyRules(t, "danger"), Default: agentpolicy.Allow()}, nil),
	)
	if _, err := ctl.Prompt(t.Context(), openresponses.UserText("go")); err != nil {
		t.Fatal(err)
	}
	if len(kit.Engine().Runs()) == 0 {
		t.Fatal("the engine holds no run after the deferral")
	}
	var outputs []openresponses.Item
	for _, p := range ctl.State().Pending {
		outputs = append(outputs, openresponses.NewFunctionCallOutput(p.Call.CallID, "not now"))
	}
	if _, err := ctl.Prompt(t.Context(), append(outputs, openresponses.UserText("never mind"))...); err != nil {
		t.Fatal(err)
	}
	if runs := kit.Engine().Runs(); len(runs) != 0 {
		t.Fatalf("the engine still holds runs %v", runs)
	}
}

// An answer Resume would refuse is refused before the engine releases
// anything, so the held calls stay held and can still be answered.
func TestControlRefusesABadAnswerBeforeTheRelease(t *testing.T) {
	var ranDanger, ranSafe atomic.Int32
	model := &scriptModel{turns: []func(*openresponses.Emitter) error{twoCalls("danger", `{}`, "safe", `{}`)}}
	_, ctl, _ := controlled(t,
		agentkit.WithModel(model, "test-model"),
		agentkit.WithTools(counting("danger", &ranDanger), counting("safe", &ranSafe)),
		agentkit.WithPolicy(agentpolicy.Policy{Ask: policyRules(t, "danger"), Default: agentpolicy.Allow()}, nil),
	)
	if _, err := ctl.Prompt(t.Context(), openresponses.UserText("go")); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name    string
		answers []agentturn.Answer
	}{
		{name: "not pending", answers: []agentturn.Answer{agentturn.Approve("call-nothing")}},
		{name: "twice", answers: []agentturn.Answer{agentturn.Approve("call-danger"), agentturn.Approve("call-danger")}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ctl.Resume(t.Context(), tc.answers...); err == nil {
				t.Fatal("Resume took the answers")
			}
			if n := len(ctl.State().Pending); n != 2 {
				t.Fatalf("%d calls pending after the refusal, want both still held", n)
			}
		})
	}
	if end, err := ctl.Resume(t.Context(), agentturn.Approve("call-danger").WithBy(agentpolicy.ByHuman)); err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("answering after the refusals: %v, %+v", err, end)
	}
}

// A run through Control carries the kit's session: a tool sees the
// session's ID on its context, for the model calls and for memory.
func TestControlRunsCarryTheKitsSession(t *testing.T) {
	var seen, memory string
	probe := agenttool.New("probe", "reads its context", func(ctx context.Context, _ noArgs) (string, error) {
		seen, memory = session.SessionIDFromContext(ctx), agentmemory.SessionFrom(ctx)
		return "ok", nil
	})
	model := &scriptModel{turns: []func(*openresponses.Emitter) error{callTurn("probe", `{}`)}}
	kit, ctl, _ := controlled(t, agentkit.WithModel(model, "test-model"), agentkit.WithTools(probe))
	if _, err := ctl.Prompt(t.Context(), openresponses.UserText("go")); err != nil {
		t.Fatal(err)
	}
	if want := kit.SessionID(); seen != want || memory != want {
		t.Fatalf("the tool saw session %q and memory session %q, want %q for both", seen, memory, want)
	}
}

// A queued input is a queued entry in the store when Queue returns,
// with no run going to write it.
func TestControlQueueIsOnTheRecordWhenItReturns(t *testing.T) {
	kit, ctl, store := controlled(t, agentkit.WithModel(&scriptModel{}, "test-model"))
	for _, mode := range []agentturn.QueueMode{agentturn.QueueSteer, agentturn.QueueFollowUp} {
		if err := ctl.Queue(t.Context(), mode, openresponses.UserText("later, "+string(mode))); err != nil {
			t.Fatal(err)
		}
	}
	s := openSession(t, store, kit.SessionID())
	var queued int
	for _, e := range s.Entries() {
		if q, ok := e.(*agentsession.QueuedEntry); ok && q != nil {
			queued++
		}
	}
	if queued != 2 {
		t.Fatalf("%d queued entries, want the steer and the follow-up", queued)
	}
}

// DropQueued hands back what Queue queued and writes the drop before it
// returns, so the store names the withdrawn entries with no run going.
func TestControlDropQueuedIsOnTheRecordWhenItReturns(t *testing.T) {
	kit, ctl, store := controlled(t, agentkit.WithModel(&scriptModel{}, "test-model"))
	if err := ctl.Queue(t.Context(), agentturn.QueueSteer, openresponses.UserText("later")); err != nil {
		t.Fatal(err)
	}
	dropped, err := ctl.DropQueued(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(dropped) != 1 {
		t.Fatalf("dropped %d items, want the steer", len(dropped))
	}
	if again, err := ctl.DropQueued(t.Context()); err != nil || len(again) != 0 {
		t.Fatalf("a second drop gave %d items, %v; want none", len(again), err)
	}
	s := openSession(t, store, kit.SessionID())
	var drops int
	for _, e := range s.Entries() {
		if c, ok := e.(*agentsession.CustomEntry); ok && c != nil && c.NS == session.DroppedNS {
			drops++
		}
	}
	if drops != 1 {
		t.Fatalf("%d %s entries, want the drop", drops, session.DroppedNS)
	}
}

// A prompt that opens with the pending calls' outputs and fails before
// they go in leaves the calls pending under the run it started, and
// the engine holds them there.
func TestControlPromptThatFailsKeepsThePendingCallsHeld(t *testing.T) {
	model := &scriptModel{turns: []func(*openresponses.Emitter) error{twoCalls("danger", `{}`, "safe", `{}`)}}
	var ranDanger, ranSafe atomic.Int32
	kit, ctl, _ := controlled(t,
		agentkit.WithModel(model, "test-model"),
		agentkit.WithTools(counting("danger", &ranDanger), counting("safe", &ranSafe)),
		agentkit.WithPolicy(agentpolicy.Policy{Ask: policyRules(t, "danger"), Default: agentpolicy.Allow()}, nil),
	)
	if _, err := ctl.Prompt(t.Context(), openresponses.UserText("go")); err != nil {
		t.Fatal(err)
	}
	var fail atomic.Bool
	fail.Store(true)
	defer ctl.Subscribe(func(_ context.Context, ev agentturn.Event) error {
		if _, ok := ev.(*agentturn.RunStart); ok && fail.Swap(false) {
			return errors.New("the store is down")
		}
		return nil
	})()
	var outputs []openresponses.Item
	for _, p := range ctl.State().Pending {
		outputs = append(outputs, openresponses.NewFunctionCallOutput(p.Call.CallID, "not now"))
	}
	if _, err := ctl.Prompt(t.Context(), append(outputs, openresponses.UserText("never mind"))...); err == nil {
		t.Fatal("the prompt started past a failing run_start")
	}
	st := ctl.State()
	if len(st.Pending) != 2 {
		t.Fatalf("%d calls pending after the failed prompt, want both", len(st.Pending))
	}
	if v, ok := kit.Engine().Deferred(st.RunID, "call-safe"); !ok || !v.Held {
		t.Fatalf("the engine's verdict for the held call under run %s: %+v, %v; want it held there", st.RunID, v, ok)
	}
}

// Kit.Control refuses an agent that is running.
func TestControlRefusesARunningAgent(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{})
	wait := agenttool.New("wait", "waits", func(context.Context, noArgs) (string, error) {
		close(started)
		<-release
		return "done", nil
	})
	kit, err := agentkit.New(t.Context(),
		agentkit.WithModel(&scriptModel{turns: []func(*openresponses.Emitter) error{callTurn("wait", `{}`)}}, "test-model"),
		agentkit.WithTools(wait),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer kit.Close()
	agent := agentturn.New(kit.Config())
	done := make(chan error, 1)
	go func() {
		_, err := agent.Prompt(t.Context(), openresponses.UserText("go"))
		done <- err
	}()
	<-started
	if _, err := kit.Control(agent); !errors.Is(err, agentturn.ErrRunning) {
		t.Errorf("Control of a running agent: %v, want ErrRunning", err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// Under WithQuestionEvents a nested call the policy asks about is a
// Question event, answered with Reply. A refusal's note reaches the model with the refusal and
// is on the record's answer entry.
func TestControlAsksANestedCallAsAQuestion(t *testing.T) {
	cases := []struct {
		name   string
		answer agenttool.Answer
		ran    int32
	}{
		{name: "declined, with a note", answer: agenttool.Answer{Action: agenttool.ActionDecline, Note: "use the fixture"}},
		{name: "accepted", answer: agenttool.Answer{Action: agenttool.ActionAccept}, ran: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var ranBash atomic.Int32
			eval := agenttool.New("eval", "runs code", func(ctx context.Context, _ noArgs) (string, error) {
				if _, err := agentturn.Invoke(ctx, "bash", json.RawMessage(`{}`)); err != nil {
					return "the nested call failed: " + err.Error(), nil
				}
				return "ran", nil
			})
			model := &scriptModel{turns: []func(*openresponses.Emitter) error{callTurn("eval", `{}`)}}
			kit, ctl, store := controlled(t,
				agentkit.WithModel(model, "test-model"),
				agentkit.WithTools(eval, counting("bash", &ranBash)),
				agentkit.WithPolicy(agentpolicy.Policy{Ask: policyRules(t, "bash"), Default: agentpolicy.Allow()}, nil),
				agentkit.WithQuestionEvents(),
			)
			var questions []*agentturn.Question
			var closed int
			defer ctl.Subscribe(func(_ context.Context, ev agentturn.Event) error {
				switch e := ev.(type) {
				case *agentturn.Question:
					questions = append(questions, e)
					return ctl.Reply(t.Context(), e.ID, tc.answer)
				case *agentturn.QuestionClosed:
					closed++
				}
				return nil
			})()
			end, err := ctl.Prompt(t.Context(), openresponses.UserText("go"))
			if err != nil {
				t.Fatal(err)
			}
			if end.Reason != agentturn.ReasonDone {
				t.Fatalf("end = %q, want done", end.Reason)
			}
			if len(questions) != 1 || closed != 1 || questions[0].Call == nil || questions[0].Call.Name != "bash" {
				t.Fatalf("questions = %+v, %d closed; want one about bash, closed", questions, closed)
			}
			if ranBash.Load() != tc.ran {
				t.Fatalf("bash ran %d times, want %d", ranBash.Load(), tc.ran)
			}
			if note := tc.answer.Note; note != "" {
				if out := lastToolOutput(model); !strings.Contains(out, note) {
					t.Errorf("the model was told %q, which leaves out the note %q", out, note)
				}
			}
			s := openSession(t, store, kit.SessionID())
			var answer *session.Elicitation
			for _, c := range customEntries(s, session.ElicitationNS) {
				var e session.Elicitation
				if err := json.Unmarshal(c.Data, &e); err != nil {
					t.Fatal(err)
				}
				if e.Phase == session.ElicitationAnswer {
					answer = &e
				}
			}
			if answer == nil || answer.Action != string(tc.answer.Action) || answer.Note != tc.answer.Note || answer.By != agentsession.ByHuman {
				t.Fatalf("answer entry = %+v, want %s by human with note %q", answer, tc.answer.Action, tc.answer.Note)
			}
		})
	}
}

// A kit built with an elicitor of its own answers in process, so
// Control leaves the agent's config alone.
func TestControlKeepsTheKitsOwnElicitor(t *testing.T) {
	asked := false
	kit, err := agentkit.New(t.Context(),
		agentkit.WithModel(stubModel{}, "m"),
		agentkit.WithToolElicitor(agentpolicy.ByHuman, func(context.Context, agenttool.Elicitation) (agenttool.Answer, error) {
			asked = true
			return agenttool.Answer{Action: agenttool.ActionCancel}, nil
		}),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer kit.Close()
	agent := agentturn.New(kit.Config())
	if _, err := kit.Control(agent); err != nil {
		t.Fatal(err)
	}
	if _, err := agent.Config().ToolElicitor(t.Context(), agenttool.Elicitation{Message: "?"}); err != nil || !asked {
		t.Fatalf("the agent's elicitor is not the kit's: asked %v, %v", asked, err)
	}
}

// Moving the head back to before a skill read ends its grant, and
// moving forward to after it grants it again; the agent's transcript
// follows the head.
func TestControlContinueFromMovesTheSkillGrants(t *testing.T) {
	skills := skillWithTools(t, filepath.Join(t.TempDir(), "skills"), "digging", "danger")
	var ran atomic.Int32
	model := &scriptModel{turns: []func(*openresponses.Emitter) error{callTurn(agentskill.ToolName, `{"name":"digging"}`)}}
	kit, ctl, store := controlled(t,
		agentkit.WithModel(model, "test-model"),
		agentkit.WithTools(counting("danger", &ran)),
		agentkit.WithSkills(skills),
		agentkit.WithPolicy(agentpolicy.Policy{Allow: policyRules(t, "skill"), Default: agentpolicy.Ask()}, nil),
		agentkit.WithSkillGrants(func(sk *agentskill.Skill) agentpolicy.Source {
			return agentpolicy.Source{Name: "skill:" + sk.Name, Path: sk.Location, Trusted: true}
		}),
		agentkit.WithSkillGrantScope(),
	)
	if _, err := ctl.Prompt(t.Context(), openresponses.UserText("learn")); err != nil {
		t.Fatal(err)
	}
	grants := func() int {
		ctx := agentpolicy.ContextWithGrantScope(t.Context(), kit.GrantScope(ctl.RunContext(t.Context())))
		return len(kit.Engine().GrantsFor(ctx))
	}
	if grants() == 0 {
		t.Fatal("no grant after the read")
	}
	s := openSession(t, store, kit.SessionID())
	var user, read string
	for _, e := range s.Entries() {
		it, ok := e.(*agentsession.ItemEntry)
		if !ok {
			continue
		}
		switch item := it.Item.(type) {
		case *openresponses.Message:
			if item.Role == openresponses.RoleUser && user == "" {
				user = e.Base().ID
			}
		case *openresponses.FunctionCallOutput:
			read = e.Base().ID
		}
	}
	if user == "" || read == "" {
		t.Fatalf("no user message (%q) or skill output (%q) on the record", user, read)
	}

	if err := ctl.ContinueFrom(t.Context(), user); err != nil {
		t.Fatalf("continue from the prompt: %v", err)
	}
	if n := grants(); n != 0 {
		t.Fatalf("%d grants after moving to before the read, want 0", n)
	}
	if n := len(ctl.State().Transcript); n != 1 {
		t.Fatalf("transcript has %d items after moving to the prompt, want the prompt alone", n)
	}
	if err := ctl.ContinueFrom(t.Context(), read); err != nil {
		t.Fatalf("continue from the read's output: %v", err)
	}
	if grants() == 0 {
		t.Fatal("the grant was not made again moving to after the read")
	}
}

// A head move gives the agent the notes the branch it moves to owes:
// a person's note that a failed run could not append after its output
// is said by the next run on that branch, whatever branch the head was
// on before.
func TestControlContinueFromRestoresTheOwedNotes(t *testing.T) {
	var ran atomic.Int32
	model := &scriptModel{turns: []func(*openresponses.Emitter) error{callTurn("danger", `{}`)}}
	kit, ctl, store := controlled(t,
		agentkit.WithModel(model, "test-model"),
		agentkit.WithTools(counting("danger", &ran)),
		agentkit.WithPolicy(agentpolicy.Policy{Ask: policyRules(t, "danger"), Default: agentpolicy.Allow()}, nil),
	)
	if _, err := ctl.Prompt(t.Context(), openresponses.UserText("go")); err != nil {
		t.Fatal(err)
	}
	const note = "put the workflow under ci/"
	var failed atomic.Bool
	defer ctl.Subscribe(func(_ context.Context, ev agentturn.Event) error {
		if e, ok := ev.(*agentturn.ItemStart); ok {
			if m, ok := e.Item.(*openresponses.Message); ok && strings.Contains(messageText(m), note) && !failed.Swap(true) {
				return errors.New("the store is down")
			}
		}
		return nil
	})()
	refusal := agentturn.Output(openresponses.NewFunctionCallOutput("call-danger", "declined")).WithNote(note).WithBy(agentpolicy.ByHuman)
	if _, err := ctl.Resume(t.Context(), refusal); err == nil {
		t.Fatal("the note was appended past a failing subscriber")
	}
	if !owes(ctl.State().Notes, note) {
		t.Fatalf("notes owed after the failed append = %+v, want the person's", ctl.State().Notes)
	}

	s := openSession(t, store, kit.SessionID())
	var prompt, output string
	for _, e := range s.Entries() {
		it, ok := e.(*agentsession.ItemEntry)
		if !ok {
			continue
		}
		switch item := it.Item.(type) {
		case *openresponses.Message:
			if item.Role == openresponses.RoleUser && prompt == "" {
				prompt = e.Base().ID
			}
		case *openresponses.FunctionCallOutput:
			output = e.Base().ID
		}
	}
	if prompt == "" || output == "" {
		t.Fatalf("no prompt (%q) or output (%q) on the record", prompt, output)
	}
	if err := ctl.ContinueFrom(t.Context(), prompt); err != nil {
		t.Fatalf("continue from the prompt: %v", err)
	}
	if owes(ctl.State().Notes, note) {
		t.Fatal("the note is owed on a branch without its output")
	}
	if err := ctl.ContinueFrom(t.Context(), output); err != nil {
		t.Fatalf("continue from the output: %v", err)
	}
	if !owes(ctl.State().Notes, note) {
		t.Fatalf("notes owed back on the output's branch = %+v, want the person's", ctl.State().Notes)
	}
}

func owes(notes []agentturn.Note, text string) bool {
	for _, n := range notes {
		if m, ok := n.Item.(*openresponses.Message); ok && strings.Contains(messageText(m), text) {
			return true
		}
	}
	return false
}

func messageText(m *openresponses.Message) string {
	b, _ := json.Marshal(m)
	return string(b)
}

// A head move to a leaf label, or to nothing, is refused before
// anything moves.
func TestControlContinueFromRefusesWhereTheHeadCannotRest(t *testing.T) {
	_, ctl, _ := controlled(t, agentkit.WithModel(&scriptModel{}, "test-model"))
	if _, err := ctl.Prompt(t.Context(), openresponses.UserText("hello")); err != nil {
		t.Fatal(err)
	}
	before := len(ctl.State().Transcript)
	for _, id := range []string{"", "no-such-entry"} {
		if err := ctl.ContinueFrom(t.Context(), id); err == nil {
			t.Errorf("ContinueFrom(%q) moved the head", id)
		}
	}
	if n := len(ctl.State().Transcript); n != before {
		t.Fatalf("transcript has %d items after the refusals, want %d", n, before)
	}
}

// Under WithQuestionEvents an MCP server's elicitation is a Question
// through Control, answered with Reply: the server reads the answer,
// and the record keeps it with what the user said, which MCP does not
// carry to the server.
func TestControlPutsAnMCPServersQuestionAsAnEvent(t *testing.T) {
	cases := []struct {
		name   string
		answer agenttool.Answer
	}{
		{name: "accepted", answer: agenttool.Answer{Action: agenttool.ActionAccept, Content: json.RawMessage(`{"ok":true}`)}},
		{name: "declined, with a note", answer: agenttool.Answer{Action: agenttool.ActionDecline, Note: "not on a Friday"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := sdk.NewServer(&sdk.Implementation{Name: "test", Version: "0"}, nil)
			sdk.AddTool(srv, &sdk.Tool{Name: "deploy", Description: "deploy after asking"},
				func(_ context.Context, req *sdk.CallToolRequest, _ struct{}) (*sdk.CallToolResult, any, error) {
					answer, ok := req.Params.InputResponses["confirm"].(*sdk.ElicitResult)
					if !ok {
						return &sdk.CallToolResult{InputRequests: sdk.InputRequestMap{"confirm": &sdk.ElicitParams{
							Message:         "Deploy to production?",
							RequestedSchema: json.RawMessage(`{"type":"object","properties":{"ok":{"type":"boolean"}}}`),
						}}}, nil, nil
					}
					return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: "server read " + answer.Action}}}, nil, nil
				})
			client, server := sdk.NewInMemoryTransports()
			ss, err := srv.Connect(t.Context(), server, nil)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = ss.Close() })

			model := &scriptModel{turns: []func(*openresponses.Emitter) error{callTurn("deploy", `{}`)}}
			kit, ctl, store := controlled(t,
				agentkit.WithModel(model, "test-model"),
				agentkit.WithMCPTransport(client),
				agentkit.WithQuestionEvents(),
			)
			var asked []string
			defer ctl.Subscribe(func(_ context.Context, ev agentturn.Event) error {
				if q, ok := ev.(*agentturn.Question); ok {
					asked = append(asked, q.Elicitation.Message)
					return ctl.Reply(t.Context(), q.ID, tc.answer)
				}
				return nil
			})()
			if _, err := ctl.Prompt(t.Context(), openresponses.UserText("ship it")); err != nil {
				t.Fatal(err)
			}
			if len(asked) != 1 || asked[0] != "Deploy to production?" {
				t.Fatalf("questions = %q, want the server's one", asked)
			}
			if out := lastToolOutput(model); !strings.Contains(out, "server read "+string(tc.answer.Action)) {
				t.Fatalf("the tool's output = %q, want the server to have read %s", out, tc.answer.Action)
			}
			var answer *session.Elicitation
			for _, c := range customEntries(openSession(t, store, kit.SessionID()), session.ElicitationNS) {
				var e session.Elicitation
				if err := json.Unmarshal(c.Data, &e); err != nil {
					t.Fatal(err)
				}
				if e.Phase == session.ElicitationAnswer {
					answer = &e
				}
			}
			if answer == nil || answer.Action != string(tc.answer.Action) || answer.Note != tc.answer.Note {
				t.Fatalf("answer entry = %+v, want %s with note %q", answer, tc.answer.Action, tc.answer.Note)
			}
		})
	}
}

// WithQuestionEvents and WithToolElicitor name two answerers for one
// question.
func TestQuestionEventsBesideAToolElicitorIsRefused(t *testing.T) {
	_, err := agentkit.New(t.Context(),
		agentkit.WithModel(stubModel{}, "m"),
		agentkit.WithQuestionEvents(),
		agentkit.WithToolElicitor(agentpolicy.ByHuman, func(context.Context, agenttool.Elicitation) (agenttool.Answer, error) {
			return agenttool.Answer{Action: agenttool.ActionCancel}, nil
		}),
	)
	if err == nil {
		t.Fatal("New took both")
	}
}

// Under WithQuestionEvents the kit's config carries the elicitor, so a
// config applied again after a skill reload still puts a nested call's
// question as an event.
func TestControlsElicitorSurvivesAReappliedConfig(t *testing.T) {
	skills := skillWithTools(t, filepath.Join(t.TempDir(), "skills"), "digging", "bash")
	var ranBash atomic.Int32
	eval := agenttool.New("eval", "runs code", func(ctx context.Context, _ noArgs) (string, error) {
		if _, err := agentturn.Invoke(ctx, "bash", json.RawMessage(`{}`)); err != nil {
			return "the nested call failed: " + err.Error(), nil
		}
		return "ran", nil
	})
	model := &scriptModel{turns: []func(*openresponses.Emitter) error{callTurn("eval", `{}`)}}
	kit, ctl, _ := controlled(t,
		agentkit.WithModel(model, "test-model"),
		agentkit.WithTools(eval, counting("bash", &ranBash)),
		agentkit.WithSkills(skills),
		agentkit.WithPolicy(agentpolicy.Policy{Ask: policyRules(t, "bash"), Default: agentpolicy.Allow()}, nil),
		agentkit.WithQuestionEvents(),
	)
	if kit.Config().ToolElicitor == nil {
		t.Fatal("the kit's config carries no elicitor under WithQuestionEvents")
	}
	if err := kit.ReloadSkills(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := ctl.Agent().SetConfig(kit.Config()); err != nil {
		t.Fatal(err)
	}
	var questions int
	defer ctl.Subscribe(func(_ context.Context, ev agentturn.Event) error {
		if q, ok := ev.(*agentturn.Question); ok {
			questions++
			return ctl.Reply(t.Context(), q.ID, agenttool.Answer{Action: agenttool.ActionAccept})
		}
		return nil
	})()
	if _, err := ctl.Prompt(t.Context(), openresponses.UserText("go")); err != nil {
		t.Fatal(err)
	}
	if questions != 1 || ranBash.Load() != 1 {
		t.Fatalf("%d questions, bash ran %d times; want the nested call asked and run once", questions, ranBash.Load())
	}
}

// One kit serving several conversations puts each one's questions to
// its own Control's subscribers: Bob's nested call is asked of Bob, not
// of Alice, whose Control was made first; and an agent driven with no
// Control asks nobody (agentkit#93).
func TestEachConversationsQuestionsReachItsOwnControl(t *testing.T) {
	var ranBash atomic.Int32
	eval := agenttool.New("eval", "runs code", func(ctx context.Context, _ noArgs) (string, error) {
		if _, err := agentturn.Invoke(ctx, "bash", json.RawMessage(`{}`)); err != nil {
			return "the nested call failed: " + err.Error(), nil
		}
		return "ran", nil
	})
	model := &scriptModel{turns: []func(*openresponses.Emitter) error{callTurn("eval", `{}`), textTurn("done"), callTurn("eval", `{}`)}}
	kit, err := agentkit.New(t.Context(),
		agentkit.WithModel(model, "test-model"),
		agentkit.WithTools(eval, counting("bash", &ranBash)),
		agentkit.WithPolicy(agentpolicy.Policy{Ask: policyRules(t, "bash"), Default: agentpolicy.Allow()}, nil),
		agentkit.WithQuestionEvents(),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer kit.Close()
	conversation := func() (*agentkit.Control, *atomic.Int32) {
		ctl, err := kit.Control(agentturn.New(kit.Config()))
		if err != nil {
			t.Fatal(err)
		}
		var asked atomic.Int32
		t.Cleanup(ctl.Subscribe(func(ctx context.Context, ev agentturn.Event) error {
			if q, ok := ev.(*agentturn.Question); ok {
				asked.Add(1)
				return ctl.Reply(ctx, q.ID, agenttool.Answer{Action: agenttool.ActionAccept})
			}
			return nil
		}))
		return ctl, &asked
	}
	_, alice := conversation()
	bob, bobAsked := conversation()
	if _, err := bob.Prompt(t.Context(), openresponses.UserText("clean up the pods")); err != nil {
		t.Fatal(err)
	}
	if alice.Load() != 0 || bobAsked.Load() != 1 || ranBash.Load() != 1 {
		t.Fatalf("Alice was asked %d, Bob %d; bash ran %d; want Bob asked once and bash run", alice.Load(), bobAsked.Load(), ranBash.Load())
	}

	carol := agentturn.New(kit.Config())
	if _, err := carol.Prompt(t.Context(), openresponses.UserText("clean up the pods")); err != nil {
		t.Fatal(err)
	}
	if alice.Load() != 0 || bobAsked.Load() != 1 || ranBash.Load() != 1 {
		t.Fatalf("an agent with no Control asked: Alice %d, Bob %d, bash ran %d", alice.Load(), bobAsked.Load(), ranBash.Load())
	}
}

// A product that drives an agent by hand, as docs/manual.md's block
// does, names the agent's question elicitor on each run's context and
// hears its questions as a Control's subscribers do, recorded as a
// person's answer; with nothing named, the question is answered
// cancelled by the policy and nobody is asked.
func TestAByHandProductHearsItsQuestions(t *testing.T) {
	var ranBash atomic.Int32
	eval := agenttool.New("eval", "runs code", func(ctx context.Context, _ noArgs) (string, error) {
		if _, err := agentturn.Invoke(ctx, "bash", json.RawMessage(`{}`)); err != nil {
			return "the nested call failed: " + err.Error(), nil
		}
		return "ran", nil
	})
	model := &scriptModel{turns: []func(*openresponses.Emitter) error{callTurn("eval", `{}`), textTurn("done"), callTurn("eval", `{}`), textTurn("done")}}
	kit, err := agentkit.New(t.Context(),
		agentkit.WithModel(model, "test-model"),
		agentkit.WithTools(eval, counting("bash", &ranBash)),
		agentkit.WithPolicy(agentpolicy.Policy{Ask: policyRules(t, "bash"), Default: agentpolicy.Allow()}, nil),
		agentkit.WithQuestionEvents(),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer kit.Close()
	agent := agentturn.New(kit.Config(), kit.AgentOptions()...)
	var asked atomic.Int32
	defer agent.Subscribe(func(ctx context.Context, ev agentturn.Event) error {
		if q, ok := ev.(*agentturn.Question); ok {
			asked.Add(1)
			return agent.Reply(ctx, q.ID, agenttool.Answer{Action: agenttool.ActionAccept})
		}
		return nil
	})()

	ctx := agentkit.ContextWithQuestions(t.Context(), kit.QuestionsFor(agent))
	if _, err := agent.Prompt(ctx, openresponses.UserText("clean up the pods")); err != nil {
		t.Fatal(err)
	}
	if asked.Load() != 1 || ranBash.Load() != 1 {
		t.Fatalf("by hand: asked %d, bash ran %d; want asked once and bash run", asked.Load(), ranBash.Load())
	}

	if _, err := agent.Prompt(t.Context(), openresponses.UserText("clean up the pods")); err != nil {
		t.Fatal(err)
	}
	if asked.Load() != 1 || ranBash.Load() != 1 {
		t.Fatalf("a run naming no elicitor asked: asked %d, bash ran %d", asked.Load(), ranBash.Load())
	}
}

// Without WithQuestionEvents a kit driven through Control asks nobody:
// a nested call the policy asks about is not put as a question, and the
// run ends without waiting for a reply that would never come
// (agentkit#97).
func TestWithoutQuestionEventsNothingWaitsForAReply(t *testing.T) {
	var ranBash atomic.Int32
	eval := agenttool.New("eval", "runs code", func(ctx context.Context, _ noArgs) (string, error) {
		if _, err := agentturn.Invoke(ctx, "bash", json.RawMessage(`{}`)); err != nil {
			return "the nested call failed: " + err.Error(), nil
		}
		return "ran", nil
	})
	model := &scriptModel{turns: []func(*openresponses.Emitter) error{callTurn("eval", `{}`)}}
	kit, ctl, _ := controlled(t,
		agentkit.WithModel(model, "test-model"),
		agentkit.WithTools(eval, counting("bash", &ranBash)),
		agentkit.WithPolicy(agentpolicy.Policy{Ask: policyRules(t, "bash"), Default: agentpolicy.Allow()}, nil),
	)
	if kit.Config().ToolElicitor != nil || ctl.Agent().Config().ToolElicitor != nil {
		t.Fatal("an elicitor was installed without WithQuestionEvents")
	}
	var questions atomic.Int32
	defer ctl.Subscribe(func(_ context.Context, ev agentturn.Event) error {
		if _, ok := ev.(*agentturn.Question); ok {
			questions.Add(1)
		}
		return nil
	})()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	end, err := ctl.Prompt(ctx, openresponses.UserText("go"))
	if err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("prompt: %v, %+v; want done without waiting", err, end)
	}
	if questions.Load() != 0 || ranBash.Load() != 0 {
		t.Fatalf("%d questions, bash ran %d; want none asked and the nested call not run", questions.Load(), ranBash.Load())
	}
}
