package agentkit_test

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agentmemory"
	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agentskill"
	"github.com/ChristopherDavenport/agentsmd"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agenttool/mcpclient"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/agentturn/compact"
	"github.com/ChristopherDavenport/openresponses"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// defined is a kit of d over host.
func defined(t *testing.T, d agentkit.Definition, host ...agentkit.Option) *agentkit.Kit {
	t.Helper()
	kit, err := agentkit.New(t.Context(), append([]agentkit.Option{agentkit.WithDefinition(d), agentkit.WithModel(&scriptModel{}, "m")}, host...)...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = kit.Close() })
	return kit
}

func toolsOf(t *testing.T, kit *agentkit.Kit) string {
	t.Helper()
	return strings.Join(toolNames(kit.Config().ResolveTools(t.Context())), ",")
}

func says(id, text string) agentkit.Option {
	return agentkit.WithPart(id, "host", func(context.Context) (agentkit.PartRender, error) { return agentkit.PartRender{Text: text}, nil })
}

// Two agents of one session, a primary and one that supports it, are two
// definitions over one host: the same tools, server, skills, memory and
// files. Each one's requests hold what it names and nothing of the other's,
// each compacts, and each is recorded with its own parts.
func TestTwoDefinitionsOverOneHost(t *testing.T) {
	root := t.TempDir()
	project, home := filepath.Join(root, "project"), filepath.Join(root, "home", "AGENTS.md")
	writeFile(t, filepath.Join(project, "AGENTS.md"), "PROJECT RULES")
	writeFile(t, home, "PERSONAL RULES")
	skills := skillDir(t, filepath.Join(root, "skills"), "deploying", "how to deploy", "deploy with care")
	skillDir(t, filepath.Join(root, "skills"), "digging", "how to dig", "dig with care")
	mem := memStore(t,
		agentmemory.Entry{Scope: "user", Name: "tea", Content: "PERSON LIKES TEA"},
		agentmemory.Entry{Scope: "project", Name: "build", Content: "BUILD WITH MAKE"},
	)
	docs := connected(t, serveInstructed(t, "mcp__docs__lookup", "LOOK UP FIRST"))
	mail := connected(t, serveInstructed(t, "mcp__mail__send", "MAIL WITH CARE"))
	host := func(model agentturn.Model, more ...agentkit.Option) []agentkit.Option {
		return append([]agentkit.Option{
			agentkit.WithModel(model, "m"),
			agentkit.WithTools(namedTool(t, "read"), namedTool(t, "bash")),
			agentkit.WithMCPRemote("docs", docs), agentkit.WithMCPRemote("mail", mail),
			agentkit.WithSkills(skills),
			agentkit.WithMemory(mem, "user", "project"),
			agentkit.WithAgentsMD(project, agentsmd.Options{Root: project, Extra: []string{home}}),
			says("place", "HOST PLACE"),
			agentkit.WithCompaction(1200, compact.WithKeepLast(1), compact.WithMinFold(0)),
		}, more...)
	}
	primary := agentkit.Definition{
		Name: "primary", Instructions: "LEAD THE WORK",
		Parts: []string{"place", agentsmd.PartID, agentkit.PartAgentsMDPerson},
		Tools: []string{"read", "bash"}, Servers: []string{"mail"}, Skills: []string{agentkit.AllSkills},
		Memory: []agentmemory.Scope{"user"},
	}
	support := agentkit.Definition{
		Name: "support", Instructions: "HELP THE LEAD",
		Parts: []string{agentsmd.PartID},
		Tools: []string{"read"}, Servers: []string{"docs"}, Skills: []string{"digging"},
		MemoryRead: []agentmemory.Scope{"project"},
	}

	sessions := agentsession.NewMemoryStore()
	lead, help := &scriptModel{}, &scriptModel{}
	first, err := agentkit.New(t.Context(), append(host(lead, agentkit.WithSession(sessions, agentsession.Header{})), agentkit.WithDefinition(primary))...)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	agent := agentturn.New(first.Config(), first.AgentOptions()...)
	defer first.Attach(agent)()
	second, err := agentkit.New(t.Context(), append(host(help, agentkit.WithRecorder(first.Recorder())), agentkit.WithDefinition(support))...)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	child, ctx, childID := startedChild(t, second)

	for range 6 {
		text := strings.Repeat("words ", 200)
		if _, err := agent.Prompt(t.Context(), openresponses.UserText(text)); err != nil {
			t.Fatal(err)
		}
		if _, err := child.Prompt(ctx, openresponses.UserText(text)); err != nil {
			t.Fatal(err)
		}
	}

	for _, tc := range []struct {
		name          string
		model         *scriptModel
		session       string
		has, hasNot   []string
		tools         string
		parts, noPart []string
	}{
		{
			name: "primary", model: lead, session: first.SessionID(),
			has:    []string{"LEAD THE WORK", "HOST PLACE", "PROJECT RULES", "PERSONAL RULES", "PERSON LIKES TEA", "deploying", "digging", "MAIL WITH CARE"},
			hasNot: []string{"HELP THE LEAD", "BUILD WITH MAKE", "LOOK UP FIRST"},
			tools:  "read,bash,skill,memory_save,memory_patch,memory_forget,memory_search,mcp__mail__send",
			parts:  []string{agentkit.PartProduct, "place", agentkit.PartSkills, "mcp:mail", "memory/user/tea", agentkit.PartAgentsMDPerson, agentsmd.PartID},
			noPart: []string{"mcp:docs", "memory/project/build"},
		},
		{
			name: "support", model: help, session: childID,
			has:    []string{"HELP THE LEAD", "PROJECT RULES", "BUILD WITH MAKE", "digging", "LOOK UP FIRST"},
			hasNot: []string{"LEAD THE WORK", "HOST PLACE", "PERSONAL RULES", "PERSON LIKES TEA", "deploying", "MAIL WITH CARE", "memory_save"},
			tools:  "read,skill,memory_search,mcp__docs__lookup",
			parts:  []string{agentkit.PartProduct, agentkit.PartSkills, "mcp:docs", "memory/project/build", agentsmd.PartID},
			noPart: []string{"place", agentkit.PartAgentsMDPerson, "mcp:mail", "memory/user/tea"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			asked := 0
			for _, req := range tc.model.requests() {
				if len(req.Tools) == 0 {
					continue // a summary's
				}
				asked++
				var tools []string
				for _, tool := range req.Tools {
					tools = append(tools, tool.(*openresponses.FunctionTool).Name)
				}
				if got := strings.Join(tools, ","); got != tc.tools {
					t.Fatalf("tools = %s\nwant    %s", got, tc.tools)
				}
				for _, s := range tc.has {
					if !strings.Contains(req.Instructions, s) {
						t.Errorf("a request does not hold %q", s)
					}
				}
				for _, s := range tc.hasNot {
					if strings.Contains(req.Instructions, s) {
						t.Errorf("a request holds %q, which is not the agent's", s)
					}
				}
			}
			if asked != 6 {
				t.Fatalf("%d requests, want one a prompt", asked)
			}
			if recordedFolds(t, sessions, tc.session) == 0 {
				t.Error("the agent never compacted")
			}
			parts := partsInForce(t, sessions, tc.session)
			for _, id := range tc.parts {
				if _, ok := partByID(parts, id); !ok {
					t.Errorf("the record has no part %q", id)
				}
			}
			for _, id := range tc.noPart {
				if _, ok := partByID(parts, id); ok {
					t.Errorf("the record has the part %q", id)
				}
			}
			if p, _ := partByID(parts, agentkit.PartSkills); tc.name == "support" && strings.Contains(p.Text, "deploying") {
				t.Error("the record names a skill the agent does not have")
			}
		})
	}
	// What the configuration says before any request is the agent's too.
	for _, s := range []string{"deploying", "PERSONAL RULES", "PERSON LIKES TEA"} {
		if strings.Contains(second.Config().Instructions, s) {
			t.Errorf("the supporting agent's configuration holds %q", s)
		}
	}
}

// A definition with nothing in it is an agent with nothing: no field left
// out is read as all the host has.
func TestADefinitionLeftEmptyGivesNothing(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "AGENTS.md"), "RULES")
	kit := defined(t, agentkit.Definition{Instructions: "Be brief."},
		agentkit.WithTools(namedTool(t, "read")),
		agentkit.WithToolProvider(func(context.Context) []agenttool.Tool { return []agenttool.Tool{namedTool(t, "late")} }),
		agentkit.WithSessionSearch(),
		agentkit.WithMCPRemote("docs", connected(t, serveInstructed(t, "lookup", "LOOK UP"))),
		agentkit.WithDeferredMCP(agentkit.DeferredMCP{Name: "slow", Description: "SLOW ONE", Transport: func(context.Context) (sdk.Transport, error) { return nil, nil }}),
		agentkit.WithToolSearch(agentkit.DeferMCPTools),
		agentkit.WithSkills(skillDir(t, root, "digging", "how to dig", "dig")),
		agentkit.WithMemory(memStore(t, agentmemory.Entry{Scope: "user", Name: "tea", Content: "TEA"}), "user"),
		agentkit.WithAgentsMD(root, agentsmd.Options{Root: root}),
		says("place", "HOST PLACE"))
	if got := toolsOf(t, kit); got != "" {
		t.Errorf("tools = %s, want none", got)
	}
	if got := kit.Config().Instructions; got != "Be brief." {
		t.Errorf("instructions = %q", got)
	}
	if kit.Catalog() != nil {
		t.Error("the kit has a catalogue")
	}
}

// A name the host does not have is refused, in words that name it, and so
// is what the definition and an option both say.
func TestNewRefusesWhatADefinitionNamesAndTheHostLacks(t *testing.T) {
	root := t.TempDir()
	host := []agentkit.Option{
		agentkit.WithModel(stubModel{}, "m"),
		agentkit.WithTools(namedTool(t, "read")),
		agentkit.WithSkills(skillDir(t, filepath.Join(root, "skills"), "digging", "how to dig", "dig")),
		agentkit.WithMemory(memStore(t), "user", "rules"), agentkit.WithMemoryReadScopes("rules"),
		agentkit.WithMCPRemote("docs", connected(t, serveMCP(t, "lookup"), mcpclient.WithPrefix("mcp__docs"))),
		agentkit.WithAgentsMD(root, agentsmd.Options{Root: root}),
		says("place", "here"),
	}
	type scopes = []agentmemory.Scope
	for name, tc := range map[string]struct {
		d     agentkit.Definition
		extra []agentkit.Option
		want  string
	}{
		"a tool":                  {d: agentkit.Definition{Tools: []string{"read", "raed", "rm"}}, want: `no tool "raed", "rm"`},
		"a skill":                 {d: agentkit.Definition{Skills: []string{"digging", "diving"}}, want: `no skill "diving"`},
		"a server":                {d: agentkit.Definition{Servers: []string{"docs", "mail"}}, want: `no MCP server "mail"`},
		"a part":                  {d: agentkit.Definition{Parts: []string{"place", "plaice"}}, want: `no part "plaice"`},
		"a person's file":         {d: agentkit.Definition{Parts: []string{agentkit.PartAgentsMDPerson}}, want: "no part"},
		"a scope":                 {d: agentkit.Definition{MemoryRead: scopes{"mine"}}, want: `no memory scope to read "mine"`},
		"writing a read scope":    {d: agentkit.Definition{Memory: scopes{"rules"}}, want: `no memory scope to write "rules"`},
		"a name beside it":        {extra: []agentkit.Option{agentkit.WithName("n", "")}, want: "WithName"},
		"instructions beside it":  {extra: []agentkit.Option{agentkit.WithInstructions("i")}, want: "WithInstructions"},
		"several, each named":     {d: agentkit.Definition{Parts: []string{"x"}, Servers: []string{"y"}}, want: `no MCP server "y"`},
		"a tool of a library's":   {d: agentkit.Definition{Tools: []string{"memory_save"}}, want: `no tool "memory_save"`},
		"nothing, all it has":     {d: agentkit.Definition{Parts: []string{"place", agentsmd.PartID}, Tools: []string{"read"}, Skills: []string{agentkit.AllSkills}, Servers: []string{"docs"}, Memory: scopes{"user"}, MemoryRead: scopes{"rules"}}},
		"nothing, a tool to come": {d: agentkit.Definition{Tools: []string{"mcp__docs__soon"}}},
	} {
		t.Run(name, func(t *testing.T) {
			kit, err := agentkit.New(t.Context(), slices.Concat(host, tc.extra, []agentkit.Option{agentkit.WithDefinition(tc.d)})...)
			if err == nil {
				defer kit.Close()
			}
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Fatalf("err = %v, want one saying %q", err, tc.want)
			}
		})
	}
}

// The host's filters hold over a definition, wherever they stand among the
// options, and take away what it names; the tool is not one the host lacks.
func TestADefinitionDoesNotReplaceTheHostsFilters(t *testing.T) {
	root := t.TempDir()
	skills := skillDir(t, root, "digging", "how to dig", "dig")
	skillDir(t, root, "private", "the person's", "own")
	kit := defined(t, agentkit.Definition{Tools: []string{"read", "bash"}, Skills: []string{"digging", "private"}, MaxTurns: 50},
		agentkit.WithTools(namedTool(t, "read"), namedTool(t, "bash"), namedTool(t, "write")),
		agentkit.WithSkills(skills),
		agentkit.WithToolFilter(func(_ string, tool agenttool.Tool) bool { return tool.Name() != "bash" }),
		agentkit.WithSkillFilter(func(_ context.Context, sk agentskill.Skill) bool { return sk.Name != "private" }),
		agentkit.WithMaxTurns(20))
	if got := toolsOf(t, kit); got != "read,skill" {
		t.Errorf("tools = %s, want what both let through", got)
	}
	if got := kit.Config().MaxTurns; got != 20 {
		t.Errorf("MaxTurns = %d, want the host's lower 20", got)
	}
	agent := agentturn.New(kit.Config())
	if _, err := agent.Prompt(t.Context(), openresponses.UserText("hi")); err != nil {
		t.Fatal(err)
	}
	if got := kit.Parts(); strings.Contains(agentsession.JoinInstructions(got), "private") {
		t.Error("a request lists the skill the host's filter leaves out")
	}
}

// A server in a definition brings all it has, a tool it adds later among
// them; a tool of a server brings that tool, with no word of the server's.
func TestADefinitionsServersAndTheirTools(t *testing.T) {
	srv := sdk.NewServer(&sdk.Implementation{Name: "docs", Version: "0"}, &sdk.ServerOptions{Instructions: "LOOK UP FIRST"})
	add := func(name string) {
		sdk.AddTool(srv, &sdk.Tool{Name: name}, func(context.Context, *sdk.CallToolRequest, struct{}) (*sdk.CallToolResult, any, error) {
			return &sdk.CallToolResult{}, nil, nil
		})
	}
	add("mcp__docs__one")
	add("mcp__docs__two")
	remote := connected(t, serveServer(t, srv))
	whole := defined(t, agentkit.Definition{Servers: []string{"docs"}}, agentkit.WithMCPRemote("docs", remote))
	single := defined(t, agentkit.Definition{Tools: []string{"mcp__docs__two", "mcp__docs__three"}}, agentkit.WithMCPRemote("docs", remote))
	if a, b := toolsOf(t, whole), toolsOf(t, single); a != "mcp__docs__one,mcp__docs__two" || b != "mcp__docs__two" {
		t.Errorf("tools = %s and %s", a, b)
	}
	if a, b := whole.Config().Instructions, single.Config().Instructions; !strings.Contains(a, "LOOK UP FIRST") || strings.Contains(b, "LOOK UP FIRST") {
		t.Errorf("instructions = %q and %q, want the server's with the server alone", a, b)
	}
	add("mcp__docs__three")
	if err := remote.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if a, b := toolsOf(t, whole), toolsOf(t, single); !strings.Contains(a, "three") || b != "mcp__docs__three,mcp__docs__two" && b != "mcp__docs__two,mcp__docs__three" {
		t.Errorf("tools = %s and %s once the server has a third", a, b)
	}
}

// A server's name and the prefix of its tools are one to a definition that
// has either: crossed, an agent would be given another server's tool.
func TestAServerIsNamedAsItsToolsAre(t *testing.T) {
	remote := func(name, prefix, tool string) agentkit.Option {
		return agentkit.WithMCPRemote(name, connected(t, serveMCP(t, tool), mcpclient.WithPrefix(prefix)))
	}
	crossed := []agentkit.Option{remote("docs", "mcp__mail", "send"), remote("mail", "mcp__docs", "lookup")}
	deferred := []agentkit.Option{agentkit.WithToolSearch(agentkit.DeferMCPTools), agentkit.WithDeferredMCP(agentkit.DeferredMCP{
		Name: "github", Prefix: "gh", Transport: func(context.Context) (sdk.Transport, error) { return serveMCP(t, "one"), nil },
	})}
	dialed := []agentkit.Option{agentkit.WithMCPTransport(serveMCP(t, "one"), mcpclient.WithPrefix("mcp__docs"))}
	maker := agentkit.Definition{Servers: []string{"docs"}}
	for name, tc := range map[string]struct {
		host []agentkit.Option
		d    agentkit.Definition
		want []string // of the error, none for no error
	}{
		"the server":                 {crossed, maker, []string{`"docs"`, `"mcp__mail__"`}},
		"a tool of it":               {crossed, agentkit.Definition{Tools: []string{"mcp__docs__lookup"}}.Within(maker), []string{`"mail"`, `"mcp__docs__"`}},
		"neither":                    {append(crossed, agentkit.WithTools(namedTool(t, "read"))), agentkit.Definition{Tools: []string{"read"}}, nil},
		"one that starts later":      {deferred, agentkit.Definition{Servers: []string{"github"}}, []string{`"github"`, `"gh__"`}},
		"a tool of one that does":    {deferred, agentkit.Definition{Tools: []string{"gh__one"}}, []string{`"github"`, `"gh__"`}},
		"a tool of one with no name": {dialed, agentkit.Definition{Tools: []string{"mcp__docs__one"}}, []string{`"#1 `, `"mcp__docs__"`}},
		"the same, less mcp__":       {[]agentkit.Option{remote("hub", "hub", "one")}, agentkit.Definition{Servers: []string{"hub"}}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			kit, err := agentkit.New(t.Context(), append(tc.host, agentkit.WithModel(stubModel{}, "m"), agentkit.WithDefinition(tc.d))...)
			if err == nil {
				defer kit.Close()
			}
			if (err == nil) != (len(tc.want) == 0) {
				t.Fatalf("err = %v, want one naming %v", err, tc.want)
			}
			for _, w := range tc.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("err = %v, want it to name %s", err, w)
				}
			}
		})
	}

	// One with no prefix names its tools itself. What it names as another
	// server's is its own, for an agent that has it, and nobody's by name.
	host := []agentkit.Option{remote("docs", "mcp__docs", "lookup"), agentkit.WithMCPRemote("bare", connected(t, serveMCP(t, "mcp__docs__purge")))}
	for want, d := range map[string]agentkit.Definition{
		"mcp__docs__lookup": agentkit.Definition{Tools: []string{"mcp__docs__purge", "mcp__docs__lookup"}}.Within(maker),
		"mcp__docs__purge":  {Servers: []string{"bare"}},
	} {
		if got := toolsOf(t, defined(t, d, host...)); got != want {
			t.Errorf("tools = %s, want %s", got, want)
		}
	}
}

// A server that starts at its first use is listed to an agent that has it
// or a tool of it, and to no other.
func TestADefinitionsDeferredServers(t *testing.T) {
	host := []agentkit.Option{
		agentkit.WithToolSearch(agentkit.DeferMCPTools),
		agentkit.WithDeferredMCP(
			agentkit.DeferredMCP{Name: "docs", Description: "DOCS LINE", Transport: func(context.Context) (sdk.Transport, error) {
				return serveMCP(t, "one", "two"), nil
			}},
			agentkit.DeferredMCP{Name: "mail", Description: "MAIL LINE", Transport: func(context.Context) (sdk.Transport, error) { return nil, nil }}),
	}
	kit := defined(t, agentkit.Definition{Tools: []string{"mcp__docs__two"}}, host...)
	if got := kit.Config().Instructions; !strings.Contains(got, "DOCS LINE") || strings.Contains(got, "MAIL LINE") {
		t.Errorf("listing = %q", got)
	}
	if err := kit.StartMCP(t.Context(), "mcp:docs"); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, o := range kit.Tools() {
		got = append(got, o.Name)
	}
	if !slices.Equal(got, []string{"mcp__docs__two", agentkit.ToolSearchTool}) {
		t.Errorf("tools once it runs = %v, want the one the agent has", got)
	}
}

// memoryScopesOf is the scopes the named tool's schema takes.
func memoryScopesOf(t *testing.T, kit *agentkit.Kit, name string) string {
	t.Helper()
	tool, ok := kit.LookupTool(name)
	if !ok {
		return ""
	}
	type enum struct{ Enum []string }
	var schema struct {
		Properties struct {
			Scope  enum
			Scopes struct{ Items enum }
		}
	}
	if err := json.Unmarshal(tool.Parameters(), &schema); err != nil {
		t.Fatal(err)
	}
	got := append(schema.Properties.Scope.Enum, schema.Properties.Scopes.Items.Enum...)
	if len(got) == 0 {
		t.Fatalf("%s names no scopes: %s", name, tool.Parameters())
	}
	return strings.Join(got, ",")
}

// An agent that only reads memory has the block and what reads, over its
// scopes, and nothing that writes, nor a word that it could. A definition
// says so, and the options alone can.
func TestMemoryThatIsOnlyRead(t *testing.T) {
	mem := memStore(t,
		agentmemory.Entry{Scope: "rules", Name: "tabs", Content: "USE TABS"},
		agentmemory.Entry{Scope: "user", Name: "tea", Content: "TEA"})
	for name, kit := range map[string]*agentkit.Kit{
		"a definition": defined(t, agentkit.Definition{MemoryRead: []agentmemory.Scope{"rules"}}, agentkit.WithMemory(mem, "user", "rules")),
		"the options":  supportKit(t, agentkit.WithMemory(mem), agentkit.WithMemoryReadScopes("rules")),
	} {
		t.Run(name, func(t *testing.T) {
			if got := toolsOf(t, kit); got != agentmemory.SearchTool {
				t.Errorf("tools = %s, want the search alone", got)
			}
			if got := memoryScopesOf(t, kit, agentmemory.SearchTool); got != "rules" {
				t.Errorf("the search reaches %s", got)
			}
			text := kit.Config().Instructions
			if !strings.Contains(text, "USE TABS") || strings.Contains(text, "TEA") {
				t.Errorf("the block is not the scope's alone:\n%s", text)
			}
			for _, w := range agentmemory.WriteTools() {
				if strings.Contains(text, w) {
					t.Errorf("the instructions name %s", w)
				}
			}
		})
	}
	indexed := defined(t, agentkit.Definition{MemoryRead: []agentmemory.Scope{"rules"}}, agentkit.WithMemory(mem, "user", "rules"),
		agentkit.WithMemoryRender(agentmemory.WithScopeIndex("rules")))
	if got := toolsOf(t, indexed); got != agentmemory.SearchTool+","+agentmemory.ReadTool {
		t.Errorf("tools = %s, want memory_read beside an index", got)
	}
}

// The host's options for the memory's rendering and tools are kept for the
// scopes an agent has, an archive among them, and passed over for the rest.
func TestADefinitionKeepsTheMemoryOptionsOfItsScopes(t *testing.T) {
	host := []agentkit.Option{
		agentkit.WithMemory(memStore(t), "user", "project"),
		agentkit.WithMemoryArchive("old", "older"),
		agentkit.WithMemoryTools(agentmemory.WithInsert("old"), agentmemory.WithInsert("older")),
		agentkit.WithMemoryRender(agentmemory.WithScopeIndex("user"), agentmemory.WithScopeIndex("project")),
	}
	all := defined(t, agentkit.Definition{Memory: []agentmemory.Scope{"user", "project", "old", "older"}}, host...)
	if got := memoryScopesOf(t, all, agentmemory.InsertTool); got != "old,older" {
		t.Errorf("the agent with all inserts into %q", got)
	}
	some := defined(t, agentkit.Definition{Memory: []agentmemory.Scope{"user", "old"}}, host...)
	for tool, want := range map[string]string{
		agentmemory.InsertTool: "old", agentmemory.SaveTool: "user,old", agentmemory.SearchTool: "user,old", agentmemory.ReadTool: "user,old",
	} {
		if got := memoryScopesOf(t, some, tool); got != want {
			t.Errorf("%s takes %q, want %q", tool, got, want)
		}
	}
	if text := some.Config().Instructions; strings.Contains(text, "project") || !strings.Contains(text, `"old"`) || strings.Contains(text, "older") {
		t.Errorf("the block or its usage names what the agent does not have:\n%s", text)
	}
	none := defined(t, agentkit.Definition{Memory: []agentmemory.Scope{"project"}}, host...)
	if got := toolsOf(t, none); strings.Contains(got, agentmemory.InsertTool) {
		t.Errorf("tools = %s, with no archive to insert into", got)
	}
}

// The person's files and the project's are two parts to choose from, the
// person's first, and charged first to the one budget.
func TestTheAgentsMDFilesAreTwoPartsToADefinition(t *testing.T) {
	root := t.TempDir()
	home := writeFile(t, filepath.Join(root, "home", "AGENTS.md"), strings.Repeat("p", 60))
	project := filepath.Join(root, "project")
	writeFile(t, filepath.Join(project, "AGENTS.md"), strings.Repeat("q", 60))
	both := []string{agentsmd.PartID, agentkit.PartAgentsMDPerson}
	for name, tc := range map[string]struct {
		parts  []string
		budget int64
		want   []string
		left   int
	}{
		"both":                     {parts: both, want: []string{agentkit.PartAgentsMDPerson, agentsmd.PartID}},
		"the project's":            {parts: both[:1], want: both[:1]},
		"the person's":             {parts: both[1:], want: both[1:]},
		"room for one":             {parts: both, budget: 100, want: both[1:], left: 1},
		"exactly spent":            {parts: both, budget: 60, want: both[1:], left: 1},
		"room for the one it asks": {parts: both[:1], budget: 100, want: both[:1]},
	} {
		t.Run(name, func(t *testing.T) {
			kit := defined(t, agentkit.Definition{Parts: tc.parts},
				agentkit.WithAgentsMD(project, agentsmd.Options{Root: project, Extra: []string{home}, Budget: tc.budget}))
			var got []string
			for _, p := range kit.Parts() {
				got = append(got, p.ID)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("parts = %v, want %v", got, tc.want)
			}
			if om := kit.Omitted(); len(om) != tc.left {
				t.Errorf("omitted = %v, want %d", om, tc.left)
			}
		})
	}
	t.Run("a file of Extra that is the project's", func(t *testing.T) {
		above, stray := writeFile(t, filepath.Join(root, "AGENTS.md"), "ABOVE THE PROJECT"), writeFile(t, filepath.Join(root, "x", "AGENTS.md"), "NOBODY SAID WHOSE")
		md := agentkit.WithAgentsMD(project, agentsmd.Options{Root: project, Extra: []string{home, above, stray}})
		texts := func(opts ...agentkit.Option) map[string]string {
			out := map[string]string{}
			for _, p := range defined(t, agentkit.Definition{Parts: both}, append(opts, md)...).Parts() {
				out[p.ID] = p.Text
			}
			return out
		}
		got := texts(agentkit.WithProjectAgentsMD(above))
		theirs, own := got[agentsmd.PartID], got[agentkit.PartAgentsMDPerson]
		if !strings.Contains(theirs, "ABOVE") || strings.Index(theirs, "ABOVE") > strings.Index(theirs, "qqq") || strings.Contains(theirs, "NOBODY") || strings.Contains(theirs, "ppp") {
			t.Errorf("the project's part:\n%s", theirs)
		}
		if strings.Contains(own, "ABOVE") || !strings.Contains(own, "NOBODY") || !strings.Contains(own, "ppp") {
			t.Errorf("the person's part:\n%s", own)
		}
		// Not said, all of Extra is the person's.
		if got := texts(); strings.Contains(got[agentsmd.PartID], "ABOVE") || !strings.Contains(got[agentkit.PartAgentsMDPerson], "ABOVE") {
			t.Errorf("parts = %v", got)
		}
		if _, err := agentkit.New(t.Context(), agentkit.WithModel(stubModel{}, "m"), agentkit.WithAgentsMD(project, agentsmd.Options{Root: project, Extra: []string{above}}),
			agentkit.WithProjectAgentsMD(above), agentkit.WithDefinition(agentkit.Definition{Parts: both[1:]})); err == nil {
			t.Error("the host has no file of the person's, and New gave the part")
		}
	})
	t.Run("the instruction budget", func(t *testing.T) {
		opts := agentkit.WithAgentsMD(project, agentsmd.Options{Root: project, Extra: []string{home}})
		whole := len(defined(t, agentkit.Definition{Parts: both}, opts).Config().Instructions)
		for n := whole - 80; n <= whole; n++ {
			if got := len(defined(t, agentkit.Definition{Parts: both}, opts, agentkit.WithInstructionBudget(int64(n))).Config().Instructions); got > n {
				t.Fatalf("%d bytes under a budget of %d", got, n)
			}
		}
	})
}

// A definition's list of skills is closed: one learned later is there only
// for an agent that has them all, and one it lacks is named to it nowhere.
func TestASkillLearnedLaterDoesNotSlipIn(t *testing.T) {
	root := t.TempDir()
	skills := agentkit.WithSkills(skillDir(t, root, "digging", "how to dig", "dig"))
	writeFile(t, filepath.Join(root, "broken", "SKILL.md"), "no frontmatter")
	closed := defined(t, agentkit.Definition{Skills: []string{"digging"}}, skills)
	open := defined(t, agentkit.Definition{Skills: []string{agentkit.AllSkills}}, skills)
	if om := closed.Omitted(); len(om) != 0 {
		t.Errorf("omitted = %v, want no word of a skill the agent does not have", om)
	}
	skillDir(t, root, "learned", "since", "new")
	for _, kit := range []*agentkit.Kit{closed, open} {
		if err := kit.ReloadSkills(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if a, b := closed.Config().Instructions, open.Config().Instructions; strings.Contains(a, "learned") || !strings.Contains(b, "learned") {
		t.Errorf("after a reload the closed list shows %q, the open one %q", a, b)
	}
	if _, err := skillTool(t, closed).Execute(t.Context(), agenttool.Call{ID: "c", Args: []byte(`{"name":"learned"}`)}); err == nil {
		t.Error("the agent read a skill it does not have")
	}
}

// memoryReach is every scope any memory tool of the kit takes.
func memoryReach(t *testing.T, kit *agentkit.Kit) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, name := range append(agentmemory.WriteTools(), agentmemory.SearchTool, agentmemory.ReadTool) {
		if got := memoryScopesOf(t, kit, name); got != "" {
			out[name] = got
		}
	}
	return out
}

// optionOf is a memory option that applies whichever options pick gives
// each time the tools are built with it.
func optionOf[T ~func(P), P any](pick func() []T) T {
	return func(p P) {
		for _, o := range pick() {
			o(p)
		}
	}
}

// No memory option of the host's gives an agent a scope its definition
// lacks, to read or to write: one that does is passed over whole, and what
// is left of the options still applies.
func TestNoMemoryOptionWidensADefinition(t *testing.T) {
	type scopes = []agentmemory.Scope
	// Each of the two is within the definition alone: the second gives its
	// scope once the first has been applied beside it.
	var armed bool
	arm := optionOf(func() []agentmemory.ToolOption { armed = true; return nil })
	fire := optionOf(func() []agentmemory.ToolOption {
		if armed {
			return []agentmemory.ToolOption{agentmemory.WithReadScopes("secret")}
		}
		return nil
	})
	for name, tc := range map[string]struct {
		d    agentkit.Definition
		opts []agentkit.Option
		want map[string]string
	}{
		"a read scope": {
			d:    agentkit.Definition{Memory: scopes{"user"}},
			opts: []agentkit.Option{agentkit.WithMemoryTools(agentmemory.WithReadScopes("secret"))},
			want: map[string]string{"memory_save": "user", "memory_patch": "user", "memory_forget": "user", "memory_search": "user", "memory_read": "user"},
		},
		"a read scope to one that only reads": {
			d:    agentkit.Definition{MemoryRead: scopes{"rules"}},
			opts: []agentkit.Option{agentkit.WithMemoryTools(agentmemory.WithReadScopes("secret"), agentmemory.WithInsert("rules"))},
			want: map[string]string{"memory_search": "rules", "memory_read": "rules"},
		},
		"one it has and one it lacks": {
			d:    agentkit.Definition{Memory: scopes{"user"}, MemoryRead: scopes{"rules"}},
			opts: []agentkit.Option{agentkit.WithMemoryTools(agentmemory.WithReadScopes("rules", "secret"))},
			want: map[string]string{"memory_save": "user", "memory_patch": "user", "memory_forget": "user", "memory_search": "user,rules", "memory_read": "user,rules"},
		},
		"an archive it lacks, read": {
			d:    agentkit.Definition{Memory: scopes{"user", "old"}},
			opts: []agentkit.Option{agentkit.WithMemoryTools(agentmemory.WithInsert("old"), agentmemory.WithReadScopes("older"), agentmemory.WithInsert("older"))},
			want: map[string]string{"memory_save": "user,old", "memory_patch": "user,old", "memory_forget": "user,old", "memory_search": "user,old", "memory_read": "user,old", "memory_insert": "old"},
		},
		"an insert into a scope it reads": {
			d:    agentkit.Definition{Memory: scopes{"user"}, MemoryRead: scopes{"rules"}},
			opts: []agentkit.Option{agentkit.WithMemoryTools(agentmemory.WithInsert("rules"), agentmemory.WithInsert("user"))},
			want: map[string]string{"memory_save": "user", "memory_patch": "user", "memory_forget": "user", "memory_search": "user,rules", "memory_read": "user,rules", "memory_insert": "user"},
		},
		"an index of a scope an option gave": {
			d:    agentkit.Definition{Memory: scopes{"user"}},
			opts: []agentkit.Option{agentkit.WithMemoryTools(agentmemory.WithReadScopes("secret"), agentmemory.WithIndexScopes("secret"))},
			want: map[string]string{"memory_save": "user", "memory_patch": "user", "memory_forget": "user", "memory_search": "user", "memory_read": "user"},
		},
		"two that are wide together": {
			d:    agentkit.Definition{Memory: scopes{"user"}},
			opts: []agentkit.Option{agentkit.WithMemoryTools(arm, fire)},
			want: map[string]string{"memory_save": "user", "memory_patch": "user", "memory_forget": "user", "memory_search": "user", "memory_read": "user"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			kit := defined(t, tc.d, append([]agentkit.Option{
				agentkit.WithMemory(memStore(t, agentmemory.Entry{Scope: "secret", Name: "key", Content: "HIDDEN"}), "user", "rules", "secret"),
				agentkit.WithMemoryArchive("old", "older"),
			}, tc.opts...)...)
			if got := memoryReach(t, kit); !maps.Equal(got, tc.want) {
				t.Errorf("the tools take %v\nwant           %v", got, tc.want)
			}
			search, _ := kit.LookupTool(agentmemory.SearchTool)
			res, err := search.Execute(t.Context(), agenttool.Call{ID: "c", Args: []byte(`{"query":"hidden"}`)})
			if err != nil {
				t.Fatal(err)
			}
			if text := fmt.Sprint(res); strings.Contains(text, "HIDDEN") {
				t.Errorf("a search found %s", text)
			}
		})
	}
}

// An option that is within the definition when it is tried and not when the
// tools are built fails New.
func TestAMemoryOptionThatWidensLateFailsNew(t *testing.T) {
	tried := 0
	late := optionOf(func() []agentmemory.ToolOption {
		if tried++; tried > 1 {
			return []agentmemory.ToolOption{agentmemory.WithReadScopes("secret")}
		}
		return nil
	})
	kit, err := agentkit.New(t.Context(), agentkit.WithModel(stubModel{}, "m"),
		agentkit.WithMemory(memStore(t), "user", "secret"), agentkit.WithMemoryTools(late),
		agentkit.WithDefinition(agentkit.Definition{Memory: []agentmemory.Scope{"user"}}))
	if err == nil {
		kit.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "secret") {
		t.Fatalf("err = %v, want one naming the scope", err)
	}
}

// A tool named that something on the host could still bring is not one the
// host lacks: one under a server's prefix, or any beside a provider. With
// nothing that could, it is.
func TestADefinitionMayNameAToolStillToCome(t *testing.T) {
	prefixed := func() agentkit.Option {
		return agentkit.WithMCPRemote("hub", connected(t, serveMCP(t, "one"), mcpclient.WithPrefix("hub")))
	}
	deferred := []agentkit.Option{agentkit.WithToolSearch(agentkit.DeferMCPTools), agentkit.WithDeferredMCP(agentkit.DeferredMCP{
		Name: "gh", Prefix: "gh", Transport: func(context.Context) (sdk.Transport, error) { return serveMCP(t, "one"), nil },
	})}
	for name, tc := range map[string]struct {
		tool string
		host []agentkit.Option
		ok   bool
	}{
		"under a deferred server's prefix":          {"gh__one", deferred, true},
		"beside a deferred server's prefix":         {"ghost", deferred, false},
		"under a connected server's prefix":         {"hub__later", []agentkit.Option{prefixed()}, true},
		"beside a connected server's prefix":        {"later", []agentkit.Option{prefixed()}, false},
		"beside a connected server without one":     {"later", []agentkit.Option{agentkit.WithMCPRemote("bare", connected(t, serveMCP(t, "one")))}, true},
		"beside tools the host gave once and whole": {"later", []agentkit.Option{agentkit.WithTools(namedTool(t, "read"))}, false},
	} {
		t.Run(name, func(t *testing.T) {
			kit, err := agentkit.New(t.Context(), append(tc.host, agentkit.WithModel(stubModel{}, "m"), agentkit.WithDefinition(agentkit.Definition{Tools: []string{tc.tool}}))...)
			if err == nil {
				defer kit.Close()
			}
			if (err == nil) != tc.ok {
				t.Fatalf("err = %v, want none: %v", err, tc.ok)
			}
		})
	}
	t.Run("a provider's", func(t *testing.T) {
		var there atomic.Bool
		kit := defined(t, agentkit.Definition{Tools: []string{"later"}}, agentkit.WithToolProvider(func(context.Context) []agenttool.Tool {
			if there.Load() {
				return []agenttool.Tool{namedTool(t, "later"), namedTool(t, "other")}
			}
			return nil
		}))
		there.Store(true)
		if got := toolsOf(t, kit); got != "later" {
			t.Errorf("tools = %q once the provider has it", got)
		}
	})
}

// A scope both lists name is read, so the host need only read it.
func TestAScopeBothListsNameIsRead(t *testing.T) {
	kit := defined(t, agentkit.Definition{Memory: []agentmemory.Scope{"rules"}, MemoryRead: []agentmemory.Scope{"rules"}},
		agentkit.WithMemory(memStore(t), "user"), agentkit.WithMemoryReadScopes("rules"))
	if got := toolsOf(t, kit); got != agentmemory.SearchTool {
		t.Errorf("tools = %s, want the search alone", got)
	}
}

// An archive an agent only reads is reached by what reads and by nothing
// that writes, and the block does not show it, whatever else the agent has.
func TestAnArchiveThatIsOnlyRead(t *testing.T) {
	type scopes = []agentmemory.Scope
	mem := memStore(t,
		agentmemory.Entry{Scope: "user", Name: "tea", Content: "LIKES TEA"},
		agentmemory.Entry{Scope: "old", Name: "coffee", Content: "ONCE LIKED COFFEE"},
		agentmemory.Entry{Scope: "older", Name: "milk", Content: "ONCE LIKED MILK"})
	host := []agentkit.Option{
		agentkit.WithMemory(mem, "user"), agentkit.WithMemoryArchive("old", "older"),
		agentkit.WithMemoryTools(agentmemory.WithInsert("old"), agentmemory.WithInsert("user"), agentmemory.WithRead()),
	}
	for name, tc := range map[string]struct {
		d     agentkit.Definition
		want  map[string]string
		shown bool
	}{
		"beside a scope it reads": {agentkit.Definition{MemoryRead: scopes{"user", "old"}}, map[string]string{"memory_search": "user,old", "memory_read": "user,old"}, true},
		"beside a scope it writes": {agentkit.Definition{Memory: scopes{"user"}, MemoryRead: scopes{"old"}}, map[string]string{
			"memory_save": "user", "memory_patch": "user", "memory_forget": "user", "memory_insert": "user", "memory_search": "user,old", "memory_read": "user,old"}, true},
		"named in both": {agentkit.Definition{Memory: scopes{"old"}, MemoryRead: scopes{"old"}}, map[string]string{"memory_search": "old", "memory_read": "old"}, false},
		"alone":         {agentkit.Definition{MemoryRead: scopes{"old"}}, map[string]string{"memory_search": "old", "memory_read": "old"}, false},
		"beside an archive it writes": {agentkit.Definition{Memory: scopes{"older"}, MemoryRead: scopes{"old"}}, map[string]string{
			"memory_save": "older", "memory_patch": "older", "memory_forget": "older", "memory_search": "older,old", "memory_read": "older,old"}, false},
	} {
		t.Run(name, func(t *testing.T) {
			kit := defined(t, tc.d, host...)
			if got := memoryReach(t, kit); !maps.Equal(got, tc.want) {
				t.Errorf("the tools take %v\nwant           %v", got, tc.want)
			}
			text := kit.Config().Instructions
			if strings.Contains(text, "COFFEE") || strings.Contains(text, "MILK") || strings.Contains(text, "TEA") != tc.shown {
				t.Errorf("the block:\n%s", text)
			}
			if !strings.Contains(text, `"old" are an archive: the block never shows them, however much they hold; find their entries with memory_search; you can read them and not change them.`) {
				t.Errorf("the usage does not say what the archive is:\n%s", text)
			}
			search, _ := kit.LookupTool(agentmemory.SearchTool)
			res, err := search.Execute(t.Context(), agenttool.Call{ID: "c", Args: []byte(`{"query":"once"}`)})
			if got := fmt.Sprint(res); err != nil || !strings.Contains(got, "COFFEE") {
				t.Errorf("a search gives %s, %v", got, err)
			}
			for _, w := range agentmemory.WriteTools() {
				tool, ok := kit.LookupTool(w)
				if !ok {
					continue
				}
				if _, err := tool.Execute(t.Context(), agenttool.Call{ID: "c", Args: []byte(`{"scope":"old","name":"coffee","description":"d","content":"c","old_text":"ONCE","new_text":"c"}`)}); err == nil {
					t.Errorf("%s changed the archive", w)
				}
			}
		})
	}
	if got, err := mem.Get(t.Context(), "old", "coffee"); err != nil || got.Content != "ONCE LIKED COFFEE" {
		t.Errorf("the archive's entry is %+v, %v", got, err)
	}
}

// Whatever an agent asks for of a maker the host could build, New takes what
// Within gives it.
func TestNewTakesTheMemoryWithinGives(t *testing.T) {
	host := []agentkit.Option{
		agentkit.WithMemory(memStore(t), "user", "rules"), agentkit.WithMemoryReadScopes("rules"),
		agentkit.WithMemoryArchive("old"), agentkit.WithMemoryTools(agentmemory.WithInsert("old")),
	}
	all := []agentmemory.Scope{"user", "rules", "old", "none"}
	pick := func(bits int) (out []agentmemory.Scope) {
		for i, sc := range all {
			if bits&(1<<i) != 0 {
				out = append(out, sc)
			}
		}
		return out
	}
	for _, maker := range []agentkit.Definition{
		{Memory: pick(0b0101), MemoryRead: pick(0b0010)},
		{Memory: pick(0b0001), MemoryRead: pick(0b0100)},
		{Memory: pick(0b0100)},
	} {
		defined(t, maker, host...)
		for bits := range 1 << (2 * len(all)) {
			d := agentkit.Definition{Memory: pick(bits), MemoryRead: pick(bits >> len(all))}
			kit := defined(t, d.Within(maker), host...)
			if err := kit.Close(); err != nil {
				t.Fatal(err)
			}
		}
	}
}
