package agentwait

import (
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/proto"
)

func inlineItems(id string, at time.Time) []proto.Item {
	return []proto.Item{
		{ID: "old", Role: "assistant", Kind: proto.KindText, Text: "old answer", TS: at.Add(-time.Second)},
		{ID: "input", Role: "user", Kind: proto.KindText, ClientMsgID: id, Text: "read sample", TS: at},
		{ID: "reply", Role: "assistant", Kind: proto.KindText, Text: "sample checked", TS: at.Add(time.Millisecond)},
	}
}

func TestObserveExactInputAndFreshCompletion(t *testing.T) {
	now := time.Now()
	items := inlineItems("mine", now)
	for _, tc := range []struct {
		name, id, status string
		updated          time.Time
		items            []proto.Item
		done             bool
		wantState        string
	}{
		{"done", "mine", proto.StatusDone, now.Add(time.Second), items, true, "completed"},
		{"idle", "mine", proto.StatusIdle, now.Add(time.Second), items, true, "completed"},
		{"wrong input", "other", proto.StatusIdle, now.Add(time.Second), items, false, ""},
		{"cached idle", "mine", proto.StatusIdle, now, items, false, ""},
		{"idle at reply time", "mine", proto.StatusIdle, items[2].TS, items, false, ""},
		{"done at reply time", "mine", proto.StatusDone, items[2].TS, items, false, ""},
		{"working", "mine", proto.StatusWorking, now.Add(time.Second), items, false, ""},
		{"no reply", "mine", proto.StatusIdle, now.Add(time.Second), items[:2], false, ""},
		{"later input", "mine", proto.StatusIdle, now.Add(time.Second), append(append([]proto.Item{}, items...), proto.Item{ID: "later", Role: "user", Kind: proto.KindText}), false, ""},
		{"interrupted", "mine", proto.StatusInterrupted, now.Add(time.Second), items, true, "interrupted"},
		{"narration only", "mine", proto.StatusIdle, now.Add(time.Second), []proto.Item{
			{ID: "input", Role: "user", Kind: proto.KindText, ClientMsgID: "mine", TS: now},
			{ID: "narr", Role: "assistant", Kind: proto.KindText, Narration: true, Text: "thinking", TS: now.Add(time.Millisecond)},
		}, false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := Observe(tc.items, tc.id, proto.Session{Status: tc.status, UpdatedAt: tc.updated})
			if ok != tc.done {
				t.Fatalf("ok = %v, want %v (result %+v)", ok, tc.done, got)
			}
			if !ok {
				return
			}
			if got.State != tc.wantState {
				t.Fatalf("state = %q, want %q", got.State, tc.wantState)
			}
			if tc.wantState == "completed" && got.Reply != "sample checked" {
				t.Fatalf("reply = %q", got.Reply)
			}
		})
	}
}

func TestFindInputCorrelator(t *testing.T) {
	now := time.Now()
	items := inlineItems("mine", now)
	if it, ok := FindInput(items, "mine"); !ok || it.ID != "input" {
		t.Fatalf("FindInput exact = %+v %v", it, ok)
	}
	if _, ok := FindInput(items, "missing"); ok {
		t.Fatal("missing correlator must not resolve")
	}
	// A later plain user text without the correlator makes attribution ambiguous.
	ambiguous := append(append([]proto.Item{}, items...), proto.Item{ID: "later", Role: "user", Kind: proto.KindText, Text: "what about this"})
	if _, ok := FindInput(ambiguous, "mine"); ok {
		t.Fatal("a later uncorrelated user text must make the input ambiguous")
	}
}

func TestFinalReadBudgetIsPositive(t *testing.T) {
	if FinalReadBudget <= 0 || PollInterval <= 0 {
		t.Fatalf("timing constants must be positive: poll=%s final=%s", PollInterval, FinalReadBudget)
	}
}
