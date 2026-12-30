package a2a

import (
	"context"
	"net/http"
	"slices"
	"testing"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agentsession/cas"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	fronta2a "github.com/ChristopherDavenport/agentturn/front/a2a"
	"github.com/ChristopherDavenport/openresponses"
	"github.com/ChristopherDavenport/openresponses/echo"
	"github.com/a2aproject/a2a-go/a2a"
	"github.com/a2aproject/a2a-go/a2asrv"
	"github.com/a2aproject/a2a-go/a2asrv/eventqueue"
)

// A conversation's session is released when its task ends, so another
// store over the same root, the agentsession CLI or a second replica,
// can open it, and the conversation's next message still resumes it.
// (#37)
func TestRecordEachReleasesEachConversation(t *testing.T) {
	root := t.TempDir()
	store, err := cas.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	kit, err := agentkit.New(t.Context(), agentkit.WithModel(&echo.Adapter{}, "echo"))
	if err != nil {
		t.Fatal(err)
	}
	defer kit.Close()
	_, exec := Serve(t.Context(), kit, "https://me.example/a2a", "1.0", RecordEach(kit, store, root), fronta2a.WithConversationStore(&fronta2a.MemoryStore{}))

	queues := eventqueue.NewInMemoryManager()
	send := func(task, conv string) {
		t.Helper()
		q, err := queues.GetOrCreate(context.Background(), a2a.TaskID(task))
		if err != nil {
			t.Fatal(err)
		}
		msg := a2a.NewMessage(a2a.MessageRoleUser, a2a.TextPart{Text: "hello from " + task})
		req := &a2asrv.RequestContext{Message: msg, TaskID: a2a.TaskID(task), ContextID: conv}
		if err := exec.Execute(t.Context(), req, q); err != nil {
			t.Fatal(err)
		}
	}
	send("t1", "conv-a")
	send("t2", "conv-a")
	send("t3", "conv-b")

	other, err := cas.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	n := 0
	for sum, err := range store.List(t.Context(), agentsession.ListFilter{}) {
		if err != nil {
			t.Fatal(err)
		}
		n++
		s, err := other.Open(t.Context(), sum.Header.ID)
		if err != nil {
			t.Errorf("a second store cannot open session %s after its tasks ended: %v", sum.Header.ID, err)
			continue
		}
		if runs := len(s.Entries()); runs == 0 {
			t.Errorf("session %s is empty", sum.Header.ID)
		}
	}
	if n != 2 {
		t.Fatalf("sessions = %d, want one per conversation", n)
	}
}

// batchModel calls lookup and safe in its first response and ends in its next.
type batchModel struct{}

func (batchModel) CreateStream(_ context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	e := openresponses.NewEmitter(sink, openresponses.NewResponse(req))
	if err := e.Start(); err != nil {
		return err
	}
	for _, item := range req.Input {
		if _, ok := item.(*openresponses.FunctionCallOutput); ok {
			w, err := e.Message(openresponses.PhaseFinalAnswer)
			if err != nil {
				return err
			}
			if err := w.Text("done"); err != nil {
				return err
			}
			if err := w.Close(); err != nil {
				return err
			}
			return e.Complete()
		}
	}
	for _, name := range []string{"lookup", "safe"} {
		w, err := e.FunctionCall("call-"+name, name)
		if err != nil {
			return err
		}
		if err := w.Arguments(`{}`); err != nil {
			return err
		}
		if err := w.Close(); err != nil {
			return err
		}
	}
	return e.Complete()
}

// A call the policy holds beside one the A2A caller is asked about runs once
// the caller has approved that one: the front leaves it to the kit.
func TestACallersApprovalReleasesTheHeldCall(t *testing.T) {
	var ran []string
	tool := func(name string) agenttool.Tool {
		return agenttool.New(name, name, func(context.Context, struct{}) (string, error) { ran = append(ran, name); return name, nil })
	}
	rules, err := agentpolicy.ParseRules("safe")
	if err != nil {
		t.Fatal(err)
	}
	kit, err := agentkit.New(t.Context(), agentkit.WithModel(batchModel{}, "m"), agentkit.WithTools(tool("lookup"), tool("safe")),
		agentkit.WithToolExecution(agentturn.ExecSequential), agentkit.WithPolicy(agentpolicy.Policy{Default: agentpolicy.Ask(), Allow: rules}, nil))
	if err != nil {
		t.Fatal(err)
	}
	defer kit.Close()
	_, exec := Serve(t.Context(), kit, "https://me.example/a2a", "1.0", fronta2a.WithEscalation(), fronta2a.WithAuthenticator(fronta2a.Authenticator{
		Name: "alice", Scheme: a2a.HTTPAuthSecurityScheme{Scheme: "Bearer"}, Principal: func(*http.Request) (string, error) { return "alice", nil }}))
	h := exec.RequestHandler()
	ctx, _ := a2asrv.WithCallContext(t.Context(), a2asrv.NewRequestMeta(nil))
	send := func(msg *a2a.Message) *a2a.Task {
		t.Helper()
		res, err := h.OnSendMessage(ctx, &a2a.MessageSendParams{Message: msg})
		if err != nil {
			t.Fatal(err)
		}
		return res.(*a2a.Task)
	}
	task := send(a2a.NewMessage(a2a.MessageRoleUser, a2a.TextPart{Text: "go"}))
	if task.Status.State != a2a.TaskStateInputRequired || len(ran) != 0 {
		t.Fatalf("task = %s, ran %q; want it waiting on lookup", task.Status.State, ran)
	}
	done := send(a2a.NewMessageForTask(a2a.MessageRoleUser, task, fronta2a.ApprovalPart(fronta2a.Approval{CallID: "call-lookup", Approve: true})))
	if done.Status.State != a2a.TaskStateCompleted || !slices.Equal(ran, []string{"lookup", "safe"}) {
		t.Errorf("task = %s %+v, ran %q; want it completed and both run", done.Status.State, done.Status.Message, ran)
	}
}
