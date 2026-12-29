# Ordering

Four layers write instruction text and one string reaches the model.
The order they are joined in is a policy, and until this module there
was nowhere to state it: a product joined the blocks with `"\n\n"` in
whatever order it had them in, and that join was the whole composition.

Every position below is a decision a product reverses with `WithOrder`.
None of them is a default chosen because it was convenient.

## The order

| # | part id | source | why here |
|---|---|---|---|
| 1 | `product` | the product's own prompt | the frame everything else refines |
| 2 | `skills` | `agentskill` | a catalogue, not an instruction |
| 3 | `mcp` | each MCP server's label | a server's account of its own tools, written by a third party |
| 4 | `memory` | `agentmemory` | what the agent knows, before what the repo says |
| 5 | `agentsmd` | `agentsmd` | the repository has the last word |

Under `WithToolSearch` a sixth, `tool_search`, the listing of the tools
held back, goes right after `mcp`, whatever order the product gave
unless it names `tool_search` itself.

A product's own parts, `WithPart`, follow the kit's in the order they
were added, unless `WithOrder` places them.

**`mcp` is third, after the catalogue and before everything the product
or the repository says about the work.** Each consumed MCP server's
instructions are a part of their own while its tools are offered
(agenttool RFC 0001, the MCP `instructions` row): the server's author
wrote them, about the server's tools, so they sit with the skill
catalogue, the other text about what the agent can reach, and early,
where every later layer overrides them. They are labelled untrusted,
fenced so nothing in them reads as the harness's own structure, and
an order that does not name `mcp` puts them right after the
product's prompt, as the default order does, or first when it names no
product prompt or ends on it, so the parts after them have the last
word over them and a third party's text never follows the product's
last word. A server's instructions are given only while the conversation is
offered one of its tools, after the filter, the wrapper, the duplicate
check and the policy's offer. A tool `WithToolSearch` holds back is
offered once the conversation has loaded it, so a held server's
instructions join at the request that first carries one of its tools,
the same request whose tool list grew, and stay. They join at their
server's place in `mcp` and not at the end of the instructions, since a
third party's text after the repository's would take the last word;
the instructions from `mcp` on change once per server that way, at a
request whose tools changed already.

A server `WithDeferredMCP` names has its place from `New`: after the
servers `New` dialed and ahead of those `AddMCP` connects, in the order
given. Until it starts it has no tools and no instructions there, and
the order servers are started in moves no tool, no line of the listing
and no part. In the listing the servers not started follow the held
tools, in the same order, and a start takes a server's line out and puts
its tools in at its place among the tools.

**`tool_search` follows `mcp`.** It is a catalogue too, of tools by
name and summary, and it moves only when the held tools do, never when
one is loaded, so it sits early, in the prefix a provider caches, ahead
of the memory block, which moves whenever memory is written. Its
summaries are each tool's own first sentence, collapsed to one line
with no control character and cut to `ToolSummaryRunes`; the kit writes
the heading and the paragraph around them. The names and summaries are
the tools' providers' text, so, like an MCP server's instructions, they
are fenced under a line saying who wrote them, and the part reads what
those servers' instructions read, untrusted unless
`WithTrustedMCPInstructions` names the server. It is charged to the
budget as a `WithPart` part is, whole.

## The argument

The governing rule is the one the AGENTS.md convention states and
`agentsmd` settled *within* the chain: later text overrides earlier, so
the most specific text goes last. The same argument applies across the
layers and nobody had made it. Here it is.

**`product` is first** because it is the only text the product wrote
about its own agent, and everything after it is a refinement of that
frame rather than a competitor to it. A product prompt that a memory
entry could not override would make the memory tools decorative; a
product prompt that overrode everything would make the other three
layers advisory. First is the position that says "this is the shape of
the agent, now here are the specifics".

**`skills` is second** because it is not an instruction at all. It is a
catalogue: a list of names, descriptions and locations the model
chooses from, plus the paragraph telling it how to fetch one. Nothing
in it contradicts anything, so its position is free, and the position
that costs least is early — a catalogue read before the specifics is a
catalogue read as a menu rather than as a correction.

**`memory` is third, before `agents.md`** because a repository
instruction should be able to override something the agent remembered.
Memory is what this agent learned, across repositories and across
sessions; AGENTS.md is what this tree says about itself. When they
disagree — the agent remembers that a project uses tabs, the repository
it is standing in says spaces — the repository is right, and it is
right by the same rule that makes the nearest AGENTS.md win over the
farthest. Putting memory last would make a remembered habit outrank the
checked-in instruction that contradicts it, which is the wrong failure:
a memory is a guess about what is usually true, and an AGENTS.md is a
statement about what is true here.

**`agents.md` is last** because it is the most specific text there is
and the convention's own rule is that the closest file wins. The part
is itself an ordered chain — `Extra` first, the nearest file last — so
the whole instruction string reads farthest-to-nearest from end to end:
the product's frame, then a catalogue, then what the agent knows, then
what this repository says, then what this directory says.

## Separators

Parts are joined with `agentkit.Separator`, which is
`agentsession.PartSeparator`, which is `"\n\n"`. It is the session
format's separator and not a choice of the kit's, because the parts are
what the session records and `agentsession.ConfigFromRequestParts`
refuses parts whose join is not the instructions the request carried.
A part that renders empty is dropped rather than joined, so a kit with
no memory store does not send a blank line where the block would have
been.

Within the `skills` part the catalogue and the usage paragraph are
joined with the same separator, which is a choice, and a small one: the
two are one part because they are one layer, and a session that
recorded them separately would report a change to the catalogue as a
change to two parts.

## The budget

`WithInstructionBudget(n)` bounds the joined text. It is off by
default, because each layer already has its own bound and a total
budget is a thing a product asks for rather than a thing a kit
imposes.

When it is on, the budget is spent in this order, which is not the
order the parts are joined in:

1. **The product prompt and the skill catalogue are charged first, and
   never trimmed.** No exported call bounds either — `Catalog.Prompt`
   takes no budget and cutting text the product wrote is not the kit's
   to do. If the two of them plus the separators already exceed `n`,
   `New` fails and says so, rather than sending a prompt the caller
   asked not to send.
   A `WithPart` part is charged with them, whole, at each render.
   **The MCP servers' instructions come next**, each server's whole or
   omitted and reported, since the kit does not cut a third party's
   text.
2. **`agents.md` gets the whole remainder.** It is the repository's
   instruction for this exact tree, the text with the last word, and it
   is bounded in practice by what people are willing to write into
   files. `agentsmd.Options.Budget` already degrades it gracefully: the
   first file that would go over, and every file after it, is left out
   and reported, and no file is cut short unless the caller sets
   `agentsmd.Options.Truncate`, under which that first file is cut at a
   line instead and the files after it are left out.
3. **`memory` gets what `agents.md` did not use.** Memory is the
   layer that has to live within what is left, because it is the only
   one that grows on its own: an agent that remembers things
   accumulates them without anyone deciding to write a file.
   `agentmemory.Render` already skips an entry that does not fit, keeps
   considering the ones after it, and lists what it skipped by name so
   the model knows `memory_search` or `memory_read` can fetch it.

So the render order is `agents.md`, then `memory`, and the join order
is `memory`, then `agents.md`. A caller who wants the opposite
allocation sets `agentsmd.Options.Budget` and
`agentmemory.WithMaxTotalBytes` itself and leaves the kit's budget at
zero; the kit's budget is a convenience over those two calls and never
a substitute for them.

Three details of the mechanism, all of which the tests pin:

- A layer's own bound and the kit's share both apply, and the smaller
  binds. The kit renders once with the caller's options, and only
  re-renders under its share if that first render was over it.
- The share is handed to a second chain as
  `agentsmd.Options.RenderedBudget`, which counts `agentsmd.Render`'s
  output, wrapper and paths included, so the part comes out at or under
  the share with no arithmetic of the kit's. The caller's own `Budget`
  stays set beside it. Under `agentsmd.Options.Truncate` the first file
  over the share is cut at a line, with agentsmd's marker, and reported
  `truncated` with the bytes cut off as its size.
- A share with no room at all leaves the part out, and every file the
  chain would include is reported over budget with its whole size: the
  chain is read without `Truncate` then, since nothing of a file is
  sent, so a file the caller's options would have cut is reported once,
  whole.
- A share too small for a layer's own floor buys nothing. The memory
  block always writes a header and one heading per scope, so a share
  under that cannot be met; rather than send a block the budget said
  there was no room for, the kit drops the part and reports every entry
  as omitted.
- The memory group is the block's parts and `agentmemory.Usage` (with the tools' options)
  after them, and the paragraph cannot be bounded, so it is paid for
  first: the block is rendered under the share less the paragraph and
  its separator. A share that cannot hold the paragraph drops the group,
  paragraph and all, since the paragraph describes a block that is not
  there. The block is several parts, one per piece
  `agentmemory.RenderParts` returns, and `WithOrder` places them as one
  by `memory`; the budget measures the group joined, which is the block
  `agentmemory.Render` returns.

## Hooks

The same problem in a different place: `agentturn.Config` has one field
per hook and more than one layer wants each. agentturn added the
`Chain*` functions because the contest was silent — assigning the field
twice keeps the second assignment and loses the first with no error and
no sign. The kit is where they get called, in one order:

| field | order | why |
|---|---|---|
| `BeforeModelCall` | memory re-render, then the guards over each part, then the guards over the whole request, then the product's | the guard must see the text memory injected, or it is guarding a request that is not the one sent; over each part first, so a rewrite lands in the part it belongs to and the parts stay the request that was sent |
| `BeforeToolCall` | the policy engine, with the product's hooks folded into its decision through `agentpolicy.WithHooks` when the kit built it; chained after it otherwise | inside the engine a product hook's ask holds the call's siblings in the same batch hold as the policy's own, where chained after it the siblings ran before anyone answered; decisions fold deny over ask over allow either way |
| `BeforeRelease` | the policy engine alone | the engine decided the calls, holds some beside others, and reads them again under the rules in force; nothing else contests the field |
| `OutputGuard` | the guards, then the product's | each sees what the one before it left |
| `ShouldStopAfterTurn` | the policy's guards, then the product's | the chain stops at the first hook that stops the run, so the error on `RunEnd` names the layer that fired |
| `BeforeTurn` | the skill grants' revoke on any turn a user message arrived for, then the read of each skill a message the turn took was composed from (`Kit.SkillMessage`), then the product's | under `WithSkillGrantScope` a grant lasts until the next message, so the revoke has to land before anything after it is decided, whether the message started the run, followed its answer or was steered in; and not on a `Resume`, which is the same task going on |
| `Transform` | the product's, then compaction | `agentturn.ChainTransform`: the fold is over what the product shaped, so a redaction or a filter is never undone by a summary written from the unshaped transcript |

`WithOnFold` is bound to the run's recorder, and goes ahead of the
caller's compaction options. Since agentturn v0.0.14 `WithOnFold` adds
a callback rather than replacing one, so a caller's own runs too, after
the recorder has written the fold: a fold the session did not record is
a session that fails `Verify`, so the recording goes first. A caller
who wants to hear of a fold passes `WithFoldObserver`, which the kit's
`WithOnFold` calls after the recorder, for a fold that failed as well
as one that folded. The kit's `compact.WithRequest`, which gives the
summary request the agent's reasoning when the agent's model is the one
asked for it, also goes ahead of the caller's options, and since it is
one function a caller's replaces it. The
resumed session's last failed fold, `session.CompactOptions`, goes
after them.
