package agentkit_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agenttool/mcpclient"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

func connected(t *testing.T, tr sdk.Transport, opts ...mcpclient.Option) *mcpclient.Remote {
	t.Helper()
	remote, err := mcpclient.Connect(t.Context(), tr, opts...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = remote.Close() })
	return remote
}

// only is a tool filter that keeps the named tools.
func only(names ...string) func(string, agenttool.Tool) bool {
	return func(_ string, t agenttool.Tool) bool { return slices.Contains(names, t.Name()) }
}

// Two kits hold one connected server, each under a name and a choice of
// its tools of its own, and neither's Close ends it for the other. Once
// its owner closes it, no kit offers its tools.
func TestTwoKitsBorrowOneConnectedServer(t *testing.T) {
	remote := connected(t, serveMCP(t, "one", "two", "three"))
	build := func(name string, tools ...string) *agentkit.Kit {
		kit, err := agentkit.New(t.Context(),
			agentkit.WithModel(stubModel{}, "m"),
			agentkit.WithMCPRemote(name, remote),
			agentkit.WithToolFilter(only(tools...)),
		)
		if err != nil {
			t.Fatal(err)
		}
		return kit
	}
	offered := func(kit *agentkit.Kit) string {
		return strings.Join(toolNames(kit.Config().ResolveTools(t.Context())), ",")
	}
	first, second := build("files", "one", "two"), build("mine", "three")
	if got, ok := first.MCP("mcp:files"); !ok || got != remote {
		t.Error("the kit does not list the server under its name")
	}
	if a, b := offered(first), offered(second); a != "one,two" || b != "three" {
		t.Errorf("tools = %q and %q, want each kit's own choice", a, b)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	if a, b := offered(first), offered(second); a != "" || b != "three" {
		t.Errorf("tools = %q and %q after the first kit closed, want the second's alone", a, b)
	}
	if _, err := second.Config().ResolveTools(t.Context())[0].Execute(t.Context(), agenttool.Call{ID: "c", Args: []byte("{}")}); err != nil {
		t.Errorf("a call after the first kit closed: %v", err)
	}
	if err := remote.Close(); err != nil {
		t.Fatal(err)
	}
	if got := offered(second); got != "" {
		t.Errorf("tools = %q of a server its owner closed", got)
	}
	if err := second.Close(); err != nil {
		t.Fatal(err)
	}
}

// A borrowed server is one of the kit's MCP servers: its instructions
// are a part under its label, and its tools are held back under tool
// search.
func TestABorrowedServerIsAServerLikeTheOthers(t *testing.T) {
	remote := connected(t, serveInstructed(t, "lookup", "Use lookup first."))
	kit, err := agentkit.New(t.Context(),
		agentkit.WithModel(stubModel{}, "m"),
		agentkit.WithMCPRemote("docs", remote),
		agentkit.WithMCPTransport(serveMCP(t, "other")),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer kit.Close()
	if part, ok := partByID(kit.Parts(), "mcp:docs"); !ok || !strings.Contains(part.Text, "Use lookup first.") || part.Trust == nil || len(part.Trust.Reads) == 0 {
		t.Errorf("part = %+v, want the server's instructions, untrusted", part)
	}
	if got := kit.Tools(); len(got) != 2 || got[0].Source != "mcp:docs" {
		t.Errorf("tools = %v, want the borrowed server's first, as given", got)
	}

	held, err := agentkit.New(t.Context(),
		agentkit.WithModel(stubModel{}, "m"),
		agentkit.WithMCPRemote("docs", remote),
		agentkit.WithToolSearch(agentkit.DeferMCPTools),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	if got := toolNames(held.Config().ResolveTools(t.Context())); !slices.Equal(got, []string{agentkit.ToolSearchTool}) {
		t.Errorf("tools = %v, want the borrowed server's held back", got)
	}
}

func TestABorrowedServerNewRefuses(t *testing.T) {
	remote := connected(t, serveMCP(t, "one"))
	for name, tc := range map[string]struct {
		opts []agentkit.Option
		want string
	}{
		"no remote":  {[]agentkit.Option{agentkit.WithMCPRemote("a", nil)}, "no remote"},
		"a bad name": {[]agentkit.Option{agentkit.WithMCPRemote("#1 a", remote)}, "not a server name"},
		"one name twice": {[]agentkit.Option{
			agentkit.WithMCPRemote("a", remote), agentkit.WithMCPRemote("a", remote),
		}, "two servers named"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := agentkit.New(t.Context(), append(tc.opts, agentkit.WithModel(stubModel{}, "m"))...)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want one saying %q", err, tc.want)
			}
		})
	}
	if state, _ := remote.State(); state != mcpclient.StateLive {
		t.Errorf("a refused kit left the borrowed server %v", state)
	}
}
