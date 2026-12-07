package extmgr

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/nwverse/persona/server/internal/botcard"
	"github.com/nwverse/persona/server/internal/botport"
	"github.com/nwverse/persona/server/internal/channel"
	"github.com/nwverse/persona/server/internal/collab"
	"github.com/nwverse/persona/server/internal/collabwire"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/lazyre"
	"github.com/nwverse/persona/server/internal/wireids"
)

// A roundtable opened from a Feishu topic, with the hub's one bot as the liaison (#24839, RFC #18605). The owner's
// explicit "@bot /roundtable <topic>" (or "/圆桌") in a group chat opens a chaired roundtable in the collab group bound
// to that topic (the chat and the topic's root message): made on first use from the template group the owner picked,
// the same group on every later trigger in the topic. Each Agent's statement and the chair's summary come back into
// the topic as replies in thread from the same bot, prefixed with 【name】. The Agents never get a bot of their own.
//
// It is off by default and needs group collaboration on. Nothing leaves the hub while it is off, for a group no topic
// is bound to, for a chat the owner blocked, or for anything that is not an Agent's own words (the owner's messages,
// system lines, relay drafts, replies that came back after a takeover). Its state is one snapshot in the settings
// table (collabLarkKey); without a database it lives in memory only.

const (
	collabLarkKey = "collab.lark"
	// collabLarkMaxBindings caps the remembered topics; the oldest binding goes first.
	collabLarkMaxBindings = 500
	// collabLarkMaxRunes caps one relayed statement; Feishu's own limit on a text message is far above it.
	collabLarkMaxRunes = 6000
	// collabLarkQueue is how many statements may wait to be relayed; past it one is dropped and logged.
	collabLarkQueue = 256
)

// collabLarkState is the saved setting and the topics bound so far.
type collabLarkState struct {
	Enabled         bool                `json:"enabled"`
	TemplateGroupID collabwire.GroupID  `json:"template_group_id,omitempty"`
	Bindings        []collabLarkBinding `json:"bindings,omitempty"`
}

// collabLarkBinding ties one Feishu topic to one collab group.
type collabLarkBinding struct {
	ChatID    string             `json:"chat_id"`
	RootID    string             `json:"root_id"` // the topic's first message: replies go under it, in its thread
	GroupID   collabwire.GroupID `json:"group_id"`
	CreatedAt time.Time          `json:"created_at"`
}

// collabLarkView is the setting as the apps read and write it.
type collabLarkView struct {
	Enabled         bool               `json:"enabled"`
	TemplateGroupID collabwire.GroupID `json:"template_group_id"`
	Topics          int                `json:"topics"`
}

// collabLark is the liaison's own state, beside collabHost (its own lock: the engine's listener reads it).
type collabLark struct {
	// bindMu makes binding a topic one step (two triggers in a topic never make two groups). It is held over engine
	// calls; mu never is, since the engine's listener (collabLarkEvent) takes it.
	bindMu sync.Mutex
	mu     sync.Mutex
	known  bool
	state  collabLarkState
	// sent remembers the statements already relayed, so an edit (which the engine reports as an append too) or a
	// repeated event never posts one twice.
	sent      map[collabwire.GroupMessageID]bool
	sentOrder []collabwire.GroupMessageID

	once  sync.Once
	queue chan collabLarkOut
	busy  int // queued and not yet relayed (collabLarkIdle)
}

type collabLarkOut struct {
	binding collabLarkBinding
	message collabwire.GroupMessageID
}

var (
	errCollabLarkValue    = i18n.Err("hub-collab.lark_value")
	errCollabLarkTemplate = i18n.Err("hub-collab.lark_template")
)

// collabLarkLoad is the saved state, read once.
func (h *Manager) collabLarkLoad(ctx context.Context) (collabLarkState, error) {
	l := &h.collabLark
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.known {
		return l.state, nil
	}
	if h.store != nil {
		var st collabLarkState
		if _, err := h.store.Setting(ctx, collabLarkKey, &st); err != nil {
			return collabLarkState{}, err
		}
		l.state = st
	}
	l.known = true
	return l.state, nil
}

// collabLarkSaveLocked saves next and keeps it only once it is saved (called under collabLark.mu).
func (h *Manager) collabLarkSaveLocked(ctx context.Context, next collabLarkState) error {
	if h.store != nil {
		if err := h.store.PutSetting(ctx, collabLarkKey, next); err != nil {
			return err
		}
	}
	h.collabLark.state, h.collabLark.known = next, true
	return nil
}

func (h *Manager) collabLarkRoutes(api *http.ServeMux) {
	api.HandleFunc("GET /api/v1/settings/collab/lark", h.collabLarkHTTP)
	api.HandleFunc("PUT /api/v1/settings/collab/lark", h.collabLarkHTTP)
}

func (h *Manager) collabLarkHTTP(w http.ResponseWriter, r *http.Request) {
	p := principalOf(r.Context())
	if p.Role != roleFull || p.Paired || p.Extension != "" {
		writeErr(w, http.StatusForbidden, errCollabFullAccess)
		return
	}
	ctx := r.Context()
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		st, err := h.collabLarkLoad(ctx)
		if err != nil {
			h.logf("collab: reading the Feishu liaison: %v", err)
			writeErrCode(w, http.StatusServiceUnavailable, "collab_unavailable", errCollabUnavailable)
			return
		}
		writeJSON(w, st.view())
		return
	}
	// Turning it on lets the bot post Agents' words into a group chat other people read: only from one of the owner's
	// own signed-in devices, as every other write that reaches outside the hub.
	if !byOwnDevice(ctx) {
		writeErrCode(w, http.StatusForbidden, codeMessagingWriteNeedsDevice, errCollabNeedsDevice)
		return
	}
	var in struct {
		Enabled         *bool               `json:"enabled"`
		TemplateGroupID *collabwire.GroupID `json:"template_group_id"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		writeBodyErr(w, err, errCollabLarkValue)
		return
	}
	var extra json.RawMessage
	if err := dec.Decode(&extra); err != io.EOF || (in.Enabled == nil && in.TemplateGroupID == nil) {
		writeBodyErr(w, err, errCollabLarkValue)
		return
	}
	cur, err := h.collabLarkLoad(ctx)
	if err != nil {
		h.logf("collab: reading the Feishu liaison: %v", err)
		writeErrCode(w, http.StatusServiceUnavailable, "collab_unavailable", errCollabUnavailable)
		return
	}
	next := cur
	next.Bindings = nil // set below, under the lock, from the state as it is then
	if in.Enabled != nil {
		next.Enabled = *in.Enabled
	}
	if in.TemplateGroupID != nil {
		next.TemplateGroupID = collabwire.GroupID(strings.TrimSpace(string(*in.TemplateGroupID)))
	}
	if next.Enabled {
		// On needs collaboration on and a template that can hold a roundtable: a chair and someone to speak.
		if !h.collabReady(w, r) {
			return
		}
		eng, _, _, err := h.collabEngine(ctx)
		if err != nil {
			h.logf("collab: starting: %v", err)
			writeErrCode(w, http.StatusServiceUnavailable, "collab_unavailable", errCollabUnavailable)
			return
		}
		if _, err := collabLarkSeats(ctx, eng, next.TemplateGroupID); err != nil {
			writeErr(w, http.StatusBadRequest, errCollabLarkTemplate)
			return
		}
	}
	l := &h.collabLark
	l.mu.Lock()
	next.Bindings = l.state.Bindings
	err = h.collabLarkSaveLocked(ctx, next)
	l.mu.Unlock()
	if err != nil {
		h.logf("collab: saving the Feishu liaison: %v", err)
		writeErrCode(w, http.StatusServiceUnavailable, "collab_unavailable", errCollabUnavailable)
		return
	}
	writeJSON(w, next.view())
}

func (s collabLarkState) view() collabLarkView {
	return collabLarkView{Enabled: s.Enabled, TemplateGroupID: s.TemplateGroupID, Topics: len(s.Bindings)}
}

// collabLarkSeats are the template's members that sit at a roundtable opened from Feishu (the owner is added by the
// hub): an error unless one of them is the chair and another speaks.
func collabLarkSeats(ctx context.Context, eng *collab.Engine, template collabwire.GroupID) ([]collabwire.GroupMember, error) {
	if template == "" {
		return nil, errCollabLarkTemplate
	}
	members, err := eng.ListMembers(ctx, template)
	if err != nil {
		return nil, err
	}
	var seats []collabwire.GroupMember
	chair, speakers := false, 0
	for _, m := range members {
		if m.ParticipantID == collabOwnerID || m.Kind == collabwire.ParticipantKindHuman {
			continue
		}
		seats = append(seats, m)
		switch m.Role {
		case collabwire.GroupMemberRoleChair:
			chair = true
		case collabwire.GroupMemberRoleObserver:
		default:
			speakers++
		}
	}
	if !chair || speakers == 0 {
		return nil, errCollabLarkTemplate
	}
	return seats, nil
}

// collabLarkWords is the owner's words after the bot's own leading @, the full-width slash read as "/". ok is false
// when the message does not @ the bot at all.
func collabLarkWords(content botcard.Content, mentions []botcard.Mention, botID string) (string, bool) {
	if botID == "" || !mentionsBot(mentions, botID) {
		return "", false
	}
	text := strings.TrimSpace(content.StripLeadingMentions(mentions, func(m botcard.Mention) bool { return m.ID.OpenID == botID }))
	if after, found := strings.CutPrefix(text, "／"); found { // i18n-ignore: the full-width slash
		text = "/" + after
	}
	return text, true
}

// collabLarkCommand reads the owner's words as "/roundtable <topic>" (or "/圆桌"), with an optional member list at
// the end: "成员：Fable、Carbon" or "members: Fable, Carbon". ok is false for anything else; names is nil when no list
// was given (the whole template sits).
func collabLarkCommand(text string) (topic string, names []string, ok bool) {
	rest, found := strings.CutPrefix(text, "/")
	if !found {
		return "", nil, false
	}
	for _, word := range []string{"roundtable", "圆桌"} { // i18n-ignore: the command's own names
		if len(rest) < len(word) || !strings.EqualFold(rest[:len(word)], word) {
			continue
		}
		tail := rest[len(word):]
		if tail != "" && !unicode.IsSpace([]rune(tail)[0]) {
			return "", nil, false // "/roundtables" is not the command
		}
		topic, names = splitCollabLarkMembers(strings.TrimSpace(tail))
		topic = strings.TrimSpace(topic)
		if topic == "" {
			return "", nil, false
		}
		return cutUTF8(topic, 500), names, true
	}
	return "", nil, false
}

// collabLarkMemberLabels mark where a roundtable command's member list starts.
var collabLarkMemberLabels = []string{"成员：", "成员:", "members:", "members："} // i18n-ignore: the command's own words

// splitCollabLarkMembers cuts the member list off the end of a topic.
func splitCollabLarkMembers(s string) (topic string, names []string) {
	lower := strings.ToLower(s)
	at, label := -1, ""
	for _, l := range collabLarkMemberLabels {
		if i := strings.LastIndex(lower, strings.ToLower(l)); i > at {
			at, label = i, l
		}
	}
	if at < 0 {
		return s, nil
	}
	list := s[at+len(label):]
	names = strings.FieldsFunc(list, func(r rune) bool {
		return unicode.IsSpace(r) || strings.ContainsRune(",，、;；", r) // i18n-ignore: list separators
	})
	if names == nil {
		names = []string{}
	}
	return s[:at], names
}

// Kinds of the owner's words in a bound topic.
const (
	collabLarkStop     = "stop"
	collabLarkSummary  = "summary"
	collabLarkAsk      = "ask"
	collabLarkTakeover = "takeover"
)

var collabLarkAskRe = lazyre.New(`^让\s*(\S+?)\s*再看一下[\s,，。.:：]*(.*)$`) // i18n-ignore: the command's own words

// collabLarkInterjection reads the owner's words in a bound topic: stop the run, have the chair sum up, hand the
// next turn to a member (name, with what to add), or else take over with them as the owner's own message.
func collabLarkInterjection(text string) (kind, name, extra string) {
	t := strings.TrimSpace(text)
	switch strings.ToLower(strings.TrimRight(t, "。.!！")) { // i18n-ignore: trailing punctuation the owner may type
	case "/stop", "停", "停止", "/停": // i18n-ignore: the command's own words
		return collabLarkStop, "", ""
	case "/summary", "总结", "/总结": // i18n-ignore: the command's own words
		return collabLarkSummary, "", ""
	}
	if rest, ok := strings.CutPrefix(t, "/ask"); ok && (rest == "" || unicode.IsSpace([]rune(rest)[0])) {
		f := strings.Fields(rest)
		if len(f) > 0 {
			return collabLarkAsk, f[0], strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(rest), f[0]))
		}
	}
	if m := collabLarkAskRe.FindStringSubmatch(t); m != nil {
		return collabLarkAsk, m[1], strings.TrimSpace(m[2])
	}
	return collabLarkTakeover, "", t
}

// collabLarkFind is the member named name (its display name or id, any case), from list.
func collabLarkFind(list []collabwire.GroupMember, name string) (collabwire.GroupMember, bool) {
	name = strings.TrimPrefix(strings.TrimSpace(name), "@")
	for _, m := range list {
		if m.ParticipantID == collabOwnerID || m.Kind == collabwire.ParticipantKindHuman {
			continue
		}
		if strings.EqualFold(m.DisplayName, name) || strings.EqualFold(string(m.ParticipantID), name) {
			return m, true
		}
	}
	return collabwire.GroupMember{}, false
}

func collabLarkNames(list []collabwire.GroupMember, lang i18n.Lang) string {
	var names []string
	for _, m := range list {
		if m.ParticipantID != collabOwnerID && m.Kind != collabwire.ParticipantKindHuman {
			names = append(names, m.DisplayName)
		}
	}
	return strings.Join(names, i18n.T(lang, "hub-collab.lark_separator"))
}

// collabLarkBindingFor is the binding of the topic (chatID, rootID), if there is one.
func (h *Manager) collabLarkBindingFor(chatID, rootID string) (collabLarkBinding, bool) {
	l := &h.collabLark
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, b := range l.state.Bindings {
		if b.ChatID == chatID && b.RootID == rootID {
			return b, true
		}
	}
	return collabLarkBinding{}, false
}

// botCollabRoundtable takes the owner's @ of the bot in a group chat (the caller checked the sender and the
// blocklist): "/roundtable <topic> [members: …]" anywhere, and in a topic bound to a group, stop, summary, ask, or
// any other words as a takeover. false: none of these, or the liaison is off, and the message goes on as before.
// Someone else's message never gets here (botGroupMessage hands it to the guest policy): in a bound topic it is data
// at most, never a command.
func (h *Manager) botCollabRoundtable(api botport.Client, set FeishuBotSettings, ev botcard.MessageEvent) bool {
	msg := ev.Message
	if msg.MessageType != "text" && msg.MessageType != "post" || msg.MessageID == "" || msg.ChatID == "" || len(msg.Mentions) == 0 {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	st, err := h.collabLarkLoad(ctx)
	if err != nil {
		h.logf("collab: reading the Feishu liaison: %v", err)
		return false
	}
	if !st.Enabled {
		return false
	}
	content := botcard.ParseContent(msg.MessageType, msg.Content, msg.Mentions)
	if content.Forward {
		return false
	}
	words, ok := collabLarkWords(content, msg.Mentions, h.botOpenID(api))
	if !ok {
		return false
	}
	root := msg.RootID
	if root == "" {
		root = msg.MessageID
	}
	topic, names, isCommand := collabLarkCommand(words)
	binding, bound := h.collabLarkBindingFor(msg.ChatID, root)
	if !isCommand && !bound {
		return false
	}
	lang := h.userLang()
	note := func(text string) { h.botNoteIn(ctx, api, msg.ChatID, msg.MessageID, text, true) }
	if on, err := h.collabOn(ctx); err != nil || !on {
		note(i18n.T(lang, "hub-collab.off"))
		return true
	}
	eng, _, _, err := h.collabEngine(ctx)
	if err != nil {
		h.logf("collab: starting: %v", err)
		note(i18n.T(lang, "hub-collab.unavailable"))
		return true
	}
	if isCommand {
		h.collabLarkOpen(ctx, eng, st, set, msg.ChatID, root, topic, names, lang, note)
		return true
	}
	h.collabLarkInterject(ctx, eng, binding, msg.MessageID, words, lang, note)
	return true
}

// collabLarkOpen opens a roundtable on topic in the group bound to the topic (chatID, root), with the named members
// of the template (names nil: all of them) and its chair.
func (h *Manager) collabLarkOpen(ctx context.Context, eng *collab.Engine, st collabLarkState, set FeishuBotSettings, chatID, root, topic string,
	names []string, lang i18n.Lang, note func(string)) {
	seats, err := collabLarkSeats(ctx, eng, st.TemplateGroupID)
	if err != nil {
		note(i18n.T(lang, "hub-collab.lark_template"))
		return
	}
	// The names are checked before anything is made: a name that matches nobody opens no table.
	var order []collabwire.ParticipantID
	if names != nil {
		var unknown []string
		for _, n := range names {
			m, ok := collabLarkFind(seats, n)
			switch {
			case !ok:
				unknown = append(unknown, n)
			case m.Role != collabwire.GroupMemberRoleChair && m.Role != collabwire.GroupMemberRoleObserver && !slices.Contains(order, m.ParticipantID):
				order = append(order, m.ParticipantID)
			}
		}
		if len(unknown) > 0 {
			note(i18n.T(lang, "hub-collab.lark_unknown_members", i18n.Args{
				"names":   strings.Join(unknown, i18n.T(lang, "hub-collab.lark_separator")),
				"choices": collabLarkNames(seats, lang)}))
			return
		}
		if len(order) == 0 {
			note(i18n.T(lang, "hub-collab.lark_no_speaker", i18n.Args{"choices": collabLarkNames(seats, lang)}))
			return
		}
	}
	binding, made, err := h.collabLarkBind(ctx, eng, st.TemplateGroupID, chatID, root, topic)
	if err != nil {
		if errors.Is(err, errCollabLarkTemplate) {
			note(i18n.T(lang, "hub-collab.lark_template"))
		} else {
			h.logf("collab: binding a Feishu topic: %v", err)
			note(i18n.T(lang, "hub-collab.unavailable"))
		}
		return
	}
	// A group made before the template gained a member lacks it: the named ones are seated now.
	members, err := eng.ListMembers(ctx, binding.GroupID)
	if err != nil {
		h.logf("collab: members of %s: %v", binding.GroupID, err)
		note(i18n.T(lang, "hub-collab.unavailable"))
		return
	}
	for _, id := range order {
		if slices.ContainsFunc(members, func(m collabwire.GroupMember) bool { return m.ParticipantID == id }) {
			continue
		}
		i := slices.IndexFunc(seats, func(m collabwire.GroupMember) bool { return m.ParticipantID == id })
		s := seats[i]
		if _, err := eng.AddMember(ctx, collabwire.AddMemberRequest{GroupID: binding.GroupID, ParticipantID: s.ParticipantID,
			DisplayName: s.DisplayName, Avatar: s.Avatar, Kind: s.Kind, Role: s.Role, Binding: s.Binding}); err != nil {
			h.logf("collab: seating %s in %s: %v", id, binding.GroupID, err)
			note(i18n.T(lang, "hub-collab.unavailable"))
			return
		}
	}
	h.audit(context.Background(), channel.Feishu, auditBotCollabRoundtable, botChatActor(set.Owner.OpenID),
		map[string]any{"chat_id": chatID, "group_id": string(binding.GroupID), "new_group": made, "members": len(order)})
	run, err := eng.StartRoundtable(ctx, collabwire.StartRoundtableRequest{GroupID: binding.GroupID, Topic: topic,
		AutoConfirm: true, InitiatedByID: collabOwnerID,
		Policy: collabwire.RunPolicy{Mode: collabwire.RunPolicyModeRoundtable, ParticipantOrder: order}})
	switch {
	case errors.Is(err, collab.ErrInvalidTransition):
		note(i18n.T(lang, "hub-collab.lark_busy"))
		return
	case err != nil:
		h.logf("collab: starting a roundtable from Feishu: %v", err)
		note(i18n.T(lang, "hub-collab.unavailable"))
		return
	}
	members, _ = eng.ListMembers(ctx, binding.GroupID)
	var seated []collabwire.GroupMember
	for _, m := range members {
		if m.ParticipantID == run.Policy.ChairID || order == nil || slices.Contains(order, m.ParticipantID) {
			seated = append(seated, m)
		}
	}
	note(i18n.T(lang, "hub-collab.lark_opened", i18n.Args{"topic": run.Topic, "members": collabLarkNames(seated, lang)}))
}

// collabLarkInterject acts on the owner's words in a bound topic (#24839): stop, summary, ask, or a takeover.
func (h *Manager) collabLarkInterject(ctx context.Context, eng *collab.Engine, binding collabLarkBinding, messageID, words string,
	lang i18n.Lang, note func(string)) {
	group := binding.GroupID
	g, err := eng.GetGroup(ctx, group)
	if err != nil {
		h.logf("collab: the group of a Feishu topic: %v", err)
		note(i18n.T(lang, "hub-collab.unavailable"))
		return
	}
	reason := i18n.T(lang, "hub-collab.lark_from_feishu")
	kind, name, extra := collabLarkInterjection(words)
	switch kind {
	case collabLarkStop:
		if g.ActiveRunID == "" {
			note(i18n.T(lang, "hub-collab.lark_nothing_running"))
			return
		}
		if _, _, err := eng.EndRun(ctx, group, g.ActiveRunID, collabOwnerID, reason); err != nil {
			h.logf("collab: stopping %s from Feishu: %v", g.ActiveRunID, err)
			note(i18n.T(lang, "hub-collab.unavailable"))
			return
		}
		note(i18n.T(lang, "hub-collab.lark_stopped"))
	case collabLarkSummary:
		run, err := eng.SummaryRun(ctx, group)
		if err != nil {
			note(i18n.T(lang, "hub-collab.lark_nothing_running"))
			return
		}
		// Whoever is still speaking stops first (the owner's takeover); a roundtable waiting for its chair is not
		// interrupted, the summary closes it.
		if g.ActiveRunID != "" {
			active, err := eng.GetRun(ctx, g.ActiveRunID)
			if err == nil && (active.ID != run.ID || active.ActiveTurn != nil) {
				if _, _, err := eng.Takeover(ctx, group, collabOwnerID, reason); err != nil {
					h.logf("collab: taking over %s for a summary: %v", group, err)
					note(i18n.T(lang, "hub-collab.unavailable"))
					return
				}
			}
		}
		h.collab.mu.Lock()
		x := h.collab.executor
		h.collab.mu.Unlock()
		if x == nil {
			note(i18n.T(lang, "hub-collab.unavailable"))
			return
		}
		note(i18n.T(lang, "hub-collab.lark_summary_asked"))
		x.Summarize(group, run.ID, i18n.T(lang, "hub-collab.lark_language_name"), func(err error) {
			if err == nil {
				return
			}
			api, _ := h.botAPI()
			if api == nil {
				return
			}
			nctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			h.botNoteIn(nctx, api, binding.ChatID, messageID, i18n.T(lang, "hub-collab.lark_summary_failed"), true)
		})
	case collabLarkAsk:
		members, err := eng.ListMembers(ctx, group)
		if err != nil {
			note(i18n.T(lang, "hub-collab.unavailable"))
			return
		}
		m, ok := collabLarkFind(members, name)
		if !ok {
			note(i18n.T(lang, "hub-collab.lark_unknown_members", i18n.Args{"names": name, "choices": collabLarkNames(members, lang)}))
			return
		}
		if g.ActiveRunID != "" {
			// A running roundtable keeps its order; the owner's explicit @ takes the next turn instead of it.
			if _, _, err := eng.Takeover(ctx, group, collabOwnerID, reason); err != nil {
				h.logf("collab: taking over %s for an ask: %v", group, err)
				note(i18n.T(lang, "hub-collab.unavailable"))
				return
			}
		}
		if extra == "" {
			extra = i18n.T(lang, "hub-collab.lark_ask_default")
		}
		if _, err := eng.PostMessage(ctx, collabwire.PostMessageRequest{GroupID: group, SenderID: collabOwnerID,
			Text: "@" + string(m.ParticipantID) + " " + extra, Mentions: []collabwire.ParticipantID{m.ParticipantID},
			ClientID: wireids.ClientMsgID("lark:" + messageID)}); err != nil {
			h.logf("collab: asking %s from Feishu: %v", m.ParticipantID, err)
			note(i18n.T(lang, "hub-collab.unavailable"))
			return
		}
		note(i18n.T(lang, "hub-collab.lark_asked", i18n.Args{"member": m.DisplayName}))
	default:
		if strings.TrimSpace(extra) == "" {
			return // the bare @ of the bot says nothing
		}
		// The owner's words take over: the epoch goes up (whoever is speaking stops, a late answer wakes nobody) and
		// they are kept in the group as the owner's message.
		if _, _, err := eng.Takeover(ctx, group, collabOwnerID, reason); err != nil {
			h.logf("collab: taking over %s from Feishu: %v", group, err)
			note(i18n.T(lang, "hub-collab.unavailable"))
			return
		}
		if _, err := eng.PostMessage(ctx, collabwire.PostMessageRequest{GroupID: group, SenderID: collabOwnerID,
			Text: cutUTF8(extra, 8000), ClientID: wireids.ClientMsgID("lark:" + messageID)}); err != nil {
			h.logf("collab: the owner's words from Feishu: %v", err)
			note(i18n.T(lang, "hub-collab.unavailable"))
			return
		}
		note(i18n.T(lang, "hub-collab.lark_taken_over"))
	}
}

// collabLarkBind is the group bound to the topic (chatID, rootID), made from the template when there is none yet or
// the one it had is gone. made says it was made now.
func (h *Manager) collabLarkBind(ctx context.Context, eng *collab.Engine, template collabwire.GroupID, chatID, rootID, topic string) (collabLarkBinding, bool, error) {
	l := &h.collabLark
	l.bindMu.Lock()
	defer l.bindMu.Unlock()
	l.mu.Lock()
	current := slices.Clone(l.state.Bindings)
	l.mu.Unlock()
	var keep []collabLarkBinding
	for _, b := range current {
		if b.ChatID == chatID && b.RootID == rootID {
			if _, err := eng.GetGroup(ctx, b.GroupID); err == nil {
				return b, false, nil
			} else if !errors.Is(err, collab.ErrNotFound) {
				return collabLarkBinding{}, false, err
			}
			continue // the group was deleted: the topic gets a new one
		}
		keep = append(keep, b)
	}
	seats, err := collabLarkSeats(ctx, eng, template)
	if err != nil {
		if errors.Is(err, collab.ErrNotFound) {
			err = errCollabLarkTemplate
		}
		return collabLarkBinding{}, false, err
	}
	tpl, err := eng.GetGroup(ctx, template)
	if err != nil {
		return collabLarkBinding{}, false, err
	}
	members := make([]collabwire.AddMemberRequest, 0, len(seats)+1)
	members = append(members, collabwire.AddMemberRequest{ParticipantID: collabOwnerID, DisplayName: h.collabOwnerName(),
		Kind: collabwire.ParticipantKindHuman, Role: collabwire.GroupMemberRoleOwner,
		Binding: collabwire.ParticipantBinding{EndpointKind: collabwire.BindingEndpointKindHumanDevice}})
	for _, m := range seats {
		members = append(members, collabwire.AddMemberRequest{ParticipantID: m.ParticipantID, DisplayName: m.DisplayName,
			Avatar: m.Avatar, Kind: m.Kind, Role: m.Role, Binding: m.Binding})
	}
	name := cutUTF8("Feishu · "+topic, 120)
	if collabwire.CheckGroupFields(name, topic) != nil {
		name = cutUTF8(tpl.Name, 120)
	}
	g, _, err := eng.CreateGroupWithMembers(ctx, collabwire.CreateGroupRequest{Name: name, Topic: topic,
		Visibility: collabwire.GroupVisibilityPrivate, DefaultPolicy: tpl.DefaultPolicy}, members)
	if err != nil {
		return collabLarkBinding{}, false, err
	}
	b := collabLarkBinding{ChatID: chatID, RootID: rootID, GroupID: g.ID, CreatedAt: time.Now().UTC()}
	l.mu.Lock()
	defer l.mu.Unlock()
	next := l.state // the switch and template as they are now; only this method changes the bindings
	next.Bindings = append(keep, b)
	if n := len(next.Bindings); n > collabLarkMaxBindings {
		next.Bindings = next.Bindings[n-collabLarkMaxBindings:]
	}
	if err := h.collabLarkSaveLocked(ctx, next); err != nil {
		return collabLarkBinding{}, false, err
	}
	return b, true, nil
}

// collabLarkEvent is the engine's listener: an appended message of a group bound to a Feishu topic is queued for the
// bot, while the liaison is on. It runs after the engine's lock is let go and never blocks on Feishu.
func (h *Manager) collabLarkEvent(ev collabwire.CollabEvent) {
	if ev.Kind != collabwire.CollabEventKindMessageAppended || ev.GroupID == "" || ev.MessageID == "" {
		return
	}
	if _, err := h.collabLarkLoad(context.Background()); err != nil {
		h.logf("collab: reading the Feishu liaison: %v", err)
		return
	}
	l := &h.collabLark
	l.mu.Lock()
	if !l.state.Enabled || l.sent[ev.MessageID] {
		l.mu.Unlock()
		return
	}
	var binding collabLarkBinding
	for _, b := range l.state.Bindings {
		if b.GroupID == ev.GroupID {
			binding = b
		}
	}
	if binding.GroupID == "" {
		l.mu.Unlock()
		return
	}
	l.once.Do(func() {
		l.queue = make(chan collabLarkOut, collabLarkQueue)
		go h.collabLarkWorker(l.queue)
	})
	select {
	case l.queue <- collabLarkOut{binding: binding, message: ev.MessageID}:
		l.busy++
	default:
		h.logf("collab: the Feishu liaison's queue is full; message %s of group %s is not relayed", ev.MessageID, ev.GroupID)
	}
	l.mu.Unlock()
}

// collabLarkWorker relays the queued statements one at a time, in the order they were said.
func (h *Manager) collabLarkWorker(queue <-chan collabLarkOut) {
	for out := range queue {
		h.collabLarkRelay(out)
		h.collabLark.mu.Lock()
		h.collabLark.busy--
		h.collabLark.mu.Unlock()
	}
}

// collabLarkIdle says nothing waits to be relayed (the tests poll it).
func (h *Manager) collabLarkIdle() bool {
	h.collabLark.mu.Lock()
	defer h.collabLark.mu.Unlock()
	return h.collabLark.busy == 0
}

// collabLarkRelay posts one Agent's message into its topic, checking again, now, that it may go out.
func (h *Manager) collabLarkRelay(out collabLarkOut) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	text, summary, ok := h.collabLarkText(ctx, out)
	if !ok {
		return
	}
	api, set := h.botAPI()
	if api == nil || set.Owner == nil || set.groupChatBlocked(out.binding.ChatID) {
		return
	}
	l := &h.collabLark
	l.mu.Lock()
	if l.sent[out.message] || !l.state.Enabled || !collabLarkBound(l.state, out.binding) {
		l.mu.Unlock()
		return
	}
	if l.sent == nil {
		l.sent = map[collabwire.GroupMessageID]bool{}
	}
	l.sent[out.message] = true
	l.sentOrder = append(l.sentOrder, out.message)
	if len(l.sentOrder) > 4*collabLarkMaxBindings {
		delete(l.sent, l.sentOrder[0])
		l.sentOrder = l.sentOrder[1:]
	}
	l.mu.Unlock()
	content := botcard.TextContent(text)
	// Under the topic's root, in its thread, or nowhere: never as a stray message in the chat.
	key := feishuReplyUUIDIn(out.binding.RootID, "c", string(out.message), true)
	if _, _, err := h.replyOrSendOpt(ctx, api, out.binding.ChatID, out.binding.RootID, botcard.TypeText, content, key, true, true); err != nil {
		h.logf("collab: relaying message %s into Feishu: %v", out.message, err)
		return
	}
	if !summary {
		return
	}
	// The chair's summary closes it: a link to the group in Persona's Messages, where the whole run can be read again.
	link, ok := h.collabLarkGroupLink(out.binding.GroupID)
	if !ok {
		h.logf("collab: no public_url configured; the Feishu topic gets no link to group %s", out.binding.GroupID)
		return
	}
	line := i18n.T(h.userLang(), "hub-collab.lark_review_link", i18n.Args{"url": link})
	key = feishuReplyUUIDIn(out.binding.RootID, "l", string(out.message), true)
	if _, _, err := h.replyOrSendOpt(ctx, api, out.binding.ChatID, out.binding.RootID, botcard.TypeText, botcard.TextContent(line), key, true, true); err != nil {
		h.logf("collab: the review link of group %s: %v", out.binding.GroupID, err)
	}
}

// collabLarkGroupLink is the group's page in Persona's Messages (/messages/source/collab/<group>), on the hub's
// configured public address (public_url, PERSONA_PUBLIC_URL). ok is false without one: no host is ever guessed.
func (h *Manager) collabLarkGroupLink(group collabwire.GroupID) (string, bool) {
	if h.cfg == nil {
		return "", false
	}
	base, ok := parsePersonaWebBase(h.cfg.PublicURL)
	if !ok {
		return "", false
	}
	// The group id is escaped as one path segment, as the web router reads it (sourceMessagesRoute).
	return strings.TrimRight(base.String(), "/") + "/messages/source/" + collabwire.MessagingSourceID + "/" +
		url.PathEscape(string(group)), true
}

// collabLarkText is the message as the bot posts it, 【name】 first; ok is false for anything that is not an Agent's own
// words in the run.
func (h *Manager) collabLarkText(ctx context.Context, out collabLarkOut) (text string, summary, ok bool) {
	if on, err := h.collabOn(ctx); err != nil || !on {
		return "", false, false
	}
	eng, _, _, err := h.collabEngine(ctx)
	if err != nil {
		return "", false, false
	}
	m, err := eng.Message(ctx, out.binding.GroupID, out.message)
	if err != nil {
		return "", false, false
	}
	if m.SenderID == collabOwnerID || m.SenderKind == collabwire.ParticipantKindHuman || m.ReturnedAfterTakeover {
		return "", false, false
	}
	switch m.Kind {
	case collabwire.GroupMessageKindStatement, collabwire.GroupMessageKindHandoff, collabwire.GroupMessageKindChairSummary:
	default:
		return "", false, false
	}
	body := strings.TrimSpace(m.Text)
	if body == "" {
		return "", false, false
	}
	if r := []rune(body); len(r) > collabLarkMaxRunes {
		body = string(r[:collabLarkMaxRunes]) + "…"
	}
	name := strings.TrimSpace(m.SenderName)
	if name == "" {
		name = string(m.SenderID)
	}
	// The speaker's mark the Feishu topic reads, the same in every language (#24839).
	return "【" + name + "】" + body, m.Kind == collabwire.GroupMessageKindChairSummary, true // i18n-ignore: the liaison's fixed speaker mark
}

func collabLarkBound(st collabLarkState, b collabLarkBinding) bool {
	for _, x := range st.Bindings {
		if x == b {
			return true
		}
	}
	return false
}
