package agentkit

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"
)

func TestOpenWork(t *testing.T) {
	entry := func(call, phase, kind, id string) agentsession.Entry {
		data, _ := json.Marshal(agenttool.Background{Phase: phase, Kind: kind, ID: id})
		return &agentsession.CustomEntry{NS: agenttool.BackgroundNS, Data: data, CallID: call}
	}
	for name, tc := range map[string]struct {
		entries []agentsession.Entry
		want    []workKey
	}{
		"none":  {},
		"ended": {[]agentsession.Entry{entry("c1", "started", "process", "1"), entry("c1", "ended", "process", "1")}, nil},
		"left running, in the order they started": {[]agentsession.Entry{
			entry("c1", "started", "process", "1"),
			entry("c2", "started", "agent", "a"),
			entry("c1", "ended", "process", "1"),
			entry("c3", "started", "process", "2"),
		}, []workKey{{"c2", "agent", "a"}, {"c3", "process", "2"}}},
		"another call's end ends nothing": {[]agentsession.Entry{
			entry("c1", "started", "process", "1"),
			entry("c2", "ended", "process", "1"),
		}, []workKey{{"c1", "process", "1"}}},
		"started again after it ended": {[]agentsession.Entry{
			entry("c1", "started", "process", "1"),
			entry("c1", "ended", "process", "1"),
			entry("c1", "started", "process", "1"),
		}, []workKey{{"c1", "process", "1"}}},
		"a task and a source are others'": {[]agentsession.Entry{
			entry("c1", "started", agenttool.BackgroundKindTask, "1"),
			entry("", "started", agenttool.BackgroundKindSource, "2"),
		}, nil},
		"another record": {[]agentsession.Entry{&agentsession.CustomEntry{NS: "other", Data: json.RawMessage(`{"phase":"started"}`)}}, nil},
	} {
		if got := openWork(tc.entries); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %+v, want %+v", name, got, tc.want)
		}
	}
}
