//go:build !assistant_shard || assistant_fleet

package assistant

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/nwverse/persona/server/internal/assistant/spaceorder/spaceorderadapt"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/bus"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/rpc"
	"github.com/nwverse/persona/server/internal/wireids"
)

func TestFleetSessionsPatchTold(t *testing.T) {
	s, d, h, _, lists := sentFleet(t, 2, 300)
	h.setHello(func(p *Hello) { p.SessionsPatch, p.ArchivedApart = true, true })
	const machine, other = "box00", "box01"
	whole, patch := assistantwire.EventFleetSessions, assistantwire.EventFleetSessionsPatch
	count := func() int { return h.toldOf(whole) + h.toldOf(patch) }
	last := func(want string, before int) rpc.Marshaled {
		t.Helper()
		if got := count(); got != before+1 {
			t.Fatalf("told %d list events, want %d (%s)", got, before+1, want)
		}
		h.mu.Lock()
		defer h.mu.Unlock()
		for i := len(h.events) - 1; i >= 0; i-- {
			if h.events[i] == whole || h.events[i] == patch {
				if h.events[i] != want {
					t.Fatalf("told %s, want %s", h.events[i], want)
				}
				return h.values[i].(rpc.Marshaled)
			}
		}
		t.Fatal("no list events")
		return nil
	}
	s.publishSessions(machine)
	initial := last(whole, 0)
	s.publishSessions(other)
	last(whole, 1)

	set := func(id string, k int) {
		list := slices.Clone(lists[id][k])
		if k == 1 {
			list[150] = lists[id][0][150]
			list[150].Title = "a <b>changed</b> & more" // same size, different bytes
		}
		d.setSessions(id, list)
	}
	set(machine, 1)
	decorated := s.publishList(machine)
	delta := last(patch, 2)
	var p assistantwire.FleetSessionsPatch
	if err := json.Unmarshal(delta, &p); err != nil {
		t.Fatal(err)
	}
	full, err := json.Marshal(s.toldList(machine, decorated, new(spaceorderadapt.Orders)))
	if err != nil {
		t.Fatal(err)
	}
	if len(full) != len(initial) {
		t.Fatal("the edit should exercise the digest comparison for lists of equal length")
	}
	_, rows, ok := proto.ScanSessionList(full)
	if !ok {
		t.Fatalf("cannot scan whole list: %s", full)
	}
	changedID := wireids.SessionID(lists[machine][1][150].SessionID)
	i := slices.IndexFunc(decorated, func(row proto.Session) bool { return row.SessionID == string(changedID) })
	if i < 0 || p.MachineID != machine || p.Base == nil || *p.Base != 0 || len(p.Rows) != 1 ||
		!bytes.Equal(p.Rows[changedID], rows[i]) || p.Order != nil || p.Muted != nil || p.Spaces != nil {
		t.Fatalf("one row's change: %s", delta)
	}
	// Include the bus envelope in the one-row budget.
	lineBytes := len(delta) + assistantwire.FleetSessionsEnvelopeBytes + len(patch) - len(whole)
	if lineBytes > len(rows[i])+128 || len(delta)*50 >= len(initial) {
		t.Fatalf("one changed row: %d-byte event for a %d-byte row in a %d-byte list", lineBytes, len(rows[i]), len(initial))
	}
	s.publishSessions(machine)
	if got := count(); got != 3 {
		t.Fatalf("unchanged list sent again: %d list events", got)
	}

	set(machine, 2)
	s.publishSessions(machine)
	p = assistantwire.FleetSessionsPatch{}
	if err := json.Unmarshal(last(patch, 3), &p); err != nil || p.Base == nil || *p.Base != 1 || p.Order == nil {
		t.Fatalf("removal after one patch: %+v, %v", p, err)
	}
	// A resync causes an immediate whole list despite identical bytes, and is scoped to the named machine.
	if !s.FleetEvent(t.Context(), assistantwire.EventFleetSessionsResync, json.RawMessage(`{"machine_id":"box00"}`)) {
		t.Fatal("resync was unhandled")
	}
	last(whole, 4)
	set(other, 1)
	s.publishSessions(other)
	last(patch, 5)
	set(machine, 1)
	s.publishSessions(machine)
	p = assistantwire.FleetSessionsPatch{}
	if err := json.Unmarshal(last(patch, 6), &p); err != nil || p.Base == nil || *p.Base != 0 {
		t.Fatalf("first patch after resync: %+v, %v", p, err)
	}

	// onHello runs before the new bus peer becomes writable. Simulate a publish that beats FleetUp to the peer.
	b := NewBusHub(BusOptions{})
	b.svc, b.ctx = s, t.Context()
	b.client.OnConnecting()
	if err := b.onHello(json.RawMessage(`{"sessions_patch":true}`)); err != nil {
		t.Fatal(err)
	}
	s.publishSessions(machine)
	last(whole, 7)
	s.fleetUpReset(t.Context(), false)
	last(whole, 8) // the other machine has yet to publish to this connection
	s.publishSessions(machine)
	if got := count(); got != 9 {
		t.Fatalf("handshake/FleetUp sent a duplicate list: %d events", got)
	}
	if err := b.event(t.Context(), busEvent{
		conn: b.conns.Load() + 1, name: assistantwire.EventFleetSessionsResync, params: json.RawMessage(`{"machine_id":"box00"}`),
	}); err != nil || count() != 9 {
		t.Fatalf("a resync from another connection affected this stream: %v, %d events", err, count())
	}
}

type fleetPatchFailHub struct {
	*lineHub
	fail bool
}

func (h *fleetPatchFailHub) Tell(event string, params any) error {
	if event == assistantwire.EventFleetSessionsPatch && h.fail {
		h.fail = false
		return errors.New("write failed")
	}
	return h.lineHub.Tell(event, params)
}

func TestFleetSessionsPatchFailedWriteStartsWhole(t *testing.T) {
	_, d, h, _, lists := sentFleet(t, 1, 12)
	h.setHello(func(p *Hello) { p.SessionsPatch = true })
	failing := &fleetPatchFailHub{lineHub: h, fail: true}
	s := New(Options{Hub: failing, Logf: func(string, ...any) {}, Devices: d})
	s.publishSessions("box00")
	d.setSessions("box00", slices.Clone(lists["box00"][1]))
	s.publishSessions("box00")
	s.publishSessions("box00")
	if failing.fail || h.toldOf(assistantwire.EventFleetSessions) != 2 || h.toldOf(assistantwire.EventFleetSessionsPatch) != 0 {
		t.Fatal("the same list after a failed patch write must be sent whole")
	}
}

func TestFleetSessionsPatchFieldsAndFallbacks(t *testing.T) {
	first := assistantwire.FleetSessions{
		MachineID: "box", Sessions: []proto.Session{{SessionID: "a"}, {SessionID: "é<&"}, {SessionID: "ó<&"}},
		Muted: []string{"é<&"}, Spaces: []assistantwire.FleetSpace{{Group: "é<&", Key: "one"}},
	}
	encode := func(p assistantwire.FleetSessions) []byte {
		t.Helper()
		b, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	base, patch := patchFleetSessions(first, encode(first), nil)
	if base == nil || patch != nil {
		t.Fatal("first list must set a base and go whole")
	}
	mutedOnly := first
	mutedOnly.Muted = []string{"ó<&"}
	_, patch = patchFleetSessions(mutedOnly, encode(mutedOnly), base)
	var p assistantwire.FleetSessionsPatch
	if err := json.Unmarshal(patch, &p); err != nil || p.Muted == nil || !slices.Equal(*p.Muted, mutedOnly.Muted) ||
		p.Spaces != nil || p.Order != nil || len(p.Rows) != 0 {
		t.Fatalf("muted-only patch: %s, %v", patch, err)
	}
	spacesOnly := first
	spacesOnly.Spaces = []assistantwire.FleetSpace{{Group: "é<&", Key: "two"}}
	_, patch = patchFleetSessions(spacesOnly, encode(spacesOnly), base)
	p = assistantwire.FleetSessionsPatch{}
	if err := json.Unmarshal(patch, &p); err != nil || p.Spaces == nil || !slices.Equal(*p.Spaces, spacesOnly.Spaces) ||
		p.Muted != nil || p.Order != nil || len(p.Rows) != 0 {
		t.Fatalf("spaces-only patch: %s, %v", patch, err)
	}
	next := assistantwire.FleetSessions{MachineID: "box", Sessions: []proto.Session{}}
	_, patch = patchFleetSessions(next, encode(next), base)
	p = assistantwire.FleetSessionsPatch{}
	if err := json.Unmarshal(patch, &p); err != nil || p.Order == nil || p.Muted == nil || p.Spaces == nil ||
		!reflect.DeepEqual(*p.Order, []wireids.SessionID{}) || !reflect.DeepEqual(*p.Muted, []string{}) ||
		!reflect.DeepEqual(*p.Spaces, []assistantwire.FleetSpace{}) || len(p.Rows) != 0 {
		t.Fatalf("empty order and cleared fields: %s, %v", patch, err)
	}
	for _, tc := range []struct {
		name string
		rows []proto.Session
	}{
		{"null list", nil},
		{"empty id", []proto.Session{{}}},
		{"duplicate id", []proto.Session{{SessionID: "a"}, {SessionID: "a"}}},
		{"invalid UTF-8 id", []proto.Session{{SessionID: "\xff"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			msg := assistantwire.FleetSessions{MachineID: "box", Sessions: tc.rows}
			if saved, patch := patchFleetSessions(msg, encode(msg), base); saved != nil || patch != nil {
				t.Fatal("unindexable list must go whole and cannot be a base")
			}
		})
	}
	// The size check runs before reading any JSON. A space-padded but otherwise usable list exercises that check.
	over := make([]byte, bus.MaxMessage-assistantwire.FleetSessionsEnvelopeBytes+1)
	n := copy(over, encode(first))
	for i := n; i < len(over); i++ {
		over[i] = ' '
	}
	if saved, patch := patchFleetSessions(first, over, base); saved != nil || patch != nil {
		t.Fatal("a patch would bypass the whole list's bus limit")
	}
}
