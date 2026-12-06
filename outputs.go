package agentkit

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn/session"
)

// OutputKeptNS is the namespace of the entry [SessionOutputs] writes
// for each output it keeps: its data is [OutputKept], which maps the
// output's id to the blob that holds it.
const OutputKeptNS = "agentkit.output_kept"

// OutputKept is the data of an [OutputKeptNS] entry. Blob is the blob's
// sidecar: reference whole, a member of the entry's own, so the blob is
// kept while the session is, and a redaction pass reads it as
// structure, not as text it might leave.
type OutputKept struct {
	ID   string `json:"id"`
	Blob string `json:"blob"`
}

// outputMediaType is a kept output's type.
const outputMediaType = "text/plain"

// outputID is an output's id: out_ and 16 random hex digits, which
// names no blob and no other session's output.
var outputID = regexp.MustCompile(`^out_[0-9a-f]{16}$`)

// SessionOutputs is an [agenttool.Outputs] over the session a run
// records in: a tool output kept whole ([agenttool.Outputs.Keep], which
// harness.Cap and a tool that fits its own result call) is a typed blob
// of the store of the recorder on the call's context
// ([RecorderFromContext]), and an [OutputKeptNS] entry in that session
// maps the id the model is shown to it. The id never names the blob by
// its hash. Read returns only an output that session kept: from this
// process, or after a restart from the session's entries; never a blob
// by its hash, and never another session's output, even one this value
// kept for another conversation.
//
// A call whose context carries no recorder is kept in, and read from,
// Recorder's session, when it is set. A store that keeps no typed
// blobs keeps nothing, and the cut says the whole is not kept.
//
// The zero value is ready to use; [WithKeptOutputs] puts one on every
// run a [Control] drives, and a product that drives the agent itself
// puts it on the run's context with [agenttool.ContextWithOutputs].
type SessionOutputs struct {
	// Recorder is the session to keep in and read from for a call whose
	// context carries no recorder. Nil keeps nothing for such a call.
	Recorder *session.Recorder
	// AlsoRead are namespaces besides [OutputKeptNS] whose entries, of
	// the same shape, Read honours after a restart: those an earlier
	// writer of the same entries wrote under its own name.
	AlsoRead []string

	mu   sync.Mutex
	kept map[string]keptOutput
}

// keptOutput is where an output this value kept is: its session and
// its blob.
type keptOutput struct{ session, hash string }

var _ agenttool.Outputs = (*SessionOutputs)(nil)

// errNotRecorded is a call with no session to keep its output in.
var errNotRecorded = errors.New("this session is not recorded")

// errNoBlobs is a store that keeps no typed blobs.
var errNoBlobs = errors.New("this session's store keeps no blobs")

// recorder is the session a call on ctx keeps in and reads from.
func (o *SessionOutputs) recorder(ctx context.Context) *session.Recorder {
	if rec := RecorderFromContext(ctx); rec != nil {
		return rec
	}
	return o.Recorder
}

// Keep stores text as a typed blob of the session's store, writes the
// [OutputKeptNS] entry that names it, and returns the id. It finishes
// its writes when ctx is canceled, since the call's result names the
// id.
func (o *SessionOutputs) Keep(ctx context.Context, text string) (string, error) {
	rec := o.recorder(ctx)
	if rec == nil {
		return "", errNotRecorded
	}
	tw, ok := rec.Store().(agentsession.TypedBlobWriter)
	if !ok {
		return "", errNoBlobs
	}
	ctx = context.WithoutCancel(ctx)
	hash, err := tw.PutTypedBlob(ctx, []byte(text), outputMediaType)
	if err != nil {
		return "", err
	}
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	id := "out_" + hex.EncodeToString(b[:])
	if _, err := rec.Annotate(ctx, OutputKeptNS, OutputKept{ID: id, Blob: "sidecar:" + hash}); err != nil {
		return "", err
	}
	o.mu.Lock()
	if o.kept == nil {
		o.kept = map[string]keptOutput{}
	}
	o.kept[id] = keptOutput{session: rec.SessionID(), hash: hash}
	o.mu.Unlock()
	return id, nil
}

// Read returns the output kept under id in the session a call on ctx
// records in.
func (o *SessionOutputs) Read(ctx context.Context, id string) ([]byte, error) {
	id = strings.TrimSpace(id)
	if !outputID.MatchString(id) {
		return nil, fmt.Errorf("%q is not an output's id (out_ and 16 hex digits, as a cut result names it)", id)
	}
	rec := o.recorder(ctx)
	if rec == nil {
		return nil, errNotRecorded
	}
	br, ok := rec.Store().(agentsession.BlobReader)
	if !ok {
		return nil, errNoBlobs
	}
	sid := rec.SessionID()
	o.mu.Lock()
	k, kept := o.kept[id]
	o.mu.Unlock()
	hash := k.hash
	if kept && k.session != sid {
		kept = false
	}
	if !kept {
		hash, kept = o.recorded(ctx, rec, id)
	}
	if !kept {
		return nil, fmt.Errorf("no output %s was kept by this session", id)
	}
	data, _, err := agentsession.ReadSessionBlob(ctx, br, sid, hash)
	return data, err
}

// recorded is the blob the session's record keeps output id in, by its
// entries: an output kept before a restart.
func (o *SessionOutputs) recorded(ctx context.Context, rec *session.Recorder, id string) (string, bool) {
	r, ok := rec.Store().(agentsession.Reader)
	if !ok {
		return "", false
	}
	sess, err := r.Read(ctx, rec.SessionID())
	if err != nil {
		return "", false
	}
	for _, e := range sess.Entries() {
		c, ok := e.(*agentsession.CustomEntry)
		if !ok || (c.NS != OutputKeptNS && !slices.Contains(o.AlsoRead, c.NS)) {
			continue
		}
		var k OutputKept
		if json.Unmarshal(c.Data, &k) == nil && k.ID == id {
			hash, ok := strings.CutPrefix(k.Blob, "sidecar:")
			return hash, ok && agentsession.ValidHash(hash)
		}
	}
	return "", false
}
