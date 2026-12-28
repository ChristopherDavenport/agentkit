package agentkit

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"reflect"
	"slices"
	"testing"

	"github.com/ChristopherDavenport/agentmemory"
)

// Each way a name passes [Definition.Within], or does not.
func TestWithin(t *testing.T) {
	type scopes = []agentmemory.Scope
	for name, tc := range map[string]struct{ d, maker, want Definition }{
		"who it is stays": {
			d:     Definition{Name: "n", Description: "d", Instructions: "i", Model: "m", Effort: "high"},
			maker: Definition{Name: "maker", Instructions: "other", Model: "x"},
			want:  Definition{Name: "n", Description: "d", Instructions: "i", Model: "m", Effort: "high"},
		},
		"an empty maker lets nothing through": {
			d: Definition{Parts: []string{"p"}, Tools: []string{"t", "mcp__s__t"}, Servers: []string{"s"}, Skills: []string{"k", AllSkills}, Memory: scopes{"w"}, MemoryRead: scopes{"r"}},
		},
		"nothing asked for is nothing": {
			maker: Definition{Parts: []string{"p"}, Tools: []string{"t"}, Servers: []string{"s"}, Skills: []string{AllSkills}, Memory: scopes{"w"}, MemoryRead: scopes{"r"}},
		},
		"parts":   {d: Definition{Parts: []string{"a", "b"}}, maker: Definition{Parts: []string{"b", "c"}}, want: Definition{Parts: []string{"b"}}},
		"tools":   {d: Definition{Tools: []string{"a", "b", "a"}}, maker: Definition{Tools: []string{"c", "a"}}, want: Definition{Tools: []string{"a"}}},
		"servers": {d: Definition{Servers: []string{"a", "b"}}, maker: Definition{Servers: []string{"b"}}, want: Definition{Servers: []string{"b"}}},
		"a tool by its server": {
			d: Definition{Tools: []string{"mcp__s__one", "mcp__other__one", "s"}}, maker: Definition{Servers: []string{"s"}},
			want: Definition{Tools: []string{"mcp__s__one"}},
		},
		"a server by one of its tools": {
			d: Definition{Servers: []string{"s"}, Tools: []string{"mcp__s__one", "mcp__s__two"}}, maker: Definition{Tools: []string{"mcp__s__one"}},
			want: Definition{Tools: []string{"mcp__s__one"}},
		},
		"a tool two servers could have, by one of them": {
			d:     Definition{Tools: []string{"mcp__a__b__c", "mcp__a___x", "mcp__a__"}},
			maker: Definition{Servers: []string{"a", "a__b", "a_"}},
		},
		"the same tool by its name": {
			d: Definition{Tools: []string{"mcp__a__b__c"}}, maker: Definition{Tools: []string{"mcp__a__b__c"}},
			want: Definition{Tools: []string{"mcp__a__b__c"}},
		},
		"skills": {d: Definition{Skills: []string{"a", "b"}}, maker: Definition{Skills: []string{"b"}}, want: Definition{Skills: []string{"b"}}},
		"a skill of all": {
			d: Definition{Skills: []string{"a"}}, maker: Definition{Skills: []string{AllSkills}},
			want: Definition{Skills: []string{"a"}},
		},
		"all skills are never passed on": {
			d: Definition{Skills: []string{AllSkills}}, maker: Definition{Skills: []string{AllSkills, "a"}},
		},
		"a scope the maker writes": {
			d: Definition{Memory: scopes{"w"}}, maker: Definition{Memory: scopes{"w"}},
			want: Definition{Memory: scopes{"w"}},
		},
		"a scope the maker only reads": {
			d: Definition{Memory: scopes{"r"}}, maker: Definition{MemoryRead: scopes{"r"}},
			want: Definition{MemoryRead: scopes{"r"}},
		},
		"a scope the maker names in both": {
			d: Definition{Memory: scopes{"b"}}, maker: Definition{Memory: scopes{"b"}, MemoryRead: scopes{"b"}},
			want: Definition{MemoryRead: scopes{"b"}},
		},
		"a scope named in both": {
			d: Definition{Memory: scopes{"b"}, MemoryRead: scopes{"b"}}, maker: Definition{Memory: scopes{"b"}},
			want: Definition{MemoryRead: scopes{"b"}},
		},
		"reading what the maker writes": {
			d: Definition{MemoryRead: scopes{"w"}}, maker: Definition{Memory: scopes{"w"}},
			want: Definition{MemoryRead: scopes{"w"}},
		},
		"a scope the maker lacks": {
			d: Definition{Memory: scopes{"x"}, MemoryRead: scopes{"y"}}, maker: Definition{Memory: scopes{"w"}},
		},
		"a bound over the maker's":  {d: Definition{MaxTurns: 30}, maker: Definition{MaxTurns: 20}, want: Definition{MaxTurns: 20}},
		"a bound under the maker's": {d: Definition{MaxTurns: 10}, maker: Definition{MaxTurns: 20}, want: Definition{MaxTurns: 10}},
		"no bound under the maker's": {
			d: Definition{}, maker: Definition{MaxTurns: 20}, want: Definition{MaxTurns: 20},
		},
		"a bound under none": {d: Definition{MaxTurns: 10}, want: Definition{MaxTurns: 10}},
	} {
		t.Run(name, func(t *testing.T) {
			if got := tc.d.Within(tc.maker); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("Within = %+v, want %+v", got, tc.want)
			}
		})
	}
}

// A field [Definition] gains must be decided on in Within, and here.
func TestWithinDecidesEveryField(t *testing.T) {
	decided := []string{"Name", "Description", "Model", "Effort", "Instructions", "Parts", "Tools", "Servers", "Skills", "Memory", "MemoryRead", "MaxTurns"}
	typ := reflect.TypeFor[Definition]()
	for i := range typ.NumField() {
		if !slices.Contains(decided, typ.Field(i).Name) {
			t.Errorf("Definition.%s is in no test of Within", typ.Field(i).Name)
		}
	}
}

// powers is all an agent of d can reach of a host whose servers' names and
// tools are made to be taken for each other's.
func powers(d Definition) map[string]bool {
	out := map[string]bool{}
	servers := []string{"a", "a_", "a__b", "b"}
	for _, server := range servers {
		// A server names its tools itself, and so as another's.
		for _, as := range servers {
			for _, tool := range []string{"x", "_x", "b__x", "b"} {
				name := "mcp__" + as + "__" + tool
				if d.offers("mcp:"+server, name, servers) {
					out["tool "+name+" of "+server] = true
				}
			}
		}
		if d.hasServer("mcp:" + server) {
			out["server "+server] = true
		}
	}
	for _, tool := range []string{"read", "bash"} {
		if d.offers("WithTools", tool, servers) {
			out["tool "+tool] = true
		}
	}
	for _, p := range d.Parts {
		out["part "+p] = true
	}
	for _, skill := range []string{"k1", "k2"} {
		if slices.Contains(d.Skills, skill) || slices.Contains(d.Skills, AllSkills) {
			out["skill "+skill] = true
		}
	}
	for _, sc := range []agentmemory.Scope{"s1", "s2"} {
		if d.writes(sc) {
			out[fmt.Sprint("write ", sc)] = true
		}
		if slices.Contains(d.Memory, sc) || slices.Contains(d.MemoryRead, sc) {
			out[fmt.Sprint("read ", sc)] = true
		}
	}
	if d.MaxTurns == 0 {
		out["turns without end"] = true
	}
	return out
}

// Whatever definitions say, an agent reaches nothing its maker does not,
// nor what the maker's maker does not, nor what its own definition did not
// ask for.
func TestWithinNeverWidens(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	some := func(names ...string) []string {
		return slices.DeleteFunc(names, func(string) bool { return r.IntN(2) == 0 })
	}
	scopes := func() (out []agentmemory.Scope) {
		for _, s := range some("s1", "s2") {
			out = append(out, agentmemory.Scope(s))
		}
		return out
	}
	random := func() Definition {
		var tools []string
		for _, server := range []string{"a", "a_", "a__b", "b"} {
			for _, tool := range some("x", "_x", "b__x", "b") {
				tools = append(tools, "mcp__"+server+"__"+tool)
			}
		}
		return Definition{
			Parts: some("p1", "p2"), Tools: append(some(tools...), some("read", "bash")...), Servers: some("a", "a_", "a__b", "b"),
			Skills: some("k1", "k2", AllSkills), Memory: scopes(), MemoryRead: scopes(), MaxTurns: r.IntN(2) * 5,
		}
	}
	for range 20_000 {
		d, maker, first := random(), random(), random()
		narrowed := maker.Within(first)
		got := powers(d.Within(narrowed))
		for _, above := range []Definition{d, narrowed, maker, first} {
			have := powers(above)
			for p := range got {
				if !have[p] {
					t.Fatalf("%+v within %+v, itself within %+v, reaches %q, which %+v does not", d, maker, first, p, above)
				}
			}
		}
	}
}

// A definition is a value that is written down and read back.
func TestADefinitionIsWrittenDown(t *testing.T) {
	d := Definition{
		Name: "n", Description: "d", Model: "m", Effort: "low", Instructions: "i", Parts: []string{"p"}, Tools: []string{"t"},
		Servers: []string{"s"}, Skills: []string{"k"}, Memory: []agentmemory.Scope{"w"}, MemoryRead: []agentmemory.Scope{"r"}, MaxTurns: 3,
	}
	b, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	var back Definition
	if err := json.Unmarshal(b, &back); err != nil || !reflect.DeepEqual(back, d) {
		t.Errorf("read back as %+v, %v", back, err)
	}
	if reflect.ValueOf(d).NumField() != 12 {
		t.Error("a field was added that this test does not write")
	}
}
