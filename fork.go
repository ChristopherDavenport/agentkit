package agentkit

import (
	"context"
	"errors"
	"fmt"

	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	childagent "github.com/ChristopherDavenport/agentturn/tools/agent"
	"github.com/ChristopherDavenport/openresponses"
)

// ErrNoForkRecorder is the error of a [WithForkAgent] child's call when
// neither its context nor the kit carries a recorder: a fork is a
// session that begins from its parent's, and there is none.
var ErrNoForkRecorder = errors.New("agentkit: no recorder writes the conversation, so a fork has no session to begin from")

// ForkConfig returns cfg, the configuration of an agent the kit
// assembled, [Kit.Config] or a product's own change of it, as the
// configuration of a fork of that agent: a child that is the agent
// continued on a branch of its conversation, not an agent of another
// kind. Everything that shapes a request stays as it is, the model, the
// instructions and the hook that renders them, the tool provider, the
// policy's filter and hooks, the guards, the compaction and the
// product's own hooks, so the fork's requests are the parent's with what
// the fork added, and a provider's prompt cache, which is keyed on a
// request's beginning, serves the fork what the parent wrote.
//
// What it takes out belongs to the conversation the fork left, and
// outlives a child:
//
//   - Tasks, KeepTasksOnAbort and RedeliverLate: a child's loop waits on
//     no task and takes no late result, so a call of the fork's is not a
//     task, and what its parent started stays its parent's.
//   - Events and Consent: no event starts a run of a child.
//   - ToolElicitor: a child's questions are its caller's to put, through
//     the elicitor on the call's context, which childagent.WithAskParent
//     also asks the fork's held calls through.
//
// What it keeps, beside everything that shapes a request, is what lets
// the fork send the parent's items as the parent sent them. The fork's
// input opens with its parent's path, which can hold late outputs and
// event items, and a request carries the offer for each, framed by
// FrameLateResult and FrameEvent, which only frame: the loop reads them
// where it builds a request, and neither starts a task or an event, so
// the fork keeps both, and a custom frame of the parent's gives the fork
// the same bytes for the same item, as a provider's cache of the prefix
// needs. PresentRequest stays too: with a recorder it hands back the
// presentations recorded on the fork's path, which opens with the
// parent's, by the writer of the fork's run.
//
// The kit's hooks read the conversation a request belongs to from its
// context, [Kit.GrantScope], so run with the context [WithForkAgent]
// gives a child the fork is one more conversation of the kit: its
// renders, its loaded tools and its grants are its own, begun from what
// its session's path, which opens with its parent's, records.
//
// Three things can still make a fork's request differ from its
// parent's, each because the kit decides it under the conversation's
// scope and a fork's scope is its own: a set granted under the parent's
// scope, an allow or a bare deny a person gave for the session or the
// tools of a skill its parent read, does not filter the fork's tools or
// decide its calls, which are asked about as if nothing was granted; a
// [WithSkillFilter] or a [WithToolFilter] of the
// product's that reads the context sees the child's; and tools loaded
// by tool_search after the fork's base are not the fork's, which holds
// those loaded on its prefix.
func ForkConfig(cfg agentturn.Config) agentturn.Config {
	cfg.Tasks, cfg.KeepTasksOnAbort, cfg.RedeliverLate = false, false, nil
	cfg.Events, cfg.Consent = false, nil
	cfg.ToolElicitor = nil
	return cfg
}

// WithForkAgent offers the kit's own agent, continued on a branch, as a
// tool named name: each call's child is a fork of the conversation the
// call was made in, a session that opens with what the model had seen
// when it made the call and takes the call's items as its first input
// after that. Where [WithChildAgent] offers an agent of the product's
// with a configuration of its own, a fork has no configuration of its
// own to give: it runs under [ForkConfig] of [Kit.Config] as it stands
// when the call is made, so its instructions, its tools and its model
// are its parent's and its first request is its parent's request and one
// message more.
//
// call decides each call's items from its arguments, whose schema is
// reflected from T as childagent.WithCallConfig does, and has the last
// word on the configuration: it receives the fork's configuration and
// returns the one the call runs under, with the product's own changes of
// [Kit.Config] made again, a model switched since New, a turn limit, a
// BeforeToolCall that holds a child to less than its parent. The
// configuration's Name and Description are the tool's: whatever call
// returns there is replaced. A change to what a request begins with,
// its tools or its instructions, gives up the parent's cache.
//
// The child is forked with [session.Recorder.ForkCall] of the recorder
// the parent's run records into, the one [ContextWithRecorder] put on
// its context or the kit's own: the child's session has the parent's as
// its base, before the response that made the call, and the parent's
// subsession link names it. A fork of a fork is anchored in the fork.
// Without a recorder a call fails with [ErrNoForkRecorder]. The kit
// binds the child's observer, run context and, with a recorder of its
// own, record, as [WithChildAgent] does, so a call in flight when the
// process stopped continues its child after a restart.
//
// opts are the kit's choices for the child. [ChildParts] is refused: a
// fork's parts are its parent's. So is [ShareGrantScope]: the fork runs
// the kit's own hooks, which under [WithSkillGrantScope] end a
// conversation's skill grants at its next message, and a fork's first
// message under its parent's scope would end its parent's.
// [ChildAgentOptions] passes
// agentturn/tools/agent's options, applied after the kit's; a
// childagent.WithCallConfig, WithArgs or WithFork among them replaces
// the kit's, and the child is then no fork of the kit's making.
//
//	agentkit.WithForkAgent("fork", "Continue this conversation on a branch.",
//		func(ctx context.Context, in struct {
//			Input string `json:"input"`
//		}, cfg agentturn.Config) (agentturn.Config, openresponses.Items, error) {
//			cfg.MaxTurns = 40
//			return cfg, openresponses.Items{openresponses.UserText(in.Input)}, nil
//		},
//		agentkit.ChildAgentOptions(childagent.WithAskParent()))
func WithForkAgent[T any](name, description string, call func(ctx context.Context, args T, cfg agentturn.Config) (agentturn.Config, openresponses.Items, error), opts ...ChildOption) Option {
	var c childSettings
	for _, o := range opts {
		if o != nil {
			o(&c)
		}
	}
	return func(s *settings) {
		s.deferTools = append(s.deferTools, deferred{
			kind: "WithForkAgent",
			name: name,
			fn: func(k *Kit) ([]agenttool.Tool, error) {
				if call == nil {
					return nil, errors.New("no function decides a call's items")
				}
				if len(c.parts) > 0 {
					return nil, errors.New("ChildParts: a fork's instructions are its parent's, parts and all")
				}
				if c.share {
					return nil, errors.New("ShareGrantScope: a fork's grant scope is its own")
				}
				all := make([]childagent.Option, 0, len(c.opts)+5)
				all = append(all,
					childagent.WithCallConfig(func(ctx context.Context, args T, _ agentturn.Transcript, _ agentturn.Config) (agentturn.Config, openresponses.Items, error) {
						cfg, items, err := call(ctx, args, ForkConfig(k.Config()))
						cfg.Name, cfg.Description = name, description
						return cfg, items, err
					}),
					childagent.WithFork(k.forkCall),
					childagent.WithObserver(k.observeChildCall),
					childagent.WithRunContext(k.childContext(false)))
				if k.rec != nil {
					all = append(all, childagent.WithRecord(k.childRecord))
				}
				all = append(all, c.opts...)
				return []agenttool.Tool{k.childTool(childagent.New(agentturn.Config{Name: name, Description: description}, all...))}, nil
			},
		})
	}
}

// forkCall is the fork hook [WithForkAgent] gives its child,
// childagent.WithFork: the [session.Recorder.ForkCall] of the recorder
// the parent's run records into, as [Kit.childRecord] reads it.
func (k *Kit) forkCall(ctx context.Context, call agenttool.Call, cfg agentturn.Config) ([]agentturn.Option, error) {
	rec := k.recorderFor(ctx)
	if rec == nil {
		return nil, fmt.Errorf("%w (agent %q)", ErrNoForkRecorder, cfg.Name)
	}
	opts, err := rec.ForkCall(ctx, call, cfg)
	if err != nil {
		return nil, err
	}
	k.seedFork(ctx, rec, call.ID)
	return opts, nil
}
