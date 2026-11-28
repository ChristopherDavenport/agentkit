package agentkit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/ChristopherDavenport/agentskill"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"
)

// A skill the person invokes.
//
// The model reads a skill through the catalogue's tool, and that read is
// what the session records and what grants the skill's allowed-tools. A
// person can name a skill themselves, as a product's "/<skill>" line
// does. The product then sends the skill's instructions in a message of
// its own making, [Kit.SkillMessage], and the turn that takes the
// message makes the read on the person's behalf: the same read, the
// same grant and the same record, less the tool call there was none of.
//
// The grant is made when the turn takes the message and not when the
// product composes it. Under [WithSkillGrantScope] a grant ends at the
// next user message, and the message that carries the skill is one: a
// grant made before it would end as it arrived. Made after the revoke,
// in the same hook chain, it is bound to that message and ends at the
// next, as a grant of the model's read does.

// ErrSkillMessageChanged is the [SkillGrant.Err] of a message composed
// from a skill, [Kit.SkillMessage], whose skill holds other instructions
// when a turn takes the message than the message carries: the skill file
// was edited between the two, or the message was held in a queue across
// an edit. Nothing is granted and no read is recorded, since the model
// was not given what the skill now says; the person invokes it again.
var ErrSkillMessageChanged = errors.New("agentkit: the skill is not what the message carries, so the message granted nothing")

// SkillMessage is the message a product sends when the person invokes
// the skill name with args: a user message composed from the skill, to
// hand to Prompt, or to Steer or FollowUp while a run goes. It reads the
// skill's instructions as the catalogue's tool does,
// [agentskill.Catalog.Read], among the skills [WithSkillFilter] keeps
// for ctx, and returns the read beside the message.
//
// The message holds a line that says the person invoked the skill, the
// instructions as the tool serves them, their file list included, so
// their digest is the read's SHA256, and then args when there are any.
// Its provenance names the instructions layer
// [agentskill.LayerSource] with the skill's Location as its ID, so the
// session records it as composed from the skill and never as the
// person's words, and carries trust, which the product sets for a skill
// whose text is not the person's own, a repository's: nil for none.
//
// Sending the message is what grants. The turn that takes it, as a
// prompt, a steer or a follow-up, reads the skill again, and when the
// instructions are still the ones the message carries it grants the
// skill's allowed-tools under [WithSkillGrants], as a read through the
// tool does, and records the read with [agentskill.Read.By] set to
// [agentskill.ByUser]. Under [WithSkillGrantScope] the grant is bound to
// this message and ends at the next. A skill changed since is reported
// with [ErrSkillMessageChanged] and grants nothing. The Read returned
// here is what was read to compose the message; nothing is recorded or
// granted until a turn takes it.
//
// The read makes no facts claim and no policy decides it: the product
// acts for the person, and what the person may read is the product's to
// decide before it calls. It returns the tool's errors: an unknown
// skill, with the names there are, and [agentskill.ErrSkillChanged].
func (k *Kit) SkillMessage(ctx context.Context, name, args string, trust *agentturn.Trust) (openresponses.Item, agentskill.Read, error) {
	cat, opts := k.skillsFor(ctx)
	if cat == nil {
		return nil, agentskill.Read{}, errors.New("agentkit: SkillMessage: no skills are configured")
	}
	contents, read, err := cat.Read(ctx, name, "", opts...)
	if err != nil {
		return nil, agentskill.Read{}, err
	}
	text, ok := instructionsOf(contents)
	if !ok {
		return nil, agentskill.Read{}, fmt.Errorf("agentkit: SkillMessage: skill %s: the read served no instructions text", name)
	}
	lead := "The user invoked the skill " + read.Name + ". Its instructions follow."
	k.mu.Lock()
	offered := k.skillTool != nil
	k.mu.Unlock()
	if offered {
		lead += " Read a file it lists with the " + agentskill.ToolName + " tool, by the skill's name and the file's path."
	}
	parts := []openresponses.Content{&openresponses.InputText{Text: lead}, &openresponses.InputText{Text: text}}
	if args != "" {
		parts = append(parts, &openresponses.InputText{Text: args})
	}
	item, err := agentturn.WithProvenance(openresponses.UserMessage(parts...), agentturn.Provenance{
		Layers: []agentturn.Layer{{ID: read.Location, Source: agentskill.LayerSource}},
		Trust:  trust,
	})
	if err != nil {
		return nil, agentskill.Read{}, fmt.Errorf("agentkit: SkillMessage: %w", err)
	}
	return item, read, nil
}

// skillsFor is the catalogue a read on ctx is made in, the skills
// [WithSkillFilter] keeps for it, and the tool's options; nil without
// skills.
func (k *Kit) skillsFor(ctx context.Context) (*agentskill.Catalog, []agentskill.ToolOption) {
	k.mu.Lock()
	cat, opts := k.catalog, k.skillToolOpts
	k.mu.Unlock()
	if cat == nil {
		return nil, nil
	}
	if k.skillFilter != nil {
		cat = filterCatalogue(ctx, cat, k.skillFilter)
	}
	return cat, opts
}

// instructionsOf is the text of a read of a skill's instructions.
func instructionsOf(contents openresponses.Contents) (string, bool) {
	if len(contents) != 1 {
		return "", false
	}
	t, ok := contents[0].(*openresponses.InputText)
	if !ok {
		return "", false
	}
	return t.Text, true
}

// takeSkillMessages is the BeforeTurn hook that makes the read each
// message composed from a skill stands for, [Kit.SkillMessage], on the
// turn that takes it. It runs after the scope's revoke, so the message
// has ended the grants before it and its own grant is bound to it. The
// messages one turn takes arrive together: each grants, and all end at
// the next user message.
func (k *Kit) takeSkillMessages(ctx context.Context, info agentturn.TurnStartInfo) (openresponses.Items, error) {
	for _, in := range info.Inputs {
		msg, location, ok := skillMessage(in)
		if !ok {
			continue
		}
		if err := k.takeSkillMessage(ctx, msg, location); err != nil {
			return nil, err
		}
	}
	return nil, nil
}

// skillMessage reports whether in is a user message composed from a
// skill, and the skill's location: the ID of the layer of
// [agentskill.LayerSource] its provenance names. An input already in
// the transcript when the run started carries no provenance; its read is
// on the session's path, and a restart grants from that.
func skillMessage(in agentturn.TurnInput) (*openresponses.Message, string, bool) {
	if in.Provenance == nil {
		return nil, "", false
	}
	item, _ := agentturn.Unhide(in.Item)
	msg, ok := item.(*openresponses.Message)
	if !ok || msg.Role != openresponses.RoleUser {
		return nil, "", false
	}
	for _, l := range in.Provenance.Layers {
		if l.Source == agentskill.LayerSource && l.ID != "" {
			return msg, l.ID, true
		}
	}
	return nil, "", false
}

// takeSkillMessage reads the skill at location for the message that
// carries it, and when the message carries what the skill says now,
// grants as a read does and then records the read. The grant comes
// first: a restart grants a read again from the verdicts the session
// holds before the read's record.
func (k *Kit) takeSkillMessage(ctx context.Context, msg *openresponses.Message, location string) error {
	cat, opts := k.skillsFor(ctx)
	if cat == nil {
		return nil
	}
	var sk *agentskill.Skill
	for _, s := range cat.Listed() {
		if s.Location == location {
			sk = s
			break
		}
	}
	if sk == nil {
		// No skill offered on this context is at the location: another
		// layer of the same source, a skill the filter drops for this
		// caller, or one a reload removed. Nothing is read.
		return nil
	}
	refuse := func(err error) {
		if k.grants != nil {
			k.grants.tell(k.grants.scopedCtx(ctx), SkillGrant{Skill: sk.ListedName(), Location: sk.Location, Err: err, By: agentskill.ByUser})
		}
	}
	contents, read, err := cat.Read(ctx, sk.ListedName(), "", opts...)
	if err != nil {
		if errors.Is(err, agentskill.ErrSkillChanged) {
			refuse(fmt.Errorf("agentkit: skill %s: read refused: %w", sk.ListedName(), err))
			return nil
		}
		return fmt.Errorf("agentkit: skill %s: reading it for the message that carries it: %w", sk.ListedName(), err)
	}
	if text, ok := instructionsOf(contents); !ok || !carries(msg, text) {
		refuse(fmt.Errorf("agentkit: skill %s: %w", sk.ListedName(), ErrSkillMessageChanged))
		return nil
	}
	read.By = agentskill.ByUser
	if k.grants != nil {
		k.grants.read(ctx, read)
	}
	rec := k.recorderFor(ctx)
	if rec == nil {
		return nil
	}
	data, err := json.Marshal(read)
	if err != nil {
		return fmt.Errorf("agentkit: skill %s: recording its read: %w", sk.ListedName(), err)
	}
	if _, err := rec.Annotate(ctx, read.RecordNS(), json.RawMessage(data)); err != nil {
		return fmt.Errorf("agentkit: skill %s: recording its read: %w", sk.ListedName(), err)
	}
	return nil
}

// carries reports whether one of msg's text parts is text: the
// instructions the read serves, whose digest is the read's SHA256, so a
// reader of the session can check the message against the record.
func carries(msg *openresponses.Message, text string) bool {
	for _, c := range msg.Content {
		if t, ok := c.(*openresponses.InputText); ok && t.Text == text {
			return true
		}
	}
	return false
}
