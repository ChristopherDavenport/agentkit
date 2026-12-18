package agentkit_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agentskill"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"
)

// scopeKit is a kit under WithSkillGrantScope whose skill grants Bash(git:*)
// and whose "slow" task and "emit" tool are allowed.
func scopeKit(t *testing.T, skills string, model agentturn.Model, release <-chan struct{}, sess agentkit.Option) *agentkit.Kit {
	t.Helper()
	bash := agenttool.New("Bash", "run a command", func(context.Context, struct {
		Command string `json:"command"`
	}) (string, error) {
		return "", nil
	})
	kit, err := agentkit.New(t.Context(),
		agentkit.WithModel(model, "m"),
		agentkit.WithSkills(skills),
		agentkit.WithTools(bash, slowTask(release), emitTool()),
		agentkit.WithTasks(), agentkit.WithEvents(),
		agentkit.WithPolicy(agentpolicy.Suggest(agentpolicy.Tools{
			Read:    []string{agentskill.ToolName, "slow", "emit"},
			Execute: []string{"Bash"},
		}), map[string]agentpolicy.ToolMatcher{"Bash": {Match: agentpolicy.PrefixMatcher("command")}}),
		agentkit.WithSkillGrants(func(sk *agentskill.Skill) agentpolicy.Source {
			return agentpolicy.Source{Name: "skill:" + sk.Name, Path: sk.Location, Trusted: true}
		}),
		agentkit.WithSkillGrantScope(),
		sess,
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = kit.Close() })
	return kit
}

func skillsDir(t *testing.T) string {
	t.Helper()
	return skillWithTools(t, filepath.Join(t.TempDir(), "skills"), "release", "Bash(git:*)")
}

func endedNote(tr agentturn.Transcript) bool {
	for _, item := range tr {
		if m, ok := item.(*openresponses.Message); ok && m.Role == openresponses.RoleDeveloper && strings.Contains(m.Text(), "ended with new input") {
			return true
		}
	}
	return false
}

// Background work ends a scope as the user-role message that carried it
// did: a task's late output starts a run with no person present, and the
// skill's grant does not outlive it. The call's own interim output, in
// the run that started the task, ends nothing.
func TestALateOutputEndsAGrantScopeLive(t *testing.T) {
	release := make(chan struct{})
	model := &scriptModel{turns: []func(*openresponses.Emitter) error{
		callTurn(agentskill.ToolName, `{"name":"release"}`),
		callTurn("slow", `{}`),
		textTurn("waiting"),
	}}
	kit := scopeKit(t, skillsDir(t), model, release, agentkit.WithSession(agentsession.NewMemoryStore(), agentsession.Header{CWD: t.TempDir()}))
	agent := agentturn.New(kit.Config(), kit.AgentOptions()...)
	defer kit.Attach(agent)()
	if end, err := agent.Prompt(t.Context(), openresponses.UserText("cut the release")); err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("prompt: %v, %+v", err, end)
	}
	if got := len(kit.Engine().Grants()); got != 1 {
		t.Fatalf("grants after the run that started the task = %d, want the skill's: an interim output ends nothing", got)
	}
	close(release)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := agent.WaitForTasks(ctx); err != nil {
		t.Fatal(err)
	}
	if got := len(kit.Engine().Grants()); got != 0 {
		t.Errorf("grants after the late output's run = %d, want none: it ended the scope", got)
	}
	if !endedNote(agent.State().Transcript) {
		t.Error("the late output's run was not told the grants ended")
	}
}

// An event, with no person present, ends it the same.
func TestAnEventEndsAGrantScopeLive(t *testing.T) {
	model := &scriptModel{turns: []func(*openresponses.Emitter) error{
		callTurn(agentskill.ToolName, `{"name":"release"}`),
		callTurn("emit", `{}`),
		textTurn("seen"),
	}}
	kit := scopeKit(t, skillsDir(t), model, nil, agentkit.WithSession(agentsession.NewMemoryStore(), agentsession.Header{CWD: t.TempDir()}))
	agent := agentturn.New(kit.Config(), kit.AgentOptions()...)
	defer kit.Attach(agent)()
	if end, err := agent.Prompt(t.Context(), openresponses.UserText("cut the release")); err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("prompt: %v, %+v", err, end)
	}
	if got := len(kit.Engine().Grants()); got != 0 {
		t.Errorf("grants after the event's turn = %d, want none: the event ended the scope", got)
	}
	if !endedNote(agent.State().Transcript) {
		t.Error("the run was not told the grants ended")
	}
}

// What a restart replays from the record is what the live run did: the
// grants of a skill read before the last input that ends a scope are
// gone, whichever item that input is, and a record that holds the late
// result as a user message, as before v0.0.56, replays as it did.
func TestAGrantScopeEndsOnReplayAsItDidLive(t *testing.T) {
	late := func(callID string) openresponses.Item {
		return openresponses.MarkLate(&openresponses.FunctionCallOutput{CallID: callID, Output: openresponses.FunctionCallOutputData{Text: "42"}}, openresponses.LateCompleted, "t1")
	}
	for _, tc := range []struct {
		name string
		item func(callID string) openresponses.Item
		want int
	}{
		{"nothing after the read", nil, 1},
		{"an ordinary output", func(c string) openresponses.Item {
			return &openresponses.FunctionCallOutput{CallID: "other", Output: openresponses.FunctionCallOutputData{Text: "ok"}}
		}, 1},
		{"a late output", late, 0},
		{"an event", func(string) openresponses.Item {
			return agenttool.EventItem(agenttool.EventOccurrence{ID: "e1", Name: "file.changed", Data: json.RawMessage(`{}`)})
		}, 0},
		{"an event gap", func(string) openresponses.Item { return agenttool.EventGapItem(agenttool.EventGap{Dropped: 2}) }, 0},
		{"a late result a record holds as a user message", func(string) openresponses.Item {
			return openresponses.UserText("[Background task result] 42")
		}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := agentsession.NewMemoryStore()
			skills := skillsDir(t)
			first := scopeKit(t, skills, &scriptModel{turns: []func(*openresponses.Emitter) error{
				callTurn(agentskill.ToolName, `{"name":"release"}`),
				textTurn("read it"),
			}}, nil, agentkit.WithSession(store, agentsession.Header{CWD: t.TempDir()}))
			agent := agentturn.New(first.Config(), first.AgentOptions()...)
			unsubscribe := first.Attach(agent)
			if end, err := agent.Prompt(t.Context(), openresponses.UserText("cut the release")); err != nil || end.Reason != agentturn.ReasonDone {
				t.Fatalf("prompt: %v, %+v", err, end)
			}
			unsubscribe()
			if got := len(first.Engine().Grants()); got != 1 {
				t.Fatalf("grants after the read = %d, want 1", got)
			}
			if tc.item != nil {
				s := openSession(t, store, first.SessionID())
				if _, err := s.Append(agentsession.NewItemEntry(tc.item("call-" + agentskill.ToolName))); err != nil {
					t.Fatal(err)
				}
			}
			second := scopeKit(t, skills, &scriptModel{}, nil, agentkit.WithResumedSession(store, first.SessionID()))
			if got := len(second.Engine().Grants()); got != tc.want {
				t.Errorf("grants replayed = %d, want %d", got, tc.want)
			}
		})
	}
}
