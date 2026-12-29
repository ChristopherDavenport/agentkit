package agentkit_test

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agentmemory"
	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agentpolicy/guard"
	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agentskill"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/agentturn/session"
	childagent "github.com/ChristopherDavenport/agentturn/tools/agent"
	"github.com/ChristopherDavenport/openresponses"
)

// awsKey is the example key AWS documents, split so a scanner reading
// this file does not match it.
const awsKey = "AKIAIOSFOD" + "NN7EXAMPLE"

func openSession(t *testing.T, store agentsession.Store, id string) *agentsession.Session {
	t.Helper()
	s, err := store.Open(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func configEntries(s *agentsession.Session) []*agentsession.ConfigEntry {
	var out []*agentsession.ConfigEntry
	for _, e := range s.Entries() {
		if c, ok := e.(*agentsession.ConfigEntry); ok {
			out = append(out, c)
		}
	}
	return out
}

func customEntries(s *agentsession.Session, ns string) []*agentsession.CustomEntry {
	var out []*agentsession.CustomEntry
	for _, e := range s.Entries() {
		if c, ok := e.(*agentsession.CustomEntry); ok && c.NS == ns {
			out = append(out, c)
		}
	}
	return out
}

// A session the kit opens records the instructions as the kit's parts,
// with what the layers left out, rather than as one string: a memory
// write is then a delta naming the memory part.
func TestTheSessionRecordsTheInstructionsAsParts(t *testing.T) {
	root := t.TempDir()
	// Two skills of one name: the second is shadowed, which is an
	// omission the record should carry.
	first := skillDir(t, filepath.Join(root, "a"), "digging", "how to dig", "dig")
	second := skillDir(t, filepath.Join(root, "b"), "digging", "another way", "dig")
	store := memStore(t, agentmemory.Entry{Scope: "user", Name: "likes-tea", Content: "tea, not coffee"})
	sessions := agentsession.NewMemoryStore()
	model := &scriptModel{}

	kit, err := agentkit.New(t.Context(),
		agentkit.WithModel(model, "test-model"),
		agentkit.WithInstructions("Be brief."),
		agentkit.WithSkills(first, second),
		agentkit.WithMemory(store, "user"),
		agentkit.WithSession(sessions, agentsession.Header{CWD: root}),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer kit.Close()

	agent := agentturn.New(kit.Config())
	defer kit.Attach(agent)()
	if _, err := agent.Prompt(t.Context(), openresponses.UserText("hello")); err != nil {
		t.Fatal(err)
	}

	configs := configEntries(openSession(t, sessions, kit.SessionID()))
	if len(configs) == 0 {
		t.Fatal("no config entry")
	}
	var parts, omitted int
	for _, c := range configs {
		parts += len(c.InstructionsParts)
		omitted += len(c.InstructionsOmitted)
	}
	if parts == 0 {
		t.Fatalf("no config entry carries instructions_parts; the recorder took the string")
	}
	if omitted == 0 {
		t.Fatalf("no config entry carries instructions_omitted; the kit omitted %v", kit.Omitted())
	}
}

// guard.Redact rewrites the instructions. Run over each part, it
// rewrites the part the secret is in, so the parts the kit holds are the
// request that was sent and the recorder takes them.
func TestARedactedPartIsThePartThatWasSent(t *testing.T) {
	store := memStore(t, agentmemory.Entry{Scope: "user", Name: "deploy", Content: "the key is " + awsKey})
	entryPart := agentmemory.PartID("user", "deploy")
	sessions := agentsession.NewMemoryStore()
	model := &scriptModel{}

	kit, err := agentkit.New(t.Context(),
		agentkit.WithModel(model, "test-model"),
		agentkit.WithInstructions("Be brief."),
		agentkit.WithMemory(store, "user"),
		agentkit.WithGuards(guard.Redact()),
		agentkit.WithSession(sessions, agentsession.Header{CWD: t.TempDir()}),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer kit.Close()

	agent := agentturn.New(kit.Config())
	defer kit.Attach(agent)()
	if _, err := agent.Prompt(t.Context(), openresponses.UserText("hello")); err != nil {
		t.Fatal(err)
	}

	req := model.requests()[0]
	if strings.Contains(req.Instructions, awsKey) || !strings.Contains(req.Instructions, "[REDACTED") {
		t.Fatalf("the request was not redacted:\n%s", req.Instructions)
	}
	if _, err := agentsession.ConfigFromRequestParts(req, kit.Parts()...); err != nil {
		t.Fatalf("the parts do not describe the redacted request: %v", err)
	}

	// Every config entry, not only the last: the first is settled at the
	// run's start from the configuration's own instructions, and it is
	// the entry a reader sees first.
	var entry string
	for i, c := range configEntries(openSession(t, sessions, kit.SessionID())) {
		if c.Instructions != nil && strings.Contains(*c.Instructions, awsKey) {
			t.Fatalf("config entry %d carries the key in its instructions", i)
		}
		for _, p := range c.InstructionsParts {
			if strings.Contains(p.Text, awsKey) {
				t.Fatalf("config entry %d carries the key in part %s", i, p.ID)
			}
			if p.ID == entryPart {
				entry = p.Text
			}
		}
	}
	if !strings.Contains(entry, "[REDACTED") {
		t.Fatalf("the recorded memory entry part = %q, want the redacted text", entry)
	}
	if strings.Contains(kit.Config().Instructions, awsKey) {
		t.Fatal("the configuration's own instructions carry the key")
	}

	// Redact gave a reason, so its verdict on the memory entry is on the
	// record, naming the part.
	var named bool
	for _, c := range customEntries(openSession(t, sessions, kit.SessionID()), agentpolicy.VerdictNS) {
		var v struct{ Guard, Subject string }
		if err := json.Unmarshal(c.Data, &v); err != nil {
			t.Fatal(err)
		}
		if v.Guard == "redact" && v.Subject == "instructions/"+entryPart {
			named = true
		}
	}
	if !named {
		t.Fatal("no redact verdict on the memory part is recorded")
	}
}

// The engine's verdicts reach the session under agentpolicy's
// namespace, and the product's observer still sees every one.
func TestTheEnginesVerdictsAreRecorded(t *testing.T) {
	root := t.TempDir()
	skills := skillDir(t, filepath.Join(root, "skills"), "digging", "how to dig", "dig with care")
	sessions := agentsession.NewMemoryStore()
	model := &scriptModel{turns: []func(*openresponses.Emitter) error{
		callTurn("skill", `{"name":"digging"}`),
	}}

	var mu sync.Mutex
	var seen []agentpolicy.Verdict
	kit, err := agentkit.New(t.Context(),
		agentkit.WithModel(model, "test-model"),
		agentkit.WithSkills(skills),
		agentkit.WithPolicy(agentpolicy.FullAuto(agentpolicy.Tools{Read: []string{agentskill.ToolName}}), nil),
		agentkit.WithVerdictObserver(func(_ context.Context, v agentpolicy.Verdict) {
			mu.Lock()
			seen = append(seen, v)
			mu.Unlock()
		}),
		agentkit.WithSession(sessions, agentsession.Header{CWD: root}),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer kit.Close()

	agent := agentturn.New(kit.Config())
	defer kit.Attach(agent)()
	if _, err := agent.Prompt(t.Context(), openresponses.UserText("dig")); err != nil {
		t.Fatal(err)
	}

	recorded := customEntries(openSession(t, sessions, kit.SessionID()), agentpolicy.VerdictNS)
	if len(recorded) == 0 {
		t.Fatal("no verdict is recorded")
	}
	var v struct{ Tool, Action string }
	if err := json.Unmarshal(recorded[0].Data, &v); err != nil {
		t.Fatal(err)
	}
	if v.Tool != agentskill.ToolName || v.Action != "allow" {
		t.Fatalf("recorded verdict = %+v, want the skill call allowed", v)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != len(recorded) {
		t.Fatalf("the product saw %d verdicts and %d are recorded", len(seen), len(recorded))
	}
}

// A guard's bare allow is not written: the guards run on every part and
// every message, and their silence would outweigh the run.
func TestAGuardsBareAllowIsNotRecorded(t *testing.T) {
	sessions := agentsession.NewMemoryStore()
	var seen int
	kit, err := agentkit.New(t.Context(),
		agentkit.WithModel(&scriptModel{}, "test-model"),
		agentkit.WithInstructions("Be brief."),
		agentkit.WithGuards(guard.Redact()),
		agentkit.WithVerdictObserver(func(context.Context, agentpolicy.Verdict) { seen++ }),
		agentkit.WithSession(sessions, agentsession.Header{CWD: t.TempDir()}),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer kit.Close()

	agent := agentturn.New(kit.Config())
	defer kit.Attach(agent)()
	if _, err := agent.Prompt(t.Context(), openresponses.UserText("hello")); err != nil {
		t.Fatal(err)
	}
	if seen == 0 {
		t.Fatal("the product's observer saw no guard verdict")
	}
	if got := customEntries(openSession(t, sessions, kit.SessionID()), agentpolicy.VerdictNS); len(got) != 0 {
		t.Fatalf("%d bare allows recorded, want none", len(got))
	}
}

// A person's approval is recorded as a person's, when the front says so
// with WithBy as the README does.
func TestAHumanApprovalIsRecordedWithItsBy(t *testing.T) {
	root := t.TempDir()
	skills := skillDir(t, filepath.Join(root, "skills"), "digging", "how to dig", "dig with care")
	sessions := agentsession.NewMemoryStore()
	model := &scriptModel{turns: []func(*openresponses.Emitter) error{
		callTurn("skill", `{"name":"digging"}`),
	}}
	kit, err := agentkit.New(t.Context(),
		agentkit.WithModel(model, "test-model"),
		agentkit.WithSkills(skills),
		agentkit.WithPolicy(agentpolicy.FullAuto(agentpolicy.Tools{}), nil),
		agentkit.WithSession(sessions, agentsession.Header{CWD: root}),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer kit.Close()

	agent := agentturn.New(kit.Config())
	defer kit.Attach(agent)()
	end, err := agent.Prompt(t.Context(), openresponses.UserText("dig a hole"))
	if err != nil {
		t.Fatal(err)
	}
	if len(end.Pending) != 1 {
		t.Fatalf("pending = %d, want the held call", len(end.Pending))
	}
	answers, err := kit.Engine().Release(agentpolicy.ContextWithGrantScope(t.Context(), kit.GrantScope(t.Context())), end,
		agentturn.Approve(end.Pending[0].Call.CallID).WithBy(agentpolicy.ByHuman))
	if err != nil {
		t.Fatal(err)
	}
	if end, err = agent.Resume(t.Context(), answers...); err != nil {
		t.Fatal(err)
	}
	if end.Reason != agentturn.ReasonDone {
		t.Fatalf("reason = %q, want done", end.Reason)
	}

	var proceed *agentsession.DecisionEntry
	for _, e := range openSession(t, sessions, kit.SessionID()).Entries() {
		if d, ok := e.(*agentsession.DecisionEntry); ok && d.Verdict == "proceed" {
			proceed = d
		}
	}
	if proceed == nil {
		t.Fatal("no proceed decision is recorded")
	}
	if proceed.By != agentpolicy.ByHuman {
		t.Fatalf("the approval is recorded by %q, want %q", proceed.By, agentpolicy.ByHuman)
	}
}

// A child agent's memory write names the child's session, not the
// parent's: the kit runs the child under the recorder's ChildContext and
// bridges its ID to agentmemory's key.
func TestAChildsMemoryWriteNamesTheChildsSession(t *testing.T) {
	store := memStore(t)
	sessions := agentsession.NewMemoryStore()

	var wroteAs string
	save := agenttool.New("save", "save a note",
		func(ctx context.Context, _ agenttool.NoArgs) (string, error) {
			c, err := store.Put(ctx, agentmemory.Entry{Scope: "user", Name: "note", Content: "from the child"})
			if err != nil {
				return "", err
			}
			wroteAs = c.Session
			return "saved", nil
		})
	child := &scriptModel{turns: []func(*openresponses.Emitter) error{callTurn("save", `{}`)}}
	parent := &scriptModel{turns: []func(*openresponses.Emitter) error{callTurn("explore", `{"input":"save a note"}`)}}

	kit, err := agentkit.New(t.Context(),
		agentkit.WithModel(parent, "test-model"),
		agentkit.WithMemory(store, "user"),
		agentkit.WithSession(sessions, agentsession.Header{CWD: t.TempDir()}),
		agentkit.WithChildAgent(agentturn.Config{
			Name:        "explore",
			Description: "delegate",
			Model:       child,
			ModelName:   "test-model",
			Tools:       []agenttool.Tool{save},
		}),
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
	if wroteAs == "" {
		t.Fatal("the child's write names no session")
	}
	if wroteAs == kit.SessionID() {
		t.Fatalf("the child's write names the parent's session %q", wroteAs)
	}
	if want := agentsession.SubsessionID(kit.SessionID(), "call-explore"); wroteAs != want {
		t.Fatalf("the child's write names %q, want the child's session %q", wroteAs, want)
	}
}

// A kit built onto a recorder it did not open records into that
// recorder, opens nothing, and leaves the attaching to the owner.
func TestAKitRecordsIntoARecorderItWasGiven(t *testing.T) {
	store := memStore(t, agentmemory.Entry{Scope: "user", Name: "likes-tea", Content: "tea, not coffee"})
	sessions := agentsession.NewMemoryStore()
	rec, _, err := session.Start(t.Context(), sessions, agentsession.Header{CWD: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}

	kit, err := agentkit.New(t.Context(),
		agentkit.WithModel(&scriptModel{}, "test-model"),
		agentkit.WithMemory(store, "user"),
		agentkit.WithRecorder(rec),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer kit.Close()

	if kit.Recorder() != rec || kit.SessionID() != rec.SessionID() {
		t.Fatal("the kit does not hold the recorder it was given")
	}
	if kit.Session() != nil {
		t.Fatal("the kit opened a session")
	}
	if kit.Config().ToolRecorder == nil {
		t.Fatal("ToolRecorder is not bound to the recorder")
	}

	agent := agentturn.New(kit.Config())
	defer rec.Attach(agent)()
	// The owner attached it; the kit's Attach must not subscribe twice.
	defer kit.Attach(agent)()
	if _, err := agent.Prompt(t.Context(), openresponses.UserText("hello")); err != nil {
		t.Fatal(err)
	}

	s := openSession(t, sessions, rec.SessionID())
	if got := customEntries(s, agentmemory.ManifestNS); len(got) != 1 {
		t.Fatalf("manifest entries = %d, want 1 in the recorder's session", len(got))
	}
	var runs int
	for _, e := range s.Entries() {
		if r, ok := e.(*agentsession.RunEntry); ok && r.Phase == agentsession.RunStart {
			runs++
		}
	}
	if runs != 1 {
		t.Fatalf("run starts = %d, want 1; a second subscription writes every event twice", runs)
	}
	var n int
	for _, err := range sessions.List(t.Context(), agentsession.ListFilter{}) {
		if err != nil {
			t.Fatal(err)
		}
		n++
	}
	if n != 1 {
		t.Fatalf("sessions = %d, want the recorder's alone", n)
	}
}

func TestWithRecorderAndASessionAreRefused(t *testing.T) {
	sessions := agentsession.NewMemoryStore()
	rec, _, err := session.Start(t.Context(), sessions, agentsession.Header{CWD: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	_, err = agentkit.New(t.Context(),
		agentkit.WithModel(stubModel{}, "m"),
		agentkit.WithRecorder(rec),
		agentkit.WithSession(sessions, agentsession.Header{}),
	)
	if err == nil || !strings.Contains(err.Error(), "WithRecorder") {
		t.Fatalf("err = %v, want one naming WithRecorder", err)
	}
}

// PartsFor has the signature session.WithInstructionsParts takes, so a
// recorder opened before the kit takes the kit's parts.
func TestARecorderOpenedElsewhereTakesTheKitsParts(t *testing.T) {
	store := memStore(t, agentmemory.Entry{Scope: "user", Name: "likes-tea", Content: "tea, not coffee"})
	sessions := agentsession.NewMemoryStore()
	var kit *agentkit.Kit
	rec, _, err := session.Start(t.Context(), sessions, agentsession.Header{CWD: t.TempDir()},
		session.WithInstructionsParts(func(ctx context.Context, req openresponses.Request) ([]agentsession.InstructionPart, []agentsession.OmittedPart) {
			return kit.PartsFor(ctx, req)
		}))
	if err != nil {
		t.Fatal(err)
	}
	kit, err = agentkit.New(t.Context(),
		agentkit.WithModel(&scriptModel{}, "test-model"),
		agentkit.WithInstructions("Be brief."),
		agentkit.WithMemory(store, "user"),
		agentkit.WithRecorder(rec),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer kit.Close()

	agent := agentturn.New(kit.Config())
	defer rec.Attach(agent)()
	if _, err := agent.Prompt(t.Context(), openresponses.UserText("hello")); err != nil {
		t.Fatal(err)
	}
	var parts int
	for _, c := range configEntries(openSession(t, sessions, rec.SessionID())) {
		parts += len(c.InstructionsParts)
	}
	if parts == 0 {
		t.Fatal("the recorder did not take the kit's parts")
	}

	if p, o := kit.PartsFor(t.Context(), openresponses.Request{Instructions: "something else"}); p != nil || o != nil {
		t.Fatalf("PartsFor a request the parts do not join to = %v, %v; want nil", p, o)
	}
}

// A product that passes its own observer through WithPolicy's options
// keeps both: agentpolicy v0.0.6 keeps every observer, so the kit's
// recording does not depend on which option the product reached for.
func TestAnObserverPassedToWithPolicyRunsBesideTheRecording(t *testing.T) {
	root := t.TempDir()
	skills := skillDir(t, filepath.Join(root, "skills"), "digging", "how to dig", "dig with care")
	sessions := agentsession.NewMemoryStore()
	model := &scriptModel{turns: []func(*openresponses.Emitter) error{
		callTurn("skill", `{"name":"digging"}`),
	}}

	var mu sync.Mutex
	var seen int
	kit, err := agentkit.New(t.Context(),
		agentkit.WithModel(model, "test-model"),
		agentkit.WithSkills(skills),
		agentkit.WithPolicy(agentpolicy.FullAuto(agentpolicy.Tools{Read: []string{agentskill.ToolName}}), nil,
			agentpolicy.WithObserver(func(context.Context, agentpolicy.Verdict) {
				mu.Lock()
				seen++
				mu.Unlock()
			})),
		agentkit.WithSession(sessions, agentsession.Header{CWD: root}),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer kit.Close()

	agent := agentturn.New(kit.Config())
	defer kit.Attach(agent)()
	if _, err := agent.Prompt(t.Context(), openresponses.UserText("dig")); err != nil {
		t.Fatal(err)
	}

	recorded := customEntries(openSession(t, sessions, kit.SessionID()), agentpolicy.VerdictNS)
	if len(recorded) == 0 {
		t.Fatal("the product's observer replaced the kit's: no verdict is recorded")
	}
	mu.Lock()
	defer mu.Unlock()
	if seen != len(recorded) {
		t.Fatalf("the product's observer saw %d verdicts and %d are recorded", seen, len(recorded))
	}
}

// callTurnID is callTurn with a call ID of the test's choosing, for a
// script that calls one tool twice.
func callTurnID(id, name, args string) func(*openresponses.Emitter) error {
	return func(e *openresponses.Emitter) error {
		w, err := e.FunctionCall(id, name)
		if err != nil {
			return err
		}
		if err := w.Arguments(args); err != nil {
			return err
		}
		return w.Close()
	}
}

// A handoff between two kits over one session: a recorder the host
// opens with PartsFrom records each agent's instructions as that
// agent's parts, on both sides of the handoff. (#17)
func TestAHandoffBetweenTwoKitsRecordsBothAsParts(t *testing.T) {
	sessions := agentsession.NewMemoryStore()
	var triage, billing *agentkit.Kit
	// The direct form: PartsFrom is called before either kit exists,
	// which with kits rather than their variables recorded neither's
	// parts. (#30)
	rec, _, err := session.Start(t.Context(), sessions, agentsession.Header{CWD: t.TempDir()},
		session.WithInstructionsParts(agentkit.PartsFrom(&triage, &billing)))
	if err != nil {
		t.Fatal(err)
	}
	build := func(prompt string) *agentkit.Kit {
		kit, err := agentkit.New(t.Context(),
			agentkit.WithModel(&scriptModel{}, "test-model"),
			agentkit.WithInstructions(prompt),
			agentkit.WithMemory(memStore(t, agentmemory.Entry{Scope: "user", Name: "a", Content: prompt + " remembers"}), "user"),
			agentkit.WithRecorder(rec),
		)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = kit.Close() })
		return kit
	}
	triage, billing = build("You triage."), build("You bill.")

	agent := agentturn.New(triage.Config())
	defer rec.Attach(agent)()
	if _, err := agent.Prompt(t.Context(), openresponses.UserText("my invoice is wrong")); err != nil {
		t.Fatal(err)
	}
	if err := agent.SetConfig(billing.Config()); err != nil {
		t.Fatal(err)
	}
	if _, err := agent.Prompt(t.Context(), openresponses.UserText("it says 40, not 4")); err != nil {
		t.Fatal(err)
	}

	var sawTriage, sawBilling bool
	for i, c := range configEntries(openSession(t, sessions, rec.SessionID())) {
		if c.Instructions != nil && *c.Instructions != "" && len(c.InstructionsParts) == 0 {
			t.Fatalf("config entry %d records the instructions as one string", i)
		}
		for _, p := range c.InstructionsParts {
			sawTriage = sawTriage || strings.Contains(p.Text, "You triage.")
			sawBilling = sawBilling || strings.Contains(p.Text, "You bill.")
		}
	}
	if !sawTriage || !sawBilling {
		t.Fatalf("parts recorded: triage %v, billing %v; want both agents'", sawTriage, sawBilling)
	}
}

// A kit built under a parent's recorder, inside the parent's
// WithDeferredTools, is called twice; each call is a child session of
// its own, and each carries the memory manifest its run was shown,
// where the kit wrote it to the first alone. (#20)
func TestEachChildSessionCarriesItsOwnMemoryManifest(t *testing.T) {
	store := memStore(t, agentmemory.Entry{Scope: "user", Name: "likes-tea", Content: "tea, not coffee"})
	sessions := agentsession.NewMemoryStore()
	parent := &scriptModel{turns: []func(*openresponses.Emitter) error{
		callTurnID("call-1", "explore", `{"input":"one"}`),
		callTurnID("call-2", "explore", `{"input":"two"}`),
	}}
	kit, err := agentkit.New(t.Context(),
		agentkit.WithModel(parent, "test-model"),
		agentkit.WithSession(sessions, agentsession.Header{CWD: t.TempDir()}),
		agentkit.WithDeferredTools(func(k *agentkit.Kit) []agenttool.Tool {
			child, err := agentkit.New(t.Context(),
				agentkit.WithName("explore", "delegate"),
				agentkit.WithModel(&scriptModel{}, "test-model"),
				agentkit.WithMemory(store, "user"),
				agentkit.WithRecorder(k.Recorder()),
			)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = child.Close() })
			rec := k.Recorder()
			return []agenttool.Tool{childagent.New(child.Config(),
				childagent.WithObserver(rec.Observe),
				childagent.WithRunContext(rec.ChildContext))}
		}),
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
	for _, call := range []string{"call-1", "call-2"} {
		id := agentsession.SubsessionID(kit.SessionID(), call)
		if got := customEntries(openSession(t, sessions, id), agentmemory.ManifestNS); len(got) == 0 {
			t.Errorf("the child session of %s holds no memory manifest", call)
		}
	}
}

// A small memory write under a large block is recorded as the entry's
// part and the summary, not as the whole block again. (#21)
func TestAMemoryWriteIsRecordedAsThePartsItChanged(t *testing.T) {
	store := memStore(t,
		agentmemory.Entry{Scope: "user", Name: "big-one", Content: strings.Repeat("a", 4000)},
		agentmemory.Entry{Scope: "user", Name: "big-two", Content: strings.Repeat("b", 4000)},
	)
	sessions := agentsession.NewMemoryStore()
	model := &scriptModel{turns: []func(*openresponses.Emitter) error{
		callTurn(agentmemory.SaveTool, `{"scope":"user","name":"travel","content":"window seat"}`),
	}}
	kit, err := agentkit.New(t.Context(),
		agentkit.WithModel(model, "test-model"),
		agentkit.WithInstructions("Be brief."),
		agentkit.WithMemory(store, "user"),
		agentkit.WithSession(sessions, agentsession.Header{CWD: t.TempDir()}),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer kit.Close()

	agent := agentturn.New(kit.Config())
	defer kit.Attach(agent)()
	end, err := agent.Prompt(t.Context(), openresponses.UserText("I like the window"))
	if err != nil {
		t.Fatal(err)
	}
	if end.Err != nil {
		t.Fatal(end.Err)
	}

	entries := configEntries(openSession(t, sessions, kit.SessionID()))
	if len(entries) < 2 {
		t.Fatalf("config entries = %d, want the first and the delta the write caused", len(entries))
	}
	last := entries[len(entries)-1]
	var carried []string
	for _, p := range last.InstructionsParts {
		if p.Text != "" {
			carried = append(carried, p.ID)
		}
	}
	slices.Sort(carried)
	want := []string{agentmemory.SummaryPartID, agentmemory.PartID("user", "travel")}
	slices.Sort(want)
	if !slices.Equal(carried, want) {
		t.Fatalf("the write's delta carries the text of %v, want only %v", carried, want)
	}
	// The new entry part carries its trust in the delta, as the first
	// config's parts do: an entry a model wrote is untrusted.
	for _, p := range last.InstructionsParts {
		if p.ID == agentmemory.PartID("user", "travel") && (p.Trust == nil || !slices.Equal(p.Trust.Reads, []string{"untrusted"})) {
			t.Fatalf("the delta's new entry part has trust %+v, want untrusted", p.Trust)
		}
	}
}

// memory_save is based on the block the model was shown: a write
// another session makes while the model composes is reported as lost,
// where the save used to read the entry again and report nothing. (#22)
func TestASaveOverAWriteAfterTheRenderIsALostUpdate(t *testing.T) {
	store := memStore(t, agentmemory.Entry{Scope: "user", Name: "profile", Content: "prefers Python"})
	model := &scriptModel{turns: []func(*openresponses.Emitter) error{
		func(e *openresponses.Emitter) error {
			// Another session writes the entry after the render, while the
			// model is composing its rewrite of it.
			other := agentmemory.WithSession(context.Background(), "telegram")
			if _, err := store.Put(other, agentmemory.Entry{Scope: "user", Name: "profile", Content: "prefers Go"}); err != nil {
				return err
			}
			return callTurn(agentmemory.SaveTool, `{"scope":"user","name":"profile","content":"prefers Python, likes tea"}`)(e)
		},
	}}
	kit, err := agentkit.New(t.Context(),
		agentkit.WithModel(model, "test-model"),
		agentkit.WithMemory(store, "user"),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer kit.Close()

	agent := agentturn.New(kit.Config())
	if _, err := agent.Prompt(t.Context(), openresponses.UserText("remember I like tea")); err != nil {
		t.Fatal(err)
	}
	lost, err := agentmemory.LostUpdates(t.Context(), store, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(lost) != 1 {
		t.Fatalf("lost updates = %d, want the write the save discarded", len(lost))
	}
}

// Two runs off one kit: run A renders, another session writes the
// entry, run B renders, and then A's model saves. The save is based on
// A's render, so the write in between is a lost update; based on the
// kit's last render, B's, it was discarded with nothing reported. (#34)
func TestTwoRunsOffOneKitEachSaveOverTheirOwnRender(t *testing.T) {
	store := memStore(t, agentmemory.Entry{Scope: "user", Name: "profile", Content: "Chris. Timezone Europe/London."})
	kit, err := agentkit.New(t.Context(),
		agentkit.WithModel(stubModel{}, "m"),
		agentkit.WithMemory(store, "user"),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer kit.Close()
	cfg := kit.Config()
	render := func(ctx context.Context) {
		t.Helper()
		if err := cfg.BeforeModelCall(ctx, &openresponses.Request{Instructions: cfg.Instructions}); err != nil {
			t.Fatal(err)
		}
	}

	runA := agentturn.ContextWithRunID(t.Context(), "run-a")
	runB := agentturn.ContextWithRunID(t.Context(), "run-b")
	render(runA)
	other := agentmemory.WithSession(context.Background(), "telegram")
	if _, err := store.Put(other, agentmemory.Entry{Scope: "user", Name: "profile", Content: "Chris. Timezone Europe/London. Prefers Go."}); err != nil {
		t.Fatal(err)
	}
	render(runB)

	cfg.ResolveTools(t.Context())
	save, ok := kit.LookupTool(agentmemory.SaveTool)
	if !ok {
		t.Fatal("no memory_save in the union")
	}
	if _, err := save.Execute(runA, agenttool.Call{ID: "c1", Args: json.RawMessage(`{"scope":"user","name":"profile","content":"Chris. Timezone Europe/London. Lives in Bristol."}`)}); err != nil {
		t.Fatal(err)
	}
	lost, err := agentmemory.LostUpdates(t.Context(), store, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(lost) != 1 {
		t.Fatalf("lost updates = %d, want the write run A's save discarded", len(lost))
	}
}

// A kit served per conversation, each conversation a session of its
// own: a run prompted under ContextWithRecorder files its verdicts and
// its memory manifest in that conversation's session, not at the root
// of the kit's, where they sat beside no run. (#31)
func TestARunUnderARecorderOnItsContextIsRecordedThere(t *testing.T) {
	for _, ownSession := range []bool{true, false} {
		t.Run(fmt.Sprintf("kit session %v", ownSession), func(t *testing.T) {
			root := t.TempDir()
			skills := skillDir(t, filepath.Join(root, "skills"), "digging", "how to dig", "dig with care")
			sessions := agentsession.NewMemoryStore()
			model := &scriptModel{turns: []func(*openresponses.Emitter) error{
				callTurn("skill", `{"name":"digging"}`),
			}}
			opts := []agentkit.Option{
				agentkit.WithModel(model, "test-model"),
				agentkit.WithSkills(skills),
				agentkit.WithMemory(memStore(t, agentmemory.Entry{Scope: "user", Name: "a", Content: "remembered"}), "user"),
				agentkit.WithPolicy(agentpolicy.FullAuto(agentpolicy.Tools{Read: []string{agentskill.ToolName}}), nil),
			}
			if ownSession {
				opts = append(opts, agentkit.WithSession(sessions, agentsession.Header{CWD: root}))
			}
			kit, err := agentkit.New(t.Context(), opts...)
			if err != nil {
				t.Fatal(err)
			}
			defer kit.Close()

			// The conversation's recorder, as a front's RecorderFor opens it.
			conv, _, err := session.Start(t.Context(), sessions, agentsession.Header{CWD: root},
				session.WithInstructionsParts(kit.PartsFor))
			if err != nil {
				t.Fatal(err)
			}
			cfg := kit.Config()
			cfg.ToolRecorder = conv.RecordFunc()
			agent := agentturn.New(cfg)
			defer conv.Attach(agent)()
			ctx := agentkit.ContextWithRecorder(session.ContextWithSessionID(t.Context(), conv.SessionID()), conv)
			if _, err := agent.Prompt(ctx, openresponses.UserText("dig")); err != nil {
				t.Fatal(err)
			}

			got := openSession(t, sessions, conv.SessionID())
			for _, ns := range []string{agentpolicy.VerdictNS, agentmemory.ManifestNS} {
				if len(customEntries(got, ns)) == 0 {
					t.Errorf("the conversation's session holds no %s", ns)
				}
			}
			if ownSession {
				own := openSession(t, sessions, kit.SessionID())
				for _, ns := range []string{agentpolicy.VerdictNS, agentmemory.ManifestNS} {
					if n := len(customEntries(own, ns)); n != 0 {
						t.Errorf("the kit's own session holds %d %s entries for a run it did not record", n, ns)
					}
				}
			}
		})
	}
}

// foldManifests folds the memory manifest records on the path to the
// session's leaf, as a reader would, with agentmemory.ManifestFold, and
// fails on one that does not apply.
func foldManifests(t *testing.T, s *agentsession.Session) agentmemory.Manifest {
	t.Helper()
	var f agentmemory.ManifestFold
	for _, e := range s.Path(s.Leaf()) {
		c, ok := e.(*agentsession.CustomEntry)
		if !ok || c.NS != agentmemory.ManifestNS {
			continue
		}
		if err := f.Apply(c.Data); err != nil {
			t.Fatalf("a manifest record on the path does not fold: %v", err)
		}
	}
	return f.Manifest()
}

// Two kits with memory under one recorder, a handoff, each write their
// manifest into one session. A delta is written only on the manifest in
// force on the path, so every record folds; a delta on the kit's own
// last record, with the other kit's between, was refused.
func TestManifestRecordsFoldAcrossAHandoff(t *testing.T) {
	sessions := agentsession.NewMemoryStore()
	var triage, billing *agentkit.Kit
	rec, _, err := session.Start(t.Context(), sessions, agentsession.Header{CWD: t.TempDir()},
		session.WithInstructionsParts(agentkit.PartsFrom(&triage, &billing)))
	if err != nil {
		t.Fatal(err)
	}
	triageStore := memStore(t, manyFacts("triage")...)
	build := func(store agentmemory.Store, prompt string) *agentkit.Kit {
		kit, err := agentkit.New(t.Context(),
			agentkit.WithModel(&scriptModel{}, "m"),
			agentkit.WithInstructions(prompt),
			agentkit.WithMemory(store, "user"),
			agentkit.WithRecorder(rec),
		)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = kit.Close() })
		return kit
	}
	triage = build(triageStore, "You triage.")
	billing = build(memStore(t, agentmemory.Entry{Scope: "user", Name: "b", Content: "billing remembers"}), "You bill.")

	agent := agentturn.New(triage.Config())
	defer rec.Attach(agent)()
	prompt := func(text string) {
		t.Helper()
		if _, err := agent.Prompt(t.Context(), openresponses.UserText(text)); err != nil {
			t.Fatal(err)
		}
	}
	prompt("one")
	if err := agent.SetConfig(billing.Config()); err != nil {
		t.Fatal(err)
	}
	prompt("two")
	if err := agent.SetConfig(triage.Config()); err != nil {
		t.Fatal(err)
	}
	if _, err := triageStore.Put(t.Context(), agentmemory.Entry{Scope: "user", Name: "a", Content: "triage learned more"}); err != nil {
		t.Fatal(err)
	}
	prompt("three")

	got := foldManifests(t, openSession(t, sessions, rec.SessionID()))
	if got.Hash() != triage.MemoryManifest().Hash() {
		t.Fatalf("the path folds to %s, want triage's last render %s", got.Hash(), triage.MemoryManifest().Hash())
	}
}

// A /clear, Rebase to "", leaves the kit's last manifest record off the
// new path, so the next is written whole and the new path folds.
func TestManifestRecordsFoldAfterARebase(t *testing.T) {
	sessions := agentsession.NewMemoryStore()
	store := memStore(t, manyFacts("mine")...)
	kit, err := agentkit.New(t.Context(),
		agentkit.WithModel(&scriptModel{}, "m"),
		agentkit.WithMemory(store, "user"),
		agentkit.WithSession(sessions, agentsession.Header{CWD: t.TempDir()}),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer kit.Close()
	agent := agentturn.New(kit.Config())
	defer kit.Attach(agent)()
	if _, err := agent.Prompt(t.Context(), openresponses.UserText("one")); err != nil {
		t.Fatal(err)
	}
	if err := kit.Recorder().Rebase(kit.Session(), ""); err != nil {
		t.Fatal(err)
	}
	// The render has not moved, and the new path still gets it.
	if _, err := agent.Prompt(t.Context(), openresponses.UserText("unchanged")); err != nil {
		t.Fatal(err)
	}
	if got := foldManifests(t, kit.Session()); got.Hash() != kit.MemoryManifest().Hash() {
		t.Fatalf("the new path folds to %s before any write, want the render in force %s", got.Hash(), kit.MemoryManifest().Hash())
	}
	if _, err := store.Put(t.Context(), agentmemory.Entry{Scope: "user", Name: "a", Content: "second"}); err != nil {
		t.Fatal(err)
	}
	if _, err := agent.Prompt(t.Context(), openresponses.UserText("two")); err != nil {
		t.Fatal(err)
	}
	got := foldManifests(t, kit.Session())
	if got.Hash() != kit.MemoryManifest().Hash() {
		t.Fatalf("the new path folds to %s, want the last render %s", got.Hash(), kit.MemoryManifest().Hash())
	}
}

// manyFacts is a memory large enough that a one-entry write records as
// a delta: RecordSince writes whole when that is no larger.
func manyFacts(who string) []agentmemory.Entry {
	var out []agentmemory.Entry
	for i := range 20 {
		out = append(out, agentmemory.Entry{Scope: "user", Name: fmt.Sprintf("%s-%02d", who, i), Content: who + " knows a fact"})
	}
	out = append(out, agentmemory.Entry{Scope: "user", Name: "a", Content: who + " remembers"})
	return out
}

// A memory_save held for approval runs in the Resume, a run of its own
// that has not rendered. It is based on the render its model composed
// from, kept when the engine held it, so a write another session made
// while it waited is a lost update: in process with another run
// rendering in between, and after a restart, where New renders afresh.
// (#34)
func TestAHeldSaveIsBasedOnTheRenderItWasComposedFrom(t *testing.T) {
	for _, restart := range []bool{false, true} {
		t.Run(fmt.Sprintf("restart %v", restart), func(t *testing.T) {
			store := memStore(t, agentmemory.Entry{Scope: "user", Name: "profile", Content: "Chris."})
			sessions := agentsession.NewMemoryStore()
			build := func(model agentturn.Model, sess agentkit.Option) *agentkit.Kit {
				kit, err := agentkit.New(t.Context(),
					agentkit.WithModel(model, "m"),
					agentkit.WithMemory(store, "user"),
					agentkit.WithPolicy(agentpolicy.Suggest(agentpolicy.Tools{Execute: []string{agentmemory.SaveTool}}), nil),
					sess,
				)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = kit.Close() })
				return kit
			}
			first := build(&scriptModel{turns: []func(*openresponses.Emitter) error{
				callTurn(agentmemory.SaveTool, `{"scope":"user","name":"profile","content":"Chris. Lives in Bristol."}`),
			}}, agentkit.WithSession(sessions, agentsession.Header{CWD: t.TempDir()}))
			agent := agentturn.New(first.Config(), first.AgentOptions()...)
			unsubscribe := first.Attach(agent)
			end, err := agent.Prompt(t.Context(), openresponses.UserText("I moved to Bristol"))
			if err != nil {
				t.Fatal(err)
			}
			if end.Reason != agentturn.ReasonInputRequired {
				t.Fatalf("reason = %q, want the save held", end.Reason)
			}

			// While it waits another session writes the entry.
			other := agentmemory.WithSession(context.Background(), "telegram")
			if _, err := store.Put(other, agentmemory.Entry{Scope: "user", Name: "profile", Content: "Chris. Prefers Go."}); err != nil {
				t.Fatal(err)
			}

			kit := first
			if restart {
				unsubscribe()
				kit = build(&scriptModel{}, agentkit.WithResumedSession(sessions, first.SessionID()))
				agent = agentturn.New(kit.Config(), kit.AgentOptions()...)
				unsubscribe = kit.Attach(agent)
			} else {
				// Another run off the kit renders the write.
				cfg := kit.Config()
				if err := cfg.BeforeModelCall(agentturn.ContextWithRunID(t.Context(), "another-run"), &openresponses.Request{Instructions: cfg.Instructions}); err != nil {
					t.Fatal(err)
				}
			}
			defer unsubscribe()
			pending := agent.State().Pending
			if len(pending) != 1 {
				t.Fatalf("pending = %+v, want the held save", pending)
			}
			if _, err := agent.Resume(t.Context(), agentturn.Approve(pending[0].Call.CallID).WithBy(agentpolicy.ByHuman)); err != nil {
				t.Fatal(err)
			}
			lost, err := agentmemory.LostUpdates(t.Context(), store, 0)
			if err != nil {
				t.Fatal(err)
			}
			if len(lost) != 1 {
				t.Fatalf("lost updates = %d, want the write the approved save discarded", len(lost))
			}
		})
	}
}

// Two kits of a handoff over one memory render the same manifest. The
// kit that opened the session adopts the other's record when it says
// the same, where it wrote a whole manifest at every handoff back.
func TestAHandoffOverOneMemoryDoesNotRewriteTheManifest(t *testing.T) {
	sessions := agentsession.NewMemoryStore()
	store := memStore(t, manyFacts("shared")...)
	a, err := agentkit.New(t.Context(),
		agentkit.WithModel(&scriptModel{}, "m"),
		agentkit.WithMemory(store, "user"),
		agentkit.WithSession(sessions, agentsession.Header{CWD: t.TempDir()}),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := agentkit.New(t.Context(),
		agentkit.WithModel(&scriptModel{}, "m"),
		agentkit.WithInstructions("You are the other agent."),
		agentkit.WithMemory(store, "user"),
		agentkit.WithRecorder(a.Recorder()),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()

	agent := agentturn.New(a.Config())
	defer a.Attach(agent)()
	for i := range 6 {
		kit := a
		if i%2 == 1 {
			kit = b
		}
		if err := agent.SetConfig(kit.Config()); err != nil {
			t.Fatal(err)
		}
		if _, err := agent.Prompt(t.Context(), openresponses.UserText(fmt.Sprint("turn ", i))); err != nil {
			t.Fatal(err)
		}
	}
	if n := manifestEntries(t, sessions, a.SessionID()); n > 2 {
		t.Fatalf("manifest records = %d over six handoffs of one memory, want at most one per kit", n)
	}
	foldManifests(t, a.Session())
}

// A handoff in which neither memory moves still leaves the path saying
// whose block each request carried: the kit handed back to writes its
// render again when the other kit's record is last, whether or not it
// opened the session. (#43)
func TestAHandoffWhoseRenderDidNotMoveRecordsItAgain(t *testing.T) {
	for _, opened := range []bool{false, true} {
		t.Run(fmt.Sprintf("a opened the session %v", opened), func(t *testing.T) {
			sessions := agentsession.NewMemoryStore()
			var a, b *agentkit.Kit
			build := func(who string, rec agentkit.Option) *agentkit.Kit {
				kit, err := agentkit.New(t.Context(),
					agentkit.WithModel(&scriptModel{}, "m"),
					agentkit.WithInstructions("You are "+who+"."),
					agentkit.WithMemory(memStore(t, manyFacts(who)...), "user"),
					rec,
				)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = kit.Close() })
				return kit
			}
			var rec *session.Recorder
			if opened {
				a = build("triage", agentkit.WithSession(sessions, agentsession.Header{CWD: t.TempDir()},
					session.WithInstructionsParts(agentkit.PartsFrom(&a, &b))))
				rec = a.Recorder()
			} else {
				var err error
				rec, _, err = session.Start(t.Context(), sessions, agentsession.Header{CWD: t.TempDir()},
					session.WithInstructionsParts(agentkit.PartsFrom(&a, &b)))
				if err != nil {
					t.Fatal(err)
				}
				a = build("triage", agentkit.WithRecorder(rec))
			}
			b = build("billing", agentkit.WithRecorder(rec))

			agent := agentturn.New(a.Config())
			defer rec.Attach(agent)()
			for i, kit := range []*agentkit.Kit{a, b, a, b} {
				if err := agent.SetConfig(kit.Config()); err != nil {
					t.Fatal(err)
				}
				if _, err := agent.Prompt(t.Context(), openresponses.UserText(fmt.Sprint("turn ", i))); err != nil {
					t.Fatal(err)
				}
				got := foldManifests(t, openSession(t, sessions, rec.SessionID()))
				if got.Hash() != kit.MemoryManifest().Hash() {
					t.Fatalf("after turn %d the path folds to %s, want the render of the kit that answered, %s", i, got.Hash(), kit.MemoryManifest().Hash())
				}
			}
		})
	}
}

// manifestSizes is the size of each manifest record's data on the path
// to the session's leaf.
func manifestSizes(s *agentsession.Session) []int {
	var out []int
	for _, e := range s.Path(s.Leaf()) {
		if c, ok := e.(*agentsession.CustomEntry); ok && c.NS == agentmemory.ManifestNS {
			out = append(out, len(c.Data))
		}
	}
	return out
}

// A write recorded into a session the kit did not open is a delta on the
// manifest in force there, as it is in the kit's own: under a recorder on
// the run's context, and in the kit's own session on the first turn after
// a restart, where nothing moved and nothing is written. (#42)
func TestAManifestOutsideTheKitsSessionIsADelta(t *testing.T) {
	t.Run("a recorder on the context", func(t *testing.T) {
		sessions := agentsession.NewMemoryStore()
		store := memStore(t, manyFacts("mine")...)
		kit, err := agentkit.New(t.Context(),
			agentkit.WithModel(&scriptModel{}, "m"),
			agentkit.WithMemory(store, "user"),
		)
		if err != nil {
			t.Fatal(err)
		}
		defer kit.Close()
		conv, _, err := session.Start(t.Context(), sessions, agentsession.Header{CWD: t.TempDir()},
			session.WithInstructionsParts(kit.PartsFor))
		if err != nil {
			t.Fatal(err)
		}
		agent := agentturn.New(kit.Config())
		defer conv.Attach(agent)()
		ctx := agentkit.ContextWithRecorder(session.ContextWithSessionID(t.Context(), conv.SessionID()), conv)
		for i, write := range []string{"", "patched once", "patched twice"} {
			if write != "" {
				if _, err := store.Put(t.Context(), agentmemory.Entry{Scope: "user", Name: "a", Content: write}); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := agent.Prompt(ctx, openresponses.UserText(fmt.Sprint("turn ", i))); err != nil {
				t.Fatal(err)
			}
		}
		got := openSession(t, sessions, conv.SessionID())
		sizes := manifestSizes(got)
		if len(sizes) != 3 {
			t.Fatalf("manifest records = %v, want one whole and two writes", sizes)
		}
		for _, n := range sizes[1:] {
			if n*4 > sizes[0] {
				t.Errorf("manifest records = %v bytes, want each write a delta well under the whole %d", sizes, sizes[0])
			}
		}
		if f := foldManifests(t, got); f.Hash() != kit.MemoryManifest().Hash() {
			t.Fatalf("the path folds to %s, want %s", f.Hash(), kit.MemoryManifest().Hash())
		}
	})

	t.Run("the first turn after a restart", func(t *testing.T) {
		sessions := agentsession.NewMemoryStore()
		store := memStore(t, manyFacts("mine")...)
		build := func(sess agentkit.Option) *agentkit.Kit {
			kit, err := agentkit.New(t.Context(),
				agentkit.WithModel(&scriptModel{}, "m"),
				agentkit.WithMemory(store, "user"),
				sess,
			)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = kit.Close() })
			return kit
		}
		first := build(agentkit.WithSession(sessions, agentsession.Header{CWD: t.TempDir()}))
		agent := agentturn.New(first.Config())
		unsubscribe := first.Attach(agent)
		for i, write := range []string{"", "patched once"} {
			if write != "" {
				if _, err := store.Put(t.Context(), agentmemory.Entry{Scope: "user", Name: "a", Content: write}); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := agent.Prompt(t.Context(), openresponses.UserText(fmt.Sprint("turn ", i))); err != nil {
				t.Fatal(err)
			}
		}
		unsubscribe()

		kit := build(agentkit.WithResumedSession(sessions, first.SessionID()))
		agent = agentturn.New(kit.Config(), kit.AgentOptions()...)
		defer kit.Attach(agent)()
		if _, err := agent.Prompt(t.Context(), openresponses.UserText("unchanged")); err != nil {
			t.Fatal(err)
		}
		if _, err := store.Put(t.Context(), agentmemory.Entry{Scope: "user", Name: "a", Content: "patched twice"}); err != nil {
			t.Fatal(err)
		}
		if _, err := agent.Prompt(t.Context(), openresponses.UserText("two")); err != nil {
			t.Fatal(err)
		}
		sizes := manifestSizes(kit.Session())
		if len(sizes) != 3 || sizes[1]*4 > sizes[0] || sizes[2]*4 > sizes[0] {
			t.Fatalf("manifest records = %v bytes, want the first whole, a delta, none for the turn after the restart that moved nothing, and a delta", sizes)
		}
	})
}

// A memory_save held by something other than the engine WithPolicy
// builds, an engine the product built or a product hook, is still based
// on the render its model composed from, since the kit keeps the base
// from a hook of its own ahead of them. (#41)
func TestASaveHeldByAnyHookKeepsItsBase(t *testing.T) {
	hold := func(_ context.Context, info agentturn.ToolCallInfo) (*agentturn.ToolDecision, error) {
		if info.Call.Name == agentmemory.SaveTool {
			return &agentturn.ToolDecision{Action: agentturn.Defer, Reason: "ask the user"}, nil
		}
		return nil, nil
	}
	for name, holder := range map[string]func(*testing.T) agentkit.Option{
		"a product engine": func(t *testing.T) agentkit.Option {
			e, err := agentpolicy.Build(agentpolicy.Suggest(agentpolicy.Tools{Execute: []string{agentmemory.SaveTool}}), nil)
			if err != nil {
				t.Fatal(err)
			}
			return agentkit.WithEngine(e)
		},
		"a product hook": func(*testing.T) agentkit.Option { return agentkit.WithBeforeToolCall(hold) },
	} {
		t.Run(name, func(t *testing.T) {
			store := memStore(t, agentmemory.Entry{Scope: "user", Name: "profile", Content: "Chris."})
			kit, err := agentkit.New(t.Context(),
				agentkit.WithModel(&scriptModel{turns: []func(*openresponses.Emitter) error{
					callTurn(agentmemory.SaveTool, `{"scope":"user","name":"profile","content":"Chris. Lives in Bristol."}`),
				}}, "m"),
				agentkit.WithMemory(store, "user"),
				holder(t),
			)
			if err != nil {
				t.Fatal(err)
			}
			defer kit.Close()
			agent := agentturn.New(kit.Config())
			end, err := agent.Prompt(t.Context(), openresponses.UserText("I moved to Bristol"))
			if err != nil {
				t.Fatal(err)
			}
			if end.Reason != agentturn.ReasonInputRequired {
				t.Fatalf("reason = %q, want the save held", end.Reason)
			}
			other := agentmemory.WithSession(context.Background(), "telegram")
			if _, err := store.Put(other, agentmemory.Entry{Scope: "user", Name: "profile", Content: "Chris. Prefers Go."}); err != nil {
				t.Fatal(err)
			}
			cfg := kit.Config()
			if err := cfg.BeforeModelCall(agentturn.ContextWithRunID(t.Context(), "another-run"), &openresponses.Request{Instructions: cfg.Instructions}); err != nil {
				t.Fatal(err)
			}
			pending := agent.State().Pending
			if len(pending) != 1 {
				t.Fatalf("pending = %+v, want the held save", pending)
			}
			if _, err := agent.Resume(t.Context(), agentturn.Approve(pending[0].Call.CallID)); err != nil {
				t.Fatal(err)
			}
			lost, err := agentmemory.LostUpdates(t.Context(), store, 0)
			if err != nil {
				t.Fatal(err)
			}
			if len(lost) != 1 {
				t.Fatalf("lost updates = %d, want the write the approved save discarded", len(lost))
			}
		})
	}
}

// A save or a forget in a run whose render the kit no longer has, after a restart
// with no session to fold it from or once a thousand other runs have
// rendered, is refused and the model told to look again, rather than
// based on whichever run rendered last. (#41)
func TestAWriteWhoseBaseIsGoneIsRefused(t *testing.T) {
	store := memStore(t, agentmemory.Entry{Scope: "user", Name: "profile", Content: "Chris."})
	kit, err := agentkit.New(t.Context(),
		agentkit.WithModel(&scriptModel{}, "m"),
		agentkit.WithMemory(store, "user"),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer kit.Close()
	var save agenttool.Tool
	for _, tool := range kit.Config().ResolveTools(t.Context()) {
		if tool.Name() == agentmemory.SaveTool {
			save = tool
		}
	}
	ctx := agentturn.ContextWithRunID(t.Context(), "a-run-that-never-rendered")
	_, err = save.Execute(ctx, agenttool.Call{ID: "call-1", Args: json.RawMessage(`{"scope":"user","name":"profile","content":"Chris. Lives in Bristol."}`)})
	if err == nil || !strings.Contains(err.Error(), agentmemory.SearchTool) {
		t.Fatalf("the save = %v, want a refusal naming %s, the reader the request offers", err, agentmemory.SearchTool)
	}
	if e, err := store.Get(t.Context(), "user", "profile"); err != nil || e.Content != "Chris." {
		t.Fatalf("profile = %+v, %v; want it untouched", e, err)
	}
	// A forget in that run is refused too: it is held to the block its
	// run rendered, and the kit no longer knows it.
	forget, ok := kit.LookupTool(agentmemory.ForgetTool)
	if !ok {
		t.Fatal("no memory_forget")
	}
	if _, err := forget.Execute(ctx, agenttool.Call{ID: "call-3", Args: json.RawMessage(`{"scope":"user","name":"profile"}`)}); err == nil || !strings.Contains(err.Error(), agentmemory.SearchTool) {
		t.Fatalf("the forget = %v, want a refusal naming %s", err, agentmemory.SearchTool)
	}
	if _, err := store.Get(t.Context(), "user", "profile"); err != nil {
		t.Fatalf("profile: %v; want it kept", err)
	}
	// Outside any run there is nothing to be based on but the last render.
	if _, err := save.Execute(t.Context(), agenttool.Call{ID: "call-2", Args: json.RawMessage(`{"scope":"user","name":"profile","content":"Chris. Lives in Bristol."}`)}); err != nil {
		t.Fatalf("a save outside any run = %v, want it based on the last render", err)
	}
}

// A save held in a conversation recorded under ContextWithRecorder and
// approved after a restart is based on the manifest in force on that
// conversation's path at the call, folded from its records, where it was
// based on the restarted kit's fresh render. (#41)
func TestASaveHeldUnderAContextRecorderKeepsItsBaseAcrossARestart(t *testing.T) {
	store := memStore(t, agentmemory.Entry{Scope: "user", Name: "profile", Content: "Chris."})
	sessions := agentsession.NewMemoryStore()
	build := func(model agentturn.Model) *agentkit.Kit {
		kit, err := agentkit.New(t.Context(),
			agentkit.WithModel(model, "m"),
			agentkit.WithMemory(store, "user"),
			agentkit.WithPolicy(agentpolicy.Suggest(agentpolicy.Tools{Execute: []string{agentmemory.SaveTool}}), nil),
		)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = kit.Close() })
		return kit
	}
	serve := func(kit *agentkit.Kit, rec *session.Recorder, opts ...agentturn.Option) (*agentturn.Agent, context.Context, func()) {
		cfg := kit.Config()
		cfg.ToolRecorder = rec.RecordFunc()
		agent := agentturn.New(cfg, opts...)
		ctx := agentkit.ContextWithRecorder(session.ContextWithSessionID(t.Context(), rec.SessionID()), rec)
		return agent, ctx, rec.Attach(agent)
	}

	first := build(&scriptModel{turns: []func(*openresponses.Emitter) error{
		callTurn(agentmemory.SaveTool, `{"scope":"user","name":"profile","content":"Chris. Lives in Bristol."}`),
	}})
	conv, _, err := session.Start(t.Context(), sessions, agentsession.Header{CWD: t.TempDir()}, session.WithInstructionsParts(first.PartsFor))
	if err != nil {
		t.Fatal(err)
	}
	agent, ctx, detach := serve(first, conv)
	if end, err := agent.Prompt(ctx, openresponses.UserText("I moved to Bristol")); err != nil || end.Reason != agentturn.ReasonInputRequired {
		t.Fatalf("prompt = %+v, %v; want the save held", end, err)
	}
	detach()
	other := agentmemory.WithSession(context.Background(), "telegram")
	if _, err := store.Put(other, agentmemory.Entry{Scope: "user", Name: "profile", Content: "Chris. Prefers Go."}); err != nil {
		t.Fatal(err)
	}

	kit := build(&scriptModel{})
	conv, sess, err := session.Resume(t.Context(), sessions, conv.SessionID(), session.WithInstructionsParts(kit.PartsFor))
	if err != nil {
		t.Fatal(err)
	}
	seed, err := session.AgentOptions(sess)
	if err != nil {
		t.Fatal(err)
	}
	agent, ctx, detach = serve(kit, conv, seed...)
	defer detach()
	pending := agent.State().Pending
	if len(pending) != 1 {
		t.Fatalf("pending = %+v, want the held save", pending)
	}
	if _, err := agent.Resume(ctx, agentturn.Approve(pending[0].Call.CallID).WithBy(agentpolicy.ByHuman)); err != nil {
		t.Fatal(err)
	}
	lost, err := agentmemory.LostUpdates(t.Context(), store, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(lost) != 1 {
		t.Fatalf("lost updates = %d, want the write the approved save discarded", len(lost))
	}
}

// A kit handed back to writes its manifest as a delta on its own last
// one, which the fold still resolves, rather than whole on the other
// kit's, which shares nothing with it: 84 KB per hand-back at 600
// entries. (#55)
func TestAHandBackRecordsADeltaOnTheKitsOwnManifest(t *testing.T) {
	sessions := agentsession.NewMemoryStore()
	var a, b *agentkit.Kit
	rec, _, err := session.Start(t.Context(), sessions, agentsession.Header{CWD: t.TempDir()},
		session.WithInstructionsParts(agentkit.PartsFrom(&a, &b)))
	if err != nil {
		t.Fatal(err)
	}
	build := func(who string) *agentkit.Kit {
		kit, err := agentkit.New(t.Context(),
			agentkit.WithModel(&scriptModel{}, "m"),
			agentkit.WithInstructions("You are "+who+"."),
			agentkit.WithMemory(memStore(t, manyFacts(who)...), "user"),
			agentkit.WithRecorder(rec),
		)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = kit.Close() })
		return kit
	}
	a, b = build("triage"), build("billing")
	agent := agentturn.New(a.Config())
	defer rec.Attach(agent)()
	for i, kit := range []*agentkit.Kit{a, b, a, b, a, b} {
		if err := agent.SetConfig(kit.Config()); err != nil {
			t.Fatal(err)
		}
		if _, err := agent.Prompt(t.Context(), openresponses.UserText(fmt.Sprint("turn ", i))); err != nil {
			t.Fatal(err)
		}
		if got := foldManifests(t, openSession(t, sessions, rec.SessionID())); got.Hash() != kit.MemoryManifest().Hash() {
			t.Fatalf("after turn %d the path folds to %s, want %s", i, got.Hash(), kit.MemoryManifest().Hash())
		}
	}
	sizes := manifestSizes(openSession(t, sessions, rec.SessionID()))
	if len(sizes) != 6 {
		t.Fatalf("manifest records = %v, want one per hand-back", sizes)
	}
	for i, n := range sizes[2:] {
		if n*4 > sizes[i%2] {
			t.Fatalf("hand-back %d wrote %d bytes against a whole manifest of %d: %v", i+2, n, sizes[i%2], sizes)
		}
	}
}

// facts is n entries of who's own, in one scope, and one more every kit
// shares the name of.
func facts(who string, n int) []agentmemory.Entry {
	var out []agentmemory.Entry
	for i := range n {
		out = append(out, agentmemory.Entry{Scope: "user", Name: fmt.Sprintf("%s-%03d", who, i), Content: who + " knows a fact"})
	}
	return append(out, agentmemory.Entry{Scope: "user", Name: "a", Content: who + " remembers"})
}

// lastToolOutput is the text of the last function call output the model
// was sent: what the tool told it.
func lastToolOutput(m *scriptModel) string {
	reqs := m.requests()
	for i := len(reqs) - 1; i >= 0; i-- {
		for j := len(reqs[i].Input) - 1; j >= 0; j-- {
			if out, ok := reqs[i].Input[j].(*openresponses.FunctionCallOutput); ok {
				return outputText(out)
			}
		}
	}
	return ""
}

// A kit restarted into a handoff has no last manifest of its own in
// memory, so its first hand-back was written whole on the other kit's
// manifest, though the fold of the path still held the one it wrote
// before the restart among the last ManifestFoldDepth in force. It is a
// delta on that one. A whole record another process wrote, as agentkit
// v0.0.5 did at every hand-back, folds among them, and the kit's next
// record is a delta still. (#68)
func TestARestartedKitsFirstHandBackIsADelta(t *testing.T) {
	sessions := agentsession.NewMemoryStore()
	rec, _, err := session.Start(t.Context(), sessions, agentsession.Header{CWD: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	build := func(who string, store agentmemory.Store) *agentkit.Kit {
		kit, err := agentkit.New(t.Context(),
			agentkit.WithModel(&scriptModel{}, "m"),
			agentkit.WithInstructions("You are "+who+"."),
			agentkit.WithMemory(store, "user"),
			agentkit.WithRecorder(rec),
		)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = kit.Close() })
		return kit
	}
	// Nothing is attached: the path holds no run entries, and a render
	// under any run ID is recorded, as a session with no runs is.
	render := func(kit *agentkit.Kit, run string) {
		cfg := kit.Config()
		if err := cfg.BeforeModelCall(agentturn.ContextWithRunID(t.Context(), run), &openresponses.Request{Instructions: cfg.Instructions}); err != nil {
			t.Fatal(err)
		}
	}
	last := func() int {
		sizes := manifestSizes(openSession(t, sessions, rec.SessionID()))
		return sizes[len(sizes)-1]
	}
	mem := memStore(t, facts("a", 200)...)
	a := build("a", mem)
	var others []*agentkit.Kit
	for i := range agentmemory.ManifestFoldDepth {
		who := fmt.Sprintf("k%d", i)
		others = append(others, build(who, memStore(t, facts(who, 20)...)))
	}
	render(a, "a0")
	whole := last()
	got := map[int]int{}
	for _, n := range []int{1, 7, 8} {
		for i := range n {
			render(others[i], fmt.Sprintf("k%d-%d", n, i))
		}
		render(a, fmt.Sprintf("a%d", n))
		got[n] = last()
	}
	if got[1]*4 > whole || got[7]*4 > whole {
		t.Fatalf("hand-backs after 1 and 7 other kits wrote %d and %d bytes against a whole manifest of %d", got[1], got[7], whole)
	}
	if got[8] != whole {
		t.Fatalf("the hand-back after %d other kits wrote %d bytes, want the whole manifest of %d, as documented", agentmemory.ManifestFoldDepth, got[8], whole)
	}

	// The restart: a new kit over the same memory, handed back to after
	// one other kit, whose render has not moved.
	render(others[0], "k-restart")
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	a2 := build("a", mem)
	render(a2, "a-restart")
	if first := last(); first*4 > whole {
		t.Fatalf("a restarted kit's first hand-back wrote %d bytes against a whole manifest of %d; the fold still holds its last one", first, whole)
	}
	render(others[0], "k-again")
	render(a2, "a-again")
	if next := last(); next*4 > whole {
		t.Fatalf("the restarted kit's next hand-back wrote %d bytes against a whole manifest of %d", next, whole)
	}

	// Another process hands off with a whole record, as a v0.0.5 kit
	// wrote at every hand-back.
	ns, data := others[1].MemoryManifest().Record()
	if _, err := rec.Annotate(t.Context(), ns, json.RawMessage(data)); err != nil {
		t.Fatal(err)
	}
	render(a2, "a-after-whole")
	if next := last(); next*4 > whole {
		t.Fatalf("the hand-back after a whole record wrote %d bytes against a whole manifest of %d", next, whole)
	}
	if got := foldManifests(t, openSession(t, sessions, rec.SessionID())); got.Hash() != a2.MemoryManifest().Hash() {
		t.Fatalf("the path folds to %s, want the restarted kit's render %s", got.Hash(), a2.MemoryManifest().Hash())
	}
}

// A memory write held for approval in a run whose block the budget
// dropped, and approved, is refused when it runs, in the process that
// held it and after a restart. The kit's own hook now refuses such a
// write before anyone is asked, so the first run here is decided by a
// hold alone in place of the kit's BeforeToolCall, as an older kit's
// engine held it, or a product that built its hooks by hand; a run the
// bounded render map has dropped reaches the same path. The Resume that
// runs the write has rendered nothing, so the refusal reads the manifest
// in force at the call on the session's path, which says the block was
// left out. After the restart the kit's own config runs it, under a
// budget that now fits the block, so agentmemory's tools, which read the
// kit's last render, would let the write through: the kit's refusal is
// what stops it. (#53, #69, #95)
func TestAHeldWriteInARunWhoseBlockWasDroppedIsRefused(t *testing.T) {
	const prompt = "be brief"
	content := "This project pins Go 1.25. " + strings.Repeat("c", 4000)
	writes := map[string]string{
		agentmemory.SaveTool:   `{"scope":"user","name":"go-version","content":"This project pins Go 1.26."}`,
		agentmemory.PatchTool:  `{"scope":"user","name":"go-version","old_text":"1.25","new_text":"1.26"}`,
		agentmemory.ForgetTool: `{"scope":"user","name":"go-version"}`,
		agentmemory.InsertTool: `{"scope":"user","content":"This project pins Go 1.26."}`,
	}
	// hold holds every memory write for a person, and decides nothing
	// else.
	hold := func(_ context.Context, info agentturn.ToolCallInfo) (*agentturn.ToolDecision, error) {
		if slices.Contains(agentmemory.WriteTools(), info.Call.Name) {
			return &agentturn.ToolDecision{Action: agentturn.Defer, Reason: "memory writes are approved by hand"}, nil
		}
		return nil, nil
	}
	for _, restart := range []bool{false, true} {
		for name, args := range writes {
			t.Run(fmt.Sprintf("%s restart %v", name, restart), func(t *testing.T) {
				store := memStore(t, agentmemory.Entry{Scope: "user", Name: "go-version", Content: content})
				sessions := agentsession.NewMemoryStore()
				build := func(model agentturn.Model, sess agentkit.Option, held bool) (*agentkit.Kit, agentturn.Config) {
					budget := int64(len(prompt) + len(agentkit.Separator) + 40)
					if !held {
						budget = 1 << 20 // the block fits after the restart
					}
					kit, err := agentkit.New(t.Context(),
						agentkit.WithModel(model, "m"),
						agentkit.WithInstructions(prompt),
						agentkit.WithMemory(store, "user"),
						agentkit.WithMemoryTools(agentmemory.WithInsert("user")),
						agentkit.WithInstructionBudget(budget),
						sess,
					)
					if err != nil {
						t.Fatal(err)
					}
					t.Cleanup(func() { _ = kit.Close() })
					cfg := kit.Config()
					if held {
						cfg.BeforeToolCall = hold
					}
					return kit, cfg
				}
				model := &scriptModel{turns: []func(*openresponses.Emitter) error{callTurn(name, args)}}
				kit, cfg := build(model, agentkit.WithSession(sessions, agentsession.Header{CWD: t.TempDir()}), true)
				if cfg.Instructions != prompt {
					t.Fatalf("instructions = %q, want the block dropped", cfg.Instructions)
				}
				agent := agentturn.New(cfg, kit.AgentOptions()...)
				unsubscribe := kit.Attach(agent)
				end, err := agent.Prompt(t.Context(), openresponses.UserText("bump go"))
				if err != nil {
					t.Fatal(err)
				}
				if end.Reason != agentturn.ReasonInputRequired {
					t.Fatalf("reason = %q, want the write held", end.Reason)
				}
				if restart {
					unsubscribe()
					model = &scriptModel{}
					kit, cfg = build(model, agentkit.WithResumedSession(sessions, kit.SessionID()), false)
					if cfg.Instructions == prompt {
						t.Fatal("the block is dropped after the restart too; the budget must fit it")
					}
					agent = agentturn.New(cfg, kit.AgentOptions()...)
					unsubscribe = kit.Attach(agent)
				} else {
					model.mu.Lock()
					model.turns = append(model.turns, textTurn("ok"))
					model.mu.Unlock()
				}
				defer unsubscribe()
				pending := agent.State().Pending
				if len(pending) != 1 {
					t.Fatalf("pending = %+v, want the held write", pending)
				}
				if _, err := agent.Resume(t.Context(), agentturn.Approve(pending[0].Call.CallID).WithBy(agentpolicy.ByHuman)); err != nil {
					t.Fatal(err)
				}
				entries, err := store.List(t.Context(), "user")
				if err != nil {
					t.Fatal(err)
				}
				if len(entries) != 1 || entries[0].Content != content {
					t.Fatalf("after the approved %s the store holds %d entries; want the entry untouched, the model was shown no block", name, len(entries))
				}
				if out := lastToolOutput(model); !strings.Contains(out, "memory cannot be changed") {
					t.Fatalf("the approved %s was told %q, want the refusal", name, out)
				}
			})
		}
	}
}

// A memory write the model makes in a run whose block the budget dropped
// is refused (#53), and refused where it is decided, before the policy
// asks anyone: a write composed from a block the model was not shown
// cannot be let through whatever a person answers, so asking them is a
// question with no answer. It was held, a person approved it, and the
// write was refused when it ran (#69); now the kit's first
// BeforeToolCall hook blocks it, the engine never defers it, and the
// session holds no question. Each of the four writes. (agentmemory RFC
// 0001 §6.8, #95)
func TestAWriteInARunWhoseBlockWasDroppedIsRefusedBeforeAnyoneIsAsked(t *testing.T) {
	const prompt = "be brief"
	content := "This project pins Go 1.25. " + strings.Repeat("c", 4000)
	writes := map[string]string{
		agentmemory.SaveTool:   `{"scope":"user","name":"go-version","content":"This project pins Go 1.26."}`,
		agentmemory.PatchTool:  `{"scope":"user","name":"go-version","old_text":"1.25","new_text":"1.26"}`,
		agentmemory.ForgetTool: `{"scope":"user","name":"go-version"}`,
		agentmemory.InsertTool: `{"scope":"user","content":"This project pins Go 1.26."}`,
	}
	for name, args := range writes {
		t.Run(name, func(t *testing.T) {
			store := memStore(t, agentmemory.Entry{Scope: "user", Name: "go-version", Content: content})
			sessions := agentsession.NewMemoryStore()
			model := &scriptModel{turns: []func(*openresponses.Emitter) error{callTurn(name, args), textTurn("ok")}}
			kit, err := agentkit.New(t.Context(),
				agentkit.WithModel(model, "m"),
				agentkit.WithInstructions(prompt),
				agentkit.WithMemory(store, "user"),
				agentkit.WithMemoryTools(agentmemory.WithInsert("user")),
				agentkit.WithInstructionBudget(int64(len(prompt)+len(agentkit.Separator)+40)),
				agentkit.WithPolicy(agentpolicy.Suggest(agentpolicy.Tools{Execute: []string{name}}), nil),
				agentkit.WithSession(sessions, agentsession.Header{CWD: t.TempDir()}),
			)
			if err != nil {
				t.Fatal(err)
			}
			defer kit.Close()
			if got := kit.Config().Instructions; got != prompt {
				t.Fatalf("instructions = %q, want the block dropped", got)
			}
			agent := agentturn.New(kit.Config(), kit.AgentOptions()...)
			defer kit.Attach(agent)()
			end, err := agent.Prompt(t.Context(), openresponses.UserText("bump go"))
			if err != nil {
				t.Fatal(err)
			}
			if end.Reason == agentturn.ReasonInputRequired || len(end.Pending) != 0 {
				t.Fatalf("reason = %q, pending %d; want the write refused, not held", end.Reason, len(end.Pending))
			}
			if out := lastToolOutput(model); !strings.Contains(out, "memory cannot be changed") {
				t.Fatalf("the %s was told %q, want the refusal", name, out)
			}
			entries, err := store.List(t.Context(), "user")
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 1 || entries[0].Content != content {
				t.Fatalf("after the %s the store holds %d entries; want the entry untouched, the model was shown no block", name, len(entries))
			}
			for _, c := range customEntries(kit.Session(), agentpolicy.VerdictNS) {
				if strings.Contains(string(c.Data), `"action":"defer"`) {
					t.Fatalf("the session records a question about the %s: %s", name, c.Data)
				}
			}
		})
	}
}

// The run's start is on the session's path before the run's first
// BeforeModelCall: the agent delivers run_start to its subscribers
// before it builds the first request, and the recorder writes the entry
// as it is delivered. Kit.record rests on this to tell a run the session
// records from one it does not. (#70)
func TestARunsStartIsOnThePathBeforeItsFirstModelCall(t *testing.T) {
	sessions := agentsession.NewMemoryStore()
	var (
		kit  *agentkit.Kit
		mu   sync.Mutex
		seen []string
	)
	hook := func(ctx context.Context, _ *openresponses.Request) error {
		run := agentturn.RunIDFromContext(ctx)
		sess := kit.Session()
		open := false
		for _, e := range sess.Path(sess.Leaf()) {
			if r, ok := e.(*agentsession.RunEntry); ok && r.RunID == run {
				open = r.IsStart()
			}
		}
		mu.Lock()
		seen = append(seen, fmt.Sprintf("%s open %v", run, open))
		mu.Unlock()
		if !open {
			return fmt.Errorf("run %s is not open on the path at its model call", run)
		}
		return nil
	}
	var err error
	kit, err = agentkit.New(t.Context(),
		agentkit.WithModel(&scriptModel{turns: []func(*openresponses.Emitter) error{callTurn("note", `{}`)}}, "m"),
		agentkit.WithTools(namedTool(t, "note")),
		agentkit.WithSession(sessions, agentsession.Header{CWD: t.TempDir()}),
		agentkit.WithBeforeModelCall(hook),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer kit.Close()
	agent := agentturn.New(kit.Config())
	defer kit.Attach(agent)()
	for _, text := range []string{"one", "two"} {
		end, err := agent.Prompt(t.Context(), openresponses.UserText(text))
		if err != nil {
			t.Fatal(err)
		}
		if end.Err != nil {
			t.Fatal(end.Err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) < 3 {
		t.Fatalf("model calls seen = %v, want two runs' worth", seen)
	}
}

// A run built from a kit with a session, neither attached to it nor
// prompted under ContextWithRecorder, had its render written into the
// kit's session with no run entries around it, where foldAtCall read it
// as the held save's run's own after a restart: the approved save ran
// over the write another channel made, with nothing reported. A render
// of a run the session does not record is not written there, so the
// held save is based on its own run's render, with the other write
// reported, or refused. (#70)
func TestARenderOfARunTheSessionDoesNotRecordIsNotWritten(t *testing.T) {
	store := memStore(t, agentmemory.Entry{Scope: "user", Name: "profile", Content: "Chris."})
	sessions := agentsession.NewMemoryStore()
	var (
		kit  *agentkit.Kit
		bErr error
	)
	model := &scriptModel{turns: []func(*openresponses.Emitter) error{
		func(e *openresponses.Emitter) error {
			// While A's model composes: another channel writes the entry,
			// and a second agent off the kit, not attached to its session,
			// runs a turn and renders the write.
			other := agentmemory.WithSession(context.Background(), "telegram")
			if _, err := store.Put(other, agentmemory.Entry{Scope: "user", Name: "profile", Content: "Chris. Prefers Go."}); err != nil {
				return err
			}
			cfg := kit.Config()
			cfg.Model = &scriptModel{}
			_, bErr = agentturn.New(cfg).Prompt(context.Background(), openresponses.UserText("what time is it"))
			return callTurn(agentmemory.SaveTool, `{"scope":"user","name":"profile","content":"Chris. Lives in Bristol."}`)(e)
		},
	}}
	build := func(model agentturn.Model, sess agentkit.Option) *agentkit.Kit {
		kit, err := agentkit.New(t.Context(),
			agentkit.WithModel(model, "m"),
			agentkit.WithMemory(store, "user"),
			agentkit.WithPolicy(agentpolicy.Suggest(agentpolicy.Tools{Execute: []string{agentmemory.SaveTool}}), nil),
			sess,
		)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = kit.Close() })
		return kit
	}
	kit = build(model, agentkit.WithSession(sessions, agentsession.Header{CWD: t.TempDir()}))
	agent := agentturn.New(kit.Config(), kit.AgentOptions()...)
	unsubscribe := kit.Attach(agent)
	end, err := agent.Prompt(t.Context(), openresponses.UserText("I moved to Bristol"))
	if err != nil {
		t.Fatal(err)
	}
	unsubscribe()
	if bErr != nil {
		t.Fatal(bErr)
	}
	if end.Reason != agentturn.ReasonInputRequired {
		t.Fatalf("reason = %q, want the save held", end.Reason)
	}
	if n := len(customEntries(openSession(t, sessions, kit.SessionID()), agentmemory.ManifestNS)); n != 1 {
		t.Fatalf("manifest records = %d, want A's alone: the unattached run's render landed in the session", n)
	}

	// The restart.
	model2 := &scriptModel{}
	kit2 := build(model2, agentkit.WithResumedSession(sessions, kit.SessionID()))
	agent2 := agentturn.New(kit2.Config(), kit2.AgentOptions()...)
	defer kit2.Attach(agent2)()
	pending := agent2.State().Pending
	if len(pending) != 1 {
		t.Fatalf("pending = %+v, want the held save", pending)
	}
	if _, err := agent2.Resume(t.Context(), agentturn.Approve(pending[0].Call.CallID).WithBy(agentpolicy.ByHuman)); err != nil {
		t.Fatal(err)
	}
	lost, err := agentmemory.LostUpdates(t.Context(), store, 0)
	if err != nil {
		t.Fatal(err)
	}
	got, err := store.Get(t.Context(), "user", "profile")
	if err != nil {
		t.Fatal(err)
	}
	out := lastToolOutput(model2)
	refused := strings.Contains(out, "no longer known") && strings.Contains(got.Content, "Prefers Go")
	if len(lost) != 1 && !refused {
		t.Fatalf("the approved save left the entry %q with %d lost updates reported and was told %q; want it based on A's own render, the other write reported, or refused", got.Content, len(lost), out)
	}
}

// Many renders of runs the session does not record do not grow it. (#70)
func TestUnrecordedRunsDoNotGrowTheSession(t *testing.T) {
	store := memStore(t, agentmemory.Entry{Scope: "user", Name: "profile", Content: "Chris."})
	sessions := agentsession.NewMemoryStore()
	kit, err := agentkit.New(t.Context(),
		agentkit.WithModel(&scriptModel{}, "m"),
		agentkit.WithMemory(store, "user"),
		agentkit.WithSession(sessions, agentsession.Header{CWD: t.TempDir()}),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer kit.Close()
	agent := agentturn.New(kit.Config())
	defer kit.Attach(agent)()
	if _, err := agent.Prompt(t.Context(), openresponses.UserText("hello")); err != nil {
		t.Fatal(err)
	}
	before := len(customEntries(openSession(t, sessions, kit.SessionID()), agentmemory.ManifestNS))
	cfg := kit.Config()
	for i := range 64 {
		// Each render moves, or nothing would be written anyway.
		if _, err := store.Put(t.Context(), agentmemory.Entry{Scope: "user", Name: "profile", Content: fmt.Sprintf("Chris, take %d.", i)}); err != nil {
			t.Fatal(err)
		}
		if err := cfg.BeforeModelCall(agentturn.ContextWithRunID(t.Context(), fmt.Sprintf("unattached-%d", i)), &openresponses.Request{Instructions: cfg.Instructions}); err != nil {
			t.Fatal(err)
		}
	}
	if after := len(customEntries(openSession(t, sessions, kit.SessionID()), agentmemory.ManifestNS)); after != before {
		t.Fatalf("manifest records went from %d to %d over renders of runs the session does not record", before, after)
	}
	// The attached agent's next run records its render as before.
	if _, err := agent.Prompt(t.Context(), openresponses.UserText("again")); err != nil {
		t.Fatal(err)
	}
	if after := len(customEntries(openSession(t, sessions, kit.SessionID()), agentmemory.ManifestNS)); after != before+1 {
		t.Fatalf("manifest records = %d after the attached agent's run, want %d", after, before+1)
	}
}
