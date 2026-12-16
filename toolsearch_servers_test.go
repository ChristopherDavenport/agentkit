package agentkit_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agenttool"
)

// handServers is a product's own list of servers started at their first
// use, over its own list of held tools: what a ToolSearch built by hand is
// given.
type handServers struct {
	mu      sync.Mutex
	own     []agenttool.Tool
	servers []*handServer
}

type handServer struct {
	name, description string
	tools             []string
	// small says its tools are loaded at once.
	small bool
	// err is what a start fails with, when set.
	err     error
	running bool
	starts  atomic.Int32
	calls   atomic.Int32
}

func (h *handServers) held(context.Context) []agenttool.Tool {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := slices.Clone(h.own)
	for _, sv := range h.servers {
		if !sv.running {
			continue
		}
		for _, n := range sv.tools {
			out = append(out, agenttool.New(sv.name+"__"+n, "The "+n+" tool. More of it.", func(context.Context, agenttool.NoArgs) (string, error) { return "", nil }))
		}
	}
	return out
}

func (h *handServers) list(context.Context) []agentkit.ToolSearchServer {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []agentkit.ToolSearchServer
	for _, sv := range h.servers {
		out = append(out, agentkit.ToolSearchServer{
			Name: sv.name, Description: sv.description, Started: sv.running,
			Start: func(context.Context) ([]string, error) {
				sv.calls.Add(1)
				h.mu.Lock()
				defer h.mu.Unlock()
				if sv.err != nil {
					return nil, sv.err
				}
				if !sv.running {
					sv.running = true
					sv.starts.Add(1)
				}
				if !sv.small {
					return nil, nil
				}
				var load []string
				for _, n := range sv.tools {
					load = append(load, sv.name+"__"+n)
				}
				return load, nil
			},
		})
	}
	return out
}

func newHand(servers ...*handServer) *handServers {
	return &handServers{
		own:     []agenttool.Tool{agenttool.New("local_tool", "A held tool of the product's.", func(context.Context, agenttool.NoArgs) (string, error) { return "", nil })},
		servers: servers,
	}
}

func (h *handServers) search() *agentkit.ToolSearch {
	return agentkit.NewToolSearch(h.held, nil, agentkit.ToolSearchServers(h.list))
}

func webServer() *handServer {
	return &handServer{name: "mcp__web", description: "Fetch pages from the web. And more.", tools: []string{"fetch", "crawl"}}
}

func mailServer() *handServer {
	return &handServer{name: "mcp__mail", description: "Read and send mail.", tools: []string{"send"}, small: true}
}

// searchOutput runs one tool_search call.
func searchOutput(t *testing.T, s *agentkit.ToolSearch, args string) (string, error) {
	t.Helper()
	res, err := s.Tool().Execute(t.Context(), agenttool.Call{ID: "c", Args: []byte(args)})
	return res.Output.Text, err
}

// Design test 1: a server not started is a line of the listing, and a
// keyword search matches it and starts nothing.
func TestAServerNotStartedIsListedAndAKeywordStartsNothing(t *testing.T) {
	web, mail := webServer(), mailServer()
	h := newHand(web, mail)
	s := h.search()

	part, err := s.Part(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"- local_tool: A held tool of the product's.\n",
		"- mcp__web (server, not started): Fetch pages from the web.\n",
		"- mcp__mail (server, not started): Read and send mail.\n",
		"loading it by name starts it",
	} {
		if !strings.Contains(part.Text, want) {
			t.Errorf("listing lacks %q:\n%s", want, part.Text)
		}
	}

	out, err := searchOutput(t, s, `{"query":"web pages"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Servers not started that match") || !strings.Contains(out, "- mcp__web: Fetch pages from the web.") || strings.Contains(out, "mcp__mail") || strings.Contains(out, "loaded") {
		t.Errorf("keyword output = %q, want mcp__web matched and nothing loaded", out)
	}
	if web.calls.Load() != 0 || mail.calls.Load() != 0 {
		t.Errorf("a keyword search started a server: %d, %d", web.calls.Load(), mail.calls.Load())
	}
	// With no held tool at all, the servers alone keep tool_search offered
	// and the listing sent.
	h.own = nil
	if names := toolNames(s.Offer(t.Context(), nil, h.held(t.Context()))); !slices.Equal(names, []string{agentkit.ToolSearchTool}) {
		t.Errorf("Offer = %v, want tool_search for the servers", names)
	}
	if part, _ := s.Part(t.Context()); !strings.Contains(part.Text, "mcp__web") {
		t.Errorf("listing = %q, want the servers", part.Text)
	}
}

// Design test 2: select: a server starts it; a big one lists its tools and
// a small one loads them all, appended after tool_search.
func TestSelectingAServerStartsItAndListsOrLoadsItsTools(t *testing.T) {
	web, mail := webServer(), mailServer()
	h := newHand(web, mail)
	s := h.search()
	s.Load(t.Context(), "local_tool")
	offered := []agenttool.Tool{namedTool(t, "read")}
	before := toolNames(s.Offer(t.Context(), offered, h.held(t.Context())))

	out, err := searchOutput(t, s, `{"query":"select:mcp__web"}`)
	if err != nil {
		t.Fatal(err)
	}
	want := "mcp__web started; load the tools you need by name:\n- mcp__web__fetch: The fetch tool.\n- mcp__web__crawl: The crawl tool."
	if out != want {
		t.Errorf("output = %q, want %q", out, want)
	}
	if got := toolNames(s.Offer(t.Context(), offered, h.held(t.Context()))); !slices.Equal(got, before) {
		t.Errorf("tools = %v after starting a big server, want %v", got, before)
	}

	// A query that is exactly a server's name is the same as select:.
	out, err = searchOutput(t, s, `{"query":"mcp__mail"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out, "1 tool(s) loaded") || !strings.Contains(out, "mcp__mail__send") || strings.Contains(out, "started;") {
		t.Errorf("output = %q, want the small server's tool loaded", out)
	}
	if got := toolNames(s.Offer(t.Context(), offered, h.held(t.Context()))); !slices.Equal(got, append(slices.Clone(before), "mcp__mail__send")) {
		t.Errorf("tools = %v, want %v and mcp__mail__send appended", got, before)
	}
	if listing := agentkit.ToolSearchListing(h.held(t.Context()), h.list(t.Context())...); strings.Contains(listing, "not started") {
		t.Errorf("listing still names a server as not started:\n%s", listing)
	}

	// A server that runs already answers the same way, without a second
	// start.
	out, err = searchOutput(t, s, `{"query":"select:mcp__mail"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "loaded already") || mail.starts.Load() != 1 {
		t.Errorf("output = %q with %d starts, want the tool loaded already and one start", out, mail.starts.Load())
	}
}

// Design test 3: a tool under a server's name starts it and loads that
// tool; one it has not is said so; server and tool in one call start it
// once.
func TestSelectingAToolUnderAServerStartsIt(t *testing.T) {
	web := webServer()
	s := newHand(web).search()
	out, err := searchOutput(t, s, `{"query":"select:mcp__web__crawl"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out, "1 tool(s) loaded") || !strings.Contains(out, "- mcp__web__crawl") || strings.Contains(out, "started;") || strings.Contains(out, "fetch") {
		t.Errorf("output = %q, want crawl loaded alone", out)
	}
	if web.calls.Load() != 1 {
		t.Errorf("%d calls of Start, want 1", web.calls.Load())
	}

	web = webServer()
	s = newHand(web).search()
	out, err = searchOutput(t, s, `{"query":"select:mcp__web__nope"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "mcp__web started;") || !strings.Contains(out, `No deferred tool is named "mcp__web__nope"`) {
		t.Errorf("output = %q, want the server's tools listed and nope named unknown", out)
	}

	web = webServer()
	h := newHand(web)
	s = h.search()
	out, err = searchOutput(t, s, `{"query":"select:mcp__web__fetch, mcp__web, local_tool"}`)
	if err != nil {
		t.Fatal(err)
	}
	if web.calls.Load() != 1 || web.starts.Load() != 1 {
		t.Errorf("%d calls of Start and %d starts, want one of each", web.calls.Load(), web.starts.Load())
	}
	if got := s.Loaded(t.Context()); !slices.Equal(got, []string{"mcp__web__fetch", "local_tool"}) {
		t.Errorf("Loaded = %v, want the call's order", got)
	}
	if !strings.HasPrefix(out, "2 tool(s) loaded") || !strings.Contains(out, "\nmcp__web started;") {
		t.Errorf("output = %q, want both loaded, then the server's tools", out)
	}
}

// A server that does not start is reported on one line, capped, and the
// call is an error only when nothing was loaded or started.
func TestAServerThatDoesNotStart(t *testing.T) {
	web, mail := webServer(), mailServer()
	web.err = errors.New("refused\nby " + strings.Repeat("x", 500))
	s := newHand(web, mail).search()

	out, err := searchOutput(t, s, `{"query":"select:mcp__web__fetch"}`)
	if err == nil {
		t.Fatalf("output = %q, want an error", out)
	}
	line, _, _ := strings.Cut(err.Error(), "\n")
	said, ok := strings.CutPrefix(line, "Server mcp__web did not start: ")
	if !ok || !strings.HasPrefix(said, "refused by x") || len([]rune(said)) > 300 || strings.Contains(err.Error(), "No deferred tool") {
		t.Errorf("error = %q", err)
	}

	out, err = searchOutput(t, s, `{"query":"select:mcp__web,mcp__mail"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out, "1 tool(s) loaded") || !strings.Contains(out, "Server mcp__web did not start") {
		t.Errorf("output = %q, want mail loaded and web reported", out)
	}

	// The next load tries again.
	web.err = nil
	if _, err := searchOutput(t, s, `{"query":"select:mcp__web"}`); err != nil || web.starts.Load() != 1 {
		t.Errorf("retry: %v, %d starts", err, web.starts.Load())
	}
}

// Design test 12: by hand, a resumed conversation's loaded tools start
// their servers, and only theirs.
func TestStartLoadedStartsTheServersOfLoadedTools(t *testing.T) {
	web, mail := webServer(), mailServer()
	h := newHand(web, mail)
	s := agentkit.NewToolSearch(h.held, nil,
		agentkit.ToolSearchServers(h.list),
		agentkit.ToolSearchSeed(func(context.Context) []string { return []string{"read", "mcp__web__fetch"} }),
	)
	// Before it, the list has nothing of the server's.
	if names := toolNames(s.Offer(t.Context(), nil, h.held(t.Context()))); !slices.Equal(names, []string{agentkit.ToolSearchTool}) {
		t.Errorf("Offer = %v, want tool_search alone", names)
	}
	s.StartLoaded(t.Context())
	if web.starts.Load() != 1 || mail.calls.Load() != 0 {
		t.Errorf("web %d starts, mail %d calls; want 1 and 0", web.starts.Load(), mail.calls.Load())
	}
	if names := toolNames(s.Offer(t.Context(), nil, h.held(t.Context()))); !slices.Equal(names, []string{agentkit.ToolSearchTool, "mcp__web__fetch"}) {
		t.Errorf("Offer = %v, want the loaded tool back", names)
	}
	s.StartLoaded(t.Context())
	if web.calls.Load() != 1 {
		t.Errorf("StartLoaded called Start on a running server")
	}
}
