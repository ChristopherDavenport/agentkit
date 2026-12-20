package agentkit_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ChristopherDavenport/agentkit"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// watchedTransport counts the connections made over inner and the
// connections closed.
type watchedTransport struct {
	inner    sdk.Transport
	connects atomic.Int32
	opened   atomic.Int32
	closes   atomic.Int32
}

func (w *watchedTransport) Connect(ctx context.Context) (sdk.Connection, error) {
	w.connects.Add(1)
	conn, err := w.inner.Connect(ctx)
	if err != nil {
		return nil, err
	}
	w.opened.Add(1)
	return &watchedConn{Connection: conn, w: w}, nil
}

type watchedConn struct {
	sdk.Connection
	w *watchedTransport
}

func (c *watchedConn) Close() error {
	c.w.closes.Add(1)
	return c.Connection.Close()
}

// goodServer is a working server offering names.
func goodServer(t *testing.T, names ...string) *watchedTransport {
	return &watchedTransport{inner: serveMCP(t, names...)}
}

// refusing is a server whose transport cannot be opened.
func refusing() *watchedTransport {
	return &watchedTransport{inner: countedTransport{connects: new(atomic.Int32)}}
}

// deaf is a server that opens and then ends the connection before it
// answers initialize.
func deaf() *watchedTransport {
	client, server := sdk.NewInMemoryTransports()
	go func() {
		if conn, err := server.Connect(context.Background()); err == nil {
			_ = conn.Close()
		}
	}()
	return &watchedTransport{inner: client}
}

func TestAMissedMCPConnectIsAnMCPConnectErrorAtItsPosition(t *testing.T) {
	for _, kind := range []struct {
		name string
		bad  func() *watchedTransport
	}{{"transport cannot be opened", refusing}, {"fails at initialize", deaf}} {
		for pos := 0; pos < 3; pos++ {
			t.Run(kind.name+"/"+string(rune('0'+pos)), func(t *testing.T) {
				opts := []agentkit.Option{agentkit.WithModel(stubModel{}, "m")}
				var goods []*watchedTransport
				for i := 0; i < 3; i++ {
					if i == pos {
						opts = append(opts, agentkit.WithMCPTransport(kind.bad()))
						continue
					}
					g := goodServer(t, "tool_"+string(rune('a'+i)))
					goods = append(goods, g)
					opts = append(opts, agentkit.WithMCPTransport(g))
				}
				_, err := agentkit.New(t.Context(), opts...)
				var ce agentkit.MCPConnectError
				if !errors.As(err, &ce) {
					t.Fatalf("err = %v, want an MCPConnectError", err)
				}
				if ce.Index != pos {
					t.Errorf("Index = %d, want %d", ce.Index, pos)
				}
				if !strings.HasPrefix(ce.Label, "#"+string(rune('1'+pos))+" ") {
					t.Errorf("Label = %q", ce.Label)
				}
				want := "agentkit: connecting to MCP server " + ce.Label + ": "
				if !strings.HasPrefix(err.Error(), want) || err.Error() != ce.Error() {
					t.Errorf("err = %q, want it to begin %q and equal the MCPConnectError's", err, want)
				}
				if ce.Err == nil || !strings.HasSuffix(err.Error(), ce.Err.Error()) {
					t.Errorf("Err = %v, text %q", ce.Err, err)
				}
				for _, g := range goods {
					if g.closes.Load() != g.opened.Load() {
						t.Errorf("a good server was left open: %d opened, %d closed", g.opened.Load(), g.closes.Load())
					}
				}
			})
		}
	}
}

func TestSkippingAnMCPServerThatMissedConnecting(t *testing.T) {
	for _, kind := range []struct {
		name string
		bad  func() *watchedTransport
	}{{"transport", refusing}, {"initialize", deaf}} {
		t.Run(kind.name, func(t *testing.T) {
			a, b := goodServer(t, "one_a"), goodServer(t, "two_a", "two_b")
			bad := kind.bad()
			var seen []agentkit.MCPConnectError
			kit, err := agentkit.New(t.Context(),
				agentkit.WithModel(stubModel{}, "m"),
				agentkit.WithMCPTransport(a),
				agentkit.WithMCPTransport(bad),
				agentkit.WithMCPTransport(b),
				agentkit.WithMCPConnectFailure(func(e agentkit.MCPConnectError) error {
					seen = append(seen, e)
					return nil
				}),
			)
			if err != nil {
				t.Fatal(err)
			}
			defer kit.Close()
			if len(seen) != 1 || seen[0].Index != 1 {
				t.Fatalf("called with %+v, want once with Index 1", seen)
			}
			names := toolNames(kit.Config().ResolveTools(t.Context()))
			slices.Sort(names)
			if want := []string{"one_a", "two_a", "two_b"}; !slices.Equal(names, want) {
				t.Errorf("tools = %v, want %v", names, want)
			}
			if a.connects.Load() != 1 || b.connects.Load() != 1 {
				t.Errorf("good servers started %d and %d times, want once each", a.connects.Load(), b.connects.Load())
			}
			if bad.closes.Load() != bad.opened.Load() {
				t.Errorf("the bad server has %d opened and %d closed", bad.opened.Load(), bad.closes.Load())
			}
			var labels []string
			for _, s := range kit.MCPServers() {
				labels = append(labels, s.Label)
			}
			if len(labels) != 2 || !strings.HasPrefix(labels[0], "mcp:#1 ") || !strings.HasPrefix(labels[1], "mcp:#3 ") {
				t.Errorf("servers = %v, want the first and the third, keeping their numbers", labels)
			}
		})
	}
}

func TestTwoMCPServersThatMissedAreEachSkippedInOrder(t *testing.T) {
	var seen []int
	kit, err := agentkit.New(t.Context(),
		agentkit.WithModel(stubModel{}, "m"),
		agentkit.WithMCPTransport(refusing()),
		agentkit.WithMCPTransport(goodServer(t, "ok")),
		agentkit.WithMCPTransport(deaf()),
		agentkit.WithMCPConnectFailure(func(e agentkit.MCPConnectError) error {
			seen = append(seen, e.Index)
			return nil
		}),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer kit.Close()
	if !slices.Equal(seen, []int{0, 2}) {
		t.Fatalf("called for %v, want [0 2]", seen)
	}
	if names := toolNames(kit.Config().ResolveTools(t.Context())); !slices.Equal(names, []string{"ok"}) {
		t.Fatalf("tools = %v", names)
	}
}

func TestAnErrorFromTheMCPConnectFailureFunctionFailsNew(t *testing.T) {
	a := goodServer(t, "one_a")
	stop := errors.New("no, stop")
	var calls int
	_, err := agentkit.New(t.Context(),
		agentkit.WithModel(stubModel{}, "m"),
		agentkit.WithMCPTransport(a),
		agentkit.WithMCPTransport(refusing()),
		agentkit.WithMCPTransport(refusing()),
		agentkit.WithMCPConnectFailure(func(e agentkit.MCPConnectError) error {
			calls++
			return errors.Join(stop, e)
		}),
	)
	var ce agentkit.MCPConnectError
	if !errors.Is(err, stop) || !errors.As(err, &ce) || ce.Index != 1 {
		t.Fatalf("err = %v, want the function's, holding the MCPConnectError for Index 1", err)
	}
	if calls != 1 {
		t.Errorf("called %d times, want once", calls)
	}
	if a.connects.Load() != 1 || a.closes.Load() != 1 {
		t.Errorf("the first server has %d connects and %d closes, want 1 and 1", a.connects.Load(), a.closes.Load())
	}
}

// refusingAfterCancel refuses every connection with the context's error.
type refusingAfterCancel struct{}

func (refusingAfterCancel) Connect(ctx context.Context) (sdk.Connection, error) {
	return nil, ctx.Err()
}

func TestACancelledContextDoesNotAskTheMCPConnectFailureFunction(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var calls int
	_, err := agentkit.New(ctx,
		agentkit.WithModel(stubModel{}, "m"),
		agentkit.WithMCPTransport(refusingAfterCancel{}),
		agentkit.WithMCPConnectFailure(func(agentkit.MCPConnectError) error {
			calls++
			return nil
		}),
	)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want the context's", err)
	}
	if calls != 0 {
		t.Fatalf("called %d times, want none", calls)
	}
}

func TestASkippedMCPServerLeavesNoInstructionsAndTheCollisionOfTwoGoodOnesStillFails(t *testing.T) {
	skip := agentkit.WithMCPConnectFailure(func(agentkit.MCPConnectError) error { return nil })

	kit, err := agentkit.New(t.Context(),
		agentkit.WithModel(stubModel{}, "m"),
		agentkit.WithMCPTransport(refusing()),
		agentkit.WithMCPTransport(serveInstructed(t, "lookup", "Use lookup first.")),
		skip,
	)
	if err != nil {
		t.Fatal(err)
	}
	defer kit.Close()
	for _, p := range kit.Parts() {
		if strings.HasPrefix(p.ID, "mcp:#1 ") {
			t.Errorf("part %q belongs to the skipped server", p.ID)
		}
	}
	if _, ok := partByID(kit.Parts(), kit.MCPServers()[0].Label); !ok {
		t.Errorf("the good server's instructions are missing: %v", kit.MCPServers()[0].Label)
	}

	_, err = agentkit.New(t.Context(),
		agentkit.WithModel(stubModel{}, "m"),
		agentkit.WithMCPTransport(refusing()),
		agentkit.WithMCPTransport(serveMCP(t, "search")),
		agentkit.WithMCPTransport(serveMCP(t, "search")),
		skip,
	)
	var c agentkit.Conflict
	if !errors.As(err, &c) {
		t.Fatalf("err = %v, want a Conflict between the two good servers", err)
	}
}
