package agentkit

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/ChristopherDavenport/agentmemory"
	"github.com/ChristopherDavenport/agentskill"
	"github.com/ChristopherDavenport/agentsmd"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/openresponses"
)

// PartAgentsMDPerson is, under [WithDefinition], the part of the person's own
// files, those [WithAgentsMD]'s agentsmd.Options.Extra names and
// [WithProjectAgentsMD] does not say are the project's, apart from the
// project's files, agentsmd.PartID. [WithOrder] places the two by
// agentsmd.PartID, the person's first.
const PartAgentsMDPerson = agentsmd.PartID + "-person"

// AllSkills in [Definition.Skills] is every skill the host has, one learned
// later among them. [Definition.Within] never lets it through: it is for
// the host to write in the definition of an agent nobody made.
const AllSkills = "*"

// Definition is one agent, written down: who it is and what it has, by
// name, of what a host has. It holds no secret, connection, function or
// permission, so it can be kept in a file and sent to another process.
//
// A field left out gives nothing: an agent with no Tools has none.
type Definition struct {
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`

	// Model and Effort are for the host, which finds the model, passes it
	// with [WithModel] and [WithReasoning], and need not take them. [New]
	// does not read them.
	Model  string                        `json:"model,omitempty"`
	Effort openresponses.ReasoningEffort `json:"effort,omitempty"`

	// Instructions is the agent's own prompt, [PartProduct].
	Instructions string `json:"instructions,omitempty"`
	// Parts are the host's parts the agent is shown: the ids of [WithPart],
	// and, of [WithAgentsMD], agentsmd.PartID for the project's files and
	// [PartAgentsMDPerson] for the person's. The skills', memory's and
	// servers' parts come with those.
	Parts []string `json:"parts,omitempty"`

	// Tools are tools by name, of any source but skills and memory, whose
	// tools come with those. A server's tool can be named without its server.
	// A tool that runs another agent, [WithChildAgent]'s or one of
	// [WithDeferredTools], leads to an agent this definition does not bound.
	Tools []string `json:"tools,omitempty"`
	// Servers are MCP servers by name, a label less its "mcp:". One brings
	// all its tools, now and later, its instructions and its resources.
	Servers []string `json:"servers,omitempty"`
	// Skills are skills by the name the catalogue lists them under
	// (agentskill.Skill.ListedName), or [AllSkills].
	Skills []string `json:"skills,omitempty"`

	// Memory are the scopes the agent reads and writes, MemoryRead those it
	// only reads, whether or not Memory names them too. The block shows both,
	// and every memory tool is over them alone; with none to write there are
	// no tools that write. An archive of the host's, [WithMemoryArchive], can
	// be in either and stays one: the tools reach it and the block, which
	// never shows it, does not.
	Memory     []agentmemory.Scope `json:"memory,omitempty"`
	MemoryRead []agentmemory.Scope `json:"memory_read,omitempty"`

	// MaxTurns bounds a run, 0 for no bound of its own.
	MaxTurns int `json:"max_turns,omitempty"`
}

// Within is d as an agent maker describes may have it: the narrower of the
// two. What maker lacks is left out, not refused, since narrowing is also
// how one definition is made of another, an outsider's of the person's; a
// maker that asked for it is told by its host, which compares d with the
// result. d keeps who it is: its name, description, instructions, model and
// effort say nothing of what it may do.
//
//   - Parts: those maker has.
//   - Tools: those maker has, or that are a tool of a server maker has,
//     "mcp__<server>__<tool>". A name that two servers could have made, one
//     with "__" or a "_" at an end in either half, is let through by no server.
//     It is the server's of that name: [New] refuses one whose tools have
//     another prefix, and takes such a tool from no other source.
//   - Servers: those maker has. A maker with single tools of a server does
//     not have the server, whose name would bring the rest.
//   - Skills: those maker has, by name. [AllSkills] in maker lets each name
//     through; in d it names none, so an agent that was made has a closed list.
//   - Memory: a scope maker writes; one maker only reads is read.
//   - MaxTurns: the lower bound.
//
// Nothing passes that maker lacks, so an agent is within every maker above
// it as long as the maker given is the one narrowed, never as it was written.
func (d Definition) Within(maker Definition) Definition {
	out := d
	out.Parts = keep(d.Parts, func(p string) bool { return slices.Contains(maker.Parts, p) })
	out.Tools = keep(d.Tools, func(t string) bool {
		return slices.Contains(maker.Tools, t) ||
			slices.ContainsFunc(maker.Servers, func(s string) bool { return toolOf(s, t) })
	})
	out.Servers = keep(d.Servers, func(s string) bool { return slices.Contains(maker.Servers, s) })
	out.Skills = keep(d.Skills, func(s string) bool {
		return s != AllSkills && (slices.Contains(maker.Skills, s) || slices.Contains(maker.Skills, AllSkills))
	})
	out.Memory = keep(d.Memory, func(s agentmemory.Scope) bool { return d.writes(s) && maker.writes(s) })
	out.MemoryRead = keep(slices.Concat(d.MemoryRead, d.Memory), func(s agentmemory.Scope) bool {
		return (slices.Contains(maker.Memory, s) || slices.Contains(maker.MemoryRead, s)) && !slices.Contains(out.Memory, s)
	})
	if maker.MaxTurns > 0 && (d.MaxTurns <= 0 || d.MaxTurns > maker.MaxTurns) {
		out.MaxTurns = maker.MaxTurns
	}
	return out
}

// writes reports whether the agent writes the scope: one in both lists is
// only read.
func (d Definition) writes(s agentmemory.Scope) bool {
	return slices.Contains(d.Memory, s) && !slices.Contains(d.MemoryRead, s)
}

// keep is a list of its own of the names ok holds of, each once.
func keep[T comparable](names []T, ok func(T) bool) []T {
	var out []T
	for _, n := range names {
		if ok(n) && !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out
}

// serverTool opens the name of an MCP server's tool, "mcp__<server>__<tool>",
// as [DeferredMCP] and the products name them.
const serverTool = "mcp__"

// toolOf reports whether name can only be a tool of server.
func toolOf(server, name string) bool {
	rest, ok := strings.CutPrefix(name, serverTool+server+"__")
	return ok && rest != "" && !strings.Contains("_"+server+"_", "__") && !strings.Contains("_"+rest, "__")
}

// WithDefinition builds the agent d describes out of what the other options
// say the host has:
//
//	kit, err := agentkit.New(ctx, append(host, agentkit.WithDefinition(d))...)
//
// Without it a kit has all of what its options give. With it the kit has
// what d names and no more: the host's own [WithToolFilter] and
// [WithSkillFilter] still hold, and can only take more away. The host says
// who may define what before, with [Definition.Within].
//
// New applies d after every option, wherever it stands among them, and
// refuses a name the host does not have: a part, a skill, a memory scope, a
// server, or a tool. A tool is refused only when nothing on the host could
// still bring it: not one named "mcp__…", one under a server's prefix, or any
// beside a server with no prefix or a [WithToolProvider]. One that never
// comes is not reported; a host that wants to know compares d with
// [Kit.Tools]. [WithName] and [WithInstructions] beside d are refused, since
// d says both; [WithMaxTurns] is a bound d's own can lower. d's Model and
// Effort are not read: the host finds them and passes [WithModel] and
// [WithReasoning].
//
// The options that say how memory is rendered and what its tools do,
// [WithMemoryRender] and [WithMemoryTools], apply to the scopes d has: one
// that needs or gives a scope d does not have, agentmemory.WithInsert,
// WithReadScopes or WithScopeIndex of it, is passed over whole, so a host
// gives one option a scope. New fails if the tools take another all the same.
//
// [WithMemoryServer]'s scopes are chosen among as a store's are, and its server
// is dialed only when d has any memory. A server [WithMCP] or
// [WithMCPTransport] names is dialed whether or not d has it. One that several agents share is given with [WithMCPRemote].
//
// New refuses a server d names, or names a tool of, whose tools are prefixed
// with another name than the server's, "mcp__" apart, since [Definition.Within]
// reads the one for the other. That leaves out one of [WithMCP] or
// [WithMCPTransport] with a prefix, whose label is a number: give it with
// WithMCPRemote. A server with no prefix names its tools itself; one it names
// as another server's, "mcp__<server>__…", comes with the server that has it
// and not by its name.
//
// By hand it is the choice made before the options are: the tools, skill
// sources, scopes and parts d names, and no others, passed to New.
func WithDefinition(d Definition) Option {
	return func(s *settings) { s.definition = &d }
}

// define applies [WithDefinition] to what the other options gave.
func (s *settings) define() error {
	d := s.definition
	if d == nil {
		return nil
	}
	if s.name != "" || s.description != "" || s.instructions != "" {
		return errors.New("agentkit: WithDefinition beside WithName or WithInstructions; the definition says both")
	}
	s.name, s.description, s.instructions = d.Name, d.Description, d.Instructions
	if d.MaxTurns > 0 && (s.maxTurns <= 0 || d.MaxTurns < s.maxTurns) {
		s.maxTurns = d.MaxTurns
	}
	return errors.Join(s.defineParts(), s.defineSkills(), s.defineMemory(), s.defineServers(), s.defineTools())
}

// lacks is the error of the names of what the host does not have, nil for
// none.
func lacks[T ~string](what string, names []T, has func(T) bool) error {
	var missing []string
	for _, n := range names {
		if !has(n) {
			missing = append(missing, fmt.Sprintf("%q", string(n)))
		}
	}
	if len(missing) == 0 {
		return nil
	}
	return fmt.Errorf("agentkit: WithDefinition: the host has no %s %s", what, strings.Join(missing, ", "))
}

func (s *settings) defineParts() error {
	d := s.definition
	have := s.parts
	s.parts = slices.DeleteFunc(slices.Clone(have), func(p productPart) bool { return !slices.Contains(d.Parts, p.id) })
	extra, _ := s.agentsMDExtra()
	md, person := s.agentsMDSet, s.agentsMDSet && len(extra) > 0
	s.agentsMDSet = md && slices.Contains(d.Parts, agentsmd.PartID) || person && slices.Contains(d.Parts, PartAgentsMDPerson)
	return lacks("part", d.Parts, func(id string) bool {
		return id == agentsmd.PartID && md || id == PartAgentsMDPerson && person ||
			slices.ContainsFunc(have, func(p productPart) bool { return p.id == id })
	})
}

// agentsMDExtra is agentsmd.Options.Extra as the person's files and the
// project's, one not said to be the project's being the person's.
func (s *settings) agentsMDExtra() (person, project []string) {
	for _, f := range s.agentsMD.Extra {
		if slices.Contains(s.agentsMDProject, f) {
			project = append(project, f)
		} else {
			person = append(person, f)
		}
	}
	return person, project
}

// agentsMDParts are the AGENTS.md files as parts: one of them all, or,
// under a definition, the person's and the project's it names, the person's
// first and charged first to the budgets, as agentsmd reads them, with the
// element around them.
func agentsMDParts(s *settings, limit int64) ([]Part, []Omission, error) {
	if s.definition == nil {
		p, om, err := agentsMDPart(s, limit)
		return single(p), om, err
	}
	var (
		parts   []Part
		omitted []Omission
	)
	files, rendered := s.agentsMD.Budget, s.agentsMD.RenderedBudget
	add := func(id, path string, opts agentsmd.Options) error {
		if !slices.Contains(s.definition.Parts, id) {
			return nil
		}
		one := *s
		opts.Budget, opts.RenderedBudget = files, rendered
		one.agentsMDPath, one.agentsMD = path, opts
		p, om, err := agentsMDPart(&one, limit)
		if err != nil {
			return err
		}
		p.ID = id
		for i := range om {
			om[i].Part = id
		}
		parts, omitted = append(parts, single(p)...), append(omitted, om...)
		if n := int64(len(p.Text)); n > 0 {
			// Nothing left is the least bound there is, as 0 is none.
			files, rendered = spent(files, n), spent(rendered, n)
			if limit > 0 {
				limit = share(limit, limit-n-int64(len(Separator)))
			}
		}
		return nil
	}
	// The person's files are read by path alone, with no project to walk.
	own, project := s.agentsMD, s.agentsMD
	own.Extra, project.Extra = s.agentsMDExtra()
	own.FS, own.Root = embed.FS{}, ""
	if len(own.Extra) > 0 {
		if err := add(PartAgentsMDPerson, ".", own); err != nil {
			return nil, nil, err
		}
	}
	if err := add(agentsmd.PartID, s.agentsMDPath, project); err != nil {
		return nil, nil, err
	}
	return parts, omitted, nil
}

// spent is what is left of an agentsmd budget after n bytes, no budget
// staying none.
func spent(budget, n int64) int64 {
	if budget <= 0 {
		return budget
	}
	return max(1, budget-n)
}

func (s *settings) defineSkills() error {
	d := s.definition
	if len(d.Skills) == 0 {
		s.skillDirs, s.skillSources, s.skillGrants = nil, nil, false
	}
	return nil // the catalogue is not discovered yet: [settings.undefined]
}

func (s *settings) defineMemory() error {
	d := s.definition
	if len(d.Memory)+len(d.MemoryRead) == 0 {
		s.memStore = nil
		return nil
	}
	var writable, shown, archive []agentmemory.Scope
	if s.memStore != nil {
		writable, shown, archive = s.writableScopes(), s.renderScopes(), s.archiveScopes()
	}
	err := errors.Join(
		lacks("memory scope to write", keep(d.Memory, d.writes), func(sc agentmemory.Scope) bool { return slices.Contains(writable, sc) }),
		lacks("memory scope to read", d.MemoryRead, func(sc agentmemory.Scope) bool { return slices.Contains(shown, sc) || slices.Contains(archive, sc) }),
	)
	if err != nil {
		return err
	}
	s.memScopes = keep(d.Memory, func(sc agentmemory.Scope) bool { return d.writes(sc) && !slices.Contains(archive, sc) })
	s.memArchive = keep(d.Memory, func(sc agentmemory.Scope) bool { return d.writes(sc) && slices.Contains(archive, sc) })
	s.memRead = keep(d.MemoryRead, func(sc agentmemory.Scope) bool { return !slices.Contains(archive, sc) })
	s.memArchiveRead = keep(d.MemoryRead, func(sc agentmemory.Scope) bool { return slices.Contains(archive, sc) })

	// The host's options for the scopes the agent has: buildMemoryTools
	// fails with one that needs another or gives one.
	render, tools := s.memRender, s.memTools
	s.memRender, s.memTools = nil, nil
	for _, o := range render {
		s.memRender = append(s.memRender, o)
		if _, err := s.buildMemoryTools(); err != nil {
			s.memRender = s.memRender[:len(s.memRender)-1]
		}
	}
	for _, o := range tools {
		s.memTools = append(s.memTools, o)
		if _, err := s.buildMemoryTools(); err != nil {
			s.memTools = s.memTools[:len(s.memTools)-1]
		}
	}
	return nil
}

// holdsMemory is the error of the tools that take a scope the agent does
// not have, or write one it only reads; without a definition there is none.
func (d *Definition) holdsMemory(tools []agenttool.Tool) error {
	if d == nil {
		return nil
	}
	for _, t := range tools {
		takes, err := scopesOf(t)
		if err != nil {
			return fmt.Errorf("agentkit: WithDefinition: %w", err)
		}
		for _, sc := range takes {
			if !d.writes(sc) && (memoryWrites[t.Name()] || !slices.Contains(d.MemoryRead, sc)) {
				return fmt.Errorf("agentkit: WithDefinition: a memory option gives %s the scope %q, which the definition does not have", t.Name(), sc)
			}
		}
	}
	return nil
}

// scopesOf are the scopes a memory tool's schema lists, which agentmemory's
// tools hold each call to. A tool that lists none is one the kit cannot vouch
// for.
func scopesOf(t agenttool.Tool) ([]agentmemory.Scope, error) {
	type scopes struct {
		Enum []agentmemory.Scope `json:"enum"`
	}
	var schema struct {
		Properties struct {
			Scope  scopes `json:"scope"`
			Scopes struct {
				Items scopes `json:"items"`
			} `json:"scopes"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(t.Parameters(), &schema); err != nil {
		return nil, fmt.Errorf("reading the scopes of %s: %w", t.Name(), err)
	}
	takes := slices.Concat(schema.Properties.Scope.Enum, schema.Properties.Scopes.Items.Enum)
	if len(takes) == 0 {
		return nil, fmt.Errorf("%s lists no memory scopes, so what it reaches is not known", t.Name())
	}
	return takes, nil
}

func (s *settings) defineServers() error {
	d := s.definition
	s.servers = nil
	for i, dial := range s.mcp {
		s.servers = append(s.servers, dial.label(i))
	}
	for _, dv := range s.deferredMCP {
		s.servers = append(s.servers, dv.Name)
	}
	// A server not started costs a line of the listing: only one the agent
	// has, or has a tool of, is there for it to start.
	s.deferredMCP = slices.DeleteFunc(slices.Clone(s.deferredMCP), func(dv DeferredMCP) bool {
		return !slices.Contains(d.Servers, dv.Name) &&
			!slices.ContainsFunc(d.Tools, func(t string) bool { return strings.HasPrefix(t, dv.prefix()+"__") })
	})
	return lacks("MCP server", d.Servers, func(name string) bool { return slices.Contains(s.servers, name) })
}

func (s *settings) defineTools() error {
	d, host := s.definition, s.toolFilter
	var (
		mu     sync.Mutex
		missed = map[string]bool{}
	)
	for _, t := range d.Tools {
		if !strings.HasPrefix(t, serverTool) {
			missed[t] = true
		}
	}
	s.toolFilter = func(source string, t agenttool.Tool) bool {
		// A tool the host has is not missed, whoever takes it away.
		mu.Lock()
		delete(missed, t.Name())
		mu.Unlock()
		return d.offers(source, t.Name(), s.servers) && (host == nil || host(source, t))
	}
	s.missedTools = func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Sorted(maps.Keys(missed))
	}
	return nil
}

// undefined is the error of the skills and tools the definition names that
// the host turns out not to have, once New has built the kit from it.
func (s *settings) undefined(cat *agentskill.Catalog, servers []mcpServer) error {
	if s.definition == nil {
		return nil
	}
	// A provider may bring any name later, a server any under its prefix.
	toCome := func(name string) bool {
		return len(s.toolProvide) > 0 ||
			slices.ContainsFunc(s.deferredMCP, func(dv DeferredMCP) bool { return strings.HasPrefix(name, dv.prefix()+"__") }) ||
			slices.ContainsFunc(servers, func(sv mcpServer) bool { return strings.HasPrefix(name, sv.remote.Name("")) })
	}
	return errors.Join(
		s.crossed(servers),
		lacks("skill", s.definition.Skills, func(name string) bool {
			return name == AllSkills || cat != nil && slices.ContainsFunc(cat.Listed(), func(sk *agentskill.Skill) bool { return sk.ListedName() == name })
		}),
		lacks("tool", s.missedTools(), toCome),
	)
}

// crossed is the error of the servers the agent has, or has a tool of, whose
// tools are prefixed with another name than theirs, nil for none.
func (s *settings) crossed(servers []mcpServer) error {
	d := s.definition
	var errs []error
	check := func(name, prefix string) {
		if prefix == "" || prefix == name+"__" || prefix == serverTool+name+"__" ||
			!slices.Contains(d.Servers, name) && !slices.ContainsFunc(d.Tools, func(t string) bool { return strings.HasPrefix(t, prefix) }) {
			return
		}
		errs = append(errs, fmt.Errorf("agentkit: WithDefinition: the MCP server %q prefixes its tools %q, so whose they are cannot be told by name; give it with WithMCPRemote or WithDeferredMCP under the name it prefixes them with", name, prefix))
	}
	for _, sv := range servers {
		check(strings.TrimPrefix(sv.label, "mcp:"), sv.remote.Name(""))
	}
	for _, dv := range s.deferredMCP {
		check(dv.Name, dv.prefix()+"__")
	}
	return errors.Join(errs...)
}

// offers reports whether the agent has the tool name of the source labelled
// source, on a host with the MCP servers named. A tool named as one of a
// server's is that server's, since Within lets it through as such, so a tool
// another source names so is not the one the definition means.
func (d *Definition) offers(source, name string, servers []string) bool {
	switch {
	case source == "WithSkills" || source == "WithMemory":
		return true // built over what the agent has
	case d.hasServer(source):
		return true
	}
	return slices.Contains(d.Tools, name) &&
		!slices.ContainsFunc(servers, func(s string) bool { return source != "mcp:"+s && toolOf(s, name) })
}

// hasServer reports whether label is an MCP server's the agent has; without
// a definition it has every one.
func (d *Definition) hasServer(label string) bool {
	if d == nil {
		return true
	}
	name, ok := strings.CutPrefix(label, "mcp:")
	return ok && slices.Contains(d.Servers, name)
}
