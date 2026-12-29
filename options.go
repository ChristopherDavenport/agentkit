package agentkit

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"sync"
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
	childagent "github.com/ChristopherDavenport/agentturn/tools/agent"
	"github.com/ChristopherDavenport/openresponses"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// Option configures [New]. An option records a choice; every choice is
// applied in New, in the order the package documents rather than the
// order the options were given, so which option comes before which
// never changes the result.
//
// Repeating one option is a different matter, and the option says which
// it does. Most replace: a second [WithModel] or [WithInstructions]
// wins. The ones that accumulate keep the order they were given, and
// for the tool sources that order is load-bearing — [WithSkills]
// decides which of two skills of one name shadows the other, and
// [WithTools], [WithMCP] and [WithToolProvider] decide which side of a
// [Conflict] is kept.
type Option func(*settings)

// settings is every choice New was given, before any of it is acted on.
type settings struct {
	name        string
	description string

	model        agentturn.Model
	modelName    string
	request      openresponses.Request
	requestExtra map[string]any
	reasoning    openresponses.ReasoningConfig
	text         openresponses.TextConfig
	maxTurns     int
	// tasks, keepTasksOnAbort and frameLateResult are WithTasks',
	// WithKeepTasksOnAbort's and WithLateResultFrame's.
	tasks, keepTasksOnAbort bool
	frameLateResult         func(agentturn.LateResult) (openresponses.Item, error)
	// events, eventsOwn and frameEvent are WithEvents' and
	// WithEventFrame's; consent is the hook New builds for WithEvents.
	events      bool
	eventsOwn   []string
	consent     func(context.Context, agentturn.ConsentCall) string
	frameEvent  func(agentturn.DeliveredEvent) (openresponses.Item, error)
	retry       agentturn.Retry
	toolExec    agentturn.ExecutionMode
	maxParallel int

	instructions string
	// parts are WithPart's, in the order they were added.
	parts  []productPart
	budget int64
	order  []string
	// refresh is WithInstructionRefresh's, clock WithClock's.
	refresh Refresh
	clock   func() time.Time

	agentsMDPath string
	agentsMD     agentsmd.Options
	// agentsMDProject are the Extra files that are the project's.
	agentsMDProject []string
	agentsMDSet     bool

	skillSources []agentskill.Source
	// skillToolWith and skillToolWithout record the two options
	// separately, rather than as one flag and its value, so that asking
	// for the tool and withholding it is a contradiction New can refuse
	// instead of a silent last-one-wins.
	skillDirs        []skillDir
	skillToolWith    bool
	skillToolWithout bool
	skillToolOpt     []agentskill.ToolOption
	skillGrants      bool
	skillGrantScope  bool
	skillSource      func(*agentskill.Skill) agentpolicy.Source
	skillGrant       func(SkillGrant)
	skillFilter      func(context.Context, agentskill.Skill) bool

	memStore   agentmemory.Store
	memScopes  []agentmemory.Scope
	memRead    []agentmemory.Scope
	memArchive []agentmemory.Scope
	// memArchiveRead are the archive scopes a definition only reads.
	memArchiveRead []agentmemory.Scope
	memRender      []agentmemory.RenderOption
	memTools       []agentmemory.ToolOption
	memKeep        func(context.Context) bool
	// memFault is WithMemoryFault's function.
	memFault func(error)

	// search is WithSessionSearch, with its options.
	search     bool
	searchOpts []SearchOption

	tools      []agenttool.Tool
	deferTools []deferred
	mcp        []mcpDial
	mcpStderr  io.Writer
	// definition is WithDefinition's, nil without it, and missedTools the
	// tools it names that no source has offered so far.
	definition  *Definition
	missedTools func() []string
	// servers are the names of the host's MCP servers, for the definition.
	servers []string
	// mcpConnectFailure is WithMCPConnectFailure's function.
	mcpConnectFailure func(MCPConnectError) error
	// deferredMCP is WithDeferredMCP's servers.
	deferredMCP []DeferredMCP
	// mcpResources is WithMCPResourceTools.
	mcpResources bool
	// mcpTrusted is WithTrustedMCPInstructions' labels, and
	// mcpNoInstructions WithoutMCPInstructions.
	mcpTrusted        map[string]bool
	mcpNoInstructions bool
	conflict          func(Conflict)
	toolFilter        func(source string, t agenttool.Tool) bool
	toolWrap          func(source string, t agenttool.Tool) agenttool.Tool
	// toolSearch is WithToolSearch's: which tools the union holds back.
	toolSearch func(source string, tools []agenttool.Tool) bool

	engine      *agentpolicy.Engine
	policy      agentpolicy.Policy
	policySet   bool
	matchers    map[string]agentpolicy.ToolMatcher
	engineOpts  []agentpolicy.Option
	guards      []guard.Guard
	verdicts    func(context.Context, agentpolicy.Verdict)
	toolProvide []func(context.Context) []agenttool.Tool

	sessionStore  agentsession.Store
	sessionHeader agentsession.Header
	sessionID     string
	sessionResume bool
	sessionOpts   []session.Option
	sessionSet    bool
	recorder      *session.Recorder

	compactor    compact.Compactor
	compactModel openresponses.Streamer
	compactOpts  []compact.Option
	compactSet   bool
	// compactLocal records WithCompaction apart from compactSet, so a
	// compactor beside it, which folds another way under another budget,
	// is a contradiction New can refuse.
	compactLocal bool
	foldObserver func(context.Context, compact.Fold)

	beforeTurn      []func(context.Context, agentturn.TurnStartInfo) (openresponses.Items, error)
	beforeModelCall []func(context.Context, *openresponses.Request) error
	beforeToolCall  []func(context.Context, agentturn.ToolCallInfo) (*agentturn.ToolDecision, error)
	afterToolCall   []func(context.Context, agentturn.ToolResultInfo) (*agentturn.ToolOverride, error)
	presentRequest  []func(context.Context, *openresponses.Request)
	elicitor        agenttool.Elicitor
	elicitBy        string
	questionEvents  bool
	outputs         agenttool.Outputs
	outputGuard     []func(context.Context, agentturn.OutputInfo) (*openresponses.Message, error)
	shouldStop      []func(context.Context, agentturn.TurnInfo) (bool, error)
	transform       func(context.Context, agentturn.Transcript) (agentturn.Transcript, error)
	filter          func(agentturn.Transcript) agentturn.Transcript
}

// deferred is one tool source that cannot be built until the kit has
// built the rest of itself. kind and name make the label a [Conflict]
// blames: the option it came from, its position among the deferred
// sources, and, for a child agent, which agent.
type deferred struct {
	kind string
	name string
	fn   func(*Kit) ([]agenttool.Tool, error)
}

func (d deferred) label(i int) string {
	s := fmt.Sprintf("%s #%d", d.kind, i+1)
	if d.name != "" {
		s += " " + d.name
	}
	return s
}

// mcpDial is one MCP server to connect to, or, with a name, one that is
// connected already, [WithMCPRemote]'s.
type mcpDial struct {
	command   string
	transport sdk.Transport
	opts      []mcpclient.Option

	borrowed bool
	name     string
	remote   *mcpclient.Remote
}

// WithName sets [agentturn.Config.Name] and Description: how the agent
// names itself when it is composed as a tool, an MCP server or an agent
// card.
func WithName(name, description string) Option {
	return func(s *settings) { s.name, s.description = name, description }
}

// WithModel sets the model and the model name of every request. It is
// the one required option: [New] refuses a kit without a model, as the
// loop refuses a config without one.
func WithModel(m agentturn.Model, name string) Option {
	return func(s *settings) { s.model, s.modelName = m, name }
}

// WithRequest sets the base request every call is built from:
// tool_choice, parallel_tool_calls, max_output_tokens, temperature and
// the rest. The kit owns none of its members and copies it through.
func WithRequest(req openresponses.Request) Option {
	return func(s *settings) { s.request = req }
}

// WithRequestExtra sets members the request type does not name, merged
// over [WithRequest]'s own Extra on every call: a vendor's field, a
// preview flag, anything the endpoint takes and openresponses does not
// model.
func WithRequestExtra(extra map[string]any) Option {
	return func(s *settings) { s.requestExtra = extra }
}

// WithReasoning sets the reasoning effort and summary of every request,
// the summary request a [WithCompaction] fold sends among them.
func WithReasoning(r openresponses.ReasoningConfig) Option {
	return func(s *settings) { s.reasoning = r }
}

// WithText sets the output format and verbosity of every request.
func WithText(t openresponses.TextConfig) Option {
	return func(s *settings) { s.text = t }
}

// WithTasks has the agent take tasks: agentturn's Config.Tasks. A tool
// may then answer at once and go on as a task (agenttool.RunAsTask), and
// the agent delivers the task's end as the call's late result. With a
// session, a late result queued without a run is recorded before it is
// queued (Config.RedeliverLate, the recorder's Redeliver).
//
// Experimental: agenttool RFC 0002 is a draft, and this option may
// change in a minor version.
func WithTasks() Option {
	return func(s *settings) { s.tasks = true }
}

// WithKeepTasksOnAbort leaves the tasks a run started running when the
// run is aborted, agentturn's Config.KeepTasksOnAbort; by default an
// abort cancels them. It applies with WithTasks.
//
// Experimental, as WithTasks is.
func WithKeepTasksOnAbort() Option {
	return func(s *settings) { s.keepTasksOnAbort = true }
}

// WithLateResultFrame sets how a task's end is framed for the model,
// agentturn's Config.FrameLateResult. The agent keeps the floor whatever
// f returns: the call's callee trigger as source, and untrusted. It
// applies with WithTasks.
//
// Experimental, as WithTasks is.
func WithLateResultFrame(f func(agentturn.LateResult) (openresponses.Item, error)) Option {
	return func(s *settings) { s.frameLateResult = f }
}

// WithEvents has the agent take tool events: agentturn's Config.Events,
// so a tool can say that something happened without a call waiting for
// it, and Config.Consent, which decides whether a call's tasks' events
// may start runs (agenttool RFC 0002, Who may start runs). The consent
// is built from the policy engine's verdicts by [VerdictConsent] with
// own: a call a person approved has agenttool.ConsentPerson, a call
// allowed by a rule from a source named in own has
// agenttool.ConsentRule of that name, and any other call none. own
// names the sources that hold the user's own rules, never a project's
// or an extension's. The kit chains the observer ahead of the
// product's [WithVerdictObserver], so both see every verdict of the
// engine the kit builds; under [WithEngine] the kit sees none, so pass
// VerdictConsent's observer to that engine with agentpolicy.WithObserver
// and set Config.Consent by hand.
//
// Experimental: agenttool RFC 0002 is a draft, and this option may
// change in a minor version.
func WithEvents(own ...string) Option {
	return func(s *settings) {
		s.events = true
		s.eventsOwn = append(s.eventsOwn, own...)
	}
}

// WithEventFrame sets how an event, or a note that events were lost, is
// framed for the model, agentturn's Config.FrameEvent. The agent keeps
// the floor whatever f returns: the event's trigger as source, and
// untrusted. It applies with WithEvents.
//
// Experimental, as WithEvents is.
func WithEventFrame(f func(agentturn.DeliveredEvent) (openresponses.Item, error)) Option {
	return func(s *settings) { s.frameEvent = f }
}

// WithMaxTurns stops a run after n turns. Zero means no limit.
func WithMaxTurns(n int) Option {
	return func(s *settings) { s.maxTurns = n }
}

// WithRetry sends a failed model call again, under the policy r. The
// zero [agentturn.Retry], which is the default, retries nothing; the
// loop's own [agentturn.DefaultRetryable] and [agentturn.DefaultBackoff]
// apply to the members r leaves nil. Only an attempt that has not
// committed is retried, which is agentturn's rule and not the kit's.
func WithRetry(r agentturn.Retry) Option {
	return func(s *settings) { s.retry = r }
}

// WithToolExecution selects parallel batches, the default, or
// sequential ones. A tool that declares itself agenttool.Sequential
// runs alone whatever this says.
func WithToolExecution(mode agentturn.ExecutionMode) Option {
	return func(s *settings) { s.toolExec = mode }
}

// WithMaxParallelTools bounds a parallel batch to n calls at a time.
// Zero, the default, means agenttool.DefaultMaxParallel.
func WithMaxParallelTools(n int) Option {
	return func(s *settings) { s.maxParallel = n }
}

// WithInstructions sets the product's own prompt: the first
// instructions part, [PartProduct], the frame every other part refines.
func WithInstructions(text string) Option {
	return func(s *settings) { s.instructions = text }
}

// PartRender is one render of a part [WithPart] adds to the
// instructions.
type PartRender struct {
	// Text is the part's text. Empty leaves the part out of this
	// request, as an empty layer is left out.
	Text string
	// Trust is what the product knows of where the text came from,
	// agentsession's member, recorded on the part: a rule file a
	// repository holds is not text the product wrote. nil says nothing.
	Trust *agentsession.Trust
	// Omitted is what the product considered for the part and left
	// out, reported in [Kit.Omitted] and recorded as the session's
	// instructions_omitted. An omission's Part is the part's id when
	// left empty.
	Omitted []Omission
}

// productPart is a part [WithPart] adds.
type productPart struct {
	id, source string
	render     func(context.Context) (PartRender, error)
}

// WithPart adds a part of the product's own to the instructions, id
// naming it and source the layer that produced it, in the harness's
// terms (agentsession's well-known values where one fits, agentsmd for
// a rule file). render is called at New and for every request, so the
// part may change mid-session: a rule file loaded when the model opens
// a file, a /memory reload, a path-scoped rule. The kit then records
// the new text as that part in the session's next config delta, with
// the part's source and trust, and every other part stays a part. A
// BeforeModelCall that rewrites the instructions after the kit's, by
// [WithBeforeModelCall] or a product's own chain, still leaves the
// record one flattened string for that request, as it did before
// WithPart: the kit's parts no longer join to what was sent, so
// [Kit.PartsFor] gives none. A part that should change mid-session is
// a WithPart, not such a hook.
//
// The part is placed by [WithOrder], after the kit's own parts in
// [DefaultOrder] when no order is given, in the order the parts were
// added. It is charged to [WithInstructionBudget] as the product's
// prompt is, whole, since its text is the product's: the bounded layers
// share what is left, at New and at each request, and New fails when
// the first render leaves the budget short. A later render that grows
// past the budget is neither refused nor cut: the bounded layers shrink
// to nothing, the memory block is dropped, and the request is sent over
// the budget by what the part added. The input guards run over
// it as over every part, and [Kit.PartsFor] gives it with the rest. An
// id the kit composes ([PartProduct], [PartSkills], agentsmd.PartID,
// [PartMemoryUsage], [PartToolSearch]), one in agentmemory's reserved space (memory,
// memory/…, memory:…), an empty one, or one added twice is refused by
// New. An error from render fails New, or the request.
func WithPart(id, source string, render func(context.Context) (PartRender, error)) Option {
	return func(s *settings) {
		s.parts = append(s.parts, productPart{id: id, source: source, render: render})
	}
}

// WithAgentsMD reads the AGENTS.md chain that applies at path and
// renders it as the [agentsmd.PartID] part. opts are
// [agentsmd.Options] verbatim: the file system the walk reads, the
// names to look for, the root the walk stops after, the explicit Extra
// files, and the per-file and total byte bounds. With
// [agentsmd.Options.FS] set, such as to a container's or a remote
// workspace's file system, path and Root are names in it, "." its root.
//
// A budget set here is the layer's own and applies whatever
// [WithInstructionBudget] says. When both are set the smaller of the
// two binds; see docs/ordering.md.
func WithAgentsMD(path string, opts agentsmd.Options) Option {
	return func(s *settings) {
		s.agentsMDPath, s.agentsMD, s.agentsMDSet = path, opts, true
	}
}

// WithProjectAgentsMD says which of the files [WithAgentsMD]'s
// agentsmd.Options.Extra names are the project's, each as Extra spells it:
// those above the directory a session works in, say, which the walk does
// not reach. It matters to a [Definition], which has the project's files and
// the person's as two parts: a file of Extra not named here is the person's.
func WithProjectAgentsMD(paths ...string) Option {
	return func(s *settings) { s.agentsMDProject = append(s.agentsMDProject, paths...) }
}

// WithSkills discovers skills in the given directories, in order, and
// renders the catalogue as the [PartSkills] part. A directory that does
// not exist is an error from [New], as it is from [agentskill.Dir]:
// a misspelled skill path silently offering no skills is the failure
// this refuses.
//
// Unless [WithoutSkillTool] says otherwise, the catalogue's tool is
// offered and [agentskill.Catalog.Usage] is appended to the part, which
// is the pairing agentskill asks for: the usage paragraph tells the
// model to reach the listed skills through a tool, so it is written
// only when that tool is there.
func WithSkills(dirs ...string) Option {
	return func(s *settings) {
		for _, d := range dirs {
			s.skillDirs = append(s.skillDirs, skillDir{path: d})
		}
	}
}

// WithOptionalSkills is [WithSkills] for a directory the user may not
// have made, such as ~/.dax/skills: one that does not exist is passed
// over, and one that exists and cannot be read is still an error from
// [New]. The directories take their place among WithSkills' in the
// order the options were given, since that order decides which of two
// skills of one name shadows the other.
//
// Keep WithSkills for the directory the product configures, where a
// misspelling that silently offers no skills is the failure to refuse.
// A directory passed over is not reported, since it held nothing to
// leave out; a product that shows it stats the path itself. When every
// skill directory was optional and none is there, and no
// [WithSkillSources] were given, there is no catalogue: no skills part
// and no skill tool, as if skills were not configured.
func WithOptionalSkills(dirs ...string) Option {
	return func(s *settings) {
		for _, d := range dirs {
			s.skillDirs = append(s.skillDirs, skillDir{path: d, optional: true})
		}
	}
}

// skillDir is one directory WithSkills or WithOptionalSkills named.
type skillDir struct {
	path     string
	optional bool
}

// WithSkillSources adds skill sources that are not local directories:
// an embed.FS, a zip, an adapter over a remote store. They are
// discovered after the directories [WithSkills] named, so a directory
// shadows a source given here by the same name.
func WithSkillSources(sources ...agentskill.Source) Option {
	return func(s *settings) { s.skillSources = append(s.skillSources, sources...) }
}

// WithSkillTool offers the catalogue's tool with the given options. It
// is offered by default when any skill source is configured; this is
// how a caller changes its options without changing that.
func WithSkillTool(opts ...agentskill.ToolOption) Option {
	return func(s *settings) {
		s.skillToolWith = true
		s.skillToolOpt = append(s.skillToolOpt, opts...)
	}
}

// WithoutSkillTool renders the catalogue into the prompt without
// offering the tool that reads a skill. The usage paragraph is then not
// appended either, since it describes a tool the model does not have.
// A product that serves skill bodies its own way wants this.
func WithoutSkillTool() Option {
	return func(s *settings) { s.skillToolWithout = true }
}

// WithSkillFilter leaves out of a request's skill catalogue, and out of
// what the skill tool serves in that run, each skill keep returns false
// for on the run's context: one conversation's catalogue can leave out
// skills another's lists, such as a person's own learned skills from a
// caller the product trusts less than its person. keep sees each skill
// the catalogue holds, a copy, and decides on the context of the
// request or the call, so the product decides who is a caller.
//
// The catalogue part is rendered again from the kit's catalogue for
// every request, a child's included, [agentskill.Catalog.Prompt] of the
// skills keep leaves, and the usage paragraph when the tool is offered,
// or nothing at all when keep leaves no skill; the skill tool runs each
// call, and answers its facts claim, on that
// catalogue's tool, so a name it left out is refused as unknown, the
// refusal listing only the names left, and claims the call alone, never
// the left-out skill's file. The memory block's share under
// [WithInstructionBudget] is what the filtered catalogue leaves.
// Instructions a product rewrote, such as a conversation's built from
// [Kit.Parts], a [Kit.ChildConfig] child's included, keep the rewrite,
// with each catalogue of the kit's in them replaced, whole, by the
// filtered one: a catalogue listing any skill the kit has listed since
// New, known by its location, so a rewrite made before a
// [Kit.ReloadSkills] edited, removed or renamed a skill, or one a
// product mixed its own entry into, is still filtered. A catalogue that
// lists none of the kit's skills, another kit's or one the product
// wrote, is left as written. [Kit.Config]'s instructions, which no run's context
// has made, and [Kit.Catalog] hold the whole catalogue, and
// [Kit.Omitted] does not list a skill keep left out. It has no effect
// without skills. The last call holds.
func WithSkillFilter(keep func(ctx context.Context, s agentskill.Skill) bool) Option {
	return func(s *settings) { s.skillFilter = keep }
}

// WithSkillGrants grants a skill's allowed-tools to the policy engine
// each time the model reads that skill. source builds the
// [agentpolicy.Source] the grant is attributed to; nil means a source
// named "agentskill:" and the skill's listed name,
// [agentskill.Skill.ListedName], with the skill's location as its
// path, which is untrusted and therefore contributes its deny and ask
// rules alone. A source function should key its name on ListedName
// too: a root "deploy" and a qualified "apps/web:deploy" share Name,
// and two skills given one source name share one grant.
//
// A grant lasts until something revokes it, and a restart does not: with
// a session [New] opened, New replays the session's journal and grants
// again each skill read no recorded revocation ended, so an approval
// after a restart goes on under the grants the task had. A restart may
// narrow a grant and never widens one: what is granted again is the
// rules the journal says the read was granted, as the engine recorded
// them after [agentpolicy.WithAliases] expanded them, when the read
// recorded the digest of the frontmatter it was granted from and the
// skill has it still; a skill whose instructions or frontmatter changed
// since the read is not granted at all; under [WithEngine], where the
// kit records no verdict, it is the catalogue's rules as they stand. The replay records no
// verdict, since the ones it repeats are on the path, and is reported
// with [SkillGrant.Replayed] set. A front that resumes a conversation
// itself calls [Kit.RegrantSkills].
//
// A grant belongs to the conversation that read the skill. The engine
// keeps it under that conversation's grant scope, [Kit.GrantScope], the
// session the run records into, [agentpolicy.ContextWithGrantScope], and
// decides only the calls made under it, so one kit serves any number of
// conversations and a skill read in one grants nothing in another. A
// child agent [WithChildAgent] offers has a scope of its own, under its
// conversation's, which the kit makes and ends, with
// [agentpolicy.Engine.RevokeScope], with the conversation's. Nothing
// ends a conversation for the kit, so a front that does calls
// [Kit.RevokeSkillGrants] with the conversation's context, which is also
// when the kit forgets what it kept of its grants; the engine holds the
// sets of every conversation not so ended and consults them for every
// decision, and [WithSkillGrantScope] ends a conversation's at its next
// message. The scope comes from the context, so a call with a bare one
// revokes the kit's no-session scope and no conversation's. The
// verdicts and reports of every conversation reach the one engine and
// the one [WithSkillGrantReport] function, [SkillGrant.Scope] saying
// whose.
// [WithSkillGrantScope]
// revokes every skill's grant when the user's next message arrives, which is the lifetime
// Claude Code gives allowed-tools; without it a grant lasts the life of
// the engine unless the product calls [Kit.RevokeSkillGrants]. A skill
// read again is granted again, and reported again: a repeated
// [agentpolicy.Engine.GrantSet] under one source name replaces the
// set, so a read after a revoke puts the grant back. Two skills the
// source function gives one name share one grant, and the later read
// replaces the earlier's rules.
//
// Untrusted is the default because a skill is a file someone else
// wrote. A product that trusts the tree its skills came from returns a
// Source with Trusted set, and then a skill's allowed-tools widens what
// the agent may do the moment the model reads it. That is the whole
// point of allowed-tools and it is also a privilege escalation, so the
// kit will not assume it.
//
// A source function that trusts a skill by its name or its directory
// trusts whatever is written there next, an agent's own skills
// included. To trust what a person approved, set Trusted only when
// [agentskill.Skill.FrontmatterSHA256], the digest of the frontmatter
// the rules are parsed from, is one they approved, and, to approve the
// text too, the SHA-256 of [agentskill.Skill.Instructions]. The digest of
// the instructions alone does not cover allowed-tools. The default
// source names the frontmatter's digest as its Hash, so every verdict
// about a grant says what it was built from; a source function does the
// same by setting Hash.
//
// A grant lives in the engine, so [New] over a resumed session and
// [Kit.RegrantSkills] grant again what the session's reads left in
// force, and only for a skill that is what the model read: the digest
// of the instructions the catalogue's tool served, which agentskill
// ends with the skill's file list and each file's size, and the digest
// of its frontmatter. So a skill that writes into its own directory, a
// draft changelog or a log, is not granted again after a restart, nor
// is one whose allowed-tools were edited or whose body
// [Kit.ReloadSkills] picked up with no read after; the front hears each
// through [WithSkillGrantReport], with [ErrSkillGrantChanged], and a
// read of the skill grants by the skill as it is now.
//
// It has no effect without a policy engine, and none without skills,
// so a product may add it unconditionally and the two behind flags.
// [WithoutSkillTool] is the one combination [New] refuses: a grant
// happens when the model reads a skill, which it does through the
// catalogue's tool, so withholding that tool withholds every grant.
func WithSkillGrants(source func(*agentskill.Skill) agentpolicy.Source) Option {
	return func(s *settings) { s.skillGrants, s.skillSource = true, source }
}

// WithSkillGrantScope revokes every grant a skill's read made when a
// message from the user arrives, as Claude Code clears allowed-tools
// when the next message arrives: a later request that wants the tools
// reads the skill again. The message may start a run, follow the run's
// answer through [agentturn.Agent.FollowUp], be steered in between
// turns, come with a developer note after it, or arrive in another
// agent's run, as it does when the kit's agent handed the conversation
// to another kit's and is handed it back; each revokes. A run that
// Resume starts after an approval, or that Continue starts, is the same
// task going on and keeps them, after a restart too, since the scope's
// revocations are in the session's journal.
//
// It is a [agentturn.Config.BeforeTurn] hook, ahead of the product's
// own. Each grant is bound to the user message in force when the read
// made it: the count of user messages in the turn's transcript and a
// digest of the last one, its role and the JSON of its content. The
// hook calls [Kit.RevokeSkillGrants] on every turn whose transcript
// holds more user messages than a grant's count, or whose last user
// message is not the one it digested, and on every turn whose
// transcript's tail, back to the last item the model or a tool
// produced, holds a user message, which catches a grant made in no run
// and so bound to nothing. A grant [New] or [Kit.RegrantSkills] grants
// again is bound to the message the transcript the agent is seeded
// with ends under, session.Transcript, the items [Kit.AgentOptions]
// gives agentturn.New, so the restart's first turn keeps it. A
// compaction ends nothing by itself, in the run, whose turns keep the
// message the fold summarised, or across a restart, where the fold's
// summary stands in for it in the seeded transcript and the grant is
// bound to that. A steer delivered before an output is one more user
// message, so it revokes on the turn that follows, which the tail test
// alone left to [agentturn.TurnStartInfo].
//
// Under the scope the model is told, in a developer note at the turn
// that ended a grant, which skills' tools ended and that a read
// restores them; and a call that only an ended grant allowed is refused
// with a reason naming the skill and the tool that reads it again,
// until the skill is read again. The engine would have deferred the
// call to a reviewer, whose refusal says nothing of the skill. The
// refusal is the first hook the kit folds into the engine it builds
// under [WithPolicy], [agentpolicy.WithHooks], ahead of the product's
// [WithBeforeToolCall] hooks, so the engine's fold takes the Block, a
// sibling in the same batch is decided beside it rather than held for a
// question nobody is asked, and the engine records the decision as the
// call's verdict under [agentpolicy.VerdictNS]; it is not reported
// through [WithSkillGrantReport]. There is no refusal under
// [WithEngine]. A call's subjects are the tool's [agentpolicy.Subjects]
// split under WithPolicy's matchers, and each must be covered by an
// ended rule, bare or with a specifier the tool's matcher matches; an
// ended grant of a skill the catalogue no longer lists, after
// [Kit.ReloadSkills], covers nothing.
//
// Whether the engine would have allowed the call is
// [agentpolicy.Engine.Would]'s answer, which reads the policy, the
// grants still in force, the call's confinement and the hooks folded
// into the engine as the decision does, under the call's grant scope.
// The kit refuses when the engine would ask, which is what the grant
// answered. A call it would allow needs no grant, and one it denies is
// denied by a rule a grant never beats, so both are the engine's. The
// product's [WithBeforeToolCall] hooks are among those folded, and are
// called once more for the question, so a hook must decide a call the
// same way however often it is asked. With such hooks, or agentpolicy
// options that may add some, the kit refuses only when an ask rule is
// behind the verdict, since a hook's question would be asked whatever
// a grant did and the verdict does not say whose it is.
//
// Only the sources the kit granted are revoked; a product's own
// [agentpolicy.Engine.GrantSet] calls are left alone. A message ends
// the grants of its own conversation and of the child agents run under
// it, and no other conversation's. Two agents sharing a conversation
// share one scope. It has no effect without [WithSkillGrants].
//
// A message composed from a skill the person invoked,
// [Kit.SkillMessage], is a user message like any other: it ends the
// grants before it, and the grant its own read makes is bound to it and
// ends at the next.
func WithSkillGrantScope() Option {
	return func(s *settings) { s.skillGrantScope = true }
}

// WithSkillGrantReport is told what the engine did with each skill's
// allowed-tools: what it granted, what it refused and why, a skill
// whose allowed-tools would not parse, a read the
// catalogue's tool refused because the skill file is gone, renamed or
// no longer parses, with Err wrapping [agentskill.ErrSkillChanged],
// and, with [SkillGrant.Replayed] set, what a restart granted again and
// the read it will not grant again, with Err wrapping
// [ErrSkillGrantChanged] when the skill changed since the read and
// [ErrSkillGrantUnrecorded] when the session records no verdict of the
// read's grant. A grant widens what the agent may do, so a front that
// shows the user the policy in force wants to see it happen; and a
// front reloads the skills, [Kit.ReloadSkills], on a report wrapping
// agentskill.ErrSkillChanged or with [SkillGrant.FrontmatterChanged]
// set, since the model is told to discover the skills again and cannot.
// fn is called with the kit's grant lock held for a grant and the
// grants a restart makes again, and without it for a read the tool
// refused; the lock is not reentrant, so fn must not call
// [Kit.RevokeSkillGrants], [Kit.RegrantSkills] or
// [Control.ContinueFrom], which take it and would wait on the call fn
// reports.
func WithSkillGrantReport(fn func(SkillGrant)) Option {
	return func(s *settings) { s.skillGrant = fn }
}

// WithMemory renders the memory block for the given scopes, in order,
// as the [PartMemory] group of parts, offers the memory tools, and
// re-renders the block before every model call so the model sees the
// freshest state. [agentmemory.Usage], the paragraph that tells the
// model what the block is and which tool makes which change, follows
// the block as [PartMemoryUsage], since the tools are offered whenever
// the block is.
//
// A render [WithInstructionBudget] leaves no room for drops the block
// and the paragraph, and that request is not offered memory_save,
// memory_patch, memory_forget or memory_insert: the model would be writing over
// entries it was never shown, with no word on the tools. A write the
// model makes anyway in that run is refused where it is decided, by the
// kit's first BeforeToolCall hook, so no policy asks a person about a
// call no answer could let through. One decided before the drop is
// refused when it runs, which may be in a Resume: the render kept for
// the call says the block was dropped, and after a restart the manifest
// recorded at the call does ([agentmemory.Manifest.Dropped]). memory_search
// stays offered, and [Kit.Omitted] lists every entry the drop left out.
// memory_read, to read an entry by name, is offered from the next
// request on, while the last render dropped the block: the tools are
// asked for before the request is rendered, and the configuration the
// recorder writes at a run's start must be the first request's, so the
// request that first drops the block offers memory_search alone. The
// block, and the writes, come back on the first render that fits, and
// memory_read leaves that request. Each conversation's last render
// decides its own offer, by [Kit.GrantScope]: an A2A caller's render on
// the same kit does not take memory_read from the person's requests. A
// conversation whose last recorded render dropped the block is offered
// memory_read from its first request after a restart, so a memory_read
// held for approval before the restart runs on the Resume: a session
// [WithResumedSession] resumes and a conversation a front resumes under
// [ContextWithRecorder] alike, since the kit reads the session a
// conversation's runs record into, where its renders are written, at
// its first run, and keeps what it finds under the grant scope that run
// decides under, [Kit.GrantScope], a front's own scope included. A
// conversation whose session records no render, or a kit with no
// session, takes New's.
//
// The block is recorded as one part per piece
// [agentmemory.RenderParts] returns, the title, each scope's heading,
// each entry and the summary line, so a write to one entry is recorded
// as that entry's part and the summary rather than the whole block.
//
// The memory tools are one tool set, built with [agentmemory.WithRendered]
// ahead of [WithMemoryTools], and each write, memory_save, memory_patch,
// memory_forget and memory_insert, is run against the render its own
// run's model was shown: a save is based on the entry the block showed
// the model, so a write another session made after the render is
// reported by [agentmemory.LostUpdates] and the model is told, rather
// than silently discarded, and a forget removes an entry only while it
// holds what that render showed. The render is looked up by
// [agentturn.RunIDFromContext], so concurrent runs off one kit each
// write over their own. A call held for approval keeps its run's render,
// kept by a BeforeToolCall hook of the kit's ahead of whatever holds it,
// for the Resume that runs it; after a restart, or once the kit has
// dropped the run, a call is based on the manifest in force on its
// session's path where the model made it. A save or a forget in a run
// for which the kit has none of these is refused, and the model told to
// read the entry again, rather than based on another run's render; a
// patch or an insert, which do not rest on the render, runs on none. Because the tool set is one, agentmemory's record of a session's
// own writes ([agentmemory.SessionFrom], which [Control.RunContext] and
// a child's run context set) holds across a run's calls, so a save then
// a forget of one entry in a batch is not refused as another's change.
// The writes take turns across the kit until agentmemory has read the
// calling write's render, since [agentmemory.WithRendered] takes no
// context; the store writes run side by side. A
// [WithMemoryTools] option of the same kind replaces the kit's.
//
// With a session, each render that differs from the manifest in force
// on the session's path is recorded under [agentmemory.ManifestNS], as
// [agentmemory.Manifest.RecordSince] the one in force: whole in a
// session that holds none, and a delta otherwise, in the session New
// opened, one on a run's context and a child's alike.
func WithMemory(store agentmemory.Store, scopes ...agentmemory.Scope) Option {
	return func(s *settings) { s.memStore, s.memScopes = store, scopes }
}

// WithMemoryReadScopes renders scopes the model may read and not write,
// such as project rules the product keeps in memory for the model to
// follow and never edit. A scope [WithMemory] also names is rendered in
// its place there and read-only; one it does not is rendered after its
// scopes. The memory tools are built over the writable scopes alone,
// with [agentmemory.WithReadScopes] naming these, so memory_search
// reaches what the block omitted from them and the writers refuse them.
//
// With no scope left to write the model has memory_search, and memory_read
// as [WithMemory] offers it, and no tool that writes. It has no effect
// without [WithMemory]. Several calls accumulate.
func WithMemoryReadScopes(scopes ...agentmemory.Scope) Option {
	return func(s *settings) { s.memRead = append(s.memRead, scopes...) }
}

// WithMemoryArchive adds scopes the memory tools write and search and
// the block never renders: an archive, Letta's archival memory, whose
// passages the model adds with memory_insert and finds
// with memory_search, and which never reaches a request's instructions
// however many it holds. The usage paragraph names them as searchable
// and not shown. memory_insert into them needs
// WithMemoryTools(agentmemory.WithInsert(scopes...)). memory_save would
// replace an entry the model was not shown, so it does not take them,
// [agentmemory.WithArchive]; memory_patch and memory_forget do. A scope
// [WithMemory] or [WithMemoryReadScopes] names cannot be an archive too;
// [New] fails. It has no effect without [WithMemory]. Several calls
// accumulate.
func WithMemoryArchive(scopes ...agentmemory.Scope) Option {
	return func(s *settings) { s.memArchive = append(s.memArchive, scopes...) }
}

// WithMemoryFilter keeps the memory from each conversation keep returns false
// for on its context, for a kit that serves its person and callers the person
// remembers nothing for: such a conversation's requests hold no memory block
// and no word on one, it is offered no memory tool and a call of one fails, no
// [Kit.MemoryNote] is told to it, and no manifest is recorded in its session.
// It holds however the conversation came by its instructions: a kit's own
// run, a [Kit.ChildConfig] child's, one resumed and one forked off a
// conversation that has the memory.
//
// keep is asked on the context of the request, the turn or the call, so the
// product decides who is a caller, and with New's context and
// context.Background for what no run made: [Kit.Tools] and the check for two
// tools of one name. It has no effect without [WithMemory] or
// [WithMemoryServer]. The last call holds.
//
// [Kit.Config]'s instructions hold the memory unless New's context is one keep
// refuses, as they hold the whole catalogue under [WithSkillFilter], and a
// session recorder writes them as a run's first configuration, before the
// request that leaves the memory out; so it does those [Kit.ChildConfig]
// composed. No search and no request reads a configuration back, but whoever
// is given the record's entries does. A host that runs a caller's
// conversation on its person's kit gives it a Config whose Instructions are
// [Kit.Parts] without the memory's, or makes it a kit on its own context.
func WithMemoryFilter(keep func(ctx context.Context) bool) Option {
	return func(s *settings) { s.memKeep = keep }
}

// archiveScopes is the archive scopes, each once.
func (s *settings) archiveScopes() []agentmemory.Scope {
	var out []agentmemory.Scope
	for _, a := range s.memArchive {
		if !slices.Contains(out, a) {
			out = append(out, a)
		}
	}
	return out
}

// renderScopes is every scope the block renders: WithMemory's, in
// order, then the read scopes it does not name, each once.
func (s *settings) renderScopes() []agentmemory.Scope {
	out := append([]agentmemory.Scope(nil), s.memScopes...)
	for _, r := range s.memRead {
		if !slices.Contains(out, r) {
			out = append(out, r)
		}
	}
	return out
}

// writableScopes is WithMemory's scopes less the read-only ones, then
// the archive scopes.
func (s *settings) writableScopes() []agentmemory.Scope {
	var out []agentmemory.Scope
	for _, sc := range s.memScopes {
		if !slices.Contains(s.memRead, sc) {
			out = append(out, sc)
		}
	}
	return append(out, s.archiveScopes()...)
}

// readScopes is the read-only scopes, each once, an archive a definition
// only reads among them: the tools read it and the block does not show it.
func (s *settings) readScopes() []agentmemory.Scope {
	var out []agentmemory.Scope
	for _, r := range slices.Concat(s.memRead, s.memArchiveRead) {
		if !slices.Contains(out, r) {
			out = append(out, r)
		}
	}
	return out
}

// memToolOptions is the options the memory tools are built with and
// [agentmemory.Usage] is given, after the kit's [agentmemory.WithRendered]:
// the read scopes, the archives ([agentmemory.WithArchive]), the scopes the
// render shows as an index
// ([agentmemory.WithIndexScopesOf] of [WithMemoryRender]'s options),
// and then the product's [WithMemoryTools].
func (s *settings) memToolOptions() []agentmemory.ToolOption {
	var opts []agentmemory.ToolOption
	if read := s.readScopes(); len(read) > 0 && len(s.writableScopes()) > 0 {
		opts = append(opts, agentmemory.WithReadScopes(read...))
	}
	if archive := s.archiveScopes(); len(archive) > 0 {
		opts = append(opts, agentmemory.WithArchive(archive...))
	}
	opts = append(opts, agentmemory.WithIndexScopesOf(s.memRender...))
	return append(opts, s.memTools...)
}

// WithMemoryRender passes options to [agentmemory.RenderParts], both
// for the first render and for the per-turn one. A scope
// [agentmemory.WithScopeIndex] renders as an index is passed to the
// memory tools and the usage paragraph as well,
// [agentmemory.WithIndexScopesOf], and must be one of [WithMemory]'s or
// [WithMemoryReadScopes]' scopes; [New] fails otherwise. Its entries are
// in the block as their index entry parts, so [Kit.Omitted] does not
// list them, and one left out over the budget is sized by its index
// entry part, [agentmemory.EntryPartFor].
func WithMemoryRender(opts ...agentmemory.RenderOption) Option {
	return func(s *settings) { s.memRender = append(s.memRender, opts...) }
}

// WithMemoryTools passes options to [agentmemory.Tools], and to
// [agentmemory.Usage], after the kit's own: [agentmemory.WithRendered],
// under [WithMemoryReadScopes] [agentmemory.WithReadScopes], and
// [agentmemory.WithIndexScopesOf] of [WithMemoryRender]'s options, so
// memory_read is offered in every request when a scope renders as an
// index. Without one it is offered only while the conversation's last
// render dropped the block, beside memory_search, from the request after the
// drop (see [WithMemory]); [agentmemory.WithRead] given
// here offers it in every request, and the usage paragraph names it. A
// read scope given here that [WithMemory] also names is an error from
// [New]; name it in [WithMemoryReadScopes] instead.
func WithMemoryTools(opts ...agentmemory.ToolOption) Option {
	return func(s *settings) { s.memTools = append(s.memTools, opts...) }
}

// WithInstructionBudget bounds the joined instructions to n bytes. The
// parts that can be bounded are bounded, the rest are measured, and
// [New] fails when the parts that cannot be bounded already exceed n
// rather than sending a prompt the caller asked not to send. Zero, the
// default, leaves each layer its own bound. How the budget is spent is
// argued in docs/ordering.md.
func WithInstructionBudget(n int64) Option {
	return func(s *settings) { s.budget = n }
}

// WithInstructionRefresh says when the kit renders a conversation's
// instructions again, [Refresh]: before every model call, the default,
// [RefreshEachCall]; once, and held until the prompt cache's prefix is
// re-written anyway, [RefreshNever]; or held while the cache is warm and
// rendered fresh once it has gone cold, [RefreshWhenCold]. Under a held
// mode the kit chains [Kit.MemoryNote] into BeforeTurn, which tells the
// model what changed in memory while the instructions held still.
func WithInstructionRefresh(r Refresh) Option {
	return func(s *settings) { s.refresh = r }
}

// WithClock replaces the clock the kit reads, [time.Now] by default.
// [RefreshWhenCold] measures a conversation's prompt cache by it. It is
// for tests and for products with a clock of their own.
func WithClock(now func() time.Time) Option {
	return func(s *settings) { s.clock = now }
}

// WithOrder replaces the order the parts are joined in. ids are part
// identifiers — [PartProduct], [PartSkills], [PartMemory],
// [agentsmd.PartID] — and every configured part must appear exactly
// once, or [New] fails. The default order and the argument for it are
// in docs/ordering.md.
func WithOrder(ids ...string) Option {
	return func(s *settings) { s.order = append([]string(nil), ids...) }
}

// WithTools adds the product's own tools. They come first in the tool
// set, so a listing is reproducible.
func WithTools(ts ...agenttool.Tool) Option {
	return func(s *settings) { s.tools = append(s.tools, ts...) }
}

// WithMCP connects to an MCP server run as a subprocess: command is
// split on whitespace into the program and its arguments. A server that
// needs an environment, a working directory or an argument with a space
// in it is dialed with [WithMCPTransport] instead.
//
// The server's stderr goes to [WithMCPStderr], and nowhere without it;
// either way the kit keeps its last two kilobytes, and an error from
// [New] connecting to the server ends with them, since a server that
// fails at start says why there. The label a [Conflict], [WithToolFilter]
// and [Kit.Tools] give its tools is "mcp:#<n> <program>", the command's
// first word: its arguments are where a credential is put, and the
// label is logged.
//
// With [WithToolElicitor] set, the client is dialed with
// [mcpclient.WithElicitation] ahead of opts, so a question the server
// asks mid-call reaches that elicitor under the call that asked. Every
// server may then ask the user, a URL to visit among them; a product
// that trusts one server less passes that server an ElicitationHandler
// through [mcpclient.WithClientOptions], which takes precedence.
//
// The error's stderr tail is the server's own words and may carry what
// the server printed, a token in a failed request among them; a product
// that logs errors from New logs it.
//
// The server is dialed once, at New, and every run the kit serves calls
// it over that one connection, so whatever identity the connection
// carries is the kit's, not a conversation's or a user's. A server
// authorized by OAuth acts as whoever authorized it for every
// conversation: the token belongs to the connection, and the server
// refuses another user's token on it. A front serving several users
// with such a server gives each user a kit of their own, and keeps each
// user's grant with [mcpclient.StoreTokens]; see [WithMCPTransport].
// [Kit.AddMCP] connects a server after New, the same way.
func WithMCP(command string, opts ...mcpclient.Option) Option {
	return func(s *settings) {
		s.mcp = append(s.mcp, mcpDial{command: command, opts: opts})
	}
}

// WithMCPTransport connects to an MCP server over the given transport.
// Its label is "mcp:#<n>" and what the transport reaches, without the
// places credentials go: a *mcp.CommandTransport's program, an HTTP
// transport's scheme and host, or the transport's type. The command's stderr is
// the product's to set, since it built the command. [WithToolElicitor]
// binds elicitation as for [WithMCP]. The connection's identity is the
// kit's, as for WithMCP: a transport carrying one user's credentials
// serves every conversation the kit serves as that user.
//
// A server behind OAuth takes a *mcp.StreamableClientTransport whose
// OAuthHandler is the SDK's authorization-code handler. Its grant lives
// in memory unless [mcpclient.StoreTokens] keeps it in a
// [mcpclient.TokenStore], so a restart does not send the user to consent
// again. The store is keyed by the endpoint and a subject the host
// names, which is the user the kit is built for:
//
//	cfg := &auth.AuthorizationCodeHandlerConfig{ /* client, redirect, fetcher */ }
//	key := mcpclient.TokenKey{Endpoint: endpoint, Subject: userID}
//	if err := mcpclient.StoreTokens(ctx, cfg, store, key, logSaveError); err != nil {
//		return err
//	}
//	h, err := auth.NewAuthorizationCodeHandler(cfg)
//	kit, err := agentkit.New(ctx,
//		agentkit.WithMCPTransport(&mcp.StreamableClientTransport{Endpoint: endpoint, OAuthHandler: h}),
//		...)
//
// The handler, the fetcher and the store are the product's: the kit
// dials the transport it is given and adds nothing to its
// authorization.
func WithMCPTransport(t sdk.Transport, opts ...mcpclient.Option) Option {
	return func(s *settings) {
		s.mcp = append(s.mcp, mcpDial{transport: t, opts: opts})
	}
}

// WithMCPRemote offers the tools of an MCP server the product has
// connected already, labelled "mcp:<name>"; a name takes letters,
// digits, '-' and '_', as a [DeferredMCP]'s does. In the kit it is a
// server like those of [WithMCP] beside it, at its place among them in the
// order given: its tools, its instructions, its resources under
// [WithMCPResourceTools], [WithToolFilter], [WithToolSearch] and
// [Kit.MCPServers] go by the label. The connection stays whoever's made
// it. The kit sets nothing on it, elicitation among them, and [Kit.Close]
// leaves it open; once it is closed, the kit offers its tools no longer.
//
// Under a [Definition], name the server as its tools are prefixed: docs, for
// one connected with mcpclient.WithPrefix("mcp__docs"), or New refuses it.
//
// It is how the agents of one session share a server: each has a kit of
// its own holding the same remote, and its own [WithToolFilter] over it. A
// server another kit dialed is that kit's [Kit.MCP] and closes with it.
func WithMCPRemote(name string, remote *mcpclient.Remote) Option {
	return func(s *settings) {
		s.mcp = append(s.mcp, mcpDial{borrowed: true, name: name, remote: remote})
	}
}

// WithMCPResourceTools offers, beside each MCP server's tools, the two
// tools [mcpclient.Remote.ResourceTools] builds for a server that
// advertises resources, list_resources and read_resource, under the
// server's prefix, so the model can list the server's resources and
// follow a resource_link a tool of it returned. A server that
// advertises none adds nothing, and a tool of the server's own by
// either name wins. They are the server's tools in every other way: its
// label in [Kit.Tools] and a [Conflict], [WithToolFilter], the policy's
// offer and the record, for New's servers and those [Kit.AddMCP]
// connects, and they leave with [Kit.RemoveMCP]. Two servers with
// resources both offer the two names, so each takes a prefix,
// [mcpclient.WithPrefix], or New refuses the second as it refuses any
// repeated name.
func WithMCPResourceTools() Option {
	return func(s *settings) { s.mcpResources = true }
}

// WithTrustedMCPInstructions names, by the labels [Kit.Tools] and
// [Kit.MCPServers] give them ("mcp:#<n> <what>"), the MCP servers whose
// instructions the product trusts: their parts are recorded reading
// nothing, where every other server's read untrusted, since a third
// party wrote them. Trusting a server's prose is the product's
// decision, from its own configuration; taking a server's claims, as
// mcpclient.WithClaims does, does not make it. A label numbers a
// server by its position among the servers given, so reordering
// [WithMCP] options, or adding one ahead, can move the trust to another
// server of the same program: name it after the servers are settled.
func WithTrustedMCPInstructions(labels ...string) Option {
	return func(s *settings) {
		if s.mcpTrusted == nil {
			s.mcpTrusted = map[string]bool{}
		}
		for _, l := range labels {
			s.mcpTrusted[l] = true
		}
	}
}

// WithoutMCPInstructions keeps the MCP servers' instructions out of the
// instructions: the kit gives the model none, and records no part for
// them. Without it each server's instructions are a part of their own
// while its tools are offered; see [PartMCP].
func WithoutMCPInstructions() Option {
	return func(s *settings) { s.mcpNoInstructions = true }
}

// WithMCPStderr sends the stderr of every server [WithMCP] starts to w,
// os.Stderr for a command-line product, a log for one with a screen of
// its own. The servers' writes are serialised, so w need not be safe
// for concurrent use. A write to w that fails is dropped rather than
// stopping the server. A later call replaces an earlier one.
func WithMCPStderr(w io.Writer) Option {
	return func(s *settings) { s.mcpStderr = w }
}

// WithMCPConnectFailure lets a product skip an MCP server that does not
// connect. Without it the first such server fails [New] with an
// [MCPConnectError]. With it, fn is given each server of [WithMCP] and
// [WithMCPTransport] that fails to connect during New: when fn returns
// nil the server is skipped, with whatever was started for it closed,
// and it contributes no tools, instructions or entry in [Kit.MCPServers]
// or any other listing, while New goes on with the next server; the
// servers after it keep the numbers in their labels they would have had.
// When fn returns an error New fails with that error as it is, so
// [errors.As] finds the MCPConnectError if fn returned it.
//
// fn is called at most once per server, in server order, from New's own
// goroutine, and not at all once ctx is done: a cancelled New fails as it
// does without the option. It is not called for an empty command, which is
// a mistake in the options, nor for a server whose tools collide with
// another's, which is found after the connects.
//
// The hook is for New's connects only. [Kit.AddMCP] and
// [Kit.AddMCPTransport] return their error to the caller, and a
// [DeferredMCP] that fails to start (first use, [Kit.StartMCP]) reports
// it to the caller and its OnStart, as before. A later call replaces an
// earlier one.
func WithMCPConnectFailure(fn func(MCPConnectError) error) Option {
	return func(s *settings) { s.mcpConnectFailure = fn }
}

// WithToolConflict is called when two tools claim one name at turn
// time, which is the only point at which a remote's tool list can
// collide with a name it did not collide with when [New] checked. The
// later tool is dropped, the earlier is kept, and fn is told, except
// that a handoff team's transfer, which [Kit.Offer] adds, is kept over
// any tool of the kit's. A conflict present at New is an error from New
// instead.
func WithToolConflict(fn func(Conflict)) Option {
	return func(s *settings) { s.conflict = fn }
}

// WithToolProvider supplies tools from a source the kit does not know
// about, called once per turn. Its tools come last, after the MCP
// servers', those [Kit.AddMCP] connected among them, and a name it
// repeats is a [Conflict] resolved the same way. Several providers are each their own source, in the order given,
// so a collision between two of them says which is which.
func WithToolProvider(fn func(context.Context) []agenttool.Tool) Option {
	return func(s *settings) { s.toolProvide = append(s.toolProvide, fn) }
}

// WithToolFilter drops tools from the union before the model is offered
// them: fn is called once per tool per turn, with the label of the
// source that produced it — "WithTools", "WithSkills", "WithMemory",
// "mcp:#1 some-server" — and keeps the tool when it returns true.
//
// It is how a product takes five tools from a server that offers forty.
// The union is the one place every source meets, and the label is
// knowledge only the kit has, which is why the filter is here and not
// in the libraries the tools came from. A policy is the other way to
// withhold a tool and a better one where it fits: a deny rule is
// recorded, explicable and the same rule that stops the call.
//
// It runs before the duplicate check, so filtering one of two tools
// that claim a name resolves the conflict rather than reporting it.
func WithToolFilter(fn func(source string, t agenttool.Tool) bool) Option {
	return func(s *settings) { s.toolFilter = fn }
}

// WithToolSearch holds back the tools of the sources deferred returns
// true for, so their definitions are not sent until the model asks for
// them. deferred is called once per source each time the union is
// resolved, with the source's label ("mcp:#1 some-server", "WithTools",
// …) and its tools as the union has them, after [WithToolFilter], the
// product's wrapper and the duplicate check: a source is held whole or
// not at all, so a product decides by the label, by the tools' names
// (an MCP server's prefix) or by their size. It must answer the same
// for a source throughout a session, or the tools move between the two
// lists; a product deciding by size decides once and keeps the answer.
// [DeferMCPTools] defers every MCP server's tools.
//
// A held tool is listed in [PartToolSearch] by its name and its
// [ToolSummary], and the conversation is offered tool_search
// ([ToolSearchTool]), which loads tools by exact name ("select:a,b") or
// by keywords over their names and descriptions. A loaded tool is
// offered from the conversation's next request on, after every tool not
// held and after tool_search, in the order the conversation loaded them,
// and stays for the rest of the conversation: each request's tools are
// the last one's with the newly loaded appended, so the prefix a
// provider caches holds, and the recorder writes the change as a config
// entry's tools_added. When nothing is held, a session in which every
// server is small, neither the part nor tool_search is sent.
//
// The loaded set is per conversation, by [Kit.GrantScope]: a child
// agent, under a scope of its own, starts with none loaded, sees the same
// listing when its configuration takes [PartToolSearch], and loads its
// own. A conversation the kit has not seen in this process starts with
// the tools its session has in force at its leaf ([ToolsInForce]), the
// run's recorder's session, so a resumed conversation offers what its
// last request did, and with those its tool_search outputs say were
// loaded after that request ([ToolSearchLoads]), so a load is kept from
// the moment the call returns.
//
// A held server's MCP instructions wait with its tools: they are sent
// from the request that first carries one of its tools, at the server's
// place in [PartMCP], and stay. [Kit.Config]'s instructions are rendered
// once the tool set and the session exist, so they are the first
// request's, the held tools of a provider or a WithDeferredTools source
// listed and a resumed conversation's loaded servers' instructions in.
//
// The policy is unchanged. A held tool is still its source's tool, and
// the engine decides its call as any other; the policy's offer filter
// takes a tool a bare deny removes off the listing and off the list
// once loaded. tool_search itself only changes what the model is
// offered, and is read-only; the kit does not allow it, as it allows no
// library's tool, so a product whose default asks names it to the
// policy as it names the others through [Kit.Tools].
//
// [Kit.ToolSearch] is the state, for a front that shows what is loaded.
// By hand it is [NewToolSearch], its Offer inside the ToolProvider and
// its Part as a [WithPart]; see docs/manual.md.
func WithToolSearch(deferred func(source string, tools []agenttool.Tool) bool) Option {
	return func(s *settings) { s.toolSearch = deferred }
}

// DeferMCPTools is a [WithToolSearch] function that holds back every MCP
// server's tools, those [Kit.AddMCP] connects included, and nothing else.
func DeferMCPTools(source string, _ []agenttool.Tool) bool {
	return strings.HasPrefix(source, "mcp:")
}

// WithToolWrap replaces tools in the union with what fn returns: fn is
// given each tool with the label of its source, the same label
// [WithToolFilter] is given, and returns the tool to offer in its
// place, or the tool itself to leave it alone. It is how a middleware
// reaches every tool, a replay, a timer or a logger, from inside the
// kit rather than around the provider.
//
// It runs inside the kit's own wrapper, so the skill tool's grant is
// made on what fn's tool returned: a wrapper whose result carries the
// catalogue's agentskill.Read in Details still grants, and one that
// returns a result without it, a replay that decodes a recording into
// its own type, does not. The filter sees the tool its source produced,
// not fn's. A fixed source's tools, those from [WithTools],
// [WithChildAgent], [WithDeferredTools], [WithSkills] and [WithMemory],
// are wrapped once, in [New], before the filter is asked about them, so
// fn is called for a tool the filter then drops; an MCP server's and a
// [WithToolProvider]'s are wrapped each turn, after the filter, since
// their lists are fetched each turn. A wrapper that keeps a tool's properties uses
// [agenttool.Wrap]. The duplicate check, [Kit.Tools] and the policy
// read the name of the tool fn returned, and a nil return drops the
// tool.
func WithToolWrap(fn func(source string, t agenttool.Tool) agenttool.Tool) Option {
	return func(s *settings) { s.toolWrap = fn }
}

// WithDeferredTools adds tools that cannot be built until the kit has
// built the rest of itself: fn is called once, inside [New], after the
// session is open and the policy engine exists, and its tools join the
// set where [WithTools] puts them.
//
// The case it was written for, a child agent whose own runs are
// recorded, is [WithChildAgent] now; this is the general form, for a
// tool that wants the policy engine, the skill catalogue or the session
// itself. Without it such a tool has to be built lazily inside a
// per-turn provider, which is a cache and a nil check standing in for
// an ordering the kit already knows.
//
// The Kit it is given is not yet finished: [Kit.Config] is not built.
// [Kit.Recorder], [Kit.Session], [Kit.Engine] and [Kit.Catalog] are.
func WithDeferredTools(fn func(*Kit) []agenttool.Tool) Option {
	return func(s *settings) {
		s.deferTools = append(s.deferTools, deferred{kind: "WithDeferredTools", fn: func(k *Kit) ([]agenttool.Tool, error) { return fn(k), nil }})
	}
}

// WithChildAgent offers cfg as a tool, through agentturn/tools/agent,
// so the model can delegate a piece of work to an agent of its own. The
// tool is named [agentturn.Config.Name] unless childagent.WithToolName
// says otherwise.
//
// When the parent's run has a recorder, the kit's or one a front put on
// its context with [ContextWithRecorder], the child's run is recorded
// into it, live and linked to the parent's, because the kit binds
// childagent.WithObserver to that recorder, and the child runs under
// its [session.Recorder.ChildContext] through childagent.WithRunContext, so what the child's tools attribute to a
// session names the child's. With [WithMemory] as well, the same
// context carries the child's session ID under
// [agentmemory.WithSession], which is the key the memory journal
// reads: a memory the child saves names the child's session. The run
// context also carries a grant scope of the
// child's own, under its conversation's, [agentpolicy.ContextWithGrantScope]:
// the child's session ID, or the call's ID and a number without a
// recording, which the kit records as the conversation's child, so
// [Kit.RevokeSkillGrants] ends whatever was granted under it with the
// conversation, a front's set as well as a skill's; the kit forgets the
// scope again when the call is over and nothing is held under it. A
// skill its parent
// read, or a set granted under the conversation's scope, grants the
// child's calls nothing, and under [WithSkillGrants] a skill the child
// reads is the child's alone, ended with its conversation's next
// message; see [WithSkillGrants]. Those
// bindings are the reason this option exists rather than the child
// going in through [WithTools]: the recorder does not exist until [New]
// has opened the session, so a product doing this by hand reaches for
// [WithDeferredTools] and a nil check.
//
// With a recorder of the kit's own ([WithSession], [WithResumedSession],
// [WithRecorder]) the kit also gives the child that recorder's loader,
// childagent.WithRecord with [session.Recorder.ChildRecord], read from
// the recorder the parent's run records into, so the tool reports
// itself keyed and a call that was in flight when the process stopped
// is run again under its key after a restart: the child continues its
// session from the record rather than starting afresh, its call the
// policy was deciding goes back to its BeforeToolCall, so under
// childagent.WithAskParent the question open at the stop is asked
// again under the same parent call, and its run links its grant scope,
// which names its session, to the conversation again. A host gets the
// answers that run it again from session.ReplayAnswers over
// [Kit.Session] and the config's tools, and passes them to
// [Control.Resume]. A call whose child the record does not hold fails
// with childagent.ErrNoRecord, the outcome unknown. A kit with no
// recorder of its own, serving each conversation under
// [ContextWithRecorder], does not bind it, since a call run again with
// no recorder on its context would start the child afresh and repeat
// its work; such a front passes childagent.WithRecord through [ChildAgentOptions] with
// a loader that reads [RecorderFromContext].
//
// opts are the kit's choices for the child: [ChildParts],
// [ShareGrantScope], and [ChildAgentOptions], which passes
// agentturn/tools/agent's own options to the child's tool. Those are
// applied after the kit's, so a childagent.WithObserver or
// childagent.WithRunContext given through it still wins (an observer of the
// product's keeps the child's scope until RevokeSkillGrants, since the
// kit then cannot see the child's runs end), and a run context of the
// product's that does not give the child a grant scope leaves it under
// its parent's, without the kit's other bindings. A child meant to share
// its conversation's grants is offered with [ShareGrantScope], which
// keeps them.
//
// The kit cannot do the same for the parent's own run, whose context
// is the host's: a host that wants the parent's memory writes to name
// its session prompts with agentmemory.WithSession(ctx, kit.SessionID()).
//
// The child's instructions are cfg's, one string the kit does not
// touch, unless [ChildParts] is given: a child that should see the
// conversation's memory, its AGENTS.md or another of the kit's parts
// takes them through it, composed with [Kit.ChildConfig], each part
// recorded with its source and trust.
//
// The child is an ordinary [agenttool.Tool] in every other way: it
// joins the set where [WithTools] puts it, under the source label
// "WithChildAgent #<n> <name>" a [WithToolFilter] or a [WithToolWrap]
// reads, the policy filters it, and a name it shares with another tool
// is a [Conflict].
//
//	agentkit.WithChildAgent(exploreCfg,
//		agentkit.ChildParts(agentkit.PartMemory),
//		agentkit.ChildAgentOptions(childagent.WithAskParent()))
func WithChildAgent(cfg agentturn.Config, opts ...ChildOption) Option {
	var c childSettings
	for _, o := range opts {
		if o != nil {
			o(&c)
		}
	}
	return func(s *settings) {
		s.deferTools = append(s.deferTools, deferred{
			kind: "WithChildAgent",
			name: cfg.Name,
			fn: func(k *Kit) ([]agenttool.Tool, error) {
				cfg := cfg
				if len(c.parts) > 0 {
					var err error
					if cfg, err = k.ChildConfig(cfg, c.parts...); err != nil {
						return nil, err
					}
				}
				// The child's requests are handed back the presentations
				// of the child's own path, by the recorder of the run that
				// makes them, when it has one.
				cfg.PresentRequest = agentturn.ChainPresentRequest(k.presentRecorded, cfg.PresentRequest)
				// A fresh slice: appending to the caller's options would
				// grow their array and make two child agents share it.
				all := make([]childagent.Option, 0, len(c.opts)+3)
				all = append(all,
					childagent.WithObserver(k.observeChildCall),
					childagent.WithRunContext(k.childContext(c.share)))
				if k.rec != nil {
					// The record the observer writes is the one a call run
					// again under its key continues the child from (#124).
					all = append(all, childagent.WithRecord(k.childRecord))
				}
				all = append(all, c.opts...)
				return []agenttool.Tool{k.childTool(childagent.New(cfg, all...))}, nil
			},
		})
	}
}

// WithPolicy builds a policy engine from p and the matchers, and wires
// its tool filter and its BeforeToolCall hook. Use [Kit.Engine] to
// reach the engine a front needs for Deferred and Release.
//
// The kit gives the engine three options ahead of opts:
//
//   - [agentpolicy.WithToolsFor] with [Kit.LookupToolFor], the union the
//     decision's own run was offered at its last turn, so a call ahead
//     of a confined command in one batch is not held for a sibling the
//     engine could not see, and runs whose tool lists differ each read
//     their own. The union does not exist when the engine is built, so
//     a product cannot hand it in; an agentpolicy.WithTools or
//     WithToolsFor in opts replaces the kit's.
//   - [agentpolicy.WithObserver]: it records each verdict into the
//     run's recorder, the one [ContextWithRecorder] put on its context
//     or the kit's own, and hands it to [WithVerdictObserver]. The
//     engine keeps every observer it is given, so an
//     agentpolicy.WithObserver in opts runs beside the kit's, after it,
//     and the recording stays either way.
//   - [agentpolicy.WithHooks] with the [WithBeforeToolCall] hooks, which
//     the engine folds into its decision before the batch hold.
func WithPolicy(p agentpolicy.Policy, matchers map[string]agentpolicy.ToolMatcher, opts ...agentpolicy.Option) Option {
	return func(s *settings) {
		s.policy, s.matchers, s.policySet = p, matchers, true
		s.engineOpts = append(s.engineOpts, opts...)
	}
}

// WithEngine uses an engine the product built. It is [WithPolicy] for a
// product that needs the engine before the kit exists, and the two are
// mutually exclusive. The kit cannot give an engine it did not build
// options, so its verdicts are recorded only if the product's own
// observer records them, it reads siblings' tools only if the product
// passed agentpolicy.WithToolsFor with [Kit.LookupToolFor], and the
// [WithBeforeToolCall] hooks are chained after it rather than folded
// into it; a product that wants them held with their siblings passes
// them to the engine with [agentpolicy.WithHooks] instead.
func WithEngine(e *agentpolicy.Engine) Option {
	return func(s *settings) { s.engine = e }
}

// WithGuards adds output and input guards. Each one runs on the request
// before it is sent, on each assistant message as it completes, and on
// the turn, through a [guard.Chain]'s BeforeModelCall, OutputGuard and
// ShouldStopAfterTurn.
//
// Before the request is checked whole, each instructions part is
// checked on its own, as a [guard.Input] carrying that part's text and
// no items, so a guard that rewrites instructions, [guard.Redact] for
// one, rewrites the part the text is in and [Kit.Parts] holds what was
// sent. The whole request, its items and the joined instructions, is
// then checked as before, which is where a guard that measures the
// whole, [guard.Limit], has its say. A guard therefore sees each part's
// text twice, once alone and once joined.
//
// [New] runs the same per-part pass over its own render, so
// [agentturn.Config.Instructions] is the text the guards leave, and the
// config entry a recorder settles at a run's start, before any hook has
// run, carries nothing a guard kept from the model. A guard that refuses
// a part there is an error from New. That pass has no observer, since
// there is no run to record under; the first turn's pass reports the
// same verdicts.
//
// A refusal names the part, "instructions/<id>", in New's error and in
// a turn's, so a line saved to memory and the same line in AGENTS.md are
// told apart.
//
// The chain's observer records each verdict that blocked or gave a
// reason into the run's recorder, when there is one, and hands every
// verdict to [WithVerdictObserver].
//
// [WithInstructionBudget] measures the parts before the guards run, so
// a guard that makes a part longer, a redaction whose placeholder is
// longer than the secret, can send instructions over the budget.
func WithGuards(gs ...guard.Guard) Option {
	return func(s *settings) { s.guards = append(s.guards, gs...) }
}

// WithVerdictObserver is told every verdict the policy engine the kit
// built and the guards reach, after the kit has recorded it. It is the
// product's observer, for a front that shows the policy at work; the
// kit binds the recording itself. It is the one way to see the guards'
// verdicts, since the kit builds their chain. The engine's verdicts
// also reach an agentpolicy.WithObserver passed to [WithPolicy], so a
// product that passes both is told each engine verdict twice.
//
// With a recorder, the kit's or one a front put on the run's context
// with [ContextWithRecorder], the kit writes each of the engine's
// verdicts, and each guard verdict that blocked or gave a reason,
// through [session.Recorder.Annotate] under [agentpolicy.VerdictNS], in
// the shape [agentpolicy.Verdict.Record] gives. A guard's bare allow is
// not written, as a hook's allow with no reason is not: a guard runs on
// every part and every message, and recording its silence would
// outweigh the run.
//
// fn must not call [Kit.RevokeSkillGrants], [Kit.RegrantSkills] or
// [Control.ContinueFrom]. A rule change, a skill read's grant or a
// revocation, returns once its verdicts have reached the observers
// (agentpolicy v0.0.20), and the kit holds its grant lock across it, so
// fn calling one of them waits on the lock, the change waits on fn, and
// neither returns.
func WithVerdictObserver(fn func(context.Context, agentpolicy.Verdict)) Option {
	return func(s *settings) { s.verdicts = fn }
}

// WithSession starts a session from h and records the run into it. The
// recorder subscribes through [Kit.Attach]; the store stays the
// caller's to sync, release and close.
//
// Every agent built from the kit is attached to it, or prompted under
// [ContextWithRecorder] with a recorder of its own. A run that is
// neither is one the session does not record, and the kit writes none
// of its memory renders there: a record with no run around it would be
// read as another run's. Such a run's memory_save, held for approval
// and approved after a restart, is refused, since no session holds the
// render it was composed from; in the process that rendered it, it is
// based on that render as any run's is.
//
// The recorder is opened with [session.WithInstructionsParts] bound to
// [Kit.PartsFor], ahead of opts, so its config entries carry the
// instructions as [Kit.Parts] and what the layers left out as
// instructions_omitted. A session.WithInstructionsParts in opts
// replaces the kit's. It is opened with [session.WithReopened] too,
// ahead of opts, so [Kit.Session] is the session the store opened again
// after an append it reported with Reopen; one in opts replaces the
// kit's, as [Kit.Session] says.
func WithSession(store agentsession.Store, h agentsession.Header, opts ...session.Option) Option {
	return func(s *settings) {
		s.sessionStore, s.sessionHeader, s.sessionSet = store, h, true
		s.sessionResume = false
		s.sessionOpts = append(s.sessionOpts, opts...)
	}
}

// WithResumedSession continues the session with the given ID at its
// leaf, through [session.Resume]. [Kit.Session] then holds the session,
// and [Kit.AgentOptions] seeds an agent with it: [session.AgentOptions],
// the transcript with the items the filter kept from the model put
// back, which Context().Items leaves out, the model each reasoning item
// came from, so a request to another model leaves the earlier one's
// out, and the calls pending at the leaf. The recorder takes the kit's
// parts, and every agent built from the kit is attached to it or
// prompted under [ContextWithRecorder], as under [WithSession]. Under [WithSkillGrants], the grants the
// session's skill reads made are granted again, under the session's
// conversation or, when the front scopes its conversations itself, the
// scope [New]'s context carries, which is the one its runs pass
// [agentpolicy.ContextWithGrantScope], since the session does not
// record it; and under
// [WithCompaction] the fold backs off from the last fold that failed on
// the session's path.
func WithResumedSession(store agentsession.Store, id string, opts ...session.Option) Option {
	return func(s *settings) {
		s.sessionStore, s.sessionID, s.sessionSet = store, id, true
		s.sessionResume = true
		s.sessionOpts = append(s.sessionOpts, opts...)
	}
}

// WithRecorder records into a recorder the product opened, for a kit
// built where the recorder already exists: under an evaluation
// runner's configuration function, which hands it the recorder that
// writes the task, or inside a parent's [WithDeferredTools]. Everything
// the kit binds to a session it binds to rec: [agentturn.Config.ToolRecorder],
// the fold, a child agent, the memory manifest and the verdicts.
//
// The kit opens nothing and attaches nothing: [Kit.Attach] is a no-op,
// since the recorder's owner attaches it, and [Kit.Session] and
// [Kit.Transcript] are empty, since the owner seeded the agent. The
// recorder's options were the owner's to choose, so the kit cannot
// give it its parts; an owner that wants them passes
// session.WithInstructionsParts with a function that calls
// [Kit.PartsFor] on the kit it is about to build. It is mutually
// exclusive with [WithSession] and [WithResumedSession], and a nil rec
// is no recorder.
func WithRecorder(rec *session.Recorder) Option {
	return func(s *settings) { s.recorder = rec }
}

// WithCompaction folds the transcript with the model the kit was given
// when it grows past budget tokens. A budget of 0 or less is no budget:
// nothing folds for the transcript's size, and only a fold asked for,
// by [Control.Compact] or by the loop's retry after a context-length
// refusal, is made (agentturn v0.0.41). [Kit.SetCompactionBudget]
// changes the budget while the conversation goes on, and
// [Kit.SetCompactionBudgetFor] gives one conversation of the kit's a
// budget of its own. When a session is
// recorded, the fold is recorded with it, the budget it was made under
// and the model it asked among its members. Each summary request names
// the model the request being folded for names, and is asked under that
// request's reasoning, [compact.WithModelOfRequest] ahead of opts, so a
// model the host switches mid-session, by [agentturn.Agent.SetConfig],
// writes the next summary; the summary is still sent to the model the
// kit was given, which names models as the agent's requests do.
//
// The kit records the fold through a compact.WithOnFold of its own,
// ahead of opts, whether or not there is a session, since the recorder
// may arrive on a run's context, [ContextWithRecorder], after New.
// compact.WithOnFold adds a callback, so one in opts is called too,
// after the fold is recorded. [WithFoldObserver] is the kit's own way
// to hear of a fold, with or without a session.
//
// The summary request is sent under the reasoning of the request being
// folded for: a thinking model left at its server's default reasons
// through the summary's cap and answers no text, which fails every
// fold. So for an agent at effort low or above the summary is asked at
// that effort, and a thinking model spends part of the summary's cap,
// half the budget, reasoning before it writes: the fold succeeds, later
// and thinner, and nothing reports it. A product whose agent thinks
// passes a [compact.WithRequest], which edits the summary request after
// the reasoning is taken:
//
//	agentkit.WithCompaction(budget, compact.WithRequest(func(r *openresponses.Request) {
//		r.Reasoning = openresponses.ReasoningConfig{Effort: openresponses.ReasoningEffortNone}
//	}))
//
// or the lowest effort its provider accepts. The kit does not pick a
// lower effort itself because it does not know that floor: several
// reasoning models refuse none, and a fold that succeeds thinner today
// would then fail every time. A [compact.WithModel] in opts pins the
// summary's model and takes no reasoning from the request; a
// compact.WithRequest in opts sets it there. Under [WithCompactionModel]
// the kit names the agent's model as it was at New, [compact.WithModel],
// and passes no reasoning at all, since the product chose that model
// knowing it and a configuration meant for the agent's model may be
// refused by, or wasted on, another; a compact.WithModel and a
// compact.WithRequest in opts set them there.
//
// With a session [New] resumed, the last fold that failed on its path,
// [session.CompactOptions], is passed after opts, so a restart does not
// ask again for a summary that failed before it. Under [WithRecorder] or
// [ContextWithRecorder] the kit does not know the session when it
// builds the fold, and the product passes session.CompactOptions in opts.
func WithCompaction(budget int, opts ...compact.Option) Option {
	return func(s *settings) {
		s.compactSet, s.compactLocal = true, true
		s.compactOpts = append(s.compactOpts, compact.WithBudget(budget))
		s.compactOpts = append(s.compactOpts, opts...)
	}
}

// WithFoldObserver is told of each fold compaction makes, after the
// recorder has written it when a session is recorded. It hears a fold
// that failed as well as one that folded: since agentturn v0.0.13 a
// summary no smaller than what it folds, one cut short, or one with no
// text fails the fold quietly, with [compact.Fold] Err set and no
// Summary, and the transcript is sent whole. A front that says the
// model has forgotten a detail says it only for a fold whose Err is
// nil. It has no effect without [WithCompaction] or [WithCompactor]. A
// later call replaces an earlier one.
func WithFoldObserver(fn func(context.Context, compact.Fold)) Option {
	return func(s *settings) { s.foldObserver = fn }
}

// WithCompactionModel folds with a model other than the agent's, which
// is how a cheap model summarises for an expensive one. It stays the
// summary's writer whatever model the agent is switched to. The summary
// request names the agent's model as it was at [New] unless a
// compact.WithModel in [WithCompaction]'s options names another, and
// carries no reasoning unless a compact.WithRequest there sets one;
// see there.
func WithCompactionModel(m openresponses.Streamer) Option {
	return func(s *settings) { s.compactSet, s.compactModel = true, m }
}

// WithCompactor folds through a compactor the product built, a
// provider's compaction endpoint, when the transcript grows past budget
// tokens. It is [WithCompaction] with the fold made elsewhere, and
// takes the same budget, where 0 is again no budget,
// [Kit.SetCompactionBudget] and [Kit.SetCompactionBudgetFor] included,
// and the same default: every
// request names the model of the request being folded for,
// [compact.WithModelOfRequest] ahead of opts, so a compact.WithModel in
// opts still wins. The fold is recorded, and
// [WithFoldObserver] told, as under WithCompaction, and a
// compact.WithOnFold in opts is called after the recording as there.
//
// A compactor and a local summary are two ways to fold, so [New]
// refuses WithCompactor beside WithCompaction or
// [WithCompactionModel].
func WithCompactor(c compact.Compactor, budget int, opts ...compact.Option) Option {
	return func(s *settings) {
		s.compactSet, s.compactor = true, c
		s.compactOpts = append(s.compactOpts, compact.WithBudget(budget))
		s.compactOpts = append(s.compactOpts, opts...)
	}
}

// WithBeforeTurn adds a hook to the start of each turn. Several are
// joined with [agentturn.ChainBeforeTurn], in the order given.
func WithBeforeTurn(fn func(context.Context, agentturn.TurnStartInfo) (openresponses.Items, error)) Option {
	return func(s *settings) { s.beforeTurn = append(s.beforeTurn, fn) }
}

// WithBeforeModelCall adds a hook on the built request. It runs after
// the kit's own: after memory has re-rendered the instructions and
// after the guards have seen them.
func WithBeforeModelCall(fn func(context.Context, *openresponses.Request) error) Option {
	return func(s *settings) { s.beforeModelCall = append(s.beforeModelCall, fn) }
}

// WithBeforeToolCall adds a policy on each tool call. Decisions fold
// deny over ask over allow, as [agentturn.ChainBeforeToolCall]
// describes.
//
// With [WithPolicy] the hooks are folded into the engine's own decision
// through [agentpolicy.WithHooks], so a hook that asks about a call
// holds the call's siblings with it, and a hook that blocks a call the
// policy asked about leaves nothing held. The engine reads a call's
// siblings to decide whether to hold it, so a hook may be called for a
// call before the loop hands it that call, and more than once: it must
// decide a call the same way each time it is asked, reading the call
// from its [agentturn.ToolCallInfo] and not from the context, which
// then carries the call being decided rather than the sibling. A hook
// that asks a person is asked before the batch runs. Without a policy,
// or with [WithEngine], they are chained after the engine's hook.
func WithBeforeToolCall(fn func(context.Context, agentturn.ToolCallInfo) (*agentturn.ToolDecision, error)) Option {
	return func(s *settings) { s.beforeToolCall = append(s.beforeToolCall, fn) }
}

// WithAfterToolCall adds a hook that may replace a tool's result.
// Several are joined with [agentturn.ChainAfterToolCall], in the order
// given: each sees the result as the hooks before it left it, a hook
// returning no override passes the result on unchanged, and the first
// error stops the chain. A nil fn is passed over, so it does not clear
// an earlier hook. The kit adds no hook of its own here.
func WithAfterToolCall(fn func(context.Context, agentturn.ToolResultInfo) (*agentturn.ToolOverride, error)) Option {
	return func(s *settings) { s.afterToolCall = append(s.afterToolCall, fn) }
}

// WithToolElicitor sets the elicitor a tool's question to the user
// reaches mid-call, an MCP server's elicitation among them, as
// [agentturn.Config.ToolElicitor]. With a recorder, the kit's or the
// one on the run's context, the kit puts that recorder's
// [session.Recorder.Elicitor] around fn, so each question and its
// answer are written under the call that asked; by
// names who answers, in the session format's words, such as
// [agentpolicy.ByHuman]. Without the option the field stays nil and an
// elicitor on the prompt's context applies.
//
// An MCP client offers the server elicitation only when dialed with
// [mcpclient.WithElicitation], so with this option set the kit dials
// every server [WithMCP] and [WithMCPTransport] name with it, ahead of
// their own options.
func WithToolElicitor(by string, fn agenttool.Elicitor) Option {
	return func(s *settings) { s.elicitBy, s.elicitor = by, fn }
}

// WithQuestionEvents says the questions a tool asks the user mid-call,
// a tool's own, a nested call the policy asks about and an MCP
// server's elicitation, are put as agentturn events and answered
// through [Kit.Control]: the kit's config carries an elicitor that asks
// the Control of the run the question comes from, through its agent's
// [agentturn.Agent.QuestionElicitor], so one kit serving several
// conversations puts each one's questions to its own subscribers. The
// kit dials every server [WithMCP], [WithMCPTransport] and
// [Kit.AddMCP] name with [mcpclient.WithElicitation], as it does under
// [WithToolElicitor], so a server is offered elicitation. MCP carries
// no note with an answer, so what the user said with one is recorded
// and never sent to the server. A run that carries no Control, one
// started on an agent directly, asks nobody: its questions are answered
// cancelled, by the policy.
//
// A question so put waits for its answer, so a host turns this on when
// someone attends its subscribers. Without it, and without
// WithToolElicitor, a tool's questions go unasked, agentturn's default,
// and a host with nobody to answer never waits on one; one that answers
// by rule passes WithToolElicitor(agentsession.ByPolicy, fn).
//
// It is refused beside [WithToolElicitor], which answers in process:
// the questions go to one or the other.
func WithQuestionEvents() Option {
	return func(s *settings) { s.questionEvents = true }
}

// WithKeptOutputs makes o the store of kept tool outputs on every run
// a [Control] drives ([Control.RunContext] puts it there with
// [agenttool.ContextWithOutputs]), so harness.Cap keeps what it cuts
// in it and harness.ReadOutput reads it back. [SessionOutputs] keeps
// them in the run's own session. A product that drives the agent
// itself puts o on the run's context the same way.
func WithKeptOutputs(o agenttool.Outputs) Option {
	return func(s *settings) { s.outputs = o }
}

// WithOutputGuard adds a guard on each assistant message, after the
// guards [WithGuards] added. Each sees what the one before it left.
func WithOutputGuard(fn func(context.Context, agentturn.OutputInfo) (*openresponses.Message, error)) Option {
	return func(s *settings) { s.outputGuard = append(s.outputGuard, fn) }
}

// WithShouldStopAfterTurn adds a reason to end a run after a turn,
// after the policy's. The chain stops at the first hook that stops the
// run, so the error on RunEnd says which one fired.
func WithShouldStopAfterTurn(fn func(context.Context, agentturn.TurnInfo) (bool, error)) Option {
	return func(s *settings) { s.shouldStop = append(s.shouldStop, fn) }
}

// WithTransform sets the product's transcript transform. With
// compaction as well, the two are joined with
// [agentturn.ChainTransform], the product's first, so the fold is over
// what the product shaped. Setting it twice keeps the second.
func WithTransform(fn func(context.Context, agentturn.Transcript) (agentturn.Transcript, error)) Option {
	return func(s *settings) { s.transform = fn }
}

// WithPresentRequest adds a hook the loop calls last on every request it
// builds or revises, agentturn's Config.PresentRequest: where a request
// is given the presentations a host holds for items it sends, such as a
// late output or an event. The kit sets the hook of the recorder of the
// conversation the request is for first,
// [github.com/ChristopherDavenport/agentturn/session.Recorder.PresentRequest]
// of the one [ContextWithRecorder] put on the run's context, else the
// kit's own, which hands back the presentations recorded for the path,
// and joins fn after it with [agentturn.ChainPresentRequest], so fn sees
// the request with those on it. Several are joined in the order given. A nil
// fn is passed over.
func WithPresentRequest(fn func(context.Context, *openresponses.Request)) Option {
	return func(s *settings) { s.presentRequest = append(s.presentRequest, fn) }
}

// WithFilter sets the filter that drops app-only items before each
// model call. nil, the default, means [agentturn.DefaultFilter]. A
// filter of the host's own must keep the items of type
// agenttool:event and agenttool:event_gap, which are how an event and a
// note that events were lost reach the model; [agentturn.DefaultFilter]
// and [agentturn.VisibleFilter] keep both.
func WithFilter(fn func(agentturn.Transcript) agentturn.Transcript) Option {
	return func(s *settings) { s.filter = fn }
}

// observeChild is the observer WithChildAgent gives a child: the Observe
// of the recorder the parent's run records into, or nothing without one.
func (k *Kit) observeChild(ctx context.Context, ev agentturn.Event) {
	if rec := k.recorderFor(ctx); rec != nil {
		rec.Observe(ctx, ev)
	}
}

// childCall is what the kit keeps of one call of a [WithChildAgent] child's
// tool, [Kit.childTool]: the grant scope its run context linked under
// the conversation's, claimed by the first run context made under the
// call, the call's own, so a detached grandchild's, made on its
// parent's run context, does not take it; and the call's runs as the
// kit's observer sees them. Once the call has returned, and no run of
// the child is in flight, [Kit.endChildCall] forgets the scope unless
// the child's last run stopped on a held call or the engine holds a set
// under it.
type childCall struct {
	mu            sync.Mutex
	claimed       bool
	parent, scope string
	// seen is set when the kit's observer saw a run start: a product's
	// childagent.WithObserver in its place leaves the scope linked, since
	// a detached run's end could not be told from its call's return.
	seen     bool
	running  int
	returned bool
	held     bool
}

type childCallKey struct{}

// claim records the scope the call's run context linked, once.
func (c *childCall) claim(parent, scope string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.claimed {
		c.claimed, c.parent, c.scope = true, parent, scope
	}
}

// over reports whether the call has returned, its runs have ended and
// the last did not stop on a held call, with the scope to forget.
func (c *childCall) over() (parent, scope string, ok bool) {
	return c.parent, c.scope, c.returned && c.seen && c.running == 0 && !c.held && c.scope != ""
}

// childTool is a [WithChildAgent] child's tool as the kit offers it: the
// same tool, [agenttool.Wrap], whose calls each carry a [childCall], so
// the scope a call linked is forgotten when the call is over.
func (k *Kit) childTool(t agenttool.Tool) agenttool.Tool {
	return agenttool.Wrap(t, func(ctx context.Context, call agenttool.Call) (agenttool.Result, error) {
		c := &childCall{}
		res, err := t.Execute(context.WithValue(ctx, childCallKey{}, c), call)
		c.mu.Lock()
		c.returned = true
		c.mu.Unlock()
		k.endChildCall(c)
		return res, err
	})
}

// observeChildCall is the observer [WithChildAgent] gives a child: the
// recording [Kit.observeChild] makes, and the call's runs, counted so
// the call's scope is forgotten when the last ends after the call
// returned, as a detached child's does.
func (k *Kit) observeChildCall(ctx context.Context, ev agentturn.Event) {
	k.observeChild(ctx, ev)
	c, ok := ctx.Value(childCallKey{}).(*childCall)
	if !ok {
		return
	}
	switch e := ev.(type) {
	case *agentturn.RunStart:
		c.mu.Lock()
		c.seen = true
		c.running++
		c.mu.Unlock()
	case *agentturn.RunEnd:
		c.mu.Lock()
		if c.running > 0 {
			c.running--
		}
		c.held = e.Reason == agentturn.ReasonInputRequired
		c.mu.Unlock()
		k.endChildCall(c)
	}
}

// endChildCall forgets the scope of a child's call that is over when
// nothing is linked or held under it, [childScopes.unlink]: the
// conversation would otherwise keep an entry per child run for as long
// as it is not ended, for a front that never calls RevokeSkillGrants.
// A run of the child again, a call run again under its key, links it
// again. A set a front makes under the scope after that is the front's
// to revoke, with [agentpolicy.Engine.RevokeScope].
func (k *Kit) endChildCall(c *childCall) {
	c.mu.Lock()
	parent, scope, ok := c.over()
	c.mu.Unlock()
	if !ok {
		return
	}
	if k.scopes.unlink(parent, scope, k.holdsNoSet) && k.grants != nil {
		k.grants.forget([]string{scope})
	}
}

// holdsNoSet reports whether the engine holds no set under scope: the
// sets a decision under it consults are the unscoped ones alone. The
// unscoped ones are read on both sides, so a set activated between the
// reads reads as held.
func (k *Kit) holdsNoSet(scope string) bool {
	if k.engine == nil {
		return true
	}
	none := agentpolicy.ContextWithGrantScope(context.Background(), "")
	before := len(k.engine.GrantsFor(none))
	under := len(k.engine.GrantsFor(agentpolicy.ContextWithGrantScope(context.Background(), scope)))
	return under == before && len(k.engine.GrantsFor(none)) == before
}

// childRecord is the loader WithChildAgent gives a child under a kit
// with a recorder of its own, childagent.WithRecord: the
// [session.Recorder.ChildRecord] of the recorder the parent's run
// records into, the one [ContextWithRecorder] put on its context or the
// kit's, which is the recorder [Kit.observeChildCall] wrote the child
// into.
func (k *Kit) childRecord(ctx context.Context, call agenttool.Call, cfg agentturn.Config) (*childagent.Record, error) {
	return k.recorderFor(ctx).ChildRecord(ctx, call, cfg)
}

// childContext is the run context WithChildAgent gives a child: the
// ChildContext of the recorder the parent's run records into, which
// puts the child's session ID on the context under the session
// package's key, and, with memory configured, the same ID under
// agentmemory's, since the memory journal reads its own key and neither
// package imports the other. The child run
// also has a grant scope of its own, under its conversation's,
// [agentpolicy.ContextWithGrantScope]: the child's session ID, or the
// call's with a number of the kit's without a recording, so a set
// granted under the conversation's scope, a person's "allow for this
// session" or a skill the parent read, does not decide the child's
// calls, and what the child is granted is not the parent's. Under
// [WithSkillGrants] the context also says whose child it is, and which
// user message its grants are bound to, the parent's, so the
// conversation's next message ends them. Under share, [ShareGrantScope],
// the child keeps the conversation's scope instead, and nothing is
// linked.
func (k *Kit) childContext(share bool) func(ctx context.Context, callID string) context.Context {
	return func(ctx context.Context, callID string) context.Context {
		parentCtx := ctx
		rec := k.recorderFor(ctx)
		if rec != nil {
			ctx = rec.ChildContext(ctx, callID)
		}
		out := k.childRun(parentCtx, ctx, rec, callID, share)
		if c, ok := parentCtx.Value(childCallKey{}).(*childCall); ok && !share {
			c.claim(k.GrantScope(parentCtx), agentpolicy.GrantScopeFromContext(out))
		}
		return out
	}
}

// childRun is what the kit adds to a child's run context ctx, made from
// parentCtx by rec, or by no recorder: the child's session ID under
// agentmemory's key, and a grant scope of its own, as
// [Kit.childContext] says, or the conversation's under share,
// [ShareGrantScope], linked to nothing. name stands for the child in the
// scope when no session names it.
func (k *Kit) childRun(parentCtx, ctx context.Context, rec *session.Recorder, name string, share bool) context.Context {
	ctx = context.WithValue(ctx, runKitKey{}, k)
	callID := name
	child := ""
	if id := session.SessionIDFromContext(ctx); rec != nil && id != "" {
		child = id
		if k.memory {
			ctx = agentmemory.WithSession(ctx, id)
		}
	}
	parent := k.GrantScope(parentCtx)
	if share {
		// The conversation's scope, put on the context so the child's
		// session ID, which ChildContext put there, does not name one.
		ctx = agentpolicy.ContextWithGrantScope(ctx, parent)
	} else {
		if child == "" {
			// Not the call's ID alone: a provider that numbers its calls the
			// same every turn would put two children of one message in one
			// scope.
			child = callID + "#" + strconv.FormatUint(k.childSeq.Add(1), 10)
		}
		scope := parent + childSep + child
		ctx = agentpolicy.ContextWithGrantScope(ctx, scope)
		// Linked with or without skill grants: a front may grant under the
		// child's scope, and RevokeSkillGrants ends it with the conversation.
		k.scopes.link(parent, scope)
	}
	if k.grants == nil {
		return ctx
	}
	if m, ok := k.markFor(parentCtx); ok {
		ctx = context.WithValue(ctx, parentMarkKey{k}, m)
	}
	return ctx
}
