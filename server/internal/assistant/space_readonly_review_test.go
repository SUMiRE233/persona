//go:build !assistant_shard || assistant_supervise

package assistant

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/nwverse/persona/server/internal/proto"
)

// A space conversation that dispatched a read-only research task and consumed its result may close it with a bare
// task_review accepted plus the evidence it verified: the space is the result audience (its cards settle on its
// custody chain and never notify the owner by design), so no owner-only user_check Pass card is forced (X5/G9,
// space retest observation N5). The owner main-chat / ordinary-conversation gate stays covered by
// TestSupervisorReviewKeepsOwnerResultOpen.
func TestSpaceDispatcherClosesConsumedReadonlyWithoutUserCheck(t *testing.T) {
	ctx := context.Background()
	s, f := newQuietServiceOn(t, nil)
	// The calling conversation runs in a space track directory, so selfSpace names the space.
	f.setSessions("server", proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true,
		Cwd: "/home/me/.persona/tracks/qa-space", Status: proto.StatusIdle})

	raw, err := json.Marshal(map[string]any{"tasks": []map[string]any{{
		"title": "Space read-only research", "prompt": "Inspect the fixture and report the items.",
		"machine": "box", "cwd": "/code/app", "readonly": true, "user_requested": true,
	}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.toolTaskPlan(ctx, "conv1", raw); err != nil {
		t.Fatal(err)
	}
	plans, err := s.conversationPlans(ctx, "conv1")
	if err != nil || len(plans) != 1 {
		t.Fatalf("expected one plan, got %d: %v", len(plans), err)
	}
	if plans[0].State == planOpen {
		if _, err := s.startPlan(ctx, plans[0].ID, nil, false); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, "task started", func() bool { return len(onlyTodo(s).Agents) == 1 })
	todo := onlyTodo(s)
	f.judge = `{"verdict":"done","reason":"The three items agree."}`
	agentTurn(s, f, proto.StatusWorking, "", 0)
	agentTurn(s, f, proto.StatusDone, "items=3 alpha beta gamma", 0)
	waitFor(t, "supervisor review", func() bool { return todoNow(s, todo.ID).Supervision.State == reviewPending })

	_, err = s.runTool(ctx, "server", "conv1", "task_review", reviewRaw(t, todo.ID, map[string]any{
		"verdict": reviewAccepted, "note": "Independently re-read the result: items=3 and the evidence matches.",
	}))
	if err != nil {
		t.Fatalf("space dispatcher bare accepted should close the consumed read-only result: %v", err)
	}
	closed := todoNow(s, todo.ID)
	if closed.DoneAt == nil {
		t.Fatalf("space read-only task did not close: %+v", closed)
	}
	if closed.Supervision != nil && closed.Supervision.State == reviewUserCheck {
		t.Fatalf("bare accepted must not reopen into owner user_check: %+v", closed.Supervision)
	}
	if _, ok := s.todoAsks(ctx)[todo.ID]; ok {
		t.Fatalf("no owner Pass card should be created for the space-consumed result")
	}
}
