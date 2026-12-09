package agentkit_test

import (
	"context"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"
)

func allowBy(id, by, source string) agentpolicy.Verdict {
	v := agentpolicy.Verdict{CallID: id, Tool: "bash", Action: agentturn.Allow, By: by}
	if source != "" {
		v.Rule = &agentpolicy.Rule{Tool: "bash", Source: agentpolicy.Source{Name: source}}
	}
	return v
}

// The consent VerdictConsent gives a call, by who allowed it: a person,
// a rule of the user's own, or anything else.
func TestVerdictConsentNamesWhoAllowedTheCall(t *testing.T) {
	ctx := t.Context()
	for _, tc := range []struct {
		name string
		v    agentpolicy.Verdict
		want string
	}{
		{"a person's approval", allowBy("c1", agentpolicy.ByHuman, ""), agenttool.ConsentPerson},
		{"the user's own rule", allowBy("c1", agentpolicy.ByPolicy, "user"), agenttool.ConsentRule("user")},
		{"a project's rule", allowBy("c1", agentpolicy.ByPolicy, "project"), ""},
		{"an extension's rule", allowBy("c1", agentpolicy.ByPolicy, "extension:git"), ""},
		{"the default", allowBy("c1", agentpolicy.ByPolicy, ""), ""},
		{"a block", agentpolicy.Verdict{CallID: "c1", Action: agentturn.Block, By: agentpolicy.ByHuman}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			observe, consent := agentkit.VerdictConsent("user", "session")
			observe(ctx, tc.v)
			if got := consent(ctx, agentturn.ConsentCall{CallID: "c1", Tool: "bash"}); got != tc.want {
				t.Fatalf("consent = %q, want %q", got, tc.want)
			}
			// Read once, forgotten.
			if got := consent(ctx, agentturn.ConsentCall{CallID: "c1", Tool: "bash"}); got != "" {
				t.Fatalf("asked again, consent = %q, want it forgotten", got)
			}
		})
	}
}

// A call a person approved through Resume has the person's consent
// whatever the verdicts said, and a later verdict without consent does
// not take back one recorded.
func TestVerdictConsentApprovedAndLaterVerdicts(t *testing.T) {
	ctx := t.Context()
	observe, consent := agentkit.VerdictConsent("user")
	if got := consent(ctx, agentturn.ConsentCall{CallID: "c9", Approved: true}); got != agenttool.ConsentPerson {
		t.Fatalf("approved call: consent = %q, want %q", got, agenttool.ConsentPerson)
	}
	observe(ctx, allowBy("c2", agentpolicy.ByPolicy, "user"))
	observe(ctx, agentpolicy.Verdict{CallID: "c2", Action: agentturn.Allow, Held: true, By: agentpolicy.ByPolicy})
	if got := consent(ctx, agentturn.ConsentCall{CallID: "c2"}); got != agenttool.ConsentRule("user") {
		t.Fatalf("consent = %q after a release, want %q", got, agenttool.ConsentRule("user"))
	}
	// Past the bound, the oldest entry nobody asked about is forgotten.
	observe(ctx, allowBy("first", agentpolicy.ByHuman, ""))
	for i := range 5000 {
		observe(ctx, allowBy("x"+strconv.Itoa(i), agentpolicy.ByHuman, ""))
	}
	if got := consent(ctx, agentturn.ConsentCall{CallID: "first"}); got != "" {
		t.Fatalf("consent = %q for an entry past the bound, want it forgotten", got)
	}
	if got := consent(ctx, agentturn.ConsentCall{CallID: "x4999"}); got != agenttool.ConsentPerson {
		t.Fatalf("consent = %q for the newest entry, want %q", got, agenttool.ConsentPerson)
	}
}

// The kit's Config.Consent under WithEvents decides from the engine it
// built: the user's own rule gives consent, a project's rule and the
// default none, and the product's own verdict observer still sees every
// verdict.
func TestWithEventsDecidesConsentFromTheKitsEngine(t *testing.T) {
	policy, err := agentpolicy.Merge(
		agentpolicy.RuleSet{Source: agentpolicy.Source{Name: "user", Trusted: true}, Allow: policyRules(t, "bash")},
		agentpolicy.RuleSet{Source: agentpolicy.Source{Name: "project", Trusted: true}, Allow: policyRules(t, "read")},
	)
	if err != nil {
		t.Fatal(err)
	}
	policy.Default = agentpolicy.Allow()
	var ran atomic.Int32
	var seen sync.Map
	kit, err := agentkit.New(t.Context(),
		agentkit.WithModel(&scriptModel{turns: []func(*openresponses.Emitter) error{
			callTurn("bash", `{}`), callTurn("read", `{}`), callTurn("ls", `{}`), textTurn("done"),
		}}, "m"),
		agentkit.WithTools(counting("bash", &ran), counting("read", &ran), counting("ls", &ran)),
		agentkit.WithPolicy(policy, nil),
		agentkit.WithSession(agentsession.NewMemoryStore(), agentsession.Header{}),
		agentkit.WithVerdictObserver(func(_ context.Context, v agentpolicy.Verdict) {
			if v.CallID != "" {
				seen.Store(v.CallID, true)
			}
		}),
		agentkit.WithEvents("user"),
		agentkit.WithEventFrame(agentturn.EventItem),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer kit.Close()
	cfg := kit.Config()
	if !cfg.Events || cfg.Consent == nil || cfg.FrameEvent == nil {
		t.Fatalf("Events %v, Consent set %v, FrameEvent set %v; want all set", cfg.Events, cfg.Consent != nil, cfg.FrameEvent != nil)
	}
	var mu sync.Mutex
	got := map[string]string{}
	decide := cfg.Consent
	cfg.Consent = func(ctx context.Context, c agentturn.ConsentCall) string {
		s := decide(ctx, c)
		mu.Lock()
		got[c.Tool] = s
		mu.Unlock()
		return s
	}
	agent := agentturn.New(cfg, kit.AgentOptions()...)
	defer kit.Attach(agent)()
	end, err := agent.Prompt(t.Context(), openresponses.UserText("go"))
	if err == nil && end != nil {
		err = end.Err
	}
	if err != nil {
		t.Fatal(err)
	}
	if ran.Load() != 3 {
		t.Fatalf("%d calls ran, want 3", ran.Load())
	}
	want := map[string]string{"bash": agenttool.ConsentRule("user"), "read": "", "ls": ""}
	mu.Lock()
	defer mu.Unlock()
	for tool, w := range want {
		if c, ok := got[tool]; !ok || c != w {
			t.Errorf("%s: consent %q (asked %v), want %q", tool, c, ok, w)
		}
	}
	for _, id := range []string{"call-bash", "call-read", "call-ls"} {
		if _, ok := seen.Load(id); !ok {
			t.Errorf("the product's verdict observer never saw %s", id)
		}
	}
}
