package models

import (
	"testing"
)

// X6/G15: a native START refusal with a sign-in / auth-refresh message is folded into the
// ExecDecl unhealthy pairs even without an explicit sign-in check, so the catalog projection
// and pair selection skip that channel (the narrow X6 path); a CHECK-shell word-only
// not-logged-in record stays weak evidence and is not folded (the #24277 contract).
func TestExecDeclFoldsNativeStartAuthFailureIntoUnhealthyPairs(t *testing.T) {
	h := newHealthCleanupHost(t)
	h.standalone = true
	c := New(h)
	ctx := t.Context()

	c.RecordHealth(ctx, "test-host-a", "agy", HealthResult{
		Agent:  "agy",
		Source: HealthSourceStart,
		Err:    "Native Antigravity authentication refresh failed. Sign in with the CLI before retrying.",
	})
	// A check whose words mention sign-in but carry no explicit not_logged_in flag.
	c.RecordHealth(ctx, "test-host-b", "claude", HealthResult{
		Agent:  "claude",
		Source: HealthSourceCheck,
		Err:    "Not logged in · Please run /login",
	})

	d := c.ExecDecl(ctx)

	agyPairs := d.unhealthyPairs["test-host-a"]
	foundAgy := false
	for _, pair := range agyPairs {
		if pair[1] == "native:agy" {
			foundAgy = true
		}
	}
	if !foundAgy {
		t.Fatalf("the native:agy start auth failure must fold into unhealthy pairs, got %+v", agyPairs)
	}
	if _, ok := d.unhealthyPairs["test-host-b"]; ok {
		t.Fatalf("a check-shell word-only not-logged-in record must not fold into unhealthy pairs: %+v", d.unhealthyPairs["test-host-b"])
	}
	if d.channelNotLoggedIn["test-host-a"] != nil && d.channelNotLoggedIn["test-host-a"]["native:agy"] {
		t.Fatal("the word-only start record must not set the explicit SignedOut channel block")
	}
}
