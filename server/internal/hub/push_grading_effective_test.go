package hub

import (
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
)

func gradingEffectiveConfig(t *testing.T, raw string) pushGradingEffective {
	t.Helper()
	cfg := parseGradingTestConfig(t, raw, false)
	return resolvePushGrading(&cfg, nil, "")
}

func gradingEffectivePolicy(level, key string) pushPolicy {
	return pushPolicy{kind: assistantwire.NotifyPush, level: level, relatedKey: key, manager: assistantwire.AssistantID}
}

func TestPushGradingEffectiveEvaluator(t *testing.T) {
	now := time.Date(2026, 1, 2, 10, 0, 0, 0, time.UTC)
	lastAlert := map[string]time.Time{"recent": now.Add(-time.Hour)}

	t.Run("disabled grading always pushes", func(t *testing.T) {
		cfg := gradingEffectiveConfig(t, `{"version":1,"enabled":false}`)
		got := evaluatePushGradingEffective(now, cfg, gradingEffectivePolicy(assistantwire.LevelP2, "recent"), lastAlert)
		if !got.Allow || got.Reason != "" || got.Level != assistantwire.LevelP2 {
			t.Fatalf("disabled outcome = %+v", got)
		}
	})

	t.Run("default actions and neutral outcomes", func(t *testing.T) {
		cfg := gradingEffectiveConfig(t, `{"version":1,"enabled":true}`)
		cases := []struct {
			name   string
			level  string
			key    string
			reason string
			allow  bool
		}{
			{name: "P0 pushes", level: assistantwire.LevelP0, key: "recent", allow: true},
			{name: "P1 repeats are deduped", level: assistantwire.LevelP1, key: "recent", reason: pushGradingOutcomeDeduped},
			{name: "P2 repeats are deduped", level: assistantwire.LevelP2, key: "recent", reason: pushGradingOutcomeDeduped},
			{name: "P1 is held", level: assistantwire.LevelP1, key: "fresh", reason: pushGradingOutcomeHeld},
			{name: "P2 is silenced", level: assistantwire.LevelP2, key: "fresh", reason: pushGradingOutcomeSilenced},
			{name: "empty key cannot dedup", level: assistantwire.LevelP1, key: " ", reason: pushGradingOutcomeHeld},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				got := evaluatePushGradingEffective(now, cfg, gradingEffectivePolicy(tc.level, tc.key), lastAlert)
				if got.Allow != tc.allow || got.Reason != tc.reason || got.Level != tc.level {
					t.Fatalf("outcome = %+v, want allow=%v reason=%q level=%q", got, tc.allow, tc.reason, tc.level)
				}
			})
		}
	})

	t.Run("dedup window expires", func(t *testing.T) {
		cfg := gradingEffectiveConfig(t, `{"version":1,"enabled":true,"dedup_window":"1h"}`)
		got := evaluatePushGradingEffective(now, cfg, gradingEffectivePolicy(assistantwire.LevelP1, "recent"), map[string]time.Time{
			"recent": now.Add(-2 * time.Hour),
		})
		if got.Allow || got.Reason != pushGradingOutcomeHeld {
			t.Fatalf("expired window outcome = %+v", got)
		}
	})

	t.Run("configured exemptions bypass dedup", func(t *testing.T) {
		cfg := gradingEffectiveConfig(t, `{"version":1,"enabled":true,"dedup_exempt_levels":["P0","P1"]}`)
		got := evaluatePushGradingEffective(now, cfg, gradingEffectivePolicy(assistantwire.LevelP1, "recent"), lastAlert)
		if got.Allow || got.Reason != pushGradingOutcomeHeld {
			t.Fatalf("exempt outcome = %+v", got)
		}
	})

	t.Run("configured actions choose their neutral outcomes", func(t *testing.T) {
		cfg := gradingEffectiveConfig(t, `{"version":1,"enabled":true,"actions":{"P1":"push","P2":"hold"}}`)
		pushed := evaluatePushGradingEffective(now, cfg, gradingEffectivePolicy(assistantwire.LevelP1, "recent"), lastAlert)
		if !pushed.Allow || pushed.Reason != "" {
			t.Fatalf("P1 push outcome = %+v", pushed)
		}
		held := evaluatePushGradingEffective(now, cfg, gradingEffectivePolicy(assistantwire.LevelP2, "fresh"), nil)
		if held.Allow || held.Reason != pushGradingOutcomeHeld || held.Level != assistantwire.LevelP2 {
			t.Fatalf("P2 hold outcome = %+v", held)
		}
		repeatHeld := evaluatePushGradingEffective(now, cfg, gradingEffectivePolicy(assistantwire.LevelP2, "recent"), lastAlert)
		if repeatHeld.Allow || repeatHeld.Reason != pushGradingOutcomeDeduped || repeatHeld.Level != assistantwire.LevelP2 {
			t.Fatalf("configured hold repeat outcome = %+v", repeatHeld)
		}

		silenced := gradingEffectiveConfig(t, `{"version":1,"enabled":true,"actions":{"P1":"silence"}}`)
		repeatSilenced := evaluatePushGradingEffective(now, silenced, gradingEffectivePolicy(assistantwire.LevelP1, "recent"), lastAlert)
		if repeatSilenced.Allow || repeatSilenced.Reason != pushGradingOutcomeDeduped || repeatSilenced.Level != assistantwire.LevelP1 {
			t.Fatalf("configured silence repeat outcome = %+v", repeatSilenced)
		}
	})

	t.Run("system alerts keep pushing", func(t *testing.T) {
		cfg := gradingEffectiveConfig(t, `{"version":1,"enabled":true,"actions":{"P0":"hold"}}`)
		policy := gradingEffectivePolicy(assistantwire.LevelP2, "")
		policy.system = true
		got := evaluatePushGradingEffective(now, cfg, policy, nil)
		if !got.Allow || got.Level != assistantwire.LevelP0 || got.Reason != "" {
			t.Fatalf("system outcome = %+v", got)
		}
	})

	t.Run("finished turn without a level is P2", func(t *testing.T) {
		cfg := gradingEffectiveConfig(t, `{"version":1,"enabled":true}`)
		policy := pushPolicy{kind: assistantwire.NotifyDone, done: true, manager: assistantwire.AssistantID}
		got := evaluatePushGradingEffective(now, cfg, policy, nil)
		if got.Allow || got.Level != assistantwire.LevelP2 || got.Reason != pushGradingOutcomeSilenced {
			t.Fatalf("done outcome = %+v", got)
		}
	})
}

func TestPushGradingEffectiveMatchesLegacyDefaults(t *testing.T) {
	now := time.Date(2026, 1, 2, 10, 0, 0, 0, time.UTC)
	lastAlert := map[string]time.Time{
		"repeat":  now.Add(-time.Hour),
		"expired": now.Add(-13 * time.Hour),
	}
	attention := assistantwire.Attention{Mode: assistantwire.AttentionNormal}
	cfg := gradingEffectiveConfig(t, `{"version":1,"enabled":true}`)

	cases := []struct {
		name       string
		policy     pushPolicy
		wantAllow  bool
		wantLevel  string
		wantReason string
		wantLegacy string
	}{
		{name: "P0 fresh", policy: gradingEffectivePolicy(assistantwire.LevelP0, ""), wantAllow: true, wantLevel: assistantwire.LevelP0},
		{name: "P1 held", policy: gradingEffectivePolicy(assistantwire.LevelP1, ""), wantAllow: false, wantLevel: assistantwire.LevelP1, wantReason: pushGradingOutcomeHeld, wantLegacy: interceptReasonP1},
		{name: "P2 silenced", policy: gradingEffectivePolicy(assistantwire.LevelP2, ""), wantAllow: false, wantLevel: assistantwire.LevelP2, wantReason: pushGradingOutcomeSilenced, wantLegacy: interceptReasonP2},
		{name: "P0 repeats", policy: gradingEffectivePolicy(assistantwire.LevelP0, "repeat"), wantAllow: true, wantLevel: assistantwire.LevelP0},
		{name: "P1 dedup", policy: gradingEffectivePolicy(assistantwire.LevelP1, "repeat"), wantAllow: false, wantLevel: assistantwire.LevelP1, wantReason: pushGradingOutcomeDeduped, wantLegacy: interceptReasonDedup},
		{name: "P2 dedup", policy: gradingEffectivePolicy(assistantwire.LevelP2, "repeat"), wantAllow: false, wantLevel: assistantwire.LevelP2, wantReason: pushGradingOutcomeDeduped, wantLegacy: interceptReasonDedup},
		{name: "P1 dedup expires", policy: gradingEffectivePolicy(assistantwire.LevelP1, "expired"), wantAllow: false, wantLevel: assistantwire.LevelP1, wantReason: pushGradingOutcomeHeld, wantLegacy: interceptReasonP1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := evaluatePushGradingEffective(now, cfg, tc.policy, lastAlert)
			eval := evaluatePushGradingDecision(now, cfg, cfg, attention, lastAlert, tc.policy)
			if got.Allow != tc.wantAllow || got.Level != tc.wantLevel || got.Reason != tc.wantReason {
				t.Fatalf("evaluator = %+v, want allow=%v level=%q reason=%q", got, tc.wantAllow, tc.wantLevel, tc.wantReason)
			}
			if eval.Allow != tc.wantAllow || eval.EffectiveLevel != tc.wantLevel || eval.Reason != tc.wantReason || eval.LiveReason != tc.wantLegacy {
				t.Fatalf("decision = %+v, want allow=%v level=%q reason=%q live=%q", eval, tc.wantAllow, tc.wantLevel, tc.wantReason, tc.wantLegacy)
			}
		})
	}

	t.Run("disabled configuration matches grading off", func(t *testing.T) {
		disabled := gradingEffectiveConfig(t, `{"version":1,"enabled":false}`)
		for _, level := range []string{assistantwire.LevelP0, assistantwire.LevelP1, assistantwire.LevelP2} {
			policy := gradingEffectivePolicy(level, "repeat")
			got := evaluatePushGradingEffective(now, disabled, policy, lastAlert)
			eval := evaluatePushGradingDecision(now, disabled, disabled, attention, lastAlert, policy)
			if !got.Allow || !eval.Allow || got.Level != level || eval.EffectiveLevel != level || eval.Reason != "" || eval.LiveReason != "" {
				t.Fatalf("disabled mismatch for %s: eval=%+v decision=%+v", level, got, eval)
			}
		}
	})

	t.Run("extension notify_user promotion cannot weaken active owner attention mode", func(t *testing.T) {
		baseCfg := resolvePushGrading(nil, nil, "")
		layer := parseGradingTestConfig(t, `{"version":1,"notify_user":{"others":"P0"},"actions":{"P1":"push","P2":"push"}}`, true)
		effCfg := resolvePushGrading(nil, &layer, "extension:ext-a")
		immersive := assistantwire.Attention{
			Mode:  assistantwire.AttentionImmersive,
			Until: now.Add(time.Hour),
			Focus: &assistantwire.AttentionFocus{Track: "focus-track"},
		}
		policy := pushPolicy{
			kind:         assistantwire.NotifyPush,
			level:        assistantwire.LevelP1,
			derivedLevel: true,
			asked:        true,
			manager:      assistantwire.AssistantID,
			track:        "focus-track",
		}
		eval := evaluatePushGradingDecision(now, effCfg, baseCfg, immersive, nil, policy)
		if eval.Allow || eval.Reason != assistantwire.AttentionReasonImmersiveHeld || eval.LiveReason != assistantwire.AttentionReasonImmersiveHeld {
			t.Fatalf("extension weakened immersive mode: %+v", eval)
		}
	})

	t.Run("notify_user main promotion and others_max cap", func(t *testing.T) {
		layer := parseGradingTestConfig(t, `{"version":1,"notify_user":{"main":"P0","others":"P2","others_max":"P1"}}`, true)
		effCfg := resolvePushGrading(nil, &layer, "extension:ext-a")
		mainPolicy := pushPolicy{kind: assistantwire.NotifyPush, level: assistantwire.LevelP1, derivedLevel: true, asked: true, manager: assistantwire.AssistantID, mainConv: true}
		if eval := evaluatePushGradingDecision(now, effCfg, effCfg, attention, nil, mainPolicy); !eval.Allow || eval.EffectiveLevel != assistantwire.LevelP0 {
			t.Fatalf("main promotion = %+v, want allow P0", eval)
		}
		nonMainExplicitP0 := pushPolicy{kind: assistantwire.NotifyPush, level: assistantwire.LevelP0, asked: true, manager: assistantwire.AssistantID}
		if eval := evaluatePushGradingDecision(now, effCfg, effCfg, attention, nil, nonMainExplicitP0); eval.Allow || eval.EffectiveLevel != assistantwire.LevelP1 || eval.Reason != pushGradingOutcomeHeld {
			t.Fatalf("non-main others_max cap = %+v, want held P1", eval)
		}
		nonMainDefault := pushPolicy{kind: assistantwire.NotifyPush, level: assistantwire.LevelP1, derivedLevel: true, asked: true, manager: assistantwire.AssistantID}
		if eval := evaluatePushGradingDecision(now, effCfg, effCfg, attention, nil, nonMainDefault); eval.Allow || eval.EffectiveLevel != assistantwire.LevelP2 || eval.Reason != pushGradingOutcomeSilenced {
			t.Fatalf("non-main others default = %+v, want silenced P2", eval)
		}
	})

	t.Run("P1-3 disabled base or layer notify_user overrides do not run during attention mode", func(t *testing.T) {
		baseOff := parseGradingTestConfig(t, `{"version":1,"enabled":false,"notify_user":{"main":"P2","others_max":"P2"}}`, false)
		layer := parseGradingTestConfig(t, `{"version":1,"notify_user":{"main":"P2","others_max":"P2"}}`, true)
		effCfg := resolvePushGrading(&baseOff, &layer, "extension:ext-a")
		baseCfg := resolvePushGrading(&baseOff, nil, "")
		if effCfg.Enabled || baseCfg.Enabled {
			t.Fatalf("expected disabled effective config: eff=%+v base=%+v", effCfg, baseCfg)
		}
		fragment := assistantwire.Attention{Mode: assistantwire.AttentionFragment, Until: now.Add(time.Hour)}
		// Unrequested main-conv notify_user stays P1 (held as fragment batch, never downgraded to P2 silent by disabled base/layer).
		mainPolicy := pushPolicy{kind: assistantwire.NotifyPush, level: assistantwire.LevelP1, derivedLevel: true, asked: true, mainConv: true, manager: assistantwire.AssistantID}
		eval := evaluatePushGradingDecision(now, effCfg, baseCfg, fragment, nil, mainPolicy)
		if eval.Allow || eval.EffectiveLevel != assistantwire.LevelP1 || eval.Reason != assistantwire.AttentionReasonFragmentBatch {
			t.Fatalf("unrequested main conversation under fragment mode: %+v, want fragment_batch P1", eval)
		}
		// Subscribed main-conv notify_user promotes to P0 (never silenced to P2 by disabled base/layer).
		subMain := mainPolicy
		subMain.gateClass = assistantwire.PushGateSubscribed
		evalSub := evaluatePushGradingDecision(now, effCfg, baseCfg, fragment, nil, subMain)
		if !evalSub.Allow || evalSub.EffectiveLevel != assistantwire.LevelP0 {
			t.Fatalf("disabled layer muted subscribed main conversation during fragment mode: %+v", evalSub)
		}
		explicitP0 := pushPolicy{kind: assistantwire.NotifyPush, level: assistantwire.LevelP0, asked: true, manager: assistantwire.AssistantID}
		eval2 := evaluatePushGradingDecision(now, effCfg, baseCfg, fragment, nil, explicitP0)
		if !eval2.Allow || eval2.EffectiveLevel != assistantwire.LevelP0 {
			t.Fatalf("disabled layer capped explicit P0 during fragment mode: %+v", eval2)
		}
	})
}

func TestPushGradingLegacyReasonAdapter(t *testing.T) {
	cases := map[string]string{
		"":                           "",
		pushGradingOutcomeHeld:       interceptReasonP1,
		pushGradingOutcomeSilenced:   interceptReasonP2,
		pushGradingOutcomeDeduped:    interceptReasonDedup,
		"unexpected_internal_reason": interceptReasonP1,
	}
	for neutral, legacy := range cases {
		if got := legacyPushGradingReason(neutral); got != legacy {
			t.Errorf("legacyPushGradingReason(%q) = %q, want %q", neutral, got, legacy)
		}
	}
}

// Scheduled/watch task notify_user pushes and one-time owner-asked notices carry the server-verified
// PushGateSubscribed class (card sources notify_scheduled / notify_owner_asked). Even when the model call supplies
// an explicit push_level:"P1", the subscribed delivery must be floored to P0 so the default P1 action (hold) does
// not suppress it. An ordinary unrequested notify_user with explicit P1 keeps P1 and is held under the defaults.
func TestApplyPushGradingNotifyUserLevelScheduledExplicitLevelFloor(t *testing.T) {
	now := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	cfg := gradingEffectiveConfig(t, `{"version":1,"enabled":true}`) // default actions: P0 push, P1 hold, P2 silence
	attention := assistantwire.Attention{Mode: assistantwire.AttentionNormal}

	levelCases := []struct {
		name      string
		gateClass assistantwire.PushGateClass
		explicit  string
		derived   string
		isMain    bool
		wantLevel string
	}{
		{
			name:      "explicit P1 scheduled subscribed floors to P0 (non-main task conversation)",
			gateClass: assistantwire.PushGateSubscribed, explicit: assistantwire.LevelP1, derived: assistantwire.LevelP1,
			isMain: false, wantLevel: assistantwire.LevelP0,
		},
		{
			name:      "explicit P1 owner-asked subscribed floors to P0 (main conversation)",
			gateClass: assistantwire.PushGateSubscribed, explicit: assistantwire.LevelP1, derived: assistantwire.LevelP1,
			isMain: true, wantLevel: assistantwire.LevelP0,
		},
		{
			name:      "explicit P2 subscribed is not promoted and stays P2 (silenced)",
			gateClass: assistantwire.PushGateSubscribed, explicit: assistantwire.LevelP2, derived: assistantwire.LevelP2,
			isMain: false, wantLevel: assistantwire.LevelP2,
		},
		{
			name:      "explicit P0 subscribed stays P0",
			gateClass: assistantwire.PushGateSubscribed, explicit: assistantwire.LevelP0, derived: assistantwire.LevelP0,
			isMain: false, wantLevel: assistantwire.LevelP0,
		},
		{
			name:      "level-less subscribed keeps the existing default P0 promotion",
			gateClass: assistantwire.PushGateSubscribed, explicit: "", derived: assistantwire.LevelP1,
			isMain: false, wantLevel: assistantwire.LevelP0,
		},
		{
			name:      "ordinary unrequested notify_user explicit P1 stays P1 (silent gate class)",
			gateClass: assistantwire.PushGateSilent, explicit: assistantwire.LevelP1, derived: assistantwire.LevelP1,
			isMain: false, wantLevel: assistantwire.LevelP1,
		},
		{
			name:      "ordinary unrequested notify_user explicit P1 stays P1 (empty gate class)",
			gateClass: "", explicit: assistantwire.LevelP1, derived: assistantwire.LevelP1,
			isMain: true, wantLevel: assistantwire.LevelP1,
		},
	}
	for _, tc := range levelCases {
		t.Run(tc.name, func(t *testing.T) {
			got := applyPushGradingNotifyUserLevel(cfg, false, tc.isMain, tc.explicit, tc.derived, tc.gateClass)
			if got != tc.wantLevel {
				t.Fatalf("applyPushGradingNotifyUserLevel = %q, want %q", got, tc.wantLevel)
			}
			// The derived level drives the default action: the floored subscribed P0 pushes; the ordinary P1 is held.
			policy := pushPolicy{kind: assistantwire.NotifyPush, level: got, relatedKey: "fresh-" + tc.name,
				manager: assistantwire.AssistantID}
			out := evaluatePushGradingEffective(now, cfg, policy, nil)
			if out.Level != tc.wantLevel {
				t.Fatalf("evaluator level = %q, want %q", out.Level, tc.wantLevel)
			}
			if tc.wantLevel == assistantwire.LevelP0 && (!out.Allow || out.Reason != "") {
				t.Fatalf("subscribed P0 must deliver under default actions: outcome=%+v", out)
			}
			if tc.wantLevel == assistantwire.LevelP1 && (out.Allow || out.Reason != pushGradingOutcomeHeld) {
				t.Fatalf("ordinary explicit P1 must be held under default actions: outcome=%+v", out)
			}
			if tc.wantLevel == assistantwire.LevelP2 && (out.Allow || out.Reason != pushGradingOutcomeSilenced) {
				t.Fatalf("explicit P2 must stay silenced under default actions: outcome=%+v", out)
			}
		})
	}

	// Full live decision path (the caller that passes policy.level as explicit unless derivedLevel is set):
	// an explicit-P1 subscribed scheduled notice is allowed at P0; the same notice without the subscribed class
	// is held as a legacy P1 intercept.
	scheduled := pushPolicy{kind: assistantwire.NotifyPush, level: assistantwire.LevelP1, asked: true,
		manager: assistantwire.AssistantID, gateClass: assistantwire.PushGateSubscribed}
	evalScheduled := evaluatePushGradingDecision(now, cfg, cfg, attention, nil, scheduled)
	if !evalScheduled.Allow || evalScheduled.EffectiveLevel != assistantwire.LevelP0 || evalScheduled.Reason != "" {
		t.Fatalf("explicit-P1 scheduled decision = %+v, want allowed P0", evalScheduled)
	}

	unrequested := pushPolicy{kind: assistantwire.NotifyPush, level: assistantwire.LevelP1, asked: true,
		manager: assistantwire.AssistantID, gateClass: assistantwire.PushGateSilent}
	evalUnrequested := evaluatePushGradingDecision(now, cfg, cfg, attention, nil, unrequested)
	if evalUnrequested.Allow || evalUnrequested.EffectiveLevel != assistantwire.LevelP1 ||
		evalUnrequested.Reason != pushGradingOutcomeHeld || evalUnrequested.LiveReason != interceptReasonP1 {
		t.Fatalf("ordinary explicit-P1 decision = %+v, want held P1 (%s)", evalUnrequested, interceptReasonP1)
	}
}

// B1: the explicit-P1 subscribed floor is applied BEFORE the non-main OthersMax cap, so an owner-configured
// others_max:"P1" still bounds the promoted P0 back to P1; with no cap the same alert floors to P0. Explicit P2 is
// not promoted and remains P2 even for a subscribed notice.
func TestApplyPushGradingNotifyUserLevelOthersMaxCapsExplicitP1(t *testing.T) {
	capped := gradingEffectiveConfig(t, `{"version":1,"enabled":true,"notify_user":{"others_max":"P1"}}`)
	if capped.NotifyUser.OthersMax != assistantwire.LevelP1 {
		t.Fatalf("test config did not parse others_max: %+v", capped.NotifyUser)
	}
	got := applyPushGradingNotifyUserLevel(capped, false, false, assistantwire.LevelP1, assistantwire.LevelP1, assistantwire.PushGateSubscribed)
	if got != assistantwire.LevelP1 {
		t.Fatalf("explicit P1 subscribed with others_max P1 = %q, want owner cap P1", got)
	}
	// The capped P1 then follows the default P1 action (hold): the owner cap is respected end to end.
	now := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	out := evaluatePushGradingEffective(now, capped,
		pushPolicy{kind: assistantwire.NotifyPush, level: got, relatedKey: "capped-scheduled", manager: assistantwire.AssistantID}, nil)
	if out.Allow || out.Level != assistantwire.LevelP1 || out.Reason != pushGradingOutcomeHeld {
		t.Fatalf("capped explicit P1 outcome = %+v, want held P1", out)
	}

	uncapped := gradingEffectiveConfig(t, `{"version":1,"enabled":true}`)
	if got := applyPushGradingNotifyUserLevel(uncapped, false, false, assistantwire.LevelP1, assistantwire.LevelP1, assistantwire.PushGateSubscribed); got != assistantwire.LevelP0 {
		t.Fatalf("explicit P1 subscribed without cap = %q, want P0", got)
	}
	if got := applyPushGradingNotifyUserLevel(capped, false, false, assistantwire.LevelP2, assistantwire.LevelP2, assistantwire.PushGateSubscribed); got != assistantwire.LevelP2 {
		t.Fatalf("explicit P2 subscribed with others_max P1 = %q, want P2 (no promotion)", got)
	}
}

// B2: with push grading disabled but an attention mode active, an explicit model P1 on a server-verified
// subscribed/owner-asked notice still gets the built-in P0 rule; explicit P2 and unrequested P1 keep their level.
func TestApplyPushGradingNotifyUserLevelDisabledAttentionExplicitP1(t *testing.T) {
	cfg := gradingEffectiveConfig(t, `{"version":1,"enabled":false}`)
	if cfg.Enabled {
		t.Fatal("test config should have grading disabled")
	}
	cases := []struct {
		name      string
		explicit  string
		derived   string
		gateClass assistantwire.PushGateClass
		want      string
	}{
		{"explicit P1 subscribed -> P0", assistantwire.LevelP1, assistantwire.LevelP1, assistantwire.PushGateSubscribed, assistantwire.LevelP0},
		{"level-less subscribed -> P0", "", assistantwire.LevelP1, assistantwire.PushGateSubscribed, assistantwire.LevelP0},
		{"explicit P2 subscribed stays P2", assistantwire.LevelP2, assistantwire.LevelP2, assistantwire.PushGateSubscribed, assistantwire.LevelP2},
		{"explicit P1 unrequested stays P1", assistantwire.LevelP1, assistantwire.LevelP1, assistantwire.PushGateSilent, assistantwire.LevelP1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := applyPushGradingNotifyUserLevel(cfg, true, false, tc.explicit, tc.derived, tc.gateClass)
			if got != tc.want {
				t.Fatalf("disabled+attention level = %q, want %q", got, tc.want)
			}
		})
	}
}
