package agentkit_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agentmemory"
	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/agentturn/compact"
	"github.com/ChristopherDavenport/openresponses"
)

// recordedFolds is the folds of a session that folded, its compactions.
func recordedFolds(t *testing.T, sessions agentsession.Store, id string) int {
	t.Helper()
	n := 0
	s := openSession(t, sessions, id)
	for _, e := range s.Path(s.Leaf()) {
		if _, ok := e.(*agentsession.CompactionEntry); ok {
			n++
		}
	}
	return n
}

// supportKit is the kit of a supporting agent, with no engine and no
// session of its own: it records into rec.
func supportKit(t *testing.T, rec agentkit.Option, opts ...agentkit.Option) *agentkit.Kit {
	t.Helper()
	kit, err := agentkit.New(t.Context(), append([]agentkit.Option{agentkit.WithModel(&scriptModel{}, "m"), agentkit.WithInstructions("Help."), rec}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = kit.Close() })
	return kit
}

// Two contexts of one kit fold each on its own: turn about, each makes
// the folds it would make alone, since neither's fold takes the place of
// what the kit remembers of the other's.
func TestTwoContextsOfOneKitFoldEachOnItsOwn(t *testing.T) {
	folds := func(contexts int) []int {
		sessions := agentsession.NewMemoryStore()
		root := supportKit(t, agentkit.WithSession(sessions, agentsession.Header{}))
		kit := supportKit(t, agentkit.WithRecorder(root.Recorder()),
			agentkit.WithCompaction(1000, compact.WithKeepLast(1), compact.WithMinFold(0)))
		var ids []string
		var prompts []func(string)
		for range contexts {
			agent, ctx, id := startedChild(t, kit)
			ids = append(ids, id)
			prompts = append(prompts, func(text string) {
				if _, err := agent.Prompt(ctx, openresponses.UserText(text)); err != nil {
					t.Fatal(err)
				}
			})
		}
		for turn := range 8 {
			for i, prompt := range prompts {
				prompt(fmt.Sprintf("context %d turn %d %s", i, turn, strings.Repeat("words ", 150)))
			}
		}
		var out []int
		for _, id := range ids {
			out = append(out, recordedFolds(t, sessions, id))
		}
		return out
	}
	alone := folds(1)[0]
	if alone < 2 || alone > 6 {
		t.Fatalf("one context alone folds %d times in 8 turns; the test needs some folds and some turns without", alone)
	}
	for i, got := range folds(2) {
		if got != alone {
			t.Errorf("context %d of two folds %d times, alone %d", i, got, alone)
		}
	}
}

// Each context of a kit is a conversation of its own to it, with no
// engine as with one: its grant scope, and with it the tools it loaded,
// and the memory manifest its session records.
func TestTheContextsOfOneKitAreConversationsOfTheirOwn(t *testing.T) {
	sessions := agentsession.NewMemoryStore()
	mem := memStore(t, agentmemory.Entry{Scope: "user", Name: "tea", Content: "likes tea"})
	root := supportKit(t, agentkit.WithSession(sessions, agentsession.Header{}))
	kit := supportKit(t, agentkit.WithRecorder(root.Recorder()),
		agentkit.WithMemory(mem, "user"),
		agentkit.WithMCPRemote("docs", connected(t, serveMCP(t, "lookup"))),
		agentkit.WithToolSearch(agentkit.DeferMCPTools))
	var ctxs []context.Context
	for range 2 {
		agent, ctx, id := startedChild(t, kit)
		if _, err := agent.Prompt(ctx, openresponses.UserText("hi")); err != nil {
			t.Fatal(err)
		}
		if n := manifestEntries(t, sessions, id); n != 1 {
			t.Errorf("a context's session records %d manifests, want its own one", n)
		}
		ctxs = append(ctxs, ctx)
	}
	if a, b := kit.GrantScope(ctxs[0]), kit.GrantScope(ctxs[1]); a == b || a == kit.GrantScope(t.Context()) {
		t.Fatalf("grant scopes %q and %q, want one a context", a, b)
	}
	kit.ToolSearch().Load(ctxs[0], "lookup")
	if got := kit.ToolSearch().Loaded(ctxs[1]); len(got) != 0 {
		t.Errorf("the second context has loaded %v, which the first did", got)
	}
}

// One context's budget is not another's, and /compact of one folds no
// other's request.
func TestAContextsBudgetAndCompactAreItsOwn(t *testing.T) {
	sessions := agentsession.NewMemoryStore()
	kit := supportKit(t, agentkit.WithSession(sessions, agentsession.Header{}),
		agentkit.WithCompaction(1_000_000, compact.WithKeepLast(1), compact.WithMinFold(0)))
	person := agentturn.New(kit.Config())
	defer kit.Attach(person)()
	ctl, err := kit.Control(person)
	if err != nil {
		t.Fatal(err)
	}
	one, oneCtx, oneID := startedChild(t, kit)
	two, twoCtx, twoID := startedChild(t, kit)
	if err := kit.SetCompactionBudgetFor(kit.GrantScope(oneCtx), 1); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"a", "b"} {
		if _, err := one.Prompt(oneCtx, openresponses.UserText(text)); err != nil {
			t.Fatal(err)
		}
		if _, err := two.Prompt(twoCtx, openresponses.UserText(text)); err != nil {
			t.Fatal(err)
		}
		promptCtl(t, ctl, text)
	}
	if err := ctl.Compact(t.Context(), ""); err != nil {
		t.Fatal(err)
	}
	if _, err := two.Prompt(twoCtx, openresponses.UserText("c")); err != nil {
		t.Fatal(err)
	}
	if a, b := recordedFolds(t, sessions, oneID), recordedFolds(t, sessions, twoID); a == 0 || b != 0 {
		t.Errorf("folds = %d and %d, want the first's alone", a, b)
	}
	promptCtl(t, ctl, "c")
	if got := recordedFolds(t, sessions, kit.SessionID()); got != 1 {
		t.Errorf("the person's conversation folded %d times, want the one asked for", got)
	}
}

// A context the kit has not heard of for so long that it dropped its fold
// goes on with one of its own, not its parent's: what is asked of the
// parent folds no request of the child's.
func TestAContextPushedOutStillFoldsOnItsOwn(t *testing.T) {
	sessions := agentsession.NewMemoryStore()
	kit := supportKit(t, agentkit.WithSession(sessions, agentsession.Header{}),
		agentkit.WithCompaction(1_000_000, compact.WithKeepLast(1), compact.WithMinFold(0)))
	person := agentturn.New(kit.Config())
	defer kit.Attach(person)()
	ctl, err := kit.Control(person)
	if err != nil {
		t.Fatal(err)
	}
	child, ctx, id := startedChild(t, kit)
	ask := func() {
		if _, err := child.Prompt(ctx, openresponses.UserText("hi")); err != nil {
			t.Fatal(err)
		}
	}
	ask()
	ask()
	for i := range 1024 {
		if err := kit.SetCompactionBudgetFor(fmt.Sprint("other-", i), 0); err != nil {
			t.Fatal(err)
		}
	}
	promptCtl(t, ctl, "a")
	promptCtl(t, ctl, "b")
	if err := ctl.Compact(t.Context(), ""); err != nil {
		t.Fatal(err)
	}
	ask()
	if got := recordedFolds(t, sessions, id); got != 0 {
		t.Errorf("the child folded %d times for what was asked of its parent", got)
	}
	promptCtl(t, ctl, "c")
	if got := recordedFolds(t, sessions, kit.SessionID()); got != 1 {
		t.Errorf("the parent folded %d times, want the one asked for", got)
	}
}
