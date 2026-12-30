package agentkit

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"math"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agenttool/mcpclient"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/agentturn/session"
)

// MCPEventType is one subscription to an MCP server's events: a type and the
// arguments of its input schema, a JSON object, empty for none.
type MCPEventType struct {
	Name      string
	Arguments json.RawMessage
}

// MCPEventWatch is what [WatchMCPEvents] has an agent watch.
//
// Experimental: agenttool RFC 0002.
type MCPEventWatch struct {
	// Server is the server's name to a reader and in the sources' ids
	// ([mcpclient.SourceID]), so it stays the same across restarts.
	Server string
	// Remote is the server, connected with [mcpclient.WithEvents].
	Remote *mcpclient.Remote
	// Types are the subscriptions.
	Types []MCPEventType
	// Consent is who allowed these events to start runs, as
	// [agentturn.WatchedSource] has it. It is the host's word: empty, the events
	// wait for a run something else starts.
	Consent string
	// Cursors keeps where each subscription is, such as [DirCursors]; nil keeps
	// it for the agent's life. A cursor that cannot be read is reported, and the
	// subscription waits until it can be.
	Cursors agentturn.CursorStore
	// Watcher says whose place in the events Cursors keeps: a new watch goes on
	// from where the last one of the same Watcher was. Two agents that share a
	// store and must each hear every event need two, or the later of them starts
	// after what only the other one took. Empty, the place is of all that watch
	// with none, as for one person's sessions, of which a new one hears what
	// came since the last. While it lasts, a watch goes by its own place.
	Watcher string
	// Session is the session the agent records in, whose events are not
	// delivered again; nil for none.
	Session *agentsession.Session
	// Report is told what ends a subscription for good, and what failed and is
	// tried again, a cursor's reading or saving among it: of one subscription,
	// the same words not again within ten minutes. nil drops them. It may be
	// called from several goroutines.
	Report func(error)
	// Floor is the least time between two polls of a type; zero is mcpclient's.
	Floor time.Duration
}

// WatchMCPEvents has a watch the events of an MCP server, each type as a source
// of its own ([agentturn.Agent.Watch]), until the agent's events close. It
// asks the server what it offers first, so it may take a while. What the server
// does not offer is in the error, and the rest is watched; a server whose types
// cannot be listed is polled for those asked for.
//
// Call it after [Control.TakeUp], which would end these with what an earlier
// process left open. ctx's values are those of
// the runs an event starts, so pass [Control.RunContext]'s; its end stops the
// asking and no watch.
//
// A server whose session has ended is started again. A watch never gives up on
// a server that fails, since somebody set it up: it is tried again after a
// backoff that ends at a minute. It ends for good when the remote is closed,
// or the server offers no events any more or forbids the type.
//
// Experimental: agenttool RFC 0002.
func WatchMCPEvents(ctx context.Context, a *agentturn.Agent, w MCPEventWatch) error {
	if !w.Remote.EventsOffered() {
		return fmt.Errorf("mcp %s: the server does not offer MCP Events", w.Server)
	}
	report := w.Report
	if report == nil {
		report = func(error) {}
	}
	defs, listErr := w.Remote.ListEvents(ctx)
	if err := ctx.Err(); err != nil {
		return err
	}
	if listErr != nil {
		report(fmt.Errorf("mcp %s: listing its events: %w; polling them anyway", w.Server, listErr))
	}
	polled := map[string]bool{}
	for _, d := range defs {
		polled[d.Name] = d.Polls()
	}
	var not []error
	for _, t := range w.Types {
		if listErr == nil && !polled[t.Name] {
			not = append(not, fmt.Errorf("mcp %s: the server has no event type %q that can be polled", w.Server, t.Name))
			continue
		}
		id := mcpclient.SourceID(w.Server, t.Name, t.Arguments)
		var seen []string
		if w.Session != nil {
			seen = session.SeenSourceEvents(w.Session, id, 256)
		}
		src := &mcpSource{remote: w.Remote, name: "mcp " + w.Server + ": events of type " + t.Name, report: report, now: time.Now,
			polls: w.Remote.EventSource(mcpclient.EventLoop{Name: t.Name, Arguments: t.Arguments, Floor: w.Floor})}
		watched := agentturn.WatchedSource{
			ID: id, Source: w.Server + " " + t.Name, Consent: w.Consent, Seen: seen,
			MaxFailures: math.MaxInt, Src: src,
		}
		if w.Cursors != nil {
			watched.Cursors = &mcpCursors{store: w.Cursors, watcher: w.Watcher, src: src}
		}
		if err := a.Watch(ctx, watched); err != nil {
			not = append(not, fmt.Errorf("mcp %s: events of type %s: %w", w.Server, t.Name, err))
		}
	}
	return errors.Join(not...)
}

// mcpSource is one subscription as the agent watches it: mcpclient's source,
// with the server started again when its session ended.
type mcpSource struct {
	remote *mcpclient.Remote
	polls  agenttool.EventSource
	name   string
	report func(error)
	now    func() time.Time

	mu   sync.Mutex
	told map[string]time.Time // when each failure's words were last reported
}

// reportAgain is how long the same words are not reported again.
const reportAgain = 10 * time.Minute

// Watch implements [agenttool.EventSource]. It returns nil, which ends the
// watch, when no later try can do better.
func (s *mcpSource) Watch(ctx context.Context, from string, sink agenttool.EventSink) error {
	switch st, _ := s.remote.State(); st {
	case mcpclient.StateClosed:
		return nil
	case mcpclient.StateLive:
	default:
		// The remote starts it again only when asked; a poll would find the
		// ended session.
		if err := s.remote.Refresh(ctx); err != nil {
			return s.again(ctx, err)
		}
		if !s.remote.EventsOffered() {
			s.report(fmt.Errorf("%s: the server started again offers no MCP Events", s.name))
			return nil
		}
	}
	taker := &refusals{EventSink: sink}
	err := s.polls.Watch(ctx, from, taker)
	var refused *mcpclient.EventError
	switch {
	case err == nil, errors.Is(err, mcpclient.ErrClosed):
		return nil
	case taker.refused.Load():
		return err // the agent has enough waiting: no failure of the server's
	case errors.As(err, &refused) && refused.Code == mcpclient.EventsCodeForbidden:
		s.report(fmt.Errorf("%s: refused, and not asked for again: %w", s.name, err))
		return nil
	}
	return s.again(ctx, err)
}

// again reports err, which a later try may not meet, unless the same words were
// reported within reportAgain.
func (s *mcpSource) again(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return err
	}
	words, now := err.Error(), s.now()
	s.mu.Lock()
	maps.DeleteFunc(s.told, func(_ string, at time.Time) bool { return now.Sub(at) >= reportAgain })
	_, told := s.told[words]
	if !told {
		if s.told == nil {
			s.told = map[string]time.Time{}
		}
		s.told[words] = now
	}
	s.mu.Unlock()
	if !told {
		s.report(fmt.Errorf("%s: %w; trying again", s.name, err))
	}
	return err
}

// mcpCursors is the store as one watch uses it. The agent reads and saves it
// outside the source, so a failure to is reported here.
type mcpCursors struct {
	store   agentturn.CursorStore
	watcher string
	src     *mcpSource

	mu  sync.Mutex
	own string // where this watch is, "" while it does not know
}

func (c *mcpCursors) key(id string) string {
	if c.watcher == "" {
		return id
	}
	return c.watcher + "/" + id
}

func (c *mcpCursors) Load(ctx context.Context, id string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.own != "" {
		return c.own, nil
	}
	cursor, err := c.store.Load(ctx, c.key(id))
	if err != nil {
		return "", c.src.again(ctx, fmt.Errorf("reading where it left off: %w", err))
	}
	c.own = cursor
	return cursor, nil
}

func (c *mcpCursors) Save(ctx context.Context, id, cursor string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.own = cursor
	if err := c.store.Save(ctx, c.key(id), cursor); err != nil {
		return c.src.again(ctx, fmt.Errorf("saving where it left off: %w", err))
	}
	return nil
}

// refusals is the agent's sink, noting that it refused an event.
type refusals struct {
	agenttool.EventSink
	refused atomic.Bool
}

func (r *refusals) Emit(ctx context.Context, ev agenttool.EventOccurrence) error {
	err := r.EventSink.Emit(ctx, ev)
	if err != nil {
		r.refused.Store(true)
	}
	return err
}

// Position implements [agenttool.EventPositioner] when the sink does.
func (r *refusals) Position(ctx context.Context, cursor string) error {
	if p, ok := r.EventSink.(agenttool.EventPositioner); ok {
		return p.Position(ctx, cursor)
	}
	return nil
}

// DirCursors is a cursor store in the directory dir, made when it is first
// written to: a private file for each source, and for each
// [MCPEventWatch.Watcher] of it, replaced whole, so processes that share dir
// never wait for each other. Two that watch as one keep the cursor saved last. A
// cursor is the server's text, and the file's name a hash of what it is kept
// under. A directory or file that another user could write is refused, since a
// cursor read from it would choose what the host hears; unix alone tells.
//
// Experimental: agenttool RFC 0002.
func DirCursors(dir string) agentturn.CursorStore { return dirCursors(dir) }

type dirCursors string

func (d dirCursors) file(id string) string {
	sum := sha256.Sum256([]byte(id))
	return filepath.Join(string(d), hex.EncodeToString(sum[:16]))
}

func (d dirCursors) Load(_ context.Context, id string) (string, error) {
	file := d.file(id)
	if err := cmp.Or(checkPrivate(string(d)), checkPrivate(file)); err != nil {
		return "", err
	}
	b, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	return string(b), err
}

func (d dirCursors) Save(_ context.Context, id, cursor string) error {
	if err := os.MkdirAll(string(d), 0o700); err != nil {
		return err
	}
	if err := checkPrivate(string(d)); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(string(d), ".new-*") // mode 0600
	if err != nil {
		return d.failed(err)
	}
	_, err = tmp.WriteString(cursor)
	if err = errors.Join(err, tmp.Close()); err == nil {
		err = os.Rename(tmp.Name(), d.file(id))
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
		return d.failed(err)
	}
	return nil
}

// failed says what failed a save without the temporary file's name, so that what
// fails the same way each time is said in the same words.
func (d dirCursors) failed(err error) error {
	var pe *fs.PathError
	var le *os.LinkError
	switch {
	case errors.As(err, &pe):
		err = pe.Err
	case errors.As(err, &le):
		err = le.Err
	}
	return fmt.Errorf("writing in %s: %w", string(d), err)
}
