package agentkit_test

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agenttool/mcpclient"
	"github.com/ChristopherDavenport/agenttool/mcpserver"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// eventsServer serves the event type deploy, and can be out.
type eventsServer struct {
	url  string
	srv  *mcp.Server
	typ  *mcpserver.EventType
	down atomic.Bool
}

func newEventsServer(t *testing.T) *eventsServer {
	t.Helper()
	srv := mcp.NewServer(&mcp.Implementation{Name: "ci", Version: "1"}, nil)
	evs, err := mcpserver.AddEvents(srv, mcpserver.EventsOptions{DefaultNextPoll: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	object := json.RawMessage(`{"type":"object"}`)
	typ, err := evs.Register(mcpserver.EventDef{Name: "deploy", Description: "a deploy finished", EmitOnly: true, InputSchema: object, PayloadSchema: object,
		Match: func(mcpserver.EventContext, mcpserver.Event, json.RawMessage) bool { return true }})
	if err != nil {
		t.Fatal(err)
	}
	e := &eventsServer{srv: srv, typ: typ}
	h := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if e.down.Load() {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(ts.Close)
	e.url = ts.URL
	return e
}

func (e *eventsServer) emit(t *testing.T, id string) {
	t.Helper()
	if err := e.typ.Emit(mcpserver.Event{ID: id, Data: json.RawMessage(`{}`)}); err != nil {
		t.Fatal(err)
	}
}

// waitFor waits for cond, bounded only so that a failure ends.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for end := time.Now().Add(time.Minute); !cond(); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("no %s", what)
		}
	}
}

// watching is an agent of a kit over a server's events, in the store's session.
type watching struct {
	kit    *agentkit.Kit
	agent  *agentturn.Agent
	remote *mcpclient.Remote
	ctl    *agentkit.Control
	w      agentkit.MCPEventWatch
	mu     sync.Mutex
	told   []string
}

func newWatching(t *testing.T, e *eventsServer, dir string, with ...agentkit.Option) *watching {
	t.Helper()
	remote, err := mcpclient.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: e.url, MaxRetries: -1}, mcpclient.WithEvents(),
		mcpclient.WithReconnect(func(context.Context) (mcp.Transport, error) {
			return &mcp.StreamableClientTransport{Endpoint: e.url, MaxRetries: -1}, nil
		}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = remote.Close() })
	kit, err := agentkit.New(t.Context(), append([]agentkit.Option{agentkit.WithModel(&scriptModel{}, "m"), agentkit.WithEvents(),
		agentkit.WithSession(agentsession.NewMemoryStore(), agentsession.Header{})}, with...)...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = kit.Close() })
	k := &watching{kit: kit, remote: remote, agent: agentturn.New(kit.Config(), kit.AgentOptions()...)}
	t.Cleanup(kit.Attach(k.agent))
	if k.ctl, err = kit.Control(k.agent); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = k.agent.CloseEvents(context.Background()) })
	k.w = agentkit.MCPEventWatch{Server: "ci", Remote: remote, Types: []agentkit.MCPEventType{{Name: "deploy"}}, Consent: agenttool.ConsentConfig,
		Cursors: agentkit.DirCursors(dir), Session: kit.Session(), Floor: time.Millisecond,
		Report: func(err error) { k.mu.Lock(); defer k.mu.Unlock(); k.told = append(k.told, err.Error()) }}
	return k
}

func (k *watching) watch(t *testing.T) error {
	t.Helper()
	return agentkit.WatchMCPEvents(k.ctl.RunContext(t.Context()), k.agent, k.w)
}

func (k *watching) reports(part string) int {
	k.mu.Lock()
	defer k.mu.Unlock()
	n := 0
	for _, s := range k.told {
		if strings.Contains(s, part) {
			n++
		}
	}
	return n
}

// has counts the agent's items that hold the event id.
func (k *watching) has(id string) int {
	n := 0
	for _, it := range k.agent.State().Transcript {
		if b, _ := json.Marshal(it); strings.Contains(string(b), `"`+id+`"`) || strings.Contains(string(b), `\"`+id+`\"`) {
			n++
		}
	}
	return n
}

func polledOnce(t *testing.T, dir string) {
	t.Helper()
	waitFor(t, "first poll", func() bool {
		c, err := agentkit.DirCursors(dir).Load(t.Context(), mcpclient.SourceID("ci", "deploy", nil))
		return err == nil && c != ""
	})
}

// An event wakes the agent on the config's consent. A server that goes away is
// told of, the same words once however many tries fail, and what it says when it
// is back is heard: the watch of the first call never ended.
func TestWatchMCPEventsOutlivesAnOutage(t *testing.T) {
	e, dir := newEventsServer(t), filepath.Join(t.TempDir(), "cursors")
	k := newWatching(t, e, dir)
	if err := k.watch(t); err != nil {
		t.Fatal(err)
	}
	polledOnce(t, dir)
	e.emit(t, "one")
	waitFor(t, "run of the first event", func() bool { return k.has("one") > 0 && !k.agent.State().Running })

	e.down.Store(true)
	for ss := range e.srv.Sessions() {
		_ = ss.Close()
	}
	waitFor(t, "report of the outage", func() bool { return k.reports("trying again") > 0 })
	e.down.Store(false)
	e.emit(t, "two")
	waitFor(t, "event after the outage", func() bool { return k.has("two") > 0 && !k.agent.State().Running })
	k.mu.Lock()
	if seen := slices.Compact(slices.Sorted(slices.Values(k.told))); len(seen) != len(k.told) {
		t.Errorf("told the same words twice: %q", k.told)
	}
	k.mu.Unlock()
	if ended := k.agent.EndedWatches(); len(ended) != 0 {
		t.Errorf("the watch ended: %+v", ended)
	}
	if w := k.agent.Watched(); len(w) != 1 || w[0].Consent != agenttool.ConsentConfig || w[0].Source != "ci deploy" {
		t.Errorf("watched %+v", w)
	}
}

// Without consent an event waits: no run starts for it. The consent is the
// host's alone.
func TestWatchMCPEventsStartsNoRunUnasked(t *testing.T) {
	e, dir := newEventsServer(t), filepath.Join(t.TempDir(), "cursors")
	k := newWatching(t, e, dir)
	k.w.Consent = ""
	if err := k.watch(t); err != nil {
		t.Fatal(err)
	}
	polledOnce(t, dir)
	e.emit(t, "one")
	waitFor(t, "waiting event", func() bool { return k.agent.State().FollowUps == 1 })
	if st := k.agent.State(); st.Running || len(st.Transcript) != 0 {
		t.Errorf("an event with no consent started a run: %+v", st)
	}
	if w := k.agent.Watched(); len(w) != 1 || w[0].Consent != "" {
		t.Errorf("watched %+v", w)
	}
}

// What the server does not offer is said, and the rest is watched; a remote that
// is closed ends the watch for good.
func TestWatchMCPEventsWatchesWhatThereIs(t *testing.T) {
	e, dir := newEventsServer(t), filepath.Join(t.TempDir(), "cursors")
	k := newWatching(t, e, dir)
	k.w.Types = append(k.w.Types, agentkit.MCPEventType{Name: "nope"})
	if err := k.watch(t); err == nil || !strings.Contains(err.Error(), `no event type "nope"`) || strings.Contains(err.Error(), "deploy") {
		t.Errorf("err %v", err)
	}
	if w := k.agent.Watched(); len(w) != 1 {
		t.Fatalf("watched %+v", w)
	}
	polledOnce(t, dir)
	_ = k.remote.Close()
	waitFor(t, "end of the watch", func() bool { return len(k.agent.Watched()) == 0 })
	if ended := k.agent.EndedWatches(); len(ended) != 1 || ended[0].Reason != "ended" {
		t.Errorf("ended %+v", ended)
	}
}

// Another process resumes where the last one was.
func TestWatchMCPEventsResumesFromItsCursor(t *testing.T) {
	e, dir := newEventsServer(t), filepath.Join(t.TempDir(), "cursors")
	first := newWatching(t, e, dir)
	if err := first.watch(t); err != nil {
		t.Fatal(err)
	}
	polledOnce(t, dir)
	e.emit(t, "one")
	waitFor(t, "first event", func() bool { return first.has("one") > 0 && !first.agent.State().Running })
	if err := first.agent.CloseEvents(t.Context()); err != nil {
		t.Fatal(err)
	}
	e.emit(t, "two")
	second := newWatching(t, e, dir)
	if err := second.watch(t); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "event of the time between", func() bool { return second.has("two") > 0 && !second.agent.State().Running })
	if second.has("one") > 0 {
		t.Error("an event was delivered again")
	}
}

// Two agents that share the directory, each a watcher of its own, both hear an
// event, though only one was there; one of the same name goes on after the other.
func TestWatchMCPEventsKeepsWatchersApart(t *testing.T) {
	e, dir := newEventsServer(t), filepath.Join(t.TempDir(), "cursors")
	watch := func(name string) *watching {
		k := newWatching(t, e, dir)
		k.w.Watcher = name
		if err := k.watch(t); err != nil {
			t.Fatal(err)
		}
		waitFor(t, "first poll of "+name, func() bool {
			c, err := k.w.Cursors.Load(t.Context(), name+"/"+mcpclient.SourceID("ci", "deploy", nil))
			return err == nil && c != ""
		})
		return k
	}
	hears := func(k *watching, id string) {
		t.Helper()
		waitFor(t, "event "+id, func() bool { return k.has(id) > 0 && !k.agent.State().Running })
	}
	if err := watch("a").agent.CloseEvents(t.Context()); err != nil {
		t.Fatal(err)
	}
	b := watch("b")
	e.emit(t, "one")
	hears(b, "one")
	if err := b.agent.CloseEvents(t.Context()); err != nil {
		t.Fatal(err)
	}
	hears(watch("a"), "one")
	again := watch("b")
	e.emit(t, "two")
	hears(again, "two")
	if again.has("one") > 0 {
		t.Error("b was given one again")
	}
}

// countedCursors counts the loads that are over.
type countedCursors struct {
	agentturn.CursorStore
	loads atomic.Int32
}

func (c *countedCursors) Load(ctx context.Context, id string) (string, error) {
	defer c.loads.Add(1)
	return c.CursorStore.Load(ctx, id)
}

// A cursor that cannot be read is told of once, and the watch goes on from it
// when it can be.
func TestWatchMCPEventsTellsOfACursorItCannotRead(t *testing.T) {
	e, dir := newEventsServer(t), filepath.Join(t.TempDir(), "cursors")
	first := newWatching(t, e, dir)
	if err := first.watch(t); err != nil {
		t.Fatal(err)
	}
	polledOnce(t, dir)
	if err := first.agent.CloseEvents(t.Context()); err != nil {
		t.Fatal(err)
	}
	e.emit(t, "one")
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 1 {
		t.Fatalf("%d files, %v", len(files), err)
	}
	// A directory in the file's place cannot be read as one, by root either.
	file, away := filepath.Join(dir, files[0].Name()), filepath.Join(t.TempDir(), "cursor")
	if err := errors.Join(os.Rename(file, away), os.Mkdir(file, 0o700)); err != nil {
		t.Fatal(err)
	}
	k := newWatching(t, e, dir)
	counted := &countedCursors{CursorStore: k.w.Cursors}
	k.w.Cursors = counted
	if err := k.watch(t); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "second try", func() bool { return counted.loads.Load() > 1 })
	if n := k.reports("events of type deploy: reading where it left off: "); n != 1 {
		t.Errorf("told %d times, want once: %q", n, k.told)
	}
	if err := errors.Join(os.Remove(file), os.Rename(away, file)); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "event since the cursor", func() bool { return k.has("one") > 0 && !k.agent.State().Running })
}

func TestDirCursors(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "a", "cursors")
	c, ctx := agentkit.DirCursors(dir), t.Context()
	if got, err := c.Load(ctx, "mcp:1"); got != "" || err != nil {
		t.Errorf("with nothing saved: %q, %v", got, err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a load made the directory: %v", err)
	}
	for id, v := range map[string]string{"mcp:1": "first", "../mcp:2": "other"} {
		if err := errors.Join(c.Save(ctx, id, "x"), c.Save(ctx, id, v)); err != nil {
			t.Fatal(err)
		}
	}
	// Many at once, as sessions of several processes do.
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			if err := agentkit.DirCursors(dir).Save(ctx, "mcp:3", "same"); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	for id, want := range map[string]string{"mcp:1": "first", "../mcp:2": "other", "mcp:3": "same"} {
		if got, err := c.Load(ctx, id); got != want || err != nil {
			t.Errorf("%s: %q, %v; want %q", id, got, err, want)
		}
	}
	// What fails again is said in the same words, to be told once.
	in := filepath.Join(t.TempDir(), "blocked")
	blocked := agentkit.DirCursors(in)
	if err := blocked.Save(ctx, "s", "1"); err != nil {
		t.Fatal(err)
	}
	only, _ := os.ReadDir(in)
	file := filepath.Join(in, only[0].Name())
	if err := errors.Join(os.Remove(file), os.Mkdir(file, 0o700)); err != nil {
		t.Fatal(err)
	}
	first, again := blocked.Save(ctx, "s", "2"), blocked.Save(ctx, "s", "3")
	if first == nil || again == nil || first.Error() != again.Error() {
		t.Errorf("%v, then %v", first, again)
	}
	files, _ := os.ReadDir(dir)
	if len(files) != 3 {
		t.Errorf("%d files, want one a source", len(files))
	}
	for _, f := range files {
		if fi, _ := f.Info(); fi.Mode().Perm()&0o077 != 0 {
			t.Errorf("%s is mode %v", f.Name(), fi.Mode())
		}
	}
}

// What another user could write is neither read nor, a directory, written to.
func TestDirCursorsRefusesWhatOthersCanWrite(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no mode bits")
	}
	dir := filepath.Join(t.TempDir(), "cursors")
	c, ctx := agentkit.DirCursors(dir), t.Context()
	if err := c.Save(ctx, "s", "1"); err != nil {
		t.Fatal(err)
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 1 {
		t.Fatalf("%d files, %v", len(files), err)
	}
	refused := func(what string, err error) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), "writable by other users") {
			t.Errorf("%s: %v", what, err)
		}
	}
	file := filepath.Join(dir, files[0].Name())
	if err := os.Chmod(file, 0o620); err != nil {
		t.Fatal(err)
	}
	_, err = c.Load(ctx, "s")
	refused("a file the group can write", err)
	if err := errors.Join(os.Chmod(file, 0o600), os.Chmod(dir, 0o702)); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"s", "never saved"} {
		_, err = c.Load(ctx, id)
		refused("reading in a directory others can write", err)
	}
	refused("writing in a directory others can write", c.Save(ctx, "s", "2"))
	// Others reading it is no matter: the files are private.
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if got, err := c.Load(ctx, "s"); got != "1" || err != nil {
		t.Errorf("%q, %v", got, err)
	}
}

// A cursor that cannot be saved is told of, once, and the events still arrive.
func TestWatchMCPEventsTellsOfACursorItCannotSave(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no mode bits")
	}
	e, dir := newEventsServer(t), filepath.Join(t.TempDir(), "cursors")
	k := newWatching(t, e, dir)
	if err := k.watch(t); err != nil {
		t.Fatal(err)
	}
	polledOnce(t, dir)
	if err := os.Chmod(dir, 0o777); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	const words = "events of type deploy: saving where it left off: "
	for _, id := range []string{"one", "two"} {
		e.emit(t, id)
		waitFor(t, "event "+id, func() bool { return k.has(id) > 0 && !k.agent.State().Running })
		waitFor(t, "report of the save", func() bool { return k.reports(words) > 0 })
	}
	// Its events done with, the second event's cursor has been tried too.
	if err := k.agent.CloseEvents(t.Context()); err != nil {
		t.Fatal(err)
	}
	if n := k.reports(words); n != 1 {
		t.Errorf("told %d times, want once: %q", n, k.told)
	}
}
