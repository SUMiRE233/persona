package models

import (
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/proto"
)

// X6/G15: a recent native START refusal with a sign-in / auth-refresh message is folded into
// the ExecDecl unhealthy pairs so the catalog projection and pair selection skip that channel
// (the narrow X6 path), while a CHECK-shell word-only not-logged-in record, an explicitly
// signed-out record and a stale record are not folded (the #24277 contract stays intact).
func TestFoldNativeStartAuthFailure(t *testing.T) {
	now := time.Now().UTC()
	startAuth := LauncherHealth{
		Machine:     "test-host-a",
		State:       HealthNotLoggedIn,
		Kind:        ErrKindNotLoggedIn,
		ChannelKind: proto.ChannelNative,
		Channel:     proto.NativeChannel("agy"),
		Agent:       "agy",
		Source:      HealthSourceStart,
		CheckedAt:   now,
		Error:       "Native Antigravity authentication refresh failed. Sign in with the CLI before retrying.",
	}

	d := &ExecDecl{}
	foldNativeStartAuthFailure(d, startAuth, now)
	pairs := d.unhealthyPairs["test-host-a"]
	found := false
	for _, pair := range pairs {
		if pair[1] == "native:agy" {
			found = true
		}
	}
	if !found {
		t.Fatalf("the native:agy start auth failure must fold into unhealthy pairs, got %+v", pairs)
	}

	// A check-shell word-only record is not folded.
	checkWords := startAuth
	checkWords.Machine = "test-host-b"
	checkWords.Channel = proto.NativeChannel("claude")
	checkWords.Agent = "claude"
	checkWords.Source = HealthSourceCheck
	d2 := &ExecDecl{}
	foldNativeStartAuthFailure(d2, checkWords, now)
	if _, ok := d2.unhealthyPairs["test-host-b"]; ok {
		t.Fatalf("a check-shell word-only record must not fold: %+v", d2.unhealthyPairs)
	}

	// An explicitly signed-out record is handled by the channelNotLoggedIn path, not this fold.
	explicit := startAuth
	explicit.SignedOutAt = now
	d3 := &ExecDecl{}
	foldNativeStartAuthFailure(d3, explicit, now)
	if len(d3.unhealthyPairs) != 0 {
		t.Fatalf("an explicitly signed-out record must not be double-folded: %+v", d3.unhealthyPairs)
	}

	// A stale start failure past the trust window is not folded.
	stale := startAuth
	stale.CheckedAt = now.Add(-HealthSignedOutTrust - time.Minute)
	d4 := &ExecDecl{}
	foldNativeStartAuthFailure(d4, stale, now)
	if len(d4.unhealthyPairs) != 0 {
		t.Fatalf("a stale start failure must not fold: %+v", d4.unhealthyPairs)
	}
}
