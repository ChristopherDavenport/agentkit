package agentkit_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agentskill"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"
)

// invoked is a kit whose person invokes skills: one skill, release,
// that grants Bash(git:*), a Bash tool that keeps what it ran, the
// policy that asks before any other Bash call, the scope, and what was
// reported.
type invoked struct {
	skills   string
	sessions *agentsession.MemoryStore
	ran      []string
	reports  []agentkit.SkillGrant
}

func newInvoked(t *testing.T) *invoked {
	t.Helper()
	return &invoked{
		skills:   skillWithTools(t, filepath.Join(t.TempDir(), "skills"), "release", "Bash(git:*)"),
		sessions: agentsession.NewMemoryStore(),
	}
}

func (v *invoked) kit(t *testing.T, model agentturn.Model, opts ...agentkit.Option) *agentkit.Kit {
	t.Helper()
	bash := agenttool.New("Bash", "run a command",
		func(_ context.Context, in struct {
			Command string `json:"command"`
		}) (string, error) {
			v.ran = append(v.ran, in.Command)
			return "", nil
		})
	kit, err := agentkit.New(t.Context(), append([]agentkit.Option{
		agentkit.WithModel(model, "m"),
		agentkit.WithSkills(v.skills),
		agentkit.WithTools(bash),
		agentkit.WithPolicy(agentpolicy.Suggest(agentpolicy.Tools{
			Read:    []string{agentskill.ToolName},
			Execute: []string{"Bash"},
		}), map[string]agentpolicy.ToolMatcher{
			"Bash": {Match: agentpolicy.PrefixMatcher("command")},
		}),
		agentkit.WithSkillGrants(func(sk *agentskill.Skill) agentpolicy.Source {
			return agentpolicy.Source{Name: "skill:" + sk.Name, Path: sk.Location, Trusted: true}
		}),
		agentkit.WithSkillGrantScope(),
		agentkit.WithSkillGrantReport(func(g agentkit.SkillGrant) { v.reports = append(v.reports, g) }),
	}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = kit.Close() })
	return kit
}

func (v *invoked) session(t *testing.T) agentkit.Option {
	t.Helper()
	return agentkit.WithSession(v.sessions, agentsession.Header{CWD: t.TempDir()})
}

// userReads are the reads the session records as made on the person's
// behalf, with the index of each among the entries.
func userReads(t *testing.T, s *agentsession.Session) (reads []agentskill.Read, at []int) {
	t.Helper()
	for i, e := range s.Path(s.Leaf()) {
		c, ok := e.(*agentsession.CustomEntry)
		if !ok || c.NS != agentskill.RecordNS {
			continue
		}
		var r agentskill.Read
		if err := json.Unmarshal(c.Data, &r); err != nil {
			t.Fatal(err)
		}
		if r.By == agentskill.ByUser {
			if strings.Contains(string(c.Data), "call_id") {
				t.Errorf("a read for the person names a call: %s", c.Data)
			}
			reads = append(reads, r)
			at = append(at, i)
		}
	}
	return reads, at
}

// The message a person's invocation sends is composed from the skill,
// carries the instructions the read served, and grants when a turn
// takes it: the call the skill allows runs unasked, the session holds
// the message and then the read, marked the person's, and the next
// message ends the grant as it ends a grant of the model's read.
func TestASkillThePersonInvokesGrantsUnderItsMessage(t *testing.T) {
	v := newInvoked(t)
	kit := v.kit(t, &scriptModel{turns: []func(*openresponses.Emitter) error{
		callTurn("Bash", `{"command":"git status"}`),
		textTurn("released"),
		callTurn("Bash", `{"command":"git push"}`),
	}}, v.session(t))

	msg, read, err := kit.SkillMessage(t.Context(), "release", "v1.2.0", nil)
	if err != nil {
		t.Fatal(err)
	}
	if read.By != "" || read.Path != "" || read.Name != "release" {
		t.Errorf("the read composed from = %+v", read)
	}
	if got := len(kit.Engine().Grants()); got != 0 {
		t.Fatalf("composing the message granted %d sets; a turn that takes it grants", got)
	}

	agent := agentturn.New(kit.Config(), kit.AgentOptions()...)
	defer kit.Attach(agent)()
	end, err := agent.Prompt(t.Context(), msg)
	if err != nil {
		t.Fatal(err)
	}
	if end.Reason != agentturn.ReasonDone || !slices.Equal(v.ran, []string{"git status"}) {
		t.Fatalf("reason %q, ran %v; want git status run under the skill's grant", end.Reason, v.ran)
	}
	if len(v.reports) != 1 || v.reports[0].By != agentskill.ByUser || len(v.reports[0].Granted) != 1 || v.reports[0].Err != nil {
		t.Fatalf("reports = %+v, want one grant made for the person", v.reports)
	}

	s, err := v.sessions.Open(t.Context(), kit.SessionID())
	if err != nil {
		t.Fatal(err)
	}
	reads, at := userReads(t, s)
	if len(reads) != 1 {
		t.Fatalf("the session records %d reads for the person, want one", len(reads))
	}
	path := s.Path(s.Leaf())
	carrier := -1
	for i, e := range path {
		ie, ok := e.(*agentsession.ItemEntry)
		if !ok {
			continue
		}
		item, _ := agentturn.Unhide(ie.Item)
		m, ok := item.(*openresponses.Message)
		if !ok || m.Role != openresponses.RoleUser {
			continue
		}
		carrier = i
		var carried bool
		for _, c := range m.Content {
			if tx, ok := c.(*openresponses.InputText); ok {
				sum := sha256.Sum256([]byte(tx.Text))
				carried = carried || hex.EncodeToString(sum[:]) == reads[0].SHA256
			}
		}
		if !carried {
			t.Errorf("no part of the message has the read's digest %s", reads[0].SHA256)
		}
		if got := m.Content[len(m.Content)-1].(*openresponses.InputText).Text; got != "v1.2.0" {
			t.Errorf("the message ends %q, want the arguments", got)
		}
		break
	}
	if carrier < 0 || carrier > at[0] {
		t.Fatalf("the message is entry %d and the read %d; the read follows its message", carrier, at[0])
	}
	if reads[0].Location != read.Location || reads[0].SHA256 != read.SHA256 || reads[0].FrontmatterSHA256 != read.FrontmatterSHA256 {
		t.Errorf("recorded %+v, composed from %+v", reads[0], read)
	}

	// The person's next message ends the grant.
	end, err = agent.Prompt(t.Context(), openresponses.UserText("and push it"))
	if err != nil {
		t.Fatal(err)
	}
	// The scope refuses the call the ended grant allowed and tells the
	// model why, so the run ends with nothing more run.
	if end.Err != nil || !slices.Equal(v.ran, []string{"git status"}) {
		t.Fatalf("after the next message: err %v, ran %v; want git push not run", end.Err, v.ran)
	}
	if got := len(kit.Engine().Grants()); got != 0 {
		t.Fatalf("grants in force after the next message = %d, want none", got)
	}
}

// A restart grants the person's read again from the session, as it does
// the model's: the verdicts are before the read's record, after the
// message.
func TestASkillThePersonInvokedIsGrantedAgainAfterARestart(t *testing.T) {
	v := newInvoked(t)
	first := v.kit(t, &scriptModel{turns: []func(*openresponses.Emitter) error{
		callTurn("Bash", `{"command":"rm -rf build"}`),
	}}, v.session(t))
	msg, _, err := first.SkillMessage(t.Context(), "release", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	agent := agentturn.New(first.Config(), first.AgentOptions()...)
	unsubscribe := first.Attach(agent)
	end, err := agent.Prompt(t.Context(), msg)
	unsubscribe()
	if err != nil {
		t.Fatal(err)
	}
	if end.Reason != agentturn.ReasonInputRequired {
		t.Fatalf("reason = %q, want rm -rf held", end.Reason)
	}

	second := v.kit(t, &scriptModel{turns: []func(*openresponses.Emitter) error{
		callTurn("Bash", `{"command":"git status"}`),
	}}, agentkit.WithResumedSession(v.sessions, first.SessionID()))
	if got := len(second.Engine().Grants()); got != 1 {
		t.Fatalf("grants in force after the restart = %d, want the skill's", got)
	}
	resumed := agentturn.New(second.Config(), second.AgentOptions()...)
	defer second.Attach(resumed)()
	pending := resumed.State().Pending
	if len(pending) != 1 {
		t.Fatalf("pending = %+v, want the held rm", pending)
	}
	end, err = resumed.Resume(t.Context(), agentturn.Approve(pending[0].Call.CallID).WithBy(agentpolicy.ByHuman))
	if err != nil {
		t.Fatal(err)
	}
	if end.Reason == agentturn.ReasonInputRequired || !slices.Equal(v.ran, []string{"rm -rf build", "git status"}) {
		t.Fatalf("reason %q, ran %v; want git status run under the grant made again", end.Reason, v.ran)
	}
}

// A steer and a follow-up grant as a prompt does, on the turn that takes
// each.
func TestASkillMessageGrantsHoweverItArrives(t *testing.T) {
	for _, mode := range []string{"steer", "follow_up"} {
		t.Run(mode, func(t *testing.T) {
			v := newInvoked(t)
			turns := []func(*openresponses.Emitter) error{callTurn("Bash", `{"command":"git status"}`)}
			if mode == "follow_up" {
				// The first run's answer, and then the follow-up's turn.
				turns = append([]func(*openresponses.Emitter) error{textTurn("first")}, turns...)
			}
			kit := v.kit(t, &scriptModel{turns: turns}, v.session(t))
			msg, _, err := kit.SkillMessage(t.Context(), "release", "", nil)
			if err != nil {
				t.Fatal(err)
			}
			agent := agentturn.New(kit.Config(), kit.AgentOptions()...)
			defer kit.Attach(agent)()
			if mode == "steer" {
				agent.Steer(msg)
			} else {
				agent.FollowUp(msg)
			}
			end, err := agent.Prompt(t.Context(), openresponses.UserText("start"))
			if err != nil {
				t.Fatal(err)
			}
			if end.Reason != agentturn.ReasonDone || !slices.Equal(v.ran, []string{"git status"}) {
				t.Fatalf("reason %q, ran %v; want git status run under the grant", end.Reason, v.ran)
			}
			s, err := v.sessions.Open(t.Context(), kit.SessionID())
			if err != nil {
				t.Fatal(err)
			}
			if reads, _ := userReads(t, s); len(reads) != 1 {
				t.Errorf("the session records %d reads for the person, want one", len(reads))
			}
		})
	}
}

// A skill edited between the message's composing and its taking grants
// nothing and records no read: the model was not given what the skill
// says now.
func TestASkillChangedSinceItsMessageGrantsNothing(t *testing.T) {
	v := newInvoked(t)
	kit := v.kit(t, &scriptModel{turns: []func(*openresponses.Emitter) error{
		callTurn("Bash", `{"command":"git status"}`),
	}}, v.session(t))
	msg, _, err := kit.SkillMessage(t.Context(), "release", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(v.skills, "release", "SKILL.md"),
		"---\nname: release\ndescription: what release is for\nallowed-tools: Bash(git:*)\n---\n\ndo another thing\n")

	agent := agentturn.New(kit.Config(), kit.AgentOptions()...)
	defer kit.Attach(agent)()
	end, err := agent.Prompt(t.Context(), msg)
	if err != nil {
		t.Fatal(err)
	}
	if end.Reason != agentturn.ReasonInputRequired || len(v.ran) != 0 {
		t.Fatalf("reason %q, ran %v; want git status held", end.Reason, v.ran)
	}
	if len(v.reports) != 1 || !errors.Is(v.reports[0].Err, agentkit.ErrSkillMessageChanged) || v.reports[0].By != agentskill.ByUser {
		t.Fatalf("reports = %+v, want the changed skill", v.reports)
	}
	s, err := v.sessions.Open(t.Context(), kit.SessionID())
	if err != nil {
		t.Fatal(err)
	}
	if reads, _ := userReads(t, s); len(reads) != 0 {
		t.Errorf("the session records %d reads for the person, want none", len(reads))
	}
}

// A skill the filter drops for a caller cannot be invoked by it, and a
// kit without skills composes no message.
func TestASkillMessageIsHeldToTheFilter(t *testing.T) {
	v := newInvoked(t)
	kit := v.kit(t, stubModel{}, agentkit.WithSkillFilter(func(context.Context, agentskill.Skill) bool { return false }))
	if _, _, err := kit.SkillMessage(t.Context(), "release", "", nil); err == nil {
		t.Error("a filtered skill was composed into a message")
	}
	bare, err := agentkit.New(t.Context(), agentkit.WithModel(stubModel{}, "m"))
	if err != nil {
		t.Fatal(err)
	}
	defer bare.Close()
	if _, _, err := bare.SkillMessage(t.Context(), "release", "", nil); err == nil {
		t.Error("a kit without skills composed a message")
	}
}

// Without grants configured the read is still recorded: the session
// says the person had the skill read, whatever it granted.
func TestASkillMessageIsRecordedWithoutGrants(t *testing.T) {
	skills := skillWithTools(t, filepath.Join(t.TempDir(), "skills"), "release", "Bash(git:*)")
	sessions := agentsession.NewMemoryStore()
	kit, err := agentkit.New(t.Context(),
		agentkit.WithModel(&scriptModel{}, "m"),
		agentkit.WithSkills(skills),
		agentkit.WithSession(sessions, agentsession.Header{CWD: t.TempDir()}),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer kit.Close()
	msg, _, err := kit.SkillMessage(t.Context(), "release", "", &agentturn.Trust{Reads: []agenttool.Label{agenttool.LabelUntrusted}})
	if err != nil {
		t.Fatal(err)
	}
	agent := agentturn.New(kit.Config(), kit.AgentOptions()...)
	defer kit.Attach(agent)()
	if _, err := agent.Prompt(t.Context(), msg); err != nil {
		t.Fatal(err)
	}
	s, err := sessions.Open(t.Context(), kit.SessionID())
	if err != nil {
		t.Fatal(err)
	}
	if reads, _ := userReads(t, s); len(reads) != 1 {
		t.Errorf("the session records %d reads for the person, want one", len(reads))
	}
}
