package assistant

import (
	"crypto/sha256"
	"encoding/json"
	"slices"
	"unicode/utf8"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/bus"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/wireids"
)

type listDigest struct {
	n   int
	sum [sha256.Size]byte
}

func digestList(b []byte) listDigest { return listDigest{n: len(b), sum: sha256.Sum256(b)} }

// sentList is what the hub holds of one machine, as far as the manager can tell. A zero digest is no list or an
// encoding failure (told as null). An older hub needs only the whole list's digest.
type sentList struct {
	listDigest
	patch *sentListPatch
}

// sentListPatch keeps one digest per row, in addition to the ids in order and the two list fields' digests.
// None of it refers to the encoded list's bytes.
type sentListPatch struct {
	rows          map[wireids.SessionID]listDigest
	order         []wireids.SessionID
	muted, spaces listDigest
	patches       int
}

// patchFleetSessions indexes the rows exactly as they were encoded in full. If last is known, it also returns
// the patch that turns it into full. A list without a usable index is sent whole and leaves no patch base.
func patchFleetSessions(msg assistantwire.FleetSessions, full []byte, last *sentListPatch) (*sentListPatch, []byte) {
	if len(full) > bus.MaxMessage-assistantwire.FleetSessionsEnvelopeBytes {
		return nil, nil // a patch must not bypass the whole list's bus limit
	}
	rest, rows, ok := proto.ScanSessionList(full)
	if !ok || len(rows) != len(msg.Sessions) {
		return nil, nil // includes sessions:null, which is distinct from sessions:[]
	}
	var fields struct {
		Muted  json.RawMessage `json:"muted"`
		Spaces json.RawMessage `json:"spaces"`
	}
	if json.Unmarshal(rest, &fields) != nil {
		return nil, nil
	}
	next := &sentListPatch{
		rows:   make(map[wireids.SessionID]listDigest, len(rows)),
		order:  make([]wireids.SessionID, len(rows)),
		muted:  digestList(fields.Muted),
		spaces: digestList(fields.Spaces),
	}
	p := assistantwire.FleetSessionsPatch{MachineID: msg.MachineID, Rows: make(map[wireids.SessionID]json.RawMessage)}
	for i, row := range rows {
		id := wireids.SessionID(msg.Sessions[i].SessionID)
		if _, twice := next.rows[id]; twice || id == "" || !utf8.ValidString(string(id)) {
			return nil, nil
		}
		digest := digestList(row)
		next.rows[id], next.order[i] = digest, id
		if last != nil && last.rows[id] != digest {
			p.Rows[id] = json.RawMessage(row)
		}
	}
	if last == nil {
		return next, nil
	}
	p.Base = &last.patches
	if !slices.Equal(next.order, last.order) {
		p.Order = &next.order
	}
	if next.muted != last.muted {
		if msg.Muted == nil {
			msg.Muted = []string{}
		}
		p.Muted = &msg.Muted
	}
	if next.spaces != last.spaces {
		if msg.Spaces == nil {
			msg.Spaces = []assistantwire.FleetSpace{}
		}
		p.Spaces = &msg.Spaces
	}
	b, err := json.Marshal(p)
	const patchEnvelopeBytes = assistantwire.FleetSessionsEnvelopeBytes +
		len(assistantwire.EventFleetSessionsPatch) - len(assistantwire.EventFleetSessions)
	if err != nil || len(b) > bus.MaxMessage-patchEnvelopeBytes {
		return next, nil
	}
	next.patches = last.patches + 1
	return next, b
}
