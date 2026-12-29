# The manual path

The kit's one rule is that `Config()` returns a plain
`agentturn.Config`, every field of which a product could have set by
hand, with the same values, by calling the same exported functions.

The test of the rule is this document. For every field of
`agentturn.Config` the kit sets, there is a line here naming the
exported call a product would write instead, and
`TestEveryFieldTheKitSetsIsDocumented` fails if the kit sets a field
this document does not name. `TestTheManualPathIsTheSamePath` writes
the manual side out for a full configuration and compares it to the
kit's.

If a line here ever has to say "and then something the kit does
privately", the kit has become a framework and the rule is broken.

The blocks below are written against the versions the README's table
names, and need agentturn and agentturn/session **v0.0.15 or later**.
The fold block relies on `compact.WithOnFold` adding a callback, which
v0.0.14 brought, and the resume on `session.CompactOptions` and the
reasoning attribution `session.AgentOptions` returns, which v0.0.15
did. agentpolicy v0.0.10 and agentmemory v0.0.9 require v0.0.15, so a
product on the siblings without the kit selects it; one that pins an
older agentpolicy runs `go get github.com/ChristopherDavenport/agentturn@v0.0.15`.
At v0.0.13 a product's `WithOnFold` after the recorder's replaces it,
and no fold is recorded.

## The fields

| field | the kit's option | what a product writes instead |
|---|---|---|
| `Name`, `Description` | `WithName` | assign them |
| `Model`, `ModelName` | `WithModel` | assign them; the kit builds no adapter, so a model that is an `openresponses.ClientAdapter` over a provider's own API is the product's `client.AsAdapter(openresponses.WithIssuer(name))`, which leaves out an item another issuer stamped that the loop keeps (`Config.Model`'s doc; openresponses v0.0.24) |
| `Request`, `RequestExtra`, `Reasoning`, `Text`, `MaxTurns`, `Filter` | `WithRequest`, `WithRequestExtra`, `WithReasoning`, `WithText`, `WithMaxTurns`, `WithFilter` | assign them; the kit copies them through and owns no member of any |
| `Retry`, `ToolExecution`, `MaxParallelTools` | `WithRetry`, `WithToolExecution`, `WithMaxParallelTools` | assign them; the kit contests none of them and reads none of them |
| `Instructions` | `WithInstructions`, `WithSkills`, `WithMemory`, `WithMemoryServer`, `WithMemoryArchive`, `WithAgentsMD`, `WithPart`, `WithMCP`, `WithMCPRemote`, `WithDeferredMCP`, `WithTrustedMCPInstructions`, `WithToolSearch` | `strings.Join` of the four blocks, each MCP server's instructions part and each `WithPart` part's first render, in the order of [ordering.md](ordering.md) — see below |
| `Tools` | — | the kit never sets it; it sets `ToolProvider`, which the loop reads in its place |
| `ToolProvider` | `WithTools`, `WithSkills`, `WithSkillFilter`, `WithMemory`, `WithMemoryServer`, `WithMemoryFilter`, `WithMemoryArchive`, `WithSessionSearch`, `WithMCP`, `WithMCPRemote`, `WithDeferredMCP`, `WithMCPResourceTools`, `WithChildAgent`, `WithDeferredTools`, `WithToolProvider`, `WithToolFilter`, `WithToolWrap`, `WithToolSearch`, `WithPolicy` | `append` the slices, wrap each tool, split off the held ones through `search.Offer`, and wrap the list in `engine.ToolProvider` — see below |
| `BeforeTurn` | `WithSkillGrantScope`, `WithSkills`, `WithInstructionRefresh`, `WithMemoryServer`, `WithMemoryFilter`, `WithBeforeTurn` | `agentturn.ChainBeforeTurn(revokeOnUserMessage, takeSkillMessages, kit.MemoryNote, yours...)`, `kit.MemoryNote` only under a held `Refresh` or over a [memory server](#a-store-an-mcp-server-holds-withmemoryserver) — see below |
| `BeforeModelCall` | `WithMemory`, `WithMemoryServer`, `WithMemoryFilter`, `WithPart`, `WithSkillFilter`, `WithGuards`, `WithPolicy`, `WithSkillGrants`, `WithVerdictObserver`, `WithBeforeModelCall` | `agentturn.ChainBeforeModelCall(instructions, chain.BeforeModelCall(), yours...)` — see below |
| `BeforeToolCall` | `WithPolicy`, `WithMemory`, `WithMemoryServer`, `WithSkillGrants`, `WithSkillGrantScope`, `WithBeforeToolCall` | `agentturn.ChainBeforeToolCall(keepSaveBase, decide)`, `decide` being `engine.BeforeToolCall()` under the call's grant scope, the engine built with `agentpolicy.WithHooks(refuseEndedGrant, yours...)`; with `WithEngine` or no policy, `yours...` after the engine and no `refuseEndedGrant` — see below |
| `BeforeRelease` | `WithPolicy`, `WithEngine` | a function that returns `engine.Release(ctx, end, answers...)` under the call's grant scope, `agentpolicy.ContextWithGrantScope(ctx, kit.GrantScope(ctx))`, which answers the calls held beside an asked one and refuses what the rules now deny. For a Resume, a front's, a child agent's or the host's own, the context also names `end.RunID`, an approved call the engine does not remember goes through `engine.Reopen` first, and `settled` is `engine.Resumed`. For a call accepted when asked in its run, `agentturn.RunIDFromContext(ctx)` being `end.RunID`, there is no `settled`. The answers of a `Control.Resume` are returned as given, since it has done all that |
| `AfterToolCall` | `WithAfterToolCall` | `agentturn.ChainAfterToolCall(yours...)`, in the order given, or the one hook alone; the kit adds none of its own |
| `OutputGuard` | `WithGuards`, `WithOutputGuard` | `agentturn.ChainOutputGuard(chain.OutputGuard(), yours...)` |
| `ShouldStopAfterTurn` | `WithGuards`, `WithShouldStopAfterTurn` | `agentturn.ChainShouldStopAfterTurn(chain.ShouldStopAfterTurn(), yours...)` |
| `Transform` | `WithCompaction`, `WithCompactionModel`, `WithCompactor`, `WithTransform`, `WithFoldObserver` | `agentturn.ChainTransform(yours, compact.NewLocal(model, compact.WithModelOfRequest(), compact.WithOnFold(fold), compact.WithEventFrame(frame), compact.WithBudget(n), theirs...).Transform)` (`compact.WithEventFrame(frame)` only under `WithEventFrame`, where `frame` is its function, so a fold the loop does not call frames events as the requests do; `compact.WithModel(name)` in its place under `WithCompactionModel`), or `compact.New(compactor, ...)` with the same options for `WithCompactor`, where `fold` is `rec.Fold` and then the observer; `Control.Compact(ctx, instructions)` is `t.FoldNext(instructions)` on the conversation's transform, kept beside the config, so the next request folds whatever its budget; each conversation folds through a transform of its own built with the same options, picked per call by `scopeOf(ctx)`, at its own budget (`Kit.SetCompactionBudgetFor`) or the kit-wide one — see below |
| `Tasks`, `KeepTasksOnAbort`, `FrameLateResult` | `WithTasks`, `WithKeepTasksOnAbort`, `WithLateResultFrame` | assign them; the kit copies them through (experimental, agenttool RFC 0002) |
| `RedeliverLate` | `WithTasks` with a session | `rec.Redeliver`, so a late result queued without a run is recorded first; without a session the kit leaves it nil, and the agent queues it with `Agent.Redeliver` |
| `Events`, `Consent`, `FrameEvent` | `WithEvents`, `WithEventFrame` | `observe, consent := agentkit.VerdictConsent(own...)`; `Events` is `true`, `Consent` is `consent`, and `observe` goes ahead of yours in the engine's observers, `agentpolicy.WithObserver(observe)` then `agentpolicy.WithObserver(yours)`, so a call a person approved has consent `person` and one a rule from a source in `own` allowed has `rule:<source>`, whether the verdict allowed it or held it beside a call that is asked about; `FrameEvent` is copied through (experimental, agenttool RFC 0002) |
| `PresentRequest` | `WithPresentRequest` (and `WithSession`, `WithResumedSession`, `WithRecorder`, `ContextWithRecorder` for the recorder) | `agentturn.ChainPresentRequest(func(ctx, req) { if rec := recorderFor(ctx); rec != nil { rec.PresentRequest(ctx, req) } }, yours...)`, where `recorderFor` is `agentkit.RecorderFromContext(ctx)`, else `kit.Recorder()`: the hook of the recorder of the conversation the request is for goes first, so it puts that conversation's recorded presentations back on the request, and then the product's, which sees the request with them; set always, whether or not tasks or events are on and whether or not the kit has a recorder of its own, since a kit serving conversations through `ContextWithRecorder` has none; with no recorder on the context or the kit it does nothing |
| `OnWatchError` | — | the kit never sets it: watched sources are the product's, started with `agent.Watch`, so the product assigns it (experimental, agenttool RFC 0002) |
| `AskTaskQuestions`, `TaskQuestionPoll` | — | the kit never sets them: the product assigns them (experimental, agenttool RFC 0002) |
| `EventDataBytes` | — | the kit never sets it: the loop's default (`agentturn.EventDataBytesDefault`) bounds an event's data, and a product that wants another bound assigns it (experimental, agenttool RFC 0002) |
| `ToolRecorder` | `WithSession`, `WithResumedSession`, `WithRecorder` | `rec.RecordFunc()`; without a session the kit leaves it nil, and the loop honours a recorder the product installs with `agenttool.ContextWithRecorder` on the prompt's context |
| `ToolElicitor` | `WithToolElicitor`, `WithQuestionEvents` | under `WithToolElicitor`, a function that calls `rec.Elicitor(by, fn)` for the run's recorder, `recorderFor(ctx)` below, and `fn` without one; under `WithQuestionEvents`, a function that asks the elicitor the run's context names, `ask, ok := agentkit.QuestionsFromContext(ctx)` then `ask(ctx, q)`, else the Control on it, `c, ok := agentkit.ControlFromContext(ctx)` then `c.Elicitor()(ctx, q)` (both `kit.QuestionsFor(agent)`: a function over `agent.QuestionElicitor()` by `agentsession.ByHuman`, whose answer sets `Answer.By` to `agenttool.ByHuman` when the reply names no decider, so questions are events the front answers with `agent.Reply`), and with neither answers `agenttool.ActionCancel` through `rec.Elicitor(agentsession.ByPolicy, …)`; it also dials the MCP servers as `WithToolElicitor` does, with `mcpclient.WithElicitation()`. Without either the kit leaves it nil: an elicitor on the prompt's context applies, and with none a tool's question goes unasked. The loop asks the same elicitor about a nested call a tool makes with `agenttool.Invoke` that the policy defers (agentturn v0.0.35, RFC 0001 Nested calls), and never one the invoking tool put on its own context, so a nested call's approval reaches the product only through this field or an elicitor on the prompt's context. `Kit.Control(agent)` gives an agent whose config has none the kit's |

`chain` in the rows above is one `guard.Chain{Guards: gs, Observer:
observe}`, where `observe` is the verdict observer described under
[`BeforeModelCall`](#beforemodelcall-in-full). With no recorder and no
`WithVerdictObserver` the observer does nothing, and the chain is what
the package functions `guard.BeforeModelCall(gs...)` and friends build.

`recorderFor(ctx)`, in the blocks below, is the recorder a run records
into: the one a front put on the run's context, then the kit's own,
then none.

```go
recorderFor := func(ctx context.Context) *session.Recorder {
	if r := agentkit.RecorderFromContext(ctx); r != nil { // your own key, without the kit
		return r
	}
	return rec // WithSession, WithResumedSession or WithRecorder; nil without
}
```

A front that serves one kit to many conversations, a session each,
prompts each run with `agentkit.ContextWithRecorder(ctx, convRec)`.
The engine, the guards and the hooks are bound once, so a recorder a
front sets with `SetConfig` cannot reach them. The context is the one
thing every one of them is handed. A product without the kit puts the
recorder on the context under a key of its own and reads it the same
way.

A field no option named is left at its zero value, so the loop's own
default applies. `chain1` returns the one hook unchanged when there is
one, so a field only one layer contested holds that layer's function
and not a chain around it.

## `Instructions`

```go
cat, _ := agentskill.DiscoverDirs(dirs...)
chain, _ := agentsmd.Chain(cwd, opts)
block, manifest, _ := agentmemory.Render(ctx, store, scopes)

cfg.Instructions = strings.Join([]string{
	prompt,
	cat.Prompt() + "\n\n" + cat.Usage(),
	block + "\n\n" + agentmemory.Usage(memToolOpts...), // the tools' options, below
	agentsmd.Render(chain.Files),
}, "\n\n")
```

With `WithGuards` the text is not that join but the guards' pass over
each of its parts, the same pass each turn's hook makes
([below](#beforemodelcall-in-full)):

```go
layers := []agentsession.InstructionPart{
	{ID: "product", Text: prompt},
	{ID: "skills", Text: cat.Prompt() + "\n\n" + cat.Usage()},
	// one part per agentmemory.RenderParts piece, then memory-usage
	{ID: "agentsmd", Text: agentsmd.Render(chain.Files)},
}
first, err := guardParts(ctx, guard.Chain{Guards: guards}, layers)
if err != nil {
	return err // names the part: "instructions/memory/user/aws: ..."
}
cfg.Instructions = agentsession.JoinInstructions(first)
```

`guardParts` is the loop in the `BeforeModelCall` block, and `first` is
kept: it is what the parts function falls back to
([`partsFor`](#what-the-kit-does-that-no-line-here-covers)). The
recorder settles a run's first config entry from `cfg.Instructions`
before any hook runs, so without this pass a secret `guard.Redact` keeps
from the model is written to the session in that entry. There is no
observer on this pass: there is no run to record a verdict under, and
the first turn's pass reports the same verdicts.

`"\n\n"` is `agentkit.Separator`, which is `agentsession.PartSeparator`:
the session format's own, so the joined text of `Kit.Parts()` is what
the request carried and what its hash covers.

The kit holds the memory block as parts, `agentmemory.RenderParts`, one
part per piece, each with the piece's trust as
`&agentsession.Trust{Reads: labels}` (the labels as strings), and
`agentmemory.Usage(memToolOpts...)`, with an empty trust, as `memory-usage`
(`agentkit.PartMemoryUsage`) after them, an ID outside the `memory`,
`memory/…` and `memory:…` space agentmemory reserves to its renderer.
`agentmemory.Render` is `RenderParts` joined with the same separator, so
the text above is unchanged; the parts are what `Kit.Parts` and the
recorder see, so a write to one entry is recorded as that entry's part
and the summary. The scopes rendered are `WithMemory`'s and then any
`WithMemoryReadScopes` it does not name. `WithMemoryArchive`'s
scopes are never rendered: they join the writable scopes
`agentmemory.Tools` is built over, with `agentmemory.WithArchive` naming
them, so `memory_search` finds them and the writers but `memory_save`
reach them, and the usage paragraph ends with a sentence
naming them as an archive the block never shows. A scope
`WithMemoryRender(agentmemory.WithScopeIndex(scope))` renders as an
index holds its entries as index entry parts: the manifest lists them
under `Omitted` with `agentmemory.OmitIndex`, and they are parts, so
`Kit.Omitted` leaves them out. Every other omitted entry is sized by
`len(agentmemory.EntryPartFor(e, bound, renderOpts...).Text) +
len(agentkit.Separator)`, the part it would have added, an index entry
part in an index scope.

`cwd` and `opts` are `WithAgentsMD`'s, and `opts` is passed to
`agentsmd.Chain` verbatim. A product whose project is not on the host's
file system, such as a container or a remote workspace, sets
`opts.FS` to that workspace's `fs.FS`; the path and `opts.Root` are
then names in it, `"."` its root, each file's `Path` is its name there,
and `opts.Extra` stays OS paths:

```go
opts := agentsmd.Options{FS: ws.FS(), Root: "."}
chain, _ := agentsmd.Chain(".", opts) // or a sub-directory's name
```

which is the chain `agentkit.WithAgentsMD(".", opts)` reads.

`dirs` are `WithSkills`' and `WithOptionalSkills`' in the order given;
an optional one is passed over when `agentskill.Dir` fails with
`fs.ErrNotExist`, and refused otherwise, as a `WithSkills` one always
is.

`cat.Usage()` is appended only when `cat.Tool()` is offered, since it
tells the model to reach the listed skills through that tool.
`WithoutSkillTool` drops both. `agentmemory.Usage(memToolOpts...)` is always appended
to a memory block that is sent, since `WithMemory` offers
`agentmemory.Tools`; a block the budget drops takes it along, and the
writes with it: the request that block was dropped from is not offered
`memory_save`, `memory_patch`, `memory_forget` or `memory_insert`
(`agentmemory.WriteTools()`), and the run refuses a call of one where
it is decided, before any policy asks a person, and again when a call
decided before the drop runs (below).

Under `WithInstructionBudget`, the layers that take a bound are given
one: `agentsmd.Options.RenderedBudget` and `agentmemory.WithMaxTotalBytes`, in
the allocation [ordering.md](ordering.md) argues for, the memory
block's bound less the usage paragraph, which cannot be bounded. Both are
exported, and a product that wants to spend the budget differently sets
them itself and leaves the kit's budget at zero.

Under `WithMemoryFilter(keepMemory)` the memory tools are in the list only
where `keepMemory(ctx)` is true, and each also refuses a call where it is
false, for a list fixed before.

A child the host starts itself, a memory pass after a turn, is no
tool: `Kit.StartChild(ctx, spawnID)` is `rec.StartChild(ctx, spawnID)`
of `recorderFor(ctx)`, `Kit.ContinueChild` is `rec.ContinueChild`, each
followed by `agentkit.ContextWithRecorder` and the same memory session
and grant scope the run context below adds, with the spawn ID standing
for the call ID; `Kit.AttachChild(agent)` is the observer below as a
subscription, `agent.Subscribe(func(ctx, ev) error { recorderFor(ctx).Observe(ctx, ev); return nil })`.

A sleep-time pass is built from a kit configured for the pass, its own
model, tools and policy, `WithRecorder(rec)` with the conversation's
recorder: the pass's agent runs that kit's config, so its memory writes
are decided by that kit's engine, under the pass's own grant scope, and
refused when its own render dropped the block. A pass that should see
what it did before is seeded from the child session,
`session.AgentOptions(childSession, rec.ReadOptions()...)`, the session
`session.SessionIDFromContext` of the context `ContinueChild` returns
names; one seeded with nothing starts each pass afresh.

The pass's agent is prompted directly with the context `StartChild` or
`ContinueChild` returns, `agent.Prompt(ctx, items...)` with
`Kit.AttachChild(agent)` observing it, never through the pass kit's
`Control`: `Control.RunContext` puts `agentkit.ContextWithRecorder(ctx, rec)`,
`session.ContextWithSessionID(ctx, rec.SessionID())` and
`agentmemory.WithSession(ctx, rec.SessionID())` on every run, and on a
kit built `WithRecorder(rec)` the conversation's recorder that names
the conversation's session, so the pass's memory writes would be
journaled under the foreground session, and its grant scope, which
`RunContext` leaves, would still be the child's.

## `ToolProvider`

```go
tools := append([]agenttool.Tool(nil), productTools...)
tools = append(tools, childagent.New(childCfg,
	childagent.WithObserver(func(ctx context.Context, ev agentturn.Event) {
		if r := recorderFor(ctx); r != nil {
			r.Observe(ctx, ev)
		}
	}),
	childagent.WithRunContext(func(ctx context.Context, callID string) context.Context {
		parent := scopeOf(ctx) // below
		child := callID
		if r := recorderFor(ctx); r != nil {
			ctx = r.ChildContext(ctx, callID)
			if id := session.SessionIDFromContext(ctx); id != "" {
				child = id
				if withMemory {
					ctx = agentmemory.WithSession(ctx, id)
				}
			}
		}
		// Whenever there is an engine: the child's own grant scope, under
		// its conversation's, so a set granted to the conversation does not
		// decide the child's calls, and a record of whose child it is, so
		// Kit.RevokeSkillGrants ends the sets under it with the
		// conversation's. Under WithSkillGrants also the parent's
		// user-message mark, so the conversation's next message ends its
		// grants.
		return agentpolicy.ContextWithGrantScope(ctx, parent+"/"+child)
	}),
	// With a recorder of the kit's own (rec != nil): a call run again
	// under its key after a restart continues the child from the record
	// the observer wrote, rather than starting it afresh.
	childagent.WithRecord(func(ctx context.Context, call agenttool.Call, cfg agentturn.Config) (*childagent.Record, error) {
		return recorderFor(ctx).ChildRecord(ctx, call, cfg)
	})))
// The catalogue's tool as it stands: ReloadSkills puts another
// catalogue's in its place, and every run sees it from its next call.
// agenttool.Follow answers the facts claim, and every other property,
// from the tool in force as well as the call, so a WithFileClaim claim
// is the reloaded catalogue's (agenttool v0.0.29).
skillTool := agenttool.Follow(func() agenttool.Tool {
	return currentTool() // currentCat().Tool(skillToolOpts...), kept beside the catalogue, under a lock
})
if keep != nil { // WithSkillFilter: each call, and its claim, on the catalogue keep leaves on the call's context
	forCtx := func(ctx context.Context) agenttool.Tool {
		filtered := &agentskill.Catalog{Shadowed: currentCat().Shadowed, Problems: currentCat().Problems}
		for _, sk := range currentCat().Skills {
			if keep(ctx, *sk) {
				filtered.Skills = append(filtered.Skills, sk)
			}
		}
		return filtered.Tool(skillToolOpts...)
	}
	var opts []agenttool.Option
	if agenttool.IsFactual(skillTool) { // agentskill.WithFileClaim
		opts = append(opts, agenttool.WithFacts(func(ctx context.Context, args json.RawMessage) (agenttool.Facts, error) {
			f, _, err := agenttool.FactsOf(ctx, forCtx(ctx), args) // a hidden name claims the call alone
			return f, err
		}))
	}
	// Not agenttool.Wrap, which answers the claim from the whole catalogue.
	skillTool = agenttool.NewFunc(skillTool.Name(), skillTool.Description(), skillTool.Parameters(),
		func(ctx context.Context, call agenttool.Call) (agenttool.Result, error) {
			return forCtx(ctx).Execute(ctx, call)
		}, opts...)
}
tools = append(tools, skillTool)

// The memory tools are one tool set, so agentmemory's record of a
// session's own writes sees all of them. Each write is run against the
// render its call was composed from: saveBase[call], kept by
// keepSaveBase when the call was decided, then rendered[run], which the
// BeforeModelCall hook keeps, then the manifest in force on the run's
// session's path at the call. A save or a forget in a run that finds
// none of them is refused; a patch or an insert runs on no render, the
// empty manifest, and a call outside any run takes the last. WithRendered takes no context, so the writes take
// turns, a channel holding one token, from before each call until
// agentmemory reads the call's render from writing, the first thing a
// write does; the store write runs beside the others.
memToolOpts := []agentmemory.ToolOption{
	agentmemory.WithReadScopes(read...),          // WithMemoryReadScopes
	agentmemory.WithArchive(archive...),          // WithMemoryArchive, which are among writable
	agentmemory.WithIndexScopesOf(renderOpts...), // WithMemoryRender's index scopes: memory_read in every request
	// then WithMemoryTools' options
}
memTools := agentmemory.Tools(store, writable, append([]agentmemory.ToolOption{
	agentmemory.WithRendered(func() agentmemory.Manifest { // the block the model read
		if w := writing; w != nil { // under a lock
			writing = nil
			<-turn // the read gives the turn back
			return w.man
		}
		return last
	}),
}, memToolOpts...)...)
// With no index scope, memory_read comes from a set built WithRead and is
// offered only while the conversation's last render dropped the block
// (the provider, below), and taken out of a request whose own render shows it
// (BeforeModelCall).
reader := agentmemory.ReadTool
if !slices.ContainsFunc(memTools, func(t agenttool.Tool) bool { return t.Name() == agentmemory.ReadTool }) {
	reader = agentmemory.SearchTool
	for _, t := range agentmemory.Tools(store, writable, append(memToolOpts, agentmemory.WithRead())...) {
		if t.Name() == agentmemory.ReadTool {
			memTools = append(memTools, t)
		}
	}
}
for i, t := range memTools {
	if !slices.Contains(agentmemory.WriteTools(), t.Name()) {
		continue
	}
	memTools[i] = agenttool.Wrap(t, func(ctx context.Context, call agenttool.Call) (agenttool.Result, error) {
		key := sessionID(ctx) + "\x00" + call.ID // a call ID names a call in one conversation
		run := agentturn.RunIDFromContext(ctx)
		r, ok := saveBase[key]
		if ok {
			delete(saveBase, key)
		} else if run != "" {
			r, ok = rendered[run]
		} else {
			r, ok = render{man: last, dropped: lastDropped}, true
		}
		if !ok {
			if m, found := manifestAtCall(ctx, call.ID); found { // below
				r, ok = render{man: m, dropped: m.Dropped()}, true
			}
		}
		switch {
		case ok && r.dropped:
			// The request did not offer the write, and the model was
			// shown no block to write over.
			return agenttool.Result{}, errMemoryDropped // agentmemory.ErrBlockDropped
		case !ok && t.Name() == agentmemory.SaveTool:
			return agenttool.Result{}, errSaveBase(reader) // "... read the entry with <reader> and save again"
		case !ok && t.Name() == agentmemory.ForgetTool:
			return agenttool.Result{}, errForgetBase(reader) // "... read the entry with <reader>, and forget it again ..."
		case !ok:
			r.man = agentmemory.Manifest{} // a patch or an insert: no render, not another conversation's
		}
		select { // wait for the turn, or for the call's end
		case turn <- struct{}{}:
		case <-ctx.Done():
			return agenttool.Result{}, context.Cause(ctx)
		}
		w := &pendingWrite{man: r.man}
		writing = w
		defer endWrite(w) // gives the turn back if the call returned before reading it
		return t.Execute(ctx, call)
	})
}
tools = append(tools, memTools...)
// WithSessionSearch: conversation_search over the run's recorder's
// store, agentsession.Search with the calling session left out.
tools = append(tools, agentkit.SessionSearchTool(recorderFor, searchOpts...))
for i, t := range tools {
	tools[i] = wrap(sourceOf(t), t) // WithToolWrap
	if t.Name() == agentskill.ToolName {
		tools[i] = grant(tools[i]) // WithSkillGrants, outside the product's wrapper
	}
}

offered := engine.ToolProvider(func(ctx context.Context) []agenttool.Tool {
	list := append(tools, remote.Tools()...) // the MCP list per turn
	list = append(list, remote.ResourceTools()...) // WithMCPResourceTools: none for a server without resources
	if run := agentturn.RunIDFromContext(ctx); run != "" {
		unions[run] = byName(list) // for lookup, below
	} else {
		own = byName(list)
	}
	if reader == agentmemory.SearchTool && !droppedOf(ctx, scopeOf(ctx)) { // the conversation's last render; with none, its session's last recorded one under ContextWithRecorder, else New's
		// memory_read only once a render has dropped the block, so the
		// configuration the recorder writes at a run's start, which runs
		// no BeforeModelCall, is the first request's: a request whose
		// own render first drops the block offers memory_search alone,
		// and the next one memory_read.
		list = slices.DeleteFunc(slices.Clone(list), func(t agenttool.Tool) bool { return t.Name() == agentmemory.ReadTool })
	}
	return list
})
cfg.ToolProvider = func(ctx context.Context) []agenttool.Tool {
	// Under WithSkillGrants the engine's offer filter reads the grant
	// scope of the conversation off the context it is consulted with.
	return offered(agentpolicy.ContextWithGrantScope(ctx, scopeOf(ctx)))
}
```

`agentkit.SessionSearchTool` is `agenttool.New` over
`agentsession.Search`, exported so this line is a call and not a copy:
each call searches `recorderFor(ctx).Store()` for the messages holding
every word of its query, leaves out `rec.SessionOf(ctx)`, or under
`agentkit.SearchOwnSession()` the hits whose `Entry` is among that
session's `Context()`'s `Entries`, what the model still sees, reads at most the
`agentkit.SearchFilter`'s `Limit` sessions (`DefaultSearchSessions`
when it gives none), turns the inclusive `start_date` and `end_date`
into the exclusive bounds `agentsession.Query` takes (`end_date`
bounding the sessions read by `created_at` too), runs each
`agentkit.SearchScope` hook on the query with the call's context, an
error failing the call, and states its flow as reading untrusted
content. The search reaches every session the store connection can
read, so a product serving several principals over one store, such as
remote peers answered in its user's store, passes a `SearchScope` that
confines each call to its caller (narrowing `q.Filter.Extra` or setting
`q.Readable`) or does not offer the tool to them: the kit ships the
hook, the product decides who may read what. A child agent's search
starts from the child's own session, so it finds the conversation that
spawned it, the same person's; `SearchFilter`'s `TopLevel` leaves
subsessions out.

Under `WithToolSearch` the list inside `engine.ToolProvider` is split
before it is returned: the tools of each source `deferred` holds back,
asked once per source with that source's tools, come out, and
`agentkit.ToolSearch.Offer` puts `tool_search` and the conversation's
loaded tools after the rest. The listing is a part the product renders
as it renders any of its own, `search.Part`, placed after the servers'
instructions:

```go
var search *agentkit.ToolSearch
held := func(ctx context.Context) []agenttool.Tool {
	var out []agenttool.Tool
	for _, t := range unionNow(ctx) { // the list above, before the split
		if isHeld(t) { // deferred(label, that label's tools), per source
			out = append(out, t)
		}
	}
	// The policy's offer filter, so a bare deny takes a tool off the
	// listing as it takes it off the list.
	return engine.ToolProvider(func(context.Context) []agenttool.Tool { return out })(
		agentpolicy.ContextWithGrantScope(ctx, scopeOf(ctx)))
}
// trust is what the held tools' servers' instructions read, less those
// you trust (WithTrustedMCPInstructions); untrusted when left out.
trust := func(ctx context.Context) *agentsession.Trust {
	return &agentsession.Trust{Reads: heldServersReads(ctx)}
}
// seed is what a conversation the search has not seen starts with loaded.
seed := func(ctx context.Context) []string {
	r := recorderFor(ctx)
	if r == nil {
		return nil
	}
	sess, err := r.Store().Open(ctx, runSessionID(ctx, r))
	if err != nil {
		return nil
	}
	path := sess.Path(sess.Leaf())
	// A resumed conversation keeps its loads: those a request carried,
	// and those whose tool_search output is recorded with no request
	// after it.
	return append(agentkit.ToolsInForce(path), agentkit.ToolSearchLoads(path)...)
}
search = agentkit.NewToolSearch(held, scopeOf,
	agentkit.ToolSearchTrust(trust), agentkit.ToolSearchSeed(seed))
inner := func(ctx context.Context) []agenttool.Tool {
	var offered, heldNow []agenttool.Tool
	for _, t := range unionNow(ctx) {
		if isHeld(t) {
			heldNow = append(heldNow, t)
		} else {
			offered = append(offered, t)
		}
	}
	return search.Offer(ctx, offered, heldNow) // offered, tool_search, then the loaded, in load order
}
// The listing, rendered for every request as a part of the product's:
// listing := search.Part(ctx) -> agentkit.ToolSearchListing(held(ctx))
// rendered once more after the tool set and the session exist, so the
// configuration's instructions are the first request's. Under a budget
// the memory block is rendered once more after it, under
// memoryShare(budget, parts), the share each request gives it, since a
// listing that grew leaves the block less.
```

A held server's instructions part is rendered by the same rule as any
server's, "while the conversation is offered one of its tools", and a
held tool is offered once `search.Loaded(ctx)` names it: before
deciding which servers' instructions go in, drop from the list the held
tools the conversation has not loaded.

`tool_search` is `agenttool.New` over `search`: a `select:` query loads
the held tools it names, any other query loads the best keyword matches
(two for a word in the name, one for a word only in the description, a
`+word` required in the name), and `search.Load` keeps them under
`scopeOf(ctx)`, the conversation's grant scope, so a child starts with
none. The loop asks the provider once per turn, so a loaded tool is in
the next request, and the recorder writes the list that grew as
`tools_added`.

A server started at its first use, `WithDeferredMCP`, is the product's
own list of servers not yet dialed, given to the same `search` as
`agentkit.ToolSearchServers`. `tool_search` lists each as one line, and
calls its `Start` when a call loads its name, or a tool under it; a
keyword search starts nothing. No server not started is ever a tool:

```go
var lazy []*lazyServer // the product's: a label, a prefix, a description, one start

// named is a tool by its name alone, for asking the policy about a name.
named := func(name string) agenttool.Tool {
	return agenttool.New(name, "", func(context.Context, agenttool.NoArgs) (string, error) { return "", nil })
}
servers := func(ctx context.Context) []agentkit.ToolSearchServer {
	var out []agentkit.ToolSearchServer
	for _, sv := range lazy {
		// The policy's offer filter on the server's prefix, and on the
		// name a deny of all its tools is written as; both must pass.
		// With no policy there is no engine, and every server is listed.
		if engine != nil {
			names := []agenttool.Tool{named(sv.prefix), named(sv.prefix + "__*")}
			offered := engine.ToolProvider(func(context.Context) []agenttool.Tool { return names })(
				agentpolicy.ContextWithGrantScope(ctx, scopeOf(ctx)))
			if len(offered) != len(names) {
				continue
			}
		}
		out = append(out, agentkit.ToolSearchServer{
			Name:        sv.prefix, // mcpclient.WithPrefix(sv.prefix), when dialed
			Description: sv.description,
			Started:     sv.remote.Load() != nil,
			Start: func(ctx context.Context) ([]string, error) {
				// One start in flight, on a context of the product's: ctx
				// ends the wait and not the start.
				remote, err := sv.start(ctx)
				if err != nil {
					return nil, err
				}
				// The names the union has: the server's tools through the
				// product's filter and wrapper, under its label, as in
				// unionNow, since a filter may drop one and a wrapper
				// rename one.
				own := inUnion(sv.label, remote.Tools()) // WithToolFilter, then WithToolWrap
				if len(own) == 0 || isBig(own) {
					return nil, nil // a big server's tools are listed
				}
				return toolNames(own), nil // a small one's loaded
			},
		})
	}
	return out
}
search = agentkit.NewToolSearch(held, scopeOf,
	agentkit.ToolSearchSeed(seed), agentkit.ToolSearchTrust(trust), // as above
	agentkit.ToolSearchServers(servers))
// Before a resumed conversation's instructions are rendered, so that the
// listing and the servers' instructions have the started servers in them,
// and before its first run asks the provider for tools. Outside any hook,
// since a recorder calls the ToolProvider while it holds its lock:
search.StartLoaded(ctx)
```

In `unionNow`, a started server's tools sit at its place among the
sources, whatever order the servers started in, and `isHeld` is true for
all of them, so no tool joins ahead of `tool_search`. A started
server's instructions join the MCP servers' part at the same place among
them, under the rule above: while the conversation is offered one of its
tools. The trust the listing reads takes each server not started's
description as well. The
dial, its timeout, the check for a clash of names as `AddMCP` makes it,
and closing a server are the product's, as for any server it dials.

`grant` is `WithSkillGrants`, under "What the kit does" below. The
product's wrapper runs inside it, so what `grant` wraps is the tool the
product's wrapper returned, and `agenttool.Wrap` is how both keep every
property the tool declares.

The kit sets `ToolProvider` and never `Tools`, because an MCP server's
list changes and the loop reads the provider once per turn. With no
policy there is no `engine.ToolProvider` wrapper and the inner function
is the field, and without skill grants the wrapper is `offered` itself,
the scope being put on the context only because the kit makes grants
under it.

`agentmemory.WithRendered` bases a `memory_save` on the hash the block
showed the model, so a write another session made after the render is
a lost update `agentmemory.LostUpdates` reports. The render is the
write's own run's: the hook keeps each run's last render under
`agentturn.RunIDFromContext(ctx)`, and the one tool set's
`WithRendered` function hands agentmemory the render of the write that
holds the turn, set by that write's wrapper just before its call
(`writing`, above). agentmemory reads it once, at the start of each
write, before the write touches the store (agentmemory#58 makes that
read-once rule its contract), and the read gives the turn back, so a
slow store write holds up no other conversation's write. Two runs off
one kit render in turn, and a save based on the other run's render,
which may already hold a write a third session made in between,
discards that write with nothing reported. A write held for approval
runs in the `Resume`, a run of its own that has not rendered, so
`saveBase` keeps its run's render: `keepSaveBase`, the first
`BeforeToolCall` hook ([below](#beforetoolcall-and-the-engine)), puts
it there each time a memory write is decided in a run that rendered,
keyed by the session on the context and the call ID, since two
conversations whose provider numbers its calls both have a `call_0`.
It runs ahead of whatever holds the call, the kit's engine, one built
for `WithEngine` or a product hook, so the base is kept whoever holds
it. After a restart, or once the bounded maps have dropped the run,
`manifestAtCall` folds the manifest records on the path of the run's
session, `recorderFor(ctx)`'s, read through `rec.Store().Open`, up to
the call, and takes what is in force there only when no other run's
render can be the last record:

```go
manifestAtCall := func(ctx context.Context, callID string) (agentmemory.Manifest, bool) {
	r := recorderFor(ctx)
	if r == nil {
		return agentmemory.Manifest{}, false
	}
	sess, err := r.Store().Open(ctx, runSessionID(ctx, r)) // the live session the store holds
	if err != nil {
		return agentmemory.Manifest{}, false
	}
	var (
		f          agentmemory.ManifestFold
		folded, ok bool
		mixed      bool
		open       = map[string]bool{}
	)
	for _, e := range sess.Path(sess.Leaf()) {
		switch e := e.(type) {
		case *agentsession.CustomEntry:
			if e.NS == agentmemory.ManifestNS {
				ok = f.Apply(e.Data) == nil
				folded = true
			}
		case *agentsession.RunEntry:
			if e.IsStart() {
				mixed = len(open) > 0 // a run started while another was open
				open[e.RunID] = true
			} else if e.IsEnd() {
				delete(open, e.RunID)
			}
		case *agentsession.ItemEntry:
			if fc, isCall := e.Item.(*openresponses.FunctionCall); isCall && fc.CallID == callID {
				if mixed || len(open) > 1 {
					return agentmemory.Manifest{}, false // may be another run's render
				}
				return f.Manifest(), folded && ok
			}
		}
	}
	return agentmemory.Manifest{}, false
}
```

Two runs off one kit may share a session, and a render the second run
recorded between the first run's start and its call is the last record
before the call. Each run's renders are recorded inside it, so when no
other run started in that window and none is open at the call, every
record since the call's run started is that run's.

A call in a run that finds no base is refused with a result telling the
model to search for the entry and save again: a save based on another
run's render could discard a write the model never saw, with nothing
reported. `last`, what `Kit.MemoryManifest` returns, is the base only
for a call outside any run. `rendered` and `saveBase` keep their newest
1,024 keys. The read scopes are left out of `writable`, since
`agentmemory.Tools` panics on a scope that is both; `New` reports that
panic, and a memory with no writable scope, as an error.

`remote` is `mcpclient.Connect(ctx, t, opts...)`, and the kit adds two
things there. For a command `WithMCP` builds, `cmd.Stderr` is set to
`WithMCPStderr`'s writer, with the last two kilobytes kept for the
error `New` returns when the server fails to start. With
`WithToolElicitor` set, `mcpclient.WithElicitation()` goes ahead of
`opts`, since a client offers elicitation only when asked. A failed
connect is an `MCPConnectError`; under `WithMCPConnectFailure` a function
decides whether the server is skipped (the product does the same by
leaving it out of `remotes`) or `New` fails.

`Kit.MCPServers()` and `Kit.MCP(label)` hand back those remotes by
label, which by hand are the ones the product dialed and holds, for a
server's resources, prompts and instructions: the kit's to close.

`WithMCPRemote(name, remote)` is the same list with a remote the product
connected and closes itself, so several agents' configs may each append
`remote.Tools()`, filtered as each likes.

`Kit.AddMCP` and `Kit.AddMCPTransport` connect a server after `New`,
the same way, and `Kit.RemoveMCP` closes one. By hand they are a list
of remotes the provider reads each turn, after `New`'s servers and
ahead of `WithToolProvider`'s:

```go
var (
	mu    sync.Mutex
	added []*mcpclient.Remote
)
provider := func(ctx context.Context) []agenttool.Tool {
	out := append(tools, remote.Tools()...)
	mu.Lock()
	for _, r := range added {
		out = append(out, r.Tools()...)
	}
	mu.Unlock()
	return append(out, yours(ctx)...) // WithToolProvider
}

// Mid-session: dial as New does, off the lock, since a dial may wait on
// a sign-in; refuse a name already offered; add.
r, err := mcpclient.Connect(ctx, t, opts...)
if err != nil {
	return err
}
for _, tool := range r.Tools() {
	if from, taken := offeredBy(tool.Name()); taken { // the source of a name in provider(ctx)
		return errors.Join(agentkit.Conflict{Name: tool.Name(), Kept: from, Dropped: label}, r.Close())
	}
}
mu.Lock()
added = append(added, r)
mu.Unlock()

// Removing one: out of the list under the lock, closed after it, since
// Close takes a few seconds at most (agenttool v0.0.15 ends the calls
// in flight with mcpclient.ErrClosed rather than waiting for them).
mu.Lock()
added = slices.DeleteFunc(added, func(a *mcpclient.Remote) bool { return a == r })
mu.Unlock()
return r.Close()
```

`label` is the kit's `mcp:#<n> <what>`, numbered after the servers
before it, which labels each added server's tools for `WithToolFilter`,
`WithToolWrap`, a `Conflict` and `Kit.Tools()`. A turn already running
keeps the tools it was offered, and the recorder writes the new ones as
`tools_added` on the next. The kit holds its lock as the block does, for
the list and never across the dial or the close, so `Kit.Tools()`,
another `RemoveMCP` and `Close` answer while a server is dialed or
closed; `Close` cancels a dial in flight and closes every server, added
or `New`'s, together.

`WithChildAgent` is the line above with `childagent.New`: the kit binds
`WithObserver` and `WithRunContext` to the run's recorder, the memory
bridge only when `WithMemory` is configured, and `WithRecord` only when
the kit has a recorder of its own, `WithSession`, `WithResumedSession`
or `WithRecorder`, since under a kit with none a call run again with
no recorder on its context would start the child afresh and repeat its
work; it adds nothing else, so a
product that builds its own child hands it to `WithTools` and the
result is the same tool, except that the
child's `PresentRequest` is `agentturn.ChainPresentRequest(present, childCfg.PresentRequest)`
with `present` calling `rec.PresentRequest(ctx, req)` for `rec` the run's
recorder (`agentkit.RecorderFromContext(ctx)`, else `kit.Recorder()`),
which takes the writer from the run on the context, so the child's
requests are handed back the child's own session's presentations, and a
run no recorder writes is handed none. `kit.ChildConfig` leaves
`PresentRequest` as given: a product building its own child sets it so.
`WithChildAgent(childCfg, agentkit.ChildParts(ids...))`
is the same line with `childCfg` replaced by
`kit.ChildConfig(childCfg, ids...)`, which a product building its own
child calls from `WithDeferredTools`, the kit being what holds the
parts:

`WithForkAgent(name, description, call)` is `childagent.New` with a
configuration decided at each call: `childagent.WithCallConfig` returns
`call`'s change of `agentkit.ForkConfig(kit.Config())`, named for the
tool, `childagent.WithFork` is the run's recorder's `ForkCall`, and the
observer, run context and record are bound as for `WithChildAgent`.
`ForkConfig` is a plain function over a configuration, which clears
`Tasks`, `KeepTasksOnAbort`, `RedeliverLate`, `Events`, `Consent` and
`ToolElicitor` and leaves every other field as it is. `FrameLateResult`,
`FrameEvent` and `PresentRequest` stay: the fork's input opens with its
parent's path, which can hold late outputs and event items, and the
frames only frame them, starting no task or event, so the fork offers a
custom frame's bytes as its parent did, and the recorder's hook hands
back the presentations recorded on the fork's path:

```go
agentkit.WithDeferredTools(func(kit *agentkit.Kit) ([]agenttool.Tool, error) {
	rec := kit.Recorder()
	return []agenttool.Tool{childagent.New(agentturn.Config{Name: "fork", Description: description},
		childagent.WithCallConfig(func(ctx context.Context, in forkArgs, _ agentturn.Transcript, _ agentturn.Config) (agentturn.Config, openresponses.Items, error) {
			cfg := agentkit.ForkConfig(kit.Config())
			cfg.Name, cfg.Description = "fork", description
			return cfg, openresponses.Items{openresponses.UserText(in.Input)}, nil
		}),
		childagent.WithFork(rec.ForkCall),
		childagent.WithObserver(rec.Observe),
		childagent.WithRunContext(rec.ChildContext),
		childagent.WithRecord(rec.ChildRecord))}, nil
})
```

What the kit's own run context adds over the recorder's, the child's
grant scope and the memory bridge, is as for `WithChildAgent`.

```go
// The child's own prompt as a part, guarded as the parent's was at New,
// then the kit's parts of the groups ids names, as the guards left
// them, each with its source and trust.
own := []agentkit.Part{{ID: agentkit.PartProduct, Text: childCfg.Instructions, Source: agentkit.SourceProduct}}
sentOwn, err := guardParts(ctx, guard.Chain{Guards: guards}, own)
childCfg.Instructions = agentsession.JoinInstructions(append(sentOwn, selected(kit.Parts(), ids)...))
// Before each of the child's requests whose instructions are still the
// composition's: the selected groups rendered again over the kit's
// parts, the memory block, WithPart parts and the servers'
// instructions as the instructions hook below renders them, each
// bounded group sized against the child's prompt and its selected
// parts, not the parent's, the memory manifest written in the child's
// session, and the prompt and the groups each guarded with guardParts.
// Ahead of the child's own.
childCfg.BeforeModelCall = agentturn.ChainBeforeModelCall(renderChild, childCfg.BeforeModelCall)
// With memory and no index scope, a child whose tools hold memory_read
// (a ToolProvider, or Tools naming it) is offered it as the parent is:
// only while renderChild's last render dropped the block.
if memory && (childCfg.ToolProvider != nil || holdsRead(childCfg.Tools)) {
	resolve := childCfg.ResolveTools
	childCfg.ToolProvider = func(ctx context.Context) []agenttool.Tool {
		tools := resolve(ctx)
		if reader == agentmemory.SearchTool && !childLastDropped { // under a lock
			tools = withoutRead(tools)
		}
		return tools
	}
}
```

and the parts function the kit's recorder takes knows both the text the
child's run starts with and each request's render, so the child's
config entries carry `instructions_parts`, a memory entry's labelled
`untrusted` as the parent's are, and the child's path trust holds the
label (agentsession RFC 0001 0.21, Instructions as parts).

`WithDeferredTools` is the same again for a
tool that needs the engine, the catalogue or the session; both exist
because the kit is what opens those, not because it wraps them.

Two things the kit adds that the `append` above does not:

- The **duplicate check**. `append` puts both tools in the list and the
  loop dispatches whichever comes first. The kit refuses a duplicate
  present at `New` with a `Conflict` naming both sources, and drops the
  later of one that appears at turn time, telling `WithToolConflict`. A
  product that wants the same check without the kit writes the same
  loop over `t.Name()`.
- The **filter**, `WithToolFilter`, which is a `func` over the same
  list — `slices.DeleteFunc` on the `append` above — and the
  **wrapper**, `WithToolWrap`, the loop over `tools[i]`. What the kit
  adds to both is the source label, which it has because it did the
  union and the libraries the tools came from did not. `Kit.Tools()`
  returns the same labels once, beside each tool's name, for a product
  naming the libraries' tools to its policy: the union through the
  filter, the wrappers and the duplicate check, run again on each call,
  each MCP server's `remote.Tools()` as it lists now, a provider's tools
  as they were at `New`, and through `engine.ToolProvider`'s filter
  under `kit.GrantScope` of a bare context, so a tool a bare deny takes
  off the offer is not listed.

An agent of an agentturn `handoff.Team` is offered its transfers beside
its own tools, and the team's `Offer` sees the whole list on every
request. `Kit.TeamConfig()` is `Config()` with `ToolProvider` nil and,
under `WithToolSearch`, no `tool_search` part in its `Instructions` or in
what its `BeforeModelCall` renders: the offer gives the agent every held
tool and no `tool_search`, so by hand `search.Part` is left out of a team
agent's instructions. And
`agentkit.TeamOffer(kits...)` is the `Offer` that sends each agent's
list through `Kit.Offer` of the kit carrying its name: the block above
with the list as one more source labelled `"handoff"`
(`agentkit.HandoffSource`), so the filter, the wrappers, the duplicate
check and `engine.ToolProvider` run once over the agent's tools and its
transfers together. The transfers are resolved first, so a transfer
keeps its name over a kit tool that claims it too, which is dropped and
reported as a `Conflict` kept by `"handoff"`, and offered last:

```go
offer := func(ctx context.Context, _ string, transfers []agenttool.Tool) []agenttool.Tool {
	// labelled "handoff" for the filter and the wrapper; a kit tool
	// named as a transfer is dropped and reported before this append
	all := append(slices.Clone(tools), transfers...)
	return engine.ToolProvider(func(context.Context) []agenttool.Tool { return all })(
		agentpolicy.ContextWithGrantScope(ctx, scopeOf(ctx)))
}
cfg := kit.Config()
cfg.ToolProvider = nil // or the kit's tools pass the pipeline in the provider and again in Offer
team, err := handoff.New(handoff.Agent{Config: cfg, Handoffs: handoffs})
team.Offer = offer
```

A transfer the policy denies is then not offered, and a wrapper sees
it, which must keep its name and its result for the call to hand off
(agentturn RFC 0001, Composition).

## `BeforeModelCall`, in full

```go
observe := func(ctx context.Context, v agentpolicy.Verdict) {
	if r := recorderFor(ctx); r != nil && (v.Guard == "" || v.Action != agentturn.Allow || v.Reason != "") {
		ns, data := v.Record()
		if _, err := r.Annotate(ctx, ns, json.RawMessage(data)); err != nil {
			// An observer cannot fail the decision; the run's next hook
			// does. The first lost write per run.
			if run := agentturn.RunIDFromContext(ctx); run != "" && lost[run] == nil {
				lost[run] = fmt.Errorf("agentkit: recording the policy verdict on %s: %w", v.Subject, err)
			}
		}
	}
	eventConsent(ctx, v)    // WithEvents: VerdictConsent's observe
	productObserver(ctx, v) // WithVerdictObserver
}
chain := guard.Chain{Guards: guards, Observer: observe}

// failOnLost fails the run with the verdict write it lost, once: after
// the guards in BeforeModelCall, and after the engine decides a call.
failOnLost := func(ctx context.Context, run string) error {
	if run == "" {
		run = agentturn.RunIDFromContext(ctx)
	}
	err := lost[run]
	delete(lost, run)
	return err
}

// guardParts runs the input guards over each part alone. A refusal
// names its part, and so does each verdict's Subject, since the chain
// does not know the part.
guardParts := func(ctx context.Context, c guard.Chain, parts []agentsession.InstructionPart) ([]agentsession.InstructionPart, error) {
	out := make([]agentsession.InstructionPart, 0, len(parts))
	for _, p := range parts {
		pc := c
		if obs := c.Observer; obs != nil {
			subject := "instructions/" + p.ID
			pc.Observer = func(ctx context.Context, v agentpolicy.Verdict) {
				v.Subject = subject
				obs(ctx, v)
			}
		}
		one := openresponses.Request{Instructions: p.Text}
		if err := pc.BeforeModelCall()(ctx, &one); err != nil {
			return nil, fmt.Errorf("instructions/%s: %w", p.ID, err)
		}
		if one.Instructions != "" {
			p.Text = one.Instructions
			out = append(out, p)
		}
	}
	return out, nil
}

instructions := func(ctx context.Context, req *openresponses.Request) error {
	// WithSkillFilter: the catalogue as keep leaves it on this request's
	// context, first, so the memory share is what it leaves. The whole
	// catalogue's part goes back once the request is built, for the next
	// request to filter on its own context.
	if keep != nil {
		filtered := &agentskill.Catalog{Shadowed: cat.Shadowed, Problems: cat.Problems}
		for _, sk := range cat.Skills {
			if keep(ctx, *sk) {
				filtered.Skills = append(filtered.Skills, sk)
			}
		}
		var g []agentsession.InstructionPart // none for a catalogue left empty
		if len(filtered.Listed()) > 0 {
			g = []agentsession.InstructionPart{{ID: "skills", Text: filtered.Prompt() + "\n\n" + filtered.Usage()}}
		}
		layers = withGroup(layers, "skills", g)
		defer func() { layers = withGroup(layers, "skills", wholeSkills) }()
	}
	// A request whose instructions the product rewrote, with no memory
	// block to render, and a child's whose rewrite its composition does
	// not know, is sent as the product wrote it, each
	// <available_skills>…</available_skills> in it holding any <skill>
	// whose <location> is one a catalogue of the kit's has listed since
	// New (kept across ReloadSkills) replaced whole by filtered.Prompt(),
	// or taken out with its usage paragraph when the filtered catalogue
	// lists nothing; a block with none of the kit's skills, another
	// kit's or the product's own, is left as written.
	// Each WithPart part rendered again, in its place, {id, text, source,
	// trust}; an empty text leaves it out of this request. The memory
	// share is the budget less every part but memory's.
	for _, p := range productParts {
		r, err := p.render(ctx)
		if err != nil {
			return err
		}
		layers = withGroup(layers, p.id, []agentsession.InstructionPart{{ID: p.id, Text: r.Text, Source: p.source, Trust: r.Trust}})
	}
	// Each server the provider offers tools of and that gave
	// instructions, as a part of their own: {ID: label, Source: label,
	// Text: heading + note + remote.Instructions() in a fence longer than
	// any backtick run in it, Trust: remote.InstructionsReads() unless
	// the product trusts the server}; gone with the server.
	layers = withGroup(layers, "mcp", serverParts(remotes))
	// WithMemoryFilter: where keepMemory(ctx) is false the memory group is
	// taken out of layers for this request and put back after it, as the
	// catalogue is above, nothing is rendered or recorded, and every memory
	// tool leaves req.Tools.
	pieces, m, dropped, err := renderUnder(ctx, store, scopes, share) // RenderParts under the budget; see Instructions
	if err != nil {
		return err
	}
	// The memory group's parts replaced by one part per piece and then
	// memory-usage, in the position the first of them held.
	layers = withMemoryGroup(layers, pieces)
	if r := recorderFor(ctx); r != nil {
		if err := record(ctx, r, m); err != nil { // below
			return err
		}
	}
	if sent, err = guardParts(ctx, chain, layers); err != nil {
		return err
	}
	last, lastDropped, rendered[agentturn.RunIDFromContext(ctx)] = m, dropped, render{m, dropped} // memory_save's base; dropped is also kept under scopeOf(ctx), bounded, for the provider
	req.Instructions = agentsession.JoinInstructions(sent)
	if dropped {
		req.Tools = slices.DeleteFunc(slices.Clone(req.Tools), func(t openresponses.Tool) bool {
			f, ok := t.(*openresponses.FunctionTool)
			return ok && slices.Contains(agentmemory.WriteTools(), f.Name)
		})
	} else if reader == agentmemory.SearchTool { // memory_read for a dropped block alone: the provider offered it after a drop
		req.Tools = slices.DeleteFunc(slices.Clone(req.Tools), func(t openresponses.Tool) bool {
			f, ok := t.(*openresponses.FunctionTool)
			return ok && f.Name == agentmemory.ReadTool
		})
	}
	return nil
}
cfg.BeforeModelCall = agentturn.ChainBeforeModelCall(
	instructions,
	chain.BeforeModelCall(),
	func(ctx context.Context, _ *openresponses.Request) error { return failOnLost(ctx, "") },
	productHook,
)
```

`record` writes the manifest to the session the annotation lands in:

```go
record := func(ctx context.Context, r *session.Recorder, m agentmemory.Manifest) error {
	sid := runSessionID(ctx, r) // session.SessionIDFromContext, the child's under ChildContext, else r.SessionID()
	prev, seen := recorded[sid]
	var f *fold
	folds := false
	if sess, err := r.Store().Open(ctx, sid); err == nil { // the live session the store holds
		path := sess.Path(sess.Leaf())
		if run := agentturn.RunIDFromContext(ctx); run != "" && !recordsRun(path, run) {
			return nil // a run the session does not record: an agent attached to nothing
		}
		f = folded[sid].upTo(path) // an agentmemory.ManifestFold, from the record it last reached
		if folds = f.inForce() != ""; folds && f.inForce() == m.Hash() {
			recorded[sid] = recordedManifest{m, f.at}
			return nil // nothing moved
		}
	} else if seen && prev.man.Hash() == m.Hash() && lastWritten[r, sid] == prev.entry {
		return nil
	}
	ns, data := m.Record()
	if folds {
		// The smallest record over the manifests the fold holds, which is
		// a delta on the one in force, or on this kit's own last one after
		// a handoff or a restart while the fold still holds it.
		ns, data = f.Record(m) // agentmemory.ManifestFold.Record (v0.0.10)
	}
	entry, err := r.Annotate(ctx, ns, json.RawMessage(data))
	if err != nil {
		return err
	}
	recorded[sid], lastWritten[r, sid] = recordedManifest{m, entry}, entry
	return nil
}
```

`fold` is an `agentmemory.ManifestFold` kept per session with the ID of
the last record it folded and the hash of the manifest in force: `upTo`
folds the records after that one on the path, or the whole path again
when it is no longer there, after a `Rebase`, and `inForce` is that
hash, empty while the last record would not fold. The fold holds the
distinct manifests in force, the last `agentmemory.ManifestFoldDepth`,
and `Record` writes the smallest record over them, so the kit keeps no
copy of its own (agentmemory v0.0.10; before it, the kit kept them again
beside the fold with their hashes, since the fold did not expose them).
`recordsRun` says whether the path records the run: a run entry starts
it and none has ended it, or the path holds no run entry at all, a
session something that writes no runs records, read as one run.

This is what `WithMemory`, `WithGuards`, `WithVerdictObserver` and
`WithBeforeModelCall` compose to, and it is the whole of it. The
re-render is a `BeforeModelCall` and not a `Transform` because a
`Transform` cannot reach the instructions and what it injects is not
recorded.

The guards run twice: over each part alone, so a rewrite such as
`guard.Redact`'s lands in the part it belongs to and `sent` is what the
request carried, and then over the whole request, its items and the
joined text, where `guard.Limit` measures what a server sees. Each
per-part verdict's `Subject` is `instructions/<part id>`, so the record
says which memory entry or AGENTS.md file a guard rewrote or refused.
Without memory the instructions hook runs only when there are guards,
and only on a request whose instructions are still the parts' join.

`recorded` is keyed by the session the annotation lands in, because one
recorder writes several: a kit under `WithRecorder` inside a parent's
child agent annotates a new child session on each call, and each of
them carries the manifest of the render its run was shown.

A manifest is written whenever the render differs from the manifest in
force on the path of the session it lands in, and as
`agentmemory.ManifestFold.Record` returns it: the smallest of the whole
manifest and a delta on each manifest the fold holds, which is a delta
on the one in force or on this kit's own last manifest while the fold
still resolves it, and whole only where nothing is in force, a new
session or a child's. In a handoff the manifest in force is the other
kit's, which shares nothing with this one, and a delta on it was the
whole manifest at every hand-back. A kit restarted into the handoff has
no last manifest of its own in memory, and the fold still holds the one
it wrote before, so its record is a delta on that one while it is among
them; past `ManifestFoldDepth` other manifests it writes whole, as a kit
that was never restarted does. Such a delta is refused by `agentmemory.ApplyManifestRecord`,
so a reader of the session folds with `agentmemory.ManifestFold`
(agentmemory v0.0.9), as the kit does. The path is read through the
recorder's store: `Open` on a session a store holds hands back the live
session it holds, which is how the recorder itself reopens one, so the
session `New` opened, one on a run's context and a child's are read
alike. Every agent built from a kit with a session is attached to it or
prompted under `ContextWithRecorder`; a run that is neither, an agent
attached to nothing or to a recorder of its own with none on its
context, is one the session does not record, and its renders are not
written there: the agent delivers run_start to the recorder before the
run's first model call, so a run the recorder is attached to is open on
the path at every one of its model calls, and a record with no run
around it would be read, by `foldAtCall` after a restart, as the render
of whichever run was open. Such a run's own held save, approved after a
restart, is refused. What is in force is the fold of the path's records, whoever
wrote them: another kit's of a handoff, a `Rebase` or `/clear`, a
restart. So a kit handed
back to after another kit wrote records its render again even when it
did not move, and a render that says what the path already says is not
written. The fold is kept per session and brought up from the record it
last reached, so a turn reads only what was written since the last, not
every record from the root. A store that cannot open
the session gets whole writes, and `lastWritten`, shared by every kit
in the process, is what tells a kit that another kit wrote there since
its own record. `sent` is
shared with the parts function below, under a lock in real code.

The engine the kit builds is given the same `observe`, through
`agentpolicy.WithObserver` ahead of the product's own options, whether
or not the kit has a session, since a run may bring one on its
context. That is
an engine option, not a config field. The engine keeps every observer
it is given (agentpolicy v0.0.6), so a product's own
`agentpolicy.WithObserver` runs beside the kit's recording.

## `BeforeToolCall`, and the engine

```go
// lookup resolves a name in the union the provider last returned to the
// run whose call is decided, which is what Kit.LookupToolFor does: the
// run's own list by the run's ID, and for a run it has none for, or none,
// the kit's own: the list offered outside any run, never another run's.
lookup := func(ctx context.Context, name string) (agenttool.Tool, bool) {
	union, ok := unions[agentturn.RunIDFromContext(ctx)] // a bounded map, filled by the provider
	if !ok {
		union = own
	}
	t, found := union[name]
	return t, found
}
engine, err := agentpolicy.Build(policy, matchers,
	agentpolicy.WithToolsFor(lookup),
	agentpolicy.WithObserver(observe),
	agentpolicy.WithHooks(refuseEndedGrant, yours...), // WithSkillGrantScope, then WithBeforeToolCall
)

// keepSaveBase keeps a memory write's render, the manifest and whether
// the budget dropped the block, for the Resume that may run it, and
// decides nothing (WithMemory), unless the render dropped the block:
// then it blocks the write, so the chain ends before the engine asks
// anyone about a call no answer could let through (agentmemory RFC 0001
// §6.8).
keepSaveBase := func(ctx context.Context, info agentturn.ToolCallInfo) (*agentturn.ToolDecision, error) {
	if !slices.Contains(agentmemory.WriteTools(), info.Call.Name) {
		return nil, nil
	}
	r, ok := rendered[info.RunID]
	if !ok {
		return nil, nil
	}
	if err := agentmemory.CheckWrite(r.man, info.Call.Name); err != nil { // the render left the block out
		return &agentturn.ToolDecision{Action: agentturn.Block, Reason: err.Error(), By: agentsession.ByPolicy}, nil
	}
	saveBase[sessionID(ctx)+"\x00"+info.Call.CallID] = r
	return nil, nil
}

// scope is the grant scope a run on ctx belongs to, Kit.GrantScope: the
// conversation a skill read there is granted to, and the only one whose
// calls the grant decides. Below.
scopeOf := func(ctx context.Context) string {
	if s := agentpolicy.GrantScopeFromContext(ctx); s != "" {
		return s // a front's own, or a child agent's, which the child's run context carries
	}
	return conversation(ctx) // below
}

// decide is the engine's hook under the grant scope of the call's
// conversation, Kit.GrantScope, with skill grants or without (#94): the
// sets the engine consults are the policy's, the unscoped ones and those
// of this scope, so a set a front activates under kit.GrantScope(ctx)
// decides the conversation's calls.
decide := func(ctx context.Context, info agentturn.ToolCallInfo) (*agentturn.ToolDecision, error) {
	d, err := engine.BeforeToolCall()(agentpolicy.ContextWithGrantScope(ctx, scopeOf(ctx)), info)
	if err == nil {
		if lostErr := failOnLost(ctx, info.RunID); lostErr != nil { // the call's own verdict, written above
			return nil, lostErr
		}
	}
	return d, err
}

// refuseEndedGrant blocks, inside the engine, a call that only a grant
// the scope ended allowed and that the engine would only ask about
// (WithSkillGrantScope). endedBy is what the last revocations under
// BeforeTurn ended in each grant scope, by the source each was made
// under, which a read of the skill clears and ReloadSkills prunes of
// skills no longer listed.
type asking struct{}
refuseEndedGrant := func(ctx context.Context, info agentturn.ToolCallInfo) (*agentturn.ToolDecision, error) {
	ended := endedBy[scopeOf(ctx)]
	if !scoped || len(ended) == 0 || ctx.Value(asking{}) != nil {
		return nil, nil
	}
	// Every subject of the call must be covered by an ended rule of a
	// skill the catalogue still lists, or the engine decides it.
	subjects := []agentpolicy.Subject{{Args: info.Args}}
	if m := matchers[info.Call.Name]; m.Subjects != nil {
		split, err := m.Subjects(ctx, info.Args)
		if err != nil || len(split) == 0 {
			return nil, nil // the engine fails it closed
		}
		subjects = split
	}
	var skills []string
	for _, s := range subjects {
		tool := cmp.Or(s.Tool, info.Call.Name)
		covered := false
		for _, lg := range ended {
			if _, listed := catalog.Lookup(lg.skill); !listed {
				continue
			}
			for _, r := range lg.rules {
				if _, carve := r.CarveOut(); carve || !r.MatchesTool(tool) {
					continue
				}
				if m := matchers[tool].Match; r.Bare() || m != nil && m(r.Spec, s.Args) {
					covered = true
					if !slices.Contains(skills, lg.skill) {
						skills = append(skills, lg.skill)
					}
					break
				}
			}
			if covered {
				break
			}
		}
		if !covered {
			return nil, nil
		}
	}
	// What the engine decides for the call without the grants, which are
	// revoked: Engine.Would, the decision before the batch hold with the
	// same rules, confinement and hooks, this one among them, and so asked
	// not to refuse again.
	v, err := engine.Would(context.WithValue(ctx, asking{}, true), info)
	if err != nil || v.Action != agentturn.Defer {
		return nil, nil
	}
	if v.Rule == nil && hooksGiven { // yours..., or WithPolicy's options, which may add some
		return nil, nil // the default's ask or a hook's: a grant would not have changed it
	}
	reason := "the tools skill " + skills[0] + " granted ended with new input (the user's message, a background result or an event); " +
		"read the skill again with the " + agentskill.ToolName + " tool, then make this call again"
	return &agentturn.ToolDecision{Action: agentturn.Block, By: agentpolicy.ByPolicy, Reason: reason}, nil
}
cfg.BeforeToolCall = agentturn.ChainBeforeToolCall(keepSaveBase, decide)
```

With skill grants or without, `decide` runs the engine under the
conversation's scope, and the kit's `ToolProvider` is wrapped the same
way, the context given to `engine.ToolProvider` carrying
`kit.GrantScope(ctx)`, since the engine's offer filter reads a bare
deny of a scoped set from it: a front's "never, for this session"
takes the tool off the offer as it blocks the call. A product that calls
the engine on a conversation's behalf puts the scope on the context it
calls with, `agentpolicy.ContextWithGrantScope(ctx, kit.GrantScope(ctx))`:
`engine.Answers` for a `Resume`, `engine.GrantsFor` to show the grants in
force, `engine.RevokeScope` when the conversation ends. `keepSaveBase`
goes first, ahead of whatever may hold or allow the call: it keeps the
render for any holder, and blocks a memory write in a run whose render
dropped the block, so no holder asks about it.

`refuseEndedGrant` is the one decision the kit makes, and it makes it
inside the engine, as the first of the hooks `agentpolicy.WithHooks`
folds into the engine's own, ahead of the product's. Under
`WithSkillGrantScope` a call that every rule of an ended grant would
have allowed, and that the engine would only ask about, is blocked with
a reason the model reads, naming the skill and the tool that reads it
again. The engine would defer it to the ask rule, and the refusal the
model read then, a reviewer's, said nothing of the skill; the note the
turn began with is several items up, and a model refused acts on the
refusal in front of it. Inside the engine rather than chained ahead of
it because the engine's batch hold reads a chained Block as an ask: the
blocked call's allowed siblings were held for a question nobody was
asked. Folded in, the engine's fold takes the Block, the siblings are
decided beside it, and the engine records the decision as the call's
verdict, so the kit writes none itself; it is not reported to
`WithSkillGrantReport`. With `WithEngine` the kit cannot fold a hook
into the engine, so there is no refusal.

Whether the engine would have allowed the call without the grant is
`Engine.Would`'s answer (agentpolicy v0.0.11): the verdict `Decide`
reaches before the batch hold, with the same policy, the grants still in
force under the call's scope, the call's confinement and the hooks
folded in, and nothing remembered or observed. The kit refuses when it
is a `Defer`, which is what the grant answered. A call it allows needs no
grant, and the engine folds its hooks only after a policy that denies,
so a denied call never reaches this one, and a deny rule beats a grant
in any case. Because the hooks are folded into `Would`, this one is
among them, which is what `asking` is for, and the product's are called
once more for it, so a hook must decide a call the same way however
often it is asked. With hooks of the product's, or options that may add
some, the kit refuses only when an ask rule is behind the verdict
(`v.Rule`), since a hook's question would be asked whatever a grant did
and the verdict does not say whose it is. An agentpolicy option of the
product's, `WithAliases` or `WithConfinement` among them, is read as the
engine reads it, where the conservative test this replaced, over
`Engine.Policy()` and `Engine.Grants()`, gave up on any option.

The memory tools the kit offers are wrapped with `agenttool.Wrap`
around what `agentmemory.Tools` returns. The wrapper reads the kept
render first, then the render of the call's run, then, after a restart
or once the kit has dropped the run, the manifest in force at the call
on the run's session's path. `memory_save` runs against a save built
with `agentmemory.WithRendered` over that manifest, so a held save keeps
its base across the Resume, and is refused when none is known rather
than based on another run's render. All three writes are refused when
the render says the budget dropped the block, whether the model called
them outright or a person approved a held one: the kept render carries
the flag, and the manifest recorded at the call carries its mark, no
entry shown and the entries the block held listed among the omitted with
`agentmemory.OmitBlock` for their reason (agentmemory v0.0.10). The
render of an empty store omits nothing, so a drop of one is not told
apart from a block that held nothing after a restart. A session
recorded before agentkit v0.0.7 wrote the drop with no reason on its
entries, and is not read as one.

The product's hooks go into the engine rather than after it
(agentpolicy v0.0.7), so a hook that asks about a call holds its
siblings in the same batch hold as the policy's own asks; chained after
the engine, the siblings ran before anyone answered. The lookup is how
the engine reads a sibling's confinement before the loop hands it that
sibling's call; `Kit.LookupToolFor` reads the union the provider last
returned to the decision's own run, before the policy's filter, through
`agentpolicy.WithToolsFor` (v0.0.11), so two runs off one kit whose
tool lists differ each read their own. All three are engine options, not
config fields. With `WithEngine` the kit can give the engine none of
them, and chains the product's hooks after the engine's with
`agentturn.ChainBeforeToolCall`.

## `Transform`, and the fold

```go
fold := func(ctx context.Context, f compact.Fold) error {
	if r := recorderFor(ctx); r != nil {
		if err := r.Fold(ctx, f); err != nil {
			return err
		}
	}
	observer(ctx, f) // WithFoldObserver
	return nil
}
// The model, and for a local summary the reasoning, of the request
// being folded for; WithCompactionModel names the agent's model as at New.
opts := []compact.Option{compact.WithModelOfRequest(), compact.WithOnFold(fold)}
if summariser != model { // WithCompactionModel
	opts[0] = compact.WithModel(name)
}
if frame != nil { // WithEventFrame
	opts = append(opts, compact.WithEventFrame(frame))
}
opts = append(opts, compact.WithBudget(n))
opts = append(opts, yours...)
if sess != nil { // the session WithSession or WithResumedSession opened
	failed, err := session.CompactOptions(sess)
	if err != nil {
		return err
	}
	opts = append(opts, failed...)
}
build := func() *compact.Transform {
	return compact.NewLocal(summariser, opts...) // WithCompaction: model; WithCompactionModel: its model
	// or compact.New(compactor, opts...) for WithCompactor
}
// A transform remembers the fold of one transcript, so each conversation
// has its own: the last 1024 to make a model call, bounded, under a lock.
folders := map[string]*compact.Transform{}
budgets := map[string]int{} // Kit.SetCompactionBudgetFor(scope, n), bounded too
var all *int                // Kit.SetCompactionBudget(n)
// Kit.ClearCompactionBudgetFor(scope) deletes scope from both.
// parentOf is the product's own child→parent map, filled where it runs
// a child under a scope of its own (the kit keeps the same links
// unexported).
parents := map[string]string{} // under the same lock
started := map[string]bool{}   // the scopes StartChild and ContinueChild made
parentOf := func(scope string) (string, bool) { p, ok := parents[scope]; return p, ok }
transformOf := func(ctx context.Context) *compact.Transform {
	// The nearest transform and the nearest budget, from the scope up the
	// scopes a child's is linked under. A child the host starts has one of
	// its own, built here when folders has let it go; one that is a call of
	// its conversation, a fork among them, folds through its conversation's.
	at, budget := "", all
	for scope, ok := scopeOf(ctx), true; ok; scope, ok = parentOf(scope) {
		if _, has := folders[at]; !has && !started[at] {
			at = scope
		}
		if n, own := budgets[scope]; own && budget == all {
			budget = &n
		}
	}
	if folders[at] == nil {
		folders[at] = build()
	}
	if budget != nil {
		folders[at].SetBudget(*budget)
	}
	return folders[at]
}
cfg.Transform = agentturn.ChainTransform(yours, func(ctx context.Context, tr agentturn.Transcript) (agentturn.Transcript, error) {
	return transformOf(ctx).Transform(ctx, tr)
})
// Control.Compact(ctx, instructions) is transformOf(RunContext(ctx)).FoldNext(instructions).
```

`compact.WithModelOfRequest` (agentturn v0.0.41) names on each summary,
or compaction, request the model of the request the loop is folding
for, `agentturn.RequestFromContext`, so a host that switches the
agent's model with `Agent.SetConfig` has the next summary asked of the
new one; a `compact.WithModel` of the product's wins over it in either
order, and a compactor's request names a model as a summary's does.
Each conversation, by its grant scope (`Kit.GrantScope`), folds through
a transform of its own, as `compact.Transform`'s doc asks: one shared by
two would forget the fold of each at the other's.
`Kit.SetCompactionBudget(n)` is the budget of every conversation with
none of its own, from its next call, a fold in flight keeping the budget
it began with and each transform its fold memory, 0 no budget.
`Kit.SetCompactionBudgetFor(scope, n)` gives the conversation of grant
scope `scope` one of its own, which the children it runs fold under too.
`Kit.ClearCompactionBudgetFor(scope)` lets go of the budget and of what
the transform remembered, for a conversation that ends. The kit writes no entry for the
change; the host records its own setting, and each fold's `fold` member
carries `budget` and `model` (`compact.Fold.Budget`, `Fold.Model`),
which `rec.Fold` writes from the fold `fold` passes it unchanged. `compact.WithOnFold` adds a
callback (agentturn v0.0.14), so the kit passes `fold` ahead of the
product's `compact.Option`s, whether or not there is a session, since a
run may bring a recorder on its context, and a `compact.WithOnFold`
among the product's is called after it, once the fold is recorded.
`WithFoldObserver` is the kit's own way to hear of a fold, and it hears
a failed one too, with `Fold.Err` set and no summary: a front that says
the model has forgotten something says it for a fold whose `Err` is
nil.

When to use which: pin the conversations that stay on one model, such
as A2A callers served on the model they started with, with
`SetCompactionBudgetFor` at their first run, and clear it when the
conversation ends; keep the conversation whose model the host switches,
the person's, on `SetCompactionBudget`:

```go
// Each caller's run, under its recorder (ContextWithRecorder).
_ = kit.SetCompactionBudgetFor(kit.GrantScope(ctx), callersBudget)
// The person's /model.
_ = kit.SetCompactionBudget(budgetOf(newModel))
// A caller's conversation ends.
_ = kit.ClearCompactionBudgetFor(scope)
```

A summary the agent's model writes is asked under the reasoning of the
request being folded for, `compact.WithModelOfRequest`'s: a thinking
model left at its server's default reasons through the summary's cap
and answers no text. So for an agent at effort low or above the summary
is asked at that effort too, and a thinking model spends part of the
summary's cap, half the budget, reasoning before it writes; the fold
succeeds, later and thinner. A product whose agent thinks passes, in
`yours`, `compact.WithRequest(func(r *openresponses.Request) {
r.Reasoning = openresponses.ReasoningConfig{Effort:
openresponses.ReasoningEffortNone} })`, or the lowest effort its
provider accepts; `compact.WithRequest` edits the summary request after
the reasoning is taken. A `compact.WithModel` in `yours` pins the
model and takes no reasoning from the request, so a product that pins
a thinking model passes its reasoning the same way. The kit does not pick a
lower effort itself because it does not know the provider's floor:
several reasoning models refuse `none`, and a fold that succeeds
thinner today would then fail every time. Under `WithCompactionModel`
the kit passes no reasoning, since the product chose that model
knowing it and a configuration meant for the agent's model may be
refused by, or wasted on, another; `compact.New` ignores
`compact.WithRequest`, so under `WithCompactor` there is nothing to
pass. `session.CompactOptions` is the last fold on the resumed session's path
that failed, so a restart does not ask again for a summary that failed
before it; a product that records under `WithRecorder` or a recorder on
the context passes it in `yours`.

## `BeforeTurn`

```go
// endsScope is the input that ends a grant scope: a user message, and
// what a harness delivers in no person's name: a late output of a task
// (an output marked late; an interim one is not), an event item or an
// event gap item. They were user messages before agentturn v0.0.56 and
// ended a scope then, so an approval given until the next message does
// not outlive a run that background work or an event started.
endsScope := func(item openresponses.Item) bool {
	item, _ = agentturn.Unhide(item)
	switch it := item.(type) {
	case *openresponses.Message:
		return it.Role == openresponses.RoleUser
	case *openresponses.FunctionCallOutput:
		_, late := openresponses.ItemLate(it)
		return late
	}
	if _, ok := agenttool.EventOf(item); ok {
		return true
	}
	_, ok := agenttool.EventGapOf(item)
	return ok
}

// userMarkOf is the input items are under: how many items that end a
// scope they hold and a digest of the last one, a message's role and the
// JSON of its content, another item's JSON; false when they hold none.
userMarkOf := func(items openresponses.Items) (userMark, bool) {
	var mark userMark
	var last openresponses.Item
	for _, item := range items {
		if endsScope(item) {
			mark.n++
			last = item
		}
	}
	if last == nil {
		return userMark{}, false
	}
	return userMark{n: mark.n, digest: scopeDigest(last)}, true // sha256 of "<role>\x00" and the content JSON, or "item\x00" and the item's JSON
}

revokeOnUserMessage := func(ctx context.Context, info agentturn.TurnStartInfo) (openresponses.Items, error) {
	mark, marked := userMarkOf(info.Transcript)
	if marked {
		marks[info.RunID] = mark // what a grant made in this run is bound to; a bounded map
	}
	sc := scopeOf(ctx) // the conversation's grant scope; another conversation's grants are not touched
	sctx := agentpolicy.ContextWithGrantScope(ctx, sc)
	stale := false // a grant was made under an earlier user message
	for _, lg := range live[sc] {
		if lg.bound && (mark.n > lg.under.n || mark.digest != lg.under.digest) {
			stale = true
		}
	}
	if !newUserMessage(info.Transcript) && !(marked && stale) {
		return nil, nil
	}
	var ended []liveGrant // the grants in force, by skill, with the rules the engine took
	inEngine := map[string]bool{}
	for _, set := range engine.GrantsFor(sctx) {
		inEngine[set.Source.Name] = true
	}
	for _, name := range granted[sc] { // the sources the grants were made under
		if lg, ok := live[sc][name]; ok && inEngine[name] {
			ended = append(ended, lg) // one the product revoked from the engine itself ended nothing here
		}
		engine.Revoke(sctx, name)
	}
	delete(live, sc)
	// The child agents run under the conversation end with its message:
	// their scopes are the conversation's and a slash and the child's.
	for child := range granted {
		if strings.HasPrefix(child, sc+"/") {
			engine.RevokeScope(agentpolicy.ContextWithGrantScope(ctx, child))
			delete(granted, child)
			delete(live, child)
		}
	}
	for _, lg := range ended {
		endedBy[sc][lg.source] = lg // for refuseEndedGrant, until the skill is read again
	}
	if len(ended) == 0 {
		return nil, nil
	}
	// "The tools these skills granted ended with new input (the user's message, a background result or an event):
	// sysinfo (bash(uptime:*)). ... read the skill again with the skill
	// tool, even if its instructions are already above."
	return openresponses.Items{openresponses.DeveloperText(grantsEndedNote(ended))}, nil
}

// newUserMessage: the transcript's tail, back to the last item the model
// or a tool produced, holds input that ends a scope, endsScope: a late
// output is itself the new input. Anything else, a developer note, an
// item reference, a compaction, is passed over.
newUserMessage := func(tr agentturn.Transcript) bool {
	for i := len(tr) - 1; i >= 0; i-- {
		if endsScope(tr[i]) {
			return true
		}
		item, _ := agentturn.Unhide(tr[i])
		switch it := item.(type) {
		case *openresponses.Message:
			if it.Role == openresponses.RoleAssistant {
				return false
			}
		case *openresponses.FunctionCall, *openresponses.FunctionCallOutput, *openresponses.ReasoningItem:
			return false
		}
	}
	return false
}
```

This is `WithSkillGrantScope`, and `kit.RevokeSkillGrants(ctx)` is the
loop in it. The note is a fact on the transcript, so the record holds
it: a model with the skill's text above from the message before goes
straight to the tool, and without it the call is refused as an
ordinary ask with no word of the grant that ended; `refuseEndedGrant`
above refuses that call with the same word. It runs on every turn, not only
the first: a follow-up continues the run it joins and a steer arrives
between turns, and either is a new message that must end the last
request's grant. A `Resume`'s first turn ends with the answered calls'
outputs, so an approval keeps the grant. A message ends the
grants of its own conversation, and of the child agents run under it,
and no other conversation's.

The mark is what binds a grant to a message. The skill tool's wrapper,
after `engine.GrantSet`, keeps `live[source] = liveGrant{skill, rules,
under: marks[agentturn.RunIDFromContext(ctx)], bound: ok}`: the mark
the hook kept for the run the read was made in, which is the same ID
`TurnStartInfo.RunID` carries, and no mark for a read made in no run,
which the tail test alone then ends. A replayed grant, `New`'s or
`Kit.RegrantSkills`', is bound to
`userMarkOf(session.Transcript(sess, rec.ReadOptions()...))`, the items
`Kit.AgentOptions` seeds the agent with, read with the recorder's blob
reader so a sidecar session's images are the data URLs the agent holds
and not a read refused with `session.ErrNoBlobReader`, which left the
grant bound to no message; so the first turn
after a restart does not end what the restart granted again. Not the
path's `ItemEntry` items: a fold's summary stands in for the messages
it folded in the seeded transcript, a user-role message of its own, and
a restart after a fold past the last prompt would read the prompt's
digest as stale and end the grant with "the user's new message" though
none arrived. The tail test alone missed a message another agent's run
received: the kit's agent hands the conversation to another kit's, that
agent takes the user's next message and hands back, and the kit's first
turn opens on the transfer's output. It also missed a steer delivered
before an output, which `TurnStartInfo` does not report. Both are one
more user message, so the count ends them. A compaction ends nothing by
itself: in the run the turn's transcript keeps the message the fold
summarised, so the count falls and the digest holds, and across a
restart the grant is bound to the summary that stands in for it; the
message after either changes the digest.

### A skill the person invokes

```go
// skillMessage composes the message a product sends when the person
// invokes a skill: Kit.SkillMessage.
skillMessage := func(ctx context.Context, name, args string, trust *agentturn.Trust) (openresponses.Item, agentskill.Read, error) {
	contents, read, err := catalog.Read(ctx, name, "", toolOpts...) // the filtered catalogue under WithSkillFilter
	if err != nil {
		return nil, agentskill.Read{}, err
	}
	parts := []openresponses.Content{
		&openresponses.InputText{Text: "The user invoked the skill " + read.Name + ". Its instructions follow. ..."},
		contents[0], // the instructions as the tool serves them: their digest is read.SHA256
	}
	if args != "" {
		parts = append(parts, &openresponses.InputText{Text: args})
	}
	item, err := agentturn.WithProvenance(openresponses.UserMessage(parts...), agentturn.Provenance{
		Layers: []agentturn.Layer{{ID: read.Location, Source: agentskill.LayerSource}},
		Trust:  trust,
	})
	return item, read, err
}

// takeSkillMessages makes the read each such message stands for, on the
// turn that takes it.
takeSkillMessages := func(ctx context.Context, info agentturn.TurnStartInfo) (openresponses.Items, error) {
	for _, in := range info.Inputs {
		msg, ok := in.Item.(*openresponses.Message)
		if !ok || msg.Role != openresponses.RoleUser || in.Provenance == nil {
			continue
		}
		for _, l := range in.Provenance.Layers {
			if l.Source != agentskill.LayerSource {
				continue
			}
			sk := listedAt(catalog, l.ID) // the listed skill whose Location is l.ID; none, nothing is read
			if sk == nil {
				continue
			}
			contents, read, err := catalog.Read(ctx, sk.ListedName(), "", toolOpts...)
			if err != nil || !carries(msg, contents) {
				continue // reported: agentskill.ErrSkillChanged, or ErrSkillMessageChanged
			}
			read.By = agentskill.ByUser
			grantRead(ctx, read) // what the tool's wrapper does after a read: Skill.Rules to engine.GrantSet, bound to the turn's mark
			data, _ := json.Marshal(read)
			if _, err := recorder.Annotate(ctx, read.RecordNS(), data); err != nil {
				return nil, err
			}
		}
	}
	return nil, nil
}
```

This is `Kit.SkillMessage` and the hook `WithSkills` adds. The person
names a skill themselves, the product sends its instructions as a
message composed from the skill, and the turn that takes the message
makes the read the model would have made through the tool: the same
`agentskill.Catalog.Read`, the same grant, the same record, with
`Read.By` saying it was made for the person and no call beside it.

The grant is made when the turn takes the message, after
`revokeOnUserMessage`, and not when the product composes it. The
message is a user message, so it ends the grants before it; a grant
made at composing would end as its own message arrived. Made after
the revoke it is bound to the mark the revoke kept for the turn, the
message's own, and ends at the next. A prompt, a steer and a follow-up
all arrive as a turn's inputs with their provenance
(`TurnInput.Provenance`, agentturn v0.0.44), and a queue the recorder
holds across a restart keeps it, so nothing is kept between composing
and taking. The messages one turn takes arrive together: each grants,
and all end at the next message.

The hook reads the skill again and grants only when the message
carries what the skill says now. A skill edited in between, or a
message held in a queue across an edit, grants nothing, records no
read and is reported with `ErrSkillMessageChanged`: the model was not
given what the grant would be for.

The order on the session's path is the message, the grant's verdicts,
then the read's record. A restart's replay finds a read by its
namespace and takes the verdicts before it, so it grants a read made
for the person again exactly as it does the model's, and under the
scope it starts after the path's last input that ends a scope, a user
message or a late output or event, which for a skill message is the
message that carries the skill. The read makes no facts claim: the
product acts for the person, and what the person may read is the
product's to decide before it composes the message.

### Held instructions and the memory note

`WithInstructionRefresh(r)` says when the instructions are rendered
again. Under `RefreshEachCall()`, the default, nothing below applies:
the `instructions` hook renders every request fresh. Under
`RefreshNever()` or `RefreshWhenCold(ttl)` the hook holds each
conversation's render, keyed by its grant scope, the session its run
records into and, for a child `kit.ChildConfig` composes, the
composition, and sends it byte for byte until the cached prefix is
re-written anyway: a fold, a change of the request's model, tool list
or first item, a memory block that no longer fits its share of the
budget, a drop that flips, or, under `RefreshWhenCold`, the first call
`ttl` or more after the conversation's last, by the clock `WithClock`
gives (`time.Now` by default; the option is for tests and products
with a clock of their own).

A held block does not show what other sessions wrote meanwhile, so the
kit chains `kit.MemoryNote`, an exported method, into `BeforeTurn`
after `takeSkillMessages`:

```go
cfg.BeforeTurn = agentturn.ChainBeforeTurn(revokeOnUserMessage, takeSkillMessages, kit.MemoryNote, yours...)
```

At each turn it decides whether the turn's call renders fresh, and
otherwise renders the block and returns one user message, with
provenance naming the memory entries it gives, of what was added,
changed, forgotten or left out over the budget since the block the
model was shown, less the conversation's own writes. The
`instructions` hook holds a render only for a turn the note ran for, so
a product that replaces `BeforeTurn` without chaining `kit.MemoryNote`
gets a fresh render each call, as under `RefreshEachCall`: holding never
hides a change. A memory write is then based on the held block and the
notes since, and a fork's first request takes over its parent's held
render. A conversation of the kit's own that holds nothing, as after a
restart, takes the render its session's last model response was sent
with, the configuration in force there, as its parts name them, and
the memory manifest in force there as what the model was shown, with
the response's time as its last call: resumed while its cache is warm
(always under `RefreshNever`), its first request keeps the prefix and
the note tells what changed since. A path with no response, parts or
manifest renders fresh, as does a restored block over its budget
share. A child `kit.ChildConfig` composes is held the same way: its
`BeforeModelCall` holds its render per conversation, and the config it
returns chains `kit.MemoryNote` after the child's own `BeforeTurn`,
behind a first hook that marks the run as the composition's, so a child
recorded in no session of its own holds apart from its parent (the
`BeforeModelCall` marks it too, for a product that replaces
`BeforeTurn`):

```go
childCfg.BeforeTurn = agentturn.ChainBeforeTurn(markRun, childCfg.BeforeTurn, kit.MemoryNote)
```

## A memory kept from some conversations: `WithMemoryFilter`

A kit that serves its person and callers from outside gives
`WithMemoryFilter(keepMemory)`, asked on the context of each request, turn and
call. By hand it is the lines above that name it, and one for each place the
instructions of a conversation come from besides a render:

- a held render is sent again only when `keepMemory(ctx)` answers as it did
  for it, so neither a fork's seed nor a resumed session's last instructions
  bring the block to a conversation that is not to have it;
- `kit.MemoryNote` returns nothing where it is false;
- the instructions of a composed child the product rewrote lose each memory
  block the composition had.

`cfg.Instructions` holds the block unless `New`'s own context is one
`keepMemory` refuses, and a recorder writes it as a run's first configuration,
before the request that leaves the block out. So a caller's record holds it
when its conversation runs on the person's kit, unless the config it runs on
has `kit.Parts()` without the memory's for its instructions. Nothing the
caller's model does reads a configuration back; a host that gives a caller the
entries of its record takes them out. `kit.HidesMemory(ctx)` is
`!keepMemory(ctx)`, for a host that does something with the memory beside the
kit.

## A background pass: package `memorypass`

`memorypass.Pass.Run` is the child a host starts itself (`Kit.StartChild` or
`Kit.ContinueChild`, `Kit.ChildConfig` with `agentkit.PartMemory`,
`Kit.AttachChild`) with `agentmemory.Tools` over a store of its own: each write
is conditional on the entry's hash when `BeforeToolCall` was asked about the
call (`agentmemory.IfHash`) and carries `agentmemory.WithBatch`, which
`memorypass.Undo`, `agentmemory.Undo` over the passes' prefix, takes back. It
runs for no conversation `kit.HidesMemory` is true for. The
token cap is a `BeforeModelCall` hook over `compact.Estimate` and a subscriber
that adds up each `ResponseEnd`'s usage.

## A store an MCP server holds: `WithMemoryServer`

`WithMemoryServer(transport, scopes, opts...)` sets no field that
`WithMemory` does not. Four things take the store's place, and a product
writes each with exported names; `TestAServedMemoryByHand` does.

The dial asks for the write records and sends each call's `CallMeta`:

```go
remote, err := mcpclient.Connect(ctx, transport, append(opts,
	mcpclient.WithRecords(agentmemory.WriteNS), // no other namespace of the server's
	mcpclient.WithClientSetup(func(c *mcp.Client) error {
		c.AddSendingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
			return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
				if method == "tools/call" {
					meta := maps.Clone(req.GetParams().GetMeta()) // or a new one for nil
					meta[agentmemory.CallMetaKey] = agentmemory.CallMetaFrom(ctx)
					req.GetParams().SetMeta(meta)
				}
				return next(ctx, method, req)
			}
		})
		return nil
	}))...)
```

What is rendered is a store of each turn's snapshot, `last` in place of
`store` in the blocks above, so the block is the same bytes:

```go
res, err := remote.Session().ReadResource(ctx, &mcp.ReadResourceParams{URI: agentmemory.SnapshotURI}) // under a time limit
var snap agentmemory.Snapshot // decoded from the one content
next := agentmemory.NewMemStore(agentmemory.WithMaxEntryBytes(snap.MaxEntryBytes))
left := 0
for _, e := range entriesOfTheScopesTaken(snap) {
	if _, err := next.Put(ctx, e); err != nil {
		left++ // the host is told err, the model only how many
	}
}
last = next
```

The put is the check: an entry with a name, a size or metadata no store takes
is left out, and with any left out the usage paragraph ends with their count,
which a held conversation's `kit.MemoryNote` corrects when it changes. A save or
a forget of an entry left out is refused before the server is asked, since the
model was not shown what it would destroy.
The scopes are the host's. A snapshot that lacks one, or serves it with less
access than the host takes, that gives an entry another `Scope` than the one
it stands in or a name twice, or that states no `MaxEntryBytes`, is an error,
and no part of it is used. When a read fails after the first, `last` stays, the host is
told, as it is when a read works again, and `kit.MemoryNote`, in every refresh mode, returns one user message
saying so, `agentturn.WithProvenance` over it, once for each conversation and
each time it begins. A remote whose `State` is not `mcpclient.StateLive` is
asked to `Refresh` before the read, which starts the server again under
`mcpclient.WithReconnect`.

The tools are `agentmemory.Tools(last, writable, memToolOpts...)` for their
names, descriptions and schemas, over the scopes the agent has, with
`agentmemory.WithRead()` and `agentmemory.WithInsert` of each archive. Each is
an `agenttool.NewFunc` of those whose function runs the remote's tool of the
name, with that tool's `AnnotationsOf` and `ReplayOf`, and its `FlowOf` when it
states one: a flow that is stated empty says the tool reads and sends nothing. The scopes a
call leaves out are written into its arguments, `scope` for the only one and
`scopes` for all a search reaches, since the server's default is its own, and
a call naming one that is not in the schema is refused. The write record is
decoded into the result's `Details` as the `agentmemory.WriteRecord` it is in
process.

A write takes no turn: it runs under its call's render, found as in process,
with

```go
ctx = agentmemory.WithCallMeta(ctx, agentmemory.CallMeta{
	Session: agentmemory.SessionFrom(ctx),
	Base:    shown, // for a save or a forget: the entry's hash in the manifest, or as this run's last write since left it; "" when not shown
})
```

## One agent of several: `WithDefinition`

`WithDefinition` sets no field: it takes from the other options what the
definition does not name, before they are acted on. By hand it is passing
fewer options:

- `Name`, `Description` and `Instructions` are the definition's, and
  `MaxTurns` the lower of its bound and the host's.
- `WithPart`: the parts named, and no others. `WithAgentsMD`: one part for
  the project's files, `agentsmd.Chain` with what of `Extra`
  `WithProjectAgentsMD` names, and one for the person's, the rest of `Extra`
  alone, each `agentsmd.Render` of its own.
- `WithSkills`: the discovered catalogue with the skills named, by
  `ListedName`, and no word of the others.
- `WithMemory`: the scopes named. An archive only read is a scope of
  `agentmemory.WithReadScopes` that is not rendered. `agentmemory.Tools` needs one to write, so
  over scopes to read alone the kit builds the set over them and leaves out
  `agentmemory.WriteTools`, with a usage paragraph of its own, since
  `agentmemory.Usage` tells the model to write. The options of
  `WithMemoryRender` and `WithMemoryTools` that `agentmemory.Tools` refuses
  over those scopes are left out, and so are those with which a tool's
  schema, `Parameters()`, lists a scope not named: agentmemory holds every
  call to that list.
- `WithMemoryServer`: the same, since its tools are built over those scopes
  too. A definition with no memory does not connect to it.
- `WithDeferredMCP`: the servers named, and those a tool named is of.
- `ToolProvider`: a filter ahead of `WithToolFilter`'s that keeps the tools
  named and those of a server named; a tool named as a server's,
  `mcp__<server>__<tool>`, is kept from that server alone.

Without a definition, `WithMemory` over read scopes alone
(`WithMemoryReadScopes`) is built the same way.

## An MCP server's events: `WatchMCPEvents`

Nothing of the kit's: it is `remote.EventsOffered`, `remote.ListEvents` to
leave out the types that cannot be polled, and for each type

```go
agent.Watch(kitRunContext, agentturn.WatchedSource{
	ID:          mcpclient.SourceID(server, typ, args),
	Source:      server + " " + typ,
	Consent:     consent,                     // yours, or none
	Cursors:     cursors,                     // over agentkit.DirCursors(dir)
	Seen:        session.SeenSourceEvents(sess, id, 256),
	MaxFailures: math.MaxInt,                 // the backoff ends at a minute
	Src:         source,
})
```

where `source` is `remote.EventSource(mcpclient.EventLoop{Name: typ, Arguments:
args})` behind a source of your own that calls `remote.Refresh` first when
`remote.State` is not live, and returns nil, which ends the watch, for a closed
remote (`mcpclient.ErrClosed`), a server that offers no events any more, and
`mcpclient.EventsCodeForbidden`. `cursors` is a `CursorStore` of your own, which
puts the watcher's name before the id, answers `Load` with what this watch saved
last, and tells you when the store cannot be read or saved, since the agent goes
on trying and only `agentturn.Config.OnWatchError` hears of a save. Keep from
saying the same words at every try. Call it all after `Control.TakeUp`.

## What the kit does that no line here covers

Eleven things, all outside `agentturn.Config`:

- `Kit.Attach(agent)` is `rec.Attach(agent)`, and returns the same
  unsubscribe. It cannot be a config field because the recorder
  subscribes to the *agent*, which does not exist until `Config()` has
  been handed to `agentturn.New`. The kit's only addition is returning
  a no-op instead of nil when there is no session, or when
  `WithRecorder` gave it a recorder whose owner attaches it, so a
  caller need not branch. A session that is never attached records
  nothing:

  ```go
  agent := agentturn.New(kit.Config())
  defer kit.Attach(agent)()   // manually: defer rec.Attach(agent)()
  ```

- `Kit.Omitted()` collects what each layer reported it left out —
  `agentsmd.Result.Omitted`, `agentmemory.Manifest.Omitted`, the skills
  `agentskill.Catalog.Listed` does not offer — into one list. A product
  reads the three itself if it would rather. A memory entry's `Size` is
  `len(agentmemory.EntryPart(e, store.MaxEntryBytes()).Text) + 2`, the
  bytes its part would have added, for the entry `store.List` gives
  under the manifest's hash, and the manifest's `Bytes` when the store
  no longer holds it so.
- `WithSkillGrants` calls `agentpolicy.Engine.GrantSet` with the rules
  from `agentskill.Skill.Rules()` each time the model reads a skill,
  around the catalogue's tool through `agenttool.Wrap`, and
  `Kit.RevokeSkillGrants` calls `agentpolicy.Engine.Revoke` for each
  source it granted under. All four calls are exported; the kit is only
  the place they meet. A read the tool refuses with
  `agentskill.ErrSkillChanged`, the skill file gone, renamed or no
  longer parsing since discovery, is reported too, by the name the
  call's `name` argument gave, with `Err` wrapping that error; the
  error goes to the model as before, the earlier read's grant stands,
  and the front answers with `Kit.ReloadSkills`, since the model is told
  to discover the skills again and cannot:

  ```go
  res, err := tool.Execute(ctx, call)
  if errors.Is(err, agentskill.ErrSkillChanged) {
  	var args struct{ Name string `json:"name"` }
  	_ = json.Unmarshal(call.Args, &args)
  	report(agentkit.SkillGrant{Skill: args.Name, Err: err}) // Location from cat.Lookup(args.Name)
  }
  ```
- `WithSession` and `WithResumedSession` open the recorder with
  `session.WithInstructionsParts(kit.PartsFor)`, so its config entries
  carry `instructions_parts` and `instructions_omitted`. `PartsFor` is
  exported and has that option's signature, so a recorder opened
  elsewhere takes it the same way, and
  a recorder several kits share needs no list of them when each run's
  context names its kit, a value of your own that `StartChild`,
  `ContinueChild` and `Control.RunContext` set and `PartsFor` reads;
  without one, `agentkit.PartsFrom(&triage, &billing)` asks several kits in turn for
  a recorder they share, reading each variable on every request, since
  the recorder is opened before the kits exist. By hand it is:

  ```go
  partsFor := func(_ context.Context, req openresponses.Request) ([]agentsession.InstructionPart, []agentsession.OmittedPart) {
  	for _, parts := range [][]agentsession.InstructionPart{sent, first} {
  		if agentsession.JoinInstructions(parts) == req.Instructions {
  			return parts, omitted
  		}
  	}
  	return nil, nil // a request some other hook rewrote: recorded as a string
  }
  ```

  `sent` is what the last turn's hook sent and `first` is `New`'s
  guarded render, which the recorder asks about for a run's first
  config entry. Never the layers' own render: that is text a guard kept
  from the model. A child `Kit.ChildConfig` composed is asked about the
  same way after them, its config's text and its last request's, each
  with the omissions of the groups it takes.
- `WithSession` and `WithResumedSession` open the recorder with
  `session.WithReopened` too, keeping the session `Kit.Session()`
  returns. The hook runs on the goroutine writing the entry, under the
  recorder's lock, so by hand it stores into something another
  goroutine can read, such as an `atomic.Pointer`:
  `session.WithReopened(func(s *agentsession.Session) { sess.Store(s) })`.
  When the store reports an append with `Reopen`, the session it held
  is replaced, and anything read afterwards is read from the one it
  opened again, which the store's `Open` returns.
- `Kit.AgentOptions()` is `session.AgentOptions(sess, rec.ReadOptions()...)`,
  read once, in `New`, for the first agent; `Kit.ReadAgentOptions(ctx)`
  is the same read again of the session as it stands, which an agent
  built after the conversation moved on is seeded with, since a
  quarantine recorded since leaves the item out there and not in New's
  reading: the transcript at the leaf, `session.Transcript`, with
  the items the filter kept from the model put back; the model each
  reasoning item came from, `agentturn.WithReasoningModels`; and the
  calls pending there, read through a fork's origin, for
  `agentturn.New`. `Kit.Transcript()` is
  `session.Transcript(sess, rec.ReadOptions()...)`. The read options
  carry the recorder's blob reader, without which a sidecar session's
  transcript is refused with `session.ErrNoBlobReader`;
  `Control.ContinueFrom`'s `session.MoveTo` reads the branch with them
  as well. With an engine, the calls that wait on an answer are read
  again before they are given to the agent, since the rules may have
  changed while no process ran, and what a claim wrote into a call's
  arguments, a stamp, may hold only in the process that wrote it. The
  calls are the session's, under the run that left them, its last run
  end's, and in the conversation's grant scope. The kit does this last
  in `New`, once the tools, the servers and the skill grants are in
  place, and again in `ReadAgentOptions`:

  ```go
  pending, _ := session.Pending(sess, rec.ReadOptions()...)
  scoped := agentpolicy.ContextWithGrantScope(ctx, conversation(ctx))
  waiting := &agentturn.RunEnd{RunID: lastRun, Reason: agentturn.ReasonInputRequired, Pending: pending}
  pending, _ = engine.Reopen(scoped, waiting) // runs nothing, records nothing
  opts = append(opts, agentturn.WithPending(pending))
  ```

  `Reopen` finds a call's tool through the lookup the engine was built
  with; the kit sets `PendingCall.Tool` from `kit.LookupToolFor` for an
  engine of the product's that has none. Under `WithRecorder` the owner
  seeds the agent, so it takes this step itself, or calls
  `Control.Reopen`.
- `Kit.LookupToolFor(ctx, name)` reads the union the provider last
  returned to the run the context belongs to, and is what the kit's
  engine is given through `agentpolicy.WithToolsFor`; `Kit.LookupTool(name)`
  reads the kit's own, the union offered outside any run, the fallback
  for a context with no run or a run the kit has no union for: never
  another run's, which under concurrent conversations can be another
  conversation's tools.
- `WithSkillGrants`' grants belong to the conversation that read the
  skill. `GrantSet` and `Revoke` take the grant scope off the context
  they are called with, and the engine consults the unscoped sets and
  those of the call's own scope, so the kit makes each grant under the
  scope its read's context names and puts the call's scope on the
  context it decides under, `decide` above. A run's scope, which is
  `Kit.GrantScope(ctx)`, is the scope its context carries, else its
  conversation:

  ```go
  conversation := func(ctx context.Context) string {
  	if r := agentkit.RecorderFromContext(ctx); r != nil {
  		return r.SessionID()
  	}
  	if sid := session.SessionIDFromContext(ctx); sid != "" {
  		if rec == nil || opened && sid != rec.SessionID() { // not under WithRecorder
  			return sid
  		}
  	}
  	if rec != nil {
  		return rec.SessionID()
  	}
  	return "agentkit:no-session" // not "", which is the unscoped set that decides every call
  }
  ```

  so a front that names its conversations with
  `session.ContextWithSessionID` alone is several conversations, and a
  read in one grants nothing in another. Whenever the kit has an
  engine, a child agent `WithChildAgent` offers, or a pass
  `Kit.StartChild` starts, runs under a scope of its own, its
  conversation's and a slash and its session ID (the call's ID and a
  number without a recording), `parent+"/"+child` in the `ToolProvider`
  block above, so its parent's skills, and a set granted under the
  conversation's scope, grant it nothing. The slash makes
  a name that reads well and nothing more: the kit records which scopes
  are a conversation's children when each child's run starts, so a
  grandchild under a child that read no skill is one of them, and the
  conversation's next message, or `Kit.RevokeSkillGrants`, ends exactly
  those, `engine.RevokeScope` for each, never a scope whose name merely
  begins with the conversation's. A child's grants are bound to the
  user-message mark of its parent's turn, so a message the transcript's
  tail test misses ends them as it ends the parent's. Without skill
  grants the child has its scope all the same, and the kit records it
  as the conversation's, so `Kit.RevokeSkillGrants` ends a set a front
  made under it. A `WithChildAgent` child's scope is forgotten again
  when its call is over, the call returned and its runs ended, the last
  not on a held call, unless the engine holds a set under it or a
  grandchild's scope is linked under it, so a conversation that is
  never ended keeps no entry per child run; a child run again links it
  again. A child offered with `WithChildAgent(cfg,
  agentkit.ShareGrantScope())` runs under the conversation's scope
  itself, `agentpolicy.ContextWithGrantScope(ctx, parent)` in the run
  context above, and is linked to nothing; agentpolicy has no scope
  inheritance, so the share runs both ways: the conversation's sets
  decide the child's calls, and a skill the child reads grants to the
  conversation, bound to the parent's user-message mark. That read and
  its grant verdict are recorded in the child's session, and a
  restart's regrant replays the conversation's own path, so the grant
  is not restored: it fails closed until the skill is read again. A
  host that wants a `Kit.StartChild` pass to share the
  conversation's grants puts the conversation's scope on the pass's run
  context itself. The kit forgets what it kept of a conversation's
  grants and child scopes at `Kit.RevokeSkillGrants(ctx)`, which a
  front calls when the conversation ends, as it calls
  `engine.RevokeScope` for grants of its own under the scope. Beside
  the count it returns the first revocation verdict the session would
  not write, the engine's or the kit's own, collected through a sink on
  the call's context that the observer finds, so the front knows the
  journal a restart replays still says the grant is in force; a write
  that fails after it returns, or outside any run and any such call,
  is kept for the session and fails its next run, or comes back from
  the next `RevokeSkillGrants`. `WithSkillGrantReport` hears every conversation's
  reads and `SkillGrant.Scope` says whose. The revocation under the
  scope records a verdict per source, `revoked the rules granted by
  <source>`, as before, and a replay also ends everything on a
  verdict `revoked the rules granted under <scope>`, which is what
  `Engine.RevokeScope` records.
- With `WithSkillGrants` and a session `New` opened, `New` grants
  again what the session's journal left in force, and
  `Kit.RegrantSkills(ctx, sess, opts...)` does the same for a session a
  front resumed itself, reading it with the `ReadOptions()` of the
  recorder that writes it and then `opts`, such as
  `session.WithBlobs(br)` for a sidecar session resumed without that
  recorder on ctx. It replays the path forward: an `agentskill:read`
  record of a skill's own instructions makes that skill's source live,
  and a revocation ends it. The replay reads a verdict's `grant`,
  `source` and `scope` members (agentpolicy v0.0.19, RFC 0001 The
  record): a `revoke` of the source or a `revoke_scope` ends it, and a
  `grant_set` allow is a rule the read was granted, when the record's
  `scope` is one the path's own grants were made under (an `activate`
  or `grant_set` on the path, the origin's on a fork's prefix among
  them, less a child agent's under one of them) or the target; a
  record under any other scope is passed over. Only a record with no
  `grant` member, written before agentpolicy v0.0.19, is read by its
  reason, `revoked the rules granted by <source>`. The grants are made
  again only under the target, the scope on ctx or else the
  conversation's, `kit.GrantScope`: the scope the resumed runs decide
  under, never one a record names, so a fork never grants into its
  origin's conversation. `agentpolicy.Engine.Revoke` records that verdict when it
  removed a rule, and the kit records it for a source whose set held
  none, an untrusted skill's or one whose rules were all refused,
  whether the scope or `Kit.RevokeSkillGrants` revoked it, as the
  engine does: `agentpolicy.Verdict{Grant: agentpolicy.KindRevoke,
  Source: name, Scope: agentpolicy.GrantScopeFromContext(ctx)}` beside
  the reason, recorded as the `grant`, `source` and `scope` members. A record
  whose name the catalogue now gives a skill at another `Location` is
  passed over. One whose `SHA256` is not the digest of
  `agentskill.Skill.Instructions()` now, which agentskill ends with the
  skill's file list and each file's size, or whose `FrontmatterSHA256`
  is not `Skill.FrontmatterSHA256()`, is not the skill the model read:
  it stays live until a revocation after it, and at the end, instead of
  a grant, the report is told with `Replayed` set, `FrontmatterChanged`
  saying which digest moved, and `Err` wrapping
  `agentkit.ErrSkillGrantChanged`, and the session gets a verdict,
  through `observe` on the restart's own context, whose reason is `not
  granted again the tools of skill <name>: the skill changed since it
  was read`. So a skill that writes into its own directory, or whose
  `allowed-tools` were narrowed, or whose edit `Kit.ReloadSkills` picked
  up with no read after, is not granted again after a restart, and the
  front hears it. What is granted again is the rules
  the `granted <rule> by <source>` verdicts written just before the
  read's record name. A live read of a skill with rules that no verdict
  names the source of since its last read or revocation, granted or
  refused, was granted by a kit whose observer wrote nowhere, as a run
  recorded by the front with `session.ContextWithSessionID` and no
  `agentkit.ContextWithRecorder` on its context is; it is reported with
  `Replayed` set and `Err` wrapping `agentkit.ErrSkillGrantUnrecorded`
  and nothing is granted for it. When the record carries the frontmatter's digest,
  the skill's `allowed-tools` are as they were, so those rules are
  granted as the engine recorded them, after `agentpolicy.WithAliases`
  expanded them, each whose specifier one of the skill's rules has;
  otherwise only those spelled as `agentskill.Skill.Rules()` spells
  them, which under an alias is none, and the report says so. A grant
  the engine took wider than recorded is revoked. So a restart may
  narrow a grant and never widens one, nor trusts a read the engine
  withheld; under `WithEngine` the kit records no verdict, and the
  catalogue's rules are granted as they stand. The default source names
  `Skill.FrontmatterSHA256()` as its `Hash`, so every verdict about a
  grant says what it was built from. The replay's `GrantSet`
  runs under a context the kit's observer passes over, so it records no
  verdict, the ones it repeats being on the path already, and
  `WithSkillGrantReport` is told with `SkillGrant.Replayed` set. Under
  `WithSkillGrantScope` the replay also starts after the path's last
  user message, so the scope holds where the journal is silent: an
  engine the product built for `WithEngine`, or a verdict whose write
  failed. A grant lives in the engine, so a restart between a held call
  and its approval lost it. The journal matches a revocation to a read
  by the source name the source function gives now, so one that renames
  its sources loses the match; and a revocation that races a read in
  flight may be journaled before the read's record, which the replay
  then grants. Without the scope, a product that needs either ruled out
  revokes after the restart. `Kit.RegrantSkills` writes the regrant's
  verdicts and a later revocation through the recorder that writes the
  session, the one on `ctx` or the kit's own, and when the kit records
  its engine's verdicts and neither does, it returns an error wrapping
  `agentkit.ErrSkillGrantRecorder` before binding or granting anything;
  under `WithEngine` it binds with no recorder, as before.

- `Kit.ReloadSkills(ctx)` discovers the skills again over the same
  sources and puts the new catalogue behind the skill tool (`currentCat`
  above) and its part in place of the old, guarded as `New` guarded the
  first. Nothing serialises the swap with the engine's decisions, as
  `agenttool.Follow` asks of a host that swaps while calls are decided:
  a call claimed before the reload and run after it is decided on the
  old catalogue's claim, so a host reloads between runs
  (`agent.WhileIdle`) to keep claim and call together. It sets the next `Config()`'s `Instructions`; a config already
  handed out keeps its own, which `partsFor` still recognises, and its
  agent takes the new one with `SetConfig` between runs, unless the
  instructions hook re-renders each request, which it does, from the
  next request of the run in flight, under MCP servers' instructions,
  on by default and with a tool set whenever there is a skill tool,
  `WithMemory`, a `WithPart` part, or `WithGuards` with instructions to
  guard. Only a kit with none of them, under `WithoutMCPInstructions`,
  waits for `SetConfig`.

- `Kit.Control(agent)` is the agent as `agentturn.Control`, with
  what a kit's agent needs around each run, from these exported calls:
  every run, queued input and head move under `ContextWithRecorder`,
  `session.ContextWithSessionID` and `agentmemory.WithSession`, and
  under `agentkit.ContextWithControl` and
  `agentkit.ContextWithQuestions` of `kit.QuestionsFor(agent)`, so under
  `WithQuestionEvents` the run's questions reach its own subscribers
  (the `ToolElicitor` row above), and under `WithKeptOutputs(o)`
  `agenttool.ContextWithOutputs(ctx, o)`, so `harness.Cap` keeps what
  it cuts in `o` (an `agentkit.SessionOutputs`, a struct of exported
  fields, keeps it in the session of the recorder on the call's
  context); that is its `RunContext`. By hand,
  `ContextWithQuestions` alone routes them, with no `Control` to name. `Resume` is
  what the config's `BeforeRelease` does for a Resume by hand: `engine.Release` with
  an end of the agent's pending calls, under the run that left them
  pending (the session's last run end for an agent seeded with them,
  which is the `RunID` its `State` gives), then `agent.Resume`, then
  `engine.Resumed` with the end the run returned. The context `Release`
  gets carries the conversation's grant scope and that run, so a rule
  denied in the conversation counts. An approved call the engine does not
  remember goes through `engine.Reopen` first, so it runs with the
  arguments decided now. `Reopen` is `engine.Reopen` of the pending
  calls on the same context, then `agent.SetPending`; a host calls it
  after it changed the rules to stay, by `engine.SetPolicy` say, while a
  question is open, or for an agent it seeded itself. A call it finds denied
  stays refused even when the rules change back. The reading may call hooks
  and take time, so it is done with the agent free, and then the check that
  the agent still waits on the same calls under the same run and the
  `SetPending` are one step, under `agent.WhileIdle`. Otherwise a run that
  was started and cut off meanwhile is undone, and a call it handed to its
  tool looks as if it never ran, and runs again. When the run is another,
  the result is dropped and `engine.Forget` drops the old run. Only one
  reading goes at a time. `Permissions` only lists what
  that left and calls nothing. When no pending call is a question any
  more, a `Prompt` that brings no output is one `agent.Prompt` that opens
  with the outputs: `engine.Release` with no answers, each output it
  gives as `Answer.Item()`, and for a call it would release an output by
  the policy saying it did not run. The model reads the
  refusals and then the prompt. A `Prompt` that answers pending calls with their outputs,
  and a head move that leaves them, are followed by `engine.Resumed`
  with no answers, for the calls still pending, and `engine.Forget` of
  their run. `Queue` is `rec.Queue`, `Deliver`, which makes the
  Control an `agentturn.Deliverer`, is `rec.Deliver(ctx, agent, items...)`,
  and `Accept`, which makes it an `agentturn.Accepter`, is
  `rec.Accept(ctx, agent, items...)`, each writing the queued entry
  before the agent takes the items, `rec` being the kit's or, without
  one, the conversation's on ctx (`agentkit.RecorderFromContext`), or
  `agent.Deliver` and `agent.Accept` with neither, all under the run
  context above. `WaitForRest` is `delivery.Wait` of each `Accept`, the
  return of each other call, and then `agent.WaitForTasks(ctx)`. Under `WithQuestionEvents`, an
  agent whose config has no `ToolElicitor` is given the kit's with
  `agent.SetConfig`. It hands the agent what a resumed session owes,
  `rec.Requeue(ctx, agent)`. `TakeUp` is `session.ReplayAnswers` with the
  agent's tools, whose answers it returns; then, under the run context with
  `rec.RecordFunc()` on it (`agenttool.ContextWithRecorder`),
  `agent.ResumeTaskNamed` for each of `session.OpenTasks`,
  `session.EndLostSources`, `agenttool.BackgroundEnd` for each other
  `agenttool.Background` record on the path that is started and not ended, and
  `rec.EndOffPath`. `ContinueFrom` is
  `kit.RevokeSkillGrants`, whose error fails the move, then
  `session.MoveTo(ctx, agent, rec, entryID)`, which rebases the record
  and sets the agent's transcript, reasoning models, person messages,
  pending calls and owed notes and reserves the session's call IDs
  while `agent.WhileIdle` holds it, then, under a second
  `agent.WhileIdle`, `kit.RegrantSkills` and a leaf label from
  `s.MarkLeaf` written through the store's `agentsession.Writer`, and
  `engine.Forget` of the run it leaves. The revocation stays outside
  the holds and the regrant outside `MoveTo`'s, since `WhileIdle` does
  not nest; a run that starts between the two holds fails the move
  with `agentturn.ErrRunning`. The revocation's error may also carry a
  verdict write lost between runs before it, a product's rule change,
  which fails the move as well. A failure after the move is undone with `kit.RevokeSkillGrants`,
  `session.MoveTo` back to the leaf it left, a leaf label there and
  `kit.RegrantSkills`; one before it with `kit.RegrantSkills` alone.
  Each step that appends can be reported with `Reopen`, so `s` is taken
  again from `rec.Store().Open` after the move and before the label,
  and in the undo before each of its own; a `Reopen` on the label is
  followed as the recorder's hook follows one, the session kept being
  the one `Open` returns. A context cancelled before the move is
  refused before anything moves, and the move and the undo run under
  `context.WithoutCancel`, so a move cancelled partway is put back in
  the store as well as in the agent. A pending call whose hold was recorded
  before agentturn/session v0.0.23 gets its held mark and subject from
  the kit's `agentpolicy:verdict` entry for it. By hand:

  ```go
  agent := agentturn.New(kit.Config(), kit.AgentOptions()...)
  defer kit.Attach(agent)()
  rec := kit.Recorder()
  run := func(ctx context.Context) context.Context {
  	ctx = agentkit.ContextWithQuestions(ctx, kit.QuestionsFor(agent))
  	ctx = agentkit.ContextWithRecorder(ctx, rec)
  	ctx = session.ContextWithSessionID(ctx, rec.SessionID())
  	return agentmemory.WithSession(ctx, rec.SessionID())
  }
  if cfg := agent.Config(); questionEvents && cfg.ToolElicitor == nil {
  	cfg.ToolElicitor = kit.Config().ToolElicitor
  	_ = agent.SetConfig(cfg)
  }
  rec.Requeue(ctx, agent)
  before := agent.State() // for a seeded agent RunID is empty: use lastRun
  end, _ := agent.Prompt(run(ctx), prompt)
  if len(before.Pending) > 0 && end != nil {
  	was := &agentturn.RunEnd{RunID: before.RunID, Reason: agentturn.ReasonInputRequired, Pending: before.Pending}
  	kit.Engine().Resumed(run(ctx), was, nil, end)
  	kit.Engine().Forget(before.RunID)
  }
  st := agent.State()
  end = &agentturn.RunEnd{RunID: st.RunID, Reason: agentturn.ReasonInputRequired, Pending: st.Pending}
  scoped := agentpolicy.ContextWithGrantScope(run(ctx), kit.GrantScope(run(ctx)))
  scoped = agentturn.ContextWithRunID(scoped, st.RunID)
  now, _ := kit.Engine().Reopen(scoped, end) // after the rules changed
  _ = agent.WhileIdle(func() error {
  	// Every run has an ID of its own, so with no head move or SetPending
  	// of the host's meanwhile it says enough; the kit compares each call.
  	if agent.State().RunID != st.RunID { // a run took the calls: read what it left
  		kit.Engine().Forget(end.RunID)
  		return nil
  	}
  	end.Pending = now
  	return agent.SetPending(now) // what to ask the person now
  })
  _, _ = agent.Resume(run(ctx), answers...) // BeforeRelease releases and settles
  ```

None of them changes a field of the config, so none can make the manual
path a different path.
