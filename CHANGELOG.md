# Changelog

The format is [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/).

## v0.0.37 - 2026-12-29

### Added

- `WithMemoryFilter(keep)`: keeps the memory from the conversations `keep`
  returns false for, asked on each request's, turn's and call's context, over a
  store and over `WithMemoryServer`. Such a conversation has no memory block, no
  memory tool, no memory note and no recorded manifest, also when it is
  resumed or forked off one that had them, and its composed children neither.
  A run on the person's `Kit.Config` still records its instructions, the memory
  among them, as its first configuration; a kit made on a filtered context has
  none. `Kit.HidesMemory(ctx)` says what the filter does.
- Package `memorypass`: a background pass over a memory, `Pass.Run`, in a
  subsession of the conversation, with a token cap, writes held to the entry as
  it was when the host was asked about them, and `Undo`. When it runs and what
  it may write unasked are the host's. It runs for no conversation the filter
  keeps the memory from.
- `Control.TakeUp(ctx)`, for a host that resumes a session: once, before the
  first prompt, it settles what the process before left open. An open task goes
  back to its tool and goes on, or ends as lost; watched sources and other
  background work, on the path and off it, get their ended record. It returns
  the answers for the calls the stop cut off, which run nothing until they are
  given to `Control.Resume`. The host must hold the session alone, and watches
  its sources after it. A host did this by hand with
  `agentturn/session`'s `OpenTasks`, `EndLostSources`, `EndOffPath` and
  `ReplayAnswers`, in an order of its own. Experimental, as tasks are.
- `Control.WaitForRest(ctx)`, for a host that ends when its input does: it waits
  until nothing this Control took is in hand and the agent's tasks are at rest.
  `Agent.WaitForTasks` alone returns too early after an `Accept` to an idle
  agent, before the run that takes the input has begun.
- `WatchMCPEvents(ctx, agent, MCPEventWatch{...})` (experimental, agenttool RFC
  0002) has an agent watch an MCP server's events: it leaves out what the server
  does not offer, starts the server again when its session ended, goes on through
  an outage and reports each failure, a cursor that cannot be read or saved among
  them, the same words not again within ten minutes. `Consent` is the host's word, passed on as given. `Watcher` keeps the
  places of agents apart that share a cursor store and must each hear every event.
- `DirCursors(dir)`, a cursor store with one private file for each source and
  watcher, which several processes may share. It refuses a directory or file
  another user could write (unix).

### Changed

- `SearchOwnSession` finds only what the model no longer has in context, the
  messages a fold took out, and a hit says `earlier in this conversation` in
  place of the session. It found what was in view too.
- `memory_save` no longer takes a `WithMemoryArchive` scope: it replaced a
  passage the model had not been shown. It is refused with words that name
  `memory_patch`, and an agent whose only scopes to write are archives has no
  `memory_save`.
- Needs agentmemory's release with `WithArchive`, `Undo` and `WithBatch`.
- Security: a call accepted when asked is held to the rules in force when the
  answer comes, whoever resumes. `Control.Resume` did so already; now a nested
  call, a child agent's and one an A2A caller approves are refused too when the
  rules changed meanwhile and deny them. The kit sets the new
  `Config.BeforeRelease` of agentturn when it has an engine: `Engine.Release`
  before the calls run, the held ones answered with it, and `Engine.Resumed`
  after, so the verdict on a held call of a child or a served agent, which was
  never reported, reaches the observer and the record.
- **Breaking.** A host that calls `agent.Resume` itself no longer calls
  `Engine.Release` before it and `Engine.Resumed` after: the config does both,
  and a second `Resumed` would report the released calls again. Such a host
  drops both calls in the change that takes this version, never before: under
  the version before it nothing else releases a held call. One that uses
  `Control.Resume` changes nothing.
- Dependencies: agentturn and agentturn/session v0.0.70, up from v0.0.68, with
  `Config.BeforeRelease`; agentmemory and agentmemory/server v0.0.18, up from
  v0.0.17; agenttool, agenttool/mcpclient and agenttool/mcpserver v0.0.53, up
  from v0.0.52; agentpolicy v0.0.26, up from v0.0.25; agentskill v0.0.16, up
  from v0.0.15.

## v0.0.36 - 2026-12-29

- **Breaking.** The module requires Go 1.26 (was 1.25), as openresponses
  does from v0.0.28. A module that requires this one has to declare Go 1.26
  too.
- Dependencies: agentmemory and agentmemory/server v0.0.17, up from v0.0.16;
  agentpolicy v0.0.25, up from v0.0.24; agentsession v0.0.50, up from
  v0.0.49; agentskill v0.0.15, up from v0.0.14; agenttool,
  agenttool/mcpclient and agenttool/mcpserver v0.0.52, up from v0.0.51;
  agentturn, agentturn/front/a2a, agentturn/session and agentturn/tools/a2a
  v0.0.68, up from v0.0.66; openresponses v0.0.28, up from v0.0.27. From
  agentturn v0.0.67, `Agent.CloseTasks` records how a task ended as the
  session closed, and queues its result for the resumed session.

## v0.0.35 - 2026-12-29

### Added

- `Control.Reopen(ctx)` reads the calls that wait on an answer again under
  the rules in force, for a host that changed the policy to stay while a
  question is open or that seeded the agent itself (`WithRecorder`).
  `Permissions` then shows the questions of now. A call it finds denied stays
  refused even when the rules change back, so it is not for a mode a person
  enters and leaves. One call reads at a time, and another meanwhile does
  nothing. Whether or not it is called, `Resume` refuses a call the rules
  deny.

### Changed

- `Control.Resume` refuses a waiting call the rules now deny, approved or
  not, and does not run a held one they now ask about: `Engine.Release`
  reads a call again when the rules changed since it was decided.
- A session resumed while calls wait on an answer has them read under the
  rules in force before the agent gets them, by `New` and by
  `Kit.ReadAgentOptions` (`Kit.AgentOptions`). The question and its reason
  are today's, an approved call runs with arguments this process decided on,
  so a stamp of the process before is replaced, and a call now denied is no
  question. The hooks folded into the engine are called for it, as for any
  decision. Nothing runs, no model is called and nothing is recorded.
- **Breaking** for a host that matched `agentturn.ErrInputRequired` there:
  `Control.Prompt` no longer returns it when the pending calls wait on
  nobody, all of them held and none a question. It reads them under the
  rules in force and opens the prompt with an output for each: a call now
  denied has the policy's refusal, and one still allowed does not run but
  answers `The call was held and did not run, and the conversation went on.
  Call it again if it is still needed.` (for one that may have run, `The call
  was cut off before it finished and may have run; it was not run again, and
  the conversation went on.`), its reason `not released: the conversation
  went on`. A prompt past an open question is refused as before, and so is
  one that comes while `Control.Reopen` reads the calls.
- `Control.Permissions` lists a call that is pending on the agent as the
  agent has it, whatever the end it is given says, and calls nothing.
- `Control.State` gives an agent seeded with a session's pending calls the
  `RunID` of the run that left them, so `Engine.Deferred` finds the question
  after a restart and a front can offer a grant with it. It was empty until
  the agent's first run.
- Dependencies: requires agentpolicy v0.0.24, up from v0.0.23, for
  `Engine.Reopen` and a `Release` under the rules in force.

### Fixed

- `Control.Resume` released the calls without the conversation's grant scope
  on the context, so a rule set for the conversation did not count for a call
  the engine did not remember.
- `Control.ContinueFrom` on a resumed session has the engine forget the calls
  the head leaves, and a move that fails puts them back as they were last
  read.

## v0.0.34 - 2026-12-28

Coming from v0.0.33: no name or signature of agentkit's own is gone. What
breaks comes from the libraries it requires now, and the first two say nothing
when they are forgotten.

- **Records of your own MCP servers.** mcpclient takes a server's record, what
  a tool there puts in its result's `Details` for the session, only of the
  namespaces asked for, and by default of none. For a server whose records you
  keep or act on, pass `mcpclient.WithRecords("your:namespace")` among the
  options of `WithMCP`, `WithMCPTransport`, `AddMCP`, `AddMCPTransport` or a
  `DeferredMCP`; for one given with `WithMCPRemote`, to your own
  `mcpclient.Connect`. Without it the `Details` are the MCP result and nothing
  is recorded.
- **Links to the agents a call reached.** The recorder makes one only of a
  tool you name. For each A2A or a2a-mcp tool pass its name to
  `session.WithCalleeTools`, among the options of `WithSession` or
  `WithResumedSession`, or to your own `session.Start` and `Resume` under
  `WithRecorder`. Without it the session no longer says where that work was
  done, and a reader neither follows it nor counts its cost.
- **A compactor of your own**, `WithCompactor`: the request holds the event
  items themselves, where each one's frame stood in its place, and offers the
  frames beside them (`openresponses.MemberOffers` in its `Extra`). One whose
  endpoint does not read them puts them in place, as an
  `openresponses.ClientAdapter` does. `agentturn.FrameEvents`, `FrameOption`
  and `FrameWith` are gone, for `agentturn.EventOffers`. A replay by request
  hash no longer matches a fold recorded before whose range holds an event.
- **MCP Tasks** are used over protocol 2026-07-28 and later alone. A
  Streamable HTTP server that keeps sessions is on an older one, so a long
  call of its waits for the end where it handed back a task; serve it
  stateless.
- **A task's output** can be read while the task runs and not after; what it
  delivers is its result. By default an ended task is kept for ten minutes,
  where a task was kept for an hour from its start.
- **The session files** are written as agentsession format 0.28, and a file is
  raised when it is appended to. A program with an older agentsession then
  refuses it: update every reader of a store before the first writer.
- **Tests of yours that expect an error** from `WithMemory` with every scope
  read-only: `New` takes it now.

- Added: `WithMemoryServer(transport, scopes, opts...)`, `WithMemory` over a
  store agentmemory's MCP server holds. The host names the scopes it takes,
  with `WithMemoryReadScopes` and `WithMemoryArchive` as over a store, and the
  server's others are not used; a `Definition` chooses among them. The block,
  its budget, the notes, the tools' definitions and the records are those over
  the store, byte for byte.
  - A `memory_save` or `memory_forget` over a change the model has not seen is
    refused by the server, where over a store a save lands and reports it.
  - An entry no store would take as it stands is left out, the block saying
    how many are, and neither saved over nor forgotten: a person must look at
    it. A snapshot whose scopes are at fault is refused whole.
  - When the server stops answering the last block stays, and `MemoryNote`
    tells the model once. `WithMemoryFault(fn)` tells the host of this and of
    the entries left out, and with nil when nothing is wrong any more.
  - Pass `mcpclient.WithClaims()` for a server you started, or `memory_search`
    counts as a tool that sends. `WithMemoryTools` beside it is an error.
- Added: `Definition`, one agent written down as a plain value, and
  `WithDefinition(d)`, which builds it out of what the other options say the
  host has: the parts, tools, MCP servers, skills and memory scopes it names,
  and no others. The host's filters still hold.
  - A name the host does not have fails `New`. A server's tool, `mcp__…`, is
    matched each turn instead, and so is any other that something on the host
    could still bring, one under a server's prefix or beside a
    `WithToolProvider`.
  - A server it names, or names a tool of, must prefix its tools with its own
    name, or `New` says both names. A tool another server gives such a name is
    not the one meant.
  - A memory option that gives or needs a scope the definition lacks is passed
    over, and `New` fails if the memory tools take one all the same. An
    archive can be read and not written, in `MemoryRead`; the block shows
    none.
  - `WithAgentsMD` is two parts to a definition, the project's files
    (`agentsmd.PartID`) and the person's (`PartAgentsMDPerson`), which are
    those of `Options.Extra` that `WithProjectAgentsMD(paths...)` does not say
    are the project's.
- Added: `Definition.Within(maker)`, the narrower of two definitions: what an
  agent may give one it makes. What the maker lacks is left out.
- Added: `WithMCPRemote(name, remote)`: a kit offers an MCP server that is
  connected already, labelled `mcp:<name>`, and does not close it, so the kits
  of several agents share one connection, each with a `WithToolFilter` of its
  own. It is counted with `WithMCP`'s servers in `MCPConnectError.Index`.
- Changed: `WithMemory` with every scope in `WithMemoryReadScopes` is no
  longer an error from `New`: the block is rendered, the model has
  `memory_search` (and `memory_read` as before) and no tool that writes, and
  the usage paragraph says it only reads.
- Changed: a run is recorded with the instruction parts of the kit whose agent
  runs, whichever kit opened the recorder: `StartChild`, `ContinueChild` and
  `Control.RunContext` name it on the run's context, and `Kit.PartsFor` asks
  it first. A request of a kit built `WithRecorder` on another's was recorded
  as one string, and its memory entries' trust was lost, unless `PartsFrom`
  had named the kit when the recorder was opened.
- Changed: each conversation of a kit folds through a compaction transform of
  its own. They shared one, which remembers one fold, so two conversations
  taking turns each summarised its older part again at almost every turn (5
  folds in 8 turns where one alone makes 2), and a `Control.Compact` could
  fold another's request. A child agent that is a call of its conversation, a
  fork among them, still folds through its conversation's.
  `SetCompactionBudget` reaches every conversation with no budget of its own,
  and `ClearCompactionBudgetFor` lets go of an ended one, budget or none.
- Changed: a kit stops offering the tools of an MCP server somebody else
  closed, `Remote.State` saying `StateClosed`, as it does its own at `Close`.
- Changed: requires agentturn and agentturn/session v0.0.66, agenttool and
  agenttool/mcpclient v0.0.51, agentsession v0.0.49, agentmemory v0.0.16 and
  agentpolicy v0.0.23. Two things break there for a host that calls the engine
  itself: `Engine.Answers` leaves a person's own ask to the person, and
  returns the other answers with `ErrUnanswered`; and `Engine.ResetReviews`
  takes the context that names the conversation.
- Changed: `RecordEach` of `examples/a2a` takes the names of the tools that call
  other agents, for `session.WithCalleeTools`.
- Fixed: `VerdictConsent`, and so `WithEvents`: a call the user's own rule
  allows, held since a call beside it is asked about, keeps the rule's consent
  when it is released. Its tasks' events had none and started no run.
- Fixed: `StartChild` and `ContinueChild` give the child a grant scope of its
  own on a kit without a policy engine too. Under `WithRecorder` every child
  of such a kit had the recorder's, and so shared the tools it had loaded, its
  folds and the offer of `memory_read`.
- Fixed: two conversations of one kit that rendered different instructions at
  once could each be recorded as one string.

## v0.0.33 - 2026-12-20

- Added: `MCPConnectError{Index, Label, Err}`, the error `New` (and
  `AddMCP`, and a deferred server's start) returns, wrapped as before with
  the same text, when an MCP server does not connect; `errors.As` finds
  it. `Index` is the server's position among the `WithMCP` and
  `WithMCPTransport` options, from zero (-1 for a deferred server).
- Added: `WithMCPConnectFailure(fn)`: a server that fails to connect
  during `New` is given to `fn`; nil skips it (nothing of it is kept and
  `New` goes on), an error fails `New` with it. Not called once the
  context is done. `AddMCP` and deferred starts are unchanged.

## v0.0.32 - 2026-12-17

- Added: the kit hands recorded presentations back. `Config.PresentRequest`
  is always set, to the hook of the recorder of the conversation the
  request is for, the one on the run's context (`ContextWithRecorder`),
  else the kit's own, and nothing with neither, so a late output or an
  event item the model was sent a frame for in the item's place is sent
  the same way on every later request, whether or not tasks or events
  are on, and a kit with no recorder of its own serving conversations
  through `ContextWithRecorder` hands each its own presentations.
  `WithPresentRequest(fn)` adds a host's hook, joined after it with
  `agentturn.ChainPresentRequest`, so it sees the request with the
  presentations on it.
- Changed: a child `WithChildAgent` builds takes the same hook, which
  finds the child's own session's presentations; `ChildConfig` leaves `PresentRequest` as given.
  `ForkConfig` keeps `FrameLateResult`, `FrameEvent` and `PresentRequest`
  (it cleared the two frames): a fork's input holds its parent's late
  outputs and event items, and a fork that framed them with the default
  would send other text than its parent for the same item. The frames
  only frame; the fork's `Tasks`, `Events` and `Consent` stay off.
- Added: under `WithEventFrame`, compaction frames the events a fold
  sends with the host's frame (`compact.WithEventFrame`), before the
  options a product passes, so its own wins. In the loop's own call of
  the transform the loop's frame is used, as before; the option is for a
  transform a host calls itself.
- Unchanged, and now said: under `WithSkillGrantScope` a background result
  and an event end a grant scope as they did when they were user
  messages. A task's late output, an `agenttool:event` item and an
  `agenttool:event_gap` item end it as a user message does, in the live
  count and tail test and in a restart's replay, so an approval given
  until the next message does not outlive a run that background work or
  an untrusted event started with no person present; an interim output
  and an ordinary call output do not. A record that holds the late
  result as a user message replays as before. The note and the refusal
  that say the grants ended now say "ended with new input (the user's
  message, a background result or an event)" in place of "the user's new
  message" and "the user's last message".
- `WithFilter`'s doc: a filter of the host's own must keep the
  `agenttool:event` and `agenttool:event_gap` items.
- Docs: `WithProviderSlugs` in the README and the manual is now
  `WithIssuer` and `WithAcceptedIssuers`.
- Dependencies: agentturn and `agentturn/session` v0.0.56, up from
  v0.0.52: a task's late result is delivered and recorded as the call's
  late `function_call_output` (not a user message), events as
  `agenttool:event` and `agenttool:event_gap` items, `Config.FrameLateResult`
  and `Config.FrameEvent` frame offers made when a request is built,
  new `Config.PresentRequest` and `Config.EventDataBytes`,
  `agentturn.FrameEvents`, `compact.WithEventFrame`. agenttool and
  `agenttool/mcpclient` v0.0.39, up from v0.0.37: the two event item
  types. agentsession v0.0.47, up from v0.0.45: format 0.26
  (presentations, late outputs). openresponses v0.0.26, up from v0.0.23:
  late outputs and presentations, and the issuer rule of v0.0.24
  (`WithProviderSlugs` is now `WithIssuer` and `WithAcceptedIssuers`).
  `examples/a2a` follows, with `front/a2a` and `tools/a2a` v0.0.56.

## v0.0.31 - 2026-12-16

- Added: `WithDeferredMCP(servers...)` and `DeferredMCP`, MCP servers the
  kit starts at their first use, under `WithToolSearch`. Until then a
  server is one line of `tool_search`'s listing, its prefix and
  description; loading that name, or a tool under the prefix and `__`,
  or `Kit.StartMCP`, starts it, once, bounded by `Timeout`
  (`DefaultMCPStartTimeout`), and `OnStart` is told how it went. Its
  tools are always held, its label is `mcp:<Name>`, and it keeps its
  place among the sources whatever order servers start in. A bare deny of
  its prefix, or of `<prefix>__*`, takes it off the listing and refuses
  the load. `New` starts the servers a resumed conversation has a loaded
  tool of; a conversation `New` did not open calls
  `Kit.ToolSearch().StartLoaded`. `Kit.Offer` offers none of their tools.
- Added: `ToolSearchServer`, `ToolSearchServers` and
  `ToolSearch.StartLoaded`, the same for a `ToolSearch` built by hand.
- Changed: `ToolSearchListing` takes `ToolSearchServer`s as a variadic
  argument, listing those not started after the tools. Without any, its
  text is as before; the change breaks only code that holds the function
  as a value of its old type.
- Fixed: under `WithToolSearch`, `Kit.TeamConfig` no longer lists held
  tools, or tells the model to load them, in its instructions or a
  request's. A handoff team's agent is offered every held tool and no
  `tool_search`.
- Fixed: `tool_search` puts a loaded tool's name on one line, so a name
  holding a line break cannot add a load `ToolSearchLoads` reads back.

## v0.0.30 - 2026-12-11

- Added: `WithInstructionRefresh(r)` with `RefreshEachCall()` (the
  default, as before), `RefreshNever()` and `RefreshWhenCold(ttl)`: the
  held modes keep a conversation's instructions byte for byte between
  requests while re-rendering them would re-write a cached prompt
  prefix, and render them fresh when the prefix is re-written anyway (a
  fold, another model or tool list, a block over its budget share, a
  drop that flips) or, under `RefreshWhenCold`, once the cache has gone
  cold. `Kit.MemoryNote`, chained into `BeforeTurn` after
  `takeSkillMessages` under a held mode, tells the model what changed
  in memory meanwhile as one user message with provenance, leaving out
  the conversation's own writes; memory writes are based on what the
  model was shown. A fork's first request takes over its parent's held
  instructions. A child `ChildConfig` composes holds its instructions
  the same way, with `Kit.MemoryNote` chained after its `BeforeTurn`,
  apart from its parent's even when it records into no session of its
  own. A conversation resumed while its cache is warm (always under
  `RefreshNever`) restores the instructions its session's last model
  response was sent with and the memory manifest in force there, so
  its first request keeps the prefix and the note tells what changed.
  `WithClock(now)` replaces the kit's clock, for tests
  and products with their own.

- Dependencies: requires agentturn and agentturn/session v0.0.52, up
  from v0.0.49 (a child that stops without an answer tells its parent
  what it had got to; peers in process), and agenttool and
  agenttool/mcpclient v0.0.37, up from v0.0.36 (`CallResource`); examples/a2a requires agentturn/front/a2a and tools/a2a v0.0.52.

## v0.0.29 - 2026-12-10

- Added: `WithForkAgent(name, description, call, opts...)` offers the
  kit's own agent, continued on a branch, as a tool. Each call's child
  is a fork of the conversation the call was made in
  (`session.Recorder.ForkCall` of the run's recorder): its session has
  the parent's as its base, before the response that made the call, and
  it runs under `ForkConfig(kit.Config())` as that stands at the call,
  so its first request is its parent's request and one message more,
  instructions and tools byte for byte, and a provider's prompt cache
  serves it the parent's prefix. `call` turns the call's arguments into
  the child's first items and may change the configuration. The fork is
  a conversation of the kit under a grant scope of its own: it holds the
  tools `tool_search` loaded before its base, is offered `memory_read`
  as its parent's last render left it, and a call in flight at a stop
  continues its child after a restart. A fork of a fork is anchored in
  the fork. Without a recorder a call fails with `ErrNoForkRecorder`;
  `ChildParts` is refused, a fork's parts being its parent's, and so is
  `ShareGrantScope`.
- Added: `ForkConfig(cfg)`, a configuration of the kit's as a fork's:
  everything that shapes a request kept, and `Tasks`,
  `KeepTasksOnAbort`, `FrameLateResult`, `RedeliverLate`, `Events`,
  `Consent`, `FrameEvent` and `ToolElicitor`, which belong to the
  conversation a child left, cleared. `docs/manual.md` names the manual
  calls and `docs/composition.md` what can still make a fork's request
  differ from its parent's.
- Dependencies: requires agentsession v0.0.45, up from v0.0.44 (format
  0.24, in which a child with a base is counted for what it wrote), and
  agentturn and agentturn/session v0.0.49, up from v0.0.48, for
  `childagent.WithFork` and `session.Recorder.ForkCall`.

## v0.0.28 - 2026-12-08

- Added (experimental, agenttool RFC 0002): `WithEvents(own...)` has the
  agent take tool events (agentturn's `Config.Events`) and sets
  `Config.Consent` to a hook built from the policy engine's verdicts: a
  call a person approved has consent `person`, a call a rule from a
  source named in `own` allowed has `rule:<source>`, and any other call
  none. `VerdictConsent(own...)` returns that observer and hook, so the
  manual path builds the same thing; the kit chains the observer ahead
  of the product's `WithVerdictObserver`. `WithEventFrame` sets
  `Config.FrameEvent`. `docs/manual.md` names the manual calls, and says
  the kit leaves `Config.OnWatchError` to the product.
- Dependencies: requires agenttool and agenttool/mcpclient v0.0.36, up
  from v0.0.35, and agentturn and agentturn/session v0.0.48, up from
  v0.0.47, for `Config.Consent` and `ConsentCall`, `Config.Events`,
  `Config.FrameEvent` and `Config.OnWatchError`.

## v0.0.27 - 2026-12-07

- Added (experimental, agenttool RFC 0002): `WithTasks` has the agent
  take tasks (agentturn's `Config.Tasks`), and with a session sets
  `Config.RedeliverLate` to the recorder's `Redeliver`, so a late result
  queued without a run is recorded first. `WithKeepTasksOnAbort` and
  `WithLateResultFrame` set `Config.KeepTasksOnAbort` and
  `Config.FrameLateResult`. `docs/manual.md` names the manual calls.
- Dependencies: requires agentturn v0.0.47 and agentturn/session
  v0.0.47, up from v0.0.46 (the agent takes tasks; replay never runs a
  task's call again); agenttool and agenttool/mcpclient v0.0.35, up from
  v0.0.34 (RFC 0002 tasks and events); agentsession v0.0.44, up from
  v0.0.43 (the trigger kind `callee`, format 0.23).

## v0.0.26 - 2026-12-06

- Dependencies: requires agentpolicy v0.0.22, up from v0.0.21: a call
  the policy cannot evaluate no longer holds the calls beside it, so a
  run no longer stops waiting on calls held only beside such a call
  (`Control.Resume` with no answers released them before; it still
  does for a hold an older engine wrote). Requires agenttool and its
  `mcpclient` at v0.0.34, up from v0.0.33 (the `Background` record).

## v0.0.25 - 2026-12-06

- Added: `SessionOutputs`, an `agenttool.Outputs` (agenttool v0.0.33)
  over the session a run records in. A tool output `harness.Cap` cuts,
  or a tool that fits its own result keeps, is a typed blob of the
  recorder's store with an `agentkit.output_kept` entry
  (`OutputKeptNS`, `OutputKept`) that maps the id the model is shown to
  it; `Read` returns only an output that session kept, after a restart
  from its entries, and `AlsoRead` names an earlier writer's namespace
  to honour. `WithKeptOutputs` puts a store on every run a `Control`
  drives (`Control.RunContext`). It moved here from dax.
- Dependencies: requires agenttool and its `mcpclient` at v0.0.33, up
  from v0.0.32; agentturn and its `session` at v0.0.46, up from v0.0.45;
  openresponses v0.0.23, up from v0.0.22.

## v0.0.24 - 2026-12-05

- Dependencies: requires agenttool v0.0.32 and its `mcpclient` at
  v0.0.32, up from v0.0.30; agentturn and its `session` module v0.0.45,
  up from v0.0.44; agentsession v0.0.43, up from v0.0.40; agentskill
  v0.0.14, agentmemory v0.0.15 and agentpolicy v0.0.21; openresponses
  v0.0.22, up from v0.0.21. `examples/a2a` requires agentturn's
  `front/a2a` and `tools/a2a` at v0.0.45, up from v0.0.41.
- Added: `Control.DropQueued`, so a kit's `Control` is an
  `agentturn.Dropper` (agentturn v0.0.45): a front's cancel drops the
  input queued behind the run, and with a recorder the drop is written
  before it returns (`session.Recorder.Control`), so a resumed session
  does not hand that input back.

## v0.0.23 - 2026-11-27

### Added

- `Kit.SkillMessage(ctx, name, args, trust)` is the message a product
  sends when the person invokes a skill themselves: a user message
  composed from the skill's instructions, read as the catalogue's tool
  reads them among the skills `WithSkillFilter` keeps, naming the
  `agentskill` instructions layer with the skill's location. The turn
  that takes the message, as a prompt, a steer or a follow-up, makes
  the read on the person's behalf, in a `BeforeTurn` hook `WithSkills`
  adds after the scope's revoke: it reads the skill again, and when
  the message carries what the skill says now it grants the skill's
  `allowed-tools` as a read through the tool does, bound to that
  message under `WithSkillGrantScope`, and records the read with
  `agentskill.Read.By` set to `agentskill.ByUser` and no call. A
  restart grants it again as it does the model's read. A skill changed
  since the message was composed grants nothing and is reported with
  `ErrSkillMessageChanged`. `SkillGrant.By` says whose read a report
  is of. Closes #151.

### Changed

- With skills configured `Config.BeforeTurn` is set, whether or not
  `WithSkillGrantScope` is.

### Dependencies

- agentturn and agentturn/session v0.0.44, up from v0.0.41:
  `TurnInput.Provenance`, which the hook reads.
- agentskill v0.0.13, up from v0.0.12: `Catalog.Read`, `Read.By` and
  `LayerSource`.


### Documentation

- `Kit.StartChild`'s and `Kit.AttachChild`'s docs, and the manual's
  sleep-time pass, say a host-started child is prompted through its own
  agent with the context returned, never through `Kit.Control`, whose
  `RunContext` puts the kit's recorder's session on the run: a pass kit
  built `WithRecorder` the conversation's recorder would journal the
  pass's memory writes under the foreground session. A test pins where
  the writes go on each path. Closes #149.

## v0.0.21 - 2026-11-16

### Added

- `Kit.SetCompactionBudgetFor(scope, tokens)` gives one conversation
  of the kit, by its grant scope (`Kit.GrantScope`), a compaction
  budget of its own, which `Kit.SetCompactionBudget` then leaves as it
  is: a host that serves A2A callers on the model they started with
  beside the person's conversation switches the person's budget
  without folding the callers earlier than they need. 0 is no budget,
  as kit-wide; a conversation with none set follows the kit-wide
  budget and its later changes. The conversation folds through a
  compaction transform of its own, built with the kit's options, so its
  first own budget costs it the fold the shared transform remembered
  for it, and later ones are that transform's `SetBudget`: a fold in
  flight keeps the budget it began with, and each fold's record
  carries its conversation's budget. A child agent under a grant
  scope of its own whose config carries the kit's `Transform` folds
  through its conversation's. The kit keeps the last 1024
  conversations given one; one past them is back on the kit-wide
  budget, and `Kit.ClearCompactionBudgetFor(scope)` puts one back at
  once, dropping its transform. A host pins the conversations that stay
  on one model, an A2A caller's, at their first run, and keeps the one
  whose model it switches on `SetCompactionBudget`. Closes #146.

### Changed

- `Control.Compact` folds through its own conversation's compaction
  transform: the kit's, as before, unless `SetCompactionBudgetFor` gave
  the conversation one of its own. A `Compact` asked before that stays
  with the kit's transform.

### Fixed

- A memory_read held for approval before a restart, in a conversation
  a front records under `ContextWithRecorder`, runs on the Resume:
  where the kit holds no render for the conversation, its first run
  reads the last render the session it records into holds, the one
  the kit writes the renders to, and is offered memory_read when that
  render dropped the block, where v0.0.20 took `New`'s and the call
  failed with `unknown tool "memory_read"`. What it reads is kept under
  the grant scope the run decides under, so a front that scopes its
  conversations itself is served too, and a session
  `WithResumedSession` resumes is read the same way at its first run,
  in place of v0.0.20's seed at `New` under the session's ID, which a
  front's scoped runs, or a run by hand with no recorder on its
  context, did not find. Closes #147.

## v0.0.20 - 2026-11-15

### Added

- `Kit.SetCompactionBudget(tokens)` changes the budget of the kit's
  compaction while the conversation goes on, agentturn's
  `compact.Transform.SetBudget`: from the next call, a fold in flight
  keeping the budget it began with and the transform its fold memory, 0
  no budget, `ErrNoCompaction` without compaction. A host that sizes the
  budget from the model's context window calls it when it switches the
  model. The kit writes no entry for the change, which is the host's
  setting to record; each fold's recorded `fold` member carries the
  budget and the model it was made under (agentturn v0.0.41). Part of
  #143.

### Changed

- **Breaking**: a summary, or a `WithCompactor` compaction request, now
  names the model of the request being folded for, and a local summary
  is asked under that request's reasoning, `compact.WithModelOfRequest`
  in place of `compact.WithModel` of the agent's model name at `New`
  and the kit's `compact.WithRequest` of the agent's reasoning: an agent
  switched to another model with `Agent.SetConfig` has the next summary
  asked of the new one, where v0.0.19 kept asking the first. A
  `compact.WithModel` in the product's options still wins, and now
  takes no reasoning from the request, so a product that pins a
  thinking model passes its reasoning with `compact.WithRequest`, as it
  did under `WithCompactionModel`. Under `WithCompactionModel` the
  summary names the agent's model as at `New`, as before. Closes #143.

- **Breaking**: `WithAfterToolCall` adds a hook rather than replacing
  the one before it: several are joined with agentturn's
  `ChainAfterToolCall`, in the order given, each seeing the result as
  the hooks before it left it, as `WithBeforeToolCall` appends. A
  product that set it twice to replace the first now runs both, and
  `WithAfterToolCall(nil)` no longer clears an earlier hook: a nil hook
  is passed over. Closes #139.

### Fixed

- A session with `WithMemory` and no index scope no longer records
  `tools_removed: ["memory_read"]` on its first request: the kit's
  `ToolProvider` offers memory_read only while the conversation's last
  render dropped the block (per `Kit.GrantScope`, the last 1024
  conversations to render; one the kit has none for takes `New`'s
  render's, and a session `WithResumedSession` resumes takes its last
  recorded render's, so a memory_read held for approval before a
  restart still runs), so the configuration the recorder writes at a
  run's start is the first request's again (#138's invariant). A
  request whose own render first drops the block offers memory_search
  alone, and the next one memory_read; a render that shows the block
  again still takes it out. `Kit.ChildConfig` applies the same rule to
  a child whose tools hold memory_read, through a `ToolProvider` over
  the child's tools. `Kit.Tools` still lists memory_read. The manual's
  paragraph on a write's base described the save tool v0.0.19 replaced
  and is rewritten. Closes #144.
- Under `WithSkillFilter`, a `Kit.ChildConfig` child whose instructions
  a product rewrote is sent the filtered catalogue: the composition
  holds whichever catalogue the parent's last request carried, the
  whole one before any, and v0.0.19 sent a rewrite it did not know
  unfiltered. A rewrite's catalogue is swapped, whole, when any skill it
  lists is one the kit has listed since `New`, known by its location,
  so a rewrite made before a `ReloadSkills` edited, removed or renamed
  a skill, or one a product mixed its own entry into, is still
  filtered; a catalogue listing none of the kit's skills, another
  kit's or one the product wrote, is left as written, where v0.0.19
  replaced every `<available_skills>` block. `writeManifest`'s read-once rule is
  agentmemory's, agentmemory#58. Closes #142.

### Dependencies

- **Breaking**: requires agentturn and agentturn/session v0.0.41, up
  from v0.0.40, agentsession v0.0.40, up from v0.0.39, and
  openresponses v0.0.21, up from v0.0.20, in the root and in
  `examples/a2a` (front/a2a and tools/a2a v0.0.41 there). A budget of
  0 given to `WithCompaction` or `WithCompactor` is now no budget:
  nothing folds for the transcript's size, and only a fold asked for,
  by `Control.Compact` or by the loop's retry after a context-length
  refusal, is made, where v0.0.19 folded on every request; a negative
  budget is 0. A final answer its provider ended `incomplete` with an
  empty reason now ends the run `ReasonStopped` with
  `StopMaxOutputTokens`, as one with no details does, and a
  `WithChildAgent` child stopped so is reported to its parent as cut
  short at its output limit.
- Requires agentmemory v0.0.14, up from v0.0.13, in the root and in
  `examples/a2a`. agentmemory now states the rule the kit's write turn
  relies on: `WithRendered`'s function is called once per write, before
  any store call, on success and refusal alike, which is where the kit
  gives the turn back. Its record of each session's own writes holds
  the 1024 sessions that wrote most recently, so a kit serving a session
  per caller no longer keeps one per caller for the life of the
  process; a session dropped from it is checked as a call without a
  session.

## v0.0.19 - 2026-11-15

### Added

- `Omission.Kept`: for an AGENTS.md file cut short under
  `agentsmd.Options.Truncate`, reason `truncated`, the bytes of the file
  kept ahead of the marker, agentsmd's `Omitted.Kept`, so `Kit.Omitted`
  reports them and a product need not parse the marker; `Kept` plus
  `Size` is the file's size (#140).
- `WithSkillFilter(keep)`: a per-request filter on the skill catalogue.
  Each request's catalogue part is rendered again from the kit's
  catalogue with the skills `keep(ctx, skill)` refuses left out, and
  left out whole, usage paragraph and all, when none is left, a
  child's request included, and the skill tool runs each call, and
  answers its facts claim (`agentskill.WithFileClaim`), on that
  catalogue's tool, so a name left out is refused as unknown, the refusal
  naming only the skills left, and claims the call alone, never the
  hidden skill's file. Instructions a product rewrote keep the rewrite,
  with each catalogue in them replaced by the filtered one. One
  conversation's catalogue can leave out skills another's lists, such as a person's learned skills
  from an A2A caller; the product decides who is a caller from the
  context. `Kit.Config()`'s instructions and `Kit.Catalog()` hold the
  whole catalogue (#129).

### Changed

- `WithMemory` offers `memory_read`, agentmemory's read by name, beside
  `memory_search` in a request whose block the budget dropped. A scope
  `WithMemoryRender(agentmemory.WithScopeIndex(scope))` renders as an
  index is passed to the tools and the usage paragraph
  (`agentmemory.WithIndexScopesOf`), which then offer and name
  `memory_read` in every request; its entries are parts of the block,
  so `Kit.Omitted` no longer lists them as omitted with reason `index`,
  and an entry left out over the budget is sized by the part it would
  have added under the render's options (`agentmemory.EntryPartFor`), an
  index entry part in an index scope.
- The memory tools are one tool set, and every write, not only
  `memory_save`, runs against the render its own run was shown:
  `memory_forget` is held to the hash that render showed, where it was
  held to whichever run rendered last, and a forget in a run whose render
  the kit no longer has is refused, as such a save is; a patch or an
  insert there runs on no render rather than on another conversation's. Because the tool
  set is one, agentmemory's record of a session's own writes sees every
  write, so a save then a forget of one entry in a batch is no longer
  refused as another session's change. The writes take turns across the
  kit only while agentmemory reads each one's render, not across the
  store write, and a write waiting for its turn gives up when its
  context ends. The refusals for a save or a forget with no known
  render tell the model to read the entry with `memory_read` under an
  index scope, and `memory_search` otherwise.

### Fixed

- Under `WithToolSearch` and `WithInstructionBudget`, `Kit.Config()`'s
  memory block is the first request's: once the tool set exists, the
  block is rendered again under the share the other parts leave, as each
  request renders it, so a listing that grew with a provider's held tool
  bounds the block, or drops it, in the configuration too, with
  `Kit.MemoryManifest` and `Kit.Omitted` following (#138).

### Dependencies

- **Breaking**: requires agentturn and agentturn/session v0.0.40, up
  from v0.0.38, agentsession v0.0.39, up from v0.0.38, agentmemory
  v0.0.13, up from v0.0.12, agentsmd v0.0.6, up from v0.0.5, and
  openresponses v0.0.20, up from v0.0.19, in the root and in
  `examples/a2a` (front/a2a and tools/a2a v0.0.40 there). agenttool,
  agenttool/mcpclient, agentpolicy and agentskill are at their latest
  releases already. A response its provider ended `incomplete` now
  ends the run `ReasonStopped` with agentturn's `StopContentFilter` or
  `StopMaxOutputTokens`, its details on `RunEnd.Incomplete` and the
  refusal on `RunEnd.Refusal`, and the recorder writes such a run as
  `aborted`; `Control` returns that end as the agent gave it, and a
  `WithChildAgent` child the content filter stopped fails its call with
  the refusal, where v0.0.38 called it a stop without an answer. A
  delivery an abort stopped before a run took its items returns
  agentturn's `ErrAborted` from `Control.Deliver` and `Control.Accept`.
  agentmemory's `Store.Forget` takes `PutOption`s: a product's own
  `Store` must add the parameter.

## v0.0.18 - 2026-11-08

### Added

- `WithToolSearch(deferred)` holds back the tools of each source
  `deferred(label, tools)` returns true for, an MCP server's whole list
  or none of it, so their definitions are not sent until the model asks
  for them (#130). A held tool is listed by name and the first sentence of
  its description (`ToolSummary`) in the part `tool_search`
  (`PartToolSearch`, source `agentkit`), placed right after the MCP
  servers' instructions unless `WithOrder` places it, and the
  conversation is offered `tool_search` (`ToolSearchTool`), which loads
  tools by exact name (`"select:a,b"`) or by keywords over names and
  descriptions. A loaded tool is offered from the next request on,
  appended after every tool not held, `tool_search` and the tools loaded
  before it, and stays for the rest of the conversation, so each
  request's tools are the last one's with the loaded appended and the
  cached prefix holds; the recorder writes the change as the config
  entry's `tools_added`. The loaded set is per conversation, by
  `Kit.GrantScope`, so a child agent starts with none loaded, and a
  conversation the kit has not seen starts with the tools its session
  has in force at the leaf (`ToolsInForce`), so a resumed one offers
  what its last request did. Nothing is sent when nothing is held. The
  policy is unchanged: a held tool is decided when it is called, a bare
  deny takes it off the listing, and the kit does not allow
  `tool_search` itself. `DeferMCPTools` holds back every MCP server's
  tools. `Kit.ToolSearch()` returns the state (`ToolSearch.Loaded`,
  `Load`), `Kit.Tools()` sets the new `ToolOrigin.Deferred` on a held
  tool and lists `tool_search` from the source `WithToolSearch`, and
  `NewToolSearch`, `ToolSearch.Offer`, `ToolSearch.Part` and
  `ToolSearchListing` are the manual path (docs/manual.md). A
  `WithPart` id of `tool_search` is refused. The listing is the held
  tools' own text, so it is labelled and fenced as the MCP servers'
  instructions are: the part reads each held server's
  `InstructionsReads` (untrusted) unless `WithTrustedMCPInstructions`
  names it, and the names and summaries sit under a line saying who
  wrote them, inside a code fence longer than any backtick run they
  hold, each collapsed to its own line with no control character.
  `ToolSearchTrust` sets the trust by hand; without it the part reads
  untrusted.
- `ToolSearchLoads(path)`: the tools the `tool_search` calls on a path
  loaded, read from their outputs. The kit's seed for a conversation it
  has not seen is `ToolsInForce` and then these, so a load is kept from
  the moment the call returns: a conversation that stopped after a
  `tool_search` output and before the next request resumes with the
  tool loaded, where the config entry's `tools_added` would only have
  come with that request (#132).
- A held MCP server's instructions are sent from the request that first
  carries one of its tools, the one whose tool list grew, at the
  server's place in the `mcp` part, and stay; before that the server's
  tools are listed, not offered, and its instructions are not sent
  (#133).
- `Kit.Config()`'s instructions are the first request's under
  `WithToolSearch`: the listing and the servers' instructions are
  rendered again once the tool set and the session exist, so a held
  tool of a provider, a `WithDeferredTools` source or a library is
  listed, and a resumed conversation's loaded servers' instructions are
  in (#134).

### Changed

- Requires agentsmd v0.0.5, up from v0.0.4, in the root and in
  `examples/a2a`, for `agentsmd.Options.Truncate`: a product that sets
  it in `WithAgentsMD`'s options has the first AGENTS.md file over the
  bound cut at a line with agentsmd's marker instead of left out, and
  the kit reports it as an omission with reason `truncated` and the
  bytes cut off as its `Size`.
- Under `WithInstructionBudget`, a share that binds the AGENTS.md part
  is handed to the second chain as `agentsmd.Options.RenderedBudget`
  rather than as `Budget` less the first chain's wrapper (#136). The
  part still comes out at or under the share, and now keeps the longest
  run of files that renders within it: the old arithmetic charged the
  wrapper of files the share then left out, so it could leave out one
  more file than it had to. Under `Truncate` the cut is made against
  the rendered size.

### Fixed

- A share with no room for the AGENTS.md part reports every file the
  chain would include as over budget with its whole size, read without
  `Truncate` (#136). Under `Truncate` it used to report a file the
  caller's options cut twice, once `truncated` with the bytes cut off
  and once over budget with the cut part's size, marker included, though
  nothing of it was sent.

## v0.0.17 - 2026-11-06

### Changed

- **Breaking**: requires agentturn and agentturn/session v0.0.38, up
  from v0.0.36, agentsession v0.0.38, up from v0.0.37, agentpolicy
  v0.0.20, up from v0.0.19, agenttool and agenttool/mcpclient v0.0.30,
  up from v0.0.29, and openresponses v0.0.19, up from v0.0.18, in the
  root and in `examples/a2a` (front/a2a and tools/a2a v0.0.38 there).
  Sessions are written as `agentsession/0.21`, which agentsession
  v0.0.37 and earlier refuse: upgrade every reader of a store first.
  Under `WithCompaction` a fold now keeps the person's own messages
  verbatim after the summary (agentturn's `compact` default), and
  `Kit.AgentOptions` seeds them from the record, so a product that
  wants every message folded passes `compact.WithPersonBound(0)` in
  its compaction options. agentpolicy's rule changes, a skill read's
  `GrantSet` and a revocation among them, now return once their
  verdicts have reached the observers, and the kit holds its grant
  lock across them: a `WithVerdictObserver` or `WithSkillGrantReport`
  function must not call `Kit.RevokeSkillGrants`, `Kit.RegrantSkills`
  or `Control.ContinueFrom`, or it may wait forever on the call it
  is reporting. Nothing in the kit's own observer takes that lock.
  `openresponses`' `insufficient_quota` is no longer retried by the
  loop's default.

- **Breaking**: `Kit.RevokeSkillGrants(ctx)` returns `(int, error)`,
  where it returned the count alone (#117), and ends the grant scopes
  of the conversation's child agents with or without `WithSkillGrants`
  (#121). The error is the first revocation verdict the conversation's
  session would not record, the engine's or the kit's own for a skill
  set that held no rule, gathered through a sink on the call's context,
  and else one the session lost between runs since; the engine has
  revoked all the same. A verdict write that fails outside any run and
  outside such a call, a product's own rule change between runs or a
  revocation reported after the call returned, was dropped; it is kept
  for its session, and the next run recorded there fails on it at its
  first hook, or the next `RevokeSkillGrants` returns it. The registry
  of child scopes moved from the skill grants into the kit, so a child
  `WithChildAgent` runs or `Kit.StartChild` starts is linked to its
  conversation whenever the kit has an engine, and a set a front
  activated under a child's scope without skill grants is ended by
  `RevokeSkillGrants`, recorded as a `revoke_scope` verdict, where it
  outlived the conversation. A caller adds the error; one that wants
  the old behaviour ignores it. The docs that said the kit puts no
  scope on a child without skill grants, stale since #109, say what it
  does.

- **Breaking**: `WithChildAgent(cfg, ...ChildOption)` takes the kit's
  choices for the child, `ChildParts`, `ShareGrantScope` and
  `ChildAgentOptions`, where it took agentturn/tools/agent's
  `childagent.Option`s; those go in through
  `agentkit.ChildAgentOptions(...)`, still applied after the kit's own.
  A caller that passed options wraps them:
  `WithChildAgent(cfg, childagent.WithAskParent())` becomes
  `WithChildAgent(cfg, agentkit.ChildAgentOptions(childagent.WithAskParent()))`;
  one that passed none is unchanged (#122, #120).

- `Control.ContinueFrom` moves the head with agentturn/session's
  `session.MoveTo`, which holds the agent through `Agent.WhileIdle`
  while it rebases the record and sets the agent's state, so a run that
  starts after the check no longer runs during the move (#116). The
  move now also reserves the session's call IDs and gives the agent the
  branch's reasoning models and the person's messages, which
  `Control` carried on each run's context and lost respectively; the
  kit's revocation stays outside the hold, and its regrant and leaf
  label run under a second one, so a run that starts between the two
  fails the move with `agentturn.ErrRunning` rather than have the label
  appended in its middle. A revocation the session would not record
  fails the move and puts the grants back (#117), and so does an older
  verdict write the session lost between runs, which
  `RevokeSkillGrants` now names as lost between runs before the
  revocation. A failure after the move goes back with
  `session.MoveTo` to the leaf it left, which reads the agent's state
  there from the record.

### Added

- `Kit.ChildConfig(cfg, ids...)` composes a child agent's instructions
  from parts: the child's own prompt as the `product` part, then the
  kit's parts of the groups `ids` names, such as `PartMemory` or
  `agentsmd.PartID`, as the input guards left them, each with its
  source and trust. The config's `BeforeModelCall` renders them again
  for each of the child's requests, and `Kit.PartsFor` knows both the
  config's text and each render, so a child recorded through the kit's
  recorder writes its config entries as parts and a memory entry's
  `untrusted` label reaches its path trust, as agentsession RFC 0001
  0.21 asks of a writer composing instructions from a layer of known
  trust. The kit keeps every composition made during `New` and the 64
  runtime ones asked for most recently, so calls with ever-new prompts
  do not make a `WithChildAgent` child's run record one string.
  The child's own prompt passes the input guards, in the config text
  and each request, and under `WithInstructionBudget` the memory block
  and the servers' instructions are sized against the child's
  instructions, not the parent's.
  `WithChildAgent(cfg, agentkit.ChildParts(ids...))` offers such a
  child (#122).

- `ShareGrantScope()`, a `WithChildAgent` option, runs the child under its
  conversation's grant scope rather than one of its own, keeping the
  kit's recorder, memory session and user-message mark bindings, which
  a product's own `childagent.WithRunContext` drops, and links no child
  scope. agentpolicy has no scope inheritance, so the scope is shared
  both ways: the conversation's sets decide the child's calls, and a
  skill the child reads grants to the conversation; that read is
  recorded in the child's session, so a restart does not regrant it,
  which fails closed (#120).

- `Kit.TeamConfig`, `Kit.Offer` and `TeamOffer(kits...)` put an
  agentturn `handoff.Team` of kits through the kit's tool pipeline:
  `team.Offer = agentkit.TeamOffer(triage, billing)` sends each agent's
  transfers, under the source `HandoffSource` ("handoff"), through the
  kit's `WithToolFilter`, `WithToolWrap`, duplicate check and policy
  filter beside its own tools, once, since `TeamConfig` is the kit's
  config without its `ToolProvider`. A transfer the policy denies is no
  longer offered, and a wrapper reaches it (agentturn#307, #118). A
  transfer keeps its name over a kit tool that claims it too, such as a
  runtime MCP tool: the kit tool is dropped from that agent's offer and
  reported as a `Conflict` kept by `"handoff"` (#118).

- A `WithChildAgent` child resumes after a restart. Under a kit with a
  recorder of its own the child is given that recorder's loader,
  agentturn v0.0.38's `childagent.WithRecord` with
  `session.Recorder.ChildRecord`, read from the recorder the parent's
  run records into, so the child's tool reports itself keyed: a call in
  flight when the process stopped is run again under its key (the
  answers `session.ReplayAnswers` gives, passed to `Control.Resume`),
  the child continues its session from the record, and under
  `childagent.WithAskParent` its open question is asked again under the
  same parent call; its grant scope is linked to the conversation
  again. A call whose child the record does not hold now fails with
  `childagent.ErrNoRecord`, the outcome unknown, where before the
  replay rule answered it as not run again. A kit with no recorder of
  its own binds no loader (#124).

- `Control.Accept`, so a `Control` is an `agentturn.Accepter`: agentturn
  v0.0.38's delivery in two steps, under `RunContext`, through
  `session.Recorder.Accept` of the kit's recorder or the conversation's
  on the context, which writes each item's queued entry before the
  agent accepts it. It returns once the items are queued, with the
  `Delivery` whose `Wait` gives what `Deliver` returns, so a view
  forwarding a person's steer, such as agentconsole's `client.Direct`,
  answers at once and a second steer sent while a quiet tool runs is
  not held behind the first. `Control.Queue`'s doc no longer says the
  agent's queued event waits for the run's next event, which agentturn
  v0.0.38 changed (#125).

- `WithSessionSearch(opts...)` offers `conversation_search(query, roles,
  limit, start_date, end_date)` (`ConversationSearchTool`), so a
  kit-built agent finds what an earlier conversation said without the
  product writing a scan over `List` and `Reader`. It searches the
  store of the run's recorder with agentsession v0.0.38's `Search` (RFC
  0002, Search), through the store's `Searcher` when it has one, and
  leaves out the calling session (`Recorder.SessionOf`) unless
  `SearchOwnSession()` is given. `SearchFilter(agentsession.ListFilter)`
  selects the sessions, and its `Limit` caps those read,
  `DefaultSearchSessions` (100) when it gives none;
  `SearchOmitRedacted()` and `SearchLimit(n)` (`DefaultSearchHits`, at
  most `MaxSearchHits` a call) shape the rest. `start_date` and
  `end_date` are inclusive, a UTC day or an RFC 3339 instant, turned
  into `Query`'s exclusive bounds, and `end_date` also bounds the
  sessions read by `created_at`, so the cap is spent on sessions that
  can match. `SearchScope(func(ctx, *agentsession.Query) error)`
  adjusts each call's query, the call's own copy, from its context, an
  error failing the call: a product serving several principals over one store sets one
  that confines each call to its caller, or does not offer the tool to
  them. Each hit names its session, the
  session's name, the message's time and role and its snippet, and the
  tool states its flow as reading untrusted content. The tool joins
  the set after the memory tools, labelled `WithSessionSearch`;
  `SessionSearchTool(recorderFor, opts...)` builds it without the kit
  (#108).

### Fixed

- `Kit.ReloadSkills`'s doc said the new catalogue reached the run in
  flight only under `WithMemory` or `WithGuards`. The kit renders its
  instructions each request whenever MCP servers' instructions are on,
  the default, as well as under `WithMemory`, a `WithPart` part or
  guards, so a reload reaches the next request of the run; only a kit
  under `WithoutMCPInstructions` with none of the others waits for
  `SetConfig`. The doc and the manual say both (#123).
- With #121's registry on every engine, a `WithChildAgent` child's
  scope was kept for every child run until `RevokeSkillGrants`, so a
  front that offers child agents and never ends its conversation grew
  an entry per call for the life of the process. The kit forgets a
  child's scope when its call is over, its runs ended and the last not
  stopped on a held call, unless the engine holds a set under it or a
  grandchild's is linked under it; a child run again links it again.
  The child's tool is wrapped with `agenttool.Wrap` for this, so every
  property it declares is reported as before. A set a front makes under
  a child's scope after the child's call is over is the front's to
  revoke with `engine.RevokeScope` (#121).

## v0.0.16 - 2026-11-03

### Changed

- **Breaking**: requires agentturn and agentturn/session v0.0.36, up
  from v0.0.32, agentsession v0.0.37, up from v0.0.28, agenttool and
  agenttool/mcpclient v0.0.29, up from v0.0.24, agentpolicy v0.0.19, up
  from v0.0.17, agentmemory v0.0.12, up from v0.0.10, agentsmd v0.0.4,
  up from v0.0.3, and openresponses v0.0.18, up from v0.0.15, in the
  root and in `examples/a2a` (front/a2a and tools/a2a v0.0.36 there).
  agentturn v0.0.36 records every quarantine, `TurnStart`,
  `ModelRetry`, `RunEnd` and `ModelBlocked` carrying `Quarantined` and
  a new `QuarantineAdded` event for one made between runs, so a resumed
  session no longer sends a quarantined item again (a security fix);
  the kit forwards every event to a child's recorder unchanged and has
  no observer that switches on event types, so nothing in it changes.
  Sessions are written as `agentsession/0.20`, and a file the recorder
  appends to is raised to 0.20, after which agentsession v0.0.36 and
  earlier refuse it: upgrade every reader of a store first. A redactor
  now keeps closed-set members as written (0.20), and
  `ConfigFromRequestParts` keeps each part whole, its trust included,
  and refuses a delta-form part (`Hash`, `Keep` or unresolved), which
  the kit never passes it. Among what
  arrives: agentpolicy's engine reads a tool's facts claim by default
  and records a grant's kind, source and scope as members of its
  verdict; agentturn's `Agent.Deliver` starts no run after a
  terminating result; agentmemory labels every part's trust and adds
  `memory_insert`. `openresponses.ReasoningConfig` holds a map, so it
  can no longer be compared with `==`.
- **Breaking**: a child agent, one `WithChildAgent` runs or one
  `Kit.StartChild` starts, decides under a grant scope of its own
  whenever the kit has an engine, not only under `WithSkillGrants`
  (#109). Since #94 the engine decides every call under the
  conversation's scope, so without skills a child decided under it, and
  a person's "allow for this session" on the conversation let a child
  agent or a sleep-time pass run the tool unasked. A product whose
  grants under the conversation's scope reached its `WithChildAgent`
  children without skill grants no longer has them reach the child. A
  host that wants a `Kit.StartChild` pass to share the conversation's
  grants puts the conversation's scope on the pass's run context
  itself; a `WithChildAgent` child has no such path, and only a grant
  made without a scope, or the policy's own rules, reaches it.
- **Breaking**: `PartMemoryUsage`, the usage paragraph's part, is
  `memory-usage`, where it was `memory:usage`. agentmemory reserves the
  part IDs `memory`, `memory/…` and `memory:…` to the parts its renderer
  writes, and a product's own parts take IDs outside that space
  (agentmemory RFC 0001 §7.2). `WithOrder` still places it with the
  block. A product that told the memory group's parts by their prefix
  adds `PartMemoryUsage`, and a session recorded before records the
  paragraph under the old ID, so the first config entry after the
  upgrade carries its text again under the new one.
- A run fails when the kit cannot record one of its policy verdicts
  in the run's session, where it went on (see Fixed). The first lost
  write of a run fails the kit's next hook in that run, the engine's
  `BeforeToolCall` or `BeforeModelCall`; a verdict lost in the last
  hook a run calls, such as an output guard's on the final answer, and
  one lost between runs, such as a revocation outside any run, are
  still lost, and the engine keeps what it held of a run that failed so
  after deferring a call until `Forget`.
- The text the model reads when a memory write is refused because the
  memory block was left out is agentmemory's `ErrBlockDropped`, which
  no longer says the instruction budget was the reason (#95).
- **Breaking**: the kit sends each consumed MCP server's instructions
  to the model by default, as a part of their own while it offers the
  server's tools (#112, see Added), so every request of a kit whose
  servers give instructions changes, text and hash.
  `WithoutMCPInstructions()` is the way back.
- **Breaking**: `DefaultOrder` is `product, skills, mcp, memory,
  agentsmd`: `PartMCP` places the MCP servers' instructions (#112). An
  order that does not name it puts them right after the product's
  prompt, as the default order does, or first when it names no product
  prompt or ends on it, so a third party's text never follows the
  product's last word; `WithOrder` need not change.
- Docs: `Kit.ReloadSkills` and the manual say the reload is not
  serialised with the engine's decisions, so a call claimed before it
  and run after it is decided on the old catalogue's claim; a host
  reloads between runs, with `Agent.WhileIdle`.
- Docs: the README names `Control.Deliver`, `Control.Compact`,
  `Kit.MCPServers` and `Kit.MCP`, and `docs/manual.md` names the read
  options `Kit.RegrantSkills` reads with.
- Docs: `docs/manual.md`'s `ToolElicitor` row says the loop asks the
  kit's elicitor about a nested call (`agenttool.Invoke`) the policy
  defers, and never an elicitor the invoking tool installed, as of
  agentturn v0.0.35.
- Docs: the README and `docs/manual.md`'s `Model` row say that a model
  that is an `openresponses.ClientAdapter` over a provider's own API is
  built with `openresponses.WithProviderSlugs()`. The kit builds no
  adapter, so the product does; without it an item under another
  provider's slug reaches the provider, which refuses the request.

### Added

- `Kit.ReadAgentOptions(ctx)`: the options that seed an agent with the
  session as the store holds it now. `Kit.AgentOptions` and
  `Kit.Transcript` are New's reading, for the first agent, and say so; a
  second agent seeded from them after a quarantine (agentturn v0.0.36's
  `QuarantineAdded`, or a guard's in a run) held the quarantined item
  and sent it to the model again, though the record's `omit` leaves it
  out.

- `Kit.StartChild(ctx, spawnID)`, `Kit.ContinueChild(ctx, spawnID)`,
  `Kit.AttachChild(agent)` and `ErrNoChildRecorder` (#109): a child
  the host starts itself, such as a sleep-time memory pass, is recorded
  as a subsession of the conversation it serves, over agentturn
  v0.0.36's `Recorder.StartChild` and `ContinueChild` (agentsession RFC
  0001 0.19, a `subsession` link carrying `spawn_id`). The foreground
  session's ATIF export embeds the pass's steps and writes,
  `agentsession.DelegatedWork` counts it, and a pass after a restart
  continues the same child session. The child's context carries the
  recorder, its session for the memory journal and, under
  `WithSkillGrants`, a grant scope of its own, as a `WithChildAgent`
  child's does.

- `WithMemoryArchive(scopes...)` (#107): scopes the memory tools write
  and search and the block never renders, an archive like Letta's
  archival memory. They join the writable scopes `agentmemory.Tools`
  is built over, so `memory_search` finds a passage and
  `memory_insert` (under `WithMemoryTools(agentmemory.WithInsert(...))`)
  adds one, and the usage paragraph names them as searchable and not
  shown; no request's instructions hold a passage. A scope also given
  to `WithMemory` or `WithMemoryReadScopes` is refused by `New`.

- Each consumed MCP server's instructions are a part of their own,
  `mcp:#<n> <what>`, the server's label as its id and source, while the
  kit holds the server and offers its tools (#112, agenttool RFC 0001,
  the MCP `instructions` row): a tool of it passes `WithToolFilter`,
  `WithToolWrap`, the duplicate check and the policy's offer under the
  conversation's grant scope, so a server whose every tool the policy
  denies sends none. The part is labelled `untrusted`
  (`Remote.InstructionsReads`) unless `WithTrustedMCPInstructions`
  names the server, and holds the text under a heading naming the
  server and inside a code fence longer than any backtick run in it,
  so a heading, a separator or a fence the server wrote cannot pass for
  the harness's structure. An added server brings its part from the
  next request, and `RemoveMCP` or `Close` takes it away. The parts are
  charged to the budget after the product's, each whole or omitted, and
  guarded like the rest. `WithoutMCPInstructions` leaves them out.

- `WithPart(id, source, render)` and `PartRender` (#111): a part of the
  product's own, rendered at `New` and for every request, with its
  text, its trust and its omissions. It is placed by `WithOrder` (after
  the kit's own parts by default), charged to `WithInstructionBudget`
  whole as the product's prompt is, guarded like every part, and given
  by `Kit.PartsFor`, so when its text changes mid-session the session's
  next delta carries the new text under the part's id, source and trust
  and every other part stays a part. The only route before was a
  `BeforeModelCall` after the kit's, which left the record one flattened
  string. A hook that rewrites the instructions after the kit's still
  flattens the record for that request, and a part that grows past the
  budget after `New` drops the bounded layers but is sent whole. An id
  the kit composes, one in agentmemory's reserved space, an empty one
  or a repeated one is refused by `New`.

- `Control.Deliver`, so a kit's `Control` is an `agentturn.Deliverer`
  (#106). A message that arrives after a run's last drain, between its
  final turn and its end, starts a run once that run has ended, where
  `Control.Queue` left it in a queue nothing drained until the next
  input. With a recorder the items are written as queued entries
  carrying `deliver` before the agent takes them
  (`session.Recorder.Deliver`). After a terminating result it starts no
  run and returns agentturn's `ErrTerminated` unchanged. A steer is
  `Control.Queue` with `agentturn.QueueSteer`, as before.

- `Control.Compact(ctx, instructions)` and `ErrNoCompaction` (#110): the
  next request folds whatever its budget, with instructions for that
  fold alone, through agentturn v0.0.35's `compact.Transform.FoldNext`
  on the transform `WithCompaction` built, which a product could not
  reach. The fold is reported to `WithFoldObserver` and recorded as an
  automatic one; without a compaction transform Compact returns
  `ErrNoCompaction`. It folds at the next model call, the run in
  flight's or the next run's, not at once. The kit builds one
  transform for every agent configured from it, so the next model call
  of any of them takes the fold, not only the Control's own agent's.

- `Kit.MCPServers()` and `Kit.MCP(label)`, with `MCPServer` (#113): the
  remotes of the MCP servers the kit dialed, New's and those `AddMCP`
  connected, by the label `Kit.Tools` names them with, so a kit product
  reaches a server's resources, prompts and instructions as a product
  that dialed it by hand does. The remotes stay the kit's to close.

- `WithMCPResourceTools()` (#115): each MCP server that advertises
  resources is offered agenttool v0.0.27's `Remote.ResourceTools()`,
  `list_resources` and `read_resource` under its prefix, beside its
  tools, so the model can follow a `resource_link`. They are the
  server's tools to `Kit.Tools`, `WithToolFilter`, the policy's offer,
  conflict detection and the record, for New's servers and added ones,
  and leave with `RemoveMCP`.

### Fixed

- A memory write in a run whose memory block the budget dropped is
  refused where it is decided, before any policy asks a person (#95,
  agentmemory RFC 0001 §6.8). The kit's first `BeforeToolCall` hook
  blocks it, so the chain ends there; it was held, a person was asked,
  and the write was refused when it ran whatever they answered. The
  refusal reads as agentmemory's `ErrBlockDropped`, the text its tools
  give. The dropped render's manifest is
  `agentmemory.Manifest.LeaveOut()`, which records `dropped`, so a
  block dropped over an empty store is told from one shown empty and a
  write composed from it is refused after a restart too; the kit reads
  a drop with `Manifest.Dropped()`, and decides a write with
  `agentmemory.CheckWrite`. A write held before the kit refused it at
  decision, by an older kit's engine or by hooks a product built by
  hand, is still refused when it runs, after a restart too.
- The kit's engine decides every call under `Kit.GrantScope`, with
  skill grants or without (#94). It added the scope only under
  `WithSkillGrants`, so in a kit without skills a set a front activated
  under `Kit.GrantScope`, a person's "for this session", was granted
  and never decided a call, and the person was asked again each time.
  The offer is filtered under the same scope, so a bare deny a front
  activates under it takes the tool off the offer as well as blocking
  its calls.
- The skill tool's facts claim follows `ReloadSkills` (#96). The tool
  `New` offered ran the catalogue in force but answered its facts from
  the tool of the catalogue `New` discovered, so under
  `WithSkillTool(agentskill.WithFileClaim(fn))` a skill the reload added
  was claimed as the call alone, and its files read past a policy that
  holds skill reads to `read`'s rules, and a skill another source now
  held was claimed at the file it no longer served. agentpolicy v0.0.18
  reads a tool's facts by default, so the stale claim decided the call
  with no splitter at all. The tool is now `agenttool.Follow` over the
  tool in force, which answers every property and every call from it.
- The revocation verdict the kit records for a skill's set that held
  no rules carries agentpolicy v0.0.19's members, `grant` `revoke`,
  `source` and `scope`, as the engine's own revocation does, so a reader
  that takes a revocation from the members, as agentpolicy RFC 0001
  draft 0.4 has it, finds it. It carried the reason alone.
- A policy verdict the run's session refuses to record fails the run.
  The kit's observer dropped the error from `Recorder.Annotate`, so a
  run went on under a decision its session said nothing of, and a
  restart could not regrant a skill grant whose verdict was lost. The
  first lost write of a run is now returned by the kit's next hook in
  that run: the engine's `BeforeToolCall`, right after the call's own
  verdict, or `BeforeModelCall`, after the guards. A write outside any
  run, a revocation between runs, has no run to fail and is still lost.
- The answer `Kit.QuestionsFor`, and so `Control.Elicitor` and the
  kit's elicitor under `WithQuestionEvents`, gives the asking tool
  names its decider, `Answer.By` `human`, when the reply names none, as
  agenttool v0.0.28 asks of an answer a person gave. The session
  recorded the answer as a person's already; the tool, and whatever it
  passed the answer to, such as an MCP server or a child agent, got one
  that named nobody. A reply that names its decider keeps it.
- `memory_insert` (agentmemory v0.0.11's `InsertTool`, offered under
  `WithMemoryTools(agentmemory.WithInsert(…))`) is one of the writes a
  request whose memory block the budget dropped is not offered and
  whose run refuses, as `memory_save`, `memory_patch` and
  `memory_forget` are: the kit's list is `agentmemory.WriteTools()`.
- Each memory part carries the trust agentmemory gave it
  (`agentsession.InstructionPart.Trust`): an entry part and an omission
  line their scope's labels, `untrusted` unless the product set them
  with `agentmemory.WithScopeTrust`, and the title, scope headings,
  summary and usage paragraph an empty trust, which reads nothing. The
  session's config entries record it, so a reader knows the memory the
  model was shown came from text a model wrote (agentmemory RFC 0001
  §7.2). The kit dropped it; agentsession v0.0.36's
  `ConfigFromRequestParts` would also have dropped it from the record.
  A session recorded before this release and resumed under it writes
  every memory part's text once more in its first delta, since the
  trust differs from that of the parts in force, which had none.
- An omitted memory entry's `Omission.Size`, and the `size` of its
  `instructions_omitted` element, is the bytes its part would have
  added, `agentmemory.EntryPart`'s text and its separator, as
  agentsession defines an omitted part's size (agentmemory RFC 0001
  §8.1). It was the manifest's `Bytes`, the content's size, which is
  less. Each scope that left an entry out is listed once per render; an
  entry changed or forgotten since the render keeps the content's size.
- The replay of a session's skill grants, at `New` and in
  `Kit.RegrantSkills`, reads agentpolicy v0.0.19's `grant`, `source`
  and `scope` record members (#80, agentpolicy RFC 0001 The record): a
  revocation is the one its members name, and one made under a scope
  the session's path never granted under, another conversation's, no
  longer ends this one's grants, whatever the reason text says. A
  record from before v0.0.19, which has no members, is still read by
  its reason. The records read are those under the scopes the path's
  own grants were made under, a fork's origin's on its prefix among
  them; the grants are made again only under the scope the resumed
  conversation's runs decide under, as before, so a resumed fork never
  grants into its origin's conversation, nor gives it back what it
  revoked after the fork.
- `Control.Queue`, and the new `Control.Deliver`, write through the
  conversation's recorder on the context (`ContextWithRecorder`) when
  the kit has no session of its own, as one kit serving several
  conversations does, so the queued entry is on the record before the
  agent takes the item. Queue fell back to the agent's own, which wrote
  nothing until a run took the item (agentturn#244).
- `Kit.Tools()` lists each MCP server's tools as the server lists them
  now, through `WithToolFilter` and the duplicate check, as the model is
  offered them (#101). It gave the list a server had when it was added,
  so after a server's `tools/list_changed` or a `WithReconnect` restart
  it kept a removed tool and left out an added one. A provider's tools
  are still those it gave at `New`, and after `Close` the servers' are
  gone. The list also goes through the engine's offer filter, under the
  grant scope of the kit's own conversation, so a tool a bare deny takes
  off the offer is not listed, and the filter and wrappers run on every
  call of `Kit.Tools`.
- A sidecar session (`agentsession.Header.Media` `sidecar`) can be
  resumed and moved in. agentturn/session v0.0.35 refuses to read a
  sidecar session's media without a blob reader
  (`session.ErrNoBlobReader`), and the kit read the seeded transcript in
  `New`, and the branch, its models and its owed notes in
  `Control.ContinueFrom`, with none, so `WithResumedSession` failed and
  a head move failed. Each now reads with the recorder's
  `ReadOptions()`. The replayed skill grants were bound to the
  transcript's last user message through the same read, which failed
  silently: the grant was bound to no message, and a message another
  kit's run received after the restart left it in force.
  `Kit.RegrantSkills` reads with the read options of the recorder that
  writes the session and takes more of its own (`opts
  ...session.ReadOption`) for a front that resumed the session without
  one on the context.

## v0.0.15 - 2026-10-25

### Changed

- Dependencies: requires agentsession v0.0.28, up from v0.0.27, in the
  root and in `examples/a2a`. A redacted session now hashes
  independently: a redactor gives each redacted response the
  `request_hash` of the request the redacted session rebuilds for it,
  so readers verify and replay it with no exception for redacted
  entries. Nothing else moves, and no API of this module changes.
- Dependencies: requires agentturn and agentturn/session v0.0.32, up
  from v0.0.30, and agenttool and agenttool/mcpclient v0.0.24, up from
  v0.0.23, in the root and in `examples/a2a` (with agentturn's
  `front/a2a` and `tools/a2a` there). The recorder writes through the
  store's `agentsession.Writer`, and when the store reports an append
  with `Reopen` it opens the session again (agentturn#268). A batch's
  calls wait for the calls `agenttool.Executor.Preceding` names, so a
  `Barrier` tool runs alone in its place.

### Fixed

- After an append the store reported with `Reopen`, the kit kept the
  session the store replaced. `Control.ContinueFrom` read the branch
  from it and marked the head from its leaf after a rebase that
  appended, so the head went back to where the rewind started; its undo
  rebased it and was refused; and `Kit.Session` and the memory
  manifest's reads used it. The kit now opens the recorder with
  `session.WithReopened`, so `Kit.Session` is the session the store
  opened again, and writes `ContinueFrom`'s leaf labels through the
  store's `agentsession.Writer`, following a Reopen reported for one;
  the kit's reads take the session the store holds; and `ContinueFrom`
  takes it again before and after the rebase, before the label, and in
  its undo. A move whose context is cancelled before it starts now
  moves nothing, and the undo runs past a cancel, so a move cancelled
  partway is put back in the store as well as in the agent.

## v0.0.14 - 2026-10-18

### Changed

- **Breaking**: requires agentsession v0.0.27, up from v0.0.20,
  agentturn and agentturn/session v0.0.30, up from v0.0.26, agenttool
  and agenttool/mcpclient v0.0.23, up from v0.0.22, agentpolicy
  v0.0.17, up from v0.0.16, agentskill v0.0.12, up from v0.0.11, and
  openresponses v0.0.15, up from v0.0.14. Sessions are written as
  `agentsession/0.13`, and a file the recorder appends to is raised to
  0.13, after which agentsession v0.0.26 and earlier refuse it: upgrade
  every reader of a store first. A file from before 0.13 that holds a
  `redacted` or `redacted_from` member is not raised, and an append to
  it is refused (agentsession's `ErrNoRaise`). `examples/a2a` requires
  front/a2a and tools/a2a v0.0.30, up from v0.0.16. agentmemory and
  agentsmd have no newer release. agentturn v0.0.30 (from v0.0.29)
  clears an entry's `redacted` member when the recorder copies an entry
  it read (a callee link copied onto another branch, the env a child is
  written with), so a redacted session it resumes takes its run as
  native entries.

## v0.0.13 - 2026-10-11

### Added

- A product that drives an agent by hand hears its questions under
  `WithQuestionEvents` (#99). `ContextWithQuestions(ctx, ask)` names the
  elicitor a run's questions go to, `QuestionsFromContext` reads it, and
  `Kit.QuestionsFor(agent)` is that agent's: its `QuestionElicitor`,
  recorded by the run's recorder as a person's answer, which
  `Control.Elicitor` now returns. The kit's elicitor asks the one the
  run names, then a Control on the run's context, and answers
  cancelled, by the policy, with neither. `Control.RunContext` puts
  both, and docs/manual.md's by-hand block names
  `kit.QuestionsFor(agent)` in place of the `Control` it could not
  name, so it behaves as `Kit.Control` does, not only records alike.

## v0.0.12 - 2026-10-11

### Changed (breaking)

- `Control.Reply` takes a context, as agentturn v0.0.23's
  `agentturn.Control` does. Who answered is the answerer the replier
  names on it with `agentturn.ContextWithAnswerer`, which the record
  writes beside the answer; a reply that names nobody is unattributed.
- Questions as events are opt-in (#97). `Kit.Control` no longer
  installs the question elicitor by itself: under `WithQuestionEvents`
  the kit's config carries it, for a tool's own question, a nested call
  the policy asks about and an MCP server's, and without it a tool's
  questions go unasked, agentturn's default, so a host with nobody to
  answer never waits on one. A product that relied on `Kit.Control`'s
  events passes `WithQuestionEvents`; one that answers by rule passes
  `WithToolElicitor(agentsession.ByPolicy, fn)`.
- A kit serves as many conversations as it has agents, each through
  its own `Kit.Control` (#93). The question elicitor asks the Control
  of the run the question comes from, which `Control.RunContext` puts
  on every run (`ContextWithControl`, `ControlFromContext`), so each
  conversation's questions reach its own subscribers; a run that
  carries no Control answers its questions cancelled, by the policy,
  and asks nobody. `Kit.Control` no longer refuses a second agent.
- `Control.Resume` releases the calls the agent has pending, read from
  its state, not the last end this Control saw (#91, #92). A held call
  is released from the decision that deferred it, so a session resumed
  after a restart, whose engine remembers nothing, releases the held
  calls beside the one the person answers, and a run that ended waiting
  on held calls alone is released by `Resume()` with no answers. The
  release is agentpolicy v0.0.16's two phases: `Release`, then
  `Resumed` with the end the resumed run returned, so a Resume that did
  not start, or stopped with calls still pending, is answered again and
  releases again; the error that asked to answer every pending call
  again is gone.
- `Control.Permissions` reads the question, its subject and the held
  mark from the deferring decision, which agentturn/session now reads
  back from the record, and from the engine's verdict under the end's
  run for a call with no decision, one whose approved batch failed
  before it ran; an empty list for an `input_required` end means
  `Resume()` with no answers releases it (#91, #92).
- A session resumed with a hold recorded before agentturn/session
  v0.0.23, which wrote neither its held mark nor its subject, takes
  both from the kit's `agentpolicy:verdict` entry for the call, so the
  restart reads it as it did before (#91).
- An agent seeded with a session's pending calls reports no run until
  its first; `Kit.Control` names the run that left them pending from
  the session's last run end, so an engine shared across kits
  (`WithEngine`) releases and forgets them under that run.
- `Kit.Control` refuses an agent that is running, as it said it
  would.
- A `Prompt` through `Control` that answers the pending calls with
  their outputs, and a `ContinueFrom` that leaves pending calls behind,
  have the engine forget their run. A prompt whose run failed before
  the outputs went in leaves the calls pending under its own run, and
  the engine holds them there (`Resumed` with no answers) rather than
  forgetting them. `ContinueFrom` gives the agent the
  notes the branch it moves to owes (`session.OwedNotes`), a person's
  words a failed run could not append after their output, and puts
  back the ones the agent owed when it undoes a failed move. A resumed
  session's owed notes arrive with `Kit.AgentOptions`
  (`session.AgentOptions`).
- Requires agentturn and agentturn/session v0.0.26, up from v0.0.22,
  and agentpolicy v0.0.16, up from v0.0.15.

## v0.0.11 - 2026-10-10

- Changed: `Control.Permissions` reads the question, the part it asks
  about (`Subject`) and the held mark from the decision that deferred
  each call (`PendingCall.Decision`, which agentpolicy v0.0.15 fills
  from its verdict), and asks the engine only for a call with no
  decision. An end read back or received over a wire lists the same
  calls as one the engine decided (#89).
- Changed: requires agentpolicy v0.0.15, up from v0.0.12, and agentturn
  and agentturn/session v0.0.22, up from v0.0.19.

## v0.0.10 - 2026-10-10

### Added

- `Kit.Control(agent)`, a kit's agent as `agentturn.Control` (#87). It
  does around each run what a kit's agent needs and a bare agent does
  not: every run, queued input and head move carries the kit's recorder
  and session (`Control.RunContext`); `Resume` puts the answers through
  the engine's `Release` first, so a call the engine only held beside
  an asked one is released with the batch, and refuses an answer
  `Resume` would refuse before releasing anything; `Queue` writes the
  queued entry before it returns; and, when the kit has no elicitor of
  its own, a question asked while a call runs is an
  `agentturn.Question` event, recorded, answered with `Reply`, whose
  note reaches the model. Outside the contract: `Permissions(end)`, the
  calls a run left for someone with the policy's question, not the
  ones the engine only holds; and `ContinueFrom(ctx, entryID)`, the
  head move with the skill grants moved along, undone on failure. It
  is the composition agentconsole's kitbackend and dax each wrote; the
  manual lists its calls. Once it has installed the question elicitor,
  `Kit.Config()` carries it as `ToolElicitor`, so a config applied again
  (after `ReloadSkills`, say) keeps questions as events; a second agent
  cannot take the kit's questions over.
- `WithQuestionEvents()`: a tool's questions, an MCP server's among
  them, are agentturn events answered through `Kit.Control`. The kit
  dials MCP servers with `mcpclient.WithElicitation()` as under
  `WithToolElicitor`, so a server's question reaches the agent's
  subscribers; what the user says with an answer is recorded, and MCP
  does not carry it to the server. Refused beside `WithToolElicitor`.

### Changed

- Requires agentturn and agentturn/session v0.0.19 (up from v0.0.16),
  and agenttool and agenttool/mcpclient v0.0.22 (up from v0.0.15).

## v0.0.9 - 2026-10-09

### Changed

- Requires agentpolicy v0.0.12. No API of this module changes, but
  agentpolicy's `Subjects` now takes the decision's context,
  `func(ctx context.Context, args json.RawMessage) ([]Subject, error)`,
  so a product's splitter in the `agentpolicy.ToolMatcher`s it passes to
  `WithPolicy` changes from `func(args)` to `func(_ context.Context, args)`.
  The kit's refusal of a call only an ended grant allowed
  (`WithSkillGrantScope`) passes the context of the call's decision to
  the splitter too, so a splitter that asks a remote executor is
  cancelled with the decision. The release also makes a sibling whose
  subjects could not be evaluated hold the batch call beside it rather
  than read as blocked, and not keep the failed reading for the batch.

## v0.0.8 - 2026-10-09

### Added

- `WithAgentsMD` can read the AGENTS.md chain through an `fs.FS`, such
  as a container's or a remote workspace's, by setting
  `agentsmd.Options.FS`: `path` and `Root` are then names in that file
  system, `"."` its root, and `Extra` stays OS paths. The option already
  passed `agentsmd.Options` verbatim, so there is no new option; the
  manual path is `agentsmd.Chain` with the same options. (#84)

### Changed

- Requires agentsmd v0.0.3, for `agentsmd.Options.FS`. No API of this
  module changes. (#84)

## v0.0.7 - 2026-10-02

The round 8 findings (#66 to #76).

### Security

- Under `WithSkillGrantScope` a grant is bound to the user message in
  force when the read made it, the count of user messages in the turn's
  transcript and a digest of the last one, and ends on any turn whose
  transcript holds a later one, wherever it sits. The scope read only
  the transcript's tail, so a message another kit's agent received in a
  handoff, whose hand-back opened the holder's turn on the transfer's
  output, ended nothing, and the holder ran under the first message's
  grant. A steer delivered before an output is one more message too. A
  grant a restart makes again is bound to the message the transcript the
  agent is seeded with ends under, `session.Transcript`, so the restart's
  first turn keeps it, after a fold past the last prompt too, where the
  fold's summary stands in for it: a compaction ends nothing by itself,
  in the run or across a restart. (#66)
- A memory write a policy held and a person approved ran in the Resume
  past #53's refusal when the budget had dropped the block of the run
  that composed it: the Resume has no render, so the drop was not seen.
  The kit's BeforeToolCall hook now keeps the render, manifest and drop,
  for every memory write it decides, `memory_patch` and `memory_forget`
  as well as `memory_save`, and the refusal reads it first; after a
  restart, a manifest folded at the call that shows no entry and lists
  one the block held among the omitted is refused on that. When the
  budget drops the block the kit writes `agentmemory.OmitBlock`,
  agentmemory v0.0.10's reason for an entry left out with the whole
  block, on every omitted entry, those a bounded render had already left
  out under the budget as well, and `droppedRender` tests that reason in
  place of the empty one it read. `Kit.Omitted()` reports those entries
  with the reason `block`, where it reported `budget`. A session a kit
  before this release recorded wrote the drop with no reason, and a
  held write in it is no longer refused after a restart on the manifest
  alone. (#69)

### Fixed

- A restart that passes over a skill read because the skill changed
  since, its served instructions, which agentskill ends with the skill's
  file list and each file's size, or its frontmatter, reports it with
  `Replayed` set, `FrontmatterChanged` saying which digest moved and
  `Err` wrapping the new `ErrSkillGrantChanged`, and the session records
  a verdict saying so. Both cases were a bare `continue`, so a grant in
  force when the process stopped vanished with nothing to say why: an
  `allowed-tools` narrowed, a file in the skill grown by a byte, or an
  edit `Kit.ReloadSkills` picked up with no read after. `WithSkillGrants`
  and `ReloadSkills` say what the digest covers. (#72)
- A read the skill tool refuses with `agentskill.ErrSkillChanged`, the
  skill file gone, renamed or no longer parsing since discovery, is
  reported to `WithSkillGrantReport` with `Err` wrapping that error, by
  the name the call gave. The model was told to discover the skills
  again, which it cannot, and the product, which can through
  `Kit.ReloadSkills`, was told nothing. (#73)
- A front that names each conversation with `session.ContextWithSessionID`
  and no `ContextWithRecorder` had the kit's observer write every grant
  verdict nowhere, so a restart's `RegrantSkills` found the read with no
  recorded rules, granted nothing and said nothing. A live read of a
  skill with rules that the session records no verdict for, granted or
  refused, is reported with `Err` wrapping the new
  `ErrSkillGrantUnrecorded`, and `Kit.RegrantSkills` returns the new
  `ErrSkillGrantRecorder` before binding or granting anything when the
  kit records its engine's verdicts and no recorder, on `ctx` or the
  kit's own, writes the session. (#74)
- Under `WithSkillGrantScope` a call that only a grant the scope ended
  would have allowed is refused with a reason the model reads naming the
  skill and the tool that reads it again, until the skill is read again.
  The engine deferred it to the ask rule and what the model read was a
  reviewer's refusal with no word of the skill; the turn-start note was
  several items up, and a model refused acts on the refusal in front of
  it. The refusal is the first hook the kit folds into the engine it
  builds under `WithPolicy`, ahead of the product's, so the engine's
  fold takes the Block: a sibling in the same batch is decided beside it
  and runs when allowed, where a Block chained ahead of the engine left
  the siblings held for a question nobody was asked, and the engine
  records the refusal as the call's verdict. The kit refuses when
  agentpolicy v0.0.11's `Engine.Would`, the engine's own side-effect-free
  decision for the call without the ended grants, is to ask; a call the
  engine allows or denies is left to it. `Would` reads the policy, the
  grants in force, the tool's confinement, every agentpolicy option and
  the hooks folded into the engine, so the refusal no longer gives up
  under an option of the product's, `WithAliases` among them, and no
  longer refuses a call a specifier or a carve-out leaves allowed. The
  product's hooks are called once more for the question, and with hooks
  of the product's, or agentpolicy options that may add some, the kit
  refuses only when an ask rule is behind the verdict, since a hook's
  question would be asked whatever a grant did. There is no
  refusal under `WithEngine`. An ended grant is kept by the source it was made under,
  and `Kit.ReloadSkills` forgets one whose skill the catalogue no longer
  lists, so a deleted skill does not refuse its tool for the rest of the
  conversation. (#76)
- A kit restarted into a handoff wrote its whole memory manifest on its
  first hand-back, since its own last manifest, the base of the delta,
  lives in the kit object. A kit with no last manifest in memory now
  writes a delta on whichever manifest the session's path holds in force
  gives the smallest record. The record is agentmemory v0.0.10's
  `ManifestFold.Record`, the smallest over the manifests the fold holds,
  and the kit keeps no copy of those manifests of its own. (#68)
- A render of a run the kit's session does not record, an agent built
  from the kit and attached to nothing or to another recorder with no
  recorder on its context, was written into that session with no run
  around it, where `foldAtCall` read it as the render of whichever run
  was open, and a save held across a restart was based on it. Such a
  render is not recorded; the run's own saves are based on it in the
  process that rendered it, and a held save of its own after a restart
  is refused. The `Kit` and `WithSession` docs say every agent built
  from a kit with a session is attached to it or prompted under
  `ContextWithRecorder`. (#70)
- `AddMCP`, `RemoveMCP` and `Close` no longer hold the kit's MCP lock
  across a dial or a close, so `Kit.Tools()`, removing another server
  and quitting answer while a sign-in waits in a browser or a server
  takes its grace to close. `AddMCP` takes its number under the lock and
  dials off it; `RemoveMCP` takes the server out of the lists and closes
  it after; `Close` takes every server under the lock and closes them
  together, so quitting costs one grace and not one per server, and
  cancels a dial `AddMCP` has in flight, whose `AddMCP` returns an
  error. `RemoveMCP`'s and `Close`'s docs say the close ends every call
  in flight to the server with `mcpclient.ErrClosed` and returns within
  a few seconds, as agenttool v0.0.15's does, with or without
  `WithToolElicitor`; they no longer say it waits for the calls. (#71)

### Added

- `Kit.GrantScope(ctx)` names the grant scope the kit decides a run
  under, the conversation's session ID, and `SkillGrant.Scope` says whose
  read a report is. `Kit.LookupToolFor(ctx, name)` reads the union the
  provider last returned to the run the context belongs to; the engine
  the kit builds is given it through `agentpolicy.WithToolsFor`, so two
  runs off one kit whose tool lists differ each read their own, where
  `Kit.LookupTool` read whichever list was offered last. A run the kit
  has no list for reads the kit's own, the one offered outside any run,
  never another run's, and `LookupTool` now answers that list too, for a
  context with no run. (#43 of agentpolicy)

### Changed

- Requires agentturn and agentturn/session v0.0.16, agentsession
  v0.0.20, agenttool and mcpclient v0.0.15, openresponses v0.0.14,
  agentpolicy v0.0.11, agentskill v0.0.11 and agentmemory v0.0.10,
  the releases that carry the sibling APIs the entries here use.
  Under agentturn v0.0.16 a session is written in agentsession format
  0.11, which names an instruction part or an omitted run the path
  already holds rather than repeating it: in a handoff between two
  kits the config entry at each hand-back after the first fell from
  about 80 KB to about 13 KB.

- Skill grants are per conversation. A grant is made under the grant
  scope of the conversation that read the skill,
  `agentpolicy.ContextWithGrantScope` keyed by its session ID, and the
  engine decides only that conversation's calls by it, so one kit serves
  any number of conversations: a skill read in one grants nothing in
  another, and a read in a second is granted there. The kit put the
  engine's one grant set on the first conversation it served and, at the
  first call it decided in a second, revoked every grant and granted
  nothing after; that mechanism is gone, with `ErrSkillGrantConversation`,
  its guard, its verdicts and its report with no skill (#44, #59). A
  front that matched that error matches nothing now, and a front that
  built a kit for each conversation to get this can build one. The
  scope is on the context the kit's engine hook and tool provider call
  the engine with, so a product that calls the engine for a
  conversation, `Engine.Answers` on a `Resume`, `Engine.GrantsFor`,
  `Engine.RevokeScope`, puts `Kit.GrantScope(ctx)` on its context. A
  scope a front puts on the context with `agentpolicy.ContextWithGrantScope`
  is the conversation's scope; a run with no session and no recorder has
  one scope of the kit's own, not the unscoped one, which would decide
  every conversation's calls. Under `WithSkillGrants` a child agent
  `WithChildAgent` offers runs under a scope of its own, under its
  conversation's: its parent's skills grant it nothing, a skill it reads
  is its alone, and its conversation's next message ends the grants of
  the children run under it, also a message the transcript's tail test
  does not see, since a child's grants are bound to its parent's turn's
  user-message mark. The children of a scope are recorded when each
  child's run starts, so a grandchild that reads a skill under a child
  that read none is reached too, and ended exactly, never matched by
  name, so scopes a front
  names "user/4" and "user/42" are two conversations. Without skill
  grants the kit puts no scope on a child's context, and a scope the
  product put on the host's, with grants of its own under it, is the
  child's. `Kit.RevokeSkillGrants(ctx)` ends one conversation's grants
  and its children's, and is what a front calls when a conversation is
  over, since nothing else tells the kit; the kit then forgets what it
  kept of them. The engine consults every set not so ended for every
  decision, so a server whose conversations end for good calls it, or
  runs under `WithSkillGrantScope`. A call with a bare context revokes
  the kit's no-session scope and no conversation's. The scope state is guarded by one lock across
  conversations, held across the engine's `GrantSet` and `Revoke` and the
  journal writes they trigger, so a slow session store in one conversation
  delays a skill read in another; a lock per scope would remove that.
  Each revocation is still a verdict per source in the conversation's
  session, `revoked the rules granted by <source>`, so a restart replays
  it as before, and `RegrantSkills` and `New` grant a session's reads
  again under its scope, or under the scope their context carries when
  the front names its conversations' scopes with
  `agentpolicy.ContextWithGrantScope`, since the session does not record
  it; a replay also reads `Engine.RevokeScope`'s
  verdict as ending every grant of the conversation. `RegrantSkills` no
  longer refuses a second session.
- Under `WithSkillGrantScope` a call that only an ended grant would have
  allowed is now refused by the kit with a reason naming the skill, where
  the engine held it for the ask rule and a reviewer answered (#76). A
  front that showed such a call as pending sees a run that ends `done`
  with the refusal in its output instead, and the model reads the
  skill again before it calls; the other calls of its batch are decided
  as they would have been without it, so an allowed sibling runs rather
  than waiting on the refused call. The kit refuses when the engine's
  `Would` says it would ask, and under `WithEngine` nothing is refused.
- `Kit.RegrantSkills` returns `ErrSkillGrantRecorder` instead of nil
  when the kit records its engine's verdicts and no recorder, on `ctx`
  or the kit's own, writes the session it was given; it granted
  nothing in that case before, and now says so (#74). A front that
  called it on a bare context passes the conversation's recorder with
  `ContextWithRecorder`. Under `WithEngine` nothing changes.
- `WithCompaction` sends the summary request under the agent's
  reasoning only when the agent's model writes the summary. Under
  `WithCompactionModel` or `WithCompactor` it sets none: the product
  chose that model knowing it, and a configuration meant for the agent's
  may be refused by, or wasted on, another. For an agent at effort low
  or above the summary is still asked at that effort, and the doc says a
  thinking model spends part of the summary's cap reasoning, so a
  product whose agent thinks passes a `compact.WithRequest` at effort
  none, or the lowest its provider accepts; the kit does not pick a
  lower effort itself because it does not know that floor, and several
  reasoning models refuse none. (#75)

### Documentation

- The by-hand `AddMCP` block in `docs/manual.md` checked `Connect`'s
  error after it used the server, so a server that failed to start
  panicked; it checks first, and every elided value in the manual's Go
  blocks is spelled out. `TestManualGoBlocksParse` parses every Go block
  of the manual and the README, so a block that stops parsing fails the
  build. (#67)
- `Kit.Engine` says a front calls `Engine.Forget` for a run that ended
  with no pending call, since the kit has no run-end hook (agentturn
  #208).

## v0.0.6 - 2026-10-01

The round 7 findings (#52 to #64), and the siblings' round 7 releases
taken up.

### Security

- A front that names each conversation with
  `session.ContextWithSessionID` and no `ContextWithRecorder`, as
  agentturn/front/a2a's `WithRecorderFor` example does, is several
  conversations to the kit's skill grants, not one. They took every run
  for the kit's own conversation, so one conversation's skill read
  granted every other's calls, and #44's leak was open there. A run's
  conversation is now the recorder on its context, else the session the
  context names, unless that is the kit's own or a child's of a run the
  kit served, else the kit's own session. Under `WithRecorder` every
  session of the recorder is one conversation, as before. (#58)
- A restart never grants a skill whose frontmatter changed since the
  read. The replay compared only the digest of the instructions served,
  which does not cover `allowed-tools`, so a rewrite of `allowed-tools`
  that left the body alone was granted again. A read now records
  agentskill's `FrontmatterSHA256`, and the replay passes over one whose
  skill's frontmatter is no longer that. The default source names the
  digest as its `Hash`, so every verdict about a grant says what it was
  built from, and `WithSkillGrants` says how a product binds a person's
  approval to it. (#63)

### Fixed

- Under `agentpolicy.WithAliases` a restart grants again what a skill's
  read was granted. The engine records a rule as it granted it, after
  the alias expanded it, and the replay looked for the skill's own
  spelling, found nothing, and granted nothing, silently: a task
  approved after a restart had every call its skill allowed asked
  about. When the read recorded the frontmatter's digest and the skill
  still has it, the rules are granted as the engine recorded them; a
  replay that finds none of a read's rules reports it, and one the
  engine takes wider than recorded is revoked. (#57)
- `WithCompaction` sends the summary request under the agent's
  reasoning, `WithReasoning`'s or `WithRequest`'s, through a
  `compact.WithRequest` of its own ahead of the product's options. A
  thinking model left at its server's default reasoned through the
  summary's cap and answered no text. (#60)
- A kit that resumes a session seeds the agent with all of agentturn
  v0.0.15's resume state: `Kit.AgentOptions` is `session.AgentOptions`
  read with the recorder's `ReadOptions`, so the model each reasoning
  item came from is known after a restart and a fork's prefix calls are
  read through its origin; `Kit.Transcript` is `session.Transcript`,
  with the items the filter kept from the model put back; and under
  `WithCompaction` the fold is given `session.CompactOptions`, so it
  backs off from a fold that failed before the restart rather than
  asking for the same summary again. (#64)
- A memory block the instruction budget drops takes `memory_save`,
  `memory_patch` and `memory_forget` out of that request, and the run
  refuses them, so a model shown no block and no word on the tools no
  longer saves over entries it never saw. `memory_search` stays. (#53)
- A held `memory_save` folded from the path after a restart is refused
  when another run's render may be the last before the call: another
  run open at the call, or one started between the call's run and the
  call. Two runs sharing a session based the save on the other run's
  render, and a write made in between was lost with nothing reported.
  (#56)
- Each turn of a kit handed back to reads only the manifest records
  written since the turn before. The kit folded every record from the
  session's root whenever the other kit's was last, which in a handoff
  is every turn: 92 ms at the 100th hand-back, growing. The fold is now
  `agentmemory.ManifestFold`, kept per session. (#55)
- When another conversation ends a kit's skill grants, the owner's
  session records a verdict naming that conversation ahead of the
  revocations, `WithSkillGrantReport` is told once, with no `Skill` and
  an `Err` wrapping `ErrSkillGrantConversation`, and the owner's own
  read after it names the conversation that ended them, where it named
  the owner twice. `Kit.RegrantSkills` writes a later revocation to the
  kit's own recorder when the context carries none and that recorder
  writes the session. (#59)
- Under `WithSkillGrantScope`, a user message that ends a grant in force
  gives the turn a developer note naming the skills and their rules and
  saying that a read restores them. A model with the skill's text above
  went straight to the tool and was refused as an ordinary ask. (#61)

### Added

- `Kit.ReloadSkills` discovers the skills again over the sources `New`
  was given and puts the new catalogue behind the skill tool, the skill
  grants and the skills part, for an agent that writes a skill and uses
  it in the same conversation. A config returned before keeps its
  instructions until its agent is given the new one, unless the kit
  re-renders them each request. (#62)
- `SkillGrant.FrontmatterChanged`: the skill file's frontmatter changed
  since discovery, so the grant is the rules as loaded. (#63)

### Changed

- The memory manifest a kit handed back to records is a delta on its
  own last manifest when that is smaller than one on the manifest in
  force, which after a handoff is the other kit's. agentmemory v0.0.9's
  `ManifestFold` resolves such a delta and `ApplyManifestRecord` refuses
  it, so a reader of a session a handoff wrote folds with
  `ManifestFold`; agentkit v0.0.5 and earlier read such a record as one
  that does not fold, and write their next manifest whole. (#55)
- Requires agentturn and agentturn/session v0.0.15, agentsession
  v0.0.19, agenttool and mcpclient v0.0.14, agentpolicy v0.0.10,
  agentskill v0.0.10 and agentmemory v0.0.9. agentskill v0.0.10 serves
  a skill read by the path `SKILL.md` as its instructions, so such a
  read now grants its `allowed-tools`, and reads the skill file at each
  call.

### Documentation

- `WithFoldObserver` and the README say a failed fold is observed too,
  with `Fold.Err` set and the transcript sent whole, and that a front
  tells the two apart by `Err`. (#52)
- `docs/manual.md` says its blocks need agentturn v0.0.15 or later, and
  what an earlier one does to the fold block; the siblings' releases
  now require it, so a product on them selects it. (#54)
- `docs/ordering.md` no longer says the kit's `WithOnFold` replaces a
  product's, which it has not since v0.0.4.

## v0.0.5 - 2026-10-01

### Added

- `Kit.AddMCP` and `Kit.AddMCPTransport` connect an MCP server after
  `New`, and `Kit.RemoveMCP` closes one. A server added mid-session is
  dialed as `New` dials one, with `WithMCPStderr` and the elicitation
  `WithToolElicitor` asks for, labelled `mcp:#<n> <what>` after the
  servers before it, and offered from the next turn, after `New`'s
  servers and ahead of `WithToolProvider`'s. A name it shares with a
  tool offered now is an error and the server is closed. `Kit.Tools()`
  lists its tools until it is removed, and `Close` closes it. By hand it
  is a provider over a locked list of remotes, which `docs/manual.md`
  writes out. (#50)

### Changed

- Requires agenttool and agenttool/mcpclient v0.0.13. No API of this
  module changes with them.

### Documentation

- `WithMCPTransport` shows how to keep an OAuth-protected server's
  grant with mcpclient's new `StoreTokens`, keyed by the endpoint and
  the user a kit is built for, so a restart does not mean consenting
  again. `WithMCP`, the README and `docs/composition.md` point a front
  that builds a kit per user at it.

## v0.0.4 - 2026-10-01

The round 6 findings (#37 to #47), and the siblings' round 6 releases
taken up.

### Security

- A skill grant no longer reaches another conversation. A grant is a
  rule set on the kit's one engine, which applies it to every decision,
  so a kit served to many conversations under `ContextWithRecorder`
  let every conversation run what one conversation's skill read
  allowed, and a user message in any of them ended the grant under
  `WithSkillGrantScope`. A kit's grants now belong to one conversation:
  the session it opened or was given, or the conversation of its first
  grant. The first call the kit decides in any other conversation
  revokes every grant before it is decided, recorded in the owner's
  session, and from then on the kit grants nothing; a read elsewhere is
  reported with the new `ErrSkillGrantConversation`. A front that grants
  skills to many conversations gives each its own kit. agentpolicy has
  no way to decide one conversation's call without another's grants, so
  this fails closed rather than scoping them. The new
  `Kit.RegrantSkills` restores a session's grants for a front that
  resumes the conversation itself. (#44)
- A restart never widens a skill grant. The replay granted the skill's
  `allowed-tools` as they stood at `New`, so a skill widened between a
  held call and its approval was granted rules the model never read,
  and a read the engine withheld as untrusted was granted once the
  source function trusted it. The replay now grants only the rules the
  path's `granted <rule> by <source>` verdicts say the read was granted
  and that the skill still allows, and passes over a read whose digest
  is not what the catalogue's tool serves for the name now. Under
  `WithEngine`, where the kit records no verdict, it is the catalogue's
  rules as before. (#45)
- A held `memory_save` keeps its base whoever holds it. The base was
  kept by the observer of the engine `WithPolicy` builds, so a save held
  by a `WithEngine` engine or a product `BeforeToolCall` hook, held
  across a restart under `ContextWithRecorder`, or made after 1,024
  other runs rendered, was based on the kit's last render and could
  discard a write made after its model read the block, with nothing
  reported. A `BeforeToolCall` hook of the kit's, ahead of the engine
  and the product's hooks, now keeps it; a call with no kept base is
  based on the manifest in force on its session's path at the call; and
  a call in a run with neither is refused, telling the model to search
  for the entry and save again. Only a call outside any run is based on
  `Kit.MemoryManifest`. `New` no longer folds the pending saves itself,
  since the path is folded when the save runs. (#41)

### Changed

- **Breaking**: requires agentturn and agentturn/session v0.0.14,
  agentsession v0.0.18, agenttool and agenttool/mcpclient v0.0.12,
  agentpolicy v0.0.9, agentskill v0.0.9 and agentmemory v0.0.8.
  Sessions are written as `agentsession/0.10`, and a 0.9 file the
  recorder appends to is raised to 0.10, after which agentsession
  v0.0.12 to v0.0.17 refuse it: upgrade every reader of a store first.
  A `cas` store is migrated to per-session logs on its first writing
  open, after which agentsession v0.0.15 and earlier cannot read it.
- A `compact.WithOnFold` in `WithCompaction`'s or `WithCompactor`'s
  options runs again, after the kit records the fold. agentturn
  v0.0.14's `WithOnFold` adds a callback rather than replacing the one
  before it, so the kit registers its own ahead of the product's, and
  v0.0.3's breaking change, which dropped the product's with no error,
  is undone. (#38)
- The memory manifest is a delta wherever the kit records it. The kit
  read the path only of the session `New` opened, so under a recorder on
  the run's context, the first turn after a restart or a `Rebase`, and a
  handoff, every write was the whole manifest. The kit now reads the
  path of whichever session the record lands in through the recorder's
  store, whose `Open` hands back the live session it holds, and writes
  `RecordSince` the manifest in force there, or nothing when the render
  says what the path already says. Whole is left for a session with
  nothing in force. (#42)
- A kit handed back to after a handoff records its render again even
  when it did not move. A kit under `WithRecorder` took "I wrote to this
  session before" for "my record is last", so the path's last manifest
  was the other agent's memory. It now sees the other kit's record on
  the path, and, for a store that cannot open the session, a record of
  the last manifest any kit in the process wrote there. (#43)
- A restart's replay of skill grants is silent. It recorded every live
  grant's verdicts again and called `WithSkillGrantReport` as if the
  skill were read, so a daemon restarted every few minutes grew its
  session by a verdict per rule per restart. The replay now records
  nothing, the verdicts it repeats being on the path, and reports with
  the new `SkillGrant.Replayed` set. (#46)
- A memory budget too small for the block drops the block. agentmemory
  v0.0.8 refuses such a bound with `ErrBudget`, which `New` would have
  returned as an error.

### Documentation

- `docs/manual.md`'s `guardParts` sets each per-part verdict's
  `Subject` to `instructions/<part id>`, as the kit does, and
  `TestTheManualPathKeepsARedactedSecretOutOfTheRecord` compares the
  two paths' guard verdicts. Written from the manual, a product
  recorded them with no subject. (#39)
- The README's first example takes its skills from
  `WithOptionalSkills(repoRoot/.dax/skills, home/.dax/skills)`, since
  `WithSkills(".dax/skills")` failed `New` in every repository without
  one, relative to the process's directory. The serving paragraph no
  longer says a peer needs no option, and names
  `fronta2a.WithRecorderFor` and `RecordEach`. (#40)
- `WithMCP` and `WithMCPTransport` say that a server's connection is
  dialed once and its identity is the kit's, so an OAuth-authorized
  server acts as whoever authorized it for every conversation, and that
  a front serving several users gives each a kit. Connecting per user
  needs a token store mcpclient does not have yet. (#47)
- `ContextWithRecorder`'s example releases the conversation's session
  when the task ends, and says that skill grants and MCP connections
  stay the kit's.

### Fixed

- `examples/a2a`'s `RecordEach` releases a conversation's session when
  the last task running in it ends, and the next message resumes it. A
  server held every session it had served, a lock and the whole session
  each, so no other process could open one. Its stale "the root is not
  released" comment is gone. (#37)

## v0.0.3 - 2026-09-29

The round 5 findings (#28 to #35), and the siblings' round 5 releases
taken up.

### Security

- A skill's `allowed-tools` grant survives a restart. A grant lives in
  the engine, so a kit rebuilt over `WithResumedSession` between a held
  call and its approval lost it, and the approval's `Resume` held every
  later call the skill had been granted. Under `WithSkillGrants`, `New`
  now replays the session's path forward. An `agentskill:read` record
  of a skill's own instructions grants its source, and a recorded
  revocation ends it: the engine's when it removed a rule, and one the
  kit now records for a set that held none, an untrusted skill's, since
  the engine reports nothing there and a skill trusted by the next
  start would otherwise be granted again. Under `WithSkillGrantScope`
  the replay also starts after the path's last user message. What is
  left is granted under the catalogue's rules as they stand now. A
  record whose name another skill now holds is passed over. Each restart
  records the grants' verdicts again. (#35)
- Two runs off one kit each base `memory_save` on their own render.
  Every run shared the kit's last render, so a save in run A after run
  B rendered was based on B's view, which already held a write a third
  session made in between. The save discarded that write,
  `agentmemory.LostUpdates` reported nothing and the model was not told.
  The kit now keeps each run's last render under
  `agentturn.RunIDFromContext` and builds the save over it. A save held
  for approval runs in the `Resume`, which has not rendered, so the
  kit also keeps a save's render when the engine it built decides the
  call, keyed by the session on the context and the call ID, and after
  a restart `New` folds the path's manifest records up to each pending
  save. Anything else, a save held by a `WithEngine` engine or a
  product hook, falls back to the last render. Both maps keep their
  newest 1,024 keys.
  `agentmemory.WithRenderedContext`, the seam the issue proposed, does
  not exist yet; this is the same thing from exported calls. (#34)
- A kit served per conversation files what it records in that
  conversation's session. The new `ContextWithRecorder` and
  `RecorderFromContext` put a recorder on a run's context, and the
  engine's and guards' verdicts, the memory manifest, a fold, a tool's
  question and a child agent's run go to it rather than to the kit's
  own recorder, where they sat at the root beside no run. The engine
  observer, the guard chain's observer and the fold callback are now
  bound with or without a session. `examples/a2a` gains `RecordEach`,
  a `WithRecorderFor` that opens a session per a2a context ID and uses
  it. (#31)

### Changed

- **Breaking**: requires agenttool and agenttool/mcpclient v0.0.11,
  agentturn and agentturn/session v0.0.12, agentsession v0.0.15,
  agentskill v0.0.8, agentmemory v0.0.7 and agentpolicy v0.0.8.
  Sessions are written as `agentsession/0.9`, which v0.0.11 of
  agentsession refuses. agentturn v0.0.12's `Resume` now puts an
  approval of a call that never started to `BeforeToolCall`, so the
  engine decides it, and agentpolicy v0.0.8 decides again a call it
  would run again. `examples/a2a` requires front/a2a and tools/a2a
  v0.0.12.
- **Breaking**: `WithCompactor(c, budget, opts...)` takes a budget, as
  `WithCompaction` does, and sends the agent's model name ahead of
  `opts`. It folded at `compact.DefaultBudget` and sent every
  `CompactRequest` with an empty `model`, which a provider that
  requires it refuses. `New` refuses `WithCompactor` beside
  `WithCompaction` or `WithCompactionModel`. Add the budget you gave
  `WithCompaction`. (#28)
- **Breaking**: `PartsFrom` takes the kits' variables, `PartsFrom(&triage,
  &billing)`, and reads each one on every request. The recorder is
  opened before the kits exist, so `PartsFrom(triage, billing)` passed
  as the parts function held two nils and recorded neither agent's
  parts, and the handoff still verified. (#30)
- **Breaking**: a `compact.WithOnFold` in `WithCompaction`'s or
  `WithCompactor`'s options is always replaced, since a run may bring
  its recorder on its context after `New`. `WithFoldObserver` is how a
  product hears of a fold.
- A guard that refuses an instructions part names it,
  `instructions/<id>: ...`, in `New`'s error and a turn's alike, where
  `New`'s said only that a guard refused the instructions.
  `errors.Is(err, agentturn.ErrGuard)` still holds. (#33)
- The memory manifest is recorded as a delta, agentmemory v0.0.7's
  `Manifest.RecordSince`, when the kit can see that it will fold: in
  the session `New` opened, when the last manifest record on its path
  is the kit's own. A write to one entry of 600 then costs that entry,
  not 84 KB. Everywhere else it is whole, since a delta on a manifest
  not in force on the path is one `ApplyManifestRecord` refuses: two
  kits of a handoff, a `Rebase` or `/clear`, a child's session, a
  recorder on the context. A path a `Rebase` moved off the kit's last
  record now gets the render again even when it did not move, unless
  its last record is whole and says the same, which the kit adopts, so
  two kits of a handoff over one memory do not rewrite it at every
  turn.
- A shadowed skill's omission names the skill that holds its name from
  agentskill v0.0.8's `Skill.ShadowedBy`. One shadowed under a
  qualified name was blamed on the bare name's winner.

### Added

- `WithOptionalSkills(dirs...)`: a skills directory that does not exist
  is passed over, and one that exists and cannot be read is still an
  error. The README's example uses it for `~/.dax/skills`, which failed
  `New` for every user who had not written a skill. When none of the
  directories exists and no other source is given, there is no skills
  part and no skill tool. `WithSkills` stays strict. (#29)

### Documentation

- `docs/manual.md` writes out the guard pass over `New`'s render, the
  parts function's fallback to that guarded render, the manifest
  `memory_save` is based on, the recorder on the context, the compactor
  and the re-grant. The undefined `replaceMemoryGroup` is now
  `withMemoryGroup`, described where it is called. `TestTheManualPathKeepsARedactedSecretOutOfTheRecord` runs the
  manual path under `guard.Redact` and reads every config entry. (#32)

## v0.0.2 - 2026-09-29

The round 4 findings (#15 to #26), and the siblings' round 4 releases
taken up. Three of the fixes close places the trust boundary leaked:
#19, #24 and #18.

### Security

- A secret an input guard kept from the model is no longer written to
  the session. `New` runs the input guards over each instructions part,
  as each turn does, so `Config.Instructions` is the text they leave,
  and `Kit.PartsFor` falls back to that guarded render, never the
  layers' own. The recorder settles a run's first config entry from the
  configuration's instructions before any hook runs, so with
  `guard.Redact` the first entry of every session carried the text the
  model never saw. A guard that refuses a part at `New` is now an error
  from `New`. The test reads every config entry, not the last. (#19)
- **Breaking**: `WithSkillGrantScope` revokes on every turn whose
  transcript tail, back to the last item the model or a tool produced,
  holds a user message, not only on turn 1 of a run that ended with one.
  A follow-up, a steer, or a prompt with a developer note, an item
  reference or any other item after the user's message kept the last
  request's grant, so a skill's `allowed-tools` covered a command the
  next message asked for. A `Resume` after an approval still keeps the
  grant. One case remains: an output `Agent.Deliver` hands in after a
  steer ends the tail as a `Resume`'s does, since `TurnStartInfo` does
  not say what arrived; that is agentturn's to add. (#24)
- The engine `WithPolicy` builds is given `agentpolicy.WithTools` with
  the new `Kit.LookupTool`, the union as of the current turn, so the
  batch hold reads a sibling's confinement: a call beside a confined
  command was held with nobody asked. An `agentpolicy.WithTools` in
  `WithPolicy`'s options replaces the kit's. (#18)
- **Breaking**: with `WithPolicy`, `WithBeforeToolCall` hooks are folded
  into the engine's decision through agentpolicy v0.0.7's `WithHooks`
  rather than chained after it, so a product hook that asks about a call
  holds its siblings with it, where they ran before anyone answered. A
  hook may now be called for a call more than once, and before the loop
  hands it that call, so it must decide a call the same way each time.
  With `WithEngine` or no policy they are chained as before.

### Changed

- **Breaking**: requires agenttool and agenttool/mcpclient v0.0.10,
  agentturn and agentturn/session v0.0.11, agentsession v0.0.11,
  agentskill v0.0.7, agentmemory v0.0.6 and agentpolicy v0.0.7. Sessions
  are written as `agentsession/0.8`. `examples/a2a` requires the
  matching agentturn front and tool modules.
- **Breaking**: `Kit.PartsFor` takes a `context.Context` first, the
  signature agentturn/session v0.0.11's `WithInstructionsParts` takes.
  A caller adds the parameter. It is safe on a nil kit.
- **Breaking**: the memory block is a group of parts, one per piece
  `agentmemory.RenderParts` returns (`memory`, `memory/<scope>`,
  `memory/<scope>/<name>`, `memory/<scope>:omitted`, `memory:summary`)
  and `agentmemory.Usage()` as the new `PartMemoryUsage`,
  `memory:usage`. The joined instructions are unchanged. A write to one
  entry is recorded as that entry's part and the summary rather than the
  whole block: through the kit the same 13 byte save cost a 33 KB delta.
  `WithOrder` places the group by `PartMemory`. A caller that looked for
  one part with ID `memory` in `Kit.Parts` reads the group. (#21)
- **Breaking**: a memory `Omission.What` is `agentmemory.PartID(scope,
  name)`, `memory/<scope>/<name>`, where it was `<scope>/<name>`, so the
  IDs in `instructions_omitted` are the part IDs agentmemory documents.
  (#21)
- **Breaking**: a skill grant's default source is `"agentskill:"` and
  the skill's listed name, and `SkillGrant.Skill` is the listed name, so
  a root `deploy` and a qualified `apps/web:deploy` are two grants; one
  replaced the other's. `WithSkillGrants` says a source function should
  key on `ListedName()` too. (#25)
- `memory_save` is given `agentmemory.WithRendered(kit.MemoryManifest)`
  ahead of `WithMemoryTools`, so a write another session made after the
  render is reported by `LostUpdates` and the model is told; through the
  kit it was lost unreported. (#22)
- The memory manifest is recorded once per render per session, keyed by
  the session ID on the run's context, where it was once per kit: a kit
  under `WithRecorder` inside a parent's child agent wrote it to the
  first child session alone. The ID is there when the child runs under
  the recorder's `ChildContext`, as `WithChildAgent`'s does and the
  manual says to; a child run without it is keyed as the recorder's own
  session, as before. (#20)
- `Kit.Omitted` names the skill a shadowed one lost to, read from
  `Catalog.Listed`, where it named the last skill of that name in
  source order, a qualified or unlisted one included. A skill shadowed
  under a qualified name already taken is still blamed on the bare
  name's winner, since agentskill does not record which it lost to.
  (#26)
- `WithMCPTransport` labels a server by what the transport reaches: a
  `*mcp.CommandTransport`'s program, an HTTP transport's scheme and
  host, or its type as before. (#16)
- **Breaking**: a `WithMCP` server's label is `mcp:#<n> <program>`, the
  command's first word, where it was the whole command line. Arguments
  are where a credential is put, and the label reaches `Conflict`,
  `Kit.Tools`, `WithToolFilter` and errors from `New`, which products
  log. A `WithToolFilter` that matched the arguments matches the
  program and position. (#16)
- `Kit.PartsFor`, answering for the configuration's own instructions,
  returns the omissions of the render they came from, where it returned
  the latest render's.
- `Kit.Transcript`'s doc says what it returns for a fork, the prefix up
  to the header's `Base`. (#17)

### Added

- `WithFoldObserver(fn)` is told of each fold compaction makes, after
  the recorder wrote it. `compact.WithOnFold` holds one function, so a
  product's own in `WithCompaction` was replaced whenever a session was
  recorded; `WithCompaction`'s doc now says so. (#15)
- `WithMCPStderr(w)` sends the stderr of every server `WithMCP` starts
  to `w`, serialising the servers' writes, and `New`'s error for a
  server that fails to connect ends with the last two kilobytes it wrote
  there; it went to the null device. (#16)
- With `WithToolElicitor` set, every MCP server is dialed with
  mcpclient v0.0.10's `WithElicitation`, so a question a server asks
  mid-call reaches the elicitor; the option's doc promised it and the
  client offered no elicitation. Every server may then ask the user; a
  product passes a less trusted server its own `ElicitationHandler`
  through `mcpclient.WithClientOptions`, which takes precedence.
- `WithMemoryReadScopes(scopes...)` renders scopes the model may read
  and not write: the memory tools are built over the writable scopes
  with `agentmemory.WithReadScopes` naming these. A panic from
  `agentmemory.Tools`, such as a read scope `WithMemory` also makes
  writable, is an error from `New`, and so is a memory with no writable
  scope. (#23)
- `PartsFrom(kits...)` is a parts function for a recorder several kits
  share, the first kit whose parts join to the request answering, and
  the `Kit` doc has a paragraph on recording a handoff between two
  kits. (#17)
- `Kit.AgentOptions()` is agentturn/session v0.0.11's `AgentOptions`
  for the session the kit opened: the transcript at the leaf and the
  calls pending there, so a call held before a restart is seeded as
  held and an approval of it runs, where seeded from the transcript
  alone it is unknown and v0.0.11 refuses the approval.
- `Kit.LookupTool(name)`, in the signature `agentpolicy.WithTools`
  takes, for a product building its own engine for `WithEngine`. It
  reads the kit's union, not a run's, so concurrent runs whose tool
  lists differ by name read the list offered last; its doc says to give
  such runs a kit each. (#18)

## v0.0.1 - 2026-09-28

The first version of the module, with the fixes the round 3 studies
asked for folded in. A product built on the pinned commit b752942 has
the changes marked **Breaking** below to take.

### Changed

- **Breaking**: requires openresponses v0.0.12, agenttool and
  agenttool/mcpclient v0.0.9, agentturn and agentturn/session v0.0.10,
  agentsession v0.0.9, agentskill v0.0.6, agentmemory v0.0.5 and
  agentpolicy v0.0.6. The README's version table now matches `go.mod`,
  and `TestTheREADMEVersionTableIsGoMod` fails when it does not. (#10)
- **Breaking**: the memory part ends with `agentmemory.Usage()`, as the
  skills part ends with the catalogue's usage, since the memory tools
  are offered whenever the block is; `docs/manual.md` says so. The
  paragraph is paid for out of `WithInstructionBudget` first, and a
  block the budget drops takes it along. A golden that pins the joined
  instructions moves. (#9)
- **Breaking**: the input guards run over each instructions part on its
  own before the join, then over the whole request as before, so a part
  `guard.Redact` rewrote holds the rewritten text and `Kit.Parts` is the
  request that was sent. A guard therefore sees each part's text twice,
  once alone and once joined. (#2)
- **Breaking**: `WithSkillGrants` grants on every read of a skill and
  reports every read; the kit no longer skips a skill it granted before,
  so a read after a revoke puts the grant back. The grant wrapper is
  `agenttool.Wrap`, which forwards every property the catalogue's tool
  declares, so the kit no longer has a wrapper type a product cannot
  construct. (#12, #7)
- **Breaking**: `WithTransform` and compaction compose through
  agentturn v0.0.10's `ChainTransform`, the product's first, where `New`
  refused the pair. (agentturn#115)
- `Kit.Omitted` and `Kit.OmittedParts` report the memory entries the
  last render left out, where they reported the first render's.
- The README's approval example answers with
  `agentturn.Approve(id).WithBy(agentpolicy.ByHuman)`, so a person's
  approval is recorded as a person's, and a run test pins that the
  kit-built run records the `by`. (#4)

### Added

- `WithSession` and `WithResumedSession` open the recorder with
  `session.WithInstructionsParts(kit.PartsFor)`, so its config entries
  carry `instructions_parts` and `instructions_omitted` rather than one
  string, and a memory write is a delta naming the memory part.
  `Kit.PartsFor(req)` returns the parts a request's instructions are
  composed of, or nil when they do not join to it, in the signature the
  option takes. (#2, needs agentturn#114)
- With a session configured, the engine the kit builds and the guards
  record their verdicts through `Recorder.Annotate` under
  `agentpolicy.VerdictNS`, in the shape `Verdict.Record` gives: every
  engine verdict, and every guard verdict that blocked or gave a
  reason. A per-part guard verdict names its part in `Subject`,
  `instructions/<id>`. `WithVerdictObserver` is the product's observer
  beside the recording, and the one that sees the guards' verdicts. An
  `agentpolicy.WithObserver` passed to `WithPolicy` runs beside the
  kit's, since agentpolicy v0.0.6 keeps every observer, so the
  recording no longer depends on which option a product used. The
  guards are now a `guard.Chain`. (#3, needs agentpolicy#31 and the
  accumulating observers of agentpolicy v0.0.6)
- `WithRecorder(rec)` builds a kit onto a recorder it did not open, an
  evaluation runner's or a parent's, and binds everything to it that it
  binds to its own: `ToolRecorder`, the fold, a child agent, the memory
  manifest and the verdicts. It opens nothing, `Kit.Attach` is a no-op
  under it, and it is refused beside `WithSession` or
  `WithResumedSession`. (#6)
- `WithChildAgent` runs the child under `Recorder.ChildContext` through
  `childagent.WithRunContext`, and with `WithMemory` puts the child's
  session ID under `agentmemory.WithSession` as well, so a memory the
  child saves names the child's session. The README says a host does the
  same for its own run with `agentmemory.WithSession(ctx,
  kit.SessionID())`. (#5)
- `WithSkillGrantScope` revokes every skill grant when a new user
  message starts a run, as Claude Code clears `allowed-tools` at the
  next message; a `Resume` after an approval and a `Continue` keep
  them; `Kit.RevokeSkillGrants(ctx)` is
  the same revoke for a front to call. (#12, #7)
- `WithToolWrap(func(source, tool) tool)` replaces tools in the union,
  with the source label `WithToolFilter` is given, inside the kit's own
  wrapper, so a replay or a logger reaches every tool and a served skill
  read still grants. (#8)
- `Kit.Tools()` lists each tool in the union at `New` with its source
  label, as `ToolOrigin`, so a product names the libraries' tools to a
  policy without a filter as a side channel. (#11)
- `WithToolElicitor(by, fn)` sets `Config.ToolElicitor`, new in
  agentturn v0.0.10, around the recorder's `Elicitor` when there is a
  session, so a tool's question and its answer are on the record.

### The first version

The first version of the module: `New`, `Kit`, `Kit.Config`, and the
options that feed them. `Config()` returns a plain `agentturn.Config`,
every field of which a product could have set by hand with the same
values; [`docs/manual.md`](docs/manual.md) names the call for each one.

The kit owns three compositions no single library can own:

- **Instruction assembly.** `Kit.Parts` is the ordered
  `[]agentsession.InstructionPart` whose texts, joined with
  `agentkit.Separator`, are `Config.Instructions`. The default order is
  the product's prompt, the skill catalogue, memory, then the AGENTS.md
  chain; `WithOrder` changes it and
  [`docs/ordering.md`](docs/ordering.md) argues every position.
  `Kit.Omitted` is one list of everything the layers left out, and
  `WithInstructionBudget` bounds the joined text.
- **Hook composition**, through agentturn's `Chain*` functions in one
  documented order per contested field. `Transform` has no chain, so
  compaction and a product's own `Transform` are mutually exclusive and
  `New` refuses both.
- **The tool set**, a stable union of the product's tools, the skill
  catalogue's, memory's, each MCP server's and any provider's, behind
  `agentpolicy`'s `ToolProvider`. Every source carries a label, so a
  duplicate name at `New` is a `Conflict` naming both sides; one that
  appears at turn time drops the later tool and reports it through
  `WithToolConflict`. `WithToolFilter` selects tools by source.

Options for the rest of `agentturn.Config`: `WithModel`, `WithName`,
`WithInstructions`, `WithSkills`, `WithMemory`, `WithAgentsMD`,
`WithPolicy`, `WithGuards`, `WithTools`, `WithMCP`, `WithChildAgent`,
`WithDeferredTools`, `WithToolProvider`, `WithCompaction`,
`WithCompactor`, `WithRequest`, `WithRequestExtra`, `WithReasoning`,
`WithText`, `WithMaxTurns`, `WithFilter`, `WithRetry`,
`WithToolExecution`, `WithMaxParallelTools`, and one `With*` per hook.

Sessions: `WithSession` and `WithResumedSession` start or resume a
session, bind `compact.WithOnFold` to its recorder, and set
`Config.ToolRecorder` to the recorder's `RecordFunc`, so a record a
tool writes with `agenttool.WriteRecord` while it runs lands in the
session beside its call. `Kit.Attach`
subscribes that recorder to the agent and returns the unsubscribe —
the one step a `Config` cannot carry, since the agent does not exist
until `Config()` has been handed to `agentturn.New`, and a session
never attached records nothing. It is a no-op without a session. The
memory manifest is recorded under `agentmemory.ManifestNS` when its
hash moves, and `Kit.Transcript` is what a resumed session left off
at.

`WithSkillGrants` grants a skill's `allowed-tools` to the policy engine
when the model reads that skill. It is off by default and attributes
the grant to an untrusted source unless the caller says otherwise,
because a skill widening what the agent may do is the product's call.

[`docs/composition.md`](docs/composition.md) and the nested
`examples/a2a` module cover calling an a2a peer, serving as one, and
recording a child agent into the parent's session.
