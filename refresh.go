package agentkit

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/ChristopherDavenport/agentmemory"
	"github.com/ChristopherDavenport/agentpolicy/guard"
	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/agentturn/session"
	"github.com/ChristopherDavenport/openresponses"
)

// Refresh says when the kit renders a conversation's instructions again:
// the memory block, the [WithPart] parts, the MCP servers' instructions
// and the skill catalogue under [WithSkillFilter], which are the parts
// that can change between requests. [WithInstructionRefresh] takes one;
// [RefreshEachCall], [RefreshNever] and [RefreshWhenCold] make them.
//
// The instructions are the start of every request, and a provider's
// prompt cache is keyed on a request's start: a part that changes
// re-writes everything after it. A memory block another session wrote
// to between two turns costs the whole conversation's prefix. The held
// modes keep the instructions byte for byte as they were rendered while
// re-rendering them would cost a cached prefix, and tell the model what
// changed in memory meanwhile as a message instead, [Kit.MemoryNote].
type Refresh struct {
	mode refreshMode
	ttl  time.Duration
}

type refreshMode int

const (
	refreshEachCall refreshMode = iota
	refreshNever
	refreshWhenCold
)

// RefreshEachCall renders the instructions again before every model
// call, so the model sees memory as it stands at each request. It is
// the default.
func RefreshEachCall() Refresh { return Refresh{} }

// RefreshNever renders a conversation's instructions once and holds
// them: a later request carries the same text until the prefix is
// re-written anyway, by a fold, a change of the request's model or tool
// list, a memory block that no longer fits its share of
// [WithInstructionBudget] or a drop that flips, or a conversation the
// kit holds nothing for and whose session does not say what its last
// request carried, [Kit.restorePin]. Then they are rendered fresh and
// held again. A
// change to memory meanwhile is told to the model by [Kit.MemoryNote];
// a change to another part waits for the next fresh render.
func RefreshNever() Refresh { return Refresh{mode: refreshNever} }

// RefreshWhenCold is [RefreshNever] while the conversation's prompt
// cache is warm, and renders the instructions fresh at the first call
// after it has gone cold: when ttl or more has passed since the
// conversation's last model call. A cold prefix is written again
// whatever it holds, so the fresh render costs nothing the cache would
// have saved. ttl is the provider's cache lifetime, which the product
// knows and the kit does not: five minutes for Anthropic's default, an
// hour for its extended lifetime. A ttl of zero or less renders before
// every call, as [RefreshEachCall].
func RefreshWhenCold(ttl time.Duration) Refresh {
	if ttl <= 0 {
		return Refresh{}
	}
	return Refresh{mode: refreshWhenCold, ttl: ttl}
}

// held reports whether r holds the instructions between renders.
func (r Refresh) held() bool { return r.mode != refreshEachCall }

// pinnedRender is the instructions held for one conversation under a
// held [Refresh]: the parts its requests carry, as the guards left them,
// and the state each fresh render would have put in place, kept until
// the next fresh render.
type pinnedRender struct {
	// comp is the composition the parts are, nil for the kit's own.
	comp *childComposition
	// sent is the parts the requests carry, text their join; base the
	// parts as the layers rendered them, the kit's own, and carried what
	// bounded the memory block, which a note's render is bounded by too.
	sent, base, carried []Part
	text                string
	// man is the view: the manifest of the memory the model has been
	// shown, the held block and every note since. A write is based on it.
	man agentmemory.Manifest
	// memory says the block was rendered, dropped that the budget
	// dropped it.
	memory, dropped bool
	// hidden says the memory was kept from the conversation,
	// [WithMemoryFilter].
	hidden bool
	// left is how many entries the model was last told a memory server's
	// snapshot leaves out.
	left int
	// The omissions of the render, for Kit.PartsFor: the kit's own
	// layers', and a composition's.
	memOm, partOm, mcpOm []Omission
	childOm              []Omission
	// last is when the conversation's last model call was made, prefix
	// the digest of what its request began with besides the instructions.
	last   time.Time
	prefix string
	// folded is set when a fold re-wrote the conversation's transcript.
	folded bool
	// noteRun and noteTurn are the turn Kit.MemoryNote last ran for, and
	// thaw its decision that the turn's call renders fresh.
	noteRun  string
	noteTurn int
	thaw     bool
	// own is the memory writes this conversation made since the last
	// note, by part ID, which a note does not tell it of.
	own map[string]ownWrite
}

// ownWrite is a memory write a conversation made: the entry's hash after
// it, and whether it forgot the entry.
type ownWrite struct {
	hash    string
	deleted bool
}

// pinKey is the conversation a request's held instructions are kept
// under: its grant scope, [Kit.GrantScope], the session the run records
// into, so a child agent recorded in its own session, under the
// conversation's scope or a scope of its own, holds its own, and the
// composition of a [Kit.ChildConfig] child's run, so a child recorded in
// no session of its own, whose context carries its parent's session,
// holds its own apart from its parent's.
func (k *Kit) pinKey(ctx context.Context) string {
	key := k.GrantScope(ctx) + "\x00" + session.SessionIDFromContext(ctx)
	if c := k.runComposition(ctx); c != nil {
		key += fmt.Sprintf("\x00%p", c)
	}
	return key
}

// runComposition returns the composition whose child the run on ctx is, as
// [Kit.markChildRun] kept it, or nil for a run of the kit's own.
func (k *Kit) runComposition(ctx context.Context) *childComposition {
	id := agentturn.RunIDFromContext(ctx)
	if id == "" {
		return nil
	}
	k.crmu.Lock()
	defer k.crmu.Unlock()
	c, _ := k.childRuns.get(id)
	return c
}

// markChildRun keeps that the run on ctx is a child of composition c,
// which [Kit.pinKey] keys its held instructions by. A child's BeforeTurn
// marks it first, ahead of [Kit.MemoryNote], and its BeforeModelCall
// again, for a child whose BeforeTurn a product replaced.
func (k *Kit) markChildRun(ctx context.Context, c *childComposition) {
	id := agentturn.RunIDFromContext(ctx)
	if id == "" {
		return
	}
	k.crmu.Lock()
	defer k.crmu.Unlock()
	if old, ok := k.childRuns.get(id); !ok || old != c {
		k.childRuns.put(id, c)
	}
}

// pinFor returns the instructions held under key, taking over a fork's
// seed, [Kit.seedFork], when the conversation has none and its session
// is a fork's. The caller holds mu.
func (k *Kit) pinFor(ctx context.Context, key string) *pinnedRender {
	if p, ok := k.pins.get(key); ok {
		return p
	}
	sid := session.SessionIDFromContext(ctx)
	if sid == "" {
		return nil
	}
	seed, ok := k.forkPins.get(sid)
	if !ok {
		return nil
	}
	k.forkPins.delete(sid)
	k.pins.put(key, seed)
	return seed
}

// requestPrefix digests what a request begins with besides its
// instructions: the model, the tool list and the first input item. A
// request whose digest differs from the conversation's last one re-writes
// the cached prefix anyway, a fold having replaced the transcript's start
// or the tools having changed, so its instructions are rendered fresh.
func requestPrefix(req *openresponses.Request) string {
	h := sha256.New()
	h.Write([]byte(req.Model))
	h.Write([]byte{0})
	if tools, err := json.Marshal(req.Tools); err == nil {
		h.Write(tools)
	}
	h.Write([]byte{0})
	if len(req.Input) > 0 {
		if first, err := json.Marshal(req.Input[0]); err == nil {
			h.Write(first)
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

// heldFor returns the instructions to send a request under a held
// [Refresh], or nil when they are to be rendered fresh: the conversation
// has none held, or holds another composition's or a render [WithMemoryFilter]
// decided otherwise for; [Kit.MemoryNote] did not
// run for this turn, so a change to memory would go untold, or decided
// the turn renders fresh, the cache having gone cold or the block's drop
// having flipped; a fold re-wrote the transcript; the request begins
// otherwise than the last, [requestPrefix]; or the held memory block no
// longer fits what the budget leaves it beside the parts as they stand
// now, now. A request held is stamped as the conversation's last call.
func (k *Kit) heldFor(ctx context.Context, s *settings, comp *childComposition, req *openresponses.Request, now func(*pinnedRender) []Part) *pinnedRender {
	key, prefix, hidden := k.pinKey(ctx), requestPrefix(req), k.HidesMemory(ctx)
	stamp := k.now()
	k.mu.Lock()
	defer k.mu.Unlock()
	p := k.pinFor(ctx, key)
	switch {
	case p == nil, p.comp != comp, p.hidden != hidden, p.folded, p.prefix != "" && p.prefix != prefix:
		return nil
	case p.noteRun != agentturn.RunIDFromContext(ctx) || p.noteTurn != agentturn.TurnFromContext(ctx):
		return nil
	case p.thaw:
		return nil
	case p.memory && !p.dropped && s.budget > 0 && !fits(p.carried, memoryShare(s.budget, now(p))):
		return nil
	}
	p.last, p.prefix = stamp, prefix
	return p
}

// restorePin is the instructions a conversation of the kit's own that
// holds nothing held when its session was last written, read from the
// session the run on ctx records into, [Kit.recorderFor]'s: what the
// path's last model response was sent with, the configuration in force
// at it, and the manifest of memory in force there as the view, with the
// response's time as the conversation's last call. A conversation
// resumed while its prompt cache is still warm then begins as it ended,
// and [Kit.MemoryNote] tells it what changed in memory meanwhile;
// whether the cache is warm is MemoryNote's decision, as for any held
// conversation. It returns nil, so the call renders fresh, for a child's
// run, a conversation with no session or no response on its path, a
// configuration that does not name its parts, or a memory block the path
// shows no manifest for; a held render that no longer fits the budget is
// refused at the call, [Kit.heldFor].
func (k *Kit) restorePin(ctx context.Context, s *settings) *pinnedRender {
	if k.runComposition(ctx) != nil {
		return nil
	}
	rec := k.recorderFor(ctx)
	if rec == nil {
		return nil
	}
	sess := k.sessionOf(ctx, rec, runSessionID(ctx, rec))
	if sess == nil {
		return nil
	}
	path := sess.Path(sess.Leaf())
	last := -1
	for i := len(path) - 1; i >= 0 && last < 0; i-- {
		if _, ok := path[i].(*agentsession.ResponseEntry); ok {
			last = i
		}
	}
	if last < 0 {
		return nil
	}
	sent, err := agentsession.BuildContext(path[:last+1])
	if err != nil || len(sent.Settings.InstructionsParts) == 0 {
		return nil
	}
	parts := sent.Settings.InstructionsParts
	for _, part := range parts {
		if part.ID == "" {
			return nil
		}
	}
	p := &pinnedRender{
		sent:    parts,
		base:    parts,
		carried: parts,
		text:    agentsession.JoinInstructions(parts),
		last:    path[last].Base().Timestamp,
		left:    leftOutIn(parts),
		hidden:  k.HidesMemory(ctx),
	}
	if p.text != sent.Settings.Instructions {
		return nil
	}
	block := len(selectGroups(parts, map[string]bool{PartMemory: true})) > 0
	if s.memStore != nil && !p.hidden {
		var f manifestFold
		for _, e := range path[:last+1] {
			if c, ok := e.(*agentsession.CustomEntry); ok && c.NS == agentmemory.ManifestNS {
				f.apply(c)
			}
		}
		if _, ok := f.inForce(); !ok {
			return nil
		}
		p.man, p.memory = f.fold.Manifest(), true
		p.dropped = droppedRender(p.man)
		if block == p.dropped {
			return nil
		}
	} else if block {
		return nil
	}
	return p
}

// childCarried is what a request of composition c carries beside its
// memory block, the share of the budget left to the block: the child's
// own prompt and the groups it takes of base, with the skills group
// under [WithSkillFilter] taken from filtered, the catalogue as the
// filter left it for the conversation, since base keeps the whole one.
func (k *Kit) childCarried(c *childComposition, base, filtered []Part) []Part {
	parts := append(slices.Clone(c.own), selectGroups(base, c.want)...)
	if k.refilter != nil && c.want[PartSkills] {
		parts = withGroup(parts, PartSkills, selectGroups(filtered, map[string]bool{PartSkills: true}), k.order)
	}
	return parts
}

// sendHeldChild sends req the instructions p holds for a conversation of
// composition c, as [Kit.childInstructions] sends a fresh render: the
// composition's last render and drop become the held render's, the
// run's memory writes are based on the view p holds, the held block and
// the notes since, which is recorded as the manifest in force, and the
// memory tools are trimmed as the held block's drop says.
func (k *Kit) sendHeldChild(ctx context.Context, req *openresponses.Request, c *childComposition, p *pinnedRender) error {
	k.mu.Lock()
	text, view, memory, dropped := p.text, p.man, p.memory, p.dropped
	c.last, c.lastOmitted, c.dropped = p.sent, p.childOm, memory && dropped
	if memory {
		if id := agentturn.RunIDFromContext(ctx); id != "" {
			k.rendered.put(id, memoryRender{man: view, dropped: dropped, own: map[string]ownWrite{}})
		}
	}
	k.mu.Unlock()
	if memory {
		if err := k.record(ctx, view); err != nil {
			return err
		}
	}
	req.Instructions = text
	k.trimMemoryTools(ctx, req, dropped)
	return nil
}

// fits reports whether the memory group of parts fits limit, the share
// [memoryPart] renders it under: zero for no bound.
func fits(parts []Part, limit int64) bool {
	if limit == 0 {
		return true
	}
	if limit < 0 {
		return false
	}
	return int64(len(agentsession.JoinInstructions(selectGroups(parts, map[string]bool{PartMemory: true})))) <= limit
}

// pin holds r as the instructions of the conversation on ctx, rendered
// fresh for the request: the turn's note decision stands, so a retry in
// the same turn is held.
func (k *Kit) pin(ctx context.Context, comp *childComposition, req *openresponses.Request, r rendered, carried []Part, childOm []Omission) {
	p := &pinnedRender{
		comp:     comp,
		sent:     r.sent,
		base:     r.base,
		carried:  carried,
		text:     agentsession.JoinInstructions(r.sent),
		man:      r.man,
		memory:   r.memory,
		dropped:  r.dropped,
		hidden:   k.HidesMemory(ctx),
		left:     leftOutIn(r.sent),
		memOm:    r.memOm,
		partOm:   r.partOm,
		mcpOm:    r.mcpOm,
		childOm:  childOm,
		last:     k.now(),
		prefix:   requestPrefix(req),
		noteRun:  agentturn.RunIDFromContext(ctx),
		noteTurn: agentturn.TurnFromContext(ctx),
	}
	k.mu.Lock()
	k.pins.put(k.pinKey(ctx), p)
	k.mu.Unlock()
}

// markFolded says the conversation on ctx was folded: its transcript's
// start is re-written, so its next request renders the instructions
// fresh.
func (k *Kit) markFolded(ctx context.Context) {
	if !k.refresh.held() {
		return
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if p, ok := k.pins.get(k.pinKey(ctx)); ok {
		p.folded = true
	}
}

// noteOwnWrite keeps a memory write the conversation on ctx made, from
// the journal record its result carries, so [Kit.MemoryNote] does not
// tell the conversation of its own write.
func (k *Kit) noteOwnWrite(ctx context.Context, res agenttool.Result) {
	if !k.refresh.held() {
		return
	}
	var c agentmemory.Change
	switch d := res.Details.(type) {
	case agentmemory.WriteRecord:
		c = d.Change
	case *agentmemory.WriteRecord:
		if d == nil {
			return
		}
		c = d.Change
	default:
		return
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	p, ok := k.pins.get(k.pinKey(ctx))
	if !ok {
		return
	}
	if p.own == nil {
		p.own = map[string]ownWrite{}
	}
	p.own[agentmemory.PartID(c.Entry.Scope, c.Entry.Name)] = ownWrite{hash: c.Entry.Hash, deleted: c.Entry.Deleted}
}

// seedFork hands the instructions the conversation on ctx holds to the
// fork its call callID starts, recorded by rec: the fork's first request
// then begins as its parent's did, even after another session wrote to
// memory, and a provider's cache serves it what the parent wrote.
func (k *Kit) seedFork(ctx context.Context, rec *session.Recorder, callID string) {
	if !k.refresh.held() {
		return
	}
	k.mu.Lock()
	p, ok := k.pins.get(k.pinKey(ctx))
	k.mu.Unlock()
	if !ok {
		return
	}
	sid := session.SessionIDFromContext(rec.ChildContext(ctx, callID))
	if sid == "" {
		return
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	seed := *p
	seed.own, seed.noteRun, seed.noteTurn, seed.thaw, seed.folded = nil, "", 0, false, false
	k.forkPins.put(sid, &seed)
}

// MemoryNote is the BeforeTurn hook of a held [Refresh],
// [WithInstructionRefresh]: it tells the model what changed in memory
// since its conversation's memory block was rendered, which the held
// instructions no longer show. The kit chains it into
// [agentturn.Config.BeforeTurn] after its own hooks, and
// [Kit.ChildConfig] into a composed child's; a product that replaces
// BeforeTurn chains it again, or each request renders its instructions
// fresh, as under [RefreshEachCall], so holding never hides a change.
//
// At each turn it decides whether the turn's call renders the
// instructions fresh: under [RefreshWhenCold] when the conversation's
// cache has gone cold, and under either held mode when the conversation
// holds nothing or the block's drop under [WithInstructionBudget] has
// flipped. A fresh render shows memory as it stands, so nothing is told.
// Otherwise it renders the block fresh and compares it with what the
// model has been shown, the held block and the notes since: an entry
// added or changed, given in full as the block renders it, an entry
// forgotten, and one now left out over the budget, by name and size. A
// write the conversation made itself is not told. What is left, if
// anything, is one user message, marked with [agentturn.WithProvenance]
// as composed from the memory entries it names, with their trust, and
// ending with the block's summary as it stands; from then on the
// conversation's memory writes are based on what the message said, so a
// save of an entry it told is not a lost update. It returns nothing
// under [RefreshEachCall], or for a kit without memory.
//
// Over [WithMemoryServer], in every mode, it also tells a conversation once
// when the server does not answer and its memory is the last known.
func (k *Kit) MemoryNote(ctx context.Context, info agentturn.TurnStartInfo) (openresponses.Items, error) {
	if k == nil || k.note == nil {
		return nil, nil
	}
	return k.note(ctx, info)
}

// memoryNote is [Kit.MemoryNote] over New's settings and the kit's input
// guards, which run over each entry the note gives.
func (k *Kit) memoryNote(s *settings, guards guard.Chain) func(context.Context, agentturn.TurnStartInfo) (openresponses.Items, error) {
	return func(ctx context.Context, info agentturn.TurnStartInfo) (openresponses.Items, error) {
		key := k.pinKey(ctx)
		stamp, hidden := k.now(), k.HidesMemory(ctx)
		k.mu.Lock()
		p := k.pinFor(ctx, key)
		if p == nil {
			k.mu.Unlock()
			r := k.restorePin(ctx, s)
			if r == nil {
				return nil, nil
			}
			k.mu.Lock()
			if p = k.pinFor(ctx, key); p == nil {
				p = r
				k.pins.put(key, p)
			}
		}
		p.noteRun, p.noteTurn, p.thaw = info.RunID, info.Turn, false
		if k.refresh.mode == refreshWhenCold && stamp.Sub(p.last) >= k.refresh.ttl {
			p.thaw = true
			k.mu.Unlock()
			return nil, nil
		}
		if !p.memory || s.memStore == nil || hidden {
			k.mu.Unlock()
			return nil, nil
		}
		carried, view, dropped, own := p.carried, p.man, p.dropped, p.own
		p.own = nil
		k.mu.Unlock()

		group, man, om, drop, err := memoryPart(ctx, s, memoryShare(s.budget, carried))
		if err != nil {
			return nil, err
		}
		k.mu.Lock()
		if now, ok := k.pins.get(key); !ok || now != p {
			k.mu.Unlock()
			return nil, nil
		}
		if drop != dropped {
			p.thaw = true
			k.mu.Unlock()
			return nil, nil
		}
		p.man = man
		if dropped {
			k.mu.Unlock()
			return nil, nil
		}
		left := leftOutIn(group)
		counted := left == p.left
		p.left = left
		k.mu.Unlock()
		return k.composeNote(ctx, guards, view, man, group, om, own, left, counted)
	}
}

// composeNote is the note of what changed between view, the memory the
// model was shown, and man, the fresh render whose parts are group and
// whose omissions are om, less the writes own the conversation made. left is
// how many entries the render leaves out as no store's, and counted
// says the model knows that number.
func (k *Kit) composeNote(ctx context.Context, guards guard.Chain, view, man agentmemory.Manifest, group []Part, om []Omission, own map[string]ownWrite, left int, counted bool) (openresponses.Items, error) {
	shown := func(m agentmemory.Manifest) (map[string]agentmemory.ManifestEntry, map[string]agentmemory.ManifestEntry) {
		in, out := map[string]agentmemory.ManifestEntry{}, map[string]agentmemory.ManifestEntry{}
		for _, e := range m.Entries {
			in[agentmemory.PartID(e.Scope, e.Name)] = e
		}
		for _, e := range m.Omitted {
			if e.Reason == agentmemory.OmitIndex {
				in[agentmemory.PartID(e.Scope, e.Name)] = e
			} else {
				out[agentmemory.PartID(e.Scope, e.Name)] = e
			}
		}
		return in, out
	}
	viewIn, viewOut := shown(view)
	freshIn, freshOut := shown(man)
	byID := map[string]Part{}
	for _, p := range group {
		byID[p.ID] = p
	}
	mine := func(id, hash string, deleted bool) bool {
		w, ok := own[id]
		return ok && w.deleted == deleted && (deleted || w.hash == hash)
	}

	var (
		told    []Part
		lines   []string
		layers  []agentturn.Layer
		labels  []agenttool.Label
		trusted = false
	)
	addLayer := func(id string, t *agentsession.Trust) {
		layers = append(layers, agentturn.Layer{ID: id, Source: SourceMemory})
		if t != nil {
			trusted = true
			for _, l := range t.Reads {
				if !slices.Contains(labels, agenttool.Label(l)) {
					labels = append(labels, agenttool.Label(l))
				}
			}
		}
	}
	// Added and changed, in block order, as the block renders them.
	for _, p := range group {
		e, ok := freshIn[p.ID]
		if !ok {
			continue
		}
		if v, was := viewIn[p.ID]; was && v.Hash == e.Hash {
			continue
		}
		if mine(p.ID, e.Hash, false) {
			continue
		}
		told = append(told, p)
	}
	if len(told) > 0 && len(guards.Guards) > 0 {
		var err error
		if told, err = guardParts(ctx, guards, told); err != nil {
			return nil, err
		}
	}
	for _, p := range told {
		e := freshIn[p.ID]
		verb := "New"
		if _, was := viewIn[p.ID]; was {
			verb = "Changed"
		} else if _, was := viewOut[p.ID]; was {
			verb = "Now shown"
		}
		lines = append(lines, fmt.Sprintf("%s: %s in scope %s.\n\n%s", verb, e.Name, e.Scope, p.Text))
		addLayer(p.ID, p.Trust)
	}
	// Forgotten, in the order the model was shown them, but for those a memory
	// server gives in a form that leaves them out.
	for _, list := range [][]agentmemory.ManifestEntry{view.Entries, view.Omitted} {
		for _, e := range list {
			id := agentmemory.PartID(e.Scope, e.Name)
			if _, ok := freshIn[id]; ok {
				continue
			}
			if _, ok := freshOut[id]; ok {
				continue
			}
			if mine(id, "", true) {
				continue
			}
			if k.leavesOut(id) {
				counted = false
				continue
			}
			lines = append(lines, fmt.Sprintf("Forgotten: %s in scope %s.", e.Name, e.Scope))
			addLayer(id, nil)
		}
	}
	// Left out over the budget: shown before, or new and too large.
	sizes := map[string]int64{}
	for _, o := range om {
		sizes[o.What] = o.Size
	}
	for _, e := range man.Omitted {
		id := agentmemory.PartID(e.Scope, e.Name)
		if _, ok := freshOut[id]; !ok {
			continue
		}
		_, wasIn := viewIn[id]
		_, wasOut := viewOut[id]
		switch {
		case wasOut:
			continue
		case !wasIn && mine(id, e.Hash, false):
			continue
		}
		size, ok := sizes[id]
		if !ok {
			size = int64(e.Bytes)
		}
		what := "Now left out of the block"
		if !wasIn {
			what = "New and left out of the block"
		}
		lines = append(lines, fmt.Sprintf("%s (%d bytes): %s in scope %s; read it with %s.", what, size, e.Name, e.Scope, k.memReader))
		addLayer(id, nil)
	}
	if !counted {
		lines = append(lines, leftOutText(left))
		addLayer(PartMemoryUsage, nil)
	}
	if len(lines) == 0 {
		return nil, nil
	}
	text := "Memory changed since this conversation's memory block was rendered, by a writer other than this conversation. The memory block in the instructions may still show it as it was; this is what changed, and it holds over the block.\n\n" +
		strings.Join(lines, "\n\n")
	if sum, ok := byID[agentmemory.SummaryPartID]; ok {
		text += "\n\nThe block now: " + sum.Text
	}
	prov := agentturn.Provenance{Layers: layers}
	if trusted {
		prov.Trust = &agentturn.Trust{Reads: labels}
	}
	if prov.Trust == nil && len(layers) > 0 {
		// Only names: what a model wrote may still name what it read.
		prov.Trust = &agentturn.Trust{Reads: []agenttool.Label{agenttool.LabelUntrusted}}
	}
	item, err := agentturn.WithProvenance(openresponses.UserMessage(&openresponses.InputText{Text: text}), prov)
	if err != nil {
		return nil, fmt.Errorf("agentkit: memory note: %w", err)
	}
	return openresponses.Items{item}, nil
}

// pinnedParts returns the parts and omissions of instructions a
// conversation holds whose join is text, the one on ctx first, or nil.
// The caller holds mu.
func (k *Kit) pinnedParts(ctx context.Context, text string) ([]Part, [][]Omission) {
	if !k.refresh.held() {
		return nil, nil
	}
	of := func(p *pinnedRender) ([]Part, [][]Omission) {
		if p.comp != nil {
			return p.sent, [][]Omission{p.childOm}
		}
		return p.sent, [][]Omission{k.omitted, p.partOm, p.mcpOm, p.memOm}
	}
	if ctx != nil {
		if p, ok := k.pins.get(k.pinKey(ctx)); ok && p.text == text {
			return of(p)
		}
	}
	for _, e := range k.pins.m {
		if p := e.v; len(p.text) == len(text) && p.text == text {
			return of(p)
		}
	}
	return nil, nil
}
