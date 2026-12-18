package agentkit

import (
	"encoding/json"
	"testing"

	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"
)

// A task's late result and a tool's event reach the loop as items that
// are not a user's message: a late function_call_output and an
// agenttool:event item. Before agentturn v0.0.56 both were delivered as
// user messages, which the grant scope counted as the user's next
// message and ended the skills' grants at; now it reads only a message
// of the user's as one, so neither ends a scope. The loop frames them as
// a user-role message in the request, an offer made at the request, not
// in the transcript the scope reads.
func TestALateOutputOrAnEventDoesNotEndAGrantScope(t *testing.T) {
	call := &openresponses.FunctionCall{CallID: "c1", Name: "slow", Arguments: "{}"}
	interim := openresponses.MarkInterim(&openresponses.FunctionCallOutput{CallID: "c1", Output: openresponses.FunctionCallOutputData{Text: "started"}}, "t1")
	late := openresponses.MarkLate(&openresponses.FunctionCallOutput{CallID: "c1", Output: openresponses.FunctionCallOutputData{Text: "42"}}, openresponses.LateCompleted, "t1")
	event := agenttool.EventItem(agenttool.EventOccurrence{ID: "e1", Name: "file.changed", Data: json.RawMessage(`{"path":"a.go"}`)})
	gap := agenttool.EventGapItem(agenttool.EventGap{Dropped: 3})
	answer := openresponses.AssistantText("working")

	prompt := openresponses.UserText("go")
	base := agentturn.Transcript{prompt, call, interim, answer}
	baseMark, ok := userMarkOf(openresponses.Items(base))
	if !ok {
		t.Fatal("the prompt has no mark")
	}
	if newUserMessage(base) {
		t.Fatal("a transcript ending in the model's answer reads as holding a new user message")
	}

	for _, tc := range []struct {
		name string
		item openresponses.Item
	}{
		{"a late output", late},
		{"an event", event},
		{"an event gap", gap},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tr := append(append(agentturn.Transcript{}, base...), tc.item)
			if newUserMessage(tr) {
				t.Error("it reads as the user's new message")
			}
			now, ok := userMarkOf(openresponses.Items(tr))
			if !ok || baseMark.stale(now) {
				t.Errorf("the mark moved to %+v from %+v: it counts as the user's message", now, baseMark)
			}
		})
	}

	// The person's own message still ends it, after either.
	tr := agentturn.Transcript{prompt, call, interim, answer, late, event, openresponses.UserText("next")}
	if !newUserMessage(tr) {
		t.Error("the user's message after a late output and an event is not found")
	}
	if now, _ := userMarkOf(openresponses.Items(tr)); !baseMark.stale(now) {
		t.Error("the mark does not move for the user's message")
	}
}
