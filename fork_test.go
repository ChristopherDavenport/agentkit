package agentkit_test

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agentmemory"
	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agentsmd"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/agentturn/session"
	childagent "github.com/ChristopherDavenport/agentturn/tools/agent"
	"github.com/ChristopherDavenport/openresponses"
)

type forkArgs struct {
	Input string `json:"input"`
}

// forkInput is the call function of the tests' fork: the input as the
// child's first message, the configuration as the kit gave it.
func forkInput(_ context.Context, in forkArgs, cfg agentturn.Config) (agentturn.Config, openresponses.Items, error) {
	return cfg, openresponses.Items{openresponses.UserText(in.Input)}, nil
}

func asJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// sameBeginning fails unless fork is parent with one input item more:
// the model, the instructions and the tools byte for byte, and the
// parent's input as the beginning of the fork's.
func sameBeginning(t *testing.T, parent, fork openresponses.Request) {
	t.Helper()
	if fork.Model != parent.Model {
		t.Errorf("the fork's model = %q, want its parent's %q", fork.Model, parent.Model)
	}
	if fork.Instructions != parent.Instructions {
		t.Errorf("the fork's instructions differ from its parent's:\n fork:   %q\n parent: %q", fork.Instructions, parent.Instructions)
	}
	if got, want := asJSON(t, fork.Tools), asJSON(t, parent.Tools); got != want {
		t.Errorf("the fork's tools differ from its parent's:\n fork:   %s\n parent: %s", got, want)
	}
	if len(fork.Input) != len(parent.Input)+1 {
		t.Fatalf("the fork's input has %d items, want its parent's %d and one more:\n%s", len(fork.Input), len(parent.Input), asJSON(t, fork.Input))
	}
	if got, want := asJSON(t, fork.Input[:len(parent.Input)]), asJSON(t, parent.Input); got != want {
		t.Errorf("the fork's input does not begin with its parent's:\n fork:   %s\n parent: %s", got, want)
	}
}

// The test that holds a fork to what it is: its first request is the
// request of the response that made the call, and one message more.
// Instructions of every layer, the memory block rendered per request
// among them, and the tools under the policy's filter are the parent's
// byte for byte, so a provider's cache serves the fork its parent's
// prefix. (dax docs/plans/proposals/subagent-sessions.md, section 2)
func TestAForksFirstRequestIsItsParentsAndOneMessage(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "AGENTS.md"), "the repository says tabs")
	skills := skillDir(t, filepath.Join(root, "skills"), "digging", "how to dig", "dig with care")
	store := memStore(t, agentmemory.Entry{Scope: "user", Name: "likes-tea", Content: "tea, not coffee"})
	sessions := agentsession.NewMemoryStore()
	model := &scriptModel{turns: []func(*openresponses.Emitter) error{
		callTurn("read", `{}`),
		callTurn("fork", `{"input":"look into the other half"}`),
	}}

	kit, err := agentkit.New(t.Context(),
		agentkit.WithModel(model, "test-model"),
		agentkit.WithInstructions("Be brief."),
		agentkit.WithTools(namedTool(t, "read")),
		agentkit.WithSkills(skills),
		agentkit.WithMemory(store, "user"),
		agentkit.WithAgentsMD(root, agentsmd.Options{Root: root}),
		agentkit.WithPolicy(agentpolicy.Policy{Default: agentpolicy.Allow()}, nil),
		agentkit.WithSession(sessions, agentsession.Header{CWD: root}),
		agentkit.WithForkAgent("fork", "Continue on a branch.", forkInput),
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

	// The parent's first, the parent's second, which made the call, the
	// fork's first, the parent's last.
	reqs := model.requests()
	if len(reqs) != 4 {
		t.Fatalf("the model was sent %d requests, want 4", len(reqs))
	}
	parent, fork := reqs[1], reqs[2]
	for _, want := range []string{"Be brief.", "the repository says tabs", "tea, not coffee", "digging"} {
		if !strings.Contains(fork.Instructions, want) {
			t.Errorf("the fork's instructions lack %q", want)
		}
	}
	sameBeginning(t, parent, fork)
	last, ok := fork.Input[len(fork.Input)-1].(*openresponses.Message)
	if !ok || last.Text() != "look into the other half" {
		t.Errorf("the fork's last input = %s, want its task", asJSON(t, fork.Input[len(fork.Input)-1]))
	}

	// Its session is a subsession and a fork both, and holds the
	// parent's path to the base.
	s := openSession(t, sessions, agentsession.SubsessionID(kit.SessionID(), "call-fork"))
	h := s.Header()
	if h.ParentSession != kit.SessionID() || h.SpawnedBy != "call-fork" || h.Base == "" {
		t.Errorf("the fork's header = parent %q, spawned_by %q, base %q; want the parent's session, the call and a base", h.ParentSession, h.SpawnedBy, h.Base)
	}
}

// The tools a conversation loaded with tool_search are its own, and a
// fork begins with those in force on its prefix, so its tool list is
// its parent's at the call.
func TestAForkHoldsTheToolsLoadedOnItsPrefix(t *testing.T) {
	sessions := agentsession.NewMemoryStore()
	model := &scriptModel{turns: []func(*openresponses.Emitter) error{
		callTurn(agentkit.ToolSearchTool, `{"query":"select:weather_lookup"}`),
		callTurn("fork", `{"input":"what is the weather"}`),
	}}
	kit, err := agentkit.New(t.Context(), searchKit(t, model, nil,
		agentkit.WithSession(sessions, agentsession.Header{CWD: t.TempDir()}),
		agentkit.WithForkAgent("fork", "Continue on a branch.", forkInput),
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
	if len(reqs) != 4 {
		t.Fatalf("the model was sent %d requests, want 4", len(reqs))
	}
	parent, fork := reqs[1], reqs[2]
	if !strings.Contains(asJSON(t, parent.Tools), "weather_lookup") {
		t.Fatalf("the parent's request does not offer the tool it loaded: %s", asJSON(t, parent.Tools))
	}
	sameBeginning(t, parent, fork)
}

// A fork runs under the kit's configuration as it stands at the call,
// without what belongs to the conversation it left: tasks, events and
// the elicitor are the root's; the frames of late outputs and events,
// and the presentation hook, stay, as the fork's input holds the parent's.
func TestAForksConfigurationIsTheKitsWithoutWhatOutlivesAChild(t *testing.T) {
	sessions := agentsession.NewMemoryStore()
	model := &scriptModel{turns: []func(*openresponses.Emitter) error{
		callTurn("fork", `{"input":"branch"}`),
	}}
	var got agentturn.Config
	kit, err := agentkit.New(t.Context(),
		agentkit.WithModel(model, "test-model"),
		agentkit.WithInstructions("Be brief."),
		agentkit.WithTasks(),
		agentkit.WithEvents(),
		agentkit.WithToolElicitor("person", func(context.Context, agenttool.Elicitation) (agenttool.Answer, error) {
			return agenttool.Answer{}, nil
		}),
		agentkit.WithSession(sessions, agentsession.Header{CWD: t.TempDir()}),
		agentkit.WithForkAgent("fork", "Continue on a branch.", func(ctx context.Context, in forkArgs, cfg agentturn.Config) (agentturn.Config, openresponses.Items, error) {
			got = cfg
			cfg.Name = "renamed"
			return forkInput(ctx, in, cfg)
		}),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer kit.Close()

	own := kit.Config()
	if !own.Tasks || !own.Events || own.ToolElicitor == nil {
		t.Fatalf("the kit's own configuration has tasks %v, events %v, elicitor %v; the test needs all three", own.Tasks, own.Events, own.ToolElicitor != nil)
	}
	agent := agentturn.New(own)
	defer kit.Attach(agent)()
	if _, err := agent.Prompt(t.Context(), openresponses.UserText("go")); err != nil {
		t.Fatal(err)
	}

	if got.Tasks || got.KeepTasksOnAbort || got.RedeliverLate != nil {
		t.Error("the fork's configuration keeps its parent's tasks")
	}
	if got.Events || got.Consent != nil {
		t.Error("the fork's configuration keeps its parent's events")
	}
	// The frames only frame the parent's late outputs and event items its
	// input holds, and the hook hands back their presentations: neither
	// starts a task or an event.
	if (own.FrameLateResult != nil) != (got.FrameLateResult != nil) || (own.FrameEvent != nil) != (got.FrameEvent != nil) || got.PresentRequest == nil {
		t.Error("the fork's configuration lost its parent's frames or presentation hook")
	}
	if got.ToolElicitor != nil {
		t.Error("the fork's configuration keeps its parent's elicitor")
	}
	if got.Instructions != own.Instructions || got.ModelName != own.ModelName || got.ToolProvider == nil || got.BeforeModelCall == nil {
		t.Error("the fork's configuration is not the kit's: its instructions, model, tool provider or BeforeModelCall differ")
	}
	// The name call returned is replaced by the tool's, which the child
	// is recorded under.
	s := openSession(t, sessions, agentsession.SubsessionID(kit.SessionID(), "call-fork"))
	if h := s.Header(); h.SpawnedBy != "call-fork" {
		t.Errorf("the fork's session is spawned by %q, want the call", h.SpawnedBy)
	}
	if reqs := model.requests(); len(reqs) != 3 {
		t.Fatalf("the model was sent %d requests, want 3: the renamed configuration failed the call", len(reqs))
	}
}

// A fork of a fork is anchored in the fork: the tool is the fork's too,
// since its tools are its parent's, and its call forks the session the
// call was made in.
func TestAForkOfAForkIsAnchoredInTheFork(t *testing.T) {
	sessions := agentsession.NewMemoryStore()
	model := &scriptModel{turns: []func(*openresponses.Emitter) error{
		callTurnID("c1", "fork", `{"input":"first branch"}`),
		callTurnID("c2", "fork", `{"input":"second branch"}`),
	}}
	kit, err := agentkit.New(t.Context(),
		agentkit.WithModel(model, "test-model"),
		agentkit.WithInstructions("Be brief."),
		agentkit.WithSession(sessions, agentsession.Header{CWD: t.TempDir()}),
		agentkit.WithForkAgent("fork", "Continue on a branch.", forkInput),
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

	// The parent's, the fork's, which forks again, the second fork's,
	// then each answers its caller.
	reqs := model.requests()
	if len(reqs) != 5 {
		t.Fatalf("the model was sent %d requests, want 5", len(reqs))
	}
	sameBeginning(t, reqs[1], reqs[2])
	first := agentsession.SubsessionID(kit.SessionID(), "c1")
	second := openSession(t, sessions, agentsession.SubsessionID(first, "c2"))
	if h := second.Header(); h.ParentSession != first || h.SpawnedBy != "c2" || h.Base == "" {
		t.Errorf("the second fork's header = parent %q, spawned_by %q, base %q; want the first fork's session, its call and a base", h.ParentSession, h.SpawnedBy, h.Base)
	}
}

// A fork is a session that begins from its parent's, so with no
// recorder the call fails and says why, and the parent goes on.
func TestAForkWithNoRecorderFailsTheCall(t *testing.T) {
	model := &scriptModel{turns: []func(*openresponses.Emitter) error{
		callTurn("fork", `{"input":"branch"}`),
	}}
	kit, err := agentkit.New(t.Context(),
		agentkit.WithModel(model, "test-model"),
		agentkit.WithForkAgent("fork", "Continue on a branch.", forkInput),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer kit.Close()

	agent := agentturn.New(kit.Config())
	if _, err := agent.Prompt(t.Context(), openresponses.UserText("go")); err != nil {
		t.Fatal(err)
	}
	reqs := model.requests()
	if len(reqs) != 2 {
		t.Fatalf("the model was sent %d requests, want 2: no fork ran", len(reqs))
	}
	if out := asJSON(t, reqs[1].Input); !strings.Contains(out, strings.TrimPrefix(agentkit.ErrNoForkRecorder.Error(), "agentkit: ")) {
		t.Errorf("the call's output does not say why it failed: %s", out)
	}
}

// What New refuses of a fork: parts of its own, since its instructions
// are its parent's, its parent's grant scope, and no function to decide
// a call's items.
func TestWithForkAgentRefusesPartsAScopeAndNoCall(t *testing.T) {
	for name, opt := range map[string]agentkit.Option{
		"parts":   agentkit.WithForkAgent("fork", "Continue.", forkInput, agentkit.ChildParts(agentkit.PartMemory)),
		"share":   agentkit.WithForkAgent("fork", "Continue.", forkInput, agentkit.ShareGrantScope()),
		"no call": agentkit.WithForkAgent[forkArgs]("fork", "Continue.", nil),
	} {
		t.Run(name, func(t *testing.T) {
			kit, err := agentkit.New(t.Context(), agentkit.WithModel(&scriptModel{}, "m"), opt)
			if err == nil {
				kit.Close()
				t.Fatal("New accepted it")
			}
			if !strings.Contains(err.Error(), "WithForkAgent") {
				t.Errorf("the error does not name the option: %v", err)
			}
		})
	}
}

// The fork is offered where WithTools puts it, under the label a filter
// reads.
func TestAForkIsAToolOfTheKits(t *testing.T) {
	kit, err := agentkit.New(t.Context(),
		agentkit.WithModel(&scriptModel{}, "m"),
		agentkit.WithForkAgent("fork", "Continue on a branch.", forkInput),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer kit.Close()
	if !slices.ContainsFunc(kit.Tools(), func(o agentkit.ToolOrigin) bool {
		return o.Name == "fork" && strings.HasPrefix(o.Source, "WithForkAgent")
	}) {
		t.Errorf("the kit's tools %v lack the fork under its label", kit.Tools())
	}
}

// A fork whose call the policy put to the person is cut by a crash
// while the question is open. After the restart the parent's call is
// run again under its key and the fork is restored from its record, in
// its session, not forked again: no second attempt's session is made,
// the same question is asked under the same parent call, and the
// fork's call runs once.
func TestAForksOpenQuestionSurvivesARestart(t *testing.T) {
	ctx := t.Context()
	store := &cutStore{Store: agentsession.NewMemoryStore()}

	var mu sync.Mutex
	type question struct{ under, about string }
	var asked []question
	lookups := 0
	lookup := agenttool.New("lookup", "looks it up", func(context.Context, agenttool.NoArgs) (string, error) {
		mu.Lock()
		lookups++
		mu.Unlock()
		return "FOUND", nil
	})
	ask := func(answer func() (agenttool.Answer, error)) agenttool.Elicitor {
		return func(ctx context.Context, _ agenttool.Elicitation) (agenttool.Answer, error) {
			about, _ := agentturn.AskedCallFrom(ctx)
			under, _ := agenttool.CallFrom(ctx)
			mu.Lock()
			asked = append(asked, question{under: under.ID, about: about.CallID})
			mu.Unlock()
			return answer()
		}
	}
	// One model, the parent's and the fork's: before the crash the
	// parent forks and the fork looks up; after it both answer.
	build := func(opened agentkit.Option, elicit agenttool.Elicitor, restarted bool) *agentkit.Kit {
		t.Helper()
		model := &scriptModel{turns: []func(*openresponses.Emitter) error{
			callTurnID("call-a", "fork", `{"input":"find"}`),
			callTurnID("call-l", "lookup", `{}`),
		}}
		if restarted {
			model.turns = nil
		}
		k, err := agentkit.New(ctx,
			agentkit.WithModel(model, "m"),
			agentkit.WithTools(lookup),
			agentkit.WithPolicy(agentpolicy.Policy{
				Default: agentpolicy.Ask(),
				Allow:   []agentpolicy.Rule{{Tool: "fork"}},
			}, nil),
			opened,
			agentkit.WithToolElicitor(agentsession.ByHuman, elicit),
			agentkit.WithForkAgent("fork", "Continue on a branch.", forkInput,
				agentkit.ChildAgentOptions(childagent.WithAskParent())),
		)
		if err != nil {
			t.Fatal(err)
		}
		return k
	}

	kit := build(agentkit.WithSession(store, agentsession.Header{CWD: t.TempDir()}),
		ask(func() (agenttool.Answer, error) {
			store.cut.Store(true)
			return agenttool.Answer{}, errors.New("the process died")
		}), false)
	sid := kit.SessionID()
	a := agentturn.New(kit.Config())
	unsub := kit.Attach(a)
	_, _ = a.Prompt(ctx, openresponses.UserText("find"))
	unsub()
	_ = kit.Close()
	store.cut.Store(false)
	if len(asked) != 1 || asked[0].under != "call-a" || asked[0].about != "call-l" {
		t.Fatalf("asked %+v before the crash, want one question under call-a about call-l", asked)
	}
	first := asked[0]
	asked = nil

	kit = build(agentkit.WithResumedSession(store, sid),
		ask(func() (agenttool.Answer, error) { return agenttool.Answer{Action: agenttool.ActionAccept}, nil }), true)
	defer kit.Close()
	b := agentturn.New(kit.Config(), kit.AgentOptions()...)
	defer kit.Attach(b)()
	ctl, err := kit.Control(b)
	if err != nil {
		t.Fatal(err)
	}
	answers, err := session.ReplayAnswers(ctx, kit.Session(), kit.Config().ResolveTools(ctx), kit.Recorder().ReadOptions()...)
	if err != nil {
		t.Fatal(err)
	}
	if len(answers) != 1 || answers[0].CallID != "call-a" || answers[0].Output != nil || answers[0].Reason != agentturn.RunAgainKeyedReason {
		t.Fatalf("answers = %+v, want the parent's call run again under its key", answers)
	}
	end, err := ctl.Resume(ctx, answers...)
	if err != nil {
		t.Fatal(err)
	}
	if end.Reason != agentturn.ReasonDone {
		t.Fatalf("resume ended %s: %v", end.Reason, end.Err)
	}
	if len(asked) != 1 || asked[0] != first {
		t.Errorf("asked %+v after the restart, want the question %+v again", asked, first)
	}
	if lookups != 1 {
		t.Errorf("lookup ran %d times, want once", lookups)
	}
	if _, err := store.Open(ctx, agentsession.SubsessionAttemptID(sid, "call-a", 1)); !errors.Is(err, agentsession.ErrNoSession) {
		t.Errorf("a second attempt's session: %v, want none: the fork was restored, not forked again", err)
	}
	s := openSession(t, store, agentsession.SubsessionID(sid, "call-a"))
	if h := s.Header(); h.Base == "" || h.SpawnedBy != "call-a" {
		t.Errorf("the fork's header = spawned_by %q, base %q", h.SpawnedBy, h.Base)
	}
}

// Whether a conversation's last render dropped the memory block decides
// whether it is offered memory_read, and a fork takes that from its
// prefix: a parent whose block was dropped is offered memory_read, and
// so is its fork, in its first request.
func TestAForkIsOfferedMemoryReadAsItsParentWas(t *testing.T) {
	sessions := agentsession.NewMemoryStore()
	model := &scriptModel{turns: []func(*openresponses.Emitter) error{
		callTurn("read", `{}`),
		callTurn("fork", `{"input":"branch"}`),
	}}
	kit, err := agentkit.New(t.Context(),
		agentkit.WithModel(model, "m"),
		agentkit.WithInstructions("be brief"),
		agentkit.WithTools(namedTool(t, "read")),
		agentkit.WithMemory(memStore(t, agentmemory.Entry{Scope: "user", Name: "tea", Content: "tea, not coffee"}), "user"),
		agentkit.WithInstructionBudget(40),
		agentkit.WithSession(sessions, agentsession.Header{CWD: t.TempDir()}),
		agentkit.WithForkAgent("fork", "Continue on a branch.", forkInput),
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
	parent, fork := reqs[1], reqs[2]
	if names := offeredNames(parent); !slices.Contains(names, agentmemory.ReadTool) {
		t.Fatalf("the parent, whose block was dropped, is offered %v, want %s: the test needs the drop", names, agentmemory.ReadTool)
	}
	sameBeginning(t, parent, fork)
}

// A fork's call the policy holds beside one the person is asked about is
// answered by the kit's own BeforeRelease, once the person has answered, under
// the rules of then, and its verdict is reported once.
func TestAHeldCallInAForkIsReleasedWithTheAnswer(t *testing.T) {
	for _, tc := range []struct {
		name string
		deny bool
		ran  []string
	}{
		{"unchanged", false, []string{"lookup", "safe"}},
		{"the held one denied since", true, []string{"lookup"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var ran []string
			tool := func(name string) agenttool.Tool {
				return agenttool.New(name, name, func(context.Context, struct{}) (string, error) {
					mu.Lock()
					defer mu.Unlock()
					ran = append(ran, name)
					return name + " ran", nil
				})
			}
			model := &scriptModel{turns: []func(*openresponses.Emitter) error{
				callTurn("fork", `{"input":"branch"}`),
				bothCalls(callTurnID("call-s", "safe", `{}`), callTurnID("call-l", "lookup", `{}`)),
			}}
			rules := agentpolicy.Policy{Default: agentpolicy.Ask(), Allow: policyRules(t, "fork safe")}
			reported := map[string]int{}
			var kit *agentkit.Kit
			kit, err := agentkit.New(t.Context(), agentkit.WithModel(model, "m"),
				agentkit.WithTools(tool("lookup"), tool("safe")),
				agentkit.WithPolicy(rules, nil),
				agentkit.WithSession(agentsession.NewMemoryStore(), agentsession.Header{CWD: t.TempDir()}),
				agentkit.WithVerdictObserver(func(_ context.Context, v agentpolicy.Verdict) {
					mu.Lock()
					defer mu.Unlock()
					if v.CallID == "call-s" && v.Action != agentturn.Defer {
						reported[v.CallID]++
					}
				}),
				agentkit.WithToolElicitor(agentpolicy.ByHuman, func(context.Context, agenttool.Elicitation) (agenttool.Answer, error) {
					if tc.deny {
						now := rules
						now.Deny = policyRules(t, "safe")
						if err := kit.Engine().SetPolicy(t.Context(), now, "a mode change"); err != nil {
							t.Error(err)
						}
					}
					return agenttool.Answer{Action: agenttool.ActionAccept}, nil
				}),
				agentkit.WithForkAgent("fork", "Continue on a branch.", forkInput, agentkit.ChildAgentOptions(childagent.WithAskParent())))
			if err != nil {
				t.Fatal(err)
			}
			defer kit.Close()
			agent := agentturn.New(kit.Config())
			defer kit.Attach(agent)()
			ctl, err := kit.Control(agent)
			if err != nil {
				t.Fatal(err)
			}
			end, err := ctl.Prompt(t.Context(), openresponses.UserText("go"))
			if err != nil || end.Reason != agentturn.ReasonDone {
				t.Fatalf("prompt: %v, %+v", err, end)
			}
			slices.Sort(ran)
			if !slices.Equal(ran, tc.ran) {
				t.Errorf("ran %q, want %q; the parent read %s", ran, tc.ran, asJSON(t, end.Items))
			}
			if reported["call-s"] != 1 {
				t.Errorf("the held call's verdict was reported %d times, want once", reported["call-s"])
			}
		})
	}
}
