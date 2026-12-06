package models

import (
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/proto"
)

// X6/G15 regression: the observed expired native Antigravity channel failed at start with an
// authentication-refresh / sign-in message. That start failure is direct sign-out evidence, so
// the record is SignedOut within the trust window and the catalog/picker projection excludes
// native:agy and falls back to another healthy combination on the same computer.
func TestNativeAgyStartAuthRefreshFailureMarksSignedOut(t *testing.T) {
	h := newHealthCleanupHost(t)
	h.standalone = true
	c := New(h)
	ctx := t.Context()

	r := c.RecordHealth(ctx, "test-host-a", "agy", HealthResult{
		Agent:  "agy",
		Source: HealthSourceStart,
		Err:    "Native Antigravity authentication refresh failed. Sign in with the CLI before retrying.",
	})
	if r.State != HealthNotLoggedIn {
		t.Fatalf("agy auth-refresh start = state %q kind %q, want not_logged_in", r.State, r.Kind)
	}
	if r.ChannelKind != proto.ChannelNative || r.Channel != proto.NativeChannel("agy") {
		t.Fatalf("agy record channel = kind %q channel %q, want native / %s", r.ChannelKind, r.Channel, proto.NativeChannel("agy"))
	}
	if !r.SignedOut(time.Now()) {
		t.Fatalf("the start auth-refresh failure must be signed-out evidence: %+v", r)
	}
	if !r.UnusableForDispatch() {
		t.Fatalf("the expired agy channel must be unusable for dispatch: %+v", r)
	}

	// A later successful start/check clears the sign-out time and makes the channel usable again.
	ok := c.RecordHealth(ctx, "test-host-a", "agy", HealthResult{Agent: "agy", Ok: true, Source: HealthSourceCheck})
	if !ok.SignedOutAt.IsZero() || ok.UnusableForDispatch() {
		t.Fatalf("a successful check must clear the sign-out state: %+v", ok)
	}
}
