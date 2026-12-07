package kbhistory

import (
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/connectorwire"
	"github.com/nwverse/persona/server/internal/kb"
)

// With IgnoreBotSenders on, the backward (AnchorFilter) path must not treat bot/agent @-mentions as
// anchors: positions 150 (bot named) and 151 (agent @all) are neither written nor given a NearMention
// window. A same-page human @-mention at 170 still opens its ±4 window [166,174], the owner's message
// at 50 keeps its ±3 mine window [47,53], and the bot message at 52 inside that mine window is retained
// as mine context (the filter only changes the mentions anchor class, never RuleMine/NearMine).
func TestHistoryBackwardIgnoresBotMentionsButKeepsHumanAndMineContext(t *testing.T) {
	const n = 200
	msgs := historyConv("g", n, recentStart(n, time.Hour), time.Hour, 50) // owner anchor at 50
	msgs[150].Mentioned = true
	msgs[150].SenderType = "bot" // bot named @-mention: excluded
	msgs[151].MentionedAll = true
	msgs[151].SenderType = "agent" // agent @all: excluded
	msgs[170].Mentioned = true
	msgs[170].SenderType = "user" // human @-mention: window [166,174]
	msgs[52].SenderType = "bot"   // plain bot message inside the mine ±3 window: kept as context

	src := &fakeHistory{
		chats: groupChat("g"),
		convs: map[string][]kb.SourceMessage{"g": msgs},
	}
	ht := newHistoryTest(t, src)
	ht.selection(func(s *kb.Selection) {
		mr := historyMessages(t, intPtr(3), intPtr(4), false)
		r := mr.Rules[kb.RuleMentions]
		r.IgnoreBotSenders = boolPtr(true)
		mr.Rules[kb.RuleMentions] = r
		s.History[testSource] = kb.HistorySelection{Messages: mr}
	})
	ht.plan(true, nil)
	ht.run()

	want := append(span(47, 53), span(166, 174)...)
	if got := ht.kept("g"); !slices.Equal(got, want) {
		t.Fatalf("backward archived positions %v, want exactly %v", got, want)
	}
	text := ht.text("g")
	if strings.Contains(text, "#150.") || strings.Contains(text, "#151.") {
		t.Fatalf("excluded bot/agent mention anchors were archived:\n%s", text)
	}
	for _, p := range []int{170, 166, 174, 50, 52} {
		if !strings.Contains(text, "#"+strconv.Itoa(p)+".") {
			t.Fatalf("expected position %d archived (human mention window or mine context):\n%s", p, text)
		}
	}
	rules := ledgerRules(t, ht, "g")
	if !rules[kb.RuleMentions] || !rules[kb.RuleMine] {
		t.Fatalf("windows must be ledgered under mentions and mine, got %v", rules)
	}
	if st := ht.state("g"); st.Mode != kb.HistoryAnchor {
		t.Fatalf("mode = %q, want anchor", st.Mode)
	}
}

// The positional (search-anchors) path gets search hits without sender_type. The around page for the
// bot search hit at 200 returns the full message with sender_type=bot; stepPositional must then drop
// that mention-class anchor before rebuilding windows, so [192,208] is neither read as a mention window
// nor written. The human search hit at 300 (sender_type=user) keeps its ±8 window [292,308], the
// owner anchor at 600 keeps its ±50 mine window [550,650], and the bot message at 610 inside it stays.
func TestHistoryPositionalBotSearchAnchorRejudgedFromAroundPage(t *testing.T) {
	const n = 700
	step := 10 * time.Minute
	start := recentStart(n, step)
	msgs := historyConv("g", n, start, step, 600) // owner at 600; positionalSource adds its mine anchor
	msgs[200].Mentioned = true
	msgs[200].SenderType = "bot" // search mention hit; the search anchor itself carries no message/sender
	msgs[300].Mentioned = true
	msgs[300].SenderType = "user" // human search mention hit
	msgs[610].SenderType = "bot"  // bot context inside the mine ±50 window

	src := positionalSource("g", msgs, 600)
	y := msgs[200].At.Year()
	src.anchors[y] = append(src.anchors[y],
		connectorwire.HistoryAnchor{Chat: "g", Position: msgs[200].Position, At: msgs[200].At, Mention: true},
		connectorwire.HistoryAnchor{Chat: "g", Position: msgs[300].Position, At: msgs[300].At, Mention: true},
	)
	ht := newHistoryTest(t, src)
	ht.selection(func(s *kb.Selection) {
		mr := historyMessages(t, intPtr(50), intPtr(8), false)
		r := mr.Rules[kb.RuleMentions]
		r.IgnoreBotSenders = boolPtr(true)
		mr.Rules[kb.RuleMentions] = r
		s.History[testSource] = kb.HistorySelection{Messages: mr}
	})
	ht.plan(true, nil)
	ht.run()

	want := append(span(292, 308), span(550, 650)...)
	if got := ht.kept("g"); !slices.Equal(got, want) {
		t.Fatalf("positional archived positions %v, want %v", got, want)
	}
	text := ht.text("g")
	if strings.Contains(text, "#200.") {
		t.Fatalf("bot search anchor #200 must be dropped after the around-page re-judgement:\n%s", text)
	}
	for _, p := range []int{300, 292, 308, 600, 610} {
		if !strings.Contains(text, "#"+strconv.Itoa(p)+".") {
			t.Fatalf("expected position %d archived (human mention window or mine window):\n%s", p, text)
		}
	}
	rules := ledgerRules(t, ht, "g")
	if !rules[kb.RuleMentions] || !rules[kb.RuleMine] {
		t.Fatalf("positional windows must be ledgered under mentions and mine, got %v", rules)
	}
	if st := ht.state("g"); st.State != kb.HistoryDone {
		t.Fatalf("chat not done: %+v", st)
	}
}

// Toggling IgnoreBotSenders from on to off after an approval widens the consent fingerprint (the
// approved record carries ignore_bot_senders:true): the driver revokes the plan before any page call
// and notifies plan_changed. Re-approving with the filter off imports the bot mention on its own
// (mention context zero), proving the fingerprint round-trip and the widening direction end to end.
func TestHistoryBotFilterToggleOffWidensRevokesAndReapproves(t *testing.T) {
	const n = 200
	msgs := historyConv("g", n, recentStart(n, time.Hour), time.Hour)
	msgs[100].Mentioned = true
	msgs[100].SenderType = "bot"
	src := &fakeHistory{
		chats: groupChat("g"),
		convs: map[string][]kb.SourceMessage{"g": msgs},
	}
	ht := newHistoryTest(t, src)
	setFilter := func(on bool) {
		ht.selection(func(s *kb.Selection) {
			mr := historyMessages(t, intPtr(50), intPtr(0), false) // mention anchor alone
			r := mr.Rules[kb.RuleMentions]
			if on {
				r.IgnoreBotSenders = boolPtr(true)
			} else {
				r.IgnoreBotSenders = nil
			}
			mr.Rules[kb.RuleMentions] = r
			s.History[testSource] = kb.HistorySelection{Messages: mr}
		})
	}

	setFilter(true)
	ht.plan(true, nil) // the approval records the filter as part of the read fingerprint

	// The owner turns the filter off: bot mentions are read again, which is a widening.
	setFilter(false)
	ht.run()
	p, _, _ := LoadPlan(ht.data, testSource)
	if p == nil || p.ApprovedAt != nil {
		t.Fatalf("expected the approval revoked after the filter toggle: %+v", p)
	}
	if src.count("page") != 0 {
		t.Fatalf("a page was read after the selection widened: %d calls %v", src.count("page"), src.calls)
	}
	if len(ht.notices) != 1 || !strings.Contains(ht.notices[0], "plan_changed") {
		t.Fatalf("expected one plan_changed notice, got %v", ht.notices)
	}

	// Re-approve with the filter off and run: the bot mention alone is archived.
	ht.plan(true, nil)
	ht.run()
	if got := ht.kept("g"); !slices.Equal(got, []int{100}) {
		t.Fatalf("after re-approval kept %v, want [100]", got)
	}
}
