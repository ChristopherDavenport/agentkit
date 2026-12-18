package agentkit

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"testing"

	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"
)

// A skill grant scope ends at input, not only at a person's message: a
// task's late output, an event and an event gap were delivered as user
// messages before agentturn v0.0.56 and ended it, and they are separate
// items now that still do, so an approval given until the next message
// does not outlive a run that background work or an untrusted event
// started with no person present. An interim output and an ordinary
// call output do not.
func TestWhatEndsAGrantScope(t *testing.T) {
	out := func(text string) *openresponses.FunctionCallOutput {
		return &openresponses.FunctionCallOutput{CallID: "c1", Output: openresponses.FunctionCallOutputData{Text: text}}
	}
	interim := openresponses.MarkInterim(out("started"), "t1")
	late := openresponses.MarkLate(out("42"), openresponses.LateCompleted, "t1")
	event := agenttool.EventItem(agenttool.EventOccurrence{ID: "e1", Name: "file.changed", Data: json.RawMessage(`{"path":"a.go"}`)})
	gap := agenttool.EventGapItem(agenttool.EventGap{Dropped: 3})
	for _, tc := range []struct {
		name string
		item openresponses.Item
		want bool
	}{
		{"a user message", openresponses.UserText("hi"), true},
		{"a late output", late, true},
		{"an event", event, true},
		{"an event gap", gap, true},
		{"an interim output", interim, false},
		{"an ordinary output", out("ok"), false},
		{"an assistant message", openresponses.AssistantText("hi"), false},
		{"a developer note", openresponses.DeveloperText("note"), false},
	} {
		if got := endsScope(tc.item); got != tc.want {
			t.Errorf("%s: endsScope = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// The live tail test and the count agree with the rule: what ends the
// scope at the tail of a transcript is new input, and the mark a grant
// is bound to moves for it.
func TestTheTailAndTheMarkSeeWhatEndsAGrantScope(t *testing.T) {
	call := &openresponses.FunctionCall{CallID: "c1", Name: "slow", Arguments: "{}"}
	out := func(text string) *openresponses.FunctionCallOutput {
		return &openresponses.FunctionCallOutput{CallID: "c1", Output: openresponses.FunctionCallOutputData{Text: text}}
	}
	interim := openresponses.MarkInterim(out("started"), "t1")
	late := openresponses.MarkLate(out("42"), openresponses.LateCompleted, "t1")
	event := agenttool.EventItem(agenttool.EventOccurrence{ID: "e1", Name: "file.changed"})
	gap := agenttool.EventGapItem(agenttool.EventGap{Lost: true})
	// A user message as the late result used to be delivered.
	oldLate := openresponses.UserText("[Background task result] 42")
	answer := openresponses.AssistantText("working")
	prompt := openresponses.UserText("go")

	base := agentturn.Transcript{prompt, call, interim, answer}
	baseMark, ok := userMarkOf(openresponses.Items(base))
	if !ok || newUserMessage(base) {
		t.Fatalf("the base has mark %v and a new user message %v", ok, newUserMessage(base))
	}
	// An interim output ends nothing, at the tail or in the count.
	tail := agentturn.Transcript{prompt, call, interim}
	if newUserMessage(tail) {
		t.Error("an interim output at the tail reads as new input")
	}
	if now, _ := userMarkOf(openresponses.Items(tail)); baseMark.stale(now) {
		t.Error("an interim output moved the mark")
	}

	for _, tc := range []struct {
		name string
		item openresponses.Item
	}{
		{"a late output", late},
		{"an event", event},
		{"an event gap", gap},
		{"a late result sent as a user message, as old records hold it", oldLate},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tr := append(append(agentturn.Transcript{}, base...), tc.item)
			if !newUserMessage(tr) {
				t.Error("it is not seen as new input at the tail")
			}
			now, ok := userMarkOf(openresponses.Items(tr))
			if !ok || !baseMark.stale(now) {
				t.Errorf("the mark %+v did not move from %+v", now, baseMark)
			}
		})
	}

	// The late output itself is the new input after a person's message
	// the run's last turn left at the tail.
	stop := agentturn.Transcript{prompt, call, interim, answer, openresponses.UserText("stop"), late}
	if !newUserMessage(stop) {
		t.Error("[..., user stop, late output]: the late output is not seen as new input")
	}
	if !newUserMessage(agentturn.Transcript{prompt, late, openresponses.DeveloperText("note")}) {
		t.Error("a note after the late output hides it")
	}
	// A call's ordinary output at the tail still ends the tail.
	if newUserMessage(agentturn.Transcript{prompt, answer, call, out("ok")}) {
		t.Error("an ordinary output at the tail reads as new input")
	}
	// A message's digest is what it was before: records bound to it
	// replay to the same grants.
	m, _ := userMarkOf(openresponses.Items{prompt})
	content, _ := json.Marshal(prompt.Content)
	sum := sha256.Sum256(append([]byte("user\x00"), content...))
	if m.n != 1 || m.digest != hex.EncodeToString(sum[:]) {
		t.Errorf("mark of a message = %+v", m)
	}
}
