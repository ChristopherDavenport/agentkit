package agentkit

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/url"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ChristopherDavenport/agentmemory"
	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agentpolicy/guard"
	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agentskill"
	"github.com/ChristopherDavenport/agentsmd"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agenttool/mcpclient"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/agentturn/compact"
	"github.com/ChristopherDavenport/agentturn/session"
	"github.com/ChristopherDavenport/openresponses"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// Kit is an assembled configuration and the things a front needs that
// an [agentturn.Config] cannot carry. It is built by [New], which does
// everything that can fail, and read by [Kit.Config], which is pure and
// may be called once per run.
//
// # Concurrency
//
// Every method is safe to call from any goroutine, and so is every
// config [Kit.Config] returns. The configs are not independent of each
// other: they share the kit's memory state, because they share the hook
// that renders it. Two runs off one kit each render memory for
// themselves and each build their own instructions, so neither sees a
// prompt the other assembled, and each run's memory writes are based on
// that run's own render. What they share is [Kit.Parts] and
// [Kit.MemoryManifest], which describe the render that happened last,
// and the record of the manifest, which is written once per distinct
// render because one session records both runs. A front serving one kit
// to many conversations, each its own session, builds the kit with no
// session of its own and prompts each run under [ContextWithRecorder]
// so what the kit records lands in the right one; driven through
// [Kit.Control], each conversation's agent has a Control of its own,
// whose RunContext leaves that recorder in place, and each run's
// questions reach its own Control.
//
// Every agent built from a kit with a session is attached to it,
// [Kit.Attach], or prompted under [ContextWithRecorder]. A run that is
// neither, an agent attached to nothing or to a recorder of its own
// with no recorder on its context, is one the kit's session does not
// record: its renders are not written there, since a record with no run
// around it would be read as another run's, and its own memory_save,
// held for approval across a restart, is refused rather than based on a
// render the path cannot attribute to it. In the process that rendered
// it, its saves are based on its own render as any run's are.
//
// That is the right sharing for concurrent runs of one agent, in one
// conversation or in many, and the wrong sharing for two different
// agents, each with its own instructions, which want two prompts, two
// manifests and usually two sessions. Give each of those its own kit,
// built from the options they share and a [Definition] of each,
// [WithDefinition].
//
// # Handoffs
//
// A handoff between two agents is [agentturn.Agent.SetConfig] from one
// kit's config to the other's, over one transcript. To record both
// agents' runs in one session with each one's instructions as parts,
// either the host opens the recorder with a parts function that asks
// both kits, [PartsFrom], and builds each kit under [WithRecorder]:
//
//	var triage, billing *agentkit.Kit
//	rec, _, err := session.Start(ctx, store, h,
//		session.WithInstructionsParts(agentkit.PartsFrom(&triage, &billing)))
//	triage, err = agentkit.New(ctx, agentkit.WithRecorder(rec), ...)
//	billing, err = agentkit.New(ctx, agentkit.WithRecorder(rec), ...)
//
// or the receiver's kit opens a session of its own with [WithSession]
// on a header whose Base is the sender's leaf, a fork, and the agent is
// seeded with its [Kit.AgentOptions]. A kit built under
// WithRecorder(sender.Recorder()) alone records the receiver's
// instructions as one string, since that recorder's parts function is
// the sender's.
type Kit struct {
	cfg agentturn.Config
	// definition is [WithDefinition]'s, nil without it.
	definition *Definition
	// questionEvents is [WithQuestionEvents]: cfg's ToolElicitor is
	// [Kit.questions], which [Kit.Control] gives an agent without one.
	questionEvents bool
	// outputs is [WithKeptOutputs]: the store of kept outputs
	// [Control.RunContext] puts on each run.
	outputs agenttool.Outputs
	order   []string
	omitted []Omission
	origins []ToolOrigin

	engine *agentpolicy.Engine
	grants *skillGrants
	rec    *session.Recorder
	// sess is the session New opened, or the one the store replaced it
	// with ([session.WithReopened]).
	sess    atomic.Pointer[agentsession.Session]
	seed    agentturn.Transcript
	seedOps []agentturn.Option
	// seedPending are the calls pending in seedOps, as the record has them.
	seedPending []agentturn.PendingCall
	// failedFold is session.CompactOptions of the session New opened:
	// the last fold on its path that failed, which the fold backs off
	// from.
	failedFold []compact.Option

	// tools is the union the config's ToolProvider reads, which a server
	// AddMCP connects joins; nil when the kit has no tool source.
	// offerTools is the same set, or an empty one with the kit's filter,
	// wrapper and conflict report when there is no source, which
	// Kit.Offer unions a team's transfers with.
	tools      *toolSet
	offerTools *toolSet
	// mcpStderr and mcpElicit are how New dialed its servers, which
	// AddMCP dials the same way.
	mcpStderr io.Writer
	mcpElicit bool
	// mcpResources is WithMCPResourceTools: each server's source offers
	// its ResourceTools beside its Tools.
	mcpResources bool
	// mcpMu guards remotes, the servers New dialed, added, the servers
	// AddMCP connected and RemoveMCP has not removed, mcpNext, the
	// number the next one is labelled with, and origins, which Kit.Tools
	// reads and AddMCP and RemoveMCP change. It is never held across a
	// dial or a close, which may wait on a sign-in or take a few seconds,
	// so neither holds Kit.Tools, RemoveMCP or Close.
	mcpMu   sync.Mutex
	remotes []*mcpclient.Remote
	// remoteLabels are the labels of remotes, by position.
	remoteLabels []string
	// borrowed are those of remotes that WithMCPRemote gave, which Close
	// leaves open.
	borrowed []*mcpclient.Remote
	added    []addedMCP
	mcpNext  int
	// deferredMCP is WithDeferredMCP's servers, in the order given, set
	// by New and not changed after.
	deferredMCP []*deferredServer
	// closeCtx ends when Close begins, and cancelClose ends it. A dial
	// AddMCP has in flight is bound to it, so Close does not wait for a
	// sign-in nobody will finish.
	closeCtx    context.Context
	cancelClose context.CancelFunc

	// ownRec is true when the kit opened the recorder, and so is the one
	// to attach it; false under WithRecorder, whose owner attaches it.
	ownRec bool
	// memory is true when WithMemory is configured, which a child agent
	// reads to decide whether to bridge its session ID to agentmemory's
	// context key.
	memory bool
	// memKeep is WithMemoryFilter's, nil without; see HidesMemory.
	memKeep func(context.Context) bool

	// closed is read by the per-turn tool provider, which a config
	// handed out before Close may still be called through.
	closed atomic.Bool

	// union is the tools the provider last returned outside any run, by
	// name, before the policy's filter: the kit's own configuration,
	// what [Kit.LookupTool] reads. runUnions is the
	// union each run's provider call last returned, keyed by the run's
	// ID and guarded by umu, which [Kit.LookupToolFor] reads, and
	// through it the engine the kit builds, which reads a call's
	// siblings' tools for the batch hold before the loop hands it their
	// calls.
	union     atomic.Pointer[map[string]agenttool.Tool]
	umu       sync.Mutex
	runUnions bounded[map[string]agenttool.Tool]
	// childSeq numbers the scopes of child agents run with no recording.
	childSeq atomic.Uint64
	// scopes is the registry of child agents' grant scopes, linked under
	// their conversation's, which
	// RevokeSkillGrants ends with the conversation.
	scopes childScopes

	// mu guards the skill catalogue and its tool, which ReloadSkills
	// replaces, and the parts, the memory manifest and the memory
	// omissions, which the per-turn hook replaces. base is the parts as
	// the layers rendered them; parts is what the last request was sent,
	// base with each part as the guards left it; first is the parts of
	// the configuration's own instructions, as the guards left New's
	// render, which never changes. They are the same slice until a
	// guard runs or memory re-renders.
	mu      sync.Mutex
	catalog *agentskill.Catalog
	// listed is every skill the kit's catalogue has listed since New, by
	// [listedKey], which is how [Kit.filterRewritten] tells the kit's
	// catalogue in a product's rewrite from another: a skill edited,
	// removed or renamed by a reload since the rewrite was made is
	// still the kit's. It grows only with the kit's own skills.
	listed    map[string]bool
	skillTool agenttool.Tool
	base      []Part
	parts     []Part
	first     []Part
	// earlier are the firsts of the configs Kit.Config returned before a
	// ReloadSkills, newest first, which an agent not yet handed the new
	// config still starts its runs with.
	earlier [][]Part
	// sent is the last renders the kit's own requests were sent, newest
	// first, which PartsFor recognises: the contexts of one kit render at
	// once, and each is recorded after another may have rendered.
	sent []sentRender
	// children are the compositions Kit.ChildConfig made, by the child's
	// prompt and the groups it takes, which PartsFor recognises. Those
	// made during New are pinned; recent holds the keys of the runtime
	// ones, least recently asked for first, bounded by childCompositions.
	children map[string]*childComposition
	recent   []string
	// built is set when New returns: a composition made after it is a
	// runtime one.
	built bool
	// reload re-discovers the skills for ReloadSkills, over the sources
	// New was given; nil without skills.
	reload func() (*agentskill.Catalog, Part, []Omission, error)
	// skillToolOpts, budget and guards are WithSkillTool's options,
	// WithInstructionBudget and the input guards, which ReloadSkills
	// builds and checks the new catalogue's tool and part with.
	skillToolOpts []agentskill.ToolOption
	// skillFilter is WithSkillFilter's, which a read made on the
	// person's behalf is held to as the catalogue's tool is.
	skillFilter func(context.Context, agentskill.Skill) bool
	budget      int64
	guards      []guard.Guard
	// partOmitted is the omissions of the last render of the WithPart
	// parts, and firstPartOmitted those of New's, as for memory below;
	// mcpOmitted and firstMCPOmitted the MCP servers' instructions the
	// budget left out.
	partOmitted, firstPartOmitted []Omission
	mcpOmitted, firstMCPOmitted   []Omission
	// mcpParts is true when the servers' instructions are parts, unless
	// WithoutMCPInstructions; mcpTrusted is WithTrustedMCPInstructions'
	// labels; toolFilter is WithToolFilter's, which decides whether a
	// server's tools, and so its instructions, are offered.
	mcpParts   bool
	mcpTrusted map[string]bool
	toolFilter func(string, agenttool.Tool) bool
	toolWrap   func(string, agenttool.Tool) agenttool.Tool
	// search is WithToolSearch's state, nil without it; deferTool is
	// its function, and earlyTools the product's tools, which the
	// listing New renders before the tool set exists is drawn from with
	// the servers'.
	search     *ToolSearch
	deferTool  func(string, []agenttool.Tool) bool
	earlyTools []agenttool.Tool
	// firstOmitted is the memory omissions of New's render, which go
	// with first.
	firstOmitted []Omission
	manifest     agentmemory.Manifest
	memOmitted   []Omission
	// memDropped is true when the last render's block was dropped by the
	// budget, which withholds the memory writes; see memoryPart.
	// firstDropped is New's render's, the configuration's own.
	// convDropped is each conversation's last render's, keyed by
	// [Kit.GrantScope], the last renderedRuns conversations to render,
	// which is what [Kit.offerMemoryRead] reads: one conversation's
	// render does not decide another's tools.
	memDropped   bool
	firstDropped bool
	convDropped  bounded[bool]
	// writing is the memory write whose render writeManifest hands to
	// agentmemory next, and writeTurn, holding one token, is the turn to
	// set it: a write takes the token and the read of its render gives
	// it back; see writeAsRendered.
	writing   *pendingWrite
	writeTurn chan struct{}
	// memReader is the tool the refusals of a write with no known render
	// name for reading an entry again, and readOnDrop is set when
	// memory_read is offered only in a request whose block was dropped;
	// see memoryTools.
	memReader  string
	readOnDrop bool
	// memServed is WithMemoryServer's store, nil without.
	memServed *servedMemory
	// rendered is each run's last render, keyed by the run's ID, which is
	// what a memory write is based on for a call in that run: the block its
	// model composed from, not whichever run rendered last. saveBase is
	// the render a memory write was composed from, keyed by the call's
	// ID, kept by the kit's BeforeToolCall hook when the call is decided,
	// so a write held for approval, by any engine or hook, and run by a
	// Resume, a run of its own that has not rendered, is still based on
	// it, and still refused when the budget had dropped the block.
	rendered bounded[memoryRender]
	saveBase bounded[memoryRender]
	// refresh is [WithInstructionRefresh]'s mode and now [WithClock]'s
	// clock. Under a held mode pins is each conversation's held
	// instructions, keyed by [Kit.pinKey], forkPins the instructions a
	// fork's session takes over at its first request, keyed by the
	// fork's session ID, and note is [Kit.MemoryNote]'s function; see
	// refresh.go.
	refresh  Refresh
	now      func() time.Time
	note     func(context.Context, agentturn.TurnStartInfo) (openresponses.Items, error)
	pins     bounded[*pinnedRender]
	forkPins bounded[*pinnedRender]
	// childRuns is the composition each run of a ChildConfig child is
	// of, keyed by the run's ID, guarded by crmu rather than mu, since
	// pinKey reads it with mu held or not; see Kit.markChildRun.
	crmu      sync.Mutex
	childRuns bounded[*childComposition]
	// turnMarks is the user message each run's last turn opened under,
	// keyed by the run's ID and kept by revokeOnUserMessage, which is what
	// a skill grant made in that run is bound to; see userMark.
	turnMarks bounded[userMark]
	// lostVerdicts is the first verdict write each run's session
	// refused, keyed by the run's ID, kept by observeVerdicts and taken
	// by failOnLostVerdict, which fails the run with it. recordsVerdicts
	// is set when the kit made an observer that writes verdicts, and is
	// what installs failOnLostVerdict.
	lostVerdicts    bounded[error]
	recordsVerdicts bool
	// betweenRuns is the first verdict write each session refused outside
	// any run and outside a call that returns the error, keyed by the
	// session's ID: a revocation reported after RevokeSkillGrants
	// returned, or a product's own rule change between runs. The next
	// run recorded there fails on it, or the next RevokeSkillGrants
	// returns it, whichever comes first.
	betweenRuns bounded[error]

	// rerender is Kit.render over New's settings and the kit's input
	// guards, which a child's BeforeModelCall renders its parts with;
	// set by buildHooks, before any run.
	rerender func(ctx context.Context, base, own []Part, want map[string]bool) (rendered, error)
	// refilter is Kit.filterRewritten over New's settings under
	// WithSkillFilter, nil without one, which a child's BeforeModelCall
	// runs over instructions a product rewrote; set by buildHooks.
	refilter func(ctx context.Context, text string) string
	// heldChild is Kit.heldFor over New's settings for a composition
	// ChildConfig made, under a held Refresh; see Kit.childInstructions.
	heldChild func(ctx context.Context, c *childComposition, req *openresponses.Request, base []Part) *pinnedRender

	// newCompact builds a compaction transform with the kit's options,
	// nil without compaction. A transform remembers the fold of one
	// transcript, so there is one for each conversation, folders, keyed by
	// [Kit.GrantScope]. budgets are [Kit.SetCompactionBudgetFor]'s, keyed
	// the same way, and allBudget [Kit.SetCompactionBudget]'s, nil until
	// it is called. cmu guards them.
	newCompact func() *compact.Transform
	cmu        sync.Mutex
	folders    bounded[*compact.Transform]
	budgets    bounded[int]
	allBudget  *int

	// recmu guards recorded, the manifest last written to each session
	// and the entry that holds it, keyed by the session's ID, and is held
	// across the write. A later write may be a delta on it,
	// agentmemory.Manifest.RecordSince; see Kit.record. It is keyed by session because one recorder writes several:
	// a kit under WithRecorder inside a parent's child agent annotates a
	// new child session on each call, and each must carry its own
	// manifest. It is its own lock for two reasons: the comparison, the
	// write and the remembering have to be one step, or two turns
	// rendering different manifests can write their annotations in the
	// other order and leave the session's last one describing a render
	// that is no longer in force; and holding mu across a store would
	// block Kit.Parts on a front's own thread.
	recmu    sync.Mutex
	recorded map[string]recordedManifest
	// folds is the manifest records of each session's path folded as far
	// as the kit has read it, keyed by session ID like recorded and
	// guarded by recmu; see Kit.foldPath.
	folds map[string]*manifestFold
}

// memoryRender is one run's last render of the memory block: what it
// put in the block, and whether the budget dropped the block.
type memoryRender struct {
	man     agentmemory.Manifest
	dropped bool
	// own is what the run's writes through a memory server left the entries
	// as since the render, by part ID, guarded by mu and shared by every copy
	// of the render; nil for one no run made.
	own map[string]ownWrite
}

// recordedManifest is a manifest the kit wrote to a session, or found in
// force there, and the ID of the entry that holds it.
type recordedManifest struct {
	man   agentmemory.Manifest
	entry string
}

// recordedSessions bounds the sessions the kit remembers a manifest for.
// Past it the memory is dropped and every session's next render is
// written again, which costs an entry and loses nothing.
const recordedSessions = 1024

// renderedRuns bounds the runs, and the memory_save calls, the kit
// remembers a render for. Past it the oldest is dropped, and a save
// whose render went with it is based on the manifest the session's path
// had in force at the call, or refused when there is none.
const renderedRuns = 1024

// bounded is a map that keeps its last max keys, dropping the oldest
// put first. The zero value holds renderedRuns.
type bounded[V any] struct {
	m     map[string]boundedEntry[V]
	order []boundedKey
	seq   uint64
}

type boundedEntry[V any] struct {
	v   V
	seq uint64
}

type boundedKey struct {
	k   string
	seq uint64
}

func (b *bounded[V]) get(k string) (V, bool) {
	e, ok := b.m[k]
	return e.v, ok
}

func (b *bounded[V]) put(k string, v V) {
	if b.m == nil {
		b.m = map[string]boundedEntry[V]{}
	}
	b.seq++
	b.m[k] = boundedEntry[V]{v: v, seq: b.seq}
	b.order = append(b.order, boundedKey{k: k, seq: b.seq})
	// order holds a mark per put, and a key put again or deleted leaves
	// a stale mark behind, which eviction passes over. Every live key has
	// its latest mark in order, so the loop ends before order does.
	for len(b.m) > renderedRuns {
		old := b.order[0]
		b.order = b.order[1:]
		if e, ok := b.m[old.k]; ok && e.seq == old.seq {
			delete(b.m, old.k)
		}
	}
	if len(b.order) > 2*renderedRuns {
		live := b.order[:0]
		for _, o := range b.order {
			if e, ok := b.m[o.k]; ok && e.seq == o.seq {
				live = append(live, o)
			}
		}
		b.order = live
	}
}

func (b *bounded[V]) delete(k string) { delete(b.m, k) }

// New assembles the kit. It does the work that can fail — discovering
// skills, reading the AGENTS.md chain, rendering memory, building the
// policy engine, starting or resuming the session, dialing every MCP
// server — and reports it once. A kit that dialed some servers before
// one failed closes the ones it opened before returning the error, so a
// failed New leaks nothing.
func New(ctx context.Context, opts ...Option) (*Kit, error) {
	var s settings
	for _, o := range opts {
		if o != nil {
			o(&s)
		}
	}
	if s.model == nil {
		return nil, fmt.Errorf("agentkit: %w; pass WithModel", agentturn.ErrNoModel)
	}
	if err := s.define(); err != nil {
		return nil, err
	}
	if s.policySet && s.engine != nil {
		return nil, errors.New("agentkit: WithPolicy and WithEngine both set; the kit builds an engine or is given one")
	}
	if s.compactor != nil && (s.compactLocal || s.compactModel != nil) {
		return nil, errors.New("agentkit: WithCompactor beside WithCompaction or WithCompactionModel; the kit folds through a compactor or with a local summary")
	}
	if s.recorder != nil && s.sessionSet {
		return nil, errors.New("agentkit: WithRecorder and a session option both set; the kit records into the recorder it is given or opens its own")
	}
	// The two contradictions in the skill-tool options. Not configuring
	// skills at all leaves both of these inert instead, because a
	// product that adds WithSkills behind a flag and the rest
	// unconditionally is writing ordinary code, not a mistake.
	if s.questionEvents && s.elicitor != nil {
		return nil, errors.New("agentkit: WithQuestionEvents and WithToolElicitor both set; a tool's question is put as an event or answered in process")
	}
	if s.skillToolWith && s.skillToolWithout {
		return nil, errors.New("agentkit: WithSkillTool and WithoutSkillTool both set; the catalogue's tool is offered or it is not")
	}
	if s.skillGrants && s.skillToolWithout {
		return nil, errors.New("agentkit: WithSkillGrants and WithoutSkillTool both set; a grant happens when the model reads a skill through the catalogue's tool, so withholding that tool withholds every grant")
	}

	// Events (agenttool RFC 0002, experimental): the consent of a
	// call's tasks' events is built from the verdicts, by an observer
	// chained ahead of the product's, before anything binds s.verdicts.
	if s.events {
		var observe func(context.Context, agentpolicy.Verdict)
		observe, s.consent = VerdictConsent(s.eventsOwn...)
		s.verdicts = chainVerdicts(observe, s.verdicts)
	}

	k := &Kit{definition: s.definition, memory: s.memStore != nil, memKeep: s.memKeep, writeTurn: make(chan struct{}, 1), refresh: s.refresh, now: s.clock}
	if k.now == nil {
		k.now = time.Now
	}
	k.closeCtx, k.cancelClose = context.WithCancel(context.Background())
	fail := func(err error) (*Kit, error) {
		return nil, errors.Join(err, k.Close())
	}

	engine, err := k.buildEngine(&s)
	if err != nil {
		return nil, err
	}
	k.engine = engine
	if k.deferredMCP, err = deferredServers(&s); err != nil {
		return fail(err)
	}

	// The servers first: their instructions are parts of the
	// instructions assemble composes.
	if err := k.dial(ctx, &s); err != nil {
		return fail(err)
	}
	if err := k.dialMemory(ctx, &s); err != nil {
		return fail(err)
	}
	if err := k.assemble(ctx, &s); err != nil {
		return fail(err)
	}
	if err := k.openSession(ctx, &s); err != nil {
		return fail(err)
	}
	if err := k.build(ctx, &s); err != nil {
		return fail(err)
	}
	if err := s.undefined(k.catalog, k.mcpServers()); err != nil {
		return fail(err)
	}
	if err := k.settleHeld(ctx, &s); err != nil {
		return fail(err)
	}
	if sess := k.sess.Load(); k.grants != nil && sess != nil {
		k.grants.gmu.Lock()
		var opts []session.ReadOption
		if k.rec != nil {
			opts = k.rec.ReadOptions()
		}
		k.grants.regrant(agentpolicy.ContextWithGrantScope(ctx, k.resumeScope(ctx, k.rec, "")), sess, k.grants.scoped, opts...)
		k.grants.gmu.Unlock()
	}
	// The waiting calls after the tools, the servers and the grants, which
	// the engine reads them with.
	if k.seedOps, err = k.rereadPending(ctx, k.sess.Load(), k.seedOps, k.seedPending); err != nil {
		return fail(err)
	}
	k.mu.Lock()
	k.built = true
	k.mu.Unlock()
	return k, nil
}

// share turns the bytes left of a budget into the limit a part is
// rendered under: zero when there is no budget, which leaves the layer
// its own bound, the remainder when there is room, and a negative
// number when there is not, which drops the part rather than sending a
// block the budget said there was no room for. Zero has to mean "no
// bound" and not "no room", so a budget exactly spent must not fall
// through to it.
func share(budget, avail int64) int64 {
	switch {
	case budget <= 0:
		return 0
	case avail > 0:
		return avail
	default:
		return -1
	}
}

// filteredSkillTool is the skill tool under [WithSkillFilter]: each call,
// and the facts claim a policy decides it on, is answered by the tool of
// the kit's catalogue in force as keep leaves it on the call's context.
// A skill the request's catalogue did not list is refused as unknown,
// the refusal naming only the skills keep left, and its claim is the
// call alone, as agentskill's claim for an unknown name is, so no policy
// decides on, and no refusal carries, the file of a skill the
// conversation was not shown. It is a tool of its own rather than
// [agenttool.Wrap] of whole, since Wrap answers the claim from whole,
// the catalogue unfiltered. whole gives the name, the description, the
// schema and whether the tool claims at all ([agentskill.WithFileClaim]);
// agentskill's tool declares no other property.
func (k *Kit) filteredSkillTool(whole agenttool.Tool, keep func(context.Context, agentskill.Skill) bool) agenttool.Tool {
	forCtx := func(ctx context.Context) agenttool.Tool {
		k.mu.Lock()
		cat, opts := k.catalog, k.skillToolOpts
		k.mu.Unlock()
		return filterCatalogue(ctx, cat, keep).Tool(opts...)
	}
	var opts []agenttool.Option
	if agenttool.IsFactual(whole) {
		opts = append(opts, agenttool.WithFacts(func(ctx context.Context, args json.RawMessage) (agenttool.Facts, error) {
			f, _, err := agenttool.FactsOf(ctx, forCtx(ctx), args)
			return f, err
		}))
	}
	return agenttool.NewFunc(whole.Name(), whole.Description(), whole.Parameters(),
		func(ctx context.Context, call agenttool.Call) (agenttool.Result, error) {
			return forCtx(ctx).Execute(ctx, call)
		}, opts...)
}

// offersSkillTool reports whether the catalogue's tool is offered: yes
// when skills are configured, unless WithSkillTool or WithoutSkillTool
// said otherwise. The same answer decides whether the usage paragraph
// joins the catalogue part, since it describes that tool. New refuses
// both options at once, so the order of the two tests here does not
// decide anything.
func offersSkillTool(s *settings) bool {
	if s.skillToolWithout {
		return false
	}
	if s.skillToolWith {
		return true
	}
	return len(s.skillDirs)+len(s.skillSources) > 0
}

// buildEngine builds the engine WithPolicy asked for, with the kit's
// options ahead of the caller's: the tool lookup, the observer, and the
// product's BeforeToolCall hooks. The lookup is one field, so the
// caller's agentpolicy.WithTools or WithToolsFor replaces it; the engine
// keeps every observer and every hook, so the caller's run after the
// kit's.
func (k *Kit) buildEngine(s *settings) (*agentpolicy.Engine, error) {
	if s.engine != nil {
		return s.engine, nil
	}
	if !s.policySet {
		return nil, nil
	}
	// The union does not exist yet, so the engine is handed the kit's
	// lookup, which reads the union the decision's own run was offered.
	// The observer is bound whether or not the kit has a session: a run
	// served under a recorder on its context, ContextWithRecorder, is
	// recorded there.
	opts := []agentpolicy.Option{
		agentpolicy.WithToolsFor(k.LookupToolFor),
		agentpolicy.WithObserver(k.observeVerdicts(s, false)),
	}
	// The product's hooks are folded into the engine's decision, before
	// the batch hold, rather than chained after it: a hook that asks
	// about a call then holds its siblings, where chained after the
	// engine it let them run before anyone answered. The scope's refusal
	// of a call an ended grant allowed goes first among them, for the
	// same reason in the other direction: chained ahead of the engine,
	// its Block left the siblings held for a question nobody was asked.
	// The grants are built after the engine, so the hook reads them when
	// it is called.
	var hooks []func(context.Context, agentturn.ToolCallInfo) (*agentturn.ToolDecision, error)
	if s.skillGrants && s.skillGrantScope && offersSkillTool(s) {
		hooks = append(hooks, k.refuseEndedGrant)
	}
	hooks = append(hooks, s.beforeToolCall...)
	opts = append(opts, agentpolicy.WithHooks(hooks...))
	opts = append(opts, s.engineOpts...)
	e, err := agentpolicy.Build(s.policy, s.matchers, opts...)
	if err != nil {
		return nil, fmt.Errorf("agentkit: building the policy engine: %w", err)
	}
	return e, nil
}

// assemble builds the instruction parts, in the order the kit
// documents and under the budget the caller set. The parts are rendered
// in a different order than they are joined: see docs/ordering.md.
func (k *Kit) assemble(ctx context.Context, s *settings) error {
	parts := map[string][]Part{}
	configured := map[string]bool{}

	if s.instructions != "" {
		parts[PartProduct] = single(Part{ID: PartProduct, Text: s.instructions, Source: SourceProduct})
		configured[PartProduct] = true
	}

	if len(s.skillDirs)+len(s.skillSources) > 0 {
		k.reload = func() (*agentskill.Catalog, Part, []Omission, error) {
			cat, part, om, err := skillPart(s, offersSkillTool(s))
			if err == nil && cat != nil && s.skillGrants {
				om = append(om, skillRuleProblems(cat)...)
			}
			return cat, part, om, err
		}
		cat, part, om, err := skillPart(s, offersSkillTool(s))
		if err != nil {
			return err
		}
		if cat != nil {
			k.setCatalog(cat)
			parts[PartSkills] = single(part)
			k.omitted = append(k.omitted, om...)
			if s.skillGrants {
				k.omitted = append(k.omitted, skillRuleProblems(cat)...)
			}
			configured[PartSkills] = true
		}
	}

	if err := checkPartIDs(s.parts); err != nil {
		return err
	}
	k.mcpParts, k.mcpTrusted, k.toolFilter, k.toolWrap = !s.mcpNoInstructions, s.mcpTrusted, s.toolFilter, s.toolWrap
	if s.toolSearch != nil {
		// The listing is a part the kit renders for each request as it
		// renders a WithPart part, from the tools it holds back then.
		k.deferTool, k.earlyTools = s.toolSearch, s.tools
		k.search = NewToolSearch(k.heldTools, k.GrantScope, ToolSearchSeed(k.toolsInForce), ToolSearchTrust(k.listingTrust), ToolSearchServers(k.toolSearchServers))
		s.parts = append(s.parts, productPart{id: PartToolSearch, source: SourceToolSearch, render: k.listing})
	}
	var partOm []Omission
	for _, pp := range s.parts {
		g, om, err := renderPart(ctx, pp)
		if err != nil {
			return err
		}
		parts[pp.id] = g
		partOm = append(partOm, om...)
		configured[pp.id] = true
	}
	k.partOmitted, k.firstPartOmitted = partOm, partOm

	order := s.order
	if order == nil {
		order = slices.Clone(DefaultOrder)
		for _, pp := range s.parts {
			if pp.id != PartToolSearch {
				order = append(order, pp.id)
			}
		}
	}
	if !slices.Contains(order, PartMCP) {
		// The servers' instructions have a place whatever order the
		// product gave: right after the product's own prompt, as in
		// DefaultOrder the product's frame comes first and the parts
		// after them have the last word over a third party's text; first
		// when the order has no product prompt, or ends on it, which
		// gives the product's prompt the last word.
		at := slices.Index(order, PartProduct) + 1
		if at == len(order) {
			at = 0
		}
		order = slices.Insert(slices.Clone(order), at, PartMCP)
	}
	if k.search != nil && !slices.Contains(order, PartToolSearch) {
		// The listing right after the servers' instructions, the other
		// text about what the agent can reach, whatever order the
		// product gave.
		order = slices.Insert(slices.Clone(order), slices.Index(order, PartMCP)+1, PartToolSearch)
	}
	if s.memStore != nil {
		configured[PartMemory] = true
	}
	if s.agentsMDSet {
		configured[agentsmd.PartID] = true
	}
	if err := checkOrder(order, configured); err != nil {
		return err
	}

	// The budget, when there is one, is spent on the parts that can be
	// bounded. The product's prompt and the skill catalogue cannot: no
	// exported call bounds either, and cutting text the product wrote
	// is not the kit's to do. So they are charged first, and what is
	// left is what the two bounded layers share.
	avail := int64(0)
	if s.budget > 0 {
		fixed := int64(len(agentsession.JoinInstructions(parts[PartProduct])) + len(agentsession.JoinInstructions(parts[PartSkills])))
		for _, pp := range s.parts {
			fixed += int64(len(agentsession.JoinInstructions(parts[pp.id])))
		}
		seps := int64(len(Separator) * max(0, len(configured)-1))
		avail = s.budget - fixed - seps
		if avail < 0 {
			return fmt.Errorf(
				"agentkit: the instruction budget of %d bytes is under the %d bytes of the parts the kit cannot bound (the product prompt, the skill catalogue and the WithPart parts) plus %d of separators",
				s.budget, fixed, seps)
		}
	}

	// The servers' instructions after the parts the kit cannot bound,
	// each whole or omitted, ahead of the two bounded layers.
	if k.mcpParts {
		servers := k.mcpServers()
		g, om := mcpGroup(servers, k.mcpTrusted, k.offeredServers(ctx, servers), share(s.budget, avail))
		parts[PartMCP] = g
		k.mcpOmitted, k.firstMCPOmitted = om, om
		if s.budget > 0 {
			for _, p := range g {
				avail -= int64(len(p.Text) + len(Separator))
			}
		}
	}

	if s.agentsMDSet {
		group, om, err := agentsMDParts(s, share(s.budget, avail))
		if err != nil {
			return err
		}
		parts[agentsmd.PartID] = group
		k.omitted = append(k.omitted, om...)
		if s.budget > 0 {
			avail -= int64(len(agentsession.JoinInstructions(group)))
		}
	}
	if s.memStore != nil && !k.HidesMemory(ctx) {
		group, man, om, dropped, err := memoryPart(ctx, s, share(s.budget, avail))
		if err != nil {
			return err
		}
		parts[PartMemory] = group
		k.manifest, k.memDropped, k.firstDropped = man, dropped, dropped
		k.memOmitted, k.firstOmitted = om, om
	}

	text, kept := join(order, parts)
	sent := kept
	if len(s.guards) > 0 && len(kept) > 0 {
		// The configuration's instructions are what the recorder settles
		// a run's first config entry from, before any hook has run, so
		// they are guarded here as each turn's are: a secret Redact keeps
		// from the model is kept from the record too. No observer: there
		// is no run to record a verdict under, and the first turn's pass
		// reports the same verdicts.
		var err error
		if sent, err = guardParts(ctx, guard.Chain{Guards: s.guards}, kept); err != nil {
			return fmt.Errorf("agentkit: an input guard refused the instructions: %w", err)
		}
		text = agentsession.JoinInstructions(sent)
	}
	k.base, k.parts, k.first, k.order = kept, sent, sent, order
	k.skillToolOpts, k.budget, k.guards = s.skillToolOpt, s.budget, s.guards
	k.skillFilter = s.skillFilter
	k.cfg.Instructions = text
	return nil
}

// dial connects to every MCP server the caller named.
func (k *Kit) dial(ctx context.Context, s *settings) error {
	// Each server's stderr is copied on a goroutine of its own, so the
	// product's writer is shared behind one lock.
	if s.mcpStderr != nil {
		k.mcpStderr = &lockedWriter{w: s.mcpStderr}
	}
	k.mcpElicit, k.mcpNext = s.elicitor != nil || s.questionEvents, len(s.mcp)
	k.mcpResources = s.mcpResources
	for i, d := range s.mcp {
		if d.borrowed {
			if err := k.borrow(d); err != nil {
				return err
			}
			continue
		}
		remote, err := k.connect(ctx, d, i)
		if err != nil {
			var ce MCPConnectError
			if s.mcpConnectFailure == nil || ctx.Err() != nil || !errors.As(err, &ce) {
				return err
			}
			// The server's session and process were closed by the failed
			// connect; skipping it leaves it in no list the kit keeps.
			if herr := s.mcpConnectFailure(ce); herr != nil {
				return herr
			}
			continue
		}
		k.remotes = append(k.remotes, remote)
		k.remoteLabels = append(k.remoteLabels, "mcp:"+d.label(i))
	}
	return nil
}

// borrow takes the connected server WithMCPRemote gave.
func (k *Kit) borrow(d mcpDial) error {
	label := "mcp:" + d.label(0)
	switch {
	case !validServerName(d.name):
		return fmt.Errorf("agentkit: WithMCPRemote: %q is not a server name; it takes letters, digits, '-' and '_'", d.name)
	case d.remote == nil:
		return fmt.Errorf("agentkit: WithMCPRemote: the server %q has no remote", d.name)
	case slices.Contains(k.remoteLabels, label) || k.deferredByLabel(label):
		return fmt.Errorf("agentkit: WithMCPRemote: two servers named %q", d.name)
	}
	k.remotes = append(k.remotes, d.remote)
	k.remoteLabels = append(k.remoteLabels, label)
	k.borrowed = append(k.borrowed, d.remote)
	return nil
}

// connect dials one server. i is its position among every server the
// kit has been given, from zero; its label numbers it from one.
func (k *Kit) connect(ctx context.Context, d mcpDial, i int) (*mcpclient.Remote, error) {
	return k.connectAs(ctx, d, i, d.label(i))
}

// MCPConnectError is the error from [New] (and [Kit.AddMCP], and a
// deferred server's start) when an MCP server does not connect: its
// process could not be started, its transport could not be opened, or it
// failed to initialize or list its tools. Reach it with [errors.As];
// [WithMCPConnectFailure] hands it to a function. Match it by value:
// `var ce agentkit.MCPConnectError; errors.As(err, &ce)`; a pointer
// target does not match.
//
// Index is the server's 0-based position among the servers given by
// [WithMCP], [WithMCPTransport] and [WithMCPRemote], counted together in
// option order: the number in the label (#N) minus one. A server
// [Kit.AddMCP] adds is
// numbered on from the last of those (the number is given back when its
// connect fails or it is removed last), and its Index is that number
// minus one. A [DeferredMCP] is not counted among them: its Index is -1
// and its Label is the one the kit gives it. Label is the name the error
// text uses, without the "mcp:" the kit's server labels carry.
//
// A server that was given an empty command is a mistake in the options,
// not a failed connect, and is a plain error.
type MCPConnectError struct {
	Index int
	Label string
	Err   error

	// stderr is the last of the server's own stderr, kept for the text.
	stderr string
}

func (e MCPConnectError) Error() string {
	s := fmt.Sprintf("agentkit: connecting to MCP server %s: %v", e.Label, e.Err)
	if e.stderr != "" {
		s += "; its stderr ended: " + e.stderr
	}
	return s
}

func (e MCPConnectError) Unwrap() error { return e.Err }

// connectAs is connect for a server labelled name, at index i (-1 when
// it is no WithMCP server's position).
func (k *Kit) connectAs(ctx context.Context, d mcpDial, i int, name string) (*mcpclient.Remote, error) {
	t := d.transport
	var tail *stderrTail
	if t == nil {
		fields := strings.Fields(d.command)
		if len(fields) == 0 {
			return nil, errors.New("agentkit: an MCP server was given an empty command")
		}
		// Not CommandContext: ctx bounds the dial, New or AddMCP, and
		// a server whose process died the moment the dial returned
		// would offer its tools to exactly no turns.
		cmd := exec.Command(fields[0], fields[1:]...)
		// The server's diagnostics go to WithMCPStderr, and the
		// last of them are kept for the error below, since a server
		// that fails at start says why on stderr and the SDK reports
		// only that the connection closed. The pipe that copies them
		// is waited for a bounded time after the process exits, so
		// a grandchild holding it open cannot hang Close.
		tail = &stderrTail{w: k.mcpStderr}
		cmd.Stderr, cmd.WaitDelay = tail, mcpWaitDelay
		t = &sdk.CommandTransport{Command: cmd}
	}
	opts := d.opts
	if k.mcpElicit {
		// The client offers MCP's elicitation only when asked, and
		// the product has said who answers; the product's own
		// options follow and may still override it.
		opts = append([]mcpclient.Option{mcpclient.WithElicitation()}, opts...)
	}
	remote, err := mcpclient.Connect(ctx, t, opts...)
	if err != nil {
		return nil, MCPConnectError{Index: i, Label: name, Err: err, stderr: tail.String()}
	}
	return remote, nil
}

// remoteSource is a server's tools as a live source of the union.
func (k *Kit) remoteSource(label string, remote *mcpclient.Remote) source {
	return source{name: label, live: func(context.Context) []agenttool.Tool {
		// A closed remote still holds the list it last fetched, and
		// offering the model a tool whose session is gone is worse than
		// offering it nothing: the call reaches the loop and fails there.
		if state, _ := remote.State(); k.closed.Load() || state == mcpclient.StateClosed {
			return nil
		}
		if k.mcpResources {
			// Under WithMCPResourceTools: none for a server without
			// resources, and the server's own tool of either name wins.
			return slices.Concat(remote.Tools(), remote.ResourceTools())
		}
		return remote.Tools()
	}}
}

// mcpWaitDelay bounds how long closing a server the kit started waits
// for its stderr to drain after the process exits.
const mcpWaitDelay = 5 * time.Second

// stderrTailBytes is how much of a server's stderr the kit keeps for
// an error from New.
const stderrTailBytes = 2048

// lockedWriter serialises writes to w.
type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

// stderrTail is a command's stderr: it passes every write on to w, when
// there is one, and keeps the last few kilobytes. A write to w that
// fails is dropped, never returned, since an error here would stop the
// copy and leave the server blocked on a full pipe.
type stderrTail struct {
	w    io.Writer
	mu   sync.Mutex
	last []byte
}

func (t *stderrTail) Write(p []byte) (int, error) {
	if t.w != nil {
		_, _ = t.w.Write(p)
	}
	t.mu.Lock()
	t.last = append(t.last, p...)
	if over := len(t.last) - stderrTailBytes; over > 0 {
		t.last = append(t.last[:0], t.last[over:]...)
	}
	t.mu.Unlock()
	return len(p), nil
}

// String is what the server last wrote, trimmed; "" on a nil tail.
func (t *stderrTail) String() string {
	if t == nil {
		return ""
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.TrimSpace(string(t.last))
}

// label names one server in an error. The position is part of it
// because nothing else is guaranteed to differ: two servers may be the
// same command with different environments, or two transports of one
// type, and a conflict between them that blamed the same string twice
// would not tell an operator which of the two to prefix.
func (d mcpDial) label(i int) string {
	if d.borrowed {
		return d.name
	}
	what := transportLabel(d.transport)
	if fields := strings.Fields(d.command); len(fields) > 0 {
		what = fields[0]
	}
	return fmt.Sprintf("#%d %s", i+1, what)
}

// transportLabel names a transport by what it reaches, and no more:
// a command by its program, and an HTTP transport by its scheme and
// host. The label is logged, in a Conflict, in Kit.Tools and in an
// error from New, and a command's arguments or a URL's user, path and
// query are where credentials are put. Any other transport is named by
// its type.
func transportLabel(t sdk.Transport) string {
	switch t := t.(type) {
	case *sdk.CommandTransport:
		if t.Command != nil && len(t.Command.Args) > 0 {
			return t.Command.Args[0]
		}
	case *sdk.StreamableClientTransport:
		if e := endpointLabel(t.Endpoint); e != "" {
			return e
		}
	case *sdk.SSEClientTransport:
		if e := endpointLabel(t.Endpoint); e != "" {
			return e
		}
	}
	return fmt.Sprintf("%T", t)
}

func endpointLabel(endpoint string) string {
	u, err := url.Parse(endpoint)
	if err != nil || u.Host == "" {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

// openSession starts or resumes the session and keeps the recorder,
// or keeps the recorder WithRecorder gave it and opens nothing.
func (k *Kit) openSession(ctx context.Context, s *settings) error {
	if s.recorder != nil {
		k.rec = s.recorder
		return nil
	}
	if !s.sessionSet {
		return nil
	}
	var (
		rec  *session.Recorder
		sess *agentsession.Session
		err  error
	)
	// The kit's parts first, so a WithInstructionsParts the caller
	// passed replaces them.
	opts := append([]session.Option{session.WithInstructionsParts(k.PartsFor), session.WithReopened(k.sess.Store)}, s.sessionOpts...)
	if s.sessionResume {
		rec, sess, err = session.Resume(ctx, s.sessionStore, s.sessionID, opts...)
	} else {
		rec, sess, err = session.Start(ctx, s.sessionStore, s.sessionHeader, opts...)
	}
	if err != nil {
		return fmt.Errorf("agentkit: opening the session: %w", err)
	}
	k.rec, k.ownRec = rec, true
	k.sess.Store(sess)

	// The items in force at the leaf, with the ones the filter kept from
	// the model put back, which model each reasoning item came from, and
	// the calls pending there, are what an agent continuing this
	// conversation must be seeded with. Reading them can fail, and New is
	// where the failures are reported, so they are read here and not in
	// the accessors. The recorder's read options read a fork's origin, so
	// a call the fork's prefix holds is read with its dispatch there.
	if k.seed, k.seedOps, k.seedPending, err = seedOf(ctx, sess, rec); err != nil {
		return err
	}
	if s.compactSet {
		if k.failedFold, err = session.CompactOptions(sess); err != nil {
			return fmt.Errorf("agentkit: reading the session's last failed fold: %w", err)
		}
	}
	return nil
}

// lastRender reports whether the manifest in force at path's end, folded
// from its records, is a render the budget dropped, and whether path
// holds one in force at all.
func lastRender(path []agentsession.Entry) (dropped, known bool) {
	var f manifestFold
	for _, e := range path {
		if c, ok := e.(*agentsession.CustomEntry); ok && c.NS == agentmemory.ManifestNS {
			f.apply(c)
		}
	}
	if f.at == "" || !f.valid {
		return false, false
	}
	return droppedRender(f.fold.Manifest()), true
}

// build fills the rest of the config: the tool set, then the hooks.
func (k *Kit) build(ctx context.Context, s *settings) error {
	if err := k.buildTools(ctx, s); err != nil {
		return err
	}
	k.buildHooks(s)

	k.cfg.Name, k.cfg.Description = s.name, s.description
	k.cfg.Model, k.cfg.ModelName = s.model, s.modelName
	k.cfg.Request, k.cfg.RequestExtra = s.request, s.requestExtra
	k.cfg.Reasoning, k.cfg.Text = s.reasoning, s.text
	k.cfg.MaxTurns = s.maxTurns
	k.cfg.Retry = s.retry
	k.cfg.ToolExecution, k.cfg.MaxParallelTools = s.toolExec, s.maxParallel
	k.cfg.Filter = s.filter
	k.cfg.AfterToolCall = chain1(s.afterToolCall, agentturn.ChainAfterToolCall)

	// ToolRecorder: the session's, when there is one, so a record a
	// tool writes with agenttool.WriteRecord while it runs lands in the
	// session beside its call. Without a session it stays nil, and the
	// loop then honours a recorder the product installed on the
	// prompt's context.
	if k.rec != nil {
		k.cfg.ToolRecorder = k.rec.RecordFunc()
	}

	// PresentRequest: the hook of the recorder of the conversation the
	// request is for, [Kit.recorderFor]: the one on the context, else the
	// kit's own, and nothing when there is neither. It is set always, so
	// a kit with no recorder of its own that serves conversations through
	// ContextWithRecorder hands their presentations back too, whether or
	// not tasks or events are on, since a caller's items can be presented
	// too. The product's hooks run after it, on the request it has put
	// them on.
	k.cfg.PresentRequest = agentturn.ChainPresentRequest(append([]func(context.Context, *openresponses.Request){k.presentRecorded}, s.presentRequest...)...)

	// Tasks (agenttool RFC 0002, experimental): the agent takes them,
	// and with a session a late result queued without a run is written
	// to the record first, by the recorder's Redeliver.
	k.cfg.Tasks, k.cfg.KeepTasksOnAbort, k.cfg.FrameLateResult = s.tasks, s.keepTasksOnAbort, s.frameLateResult
	if s.tasks && k.rec != nil {
		k.cfg.RedeliverLate = k.rec.Redeliver
	}

	// Events (agenttool RFC 0002, experimental): the agent takes tool
	// events, and decides each call's consent from the verdicts
	// (VerdictConsent, bound in New).
	k.cfg.Events, k.cfg.Consent, k.cfg.FrameEvent = s.events, s.consent, s.frameEvent

	// ToolElicitor: the product's, around the recorder of the run when
	// there is one, so a question and its answer are written under the
	// call.
	if s.elicitor != nil {
		by, fn := s.elicitBy, s.elicitor
		k.cfg.ToolElicitor = func(ctx context.Context, q agenttool.Elicitation) (agenttool.Answer, error) {
			if rec := k.recorderFor(ctx); rec != nil {
				return rec.Elicitor(by, fn)(ctx, q)
			}
			return fn(ctx, q)
		}
	}
	// Under WithQuestionEvents: the Control whose run asks, each
	// conversation's questions to its own views.
	k.outputs = s.outputs
	if s.questionEvents {
		k.questionEvents = true
		k.cfg.ToolElicitor = k.questions
	}
	return nil
}

// buildTools unions the four sources into one namespace, refuses a
// duplicate name found now, and puts the policy's filter in front of
// the result.
func (k *Kit) buildTools(ctx context.Context, s *settings) error {
	ts := &toolSet{onConflict: s.conflict, filter: s.toolFilter, wrap: s.toolWrap}
	if len(s.tools) > 0 {
		ts.sources = append(ts.sources, source{name: "WithTools", tools: s.tools})
	}
	// Their own source, so a collision with a product tool says which
	// of the two to rename rather than blaming one name twice.
	for i, d := range s.deferTools {
		tools, err := d.fn(k)
		if err != nil {
			return fmt.Errorf("agentkit: %s: %w", d.label(i), err)
		}
		if len(tools) > 0 {
			ts.sources = append(ts.sources, source{name: d.label(i), tools: tools})
		}
	}
	if k.catalog != nil && offersSkillTool(s) {
		// The catalogue's tool as it stands, which ReloadSkills replaces,
		// behind a stand-in that answers every property, the facts claim
		// above all, and every call from the tool in force, so a call is
		// never decided on the claim of a catalogue the tool no longer
		// serves (agenttool RFC 0001, Binding and forwarding).
		k.skillTool = k.catalog.Tool(s.skillToolOpt...)
		tool := agenttool.Follow(func() agenttool.Tool {
			k.mu.Lock()
			defer k.mu.Unlock()
			return k.skillTool
		})
		if s.skillFilter != nil {
			tool = k.filteredSkillTool(tool, s.skillFilter)
		}
		src := source{name: "WithSkills", tools: []agenttool.Tool{tool}}
		if s.skillGrants && k.engine != nil {
			k.grants = &skillGrants{
				cat:      k.Catalog,
				engine:   k.engine,
				source:   s.skillSource,
				report:   s.skillGrant,
				scope:    k.GrantScope,
				mark:     k.markFor,
				matchers: s.matchers,
				scoped:   s.skillGrantScope,
				hooks:    len(s.beforeToolCall) > 0 || len(s.engineOpts) > 0,
				children: &k.scopes,
			}
			if s.engine == nil {
				k.grants.observe = k.observeVerdicts(s, false)
			}
			src.own = k.grants.wrap
		}
		ts.sources = append(ts.sources, src)
	}
	if s.memStore != nil {
		tools, err := k.memoryTools(s)
		if err != nil {
			return err
		}
		ts.sources = append(ts.sources, source{name: "WithMemory", tools: tools, when: s.memKeep})
	}
	if s.search {
		ts.sources = append(ts.sources, source{
			name:  "WithSessionSearch",
			tools: []agenttool.Tool{SessionSearchTool(k.recorderFor, s.searchOpts...)},
		})
	}
	for i, remote := range k.remotes {
		ts.sources = append(ts.sources, k.remoteSource(k.remoteLabels[i], remote))
	}
	for _, dv := range k.deferredMCP {
		ts.sources = append(ts.sources, k.deferredSource(dv))
	}
	ts.addAt = len(ts.sources)
	for i, fn := range s.toolProvide {
		ts.sources = append(ts.sources, source{
			name: fmt.Sprintf("WithToolProvider #%d", i+1),
			live: fn,
		})
	}
	ts.prepare()
	// Kit.Offer unions a team's transfers with the kit's sources, which
	// may be none.
	k.offerTools = ts
	if len(ts.sources) == 0 {
		// Nothing to union and nothing for a policy to filter, so the
		// field stays nil and the loop's own empty set applies.
		return nil
	}
	k.tools = ts

	// A collision the kit can see now is an error, because the two
	// tools are both there and the caller can fix it. A collision that
	// only appears later, when a remote changes its list, is reported
	// through WithToolConflict and the later tool dropped: a provider
	// cannot fail a turn.
	tools, origins, conflicts := ts.resolve(ctx)
	if len(conflicts) > 0 {
		errs := make([]error, len(conflicts))
		for i, c := range conflicts {
			errs[i] = c
		}
		return errors.Join(errs...)
	}
	for _, dv := range k.deferredMCP {
		if dv.prefix == ToolSearchTool {
			return Conflict{Name: dv.prefix, Kept: "WithToolSearch", Dropped: dv.label}
		}
		for _, o := range origins {
			if o.Name == dv.prefix {
				return Conflict{Name: dv.prefix, Kept: o.Source, Dropped: dv.label}
			}
		}
	}
	k.origins = origins
	k.remember(ctx, tools)

	union := ts.provider()
	if k.search != nil {
		for _, o := range origins {
			if o.Name == ToolSearchTool {
				return Conflict{Name: ToolSearchTool, Kept: o.Source, Dropped: "WithToolSearch"}
			}
		}
		// The tools not held in the union's order, then tool_search and
		// the conversation's loaded tools after them.
		union = func(ctx context.Context) []agenttool.Tool {
			tools, origins, conflicts := ts.resolve(ctx)
			if len(conflicts) > 0 && ts.onConflict != nil {
				ts.report(conflicts)
			}
			offered, held := k.splitHeld(tools, origins)
			return k.search.Offer(ctx, offered, held)
		}
	}
	provider := func(ctx context.Context) []agenttool.Tool {
		tools := union(ctx)
		k.remember(ctx, tools)
		return k.offerMemoryRead(ctx, tools)
	}
	if k.engine != nil {
		// The engine's filter reads the grant scope of the context it is
		// consulted with, as its decisions do, so the offer is made under
		// the scope every call is decided under, Kit.GrantScope, with
		// skill grants or without: a bare deny a front activates under it
		// takes the tool off the offer as it blocks the call.
		offered := k.engine.ToolProvider(provider)
		provider = func(ctx context.Context) []agenttool.Tool {
			return offered(agentpolicy.ContextWithGrantScope(ctx, k.GrantScope(ctx)))
		}
	}
	k.cfg.ToolProvider = provider
	return nil
}

// offerMemoryRead returns tools, the provider's offer to the
// conversation on ctx, without the memory_read of [Kit.memoryTools]'s
// second set unless that conversation's last render dropped the block:
// the configuration the recorder writes at a run's start, which runs no
// BeforeModelCall, is then the first request's whenever that request's
// render agrees with the conversation's last one. A request whose own
// render first drops the block offers memory_search alone, and the next
// one memory_read; [Kit.instructions] still takes it out of a request
// whose render shows the block again. A conversation the kit has no
// render for, a new one or one past the last renderedRuns to render,
// takes the last render the session its runs record into records,
// [Kit.recordedDropped], so a conversation resumed after a restart,
// [WithResumedSession]'s or one a front records under
// [ContextWithRecorder], is offered what it was offered before it, and
// a memory_read held for approval then runs on the Resume; when there
// is no session, or it records none, New's render's, which its first
// configuration entry is written from. The kit's union keeps
// the tool, so [Kit.LookupTool] finds it either way.
func (k *Kit) offerMemoryRead(ctx context.Context, tools []agenttool.Tool) []agenttool.Tool {
	if !k.readOnDrop {
		return tools
	}
	conv := k.GrantScope(ctx)
	k.mu.Lock()
	dropped, ok := k.convDropped.get(conv)
	k.mu.Unlock()
	if !ok {
		dropped = k.recordedDropped(ctx, conv)
	}
	return offerReadIf(tools, dropped)
}

// recordedDropped is the last render of conv, a conversation the kit
// holds none for, read from the session a run on ctx records into, the
// one [Kit.record] writes the renders to, [Kit.recorderFor]'s, when
// that session records one, else New's render's, and kept as conv's
// until its own render replaces it. The session is read without mu,
// which a render that lands meanwhile takes: that render is newer than
// the record, and stands.
func (k *Kit) recordedDropped(ctx context.Context, conv string) bool {
	var dropped, known bool
	if rec := k.recorderFor(ctx); rec != nil {
		if sess := k.sessionOf(ctx, rec, runSessionID(ctx, rec)); sess != nil {
			dropped, known = lastRender(sess.Path(sess.Leaf()))
		}
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if now, ok := k.convDropped.get(conv); ok {
		return now
	}
	if !known {
		return k.firstDropped
	}
	k.convDropped.put(conv, dropped)
	return dropped
}

// offerReadIf returns tools without memory_read unless dropped.
func offerReadIf(tools []agenttool.Tool, dropped bool) []agenttool.Tool {
	isRead := func(t agenttool.Tool) bool { return t.Name() == agentmemory.ReadTool }
	if dropped || !slices.ContainsFunc(tools, isRead) {
		return tools
	}
	return slices.DeleteFunc(slices.Clone(tools), isRead)
}

// memoryTools builds agentmemory's tools over the writable scopes, one
// tool set, with [agentmemory.WithRendered] returning the render the
// calling write's run was shown, [Kit.writeAsRendered], and the kit's
// other options, [settings.memToolOptions], ahead of the product's.
// That set offers memory_read when a scope renders as an index, or the
// product asked for it, and then in every request, as agentmemory RFC
// 0001 §6.11 requires. Otherwise memory_read comes from a second set
// built with [agentmemory.WithRead], and is offered only while the
// conversation's last render dropped the block, [Kit.offerMemoryRead], and taken
// out of a request whose own render shows it, [withoutMemoryRead],
// beside memory_search: that request has no usage paragraph and no
// writer, so nothing in it names a tool it does not offer.
// agentmemory.Tools panics on scopes it cannot build over, and New is
// the call documented to fail, so the panic is returned as an error.
func (k *Kit) memoryTools(s *settings) ([]agenttool.Tool, error) {
	tools, err := s.buildMemoryTools(agentmemory.WithRendered(k.writeManifest))
	if err != nil {
		return nil, err
	}
	k.memReader = agentmemory.SearchTool
	isRead := func(t agenttool.Tool) bool { return t.Name() == agentmemory.ReadTool }
	if slices.ContainsFunc(tools, isRead) {
		k.memReader = agentmemory.ReadTool
	} else {
		reading, err := s.buildMemoryTools(agentmemory.WithRead())
		if err != nil {
			return nil, err
		}
		if i := slices.IndexFunc(reading, isRead); i >= 0 {
			tools = append(tools, reading[i])
			k.readOnDrop = true
		}
	}
	if k.memServed != nil {
		if tools, err = k.memServed.tools(tools); err != nil {
			return nil, err
		}
	}
	for i, t := range tools {
		if memoryWrites[t.Name()] {
			t = k.writeAsRendered(t)
		}
		if k.memKeep != nil {
			// The union does not offer it where the memory is kept from the
			// conversation; a list a product fixed still may.
			inner := t
			t = agenttool.Wrap(t, func(ctx context.Context, call agenttool.Call) (agenttool.Result, error) {
				if k.HidesMemory(ctx) {
					return agenttool.Result{}, fmt.Errorf("there is no %s in this conversation", inner.Name())
				}
				return inner.Execute(ctx, call)
			})
		}
		tools[i] = t
	}
	return tools, nil
}

// HidesMemory reports whether [WithMemoryFilter] keeps the memory from the
// conversation on ctx, for a host that reads or writes the memory for one
// beside the kit.
func (k *Kit) HidesMemory(ctx context.Context) bool {
	// It calls the product, so never under mu.
	return k.memKeep != nil && !k.memKeep(ctx)
}

// trimMemoryTools takes out of req the memory tools its instructions leave no
// use for: all of them when they are kept from the conversation, those that
// write when the budget dropped the block, dropped, and otherwise the
// memory_read offered only then.
func (k *Kit) trimMemoryTools(ctx context.Context, req *openresponses.Request, dropped bool) {
	switch {
	case k.memory && k.HidesMemory(ctx):
		req.Tools = withoutMemory(req.Tools)
	case dropped:
		// No block and no word on the tools, so no tool that writes
		// over what the block would have shown.
		req.Tools = withoutMemoryWrites(req.Tools)
	case k.readOnDrop:
		req.Tools = withoutMemoryRead(req.Tools)
	}
}

// buildMemoryTools is agentmemory's tools over the scopes the options
// give, opts ahead of [settings.memToolOptions]. With scopes to read alone,
// which agentmemory has no tool set for, it is the ones that read of a set
// over them. Under a definition they take its scopes and no others, or it
// is an error.
func (s *settings) buildMemoryTools(opts ...agentmemory.ToolOption) (tools []agenttool.Tool, err error) {
	for _, a := range s.archiveScopes() {
		if slices.Contains(s.memScopes, a) || slices.Contains(s.memRead, a) {
			return nil, fmt.Errorf("agentkit: memory scope %q is an archive and rendered; WithMemoryArchive names a scope the block never shows, so leave it out of WithMemory and WithMemoryReadScopes", a)
		}
	}
	scopes := s.writableScopes()
	readOnly := len(scopes) == 0
	if readOnly {
		scopes = s.readScopes()
	}
	if len(scopes) == 0 {
		return nil, errors.New("agentkit: WithMemory has no scope; name one there or in WithMemoryReadScopes")
	}
	defer func() {
		if r := recover(); r != nil {
			tools, err = nil, fmt.Errorf("agentkit: building the memory tools: %v", r)
			if strings.Contains(fmt.Sprint(r), "both writable and read-only") {
				err = fmt.Errorf("%w; name a scope the model may only read in WithMemoryReadScopes, not in WithMemoryTools", err)
			}
		}
	}()
	tools = agentmemory.Tools(s.memStore, scopes, append(opts, s.memToolOptions()...)...)
	if readOnly {
		tools = slices.DeleteFunc(tools, func(t agenttool.Tool) bool { return memoryWrites[t.Name()] })
	}
	return tools, s.definition.holdsMemory(tools)
}

// pendingWrite is a memory write [Kit.writeAsRendered] has handed its
// render to [Kit.writeManifest] for, and done once the turn it took is
// given back.
type pendingWrite struct {
	man  agentmemory.Manifest
	done bool
}

// writeManifest is the [agentmemory.WithRendered] function of the kit's
// memory tools: the render of the write [Kit.writeAsRendered] is
// running, and outside one, the last render. agentmemory reads it once
// at the start of each write, before the write touches the store, and
// once per call whether the write succeeds or is refused, the rule
// agentmemory v0.0.14 states for WithRendered (agentmemory#58), and
// takes no context, so a write holds the turn to put its render here
// from before its call until this read, which gives the turn back
// ([Kit.endWrite]). The store write after it runs beside other writes.
func (k *Kit) writeManifest() agentmemory.Manifest {
	k.mu.Lock()
	defer k.mu.Unlock()
	w := k.writing
	if w == nil {
		return k.manifest
	}
	k.endWriteLocked(w)
	return w.man
}

// endWrite gives back the turn w took, once: at the read of its render,
// or when its call returns without having read it. The caller of
// endWriteLocked holds mu.
func (k *Kit) endWrite(w *pendingWrite) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.endWriteLocked(w)
}

func (k *Kit) endWriteLocked(w *pendingWrite) {
	if w.done {
		return
	}
	w.done = true
	if k.writing == w {
		k.writing = nil
	}
	<-k.writeTurn
}

// writeAsRendered runs a memory write against the render its call was
// composed from, on the kit's one tool set, so two runs off one kit each
// write over the block their model read, and agentmemory's record of a
// session's own writes, which lives in the tool set, sees every write of
// the session's. The render another run made in between may already
// hold a write a third session made after this run's render: a save
// based on it discards that write with nothing reported, and a forget
// held to it removes the change. The base is, in order: the render kept
// for the call when it was decided, [Kit.keepSaveBase], which is how a
// write held for approval and run by a Resume, a run that has not
// rendered, keeps its base; the render of the call's run,
// [agentturn.RunIDFromContext]; and the manifest in force on the path of
// the run's session where the model made the call, folded from its
// [agentmemory.ManifestNS] records, which is what is left after a
// restart or once the bounded maps have dropped the run. A call outside
// any run is based on [Kit.MemoryManifest].
//
// A write whose base is a render the budget dropped is refused,
// [errMemoryDropped]: the request did not offer the tool, so only a
// model that calls it anyway, or a call decided before the drop, reaches
// this. A save or a forget in a run that finds no base is refused, with
// a result telling the model to read the entry again, rather than based
// on whichever run rendered last; a patch, anchored in the stored text,
// and an insert, which writes a name nobody holds, run on no render, the
// empty manifest, rather than on another conversation's.
//
// agentmemory reads the manifest through [Kit.writeManifest], which
// takes no context, so the writes take turns from before each call until
// agentmemory has read its render, the first thing a write does, and not
// across the store write: a slow store holds up no other conversation's
// write. A write waiting for its turn gives up when its context ends.
// One tool set per session would avoid the turn, but a session's runs
// can still write concurrently, and the session-less calls a product
// makes would share one; the turn is a field read wide.
func (k *Kit) writeAsRendered(t agenttool.Tool) agenttool.Tool {
	name := t.Name()
	return agenttool.Wrap(t, func(ctx context.Context, call agenttool.Call) (agenttool.Result, error) {
		run := agentturn.RunIDFromContext(ctx)
		key := saveKey(ctx, call.ID)
		k.mu.Lock()
		r, ok := k.saveBase.get(key)
		if ok {
			k.saveBase.delete(key)
		} else if run != "" {
			r, ok = k.rendered.get(run)
		} else {
			r, ok = memoryRender{man: k.manifest, dropped: k.memDropped}, true
		}
		k.mu.Unlock()
		if !ok {
			if man, found := k.manifestAtCall(ctx, call.ID); found {
				r, ok = memoryRender{man: man, dropped: droppedRender(man)}, true
			}
		}
		switch {
		case ok && r.dropped:
			return agenttool.Result{}, errMemoryDropped
		case !ok && name == agentmemory.SaveTool:
			return agenttool.Result{}, errSaveBase(k.memReader)
		case !ok && name == agentmemory.ForgetTool:
			return agenttool.Result{}, errForgetBase(k.memReader)
		case !ok:
			// No render: not another conversation's, whose drop would
			// refuse this write and whose hashes are not this model's.
			r.man = agentmemory.Manifest{}
		}
		if k.memServed != nil {
			return k.writeServed(ctx, t, call, r)
		}
		select {
		case k.writeTurn <- struct{}{}:
		case <-ctx.Done():
			return agenttool.Result{}, context.Cause(ctx)
		}
		w := &pendingWrite{man: r.man}
		k.mu.Lock()
		k.writing = w
		k.mu.Unlock()
		defer k.endWrite(w)
		res, err := t.Execute(ctx, call)
		if err == nil {
			k.noteOwnWrite(ctx, res)
		}
		return res, err
	})
}

// droppedRender reports whether m is the manifest of a render that left
// the block out, [agentmemory.Manifest.Dropped]: the manifest
// [memoryPart] makes for a drop is [agentmemory.Manifest.LeaveOut]'s, so
// it says so even over an empty store, and a session a kit before
// agentmemory v0.0.12 recorded is read by the older shape, no entry
// shown and every omitted one with [agentmemory.OmitBlock]. A block that
// fit its floor and no entry omits them with [agentmemory.OmitBudget],
// so it is not one. A session a kit before agentkit v0.0.7 recorded
// wrote the drop's entries with no reason, and is not read as one.
func droppedRender(m agentmemory.Manifest) bool {
	return m.Dropped()
}

// errSaveBase and errForgetBase are what a memory_save or a
// memory_forget gets when the kit no longer knows the block its call was
// composed from. Saving over another render could discard a write the
// model never saw with nothing reported, and forgetting under one could
// remove it, so the model is told to read the entry again with reader:
// memory_read when the request offers it, under an index scope, and
// memory_search otherwise, as agentmemory's own messages name them.
func errSaveBase(reader string) error {
	return errors.New("the memory block this save was composed from is no longer known, so the save could overwrite a change you have not seen; read the entry with " + reader + " and save again")
}

func errForgetBase(reader string) error {
	return errors.New("the memory block this forget was composed from is no longer known, so the forget could remove a change you have not seen; read the entry with " + reader + ", and forget it again if it should still go")
}

// manifestAtCall is the manifest the model was shown when it made the
// memory_save call callID, folded from the manifest records on the path
// of the run's session, and false when the run has no session the kit
// can read, the call is not on its path, or the path cannot say which
// render was the call's run's; see [foldAtCall].
func (k *Kit) manifestAtCall(ctx context.Context, callID string) (agentmemory.Manifest, bool) {
	rec := k.recorderFor(ctx)
	if rec == nil || callID == "" {
		return agentmemory.Manifest{}, false
	}
	sess := k.sessionOf(ctx, rec, runSessionID(ctx, rec))
	if sess == nil {
		return agentmemory.Manifest{}, false
	}
	return foldAtCall(sess.Path(sess.Leaf()), callID)
}

// foldAtCall folds the manifest records on path up to the function call
// callID and returns what was in force there, for the run that made the
// call. It is false when no record folds there or callID is not on the
// path, and when the render in force may be another run's: another run
// was open at the call, or one started after the call's run did and
// before the call, so a record between the two may be that run's. Each
// run's renders are recorded inside it, so with neither, every record
// since the call's run started is that run's, and the last is the block
// its model composed the call from. A path with no run entries is read
// as one run.
func foldAtCall(path []agentsession.Entry, callID string) (agentmemory.Manifest, bool) {
	var (
		f     manifestFold
		open  = map[string]bool{}
		mixed bool
	)
	for _, e := range path {
		switch e := e.(type) {
		case *agentsession.CustomEntry:
			if e.NS == agentmemory.ManifestNS {
				f.apply(e)
			}
		case *agentsession.RunEntry:
			switch {
			case e.IsStart():
				// A run starting while another is open interleaves with it;
				// one starting after the others ended begins a new window.
				mixed = len(open) > 0
				open[e.RunID] = true
			case e.IsEnd():
				delete(open, e.RunID)
			}
		case *agentsession.ItemEntry:
			if fc, ok := e.Item.(*openresponses.FunctionCall); ok && fc.CallID == callID {
				if mixed || len(open) > 1 {
					return agentmemory.Manifest{}, false
				}
				return f.fold.Manifest(), f.at != "" && f.valid
			}
		}
	}
	return agentmemory.Manifest{}, false
}

// manifestFold is the memory manifest records of a session's path folded
// with [agentmemory.ManifestFold], which resolves a delta on any of the
// last [agentmemory.ManifestFoldDepth] manifests in force, as far as the
// record at. The fold holds those manifests and
// [agentmemory.ManifestFold.Record] writes the smallest record over them,
// so the kit keeps none of its own.
type manifestFold struct {
	fold agentmemory.ManifestFold
	// at is the ID of the last record folded, "" before any.
	at string
	// valid is false while the last record would not fold, so what is in
	// force is not known.
	valid bool
	// hash is the hash of the manifest in force, set while valid.
	hash string
}

// apply folds the manifest record e.
func (f *manifestFold) apply(e *agentsession.CustomEntry) {
	f.at = e.ID
	if f.fold.Apply(e.Data) != nil {
		f.valid = false
		return
	}
	f.valid = true
	f.hash = f.fold.Manifest().Hash()
}

// inForce is the hash of the manifest in force, and false when nothing
// is known to be.
func (f *manifestFold) inForce() (string, bool) {
	if f.at == "" || !f.valid {
		return "", false
	}
	return f.hash, true
}

// foldPath brings the fold kept for session sid up to path's end and
// returns it. A fold is kept per session, so a turn folds only the
// records written since the turn before, not every record from the
// root: in a handoff the path's last record is the other kit's at every
// turn, and folding from the root, whole hand-back records among them,
// cost more with every hand-back. When the record the fold reached is
// no longer on the path, after a Rebase, the path is folded from the
// root again. The caller holds recmu.
func (k *Kit) foldPath(sid string, path []agentsession.Entry) *manifestFold {
	f := k.folds[sid]
	from := -1
	if f != nil {
		if f.at == "" {
			from = 0
		}
		for i := len(path) - 1; i >= 0 && from < 0; i-- {
			if c, ok := path[i].(*agentsession.CustomEntry); ok && c.NS == agentmemory.ManifestNS && c.ID == f.at {
				from = i + 1
			}
		}
	}
	if from < 0 {
		f, from = &manifestFold{}, 0
		if k.folds == nil || len(k.folds) >= recordedSessions {
			k.folds = map[string]*manifestFold{}
		}
		k.folds[sid] = f
	}
	for _, e := range path[from:] {
		if c, ok := e.(*agentsession.CustomEntry); ok && c.NS == agentmemory.ManifestNS {
			f.apply(c)
		}
	}
	return f
}

// buildHooks fills the contested fields, in the order the package
// documents. Each is a call to the Chain function agentturn exports for
// that field, which is what a product would write instead.
func (k *Kit) buildHooks(s *settings) {
	var guards guard.Chain
	if len(s.guards) > 0 {
		guards = guard.Chain{Guards: s.guards, Observer: k.observeVerdicts(s, true)}
	}
	k.rerender = func(ctx context.Context, base, own []Part, want map[string]bool) (rendered, error) {
		return k.render(ctx, s, guards, base, own, want)
	}
	if s.skillFilter != nil {
		k.refilter = func(ctx context.Context, text string) string { return k.filterRewritten(ctx, s, text) }
	}

	// BeforeModelCall: the instructions, memory re-rendered and each
	// part guarded, then the guards over the whole request, then the
	// product's own.
	var before []func(context.Context, *openresponses.Request) error
	if s.memStore != nil || len(s.parts) > 0 || (k.mcpParts && k.tools != nil) || (len(s.guards) > 0 && len(k.base) > 0) || (s.skillFilter != nil && k.catalog != nil) {
		before = append(before, k.instructions(s, guards))
	}
	if len(s.guards) > 0 {
		before = append(before, guards.BeforeModelCall())
	}
	if k.recordsVerdicts {
		before = append(before, func(ctx context.Context, _ *openresponses.Request) error {
			return k.failOnLostVerdict(ctx, "")
		})
	}
	before = append(before, s.beforeModelCall...)
	k.cfg.BeforeModelCall = chain1(before, agentturn.ChainBeforeModelCall)

	// BeforeToolCall: the memory_save base, which decides nothing and so
	// goes first, ahead of whatever may hold or allow the call; then the
	// engine, with the scope's refusal and the product's own hooks folded
	// into it when the kit built it, and the product's chained after it
	// otherwise. The engine decides under the grant scope of the call's
	// conversation, Kit.GrantScope, with skill grants or without, so a
	// set a front activates under that scope decides the conversation's
	// calls and a grant is its conversation's.
	var tool []func(context.Context, agentturn.ToolCallInfo) (*agentturn.ToolDecision, error)
	if s.memStore != nil {
		tool = append(tool, k.keepSaveBase)
	}
	if k.engine != nil {
		decide := k.engine.BeforeToolCall()
		{
			inner := decide
			decide = func(ctx context.Context, info agentturn.ToolCallInfo) (*agentturn.ToolDecision, error) {
				return inner(agentpolicy.ContextWithGrantScope(ctx, k.GrantScope(ctx)), info)
			}
		}
		if k.recordsVerdicts {
			inner := decide
			decide = func(ctx context.Context, info agentturn.ToolCallInfo) (*agentturn.ToolDecision, error) {
				d, err := inner(ctx, info)
				if err != nil {
					return d, err
				}
				if lost := k.failOnLostVerdict(ctx, info.RunID); lost != nil {
					return nil, lost
				}
				return d, nil
			}
		}
		tool = append(tool, decide)
	}
	if !s.policySet {
		tool = append(tool, s.beforeToolCall...)
	}
	k.cfg.BeforeToolCall = chain1(tool, agentturn.ChainBeforeToolCall)

	// BeforeRelease: a call that waited on an answer is held to the rules in
	// force when the answer comes.
	if k.engine != nil {
		k.cfg.BeforeRelease = k.beforeRelease
	}

	// OutputGuard: the guards, then the product's own.
	var out []func(context.Context, agentturn.OutputInfo) (*openresponses.Message, error)
	if len(s.guards) > 0 {
		out = append(out, guards.OutputGuard())
	}
	out = append(out, s.outputGuard...)
	k.cfg.OutputGuard = chain1(out, agentturn.ChainOutputGuard)

	// ShouldStopAfterTurn: the policy's guards, then the product's.
	var stop []func(context.Context, agentturn.TurnInfo) (bool, error)
	if len(s.guards) > 0 {
		stop = append(stop, guards.ShouldStopAfterTurn())
	}
	stop = append(stop, s.shouldStop...)
	k.cfg.ShouldStopAfterTurn = chain1(stop, agentturn.ChainShouldStopAfterTurn)

	// BeforeTurn: the skill grants' scope, then the product's own.
	var turn []func(context.Context, agentturn.TurnStartInfo) (openresponses.Items, error)
	if s.skillGrantScope && k.grants != nil {
		turn = append(turn, k.revokeOnUserMessage)
	}
	if k.catalog != nil {
		// After the revoke: a message that carries a skill ends the
		// grants before it and then grants its own.
		turn = append(turn, k.takeSkillMessages)
	}
	if k.refresh.held() {
		// After the skills' messages, so what memory changed is told
		// last, nearest the call it is true for.
		k.note = k.memoryNote(s, guards)
		k.heldChild = func(ctx context.Context, c *childComposition, req *openresponses.Request, base []Part) *pinnedRender {
			return k.heldFor(ctx, s, c, req, func(p *pinnedRender) []Part { return k.childCarried(c, base, p.carried) })
		}
	}
	if k.memServed != nil {
		changed := k.note
		k.note = func(ctx context.Context, info agentturn.TurnStartInfo) (openresponses.Items, error) {
			items, err := k.staleNote(ctx, s)
			if err != nil || changed == nil {
				return items, err
			}
			more, err := changed(ctx, info)
			return append(items, more...), err
		}
	}
	if k.note != nil {
		turn = append(turn, k.MemoryNote)
	}
	turn = append(turn, s.beforeTurn...)
	k.cfg.BeforeTurn = chain1(turn, agentturn.ChainBeforeTurn)

	// Transform: the product's, then compaction, with the fold bound to
	// the recorder when there is one, so the fold is over what the
	// product shaped.
	var transforms []func(context.Context, agentturn.Transcript) (agentturn.Transcript, error)
	if s.transform != nil {
		transforms = append(transforms, s.transform)
	}
	if s.compactSet {
		// The summary, or a compactor's request, names the model of the
		// request being folded for, and a local summary is asked under
		// that request's reasoning, compact.WithModelOfRequest: a model
		// the host switched mid-session writes the next summary, under
		// the reasoning the agent's requests now carry, since a thinking
		// model left at its server's default reasons through the
		// summary's token cap and answers no text. A compactor needs a
		// model as much as a local summary: a request that names none is
		// refused by a provider that requires it. A compact.WithModel of
		// the product's wins over it, in either order, and pins the
		// model, the reasoning not taken either. Under
		// WithCompactionModel the agent's model name as the kit was
		// built is named, as before, and no reasoning: the product chose
		// that model knowing it, and a configuration meant for the
		// agent's may be refused by, or wasted on, another.
		// compact.WithOnFold adds a callback, so the kit's goes first and
		// a fold is recorded before a compact.WithOnFold of the
		// product's hears of it.
		opts := []compact.Option{compact.WithModelOfRequest(), compact.WithOnFold(k.onFold(s))}
		if s.compactModel != nil {
			opts[0] = compact.WithModel(s.modelName)
		}
		// The host's event frame, so a fold the loop does not call, a
		// product's own call of the transform, frames the events it
		// sends as the requests do; in the loop's call the loop's frame
		// is the one used. Before the product's options, so its own
		// compact.WithEventFrame wins.
		if s.frameEvent != nil {
			opts = append(opts, compact.WithEventFrame(s.frameEvent))
		}
		// A resumed session's last failed fold, after the product's
		// options, so a restart does not ask again for the summary that
		// failed before it.
		opts = append(append(opts, s.compactOpts...), k.failedFold...)
		k.newCompact = func() *compact.Transform {
			if s.compactor != nil {
				return compact.New(s.compactor, opts...)
			}
			model := s.compactModel
			if model == nil {
				model = s.model
			}
			return compact.NewLocal(model, opts...)
		}
		transforms = append(transforms, func(ctx context.Context, tr agentturn.Transcript) (agentturn.Transcript, error) {
			return k.compactionOf(ctx).Transform(ctx, tr)
		})
	}
	k.cfg.Transform = chain1(transforms, agentturn.ChainTransform)
}

// compactNext asks the compaction transform of the conversation on ctx
// to fold on its next call, [Control.Compact].
func (k *Kit) compactNext(ctx context.Context, instructions string) error {
	if k.newCompact == nil {
		return ErrNoCompaction
	}
	k.compactionOf(ctx).FoldNext(instructions)
	return nil
}

// compactionOf is the compaction transform of the conversation on ctx,
// [Kit.GrantScope], under its budget now. A child agent that is a call of
// its conversation, [WithChildAgent]'s or a fork, folds through its
// conversation's transform, whose fold a fork's transcript begins with,
// unless it was given a budget of its own; one the host started,
// [Kit.StartChild], is a conversation with a transform of its own,
// [childScopes.start]. Either takes the budget of the nearest scope it is
// linked under that has one, else the kit's. The kit has compaction.
func (k *Kit) compactionOf(ctx context.Context) *compact.Transform {
	scopes := []string{k.GrantScope(ctx)}
	for {
		parent, ok := k.scopes.parentOf(scopes[len(scopes)-1])
		if !ok || slices.Contains(scopes, parent) {
			break
		}
		scopes = append(scopes, parent)
	}
	k.cmu.Lock()
	defer k.cmu.Unlock()
	at := len(scopes) - 1
	if i := slices.IndexFunc(scopes, func(s string) bool {
		_, folds := k.folders.get(s)
		_, bounded := k.budgets.get(s)
		return folds || bounded || k.scopes.isStarted(s)
	}); i >= 0 {
		at = i
	}
	t := k.folderLocked(scopes[at])
	budget := k.allBudget
	for _, scope := range scopes {
		if own, ok := k.budgets.get(scope); ok {
			k.budgets.put(scope, own)
			budget = &own
			break
		}
	}
	if budget != nil {
		t.SetBudget(*budget)
	}
	return t
}

// folderLocked is the transform kept for scope, built when there is none.
// It is put again, so the conversations that go on are the ones kept. The
// caller holds cmu.
func (k *Kit) folderLocked(scope string) *compact.Transform {
	t, ok := k.folders.get(scope)
	if !ok {
		t = k.newCompact()
	}
	k.folders.put(scope, t)
	return t
}

// SetCompactionBudget changes the budget of the kit's compaction, the
// tokens [WithCompaction] or [WithCompactor] was given, while the
// conversations go on: from the next call of every conversation that has
// no budget of its own, [Kit.SetCompactionBudgetFor], and is under none
// that has. A fold in flight keeps the budget it began with, and each
// conversation keeps the fold it made and the failed fold it backs off
// from. 0 or less is no budget: only a fold asked for, [Control.Compact]
// or the loop's retry after a context-length refusal, is made. A host that
// sizes the budget from the model's context window calls it when it
// switches the agent's model; the kit does not know a model's window. The
// kit writes no entry for the change, which is the host's setting to
// record; each fold's record carries the budget it was made under. Without
// compaction it returns [ErrNoCompaction].
func (k *Kit) SetCompactionBudget(tokens int) error {
	if k.newCompact == nil {
		return ErrNoCompaction
	}
	k.cmu.Lock()
	defer k.cmu.Unlock()
	k.allBudget = &tokens
	return nil
}

// SetCompactionBudgetFor gives the conversation whose grant scope is
// scope, [Kit.GrantScope] of its runs' context, a compaction budget of
// its own, from its next call, which [Kit.SetCompactionBudget] then
// leaves as it is: an A2A caller kept on the model it started with,
// while the person's conversation on the same kit is switched to a
// model with another context window. 0 or less is no budget, as for
// SetCompactionBudget: only a fold asked for is made.
//
// A fold in flight keeps the budget it began with, and each fold's record
// carries the budget it was made under. A child agent run under the
// conversation, [WithChildAgent] or [Kit.StartChild], whose config carries
// the kit's Transform, folds under its conversation's budget unless it is
// given one of its own.
//
// [Kit.ClearCompactionBudgetFor] returns a conversation to the kit-wide
// budget. The kit keeps the budgets of the last 1024 conversations given
// one or folding under one; a conversation past them goes back to the
// kit-wide budget, so a front that serves more sets the budget again at
// each conversation's run. Without compaction it returns
// [ErrNoCompaction].
func (k *Kit) SetCompactionBudgetFor(scope string, tokens int) error {
	if k.newCompact == nil {
		return ErrNoCompaction
	}
	k.cmu.Lock()
	defer k.cmu.Unlock()
	k.budgets.put(scope, tokens)
	k.folderLocked(scope)
	return nil
}

// ClearCompactionBudgetFor returns the conversation whose grant scope is
// scope to the kit-wide budget, [Kit.SetCompactionBudget], from its
// next call, and drops the fold the kit remembers for it and a
// [Control.Compact] asked of it and not yet made: its next fold over the
// budget summarises its older part whole. A fold in flight finishes as it
// began. A host calls it when a conversation ends, whether or not it had a
// budget of its own, so its summaries are not kept until 1024 other
// conversations push them out. Without compaction it returns
// [ErrNoCompaction].
func (k *Kit) ClearCompactionBudgetFor(scope string) error {
	if k.newCompact == nil {
		return ErrNoCompaction
	}
	under := k.scopes.descendants(scope)
	k.cmu.Lock()
	defer k.cmu.Unlock()
	k.budgets.delete(scope)
	k.folders.delete(scope)
	for _, sc := range under {
		// One that folded under scope's budget starts from the options'.
		k.folders.delete(sc)
	}
	return nil
}

// onFold is the fold callback the kit gives compaction: the Fold of the
// run's recorder, [Kit.recorderFor], then the product's
// [WithFoldObserver]; the observer hears of a fold only once it is
// recorded. It is given whether or not the kit has a session, since a
// run served under [ContextWithRecorder] has one on its context, and
// ahead of the product's options: compact.WithOnFold adds a callback,
// so a compact.WithOnFold the product passed runs after it.
func (k *Kit) onFold(s *settings) func(context.Context, compact.Fold) error {
	observe := s.foldObserver
	return func(ctx context.Context, f compact.Fold) error {
		k.markFolded(ctx)
		if rec := k.recorderFor(ctx); rec != nil {
			if err := rec.Fold(ctx, f); err != nil {
				return err
			}
		}
		if observe != nil {
			observe(ctx, f)
		}
		return nil
	}
}

// catalogueBlock is a catalogue as [agentskill.Catalog.Prompt] renders
// it. The names and descriptions inside are HTML-escaped, so the closing
// tag is the block's own. catalogueWhole is the block as a part, with
// the separator before it and the usage paragraph after it when they
// are there, which an empty catalogue takes out with it.
var (
	catalogueBlock = regexp.MustCompile(`(?s)<available_skills>\n.*?</available_skills>`)
	catalogueWhole = regexp.MustCompile(`(?s)(?:` + regexp.QuoteMeta(Separator) + `)?<available_skills>\n.*?</available_skills>(?:` +
		regexp.QuoteMeta(Separator+(&agentskill.Catalog{}).Usage()) + `)?`)
)

// filterRewritten is text, instructions a product rewrote, with each
// skill catalogue of the kit's in it replaced by the kit's catalogue as
// [WithSkillFilter] leaves it on ctx: a product that built a
// conversation's instructions from [Kit.Parts], which hold whichever
// catalogue the last request carried, sends the one this conversation
// may see. A catalogue is the kit's when any skill it lists is one the
// kit has listed since New, by location, [Kit.kitsCatalogue], however
// a reload has changed the catalogue since the rewrite was made; such a
// block is replaced whole, a foreign entry mixed into it included, so
// the swap fails closed. A block that lists none of the kit's skills,
// another kit's or one the product wrote, is left as written.
func (k *Kit) filterRewritten(ctx context.Context, s *settings, text string) string {
	k.mu.Lock()
	cat := k.catalog
	ours := k.kitsCatalogue()
	k.mu.Unlock()
	if cat == nil {
		return text
	}
	filtered := filterCatalogue(ctx, cat, s.skillFilter)
	if len(filtered.Listed()) == 0 {
		return catalogueWhole.ReplaceAllStringFunc(text, func(m string) string {
			if ours(catalogueBlock.FindString(m)) {
				return ""
			}
			return m
		})
	}
	prompt := filtered.Prompt()
	return catalogueBlock.ReplaceAllStringFunc(text, func(m string) string {
		if ours(m) {
			return prompt
		}
		return m
	})
}

// setCatalog puts cat in force and adds its skills to those the kit
// has listed. The caller holds mu, or is New before any run.
func (k *Kit) setCatalog(cat *agentskill.Catalog) {
	k.catalog = cat
	if k.listed == nil {
		k.listed = map[string]bool{}
	}
	for _, sk := range cat.Listed() {
		k.listed[listedKey(sk.Location, skillEscape(sk.ListedName()))] = true
	}
}

// listedKey is how a catalogue entry is known as the kit's: its
// location, which a reload leaves as it was for a skill it edits or
// whose listed name it qualifies, or, for a skill with none, the name
// it is listed under, escaped as the prompt writes it.
func listedKey(location, escapedName string) string {
	if location != "" {
		return "location\x00" + location
	}
	return "name\x00" + escapedName
}

// skillEscape is agentskill's escape of a name in the prompt: Python's
// html.escape, the apostrophe as &#x27;.
var skillEscape = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&#x27;").Replace

// catalogueEntry is one skill of a catalogue as [agentskill.Catalog.Prompt]
// renders it: its listed name, escaped, and its location, unescaped.
var catalogueEntry = regexp.MustCompile(`(?s)<skill>\n<name>\n(.*?)\n</name>\n.*?<location>\n(.*?)\n</location>\n</skill>`)

// kitsCatalogue reports of a block catalogueBlock matched whether any
// skill it lists is one the kit has listed, [Kit.setCatalog]. The
// caller holds mu; the function it returns reads a copy.
func (k *Kit) kitsCatalogue() func(block string) bool {
	listed := maps.Clone(k.listed)
	return func(block string) bool {
		for _, m := range catalogueEntry.FindAllStringSubmatch(block, -1) {
			if listed[listedKey(m[2], m[1])] {
				return true
			}
		}
		return false
	}
}

// chain1 returns nil for no hooks, the one hook for one, and the
// package's own chain for more, so a config field a product did not
// contest stays nil and the loop's own default applies.
func chain1[T any](fns []T, chain func(...T) T) T {
	var zero T
	switch len(fns) {
	case 0:
		return zero
	case 1:
		return fns[0]
	default:
		return chain(fns...)
	}
}

// instructions is the BeforeModelCall hook that builds the request's
// instructions from the parts: it re-renders the memory block, when
// there is one, so the model sees the freshest memory each turn, runs
// the input guards over each part, when there are any, so a rewrite
// lands in the part it belongs to, and joins what they left. When a
// session is recorded, the manifest is written under
// [agentmemory.ManifestNS] the first time each render appears.
//
// It is a BeforeModelCall and not a Transform because a Transform
// cannot reach the instructions and what it injects is not recorded.
func (k *Kit) instructions(s *settings, guards guard.Chain) func(context.Context, *openresponses.Request) error {
	return func(ctx context.Context, req *openresponses.Request) error {
		k.mu.Lock()
		base, ours := k.base, k.ownInstructions(req.Instructions)
		k.mu.Unlock()

		// Without memory the parts change only on a ReloadSkills, so a
		// request whose instructions are neither a configuration's the kit
		// returned nor the layers' join is one a product rewrote, through
		// Agent.SetConfig or a hook of its own, and the guards see it
		// whole, after this, as they would without the kit. Under
		// WithSkillFilter the catalogue in it is still filtered.
		if s.memStore == nil && !ours && req.Instructions != agentsession.JoinInstructions(base) {
			if s.skillFilter != nil {
				req.Instructions = k.filterRewritten(ctx, s, req.Instructions)
			}
			return nil
		}

		if k.refresh.held() {
			if p := k.heldFor(ctx, s, nil, req, func(p *pinnedRender) []Part { return k.carriedNow(s, base, p.carried) }); p != nil {
				return k.sendHeld(ctx, req, p)
			}
		}

		r, err := k.render(ctx, s, guards, base, nil, nil)
		if err != nil {
			return err
		}
		if k.refresh.held() {
			k.pin(ctx, nil, req, r, r.base, nil)
		}
		var conv string
		if r.memory && k.readOnDrop {
			conv = k.GrantScope(ctx)
		}

		k.mu.Lock()
		k.base, k.parts = r.base, r.sent
		if len(s.parts) > 0 {
			k.partOmitted = r.partOm
		}
		if k.mcpParts {
			k.mcpOmitted = r.mcpOm
		}
		k.memOmitted = r.memOm
		if r.memory {
			k.manifest, k.memDropped = r.man, r.dropped
			if conv != "" {
				k.convDropped.put(conv, r.dropped)
			}
			if id := agentturn.RunIDFromContext(ctx); id != "" {
				k.rendered.put(id, memoryRender{man: r.man, dropped: r.dropped, own: map[string]ownWrite{}})
			}
		}
		req.Instructions = k.keepSent()
		k.mu.Unlock()

		k.trimMemoryTools(ctx, req, r.dropped)
		return nil
	}
}

// sentRender is the instructions a request of the kit's own was sent:
// their text, their parts and what the layers left out of them.
type sentRender struct {
	text    string
	parts   []Part
	omitted [][]Omission
}

// keepSent keeps the render in k.parts for [Kit.PartsFor] and returns its
// text. The caller holds mu.
func (k *Kit) keepSent() string {
	r := sentRender{
		text:    agentsession.JoinInstructions(k.parts),
		parts:   k.parts,
		omitted: [][]Omission{k.omitted, k.partOmitted, k.mcpOmitted, k.memOmitted},
	}
	old := slices.DeleteFunc(k.sent, func(s sentRender) bool { return s.text == r.text })
	k.sent = append([]sentRender{r}, old[:min(len(old), earlierConfigs-1)]...)
	return r.text
}

// carriedNow is what a request of the kit's own would carry now beside
// its memory block, which bounds the block a held render keeps: base,
// the parts as the kit holds them, with the skills group under
// [WithSkillFilter] taken from heldCarried, the catalogue the held
// render filtered for its conversation, since base keeps the whole one.
func (k *Kit) carriedNow(s *settings, base, heldCarried []Part) []Part {
	if s.skillFilter == nil {
		return base
	}
	return withGroup(base, PartSkills, selectGroups(heldCarried, map[string]bool{PartSkills: true}), k.order)
}

// sendHeld sends req the instructions p holds for its conversation, as
// [Kit.instructions] sends a fresh render: the kit's parts, omissions
// and memory state become the held render's, the run's memory writes
// are based on the view p holds, the held block and the notes since,
// which is recorded as the manifest in force, and the memory tools are
// trimmed as the held block's drop says.
func (k *Kit) sendHeld(ctx context.Context, req *openresponses.Request, p *pinnedRender) error {
	var conv string
	run := agentturn.RunIDFromContext(ctx)
	k.mu.Lock()
	memory, dropped := p.memory, p.dropped
	k.mu.Unlock()
	if memory && k.readOnDrop {
		conv = k.GrantScope(ctx)
	}

	k.mu.Lock()
	view := p.man
	k.parts = p.sent
	k.partOmitted = p.partOm
	if k.mcpParts {
		k.mcpOmitted = p.mcpOm
	}
	k.memOmitted = p.memOm
	if memory {
		k.manifest, k.memDropped = view, dropped
		if conv != "" {
			k.convDropped.put(conv, dropped)
		}
		if run != "" {
			k.rendered.put(run, memoryRender{man: view, dropped: dropped, own: map[string]ownWrite{}})
		}
	}
	text := k.keepSent()
	k.mu.Unlock()
	if memory {
		if err := k.record(ctx, view); err != nil {
			return err
		}
	}

	req.Instructions = text
	k.trimMemoryTools(ctx, req, dropped)
	return nil
}

// rendered is one render of the parts for a request: base as the
// layers rendered them, sent as the guards left them, and what each
// layer that rendered left out.
type rendered struct {
	base, sent           []Part
	man                  agentmemory.Manifest
	memOm, partOm, mcpOm []Omission
	// memory is true when the memory block was rendered, and dropped
	// when the budget dropped it.
	memory, dropped bool
}

// render re-renders the parts that change between requests over base,
// the [WithPart] parts, the MCP servers' instructions and the memory
// block, and runs the input guards over each part, as [Kit.instructions]
// does for the kit's own requests. want, when it is not nil, says which
// groups a child composed with [Kit.ChildConfig] takes: only those are
// rendered again, and sent is own, the child's prompt, then them,
// guarded, and the bounded groups are sized against sent, the child's
// instructions, not the parent's. When the memory block is rendered
// its manifest is recorded in the session the run on ctx writes, a
// child's in its own.
func (k *Kit) render(ctx context.Context, s *settings, guards guard.Chain, base, own []Part, want map[string]bool) (rendered, error) {
	takes := func(id string) bool { return want == nil || want[id] }
	// What the request carries, which the budget bounds: the kit's
	// parts, or the child's.
	carried := func() []Part {
		if want == nil {
			return base
		}
		return append(slices.Clone(own), selectGroups(base, want)...)
	}
	var r rendered
	// The memory the kit's parts hold, when it is kept from this conversation:
	// out of what is sent and of what bounds the rest, and back in base.
	var hidden []Part
	hides := s.memStore != nil && k.HidesMemory(ctx)
	if hides {
		hidden = selectGroups(base, map[string]bool{PartMemory: true})
		base = withGroup(base, PartMemory, nil, k.order)
	}
	// The catalogue as WithSkillFilter leaves it for this request's
	// context, first, so the memory block is bounded by what it leaves.
	// base keeps the whole catalogue, which the next request filters
	// again on its own context.
	var whole []Part
	if s.skillFilter != nil && takes(PartSkills) {
		k.mu.Lock()
		cat := k.catalog
		k.mu.Unlock()
		if cat != nil {
			whole = selectGroups(base, map[string]bool{PartSkills: true})
			// A catalogue the filter left empty is no part: no empty
			// block, and no usage paragraph for a tool with nothing to
			// serve.
			var g []Part
			if filtered := filterCatalogue(ctx, cat, s.skillFilter); len(filtered.Listed()) > 0 {
				g = single(Part{ID: PartSkills, Text: catalogueText(filtered, offersSkillTool(s)), Source: SourceSkills})
			}
			base = withGroup(base, PartSkills, g, k.order)
		}
	}
	// The product's parts first, so the memory block is bounded by
	// what they leave of the budget this request.
	for _, pp := range s.parts {
		if !takes(pp.id) {
			continue
		}
		g, om, err := renderPart(ctx, pp)
		if err != nil {
			return r, err
		}
		base = withGroup(base, pp.id, g, k.order)
		r.partOm = append(r.partOm, om...)
	}
	// The servers' instructions as the kit holds the servers now: an
	// added server's join, a removed or closed one's leave.
	if k.mcpParts && takes(PartMCP) {
		var g []Part
		servers := k.mcpServers()
		g, r.mcpOm = mcpGroup(servers, k.mcpTrusted, k.offeredServers(ctx, servers), mcpShare(s.budget, carried()))
		base = withGroup(base, PartMCP, g, k.order)
	}
	if s.memStore != nil && !hides && takes(PartMemory) {
		// The same render, the same bound and the same drop as the
		// first one, so the block cannot grow past the budget
		// between turns and cannot come back at its floor after the
		// budget dropped it.
		group, m, om, drop, err := memoryPart(ctx, s, memoryShare(s.budget, carried()))
		if err != nil {
			return r, err
		}
		base, r.man, r.memOm, r.dropped, r.memory = withGroup(base, PartMemory, group, k.order), m, om, drop, true
		// Recorded before the guards run: the manifest says what the
		// render put in the block, which a guard that blocks the
		// request does not change.
		if err := k.record(ctx, r.man); err != nil {
			return r, err
		}
	}
	r.base, r.sent = base, carried()
	if whole != nil {
		r.base = withGroup(r.base, PartSkills, whole, k.order)
	}
	if hides {
		r.base = withGroup(r.base, PartMemory, hidden, k.order)
	}
	if len(guards.Guards) > 0 {
		var err error
		if r.sent, err = guardParts(ctx, guards, r.sent); err != nil {
			return r, err
		}
	}
	return r, nil
}

// selectGroups is the parts of the groups want names, in their order.
func selectGroups(parts []Part, want map[string]bool) []Part {
	var out []Part
	for _, p := range parts {
		if want[group(p.ID)] {
			out = append(out, p)
		}
	}
	return out
}

// withGroup returns parts with the parts of group id replaced by g, in
// the position the first of them held, or inserted where the order puts
// the group when the first render came out empty and was not joined.
// An empty g drops the group. parts is not modified.
func withGroup(parts []Part, id string, g []Part, order []string) []Part {
	out := make([]Part, 0, len(parts)+len(g))
	var replaced bool
	for _, existing := range parts {
		if group(existing.ID) != id {
			out = append(out, existing)
			continue
		}
		if !replaced {
			replaced = true
			out = append(out, g...)
		}
	}
	if !replaced && len(g) > 0 {
		out = insertByOrder(out, id, g, order)
	}
	return out
}

// guardParts runs the input guards over each part on its own, as an
// [guard.Input] carrying the part's text and no items, and returns the
// parts as the guards left them. A part a guard emptied is dropped, so
// the join of what is returned is still the instructions sent. Each
// verdict reaches the chain's observer with Subject naming the part,
// "instructions/<id>", since the chain itself does not know it, and a
// refusal is returned under the same name, so an error from New, where
// no observer runs, says which part a guard refused: one memory entry,
// the AGENTS.md chain or the product's prompt.
func guardParts(ctx context.Context, c guard.Chain, parts []Part) ([]Part, error) {
	out := make([]Part, 0, len(parts))
	for _, p := range parts {
		pc := c
		if obs := c.Observer; obs != nil {
			subject := "instructions/" + p.ID
			pc.Observer = func(ctx context.Context, v agentpolicy.Verdict) {
				v.Subject = subject
				obs(ctx, v)
			}
		}
		req := openresponses.Request{Instructions: p.Text}
		if err := pc.BeforeModelCall()(ctx, &req); err != nil {
			return nil, fmt.Errorf("instructions/%s: %w", p.ID, err)
		}
		if req.Instructions == "" {
			continue
		}
		p.Text = req.Instructions
		out = append(out, p)
	}
	return out, nil
}

// record writes the memory manifest to the session the annotation lands
// in, the one the run on ctx writes or the recorder's own, whenever it
// differs from the manifest in force on that session's path, and does
// nothing when there is no session.
//
// The path is read through the recorder's store, [session.Recorder.Store],
// whose Open hands back the live session it holds, so any recorder's
// session is read the same way: the one New opened, one on the context,
// [ContextWithRecorder], a child's. What is in force is the fold of the
// path's records with [agentmemory.ManifestFold], kept per session and
// brought up to date each turn from the record it reached, so a turn
// reads only the records written since the last. A render that hashes as
// what is in force is not written; any other is written as
// [agentmemory.ManifestFold.Record] returns it, the smallest of the whole
// manifest and a delta on each manifest the fold holds, which is this
// kit's own last one while it is among the last few in force, after a
// handoff, where the manifest in force is the other kit's and a delta on
// it would be the whole manifest, and after a restart, where the kit has
// no last manifest in memory. Whole only when nothing folds there. When
// the store cannot open the session the write is whole, and is skipped
// only while the render has not moved and the last manifest any kit in
// the process wrote to that session through that recorder is this kit's.
//
// The comparison, the write and the remembering are one critical
// section. Two turns that rendered different manifests must not write
// their annotations in the other order, which would leave the session's
// last one describing a render that is no longer in force; and a write
// that failed must be attempted again next turn rather than remembered
// as done.
func (k *Kit) record(ctx context.Context, man agentmemory.Manifest) error {
	rec := k.recorderFor(ctx)
	if rec == nil {
		return nil
	}
	hash := man.Hash()
	sid := runSessionID(ctx, rec)

	k.recmu.Lock()
	defer k.recmu.Unlock()
	prev, seen := k.recorded[sid]
	var (
		f     *manifestFold
		folds bool
	)
	sess := k.sessionOf(ctx, rec, sid)
	if sess != nil {
		path := sess.Path(sess.Leaf())
		if run := agentturn.RunIDFromContext(ctx); run != "" && !recordsRun(path, run) {
			// The session records runs, and not this one: an agent built
			// from the kit and attached to nothing, or to another
			// recorder, with no recorder on its context. Its render
			// would land here with no run around it, where foldAtCall
			// would read it as the render of whichever run was open.
			// The render in k.rendered still serves the run's own
			// saves.
			return nil
		}
		f = k.foldPath(sid, path)
		var inForce string
		if inForce, folds = f.inForce(); folds && inForce == hash {
			k.rememberManifest(sid, recordedManifest{man: man, entry: f.at})
			return nil
		}
	} else if seen && hash == prev.man.Hash() && lastWritten.get(rec, sid) == prev.entry {
		return nil
	}
	ns, data := man.Record()
	if folds {
		// The smallest record over the manifests the fold holds: the one
		// in force, or, in a handoff where that is the other kit's and
		// shares nothing with this one, this kit's own last, which the
		// fold still resolves while it is among the last few in force,
		// after a restart as well as in the process that wrote it.
		ns, data = f.fold.Record(man)
	}
	entry, err := rec.Annotate(ctx, ns, json.RawMessage(data))
	if err != nil {
		return fmt.Errorf("agentkit: recording the memory manifest: %w", err)
	}
	k.rememberManifest(sid, recordedManifest{man: man, entry: entry})
	lastWritten.put(rec, sid, entry)
	return nil
}

// recordsRun reports whether the session whose path this is records the
// run id: a run entry starts it and none has ended it, or the path holds
// no run entry at all, a session something that writes no runs records,
// which is read as one run. The agent delivers run_start to its
// subscribers before it builds the run's first request, and the recorder
// writes the entry as it is delivered, so a run the recorder is attached
// to is open on the path at every one of its model calls. The path is
// walked from the leaf, where an open run's entries are near.
func recordsRun(path []agentsession.Entry, id string) bool {
	runs := false
	for i := len(path) - 1; i >= 0; i-- {
		r, ok := path[i].(*agentsession.RunEntry)
		if !ok {
			continue
		}
		if r.RunID == id {
			return r.IsStart()
		}
		runs = true
	}
	return !runs
}

// rememberManifest keeps the manifest last recorded in session sid. The caller
// holds recmu.
func (k *Kit) rememberManifest(sid string, r recordedManifest) {
	if k.recorded == nil || len(k.recorded) >= recordedSessions {
		k.recorded = map[string]recordedManifest{}
	}
	k.recorded[sid] = r
}

// runSessionID is the session a run on ctx writes through rec: the
// child's, for a run under the recorder's ChildContext, as
// WithChildAgent's runs are, and the recorder's own otherwise.
func runSessionID(ctx context.Context, rec *session.Recorder) string {
	if sid := session.SessionIDFromContext(ctx); sid != "" {
		return sid
	}
	return rec.SessionID()
}

// sessionOf returns the live session sid that rec writes, or nil when
// its store will not open it: what the recorder's store holds, which is
// the session the recorder appends to. Open on a session a store holds
// hands back the session it holds, as the recorder's own reopening
// relies on, and after an append the store reported with Reopen it is
// the one the store opened again, which the session New opened no
// longer is. That one is the answer only for a store that will not
// open the session.
func (k *Kit) sessionOf(ctx context.Context, rec *session.Recorder, sid string) *agentsession.Session {
	if st := rec.Store(); st != nil {
		if sess, err := st.Open(context.WithoutCancel(ctx), sid); err == nil {
			return sess
		}
	}
	if sess := k.sess.Load(); sess != nil && rec == k.rec && sid == sess.ID() {
		return sess
	}
	return nil
}

// lastWritten is the manifest record any kit in the process last wrote
// to a session through a recorder, for the sessions whose store will not
// open them. A kit that cannot read the path still sees that another
// kit, the other agent of a handoff, wrote since its own record, and
// writes again.
var lastWritten = &writtenBy{}

type writtenBy struct {
	mu sync.Mutex
	m  map[writtenKey]string
}

type writtenKey struct {
	rec *session.Recorder
	sid string
}

func (w *writtenBy) get(rec *session.Recorder, sid string) string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.m[writtenKey{rec, sid}]
}

func (w *writtenBy) put(rec *session.Recorder, sid, entry string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.m == nil || len(w.m) >= recordedSessions {
		w.m = map[writtenKey]string{}
	}
	w.m[writtenKey{rec, sid}] = entry
}

// recorderKey is the context key of [ContextWithRecorder].
type recorderKey struct{}

// ContextWithRecorder returns ctx carrying rec as the recorder of the
// conversation a run prompted with it belongs to. A front that serves
// one kit to many conversations, each recorded as a session of its own,
// prompts each run with it, and everything the kit records for that run
// goes to rec rather than to the kit's own recorder: the engine's and
// the guards' verdicts, the memory manifest, a fold, a tool's question
// and its answer, and a child agent's run. Without it they go to the
// kit's recorder, or nowhere when the kit has none.
//
// It is what the RecorderFor of agentturn/front/a2a's WithRecorderFor
// returns, beside pointing the agent's ToolRecorder at rec:
//
//	fronta2a.WithRecorderFor(func(ctx context.Context, contextID string, a *agentturn.Agent) (context.Context, func(), error) {
//		rec, err := openRecorder(ctx, store, contextID) // session.WithInstructionsParts(kit.PartsFor)
//		if err != nil {
//			return nil, nil, err
//		}
//		cfg := a.Config()
//		cfg.ToolRecorder = rec.RecordFunc()
//		if err := a.SetConfig(cfg); err != nil {
//			return nil, nil, err
//		}
//		ctx = session.ContextWithSessionID(ctx, rec.SessionID())
//		detach, id := rec.Attach(a), rec.SessionID()
//		return agentkit.ContextWithRecorder(ctx, rec), func() {
//			detach()
//			// The store holds an opened session, a lock and the whole
//			// session in memory, until it is released; the next message
//			// resumes it.
//			if r, ok := store.(interface{ Release(string) error }); ok {
//				_ = r.Release(id)
//			}
//		}, nil
//	})
//
// The engine, the guards' chain and the per-turn hooks are bound once,
// at [New], so a recorder a front sets with SetConfig cannot reach them;
// the context is the one thing every one of them is handed. An engine
// the product built, [WithEngine], has no observer of the kit's, so its
// verdicts follow the recorder on the context only if the product's own
// agentpolicy.WithObserver reads it with [RecorderFromContext]. A nil
// rec returns ctx as it is.
//
// A skill grant follows the conversation: it is a rule set the kit's
// one engine keeps under the grant scope this recorder's session names,
// [Kit.GrantScope], or session.ContextWithSessionID's where there is no
// recorder, and decides only that conversation's calls. An MCP server's
// connection, dialed once at New, whose identity every conversation
// shares, [WithMCP], stays the kit's: a front that needs one per
// conversation or per user gives each its own kit.
func ContextWithRecorder(ctx context.Context, rec *session.Recorder) context.Context {
	if rec == nil {
		return ctx
	}
	return context.WithValue(ctx, recorderKey{}, rec)
}

// RecorderFromContext returns the recorder [ContextWithRecorder] put on
// ctx, or nil.
func RecorderFromContext(ctx context.Context) *session.Recorder {
	rec, _ := ctx.Value(recorderKey{}).(*session.Recorder)
	return rec
}

// GrantScope names the grant scope the kit decides a run on ctx under:
// the conversation the run belongs to, which is where a skill read in it
// is granted, [WithSkillGrants], and the only conversation whose calls
// the grant decides. It is the key [agentpolicy.ContextWithGrantScope]
// puts on the context of every call the kit's engine decides, and a
// product that calls the engine itself on a conversation's behalf,
// [agentpolicy.Engine.Answers], [agentpolicy.Engine.Release] or
// [agentpolicy.Engine.Reopen] on a Resume, [agentpolicy.Engine.GrantsFor]
// to show the grants in force, or [agentpolicy.Engine.RevokeScope] when
// the conversation ends, puts it on the context it calls with:
//
//	ctx = agentpolicy.ContextWithGrantScope(ctx, kit.GrantScope(ctx))
//
// A scope on ctx already, which a front puts there with
// agentpolicy.ContextWithGrantScope to name a conversation or a child
// agent of its own, is the scope. Otherwise it is the session of the
// recorder on the context, [ContextWithRecorder]; else the session the
// context names, session.ContextWithSessionID, as a front that records
// each conversation itself puts there, unless the kit records into a
// recorder another owns, [WithRecorder], every session of which is one
// conversation, or the session is the kit's own; else the kit's own
// session. A run recorded nowhere that names no session belongs to one
// conversation, the kit's, whose scope is not empty so that its grants
// are not unscoped ones, which decide every conversation's calls.
//
// The run of a child agent [WithChildAgent] offers has a scope of its
// own, under its conversation's, so it is not decided by what its parent
// read.
func (k *Kit) GrantScope(ctx context.Context) string {
	if scope := agentpolicy.GrantScopeFromContext(ctx); scope != "" {
		return scope
	}
	return k.conversationOf(RecorderFromContext(ctx), session.SessionIDFromContext(ctx))
}

// resumeScope is the grant scope a resumed session's grants are made
// again under: the one ctx carries, when the front scopes its
// conversations itself with [agentpolicy.ContextWithGrantScope], as
// [Kit.GrantScope] reads it for a run, else the conversation of rec and
// sid. It is the scope the resumed conversation's runs decide under and
// never one a record names: a fork's prefix holds its origin's records,
// under the origin's scope, and granting there would give the origin
// back what it revoked after the fork. The scopes the records name only
// select which records the replay reads ([skillGrants.regrant]).
func (k *Kit) resumeScope(ctx context.Context, rec *session.Recorder, sid string) string {
	if scope := agentpolicy.GrantScopeFromContext(ctx); scope != "" {
		return scope
	}
	return k.conversationOf(rec, sid)
}

// ErrNoChildRecorder is the error of [Kit.StartChild] and
// [Kit.ContinueChild] when neither ctx nor the kit carries a recorder:
// a host-started child is recorded in the session of the conversation
// it serves, and there is none.
var ErrNoChildRecorder = errors.New("agentkit: no recorder writes the conversation, so a child the host starts would be recorded nowhere")

// StartChild records a child agent the host starts itself, not through a
// model's function call, such as a memory pass after a turn, as a
// subsession of the conversation ctx belongs to, with
// [session.Recorder.StartChild] of the recorder the conversation's runs
// record into (ctx's, [ContextWithRecorder], else the kit's): the
// parent's subsession link carrying spawnID, written before the child
// has a session, and a context naming the child's session,
// agentsession.SpawnedSessionID(parent, spawnID). spawnID is the host's
// to choose, agentsession.NewSpawnID, and one the session already
// carries is refused with agentsession.ErrSpawnIDRepeated.
//
// Call it on the kit the child's agent is built from, whose parts its
// requests are then recorded with ([Kit.PartsFor]). The
// child's agent is prompted with the context returned and observed
// with [Kit.AttachChild], so its run is written to its own session,
// whose header names the parent and the spawn: the foreground session's
// export embeds its steps, and agentsession.DelegatedWork counts it. The
// context carries the recorder, the child's session ID for the memory
// journal, and a grant scope of the child's own, linked to the
// conversation's for [Kit.RevokeSkillGrants], as a child [WithChildAgent]
// runs has, with an engine or without: each child is a conversation of the
// kit, with its own fold, held instructions and loaded tools. A kit without
// an engine ends no grant: what another's engine was granted under the
// child's scope ([Kit.GrantScope] of the context) is ended by whoever
// started the child, with [agentpolicy.Engine.RevokeScope] on that engine.
// A later pass continues the child
// with [Kit.ContinueChild]. The kit that calls it may be another than
// the one the conversation's agent runs under, a pass's kit built
// [WithRecorder] the conversation's recorder.
//
// Prompt the child's agent itself with that context, never through
// [Kit.Control]: [Control.RunContext] puts the kit's recorder and its
// session on every run, so a pass kit built [WithRecorder] the
// conversation's recorder would journal the pass's memory writes under
// the conversation's session, while the grant scope stays the child's.
// The same holds for the context [Kit.ContinueChild] returns.
func (k *Kit) StartChild(ctx context.Context, spawnID string) (context.Context, error) {
	rec := k.recorderFor(ctx)
	if rec == nil {
		return ctx, ErrNoChildRecorder
	}
	cctx, err := rec.StartChild(ctx, spawnID)
	if err != nil {
		return ctx, fmt.Errorf("agentkit: starting child %s: %w", spawnID, err)
	}
	cctx = k.childRun(ctx, ContextWithRecorder(cctx, rec), rec, spawnID, false)
	k.scopes.start(k.GrantScope(cctx))
	return cctx, nil
}

// ContinueChild gives the context for a child [Kit.StartChild] started,
// whose link the conversation's path holds, with
// [session.Recorder.ContinueChild]: a pass after a restart, or each pass
// with a new agent, continues the child's session at its leaf, the
// child's call IDs reserved. It writes nothing. A spawn ID the path does
// not link is refused with session.ErrNoSpawn, and no recorder with
// [ErrNoChildRecorder].
func (k *Kit) ContinueChild(ctx context.Context, spawnID string) (context.Context, error) {
	rec := k.recorderFor(ctx)
	if rec == nil {
		return ctx, ErrNoChildRecorder
	}
	cctx, err := rec.ContinueChild(ctx, spawnID)
	if err != nil {
		return ctx, fmt.Errorf("agentkit: continuing child %s: %w", spawnID, err)
	}
	cctx = k.childRun(ctx, ContextWithRecorder(cctx, rec), rec, spawnID, false)
	k.scopes.start(k.GrantScope(cctx))
	return cctx, nil
}

// AttachChild subscribes the recorder of each run's context to a, the
// agent of a child [Kit.StartChild] or [Kit.ContinueChild] gave a
// context for, as [WithChildAgent] observes a child it runs:
// [session.Recorder.Observe] files the run in the child's session. It
// returns the unsubscribe. Not [Kit.Attach], which writes a's runs into
// the kit's own session, and a is not driven through [Kit.Control],
// whose runs are the kit's session's: prompt a with the context
// returned, as [Kit.StartChild] says.
func (k *Kit) AttachChild(a *agentturn.Agent) func() {
	return a.Subscribe(func(ctx context.Context, ev agentturn.Event) error {
		k.observeChild(ctx, ev)
		return nil
	})
}

// noConversation is the grant scope of runs the kit records nowhere and
// that name no session.
const noConversation = "agentkit:no-session"

// conversationOf is the conversation of a run recorded by rec, or by no
// recorder when it is nil, that names the session sid, or none when it
// is empty; see [Kit.GrantScope].
func (k *Kit) conversationOf(rec *session.Recorder, sid string) string {
	if rec != nil {
		return rec.SessionID()
	}
	if sid != "" && (k.rec == nil || k.ownRec && sid != k.rec.SessionID()) {
		return sid
	}
	if k.rec != nil {
		return k.rec.SessionID()
	}
	return noConversation
}

// presentRecorded is the kit's PresentRequest, and the one
// [WithChildAgent] gives a child: the [session.Recorder.PresentRequest]
// of the recorder the run on ctx records into, [Kit.recorderFor]'s,
// which takes the writer from the run on ctx, so it is the
// conversation's, or a child's own session's, presentations that are
// handed back. A run no recorder writes hands back none.
func (k *Kit) presentRecorded(ctx context.Context, req *openresponses.Request) {
	if rec := k.recorderFor(ctx); rec != nil {
		rec.PresentRequest(ctx, req)
	}
}

// recorderFor is the recorder a run on ctx records into: the one on the
// context, or the kit's own, or nil.
func (k *Kit) recorderFor(ctx context.Context) *session.Recorder {
	if rec := RecorderFromContext(ctx); rec != nil {
		return rec
	}
	return k.rec
}

// holdsFromVerdicts gives each deferred call of pending whose decision
// says neither that the engine held it nor what part of it the policy
// asked about the Held and Subject of the latest [agentpolicy.VerdictNS]
// entry for the call on the session's path, the kit's own record of the
// verdict. agentturn/session reads both back from the hold decision
// since v0.0.23; a hold recorded before then has neither, and without
// them [Control.Permissions] would list a held call as a question and
// the release would leave it unanswered. ok reports whether any call
// changed; the decisions changed are copies.
func holdsFromVerdicts(s *agentsession.Session, pending []agentturn.PendingCall) ([]agentturn.PendingCall, bool) {
	want := map[string]bool{}
	for _, p := range pending {
		if d := p.Decision; p.Call != nil && d != nil && d.Action == agentturn.Defer && !d.Held && d.Subject == "" {
			want[p.Call.CallID] = true
		}
	}
	if len(want) == 0 {
		return pending, false
	}
	type verdict struct {
		CallID  string `json:"call_id"`
		Action  string `json:"action"`
		Held    bool   `json:"held"`
		Subject string `json:"subject"`
	}
	latest := map[string]verdict{}
	for _, e := range s.Path(s.Leaf()) {
		c, ok := e.(*agentsession.CustomEntry)
		if !ok || c.NS != agentpolicy.VerdictNS {
			continue
		}
		var v verdict
		if json.Unmarshal(c.Data, &v) != nil || !want[v.CallID] || v.Action != "defer" {
			continue
		}
		latest[v.CallID] = v
	}
	out := append([]agentturn.PendingCall(nil), pending...)
	changed := false
	for i, p := range out {
		v, ok := latest[callIDOf(p)]
		if !ok || !want[v.CallID] || (!v.Held && v.Subject == "") {
			continue
		}
		d := *p.Decision
		d.Held, d.Subject = v.Held, v.Subject
		out[i].Decision, changed = &d, true
	}
	return out, changed
}

// runOfPending is the run that left the calls pending, read from the
// session's path: the last run end there, when it lists every one of
// them as pending. It is "" when no run end does, as for a session cut
// before its run ended.
func runOfPending(s *agentsession.Session, pending []agentturn.PendingCall) string {
	var last *agentsession.RunEntry
	for _, e := range s.Path(s.Leaf()) {
		if r, ok := e.(*agentsession.RunEntry); ok && r.IsEnd() {
			last = r
		}
	}
	if last == nil {
		return ""
	}
	for _, p := range pending {
		if p.Call == nil || !slices.Contains(last.Pending, p.Call.CallID) {
			return ""
		}
	}
	return last.RunID
}

func callIDOf(p agentturn.PendingCall) string {
	if p.Call == nil {
		return ""
	}
	return p.Call.CallID
}

// observeVerdicts is the observer the kit gives the engine it builds
// and the guard chain: it writes each verdict to the run's session, when
// there is one, [Kit.recorderFor], under [agentpolicy.VerdictNS], and
// hands it to the product's observer. A guard's bare allow is not written, as a hook's
// allow with no reason is not: guards run on every part and every
// message, and their silence would outweigh the run.
//
// An observer cannot fail the decision it observes, so a write that
// fails is kept under the run on ctx, and the kit's next hook in that
// run, [Kit.failOnLostVerdict], fails the run with it, as a write of the
// recorder's own fails the run: the session would otherwise say nothing
// of a decision the run went on under, and a restart regrants skill
// grants from these verdicts. A write that fails in the last hook a
// run calls, an output guard's verdict on the final answer or a stop
// hook's, has no later hook in that run and is lost. One made under a
// call that returns the error, [Kit.RevokeSkillGrants], goes to that
// call, and one that fails outside any run otherwise, a product's rule
// change between runs, is kept for its session and fails the next run
// recorded there, [Kit.loseVerdict].
// When the engine had deferred the call whose hook fails the run, it
// keeps what it held of the run until [agentpolicy.Engine.Forget].
func (k *Kit) observeVerdicts(s *settings, guards bool) func(context.Context, agentpolicy.Verdict) {
	product := s.verdicts
	k.recordsVerdicts = true
	return func(ctx context.Context, v agentpolicy.Verdict) {
		if replaying(ctx) {
			return
		}
		if rec := k.recorderFor(ctx); rec != nil && (!guards || v.Action != agentturn.Allow || v.Reason != "") {
			ns, data := v.Record()
			if _, err := rec.Annotate(ctx, ns, json.RawMessage(data)); err != nil {
				k.loseVerdict(ctx, rec, v, err)
			}
		}
		if product != nil {
			product(ctx, v)
		}
	}
}

// verdictSink collects the verdict writes a call that returns their
// error lost, [Kit.RevokeSkillGrants]: it rides on the call's context,
// which the engine hands its observers with a change's verdicts on
// whichever goroutine reports them, and is closed when the call
// returns, after which a write lost under it is kept between runs.
type verdictSink struct {
	mu     sync.Mutex
	err    error
	closed bool
}

type verdictSinkKey struct{}

// keep keeps err, the first one only, unless the sink is closed, and
// reports whether it did.
func (s *verdictSink) keep(err error) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	if s.err == nil {
		s.err = err
	}
	return true
}

// close closes the sink and returns what it kept.
func (s *verdictSink) close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	return s.err
}

// loseVerdict keeps the failed write of v to rec: for the call on ctx
// that returns it, [verdictSink], while that call has not returned; else
// for the run on ctx, the first one only, for failOnLostVerdict; else,
// outside any run, for the session rec writes, the first one only, which
// the next run recorded there or the next RevokeSkillGrants returns.
func (k *Kit) loseVerdict(ctx context.Context, rec *session.Recorder, v agentpolicy.Verdict, err error) {
	err = fmt.Errorf("agentkit: recording the policy verdict on %s: %w", verdictSubject(v), err)
	if sink, ok := ctx.Value(verdictSinkKey{}).(*verdictSink); ok && sink.keep(err) {
		return
	}
	run := agentturn.RunIDFromContext(ctx)
	k.mu.Lock()
	defer k.mu.Unlock()
	if run != "" {
		if _, ok := k.lostVerdicts.get(run); !ok {
			k.lostVerdicts.put(run, err)
		}
		return
	}
	if _, ok := k.betweenRuns.get(rec.SessionID()); !ok {
		k.betweenRuns.put(rec.SessionID(), err)
	}
}

// verdictSubject names what v is about, for a lost write's error: the
// subject it decided, or the rule change it records.
func verdictSubject(v agentpolicy.Verdict) string {
	switch {
	case v.Subject != "":
		return v.Subject
	case v.Grant != "" && v.Source != "":
		return string(v.Grant) + " of " + v.Source
	case v.Grant != "":
		return string(v.Grant) + " under " + v.Scope
	case v.Tool != "":
		return v.Tool
	}
	return v.Reason
}

// failOnLostVerdict returns the verdict write the run on ctx lost, once,
// so the hook that calls it fails the run, and else the one the session
// the run records into lost between runs, unless the run is a child's
// recorded in a session of its own. The kit calls it after its
// engine decides a call, which reports the call's verdict before it
// returns, and after the guards and the instructions in BeforeModelCall,
// which find what a guard's check and a skill read's grant lost.
func (k *Kit) failOnLostVerdict(ctx context.Context, run string) error {
	if run == "" {
		run = agentturn.RunIDFromContext(ctx)
	}
	if run == "" {
		return nil
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if err, ok := k.lostVerdicts.get(run); ok {
		k.lostVerdicts.delete(run)
		return err
	}
	if rec := k.recorderFor(ctx); rec != nil {
		sid := rec.SessionID()
		if own := session.SessionIDFromContext(ctx); own == "" || own == sid {
			if err, ok := k.betweenRuns.get(sid); ok {
				k.betweenRuns.delete(sid)
				return err
			}
		}
	}
	return nil
}

// lostBetweenRuns returns, once, the verdict write the session the
// recorder on ctx writes lost between runs.
func (k *Kit) lostBetweenRuns(ctx context.Context) error {
	rec := k.recorderFor(ctx)
	if rec == nil {
		return nil
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	err, ok := k.betweenRuns.get(rec.SessionID())
	if ok {
		k.betweenRuns.delete(rec.SessionID())
	}
	return err
}

// keepSaveBase is the BeforeToolCall hook the kit puts first whenever
// memory is configured: for a memory write, one of [memoryWrites],
// decided in a run that rendered, it keeps that run's render, the
// manifest and whether the budget dropped the block, under the call.
// Whoever then holds the call, the kit's engine, one the product built,
// or a hook of the product's, the render is kept for the Resume that
// runs it: a save's base. A Resume decides a call again before any
// render, and that decision keeps nothing, so the render the held call
// was decided under stands.
//
// When that render dropped the block, it blocks the call, so the chain
// ends here and no engine or hook after it asks anyone: the model was
// shown no block, so no answer could let the write through, and a
// person asked about it would be asked a question with no answer
// (agentmemory RFC 0001 §6.8). Otherwise it decides nothing. A call
// decided before the block was dropped is refused when it runs,
// [Kit.writeAsRendered].
func (k *Kit) keepSaveBase(ctx context.Context, info agentturn.ToolCallInfo) (*agentturn.ToolDecision, error) {
	if info.Call == nil || !memoryWrites[info.Call.Name] || info.Call.CallID == "" {
		return nil, nil
	}
	run := info.RunID
	if run == "" {
		run = agentturn.RunIDFromContext(ctx)
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	r, ok := k.rendered.get(run)
	if !ok {
		return nil, nil
	}
	// agentmemory's own rule for the decision: a writer's call under a
	// manifest that records the block left out ([memoryPart] records a
	// drop as agentmemory.Manifest.LeaveOut).
	if err := agentmemory.CheckWrite(r.man, info.Call.Name); err != nil {
		return &agentturn.ToolDecision{Action: agentturn.Block, Reason: err.Error(), By: agentsession.ByPolicy}, nil
	}
	k.saveBase.put(saveKey(ctx, info.Call.CallID), r)
	return nil, nil
}

// saveKey keys a memory_save call's base by the session on the context
// and the call's ID. A call ID names one call in one conversation only:
// two conversations a kit serves, whose provider numbers its calls, both
// have a call_0, and each run of a conversation served under a recorder
// of its own carries that session's ID.
func saveKey(ctx context.Context, callID string) string {
	return session.SessionIDFromContext(ctx) + "\x00" + callID
}

// revokeOnUserMessage is the BeforeTurn hook WithSkillGrantScope
// installs: on any turn that opens under a user message later than the
// one a grant was made under, or whose new input holds a message from
// the user, it revokes every grant a skill's read made in the turn's
// conversation, [Kit.GrantScope], and those of the child agents run
// under it, so a grant lasts until the next message, however that
// message arrived and whichever agent's run delivered it. A message in
// another conversation the kit serves ends nothing of this one's.
//
// Each turn it keeps the transcript's user-message mark for the run,
// [userMark], which is what a grant made during the turn is bound to,
// [skillGrants.grant]. A grant is stale once the transcript holds more
// user messages than its mark counted, or its last user message is not
// the one the mark digested: the user's next message, wherever it sits.
// A handoff to another kit's agent takes the message in that agent's
// run, and the kit's first turn after the handback opens on the
// transfer's output rather than on the message, which the tail test
// alone passed over. A compaction ends nothing by itself, in the run,
// where the turn's transcript keeps the message the fold summarised, or
// across a restart, where the replayed grant is bound to the transcript
// the agent is seeded with and the fold's summary stands in for it.
//
// TurnStartInfo does not say what the turn's new input is, so the other
// test is the transcript's tail. A prompt puts the user's message last,
// or followed by a developer or system note sent with it; a follow-up
// appends one after the run's answer and the run goes on; a steer
// appends one between turns, after the batch's outputs. A Resume's first
// turn has the answered calls' outputs last, and every other turn the
// model's own output, so an approval and the task it continues keep the
// grant. It still catches a message the mark cannot: a grant made in no
// run, which is bound to nothing.
//
// When the revocation ended a grant in force, the turn is given a
// developer note naming the skills and their rules and saying that a
// read of the skill restores them, and the kit refuses a call only
// those grants allowed with the same word, [Kit.refuseEndedGrant]. A
// model that has the skill's text in its transcript from the message
// before goes straight to the tool, and without either its call is
// refused as an ordinary ask with no word of the grant that ended. The
// refusal is a hook inside the engine the kit built, so there is none
// under WithEngine.
func (k *Kit) revokeOnUserMessage(ctx context.Context, info agentturn.TurnStartInfo) (openresponses.Items, error) {
	mark, marked := userMarkOf(info.Transcript)
	run := info.RunID
	if run == "" {
		run = agentturn.RunIDFromContext(ctx)
	}
	if run != "" && marked {
		k.mu.Lock()
		k.turnMarks.put(run, mark)
		k.mu.Unlock()
	}
	if !newUserMessage(info.Transcript) && !(marked && k.grants.stale(ctx, mark)) {
		return nil, nil
	}
	_, ended := k.grants.revokeLive(ctx, false)
	// The child agents of the conversation are over with its message.
	k.endChildren(ctx)
	if len(ended) > 0 {
		k.grants.keepEnded(k.grants.scope(ctx), ended)
		return openresponses.Items{openresponses.DeveloperText(grantsEndedNote(ended))}, nil
	}
	return nil, nil
}

// userMark is the user message a transcript is under: how many user
// messages it holds and a digest of the last one, its role and the JSON
// of its content. A skill grant is bound to the mark of the turn it was
// made in, and is stale once a transcript's count is higher or its last
// message another: the user has sent a message since. A lower count with
// the same last message is a compaction, which ends nothing.
type userMark struct {
	n      int
	digest string
}

// stale reports whether now is under a user message later than m.
func (m userMark) stale(now userMark) bool {
	return now.n > m.n || now.digest != m.digest
}

// endsScope reports whether item is input that ends a skill grant scope:
// a user-role message, or what a harness delivers in no person's name, a
// task's late output (a function_call_output marked late), an event item
// or an event gap item. The last three reached the loop as user messages
// before agentturn v0.0.56 and ended a scope then; they are separate
// items now, and still end it, so an approval given until the next
// message does not outlive a run that background work or an untrusted
// event started with no person present. An interim output, the call's
// own answer, and an ordinary call output do not. Records that hold the
// late result as a user message end it as a message does. Hidden items
// count as what they hide. The live count, the tail test and the replay
// all ask this, so they agree.
func endsScope(item openresponses.Item) bool {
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

// scopeDigest is the digest userMark keeps of the last scope-ending
// item: its role and content for a message, the item's JSON for the
// rest.
func scopeDigest(item openresponses.Item) string {
	item, _ = agentturn.Unhide(item)
	var prefix string
	var content []byte
	var err error
	if m, ok := item.(*openresponses.Message); ok {
		prefix = string(m.Role) + "\x00"
		if content, err = json.Marshal(m.Content); err != nil {
			content = []byte(m.Text())
		}
	} else {
		prefix = "item\x00"
		if content, err = json.Marshal(item); err != nil {
			content = []byte(item.ItemType())
		}
	}
	sum := sha256.Sum256(append([]byte(prefix), content...))
	return hex.EncodeToString(sum[:])
}

// userMarkOf is the mark of items, hidden or not, and false when they
// hold no input that ends a scope ([endsScope]).
func userMarkOf(items openresponses.Items) (userMark, bool) {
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
	mark.digest = scopeDigest(last)
	return mark, true
}

// seededMark is the mark of the transcript an agent resumed from sess
// is seeded with, session.Transcript, the items Kit.AgentOptions hands
// agentturn.New: a fold's summary stands in there for the messages it
// folded, as it does in the agent. opts are the read options of the
// recorder that writes sess, whose blob reader resolves a sidecar
// session's media: without it a sidecar session cannot be read. False
// when the session has none or cannot be read, and the replayed grant
// is then bound to nothing.
func seededMark(sess *agentsession.Session, opts ...session.ReadOption) (userMark, bool) {
	items, err := session.Transcript(sess, opts...)
	if err != nil {
		return userMark{}, false
	}
	return userMarkOf(items)
}

// refuseEndedGrant is the first hook the kit folds into the engine it
// builds under WithSkillGrantScope, [skillGrants.blockEnded]. The grants
// are built after the engine, so it reads them when called.
func (k *Kit) refuseEndedGrant(ctx context.Context, info agentturn.ToolCallInfo) (*agentturn.ToolDecision, error) {
	if k.grants == nil {
		return nil, nil
	}
	return k.grants.blockEnded(ctx, info)
}

// markKey carries, on the context of a replay's grant, the mark of the
// path the grant is replayed from.
type markKey struct{}

// parentMarkKey carries, on the context of a child agent's run, the mark
// of its parent's turn, for the kit that made the child's context: a
// child that is itself another kit has marks of its own.
type parentMarkKey struct{ k *Kit }

// markFor is the user-message mark a grant made under ctx is bound to:
// the one a replay put on the context, else the mark of the last turn of
// the run on the context, else none.
func (k *Kit) markFor(ctx context.Context) (userMark, bool) {
	if m, ok := ctx.Value(markKey{}).(userMark); ok {
		return m, true
	}
	// A child agent's grants are bound to the message its parent's turn
	// was under, this kit's, which the child's own run knows nothing of.
	if m, ok := ctx.Value(parentMarkKey{k}).(userMark); ok {
		return m, true
	}
	run := agentturn.RunIDFromContext(ctx)
	if run == "" {
		return userMark{}, false
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.turnMarks.get(run)
}

// grantsEndedNote is the developer note the scope gives the model when a
// user message ends skill grants in force.
func grantsEndedNote(ended []liveGrant) string {
	var b strings.Builder
	b.WriteString("The tools these skills granted ended with new input (the user's message, a background result or an event): ")
	for i, lg := range ended {
		if i > 0 {
			b.WriteString("; ")
		}
		b.WriteString(lg.skill + " (")
		for j, r := range lg.rules {
			if j > 0 {
				b.WriteString(" ")
			}
			b.WriteString(r.String())
		}
		b.WriteString(")")
	}
	b.WriteString(". A call they allowed now needs approval. To use them without it, read the skill again with the " + agentskill.ToolName + " tool, even if its instructions are already above.")
	return b.String()
}

// newUserMessage reports whether the tail of tr, the items after the
// last one the model or a tool produced, holds input that ends a scope,
// [endsScope]: a message from the user, a late output, an event or an
// event gap, hidden or not. A late output is itself the new input, so it
// counts at the tail though it is a call's output; an interim output and
// an ordinary one, like what the model or a tool produces, end the tail:
// an assistant message, a function call, a reasoning item, a call's
// output. Everything else is passed over, since a product may send it
// beside the user's message or deliver it after a steer: a developer or
// system message, an item reference, a compaction, an item type this
// version does not know.
//
// An output delivered after a steer reads as a Resume's and ends the
// tail, so the steer before it is not found here; the mark the grant is
// bound to catches it, since the steer is one more user message.
func newUserMessage(tr agentturn.Transcript) bool {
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

// memoryShare is what is left of the budget for the memory block this
// turn: the budget less every other part of base and the separator each
// of them costs. The other parts change after New only by a ReloadSkills
// or a WithPart render, so this is the same number every turn otherwise,
// and nothing when the caller's budget is zero, in which case there is
// no bound and the layer keeps its own.
// mcpShare is what is left of the budget for the MCP servers'
// instructions this turn: the budget less every part but memory's and
// theirs, and a separator each, so the servers are charged ahead of the
// memory block, as at New.
func mcpShare(budget int64, base []Part) int64 {
	if budget <= 0 {
		return 0
	}
	var other int64
	for _, p := range base {
		if g := group(p.ID); g != PartMemory && g != PartMCP {
			other += int64(len(p.Text)) + int64(len(Separator))
		}
	}
	return share(budget, budget-other)
}

// offeredServers reports, by label, the servers whose tools the
// conversation on ctx is offered any of: through WithToolFilter and
// WithToolWrap, the duplicate check once the tool set is built, and the
// engine's offer filter under the conversation's grant scope, the pass
// Kit.Tools and the ToolProvider make, resource tools included under
// WithMCPResourceTools. Under WithToolSearch a held tool counts once the
// conversation has loaded it, since until then the model has its name
// and summary and not the tool.
func (k *Kit) offeredServers(ctx context.Context, servers []mcpServer) map[string]bool {
	var (
		tools   []agenttool.Tool
		origins []ToolOrigin
	)
	if k.tools != nil {
		tools, origins, _ = k.tools.resolveSources(ctx, k.tools.beforeProviders())
	} else {
		// At New, before the tool set: each server's tools alone,
		// through the product's filter and wrapper.
		for _, sv := range servers {
			list := sv.remote.Tools()
			if k.mcpResources {
				list = slices.Concat(list, sv.remote.ResourceTools())
			}
			for _, t := range list {
				if k.toolFilter != nil && !k.toolFilter(sv.label, t) {
					continue
				}
				if k.toolWrap != nil {
					if t = k.toolWrap(sv.label, t); t == nil {
						continue
					}
				}
				tools = append(tools, t)
				origins = append(origins, ToolOrigin{Name: t.Name(), Source: sv.label})
			}
		}
	}
	if k.search != nil {
		tools, origins = k.withoutUnloaded(ctx, tools, origins)
	}
	kept := map[string]bool{}
	if k.engine != nil {
		offered := k.engine.ToolProvider(func(context.Context) []agenttool.Tool { return tools })(agentpolicy.ContextWithGrantScope(ctx, k.GrantScope(ctx)))
		for _, t := range offered {
			kept[t.Name()] = true
		}
	}
	out := map[string]bool{}
	for _, o := range origins {
		if (k.engine == nil || kept[o.Name]) && k.definition.hasServer(o.Source) {
			out[o.Source] = true
		}
	}
	return out
}

// mcpServers is the servers the kit holds, New's, the deferred ones that
// run and then the added ones, and none once it has closed.
func (k *Kit) mcpServers() []mcpServer {
	if k.closed.Load() {
		return nil
	}
	k.mcpMu.Lock()
	defer k.mcpMu.Unlock()
	out := make([]mcpServer, 0, len(k.remotes)+len(k.deferredMCP)+len(k.added))
	for i, r := range k.remotes {
		out = append(out, mcpServer{label: k.remoteLabels[i], remote: r})
	}
	for _, dv := range k.deferredMCP {
		if r := dv.remote.Load(); r != nil {
			out = append(out, mcpServer{label: dv.label, remote: r})
		}
	}
	for _, a := range k.added {
		out = append(out, mcpServer(a))
	}
	return out
}

func memoryShare(budget int64, base []Part) int64 {
	if budget <= 0 {
		return 0
	}
	var other int64
	for _, p := range base {
		if group(p.ID) != PartMemory {
			other += int64(len(p.Text)) + int64(len(Separator))
		}
	}
	return share(budget, budget-other)
}

// insertByOrder puts a group of parts back at the position the order
// gives id, among the parts that are there.
func insertByOrder(parts []Part, id string, g []Part, order []string) []Part {
	rank := map[string]int{}
	for i, o := range order {
		rank[o] = i
	}
	at := len(parts)
	for i, existing := range parts {
		if rank[group(existing.ID)] > rank[id] {
			at = i
			break
		}
	}
	return append(parts[:at:at], append(append([]Part(nil), g...), parts[at:]...)...)
}

// Config is the assembled configuration. It is a plain
// [agentturn.Config]: every field a product could have set by hand,
// with the same values, by calling the same exported functions. It is
// pure and may be called once per run.
func (k *Kit) Config() agentturn.Config {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.cfg
}

// Parts are the instructions as named parts, in the order they were
// joined, as the last request was sent them: after the memory block
// was re-rendered and after the input guards ran over each part, so a
// part [guard.Redact] rewrote holds the rewritten text. Their texts
// joined with [Separator] are the instructions that request carried,
// and before the first request they are [agentturn.Config.Instructions],
// so they may be handed to [agentsession.ConfigFromRequestParts] as
// they are.
//
// A guard that rewrites the joined instructions in its pass over the
// whole request, or a product hook after the kit's, leaves the parts
// describing the text before it, and [Kit.PartsFor] then says so.
func (k *Kit) Parts() []Part {
	k.mu.Lock()
	defer k.mu.Unlock()
	out := make([]Part, len(k.parts))
	copy(out, k.parts)
	return out
}

// PartsFor returns the parts req's instructions are composed of and
// what the layers left out, or nil and nil when [Kit.Parts] do not join
// to req.Instructions: a request a hook after the kit's rewrote, one
// built from a render other than the last, or another agent's. Its
// signature is the one [session.WithInstructionsParts] takes, and a
// session the kit opens is given it, so the recorder's config entries
// carry instructions_parts and instructions_omitted. A recorder opened
// elsewhere, the one [WithRecorder] is given, takes it the same way:
//
//	var kit *agentkit.Kit
//	rec, _, err := session.Start(ctx, store, h,
//		session.WithInstructionsParts(func(ctx context.Context, req openresponses.Request) ([]agentsession.InstructionPart, []agentsession.OmittedPart) {
//			return kit.PartsFor(ctx, req)
//		}))
//	kit, err = agentkit.New(ctx, agentkit.WithRecorder(rec), ...)
//
// The recorder asks for every session it writes, a child run's among
// them. The kit whose agent runs is asked first, so one kit's PartsFor
// serves the runs of every kit that records into its recorder, one built
// while the session goes on among them: it is the kit whose
// [Kit.StartChild], [Kit.ContinueChild] or [Control.RunContext] made the
// run's context. A child whose config [Kit.ChildConfig] composed gets its
// own parts, for the text its run starts with and for each request's
// render; any other request whose instructions are not this kit's gets
// nil, so the child keeps the string unless [PartsFrom] names its kit
// too. The kit knows the last 8 renders its requests were sent, so
// concurrent runs off it are each recorded with their own. It is safe on
// a nil kit, which composes nothing.
func (k *Kit) PartsFor(ctx context.Context, req openresponses.Request) ([]agentsession.InstructionPart, []agentsession.OmittedPart) {
	if k == nil {
		return nil, nil
	}
	if run, ok := ctx.Value(runKitKey{}).(*Kit); ok && run != k {
		if parts, omitted := run.partsOf(ctx, req); parts != nil {
			return parts, omitted
		}
	}
	return k.partsOf(ctx, req)
}

// runKitKey is the context key of the kit whose agent a run is, which
// [Kit.childRun] and [Control.RunContext] put there.
type runKitKey struct{}

// partsOf is [Kit.PartsFor] over the kit's own compositions alone.
func (k *Kit) partsOf(ctx context.Context, req openresponses.Request) ([]agentsession.InstructionPart, []agentsession.OmittedPart) {
	k.mu.Lock()
	parts := k.parts
	var omissions [][]Omission
	at := slices.IndexFunc(k.sent, func(s sentRender) bool { return s.text == req.Instructions })
	switch {
	case agentsession.JoinInstructions(parts) == req.Instructions:
		omissions = [][]Omission{k.omitted, k.partOmitted, k.mcpOmitted, k.memOmitted}
	case at >= 0:
		parts, omissions = k.sent[at].parts, k.sent[at].omitted
	case k.firstFor(req.Instructions) != nil:
		// The configuration's own instructions, which the recorder
		// settles at a run's start before any hook has run, are New's
		// render as the guards left it. Never the layers' unguarded
		// render: that is text a guard kept from the model.
		parts = k.firstFor(req.Instructions)
		omissions = [][]Omission{k.omitted, k.firstPartOmitted, k.firstMCPOmitted, k.firstOmitted}
	default:
		// Instructions a conversation holds under a held Refresh, the
		// kit's own or a child's.
		if held, om := k.pinnedParts(ctx, req.Instructions); held != nil {
			parts, omissions = held, om
			break
		}
		// A child's, composed by ChildConfig: its config's text or its
		// last request's.
		var om []Omission
		if parts, om = k.childFor(req.Instructions); parts != nil {
			omissions = [][]Omission{om}
			break
		}
		// TeamConfig's own instructions, settled at a team agent's run
		// start as Config's are.
		if parts = k.teamFor(req.Instructions); parts == nil {
			k.mu.Unlock()
			return nil, nil
		}
		omissions = [][]Omission{k.omitted, k.firstPartOmitted, k.firstMCPOmitted, k.firstOmitted}
	}
	out := make([]Part, len(parts))
	copy(out, parts)
	// The omissions under the same lock, so they are the same render's.
	omitted := make([]agentsession.OmittedPart, 0)
	for _, list := range omissions {
		for _, o := range list {
			omitted = append(omitted, o.OmittedPart())
		}
	}
	k.mu.Unlock()
	return out, omitted
}

// PartsFrom returns a parts function for a recorder several kits share
// and whose runs name none ([Kit.PartsFor]), as the agents of a handoff:
// each kit is asked in turn, and the first whose [Kit.PartsFor] joins to
// the request answers. It is how one session records a handoff between
// two agents, or a parent and a child kit built under [WithRecorder],
// with each agent's instructions as its own parts.
//
// It takes the kits' variables, not the kits: the recorder is opened
// before the kits that record into it are built, so the kits do not
// exist when this is called. Each variable is read on every request,
// and one still nil is passed over.
func PartsFrom(kits ...**Kit) func(context.Context, openresponses.Request) ([]agentsession.InstructionPart, []agentsession.OmittedPart) {
	kits = append([]**Kit(nil), kits...)
	return func(ctx context.Context, req openresponses.Request) ([]agentsession.InstructionPart, []agentsession.OmittedPart) {
		for _, kp := range kits {
			if kp == nil {
				continue
			}
			if parts, omitted := (*kp).PartsFor(ctx, req); parts != nil {
				return parts, omitted
			}
		}
		return nil, nil
	}
}

// Omitted is everything the layers considered for the instructions and
// left out: the files the AGENTS.md budget dropped and the names a
// preferred file shadowed, the memory entries the last render did not
// fit, the skills that would not load and the ones the catalogue will
// not offer. One list, because a product wants one and a session's
// instructions_omitted is one.
func (k *Kit) Omitted() []Omission {
	k.mu.Lock()
	defer k.mu.Unlock()
	out := make([]Omission, 0, len(k.omitted)+len(k.partOmitted)+len(k.memOmitted))
	out = append(out, k.omitted...)
	out = append(out, k.partOmitted...)
	out = append(out, k.mcpOmitted...)
	return append(out, k.memOmitted...)
}

// OmittedParts is [Kit.Omitted] in the shape the session format
// records.
func (k *Kit) OmittedParts() []agentsession.OmittedPart {
	omitted := k.Omitted()
	out := make([]agentsession.OmittedPart, 0, len(omitted))
	for _, o := range omitted {
		out = append(out, o.OmittedPart())
	}
	return out
}

// remember keeps the union the provider returned. A call made in a run
// is kept for [Kit.LookupToolFor] under the run's ID alone: another
// conversation's run must not become what a run the kit has no union for
// reads. A call outside any run, New's among them, is the kit's own
// configuration, which [Kit.LookupTool] reads and LookupToolFor falls
// back to.
func (k *Kit) remember(ctx context.Context, tools []agenttool.Tool) {
	byName := make(map[string]agenttool.Tool, len(tools))
	for _, t := range tools {
		byName[t.Name()] = t
	}
	if run := agentturn.RunIDFromContext(ctx); run != "" {
		k.umu.Lock()
		k.runUnions.put(run, byName)
		k.umu.Unlock()
		return
	}
	k.union.Store(&byName)
}

// LookupToolFor returns the tool of the given name in the union the
// provider last offered the run whose context this is, before the
// policy's filter: the tool the loop runs for a call of that name in
// that run. It has the signature [agentpolicy.WithToolsFor] takes, and
// the engine [WithPolicy] builds is given it, so the batch hold reads a
// sibling's confinement, before the loop hands the engine that
// sibling's call, from the list its own run was offered, and
// [agentpolicy.Engine.Answers] finds the tool of a call cut off in a
// seeded transcript. A product that builds its own engine for
// [WithEngine] passes it the same way:
//
//	var kit *agentkit.Kit
//	engine, err := agentpolicy.Build(p, m, agentpolicy.WithToolsFor(func(ctx context.Context, name string) (agenttool.Tool, bool) {
//		return kit.LookupToolFor(ctx, name)
//	}))
//	kit, err = agentkit.New(ctx, agentkit.WithEngine(engine), ...)
//
// A context outside any run, or of a run the kit has no union for, the
// kit keeps the last 1024 runs', reads what [Kit.LookupTool] answers,
// the kit's own configuration, and never another run's list. It is safe
// on a nil kit, which has no tools.
func (k *Kit) LookupToolFor(ctx context.Context, name string) (agenttool.Tool, bool) {
	if k == nil {
		return nil, false
	}
	if run := agentturn.RunIDFromContext(ctx); run != "" {
		k.umu.Lock()
		m, ok := k.runUnions.get(run)
		k.umu.Unlock()
		if ok {
			t, found := m[name]
			return t, found
		}
	}
	return k.LookupTool(name)
}

// LookupTool returns the tool of the given name in the union the kit
// offers outside any run, before the policy's filter: its own
// configuration, as of New and of the last [Kit.Config] tools resolved
// with a context that names no run, which is where a server
// [Kit.AddMCP] connected shows. A run's own list is [Kit.LookupToolFor]'s,
// which is what the engine the kit builds reads, and what a product
// passes [agentpolicy.WithToolsFor] when it builds its own; LookupTool
// has the signature of [agentpolicy.WithTools], for a product whose runs
// all see one list, and it is the fallback for a context with no run or
// one the kit has no union for.
//
// It is safe on a nil kit, which has no tools.
func (k *Kit) LookupTool(name string) (agenttool.Tool, bool) {
	if k == nil {
		return nil, false
	}
	m := k.union.Load()
	if m == nil {
		return nil, false
	}
	t, ok := (*m)[name]
	return t, ok
}

// markHeld sets Deferred on each origin [WithToolSearch] holds back,
// and lists tool_search after the rest when any is held.
func (k *Kit) markHeld(out []ToolOrigin) []ToolOrigin {
	if k.search == nil {
		return out
	}
	byName := map[string]agenttool.Tool{}
	if k.tools != nil {
		tools, _, _ := k.tools.resolve(context.Background())
		for _, t := range tools {
			byName[t.Name()] = t
		}
	}
	bySource := map[string][]agenttool.Tool{}
	for _, o := range out {
		if t, ok := byName[o.Name]; ok {
			bySource[o.Source] = append(bySource[o.Source], t)
		}
	}
	decided := map[string]bool{}
	for src, tools := range bySource {
		decided[src] = k.deferTool(src, tools) || k.deferredByLabel(src)
	}
	held := false
	for i, o := range out {
		if _, ok := byName[o.Name]; ok && decided[o.Source] {
			out[i].Deferred, held = true, true
		}
	}
	if held || len(k.toolSearchServers(context.Background())) > 0 {
		out = append(out, ToolOrigin{Name: ToolSearchTool, Source: "WithToolSearch"})
	}
	return out
}

// Tools lists the tools the kit offers, after [WithToolFilter],
// [WithToolWrap] and the policy's offer filter, each with the source it
// came from. It is how a product names the tools a library
// made, the skill tool, the memory tools, an MCP server's, a child's,
// to a policy whose default asks, since the engine is built before the
// union exists:
//
//	var allow []agentpolicy.Rule
//	for _, t := range kit.Tools() {
//		if t.Source != "WithTools" {
//			allow = append(allow, agentpolicy.Rule{Tool: t.Name, Source: libraries})
//		}
//	}
//
// The kit does not allow them itself: whether a library's tool runs
// unasked is the product's decision. Each MCP server's tools, New's and
// those [Kit.AddMCP] connected until [Kit.RemoveMCP] removes them, are
// its list now, as the model is offered it each turn, through the same
// filter and duplicate check, so a tool a server adds or a restart
// brings is here and one it removed is not; after [Kit.Close] they are
// gone. Under [WithToolSearch] a tool held back is listed with
// Deferred set, since the model may load it, and tool_search, from the
// source "WithToolSearch", after the rest while any is held. A provider's list is fetched each turn too and is listed as it
// was at New, so a tool a [WithToolProvider] adds later is not here.
// memory_read is listed whenever [WithMemory] builds it, though with no
// index scope a request is offered it only while the block is dropped.
// The filter, the product's wrapper and the kit's own run on every
// listing, under context.Background, so a wrapper with side effects has
// them here too. A tool the engine takes off the offer, by a bare deny
// of the policy or of a set activated under the grant scope of the
// kit's own conversation, [Kit.GrantScope] of a context naming none, is
// not listed; a set a front activated under another conversation's
// scope does not change the listing.
func (k *Kit) Tools() []ToolOrigin {
	k.mcpMu.Lock()
	snapshot := append([]ToolOrigin(nil), k.origins...)
	k.mcpMu.Unlock()
	if k.tools == nil {
		return snapshot
	}
	// Every source up to the providers resolved now: the fixed ones as
	// at New, the servers' as they list now. A provider's tools come
	// after them and never shadow them, so its tools at New follow,
	// less a name a server has taken since.
	_, out, _ := k.tools.resolveSources(context.Background(), k.tools.beforeProviders())
	taken := make(map[string]bool, len(out))
	for _, o := range out {
		taken[o.Name] = true
	}
	for _, o := range snapshot {
		if k.tools.isProvider(o.Source) && !taken[o.Name] {
			out = append(out, o)
		}
	}
	out = k.markHeld(out)
	if k.engine == nil {
		return out
	}
	// The engine's offer reads names alone, so each listed name stands
	// in for its tool, under the scope a run on a bare context is
	// offered under.
	named := make([]agenttool.Tool, len(out))
	for i, o := range out {
		named[i] = offerName(o.Name)
	}
	ctx := context.Background()
	offered := k.engine.ToolProvider(func(context.Context) []agenttool.Tool { return named })(agentpolicy.ContextWithGrantScope(ctx, k.GrantScope(ctx)))
	kept := make(map[string]bool, len(offered))
	for _, t := range offered {
		kept[t.Name()] = true
	}
	return slices.DeleteFunc(out, func(o ToolOrigin) bool { return !kept[o.Name] })
}

// offerName is a tool by its name alone, for asking the engine's offer
// filter about a name [Kit.Tools] lists. It is never offered or run.
type offerName string

func (n offerName) Name() string              { return string(n) }
func (offerName) Description() string         { return "" }
func (offerName) Parameters() json.RawMessage { return nil }
func (n offerName) Execute(context.Context, agenttool.Call) (agenttool.Result, error) {
	return agenttool.Result{}, fmt.Errorf("agentkit: %s stands for a tool's name and runs nothing", string(n))
}

// RegrantSkills grants again, under [WithSkillGrants], what the skill
// reads on sess's path granted and nothing revoked, as [New] does for a
// session it resumes, under the grant scope of sess's conversation,
// [Kit.GrantScope], or under the scope ctx carries when the front names
// its conversations' scopes itself with
// [agentpolicy.ContextWithGrantScope]: the scope the conversation's runs
// decide under, so such a front passes the one its runs use. The
// replay reads the records made under any scope the session's path
// made grants under, its origin's on a fork's prefix among them, and
// grants into that one alone. It is for a front that resumes a conversation
// itself, with session.Resume under [ContextWithRecorder], so a call
// held before a restart is approved with the tools its task had. ctx
// carries that conversation's recorder, ContextWithRecorder, which is
// where the verdicts the regrant records go and where a later
// revocation of the grants is written; the kit's own recorder serves
// when it writes sess. When the kit records its engine's verdicts, that
// is under [WithPolicy], and neither writes sess, it returns
// [ErrSkillGrantRecorder] before it grants anything: the grants'
// verdicts and a later revocation would be recorded nowhere, and the
// next restart would find a session that says nothing about them. Under
// [WithEngine] the kit records no verdict, and a ctx without a recorder
// grants with none for the revocation. The grants are made silently and
// reported with [SkillGrant.Replayed] set; a read it will not grant
// again is reported too, with [ErrSkillGrantChanged] when the skill
// changed since the read and [ErrSkillGrantUnrecorded] when sess holds
// the read and no verdict of its grant, as a session a front recorded
// without ContextWithRecorder does. It does nothing without skill
// grants.
//
// sess is read as the recorder writing it reads it, with its
// [session.Recorder.ReadOptions], and then opts: a sidecar session's
// media is resolved through the recorder's blob reader, so the grants
// are bound to the last user message of the transcript an agent resumed
// from sess is seeded with. A caller that resumed sess without the
// recorder on ctx passes the read options it seeded its agent with,
// [session.WithBlobs] for a sidecar session; without a blob reader a
// sidecar session's transcript cannot be read, and the grants are then
// bound to no message, so under [WithSkillGrantScope] the next user
// message does not end them.
func (k *Kit) RegrantSkills(ctx context.Context, sess *agentsession.Session, opts ...session.ReadOption) error {
	if k.grants == nil || sess == nil {
		return nil
	}
	g := k.grants
	// The recorder that writes sess, where the grants' verdicts and a
	// later revocation go: the one on ctx, else the kit's own.
	rec := RecorderFromContext(ctx)
	if rec == nil || rec.SessionID() != sess.ID() {
		rec = nil
		switch {
		case k.rec != nil && k.rec.SessionID() == sess.ID():
			rec = k.rec
			ctx = ContextWithRecorder(ctx, rec)
		case g.observe != nil:
			return fmt.Errorf("%w: session %q: neither ctx nor the kit carries a recorder writing it, so the grants' verdicts and a later revocation would be recorded nowhere; put the conversation's recorder on ctx with ContextWithRecorder", ErrSkillGrantRecorder, sess.ID())
		}
	}
	// The conversation sess is, as a run recorded by rec or naming it is,
	// unless the front names its scope itself.
	ctx = agentpolicy.ContextWithGrantScope(ctx, k.resumeScope(ctx, rec, sess.ID()))
	var read []session.ReadOption
	if rec != nil {
		read = rec.ReadOptions()
	}
	g.gmu.Lock()
	defer g.gmu.Unlock()
	g.regrant(ctx, sess, g.scoped, append(read, opts...)...)
	return nil
}

// RevokeSkillGrants ends the conversation of ctx, [Kit.GrantScope], for
// the policy engine: it revokes every grant a skill's read made through
// [WithSkillGrants] in the conversation, and every rule set under the
// grant scopes of the child agents run under it, [WithChildAgent] and
// [Kit.StartChild], whether a read or a front made them and whether or
// not the kit has skill grants. It returns the number of rules the
// engine removed. A front calls it when a grant should end, the end of
// a run or of a conversation, and the end of a conversation is also when
// the kit may forget what it kept of its grants and its child scopes;
// [WithSkillGrantScope] revokes when each message arrives. Another
// conversation's grants stay. A skill read again is granted again. It is
// zero and does nothing without an engine.
//
// The error is a revocation's verdict the conversation's session would
// not record, the engine's or the kit's own for a skill's set that held
// no rule, joined with one its session lost between runs since, which
// may be no revocation's, a product's rule change, and is named as lost
// between runs before this revocation: a restart replays the session's
// journal, which then says a grant is still in force, or misses the
// change. The engine has revoked all the same. A verdict
// reported after it returns, as one is when it is called from inside
// the engine's observer, is kept for the conversation's next run, which
// fails on it, or the next RevokeSkillGrants.
func (k *Kit) RevokeSkillGrants(ctx context.Context) (int, error) {
	sink := &verdictSink{}
	ctx = context.WithValue(ctx, verdictSinkKey{}, sink)
	n := 0
	if k.grants != nil {
		n, _ = k.grants.revokeLive(ctx, true)
	}
	n += k.endChildren(ctx)
	err := sink.close()
	if lost := k.lostBetweenRuns(ctx); lost != nil {
		err = errors.Join(err, fmt.Errorf("agentkit: lost between runs before this revocation: %w", lost))
	}
	return n, err
}

// endChildren ends every rule set under the grant scopes of the child
// agents run under the grant scope of ctx, [Kit.childContext], and their
// own children's, and forgets their scopes: a child is one run of a
// conversation, nothing revokes its sets when it ends, and a scope no
// run reaches again would be a rule set the engine consults for every
// decision for as long as it lives. The scopes are those recorded as the
// conversation's children, so a front's set under one is ended too.
// Under skill grants it takes their lock as a revocation does, so a read
// that is granting in a child's scope is not half undone. It returns the
// number of rules the engine removed.
func (k *Kit) endChildren(ctx context.Context) int {
	scope := k.GrantScope(ctx)
	if k.grants != nil {
		k.grants.gmu.Lock()
		defer k.grants.gmu.Unlock()
	}
	children := k.scopes.take(scope)
	if k.grants != nil {
		k.grants.forget(children)
	}
	n := 0
	for _, child := range children {
		if k.engine == nil {
			break
		}
		n += k.engine.RevokeScope(agentpolicy.ContextWithGrantScope(ctx, child))
	}
	return n
}

// ownInstructions reports whether text is the instructions of a config
// the kit returned, [Kit.Config] or [Kit.TeamConfig], before or after a
// ReloadSkills. The caller holds mu.
func (k *Kit) ownInstructions(text string) bool {
	return k.firstFor(text) != nil || k.teamFor(text) != nil
}

// firstFor returns the guarded parts of the config whose instructions
// are text, the current one's or one before a ReloadSkills, or nil. The
// caller holds mu.
func (k *Kit) firstFor(text string) []Part {
	if agentsession.JoinInstructions(k.first) == text {
		return k.first
	}
	for _, f := range k.earlier {
		if agentsession.JoinInstructions(f) == text {
			return f
		}
	}
	return nil
}

// teamFor is firstFor for [Kit.TeamConfig], whose parts under
// [WithToolSearch] are Config's less [PartToolSearch]; nil without it. The
// caller holds mu.
func (k *Kit) teamFor(text string) []Part {
	if k.search == nil {
		return nil
	}
	for _, f := range append([][]Part{k.first}, k.earlier...) {
		t := withGroup(f, PartToolSearch, nil, k.order)
		if len(t) > 0 && agentsession.JoinInstructions(t) == text {
			return t
		}
	}
	return nil
}

// earlierConfigs bounds the configs before a ReloadSkills whose
// instructions the kit still recognises.
const earlierConfigs = 8

// ReloadSkills discovers the skills again, over the directories and
// sources [New] was given, and puts the catalogue it finds in place of
// the one in force: a skill written since, by the agent or anyone else,
// is listed and served, and one removed is not. It is for an agent that
// writes its own skills and uses one in the conversation it wrote it in.
//
// The skill tool serves the new catalogue from the next call, in every
// run of every config the kit returned, and answers its facts claim
// from the new catalogue from then on ([agenttool.Follow]). The reload
// is not serialised with the engine's decisions: a call whose claim was
// read before the reload and that runs after it is decided on the old
// catalogue's claim and served from the new one, so a host that reloads
// while calls are being decided reloads between runs, with
// [agentturn.Agent.WhileIdle], to keep the two together. The skills part of the
// instructions is the new catalogue's, and [Kit.Omitted] its omissions,
// from the next request, of the run in flight too, of a kit that renders
// its instructions each request: one with MCP servers' instructions on,
// the default, which a kit with a skill tool has a tool set for, or one
// with [WithMemory], a [WithPart] part, [WithSkillFilter], or
// [WithGuards] beside instructions to guard. A kit with none of them, under
// [WithoutMCPInstructions], sends them from the next run of an agent
// given the new [Kit.Config], with SetConfig between runs, since a
// config is a value and the loop sends its instructions as they are.
// Either way the recorder writes the new part as a config delta, and
// the provider's prefix cache misses from that part on.
//
// Grants already made stand, by the rules they were made with. A read
// after the reload grants by the new catalogue's rules, and a restart's
// replay passes over a read whose skill has changed since, reporting
// it with [ErrSkillGrantChanged]: the digest the replay compares covers
// the body the catalogue's tool serves, the skill's file list and each
// file's size, and the frontmatter, so an edit the reload picked up with
// no read after it, or a file the skill wrote into its own directory,
// ends the grant at the next restart. A read refused because the skill
// file is gone, renamed or no longer parses is reported with
// agentskill.ErrSkillChanged, and this is the call that answers it.
//
// It returns an error, and changes nothing, when discovery fails, when
// New found no skill source and so offers no skill tool, and when the
// new catalogue would take the instructions past [WithInstructionBudget]
// with the parts the kit cannot bound. It does nothing without skills.
func (k *Kit) ReloadSkills(ctx context.Context) error {
	if k.reload == nil {
		return nil
	}
	if k.Catalog() == nil {
		return errors.New("agentkit: ReloadSkills: New found no skill source, so the kit offers no skill tool; build a new kit")
	}
	cat, part, om, err := k.reload()
	if err != nil {
		return err
	}
	if cat == nil {
		// Every optional directory has gone: an empty catalogue, so the
		// tool lists no skill and the part is dropped.
		if cat, err = agentskill.Discover(); err != nil {
			return fmt.Errorf("agentkit: discovering skills: %w", err)
		}
		part = Part{ID: PartSkills, Source: SourceSkills}
	}
	tool := cat.Tool(k.skillToolOpts...)

	k.mu.Lock()
	base := withGroup(k.base, PartSkills, single(part), k.order)
	if k.budget > 0 {
		var fixed int64
		for i, p := range base {
			if group(p.ID) == PartMemory {
				continue
			}
			if i > 0 {
				fixed += int64(len(Separator))
			}
			fixed += int64(len(p.Text))
		}
		if fixed > k.budget {
			k.mu.Unlock()
			return fmt.Errorf("agentkit: ReloadSkills: the instruction budget of %d bytes is under the %d bytes the parts other than memory now take", k.budget, fixed)
		}
	}
	k.mu.Unlock()

	// The new part is guarded as New guarded the first render, with no
	// observer, outside the lock, since a guard may call a model.
	sentPart := single(part)
	if len(k.guards) > 0 && len(sentPart) > 0 {
		if sentPart, err = guardParts(ctx, guard.Chain{Guards: k.guards}, sentPart); err != nil {
			return fmt.Errorf("agentkit: an input guard refused the reloaded skills: %w", err)
		}
	}

	if k.grants != nil {
		defer k.grants.pruneEnded()
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	k.setCatalog(cat)
	k.skillTool = tool
	k.base = withGroup(k.base, PartSkills, single(part), k.order)
	k.parts = withGroup(k.parts, PartSkills, sentPart, k.order)
	first := withGroup(k.first, PartSkills, sentPart, k.order)
	if agentsession.JoinInstructions(first) != agentsession.JoinInstructions(k.first) {
		k.earlier = append([][]Part{k.first}, k.earlier...)
		if len(k.earlier) > earlierConfigs {
			k.earlier = k.earlier[:earlierConfigs]
		}
		k.first = first
	}
	k.cfg.Instructions = agentsession.JoinInstructions(k.first)
	k.omitted = append(slices.DeleteFunc(k.omitted, func(o Omission) bool { return o.Part == PartSkills }), om...)
	return nil
}

// Engine is the policy engine, or nil when no policy was configured. A
// front reads [agentpolicy.Engine.Deferred] and calls
// [agentpolicy.Engine.Release] through it. The kit has no run-end hook,
// so a front also calls [agentpolicy.Engine.Forget] with the run's ID
// for a run that ended with no pending call, as that method's doc asks:
// a nested call the hook deferred and the elicitor answered stays
// remembered otherwise.
func (k *Kit) Engine() *agentpolicy.Engine { return k.engine }

// Catalog is the skill catalogue, or nil when no skills were
// configured: the one [New] discovered, or the last [Kit.ReloadSkills]
// did.
func (k *Kit) Catalog() *agentskill.Catalog {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.catalog
}

// Recorder is the session recorder, or nil when no session was
// configured: the one the kit opened, or the one [WithRecorder] gave
// it. Attach one the kit opened to the agent with
// [session.Recorder.Attach], or use [Kit.Attach].
func (k *Kit) Recorder() *session.Recorder { return k.rec }

// Session is the session [New] started or resumed, or nil, as it is
// under [WithRecorder]. After a resume [Kit.AgentOptions] seeds an agent
// with it. When the store reports an append with Reopen
// ([agentsession.Result]) the session it held is replaced, and Session
// is from then on the one the store opened again: for the recorder's
// appends through the kit's [session.WithReopened], and for the leaf
// labels [Control.ContinueFrom] appends. A session.WithReopened in the
// opts of [WithSession] or [WithResumedSession] replaces the kit's, and
// Session then follows only the kit's own labels; the store's Open
// returns the current session either way.
func (k *Kit) Session() *agentsession.Session { return k.sess.Load() }

// Transcript is the conversation in force at the session's leaf,
// [session.Transcript]: its context's items with the ones the filter
// kept from the model put back where the loop held them, which is what
// an agent continuing it must be seeded with. It is empty for a new
// session [WithSession] started, the prefix up to the header's Base for
// a fork WithSession started, and empty for no session at all or under
// [WithRecorder]. [Kit.AgentOptions] carries it with the calls pending
// at the leaf, which an agent resuming a session needs as well. Like
// AgentOptions it is New's reading; [Kit.ReadAgentOptions] reads the
// session as it stands.
func (k *Kit) Transcript() agentturn.Transcript {
	return append(agentturn.Transcript(nil), k.seed...)
}

// AgentOptions are the options that seed an agent with the session at
// its leaf, [session.AgentOptions] read with the recorder's
// [session.Recorder.ReadOptions]: the transcript [Kit.Transcript]
// returns, the model each reasoning item on it came from, so a request
// to another model leaves the earlier model's reasoning out as a live
// agent does, and the calls pending there, so an approval after a
// restart runs a call again only when its tool says it may. The calls that
// wait on an answer are as the kit's engine reads them now
// ([agentpolicy.Engine.Reopen]), which New asks once its tools, servers and
// grants are in place: one asked about shows today's question, one the
// rules now deny waits as a held call, which the next Resume or Prompt
// refuses, and an approval runs the arguments this process decided on. A
// call the engine cannot read yet, its tool on a server not connected, is
// as the record has it, and [Control.Resume] reads it. That reading calls
// the hooks folded into the engine's decision, as deciding the call did;
// it runs nothing and writes nothing. The skill grants
// the task had are the engine's, and [New] made them again, under
// [WithSkillGrants], from the session's records. It is nil for no
// session and under [WithRecorder], whose owner seeds the agent, so a
// caller need not branch:
//
//	agent := agentturn.New(kit.Config(), kit.AgentOptions()...)
//
// They are read once, at New, for the first agent. An agent built
// later, after the conversation moved on, is seeded with
// [Kit.ReadAgentOptions], or moved with [Control.ContinueFrom]: one
// seeded with these would hold what the session left out since New, an
// item a quarantine took out of the conversation among them, and send it
// to the model again.
func (k *Kit) AgentOptions() []agentturn.Option {
	return append([]agentturn.Option(nil), k.seedOps...)
}

// ReadAgentOptions are [Kit.AgentOptions] read again, from the session
// as the store holds it now, [Kit.Session]: what an agent built after
// the conversation moved on is seeded with. AgentOptions is New's
// reading, for the first agent; a later agent seeded from it would hold
// what the session left out since, a quarantine among them, which the
// record's omit holds and New's reading does not, and would send it to
// the model again. It is nil for no session and under [WithRecorder],
// as AgentOptions is, and returns the error of a read that failed.
func (k *Kit) ReadAgentOptions(ctx context.Context) ([]agentturn.Option, error) {
	if k.rec == nil || !k.ownRec {
		return nil, nil
	}
	sess := k.Session()
	if sess == nil {
		return nil, nil
	}
	_, opts, pending, err := seedOf(ctx, sess, k.rec)
	if err != nil {
		return nil, err
	}
	return k.rereadPending(ctx, sess, opts, pending)
}

// rereadPending is opts, which seed an agent with the calls pending at
// sess's leaf, with those calls as the kit's engine reads them now,
// [agentpolicy.Engine.Reopen]: the rules may not be the ones they were
// deferred under, and what a claim rewrote their arguments to may hold in
// no process but the one that made it. They are read under the run that
// left them, in the conversation's grant scope, as [Control.Resume]
// releases them. It runs no call and writes nothing.
func (k *Kit) rereadPending(ctx context.Context, sess *agentsession.Session, opts []agentturn.Option, pending []agentturn.PendingCall) ([]agentturn.Option, error) {
	if k.engine == nil || len(pending) == 0 {
		return opts, nil
	}
	run := runOfPending(sess, pending)
	ctx = agentpolicy.ContextWithGrantScope(ctx, k.resumeScope(ctx, k.rec, ""))
	ctx = agentturn.ContextWithRunID(session.ContextWithSessionID(ContextWithRecorder(ctx, k.rec), k.rec.SessionID()), run)
	now, err := k.reopen(ctx, run, pending)
	if err != nil {
		return nil, err
	}
	return append(slices.Clip(opts), agentturn.WithPending(now)), nil
}

// reopen is pending, the calls that wait under run, as the engine reads
// them now, under ctx.
func (k *Kit) reopen(ctx context.Context, run string, pending []agentturn.PendingCall) ([]agentturn.PendingCall, error) {
	now, err := k.engine.Reopen(ctx, &agentturn.RunEnd{RunID: run, Reason: agentturn.ReasonInputRequired, Pending: k.withTools(ctx, pending)})
	if err != nil {
		return nil, fmt.Errorf("agentkit: reading the waiting calls again: %w", err)
	}
	for i := range now {
		now[i].Tool = pending[i].Tool
	}
	return now, nil
}

// releasedKey carries, on the context of a Resume whose answers
// [Control.Resume] has released, the mark beforeRelease takes for it: a child
// agent the resumed run starts has the context too, and is released itself.
type releasedKey struct{}

// beforeRelease is the Config.BeforeRelease of a kit with an engine. For a
// Resume that is not the Control's, a front's or a child agent's say, it is
// both phases of the release, the held calls answered and what ran settled
// with the engine. For a call accepted when asked in its own run it is the
// first alone, since the run goes on.
func (k *Kit) beforeRelease(ctx context.Context, end *agentturn.RunEnd, answers []agentturn.Answer) ([]agentturn.Answer, func(*agentturn.RunEnd), error) {
	// First, since a Resume's context may carry the ID of the run it resumes.
	if released, ok := ctx.Value(releasedKey{}).(*atomic.Bool); ok && released.CompareAndSwap(false, true) {
		return answers, nil, nil
	}
	if end.RunID != "" && agentturn.RunIDFromContext(ctx) == end.RunID {
		answers, err := k.engine.Release(agentpolicy.ContextWithGrantScope(ctx, k.GrantScope(ctx)), end, answers...)
		return answers, nil, err
	}
	answers, err := k.release(ctx, end, answers)
	if err != nil {
		return nil, nil, err
	}
	return answers, func(next *agentturn.RunEnd) { k.engine.Resumed(ctx, end, answers, next) }, nil
}

// release puts answers to the pending calls of end through the engine, on ctx
// as the engine decided those calls under it, and gives end their tools.
func (k *Kit) release(ctx context.Context, end *agentturn.RunEnd, answers []agentturn.Answer) ([]agentturn.Answer, error) {
	ctx = k.deciding(ctx, end.RunID)
	end.Pending = k.withTools(ctx, end.Pending)
	// An approved call the engine does not remember, its tool not there when
	// the session was resumed, is read first, so that it runs with the
	// arguments this process decides on and not the ones on the record.
	unread := &agentturn.RunEnd{RunID: end.RunID, Reason: end.Reason}
	for _, p := range end.Pending {
		if _, known := k.engine.Deferred(end.RunID, callIDOf(p)); !known && slices.ContainsFunc(answers, func(a agentturn.Answer) bool { return a.CallID == callIDOf(p) && a.Output == nil }) {
			unread.Pending = append(unread.Pending, p)
		}
	}
	if _, err := k.engine.Reopen(ctx, unread); err != nil {
		return nil, err
	}
	return k.engine.Release(ctx, end, answers...)
}

// deciding is ctx, a run context, as the engine decided the calls of run
// under it: in the conversation's grant scope, with the tools of that run.
func (k *Kit) deciding(ctx context.Context, run string) context.Context {
	return agentturn.ContextWithRunID(agentpolicy.ContextWithGrantScope(ctx, k.GrantScope(ctx)), run)
}

// withTools is pending with the tool of each call that names none, one
// read back from a record, from the kit's lookup: an engine the kit was
// given may have no lookup of its own ([agentpolicy.WithToolsFor]), and
// without the tool it cannot read the call.
func (k *Kit) withTools(ctx context.Context, pending []agentturn.PendingCall) []agentturn.PendingCall {
	out := slices.Clone(pending)
	for i, p := range out {
		if p.Call != nil && p.Tool == nil {
			out[i].Tool, _ = k.LookupToolFor(ctx, p.Call.Name)
		}
	}
	return out
}

// seedOf reads what an agent continuing sess is seeded with, as rec
// reads it: the transcript at the leaf and the options that carry it,
// with the reasoning models and the calls pending there, and those calls.
func seedOf(ctx context.Context, sess *agentsession.Session, rec *session.Recorder) (agentturn.Transcript, []agentturn.Option, []agentturn.PendingCall, error) {
	read := append(rec.ReadOptions(), session.WithContext(ctx))
	seed, err := session.Transcript(sess, read...)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("agentkit: reading the session's context: %w", err)
	}
	opts, err := session.AgentOptions(sess, read...)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("agentkit: reading the session's pending calls: %w", err)
	}
	// A hold recorded before agentturn/session v0.0.23 carries neither
	// held nor subject; the kit's verdict entry beside it does.
	pending, err := session.Pending(sess, read...)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("agentkit: reading the session's pending calls: %w", err)
	}
	if held, ok := holdsFromVerdicts(sess, pending); ok {
		pending = held
		opts = append(opts, agentturn.WithPending(held))
	}
	return seed, opts, pending, nil
}

// SessionID is the ID of the session, or "" when there is none.
func (k *Kit) SessionID() string {
	if k.rec == nil {
		return ""
	}
	return k.rec.SessionID()
}

// Attach subscribes the recorder to the agent and returns the
// unsubscribe. It returns a no-op when there is no session, so a caller
// need not branch on one, and under [WithRecorder], whose recorder its
// owner attaches: a second subscription would write every event twice.
//
// An agent continuing a conversation New did not open, on a kit with
// [WithDeferredMCP], calls Kit.ToolSearch().StartLoaded with that
// conversation's context before its run, so the servers its loaded tools
// are on are running.
func (k *Kit) Attach(a *agentturn.Agent) func() {
	if k.rec == nil || !k.ownRec {
		return func() {}
	}
	return k.rec.Attach(a)
}

// MemoryManifest is what the last render put in the memory block, of
// whichever run rendered last, and the hash a product compares to record
// the render only when it moved. The kit records it itself when a
// session is configured. A memory write is based on its own run's
// render, and on this only for a call made outside any run.
func (k *Kit) MemoryManifest() agentmemory.Manifest {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.manifest
}

// Close releases what [New] opened, joining the errors: every MCP
// client, those [Kit.AddMCP] connected and those New dialed but not one
// [WithMCPRemote] gave, closed
// together and each ending the calls in flight to its server with
// [mcpclient.ErrClosed], as agenttool v0.0.15's close does, so Close
// returns within a few seconds and not when the calls finish. The
// errors are joined in reverse order of connection. A dial
// [Kit.AddMCP] has in flight is cancelled, and that AddMCP returns an
// error. A deferred server's start in flight is ended, and Close waits a
// few seconds at most for it to give its server up; the servers that
// started are closed with the rest. The stores a caller passed in — the memory store, the session
// store — stay the caller's to sync, release and close, since the kit
// did not open them.
//
// A config handed out before Close keeps working and stops offering
// the closed servers' tools, so a run that outlives the kit is offered
// what it can still reach. Close is safe to call twice, and
// [Kit.Tools] answers while it closes.
func (k *Kit) Close() error {
	k.closed.Store(true)
	if k.cancelClose != nil {
		k.cancelClose()
	}
	k.mcpMu.Lock()
	added := k.added
	remotes := slices.DeleteFunc(k.remotes, func(r *mcpclient.Remote) bool { return slices.Contains(k.borrowed, r) })
	if k.memServed != nil && k.memServed.remote != nil {
		remotes = append(remotes, k.memServed.remote)
	}
	k.added, k.remotes, k.remoteLabels = nil, nil, nil
	// The deferred servers' are closed as New's are, ahead of them in the
	// list and so after them in the errors.
	for _, dv := range k.deferredMCP {
		if r := dv.remote.Swap(nil); r != nil {
			remotes = append(remotes, r)
		}
	}
	k.mcpMu.Unlock()

	// All at once, off the lock, so closing costs one server's few
	// seconds and not one per server. The errors keep a stable order, the
	// added servers' then New's, each latest first.
	errs := make([]error, len(added)+len(remotes))
	var wg sync.WaitGroup
	closeAt := func(i int, r *mcpclient.Remote) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = r.Close()
		}()
	}
	for i, a := range added {
		closeAt(len(added)-1-i, a.remote)
	}
	for i, r := range remotes {
		closeAt(len(added)+len(remotes)-1-i, r)
	}
	wg.Wait()
	k.awaitStarts()
	return errors.Join(errs...)
}
