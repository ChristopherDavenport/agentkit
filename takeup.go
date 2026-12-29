package agentkit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/agentturn/session"
)

// lostReason is the reason of the ended record of work that ended with the
// process before, the one session.EndLostSources gives a source.
const lostReason = "lost: the session restarted"

var errTookUp = errors.New("agentkit: take up: done already")

// TakeUp settles what the process before left open in a resumed session, so
// that no reader of the record shows work running that is not, and no call
// waits for a result that cannot come. The host must hold the session alone:
// what another process still runs in it would be ended on the record, or taken
// up a second time. Call it once, after [Kit.Control], with the tools the
// session had in place (its MCP servers connected) and what a run needs granted,
// since a task's end may start one; and before the first prompt. Watch the
// sources again after it ([agentturn.Agent.Watch]), since it ends every source
// the record has open.
//
//   - An open task goes to its call's tool
//     ([agentturn.Agent.ResumeTaskNamed]). One the tool finds goes on, and its
//     end is the call's late result; one it does not find ends as lost, and the
//     next run is told.
//   - A watched source and any other work of a call on the path gets its ended
//     record, "lost: the session restarted".
//   - So does everything open on a branch the person has left, a task among it:
//     its call is not in the conversation any more.
//
// The answers it returns are for the calls the stop cut off
// ([session.ReplayAnswers]): to run one again where its tool says that is safe,
// and else that its outcome is unknown. Nothing runs them until the host gives
// them to [Control.Resume], together with its own for the calls that wait on a
// person ([Control.Permissions]). A host whose person speaks next may drop
// them and open that prompt with an output of its own for each call, without
// which [Control.Prompt] refuses it.
//
// The open tasks are read first. When that fails nothing was changed, and TakeUp
// may be called again. After it each step is tried though another failed, the
// error joins what did, and a second call is refused, since what is open then is
// this process's. Answers that could not be read, a fork's origin being away, are
// such a failure: there are none, and [session.ReplayAnswers] may be asked again.
// A call while the agent has a task running is refused too, and one with a run
// going returns [agentturn.ErrRunning]. A kit without a session of its own has
// nothing to take up.
//
// Experimental: tasks and sources are of agenttool RFC 0002, a draft.
func (c *Control) TakeUp(ctx context.Context) ([]agentturn.Answer, error) {
	rec, sess := c.kit.Recorder(), c.kit.Session()
	if rec == nil || sess == nil || sess.Leaf() == "" {
		return nil, nil
	}
	if c.agent.State().Running {
		return nil, fmt.Errorf("agentkit: take up: %w", agentturn.ErrRunning)
	}
	if c.tookUp.Load() {
		return nil, errTookUp
	}
	// A task of this process is open in the record too, and would be resumed
	// beside itself.
	if n := len(c.agent.Tasks()); n > 0 {
		return nil, fmt.Errorf("agentkit: take up: the agent has %d tasks running already", n)
	}
	// A run a resumed task's end starts takes its values from here.
	ctx = agenttool.ContextWithRecorder(c.RunContext(ctx), rec.RecordFunc())
	opts := rec.ReadOptions()

	// All is read before anything is changed, from the record as the stop left it.
	answers, unread := session.ReplayAnswers(ctx, sess, c.agent.Config().ResolveTools(ctx), opts...)
	tasks, err := session.OpenTasks(sess, opts...)
	if err != nil {
		return nil, fmt.Errorf("agentkit: take up: read the open tasks: %w", err)
	}
	work := openWork(sess.Path(sess.Leaf()))

	if !c.tookUp.CompareAndSwap(false, true) {
		return nil, errTookUp
	}
	var errs []error
	try := func(what string, err error) {
		if err != nil {
			errs = append(errs, fmt.Errorf("agentkit: take up: %s: %w", what, err))
		}
	}
	try("read the calls cut off", unread)
	for _, t := range tasks {
		try("the task "+t.Started.ID, c.agent.ResumeTaskNamed(ctx, t.CallID, t.Tool, t.Started))
	}
	// The session is taken again for each step: an append may have had the
	// store open it anew.
	_, err = session.EndLostSources(ctx, c.kit.Session(), rec.RecordFunc(), opts...)
	try("the sources watched before", err)
	for _, w := range work {
		try("the work "+w.id, agenttool.BackgroundEnd(agenttool.WithCall(ctx, agenttool.Call{ID: w.call}), w.kind, w.id, lostReason))
	}
	_, err = rec.EndOffPath(ctx, c.kit.Session(), lostReason, opts...)
	try("the work off the path", err)
	return answers, errors.Join(errs...)
}

// workKey names one piece of background work: the call that started it, what
// it is and its ID.
type workKey struct{ call, kind, id string }

// openWork is the work entries start and do not end, but for tasks and sources,
// which are session.OpenTasks' and session.OpenSources'.
func openWork(entries []agentsession.Entry) []workKey {
	var order []workKey
	open := map[workKey]bool{}
	for _, e := range entries {
		c, ok := e.(*agentsession.CustomEntry)
		if !ok || c.NS != agenttool.BackgroundNS {
			continue
		}
		var b agenttool.Background
		if json.Unmarshal(c.Data, &b) != nil || b.Kind == agenttool.BackgroundKindTask || b.Kind == agenttool.BackgroundKindSource {
			continue
		}
		w := workKey{c.CallID, b.Kind, b.ID}
		if _, seen := open[w]; !seen {
			order = append(order, w)
		}
		open[w] = b.Phase == agenttool.BackgroundStarted
	}
	var out []workKey
	for _, w := range order {
		if open[w] {
			out = append(out, w)
		}
	}
	return out
}
