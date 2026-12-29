package agentkit

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync/atomic"

	"github.com/ChristopherDavenport/agentmemory"
	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/agentturn/session"
	"github.com/ChristopherDavenport/openresponses"
)

// Control is an agent built over a kit, driven as agentturn's
// [agentturn.Control]: the human plane a front, or a controller that
// answers by rule, holds. It does around each run what a kit's agent
// needs and a bare *agentturn.Agent does not:
//
//   - every run (Prompt, Resume), every queued input and every head
//     move carries the kit's recorder ([ContextWithRecorder]) and its
//     session ID ([session.ContextWithSessionID],
//     [agentmemory.WithSession]), so the verdicts, a tool's question
//     and its answer, memory and skill grants are recorded in, and
//     decided for, the kit's session;
//   - Resume puts the answers through the kit's engine
//     ([agentpolicy.Engine.Release]) first, so a call the engine only
//     held beside another call's ask is released with the batch, and
//     tells the engine how the resumed run went
//     ([agentpolicy.Engine.Resumed]);
//   - Queue, Deliver and Accept write the queued entry before the agent
//     takes the item ([session.Recorder.Queue], [session.Recorder.Deliver],
//     [session.Recorder.Accept]), so it is on the record before they
//     return, an input to an idle agent included;
//   - under [WithQuestionEvents], a question asked while a call of one
//     of its runs goes, a tool's own, a nested call the policy asks
//     about and an MCP server's, is an [agentturn.Question] event to
//     its subscribers, answered with Reply: each run carries its
//     Control ([ContextWithControl]), and the kit's elicitor asks the
//     Control of the run that asks.
//
// It is the composition agentconsole's kitbackend and dax each wrote
// for themselves, written once, from exported calls alone; docs/manual.md
// lists them. Kit.Control builds it.
type Control struct {
	kit   *Kit
	agent *agentturn.Agent

	// seedRun is the run that left pending the calls an agent seeded
	// from the kit's session holds, from the session's run end: the
	// agent reports no run until its first, and the engine keeps what it
	// held under the run that deferred it.
	seedRun string
	// reading is set while the waiting calls are read again.
	reading atomic.Bool
}

var _ agentturn.Control = (*Control)(nil)

// Control returns the agent a as the human plane drives it, a built
// over k: agentturn.New(k.Config(), k.AgentOptions()...) and attached
// with [Kit.Attach]. Call it before the agent's first run; it refuses
// an agent that is running. A kit with a session of its own
// ([WithSession], [WithResumedSession], [WithRecorder]) records every
// run of every Control in that session, since RunContext puts the
// kit's recorder on each, so it serves one conversation. A kit with
// none serves several, each an agent of its own driven through its own
// Control, each run under the [ContextWithRecorder] of its
// conversation's session, which RunContext leaves in place.
//
//   - Under [WithQuestionEvents] the questions a tool asks mid-call
//     are events: the kit's config carries an elicitor that asks the
//     Control of the run the question comes from (the one on its
//     context, [QuestionsFromContext], which RunContext puts there),
//     through that agent's
//     [agentturn.Agent.QuestionElicitor] with the run's recorder's
//     [session.Recorder.Elicitor] around it, by
//     [agentsession.ByHuman] ([Control.Elicitor]). Each conversation's
//     questions reach its own subscribers and no one else's; a run
//     that carries no Control, one started on the agent directly,
//     answers its questions cancelled, by [agentsession.ByPolicy],
//     and asks nobody. Control gives a an elicitor when its config has
//     none. A subscriber that cannot answer a question replies
//     [agenttool.ActionCancel], since the call waits for the reply or
//     for its context to end, and names itself on the reply's context
//     with [agentturn.ContextWithAnswerer], a trigger of its own kind,
//     so the record's answer entry says who answered (its source); the
//     entry's by stays [agentsession.ByHuman], which the elicitor was
//     built with.
//   - Without it the questions go where the kit's config says: to the
//     product's elicitor under [WithToolElicitor], which answers in
//     process, or unasked, agentturn's default, so a host with nobody
//     to answer never waits on one. A host that wants them answered by
//     rule passes WithToolElicitor(agentsession.ByPolicy, fn) with an
//     fn that answers, [agenttool.ActionCancel] for instance.
//   - It hands a the inputs a resumed session owes
//     ([session.Recorder.Requeue]), which the next run takes.
//
// It returns an error when a is running.
func (k *Kit) Control(a *agentturn.Agent) (*Control, error) {
	if a == nil {
		return nil, errors.New("agentkit: control: no agent")
	}
	if a.State().Running {
		return nil, fmt.Errorf("agentkit: control: %w", agentturn.ErrRunning)
	}
	c := &Control{kit: k, agent: a}
	if st, sess := a.State(), k.sess.Load(); st.RunID == "" && len(st.Pending) > 0 && sess != nil {
		c.seedRun = runOfPending(sess, st.Pending)
	}
	if k.questionEvents {
		if cfg := a.Config(); cfg.ToolElicitor == nil {
			k.mu.Lock()
			cfg.ToolElicitor = k.cfg.ToolElicitor
			k.mu.Unlock()
			if err := a.SetConfig(cfg); err != nil {
				return nil, fmt.Errorf("agentkit: control: %w", err)
			}
		}
	}
	if rec := k.Recorder(); rec != nil {
		// Each owed input is on the path already, so its queued event
		// writes nothing; one already handed over is not handed over
		// again.
		rec.Requeue(context.Background(), a)
	}
	return c, nil
}

type controlKey struct{}

// ContextWithControl returns ctx carrying c, the Control a run started
// under it belongs to. [Control.RunContext] puts it on every run, and
// the values of a run's context reach its tools, its hooks and the
// sub-agents its tools run, so a question asked anywhere in the run
// finds the conversation it belongs to.
func ContextWithControl(ctx context.Context, c *Control) context.Context {
	return context.WithValue(ctx, controlKey{}, c)
}

// ControlFromContext returns the Control [ContextWithControl] put on
// ctx.
func ControlFromContext(ctx context.Context) (*Control, bool) {
	c, ok := ctx.Value(controlKey{}).(*Control)
	return c, ok && c != nil
}

// questions is the ToolElicitor [WithQuestionEvents] puts on the kit's
// config: the question goes to the elicitor the run that asks names
// ([ContextWithQuestions]), else to its Control ([ContextWithControl]),
// as an event to that agent's subscribers, and is answered cancelled,
// by the policy, for a run that carries neither. It asks no other
// conversation.
func (k *Kit) questions(ctx context.Context, q agenttool.Elicitation) (agenttool.Answer, error) {
	if ask, ok := QuestionsFromContext(ctx); ok {
		return ask(ctx, q)
	}
	if c, ok := ControlFromContext(ctx); ok {
		return c.Elicitor()(ctx, q)
	}
	cancel := func(context.Context, agenttool.Elicitation) (agenttool.Answer, error) {
		return agenttool.Answer{Action: agenttool.ActionCancel}, nil
	}
	if rec := k.recorderFor(ctx); rec != nil {
		return rec.Elicitor(agentsession.ByPolicy, cancel)(ctx, q)
	}
	return cancel(ctx, q)
}

// Agent is the agent Control drives, for what the contract does not
// carry: its configuration, and SetConfig between runs.
func (c *Control) Agent() *agentturn.Agent { return c.agent }

// Elicitor is the elicitor the kit's questions reach for a run of this
// Control under [WithQuestionEvents]: the agent's QuestionElicitor,
// recorded by the run's recorder, the one on the call's context or the
// kit's, as answered by a person.
func (c *Control) Elicitor() agenttool.Elicitor {
	return c.kit.QuestionsFor(c.agent)
}

// QuestionsFor returns the elicitor a run of a puts its questions to
// under [WithQuestionEvents]: a's [agentturn.Agent.QuestionElicitor],
// so each question is an [agentturn.Question] event to a's subscribers
// answered with Reply, recorded by the run's recorder, the one on the
// call's context or the kit's, as answered by a person
// ([agentsession.ByHuman]). The answer the asking tool gets names that
// decider too, [agenttool.Answer.By] [agenttool.ByHuman], when the
// reply names none, so a tool that passes it on, through MCP or to a
// child agent, does not hand on an answer that names nobody; a reply
// naming its decider keeps it. It is what [Control.Elicitor] returns, for
// a product that drives a by hand: it names it on each run's context
// with [ContextWithQuestions], as [Control.RunContext] does.
func (k *Kit) QuestionsFor(a *agentturn.Agent) agenttool.Elicitor {
	reply := a.QuestionElicitor()
	ask := func(ctx context.Context, q agenttool.Elicitation) (agenttool.Answer, error) {
		ans, err := reply(ctx, q)
		if err == nil && ans.By == "" {
			ans.By = agenttool.ByHuman
		}
		return ans, err
	}
	return func(ctx context.Context, q agenttool.Elicitation) (agenttool.Answer, error) {
		rec := RecorderFromContext(ctx)
		if rec == nil {
			rec = k.Recorder()
		}
		if rec == nil {
			return ask(ctx, q)
		}
		return rec.Elicitor(agentsession.ByHuman, ask)(ctx, q)
	}
}

type questionsKey struct{}

// ContextWithQuestions returns ctx carrying ask, the elicitor the
// questions of a run started under ctx go to under
// [WithQuestionEvents]: the kit's elicitor asks it, and a run with none
// on its context ([QuestionsFromContext]), nor a Control
// ([ControlFromContext]), has its questions answered cancelled.
// [Control.RunContext] puts its Control's ([Kit.QuestionsFor]); a
// product driving an agent by hand puts [Kit.QuestionsFor] of that
// agent. The values of a run's context reach its tools, its hooks and
// the sub-agents its tools run, so a question asked anywhere in the
// run goes to the conversation the run belongs to.
func ContextWithQuestions(ctx context.Context, ask agenttool.Elicitor) context.Context {
	return context.WithValue(ctx, questionsKey{}, ask)
}

// QuestionsFromContext returns the elicitor [ContextWithQuestions] put
// on ctx.
func QuestionsFromContext(ctx context.Context) (agenttool.Elicitor, bool) {
	ask, ok := ctx.Value(questionsKey{}).(agenttool.Elicitor)
	return ask, ok && ask != nil
}

// RunContext puts on ctx what the kit expects of a run it drives: the
// Control itself ([ContextWithControl]) and its elicitor
// ([ContextWithQuestions]), so the run's questions reach this
// conversation's subscribers; the kit's store of kept outputs, under
// [WithKeptOutputs]; the kit's recorder, the session's
// ID for the model calls and for memory a run writes. Prompt, Resume,
// Queue, Deliver, Accept and ContinueFrom use it; a front that starts a run of its own
// on the agent does too. With a recorder of the kit's own it replaces
// any recorder the caller put on ctx; without one it adds the Control
// and its elicitor alone, and a recorder the caller put there
// ([ContextWithRecorder]) stays, which is how one kit with no session
// serves several conversations, each recorded in its own.
func (c *Control) RunContext(ctx context.Context) context.Context {
	ctx = context.WithValue(ctx, runKitKey{}, c.kit)
	ctx = ContextWithControl(ctx, c)
	ctx = ContextWithQuestions(ctx, c.Elicitor())
	if c.kit.outputs != nil {
		ctx = agenttool.ContextWithOutputs(ctx, c.kit.outputs)
	}
	rec := c.kit.Recorder()
	if rec == nil {
		return ctx
	}
	ctx = ContextWithRecorder(ctx, rec)
	ctx = session.ContextWithSessionID(ctx, rec.SessionID())
	// Memory a run writes names the session; the kit cannot put the ID
	// on a context that is the host's.
	return agentmemory.WithSession(ctx, rec.SessionID())
}

// Prompt implements [agentturn.Control]: the agent's Prompt under
// RunContext. A prompt that opens with the outputs of the calls a run
// left pending answers them without a Resume, so what the kit's engine
// held of that run is settled with the run the prompt started: the
// calls its end still lists, those of a run that failed before the
// outputs went in, wait under the new run ([agentpolicy.Engine.Resumed]
// with no answers), and the rest of the old run is forgotten
// ([agentpolicy.Engine.Forget]), since nothing will release them.
//
// The pending calls may wait on nobody, all of them held and none a
// question ([Control.Permissions] lists nothing), as after a restart under
// rules that deny the call a person was asked about. So a prompt that
// answers no call reads them again first ([Control.Reopen]), and when no
// question is left it opens with an output for each: a call the rules deny
// has the policy's refusal, and one they allow does not run because
// somebody said something else, the model reading that it may call it
// again. The outputs are the policy's on the record, and the prompt is
// taken with them or not at all. While a question is left, or while another
// Reopen reads the calls, the agent refuses the prompt,
// [agentturn.ErrInputRequired].
func (c *Control) Prompt(ctx context.Context, items ...openresponses.Item) (*agentturn.RunEnd, error) {
	ctx = c.RunContext(ctx)
	eng := c.kit.Engine()
	if eng == nil || len(items) == 0 || len(c.agent.State().Pending) == 0 {
		return c.agent.Prompt(ctx, items...)
	}
	first, _ := agentturn.Unhide(items[0])
	_, answered := first.(*openresponses.FunctionCallOutput)
	read, err := false, error(nil)
	if !answered {
		if read, err = c.reread(ctx); err != nil {
			return nil, err
		}
	}
	st := c.agent.State()
	was := c.pendingEnd(st)
	var answers []agentturn.Answer
	if read && !st.Running && len(c.Permissions(was)) == 0 {
		if answers, err = c.passOver(ctx, was); err != nil {
			return nil, err
		}
	}
	outs := make([]openresponses.Item, 0, len(answers)+len(items))
	for _, a := range answers {
		outs = append(outs, a.Item())
	}
	end, err := c.agent.Prompt(ctx, append(outs, items...)...)
	if end != nil {
		eng.Resumed(ctx, was, answers, end)
		eng.Forget(was.RunID)
	}
	return end, err
}

// What the model reads for a held call a prompt went past, and why on the
// record.
const (
	passedOverText   = "The call was held and did not run, and the conversation went on. Call it again if it is still needed."
	mayHaveRunText   = "The call was cut off before it finished and may have run; it was not run again, and the conversation went on."
	passedOverReason = "not released: the conversation went on"
)

// passOver is an output for each call of end, none of which waits on a
// person: the engine's refusal, or for a call it would release that the
// prompt went past it.
func (c *Control) passOver(ctx context.Context, end *agentturn.RunEnd) ([]agentturn.Answer, error) {
	ctx = c.deciding(ctx, end.RunID)
	end.Pending = c.kit.withTools(ctx, end.Pending)
	answers, err := c.kit.Engine().Release(ctx, end)
	if err != nil {
		return nil, err
	}
	for i, a := range answers {
		if a.Output != nil {
			continue
		}
		text := passedOverText
		if slices.ContainsFunc(end.Pending, func(p agentturn.PendingCall) bool { return callIDOf(p) == a.CallID && p.MayHaveRun() }) {
			text = mayHaveRunText
		}
		answers[i] = agentturn.Output(openresponses.NewFunctionCallOutput(a.CallID, text)).
			WithBy(agentsession.ByPolicy).WithReason(passedOverReason)
	}
	return answers, nil
}

// Reopen reads the calls that wait on an answer again under the rules in
// force ([agentpolicy.Engine.Reopen]) and gives them to the agent, so
// [Control.Permissions], and [Control.State]'s pending calls, show the
// questions as they are now: with today's reason, without a call the rules
// now deny, and in State with the arguments an approval runs, a stamp of
// this process among them. Call it
//
//   - after the rules changed to stay while a question was open, by
//     [agentpolicy.Engine.SetPolicy] or a grant; the kit changes no policy
//     of its own accord;
//   - for an agent the host seeded with pending calls itself, as under
//     [WithRecorder]. The options [Kit.AgentOptions] and
//     [Kit.ReadAgentOptions] give are read already.
//
// A call it finds denied stays refused, even when the rules change back:
// the question is gone for good. So it is not for rules that change for a
// while, a mode a person enters and leaves with the question still open.
//
// It calls the tools' claims and the hooks folded into the engine under
// ctx, for the calls the rules changed for or the engine does not remember,
// and none otherwise. It runs nothing and records nothing. One call reads at
// a time: another meanwhile, a hook's own among them, returns nil at once
// and changes nothing, so rules that change during a reading may need one
// more. The agent takes the calls only if it still waits on them as they
// were when the reading began; a run that answered them, or was cut off
// with them, wins. In the instant the agent takes them it refuses a run,
// [agentturn.ErrRunning].
//
// Without it [Control.Permissions] lists the questions as last read, which
// the rules may no longer ask, and State the arguments as last read, which
// may carry another process's stamp. [Control.Resume] reads the calls
// itself, refuses one the rules deny, and runs an approval that names no
// arguments with those decided now; one that names them,
// [agentturn.ApproveWith], runs what it names. With a run going, no pending
// call or no engine Reopen does nothing. Nor does it give the agent anything
// when a run, or another hold such as [Control.ContinueFrom]'s, has the agent
// once the calls are read: it returns nil, and the next Reopen, Prompt or
// Resume reads them. The error is ctx's.
func (c *Control) Reopen(ctx context.Context) error {
	_, err := c.reread(ctx)
	return err
}

// reread is Reopen; it reports false when another call is reading.
func (c *Control) reread(ctx context.Context) (bool, error) {
	eng, st := c.kit.Engine(), c.agent.State()
	if eng == nil || st.Running || len(st.Pending) == 0 {
		return true, nil
	}
	if !c.reading.CompareAndSwap(false, true) {
		return false, nil
	}
	defer c.reading.Store(false)
	run := c.pendingRun(st)
	now, err := c.kit.reopen(c.deciding(c.RunContext(ctx), run), run, st.Pending)
	if err != nil {
		return true, err
	}
	// The check and the set are one step, so a run that dispatched a call
	// meanwhile is not undone: the call would be one that never ran.
	err = c.agent.WhileIdle(func() error {
		at := c.agent.State()
		moved := c.pendingRun(at) != run
		if !moved && slices.EqualFunc(at.Pending, st.Pending, waitsAlike) {
			return c.agent.SetPending(now)
		}
		if moved || len(at.Pending) == 0 {
			eng.Forget(run) // nobody will answer them under it
		}
		return nil
	})
	if errors.Is(err, agentturn.ErrRunning) {
		// A run, which answers them and settles them after, or another hold,
		// a head move that sets what the agent waits on itself.
		err = nil
	}
	return true, err
}

// waitsAlike reports whether a and b are one call that waits for one reason,
// not handed to its tool between the two.
func waitsAlike(a, b agentturn.PendingCall) bool {
	return callIDOf(a) == callIDOf(b) && a.Reason == b.Reason && a.Dispatched == b.Dispatched && a.IdempotencyKey == b.IdempotencyKey
}

// pendingEnd is st's pending calls as the end of the run they wait under.
func (c *Control) pendingEnd(st agentturn.State) *agentturn.RunEnd {
	return &agentturn.RunEnd{RunID: c.pendingRun(st), Reason: agentturn.ReasonInputRequired, Pending: st.Pending}
}

// deciding is ctx, a run context, as the engine decided the calls of run
// under it: in the conversation's grant scope, with the tools of that run.
func (c *Control) deciding(ctx context.Context, run string) context.Context {
	return agentturn.ContextWithRunID(agentpolicy.ContextWithGrantScope(ctx, c.kit.GrantScope(ctx)), run)
}

// pendingRun is the run the calls pending in st wait under in the
// engine: the agent's last, or for an agent seeded with them that has
// not run yet, the run that deferred them.
func (c *Control) pendingRun(st agentturn.State) string {
	if st.RunID != "" {
		return st.RunID
	}
	return c.seedRun
}

// Resume implements [agentturn.Control]: the agent's Resume under
// RunContext, with the answers put through the kit's engine. The
// engine is given the calls the agent has pending, as an end of the
// agent's last run ([agentturn.State]), so a call it held is released
// from the decision that deferred it ([agentturn.PendingCall]'s
// Decision, Held set), which a session read back after a restart, or an
// end from a wire, carries as the run's own did. A run that ended
// waiting on held calls alone, which [Control.Permissions] lists
// nothing for, is released by Resume with no answers.
//
// The release reads each call it would let run under the rules in force,
// in the conversation's grant scope ([Kit.GrantScope]), when they are not
// the ones the call was decided under: a call they now deny is refused,
// approved or not, and a held call they now ask about does not run.
//
// The release is in two phases ([agentpolicy.Engine.Release], then
// [agentpolicy.Engine.Resumed] with the end the resumed run returned):
// a Resume that did not start, or stopped with calls still pending,
// leaves the engine holding what it held, and the next Resume, under
// the run ID the agent then reports, releases them again. Answers
// Resume would refuse, one for a call that is not pending and two for
// one call, are refused first, and a pending call nobody answers is
// [agentpolicy.ErrUnanswered]; neither changes anything.
func (c *Control) Resume(ctx context.Context, answers ...agentturn.Answer) (*agentturn.RunEnd, error) {
	ctx = c.RunContext(ctx)
	eng := c.kit.Engine()
	if eng == nil {
		return c.agent.Resume(ctx, answers...)
	}
	st := c.agent.State()
	if err := checkAnswers(st.Pending, answers); err != nil {
		return nil, err
	}
	end := c.pendingEnd(st)
	dctx := c.deciding(ctx, end.RunID)
	end.Pending = c.kit.withTools(dctx, end.Pending)
	// An approved call the engine does not remember, its tool not there when
	// the session was resumed, is read first, so that it runs with the
	// arguments this process decides on and not the ones on the record.
	unread := &agentturn.RunEnd{RunID: end.RunID, Reason: end.Reason}
	for _, p := range end.Pending {
		if _, known := eng.Deferred(end.RunID, callIDOf(p)); !known && slices.ContainsFunc(answers, func(a agentturn.Answer) bool { return a.CallID == callIDOf(p) && a.Output == nil }) {
			unread.Pending = append(unread.Pending, p)
		}
	}
	if _, err := eng.Reopen(dctx, unread); err != nil {
		return nil, err
	}
	answers, err := eng.Release(dctx, end, answers...)
	if err != nil {
		return nil, err
	}
	next, err := c.agent.Resume(ctx, answers...)
	eng.Resumed(ctx, end, answers, next)
	return next, err
}

// checkAnswers refuses answers Resume would refuse, before anything is
// done on their account.
func checkAnswers(pending []agentturn.PendingCall, answers []agentturn.Answer) error {
	seen := map[string]bool{}
	for _, a := range answers {
		if seen[a.CallID] {
			return fmt.Errorf("agentkit: two answers for call %s", a.CallID)
		}
		seen[a.CallID] = true
		if !slices.ContainsFunc(pending, func(p agentturn.PendingCall) bool { return p.Call != nil && p.Call.CallID == a.CallID }) {
			return fmt.Errorf("agentkit: answer for call %s, which is not pending", a.CallID)
		}
	}
	return nil
}

// ErrNoCompaction is the error [Control.Compact] returns for a kit
// configured without [WithCompaction], [WithCompactionModel] or
// [WithCompactor]: there is no transform to fold with.
var ErrNoCompaction = errors.New("agentkit: no compaction is configured, so there is nothing to fold with")

// Compact asks the kit's compaction transform to fold on the next
// request, whatever its budget, with instructions, when not empty, for
// that fold alone ([compact.Transform.FoldNext]): a product's /compact.
// The fold is the one a request over budget makes, kept tail and pins
// included, reported to [WithFoldObserver] and recorded as an automatic
// fold is, and [compact.WithMinFold] still guards it. The next request
// is the agent's next model call: the run in flight's, or the next
// run's, so a host that wants the conversation folded now prompts it.
// A later Compact before that request replaces the instructions. It
// returns [ErrNoCompaction] without a compaction transform. The
// transform is the one of the Control's conversation, [Kit.GrantScope]
// of ctx under [Control.RunContext], so no other conversation's request
// takes the fold.
func (c *Control) Compact(ctx context.Context, instructions string) error {
	return c.kit.compactNext(c.RunContext(ctx), instructions)
}

var _ agentturn.Deliverer = (*Control)(nil)

// Deliver implements [agentturn.Deliverer]: the agent's Deliver under
// RunContext. The items join the run in flight, or, when no run would
// take them, such as one past its last drain, start a run that does
// once that run has ended, unless calls are pending, and Deliver
// returns its end. With a recorder, each item is written as a queued
// entry carrying deliver before the agent takes it
// ([session.Recorder.Deliver]), so a delivery is on the record even if
// the process ends before a run takes it. After a run that ended on a
// terminating result it starts none and returns
// [agentturn.ErrTerminated] with that run's end, unchanged: the items
// wait for the host's next run. While calls are pending it starts none
// either, [agentturn.ErrInputRequired], and the Resume that answers them
// takes the items, so unlike [Control.Prompt] it never starts a run
// that settles what the kit's engine held. That is so too when no pending
// call is a question any more and nobody is left to ask: the items wait
// for the next Prompt or Resume. An abort ([Control.Abort])
// that arrives after the delivery and before a run takes its items
// starts none and returns [agentturn.ErrAborted], wrapping the abort's
// cause, with no end when it found no run to stop: the items stay
// queued for the host's next run (agentturn v0.0.39).
//
// The recorder is the kit's, or, for a kit with no session of its own
// that serves several conversations, the conversation's on ctx
// ([ContextWithRecorder]), as RunContext puts the kit's there.
func (c *Control) Deliver(ctx context.Context, items ...openresponses.Item) (bool, *agentturn.RunEnd, error) {
	ctx = c.RunContext(ctx)
	if rec := RecorderFromContext(ctx); rec != nil {
		return rec.Deliver(ctx, c.agent, items...)
	}
	return c.agent.Deliver(ctx, items...)
}

var _ agentturn.Accepter = (*Control)(nil)

// Accept implements [agentturn.Accepter]: [Control.Deliver] in two
// steps, as agentturn.Agent.Accept is Deliver's. It returns once the
// agent has queued the items, with the [agentturn.Delivery] whose Wait
// gives what Deliver returns, and the agent settles it whether or not
// anyone waits, starting the run that takes the items, when one is
// needed, on RunContext's values, so that run is recorded and decided
// as the kit's are. A view forwarding a person's steer answers once
// the agent has it, and a second steer sent while a quiet tool runs is
// not held behind the first's outcome. With a recorder, the kit's or
// the conversation's on ctx as for Deliver, each item is written as a
// queued entry carrying deliver before the agent accepts it
// ([session.Recorder.Accept]). An error means nothing was delivered.
func (c *Control) Accept(ctx context.Context, items ...openresponses.Item) (*agentturn.Delivery, error) {
	ctx = c.RunContext(ctx)
	if rec := RecorderFromContext(ctx); rec != nil {
		return rec.Accept(ctx, c.agent, items...)
	}
	return c.agent.Accept(ctx, items...)
}

// Queue implements [agentturn.Control]: with a recorder, each item is
// written as a queued entry before the agent takes it, durably, before
// Queue returns ([session.Recorder.Queue]), rather than at the agent's
// queued event. A run in flight reports that event promptly since
// agentturn v0.0.38, but on a goroutine of its own that Queue does not
// wait for, and an idle agent reports it only when its next run starts,
// so an input written only at the event could be lost to a process that
// stops first. The recorder is the kit's, or the conversation's on ctx, as
// for [Control.Deliver].
func (c *Control) Queue(ctx context.Context, mode agentturn.QueueMode, items ...openresponses.Item) error {
	ctx = c.RunContext(ctx)
	if rec := RecorderFromContext(ctx); rec != nil {
		return rec.Queue(ctx, c.agent, mode, items...)
	}
	return c.agent.Queue(ctx, mode, items...)
}

var _ agentturn.Dropper = (*Control)(nil)

// DropQueued implements [agentturn.Dropper]: the agent drops the input
// queued behind its run and returns it, as agentturn.Agent.DropQueued
// does, so a front's cancel can clear what [Control.Queue] and
// [Control.Accept] queued. With a recorder, the kit's or the
// conversation's on ctx as for [Control.Deliver], the drop goes through
// [session.Recorder.Control], which writes it before returning, so a
// session resumed after the cancel does not hand the input back.
func (c *Control) DropQueued(ctx context.Context) (openresponses.Items, error) {
	ctx = c.RunContext(ctx)
	if rec := RecorderFromContext(ctx); rec != nil {
		return rec.Control(c.agent).DropQueued(ctx)
	}
	return c.agent.DropQueued(ctx)
}

// Abort implements [agentturn.Control].
func (c *Control) Abort() { c.agent.Abort() }

// State implements [agentturn.Control]: the agent's State. An agent seeded
// with a session's pending calls has run nothing yet and names no run, so
// RunID is then the run that left the calls pending, the one the kit's
// engine knows them under ([agentpolicy.Engine.Deferred]).
func (c *Control) State() agentturn.State {
	st := c.agent.State()
	if len(st.Pending) > 0 {
		st.RunID = c.pendingRun(st)
	}
	return st
}

// Subscribe implements [agentturn.Control]. A subscriber registered
// after [Kit.Attach] sees an event after the recorder wrote its entry.
func (c *Control) Subscribe(fn func(context.Context, agentturn.Event) error) func() {
	return c.agent.Subscribe(fn)
}

// Reply implements [agentturn.Control]: the agent's Reply. A note
// given with the answer reaches the model, as what the person said,
// after the outputs of the batch the question was asked under, and the
// record. Who answered is the answerer the replier put on ctx with
// [agentturn.ContextWithAnswerer], which the record writes beside the
// answer; the run's trigger, which a Question's own event context
// carries, does not name the answerer, so a reply that names nobody is
// unattributed.
func (c *Control) Reply(ctx context.Context, id string, answer agenttool.Answer) error {
	return c.agent.Reply(ctx, id, answer)
}

// Permission is a call a run left for someone to answer, with the
// policy's question.
type Permission struct {
	Call *openresponses.FunctionCall
	// Reason is the policy's question: the rule that asked, and why.
	Reason string
	// Subject is the part of a compound call it asks about, as the
	// tool's splitter wrote it; empty for a call nothing split.
	Subject string
}

// Permissions are the calls a run that ended for input left for
// someone, each with the policy's question, and not the calls the
// kit's engine only holds beside them, which Resume releases with the
// answers. The question, the part it is about and the held mark are
// the decision's that deferred the call ([agentturn.PendingCall]'s
// Decision, which agentpolicy fills from its verdict and
// agentturn/session reads back from the record), so an end read back
// after a restart or received over a wire gives the same list as one
// the engine decided. A call with no decision, one a Resume approved
// whose batch then failed before the call ran, is read from the
// engine's verdict under the end's run ([agentpolicy.Engine.Deferred]),
// where [agentpolicy.Engine.Resumed] moved it; one the engine does not
// hold either, a call an abort cut off, is listed with no question. It
// is nil for an end that is not [agentturn.ReasonInputRequired], and
// empty for one that waits on held calls alone: Resume with no answers
// releases those, and the next Prompt answers them.
//
// It reads what is known and calls no hook and no claim, so a view may
// poll it. A call pending on the agent is listed as the agent has it, which
// is as [Control.Reopen] last read it, whatever end says of it: after the
// rules changed, call that first.
func (c *Control) Permissions(end *agentturn.RunEnd) []Permission {
	if end == nil || end.Reason != agentturn.ReasonInputRequired {
		return nil
	}
	eng := c.kit.Engine()
	run := end.RunID
	if run == "" {
		run = c.seedRun
	}
	current := map[string]agentturn.PendingCall{}
	for _, p := range c.agent.State().Pending {
		current[callIDOf(p)] = p
	}
	var out []Permission
	for _, p := range end.Pending {
		if now, ok := current[callIDOf(p)]; ok {
			p = now
		}
		if p.Call == nil {
			continue
		}
		perm := Permission{Call: p.Call}
		switch d := p.Decision; {
		case d != nil:
			if d.Held {
				continue
			}
			perm.Reason, perm.Subject = d.Reason, d.Subject
		case eng != nil:
			if v, ok := eng.Deferred(run, p.Call.CallID); ok {
				if v.Held {
					continue
				}
				perm.Reason, perm.Subject = v.Reason, v.Subject
			}
		}
		out = append(out, perm)
	}
	return out
}

// ContinueFrom moves the head to the entry entryID of the kit's
// session with [session.MoveTo]: the recorder is rebased there, and the
// agent is given that branch's transcript, reasoning attribution, the
// person's messages, pending calls and the notes it owes, with every
// call ID the session holds reserved, while [agentturn.Agent.WhileIdle]
// holds it, so no run starts between the check and the move. A leaf
// label is then appended so the move is on the record, for a follower
// and for a session reopened later. The conversation's skill grants are
// ended before the head leaves ([Kit.RevokeSkillGrants]), outside the
// hold, and granted again from the new branch's reads after
// ([Kit.RegrantSkills]), so a tool a skill on the old branch allowed is
// not allowed on the new one. A revocation the session would not record
// fails the move, since the branch left would say the grant is still in
// force, and so does an older verdict write the session lost between
// runs, a product's rule change, which [Kit.RevokeSkillGrants] returns
// once and names as lost between runs. The new branch's grants and the
// leaf label are made under a second hold, so a run that starts in
// between fails the move with [agentturn.ErrRunning].
//
// The target is checked before anything changes: a leaf label, an
// entry on a fork's prefix above its base, and an entry that leaves
// function calls without an output are refused. A failure after
// anything moved puts back the leaf, the agent's state as the record
// holds it there, with [session.MoveTo] to the leaf it had, and the
// grants it had, so the session stays usable. A run that starts after
// the check and before the move fails the move with
// [agentturn.ErrRunning], and the grants are put back.
//
// A context cancelled before the move is refused before anything
// moves. The move and the undo run past a cancel, as the rebase's own
// appends do: a store that blocks blocks them, and the verdict
// observer and the skill grant report the undo calls get a context
// that is never cancelled.
//
// It needs a recorder that writes a store it can open the session
// from, and returns [agentturn.ErrRunning] while a run goes.
func (c *Control) ContinueFrom(ctx context.Context, entryID string) (err error) {
	rec := c.kit.Recorder()
	if rec == nil {
		return errors.New("agentkit: continue from: the kit records no session")
	}
	if entryID == "" {
		return errors.New("agentkit: continue from: no entry")
	}
	fail := func(err error) error { return fmt.Errorf("agentkit: continue from %s: %w", entryID, err) }
	if c.agent.State().Running {
		return agentturn.ErrRunning
	}
	// A move cancelled before it starts moves nothing: past here the
	// move and the undo run past a cancel.
	if err := ctx.Err(); err != nil {
		return fail(err)
	}
	// held is the session the store appends to. The grants' verdicts, a
	// rebase (a run it closes, an input it writes again) and the head's
	// mark all append, and an append the store reports with Reopen
	// replaces the session, so it is taken again after each rather than
	// kept. It is opened past a cancel, as Rebase opens, so the undo
	// still puts the head back when the move was cancelled.
	held := func() (*agentsession.Session, error) {
		return rec.Store().Open(context.WithoutCancel(ctx), rec.SessionID())
	}
	s, err := held()
	if err != nil {
		return fail(err)
	}
	// rehold takes s again, and leaves it as it was when the store
	// will not open the session, so what reads it after still has one.
	rehold := func() error {
		cur, err := held()
		if err == nil {
			s = cur
		}
		return err
	}
	if err := mayRestOn(s, entryID); err != nil {
		return fail(err)
	}
	if calls, err := s.PendingCalls(entryID); err != nil {
		return fail(err)
	} else if len(calls) > 0 {
		return fail(fmt.Errorf("it leaves %d tool call(s) without an output (%s); continue from the answer after it", len(calls), calls[0].Call.Name))
	}

	prevLeaf, prev := s.Leaf(), c.agent.State()
	ctx = c.RunContext(ctx)
	moved := false
	defer func() {
		if err == nil {
			return
		}
		// The undo is cleanup: it runs past a cancel, as Rebase's own
		// appends do, so the store is put back as the agent is.
		ctx := context.WithoutCancel(ctx)
		var errs []error
		if moved {
			// The grants are the new branch's now: end them while the
			// recorder still writes there, off the path the head goes
			// back to.
			if _, rerr := c.kit.RevokeSkillGrants(ctx); rerr != nil {
				errs = append(errs, rerr)
			}
			if rerr := session.MoveTo(ctx, c.agent, rec, prevLeaf); rerr != nil {
				errs = append(errs, rerr)
			} else if rerr := c.agent.SetPending(prev.Pending); rerr != nil {
				// The record has the waiting calls as they were first held.
				errs = append(errs, rerr)
			} else if rerr := rehold(); rerr != nil {
				errs = append(errs, rerr)
			} else if rerr := c.markHead(ctx, rec, s); rerr != nil {
				errs = append(errs, rerr)
			}
		}
		// s follows the store's session wherever it can be opened, so
		// the grants below read the path the head went back to.
		if rerr := rehold(); rerr != nil {
			errs = append(errs, rerr)
		} else if rerr := c.kit.RegrantSkills(ctx, s); rerr != nil {
			errs = append(errs, rerr)
		}
		if len(errs) > 0 {
			err = fmt.Errorf("%w (and putting the head back failed: %w)", err, errors.Join(errs...))
		}
	}()
	// The revocation writes its verdicts to the branch being left; one
	// the session would not record fails the move, and the undo grants
	// again what that branch holds. So does a verdict write the session
	// lost between runs before, which the revocation returns once.
	if _, err := c.kit.RevokeSkillGrants(ctx); err != nil {
		return fail(fmt.Errorf("the revocation before the move: %w", err))
	}
	if err := session.MoveTo(context.WithoutCancel(ctx), c.agent, rec, entryID); err != nil {
		// MoveTo leaves the record and the agent as they were.
		return fail(err)
	}
	moved = true
	// The grants and the head's mark under a second hold, so a run that
	// starts after the move begins with them in place rather than have
	// the mark appended in its middle; one that started between the two
	// holds fails the move with agentturn.ErrRunning.
	if err := c.agent.WhileIdle(func() error {
		if err := rehold(); err != nil {
			return err
		}
		if err := c.kit.RegrantSkills(ctx, s); err != nil {
			return err
		}
		if err := rehold(); err != nil {
			return err
		}
		if err := c.markHead(ctx, rec, s); err != nil {
			return fmt.Errorf("mark the head: %w", err)
		}
		return nil
	}); err != nil {
		return fail(err)
	}
	if eng := c.kit.Engine(); eng != nil && len(prev.Pending) > 0 {
		// The calls the head left behind will not be answered: what
		// the engine held of their run goes with them.
		eng.Forget(c.pendingRun(prev))
	}
	return nil
}

// markHead appends a leaf label at s's leaf, so the move is on the
// record. It writes through the store's agentsession.Writer when it has
// one: a Reopen the store reports for the label replaces the session,
// and the kit's session is then the one the store opened again, as it
// is after a recorder's append through the kit's session.WithReopened.
func (c *Control) markHead(ctx context.Context, rec *session.Recorder, s *agentsession.Session) error {
	mark, err := s.MarkLeaf()
	if err != nil {
		return err
	}
	st := rec.Store()
	w, ok := st.(agentsession.Writer)
	if !ok {
		_, err := st.Append(ctx, rec.SessionID(), mark)
		return err
	}
	r, err := w.Write(ctx, rec.SessionID(), mark)
	if err != nil {
		return err
	}
	// A failed open leaves Session as it was; the store's next Open
	// tries again.
	if k := c.kit; r.Reopen && rec == k.rec {
		if cur := k.sess.Load(); cur != nil && cur.ID() == rec.SessionID() {
			if fresh, err := st.Open(context.WithoutCancel(ctx), rec.SessionID()); err == nil {
				k.sess.Store(fresh)
			}
		}
	}
	return nil
}

// mayRestOn repeats agentsession's rule for where the leaf may rest,
// which it does not export: an entry the session holds that is not a
// leaf label, and, in a fork, not an entry of the prefix above the
// base.
func mayRestOn(s *agentsession.Session, id string) error {
	e, ok := s.Entry(id)
	if !ok {
		return fmt.Errorf("%w: %s", agentsession.ErrNoEntry, id)
	}
	if l, ok := e.(*agentsession.LabelEntry); ok && l.Label != nil && *l.Label == agentsession.LeafLabel {
		return errors.New("a leaf label is a bookmark, not a place to continue from")
	}
	if base := s.Header().Base; base != "" && id != base && s.Prefix(id) {
		return errors.New("it is on the fork's prefix above the base; the fork can only continue from its base or its own entries")
	}
	return nil
}
