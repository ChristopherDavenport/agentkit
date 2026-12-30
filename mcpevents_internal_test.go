package agentkit

import (
	"errors"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentturn"
)

// The same words are reported again only ten minutes later, whatever came in
// between, and what was told that long ago is not kept.
func TestAnMCPSourceReportsTheSameWordsOnceInTenMinutes(t *testing.T) {
	var told []string
	now := time.Now()
	s := &mcpSource{name: "x", now: func() time.Time { return now }, report: func(err error) { told = append(told, err.Error()) }}
	down, gone := errors.New("down"), errors.New("gone")
	for i, step := range []struct {
		after time.Duration
		err   error
		want  int
	}{
		{0, down, 1},
		{0, down, 1},
		{time.Minute, gone, 2},
		{time.Minute, down, 2},
		{8*time.Minute - time.Nanosecond, down, 2},
		{time.Nanosecond, down, 3}, // ten minutes after it was first told
		{0, gone, 3},
		{reportAgain, gone, 4},
	} {
		now = now.Add(step.after)
		if err := s.again(t.Context(), step.err); !errors.Is(err, step.err) {
			t.Errorf("again gave %v", err)
		}
		if len(told) != step.want {
			t.Errorf("step %d: told %d times, want %d: %q", i, len(told), step.want, told)
		}
	}
	if len(s.told) != 1 {
		t.Errorf("kept %v, want the last alone", s.told)
	}
}

// Of two watches that share a place, each goes on from its own while it lasts,
// and a new one from the place saved last.
func TestAnMCPWatchGoesByItsOwnPlace(t *testing.T) {
	store, ctx := &agentturn.MemoryCursors{}, t.Context()
	a, b := &mcpCursors{store: store}, &mcpCursors{store: store}
	for _, c := range []*mcpCursors{a, b} {
		if got, err := c.Load(ctx, "s"); got != "" || err != nil {
			t.Fatalf("%q, %v", got, err)
		}
	}
	if err := errors.Join(a.Save(ctx, "s", "1"), b.Save(ctx, "s", "2")); err != nil {
		t.Fatal(err)
	}
	for want, c := range map[string]*mcpCursors{"1": a, "2": {store: store}} {
		if got, err := c.Load(ctx, "s"); got != want || err != nil {
			t.Errorf("%q, %v; want %q", got, err, want)
		}
	}
}
