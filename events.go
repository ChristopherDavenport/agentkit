package agentkit

import (
	"context"
	"slices"
	"sync"

	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
)

// consentKept bounds how many calls VerdictConsent remembers a consent
// for and nobody has asked about yet: a call allowed and then never run,
// because its run was aborted or a later hook blocked it, is never
// asked about, and past this many the oldest such entry is forgotten.
const consentKept = 4096

// VerdictConsent builds a call's consent for the events of the tasks it
// starts (agenttool RFC 0002, Who may start runs) from the policy
// engine's verdicts. observe is a verdict observer, for
// agentpolicy.WithObserver or [WithVerdictObserver]; consent is
// agentturn's Config.Consent.
//
// observe records, per call ID, the consent of an Allow verdict:
// agenttool.ConsentPerson when a person decided it (By is
// agentpolicy.ByHuman), and agenttool.ConsentRule(name) when the rule
// that allowed it came from a source whose name is in own, the sources
// that hold the user's own rules. Any other allow, a project's rule, an
// extension's, the default or a permission mode that allows every call,
// gives none, and a later verdict without consent never takes back one
// already recorded. A verdict that defers a call it allows, held because a
// call beside it is asked about (Verdict.Held), is taken as an Allow: the
// release is only reported once the call has run. A held call that is then
// refused never runs, so nobody asks, and a Block forgets what was recorded.
// consent answers agenttool.ConsentPerson for a call
// a person approved through Agent.Resume (ConsentCall.Approved), and
// otherwise what observe recorded for the call, which it then forgets:
// the agent asks once per call, after every verdict that allowed it.
// An entry nobody asks about is forgotten once a few thousand newer
// ones are kept.
//
// Experimental: agenttool RFC 0002 is a draft.
func VerdictConsent(own ...string) (observe func(context.Context, agentpolicy.Verdict), consent func(context.Context, agentturn.ConsentCall) string) {
	c := &consents{own: slices.Clone(own), calls: make(map[string]consentEntry)}
	return c.observe, c.consent
}

type consentEntry struct {
	consent string
	seq     uint64
}

type consentSlot struct {
	id  string
	seq uint64
}

// consents is what VerdictConsent's two functions share.
type consents struct {
	own []string

	mu    sync.Mutex
	calls map[string]consentEntry
	ring  [consentKept]consentSlot
	seq   uint64
}

func (c *consents) observe(_ context.Context, v agentpolicy.Verdict) {
	switch {
	case v.CallID == "":
		return
	case v.Action == agentturn.Block:
		// A held call the ask beside it refused.
		c.mu.Lock()
		delete(c.calls, v.CallID)
		c.mu.Unlock()
		return
	case v.Action != agentturn.Allow && !v.Held:
		return
	}
	var consent string
	switch {
	case v.By == agentpolicy.ByHuman:
		consent = agenttool.ConsentPerson
	case v.Rule != nil && v.Rule.Source.Name != "" && slices.Contains(c.own, v.Rule.Source.Name):
		consent = agenttool.ConsentRule(v.Rule.Source.Name)
	default:
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.calls[v.CallID]; ok {
		// A person's approval outranks a rule's; otherwise the first
		// consent stands.
		if consent == agenttool.ConsentPerson && e.consent != consent {
			e.consent = consent
			c.calls[v.CallID] = e
		}
		return
	}
	c.seq++
	slot := &c.ring[c.seq%consentKept]
	if old, ok := c.calls[slot.id]; ok && old.seq == slot.seq {
		delete(c.calls, slot.id)
	}
	*slot = consentSlot{id: v.CallID, seq: c.seq}
	c.calls[v.CallID] = consentEntry{consent: consent, seq: c.seq}
}

func (c *consents) consent(_ context.Context, call agentturn.ConsentCall) string {
	c.mu.Lock()
	e, ok := c.calls[call.CallID]
	if ok {
		delete(c.calls, call.CallID)
	}
	c.mu.Unlock()
	if call.Approved {
		return agenttool.ConsentPerson
	}
	return e.consent
}

// chainVerdicts calls each observer that is set, in order.
func chainVerdicts(fns ...func(context.Context, agentpolicy.Verdict)) func(context.Context, agentpolicy.Verdict) {
	fns = slices.DeleteFunc(slices.Clone(fns), func(f func(context.Context, agentpolicy.Verdict)) bool { return f == nil })
	switch len(fns) {
	case 0:
		return nil
	case 1:
		return fns[0]
	}
	return func(ctx context.Context, v agentpolicy.Verdict) {
		for _, f := range fns {
			f(ctx, v)
		}
	}
}
