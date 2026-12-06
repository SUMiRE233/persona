// Package agentwait holds the pure correlation rules for the bounded inline observation
// that agent_send and task_plan run while waiting for a dispatched input's reply. The
// polling loop and its node RPCs stay in the assistant root (they orchestrate Service
// calls); the rules that decide whether a recent-exchanges page contains this exact
// input's completed reply are here so they can be tested without a Service harness and
// shared by every wait entry point.
//
//persona:layer library
package agentwait

import (
	"strings"
	"time"

	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/textfmt"
)

// PollInterval is how often a wait re-reads the agent's recent exchanges.
const PollInterval = time.Second

// FinalReadBudget bounds the one extra read taken after the wait deadline when the last
// regular poll did not settle an outcome: a reply landing in the final window must be
// returned, not reported as a timeout.
const FinalReadBudget = time.Second

// Observation is the settled outcome of correlating one input with a recent-exchanges page.
type Observation struct {
	State  string
	Reply  string
	Detail string
}

// FindInput returns the user item carrying the exact input correlator. A later plain user
// text without the correlator makes attribution ambiguous and reports not found, so the
// wait never substitutes a newer message for the input it sent.
func FindInput(items []proto.Item, inputID string) (proto.Item, bool) {
	var input proto.Item
	for _, it := range items {
		if it.Role != "user" {
			continue
		}
		if it.ClientMsgID == inputID {
			input = it
		} else if it.Kind == proto.KindText && input.ID != "" {
			return proto.Item{}, false
		}
	}
	return input, input.ID != ""
}

// Observe finds this exact input, then a non-narration assistant text reply after it and an
// idle/done session snapshot strictly newer than that reply. A cached idle snapshot alone is
// not completion; a later independent input makes attribution ambiguous. Interrupted/offline
// sessions yield a non-completed observation so the caller can report the stopped state.
func Observe(items []proto.Item, inputID string, c proto.Session) (Observation, bool) {
	seen := false
	var reply proto.Item
	for _, it := range items {
		if !seen {
			if it.Role == "user" && it.ClientMsgID == inputID {
				seen = true
			}
			continue
		}
		if it.Role == "user" && it.Kind == proto.KindText && it.ClientMsgID != inputID {
			return Observation{}, false
		}
		if it.Role == "assistant" && it.Kind == proto.KindText && !it.Narration && strings.TrimSpace(it.Text) != "" {
			reply = it
		}
	}
	if !seen || reply.ID == "" || reply.TS.IsZero() || !c.UpdatedAt.After(reply.TS) {
		return Observation{}, false
	}
	switch c.Status {
	case proto.StatusIdle, proto.StatusDone:
		return Observation{State: "completed", Reply: textfmt.Clip(reply.Text, 40000)}, true
	case proto.StatusInterrupted, proto.StatusOffline:
		return Observation{State: "interrupted", Detail: "The agent stopped; its latest text is not confirmed as a completed reply."}, true
	}
	return Observation{}, false
}
