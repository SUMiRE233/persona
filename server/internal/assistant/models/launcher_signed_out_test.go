package models

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/rpc"
)

// A native channel is kept out of the pickers and of dispatch for healthSignedOutTrust when there is direct
// sign-out evidence: an explicit sign-in check's not_logged_in flag, a start the node refused by code, or (X6) a
// native start the CLI refuses with a sign-in / auth-refresh error. A check or a turn whose error words merely say
// "not logged in" stays weak evidence and hides nothing (#24277); a pass clears the sign-out time.
func TestSignedOutNeedsASignInCheck(t *testing.T) {
	h := newHealthCleanupHost(t)
	h.standalone = true
	c := New(h)
	ctx := t.Context()
	startWords := HealthResult{Agent: "claude", Err: "Not logged in · Please run /login", Source: HealthSourceStart}
	// A check-shell failure whose words mention sign-in but carry no explicit not_logged_in flag is still weak evidence.
	checkWords := HealthResult{Agent: "claude", Err: "Not logged in · Please run /login", Source: HealthSourceCheck}

	r := c.RecordHealth(ctx, "box", "claude", checkWords)
	if r.State != HealthNotLoggedIn || r.ChannelKind != proto.ChannelNative || r.SignedOut(time.Now()) || r.UnusableForDispatch() {
		t.Fatalf("check-shell words alone must stay weak evidence: %+v", r)
	}
	// A real start refused with sign-in words is direct evidence that the channel's credentials are invalid (X6).
	r = c.RecordHealth(ctx, "box", "claude", startWords)
	if r.State != HealthNotLoggedIn || r.ChannelKind != proto.ChannelNative || !r.SignedOut(time.Now()) || !r.UnusableForDispatch() {
		t.Fatalf("a native start sign-in refusal must count as signed out: %+v", r)
	}
	r = c.RecordHealth(ctx, "box", "claude", HealthResult{Agent: "claude", NotLoggedIn: true, Err: "not logged in", Source: HealthSourceCheck})
	checked := r.SignedOutAt
	if checked.IsZero() || !r.SignedOut(time.Now()) || !r.UnusableForDispatch() || r.Failing() {
		t.Fatalf("sign-in check: %+v", r)
	}
	if r = c.RecordHealth(ctx, "box", "claude", startWords); !r.SignedOut(time.Now()) || !r.UnusableForDispatch() || r.SignedOutAt.IsZero() {
		t.Fatalf("a start sign-in refusal after the check keeps the channel signed out: %+v", r)
	}
	if r.SignedOut(checked.Add(HealthSignedOutTrust)) {
		t.Fatal("a sign-in check counts past healthSignedOutTrust")
	}
	refused := time.Now()
	if c.SignedInSince(ctx, "box", "claude", refused) {
		t.Fatal("signed in while signed out")
	}
	if r = c.RecordHealth(ctx, "box", "claude", HealthResult{Ok: true, Agent: "claude", Source: HealthSourceCheck}); !r.SignedOutAt.IsZero() || r.UnusableForDispatch() {
		t.Fatalf("after signing in: %+v", r)
	}
	if !c.SignedInSince(ctx, "box", "claude", refused) || c.SignedInSince(ctx, "box", "claude", time.Now().Add(time.Minute)) {
		t.Fatal("SignedInSince does not follow the pass's time")
	}
	if r = c.RecordHealth(ctx, "box", "claude", startWords); !r.UnusableForDispatch() || !r.SignedOut(time.Now()) {
		t.Fatalf("a new start sign-in refusal after the pass signs the channel out again: %+v", r)
	}

	for _, code := range []string{proto.CodeClaudeNotLoggedIn, proto.CodeCodexNotLoggedIn} {
		launcher := strings.TrimSuffix(code, "_not_logged_in")
		c.RecordStartFailure(ctx, "box", launcher, &rpc.Error{Code: code, Message: "isn't signed in on that computer"})
		if r, _ := c.LauncherHealth(ctx, "box", launcher); !r.SignedOut(time.Now()) {
			t.Fatalf("%s refusal: %+v", code, r)
		}
	}
}

// The check's time is kept with the records across a restart, never sent with them (GET /launchers/health), and goes
// when the record leaves not_logged_in.
func TestSignedOutSurvivesARestartOffTheWire(t *testing.T) {
	h := newHealthCleanupHost(t)
	h.standalone = true
	ctx := t.Context()
	New(h).RecordHealth(ctx, "box", "claude", HealthResult{Agent: "claude", NotLoggedIn: true, Err: "not logged in", Source: HealthSourceCheck})

	c := New(h)
	r, ok := c.LauncherHealth(ctx, "box", "claude")
	if !ok || !r.SignedOut(time.Now()) {
		t.Fatalf("after a restart: %+v (ok=%v)", r, ok)
	}
	c.discoveredAllowAll = true
	c.LauncherHealthRoutes()
	for _, rec := range getHealthRecordsHTTP(t, h.mux, "/api/v1/launchers/health") {
		if !rec.SignedOutAt.IsZero() {
			t.Fatalf("on the wire: %+v", rec)
		}
	}
	if raw, _ := json.Marshal(r); strings.Contains(string(raw), "signed_out") {
		t.Fatalf("record JSON: %s", raw)
	}
	var stored HealthStore
	if _, err := h.MemStore().Setting(ctx, LaunchersHealthKey, &stored); err != nil || len(stored.SignedOut) != 1 {
		t.Fatalf("stored: %+v %v", stored.SignedOut, err)
	}
	c.RecordHealth(ctx, "box", "claude", HealthResult{Ok: true, Agent: "claude", Source: HealthSourceCheck})
	var after HealthStore
	if _, err := h.MemStore().Setting(ctx, LaunchersHealthKey, &after); err != nil || len(after.SignedOut) != 0 {
		t.Fatalf("stored after signing in: %+v %v", after.SignedOut, err)
	}
}

// A signed-out default gives way to the first usable launcher of its kind the list offers, never another kind, a
// failing one, or a remote agent; one not signed out, or with nothing of its kind left, keeps the default.
func TestSignedInStandIn(t *testing.T) {
	h := newHealthCleanupHost(t)
	h.standalone = true
	c := New(h)
	ctx := t.Context()
	list := []proto.Launcher{
		{Name: "claude", Source: "builtin"}, {Name: "codex", Source: "zshrc", Agent: "codex"},
		{Name: "broken", Source: "zshrc"}, {Name: "aster", Source: "path"}, {Name: "ca", Source: "zshrc"},
	}
	if to := c.SignedInStandIn(ctx, "box", "claude", list); to != "" {
		t.Fatalf("never checked: %q", to)
	}
	c.RecordHealth(ctx, "box", "claude", HealthResult{Agent: "claude", NotLoggedIn: true, Err: "not logged in", Source: HealthSourceCheck})
	c.RecordHealth(ctx, "box", "broken", HealthResult{Agent: "claude", Err: "API Error: 400 Bare Claude model name cannot be routed", Source: HealthSourceCheck})
	if to := c.SignedInStandIn(ctx, "box", "claude", list); to != "aster" {
		t.Fatalf("stand-in %q, want aster", to)
	}
	if to := c.SignedInStandIn(ctx, "box", "claude", list[:3]); to != "" {
		t.Fatalf("nothing of its kind left, got %q", to)
	}
	def := map[string]any{"provider": "claude", "model": "", "effort": ""}
	shown := []LauncherWithHealth{{ConfiguredLauncher: assistantwire.ConfiguredLauncher{Launcher: proto.Launcher{Name: "ca", Source: "zshrc"}}}}
	if got := c.SignedInDefaultHere(ctx, assistantwire.Device{ID: "box"}, def, shown); got["provider"] != "ca" {
		t.Fatalf("New Agent's default: %v", got)
	}
	if got := c.SignedInDefaultHere(ctx, assistantwire.Device{ID: "other"}, def, shown); got["provider"] != "claude" {
		t.Fatalf("another computer's default: %v", got)
	}
}
