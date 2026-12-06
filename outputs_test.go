package agentkit_test

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agenttool/harness"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"
)

var keptAs = regexp.MustCompile(`kept as output (out_[0-9a-f]{16})`)

// A result Cap cuts on a run a Control drives under WithKeptOutputs is
// kept in the run's session: the same value reads it back, a fresh one
// reads it from the record (a restart), and the model's read_output
// call returns it. Another session reads none of it.
func TestKeptOutputsAreTheSessions(t *testing.T) {
	whole := strings.Repeat("a line of a long output\n", 40) + "the end\n"
	big := agenttool.New("big", "returns a long output", func(context.Context, noArgs) (string, error) {
		return whole, nil
	})
	outs := &agentkit.SessionOutputs{}
	model := &scriptModel{turns: []func(*openresponses.Emitter) error{callTurn("big", `{}`), textTurn("done")}}
	kit, ctl, store := controlled(t,
		agentkit.WithModel(model, "test-model"),
		agentkit.WithTools(harness.Cap(big, 200), harness.ReadOutput()),
		agentkit.WithKeptOutputs(outs),
	)
	end, err := ctl.Prompt(t.Context(), openresponses.UserText("go"))
	if err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("run: %v %+v", err, end)
	}
	sent, _ := json.Marshal(model.requests()[1].Input)
	m := keptAs.FindSubmatch(sent)
	if m == nil {
		t.Fatalf("the cut result names no kept output: %s", sent)
	}
	id := string(m[1])

	rec := kit.Recorder()
	ctx := agentkit.ContextWithRecorder(t.Context(), rec)
	if got, err := outs.Read(ctx, id); err != nil || string(got) != whole {
		t.Fatalf("read by the value that kept it: %v, %d bytes", err, len(got))
	}
	if got, err := (&agentkit.SessionOutputs{Recorder: rec}).Read(t.Context(), id); err != nil || string(got) != whole {
		t.Fatalf("read after a restart, by the record: %v, %d bytes", err, len(got))
	}
	sess, err := store.(agentsession.Reader).Read(t.Context(), rec.SessionID())
	if err != nil {
		t.Fatal(err)
	}
	var entry bool
	for _, e := range sess.Entries() {
		if c, ok := e.(*agentsession.CustomEntry); ok && c.NS == agentkit.OutputKeptNS {
			entry = strings.Contains(string(c.Data), id) && strings.Contains(string(c.Data), `"sidecar:`)
		}
	}
	if !entry {
		t.Error("no output_kept entry names the id and its sidecar blob")
	}

	other, _, _ := controlled(t, agentkit.WithModel(&scriptModel{}, "test-model"))
	if _, err := outs.Read(agentkit.ContextWithRecorder(t.Context(), other.Recorder()), id); err == nil {
		t.Error("another session read this session's output")
	}
	if _, err := outs.Read(ctx, "sidecar:"+strings.Repeat("0", 64)); err == nil {
		t.Error("read a blob by something other than an output id")
	}
	if _, err := (&agentkit.SessionOutputs{}).Keep(t.Context(), "x"); err == nil {
		t.Error("kept an output with no session to keep it in")
	}
}

// An entry an earlier writer wrote under its own namespace is read
// after a restart only when AlsoRead names it.
func TestKeptOutputsReadAnEarlierNamespace(t *testing.T) {
	kit, _, store := controlled(t, agentkit.WithModel(&scriptModel{}, "test-model"))
	rec := kit.Recorder()
	hash, err := store.(agentsession.TypedBlobWriter).PutTypedBlob(t.Context(), []byte("old output"), "text/plain")
	if err != nil {
		t.Fatal(err)
	}
	id := "out_00112233445566ff"
	if _, err := rec.Annotate(t.Context(), "dax.output_kept", agentkit.OutputKept{ID: id, Blob: "sidecar:" + hash}); err != nil {
		t.Fatal(err)
	}
	if _, err := (&agentkit.SessionOutputs{Recorder: rec}).Read(t.Context(), id); err == nil {
		t.Error("read an entry of a namespace AlsoRead does not name")
	}
	got, err := (&agentkit.SessionOutputs{Recorder: rec, AlsoRead: []string{"dax.output_kept"}}).Read(t.Context(), id)
	if err != nil || string(got) != "old output" {
		t.Errorf("read under AlsoRead: %v %q", err, got)
	}
}
