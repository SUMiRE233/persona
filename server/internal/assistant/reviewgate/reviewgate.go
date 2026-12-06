// Package reviewgate holds the pure acceptance-gate rule that lets a space conversation which dispatched and
// consumed a read-only research task close it with a bare task_review accepted, without forcing an owner-only
// user_check card.
//
// The rule is deliberately narrow and is the space dispatcher-consumed path (the five space-retest gaps, X5/G9):
// the reviewing conversation must be the task's Origin (the party that dispatched it), it must be a space
// conversation (a delegated workbench whose cards settle on its custody chain and do not notify the owner by
// design), the task must be read-only/result-only, and the review must record the evidence it verified. The
// owner's main conversation and ordinary chats keep the visible-result delivery proof in
// supervise_owner_result.go (#15566/#17728); active owner decisions, personal-verification state, Inbox groups,
// owner-returned criteria and PR/deploy delivery gates are enforced by the surrounding review flow.
//
//persona:layer library
package reviewgate

// DispatcherReadonlyFacts are the trusted facts the root review flow gathered before the gate.
type DispatcherReadonlyFacts struct {
	// ReviewerIsOrigin says the conversation calling task_review is the task's Origin, i.e. the party that
	// dispatched the work and owns its result.
	ReviewerIsOrigin bool
	// ReviewerInSpace says that origin is a space (track kind=space) conversation rather than the owner's main
	// chat or an ordinary conversation. Space conversations consume their dispatched read-only results themselves.
	ReviewerInSpace bool
	// Readonly says the started plan assignment is a read-only task (no writes).
	Readonly bool
	// HasReviewEvidence says the accepted review records what was verified (a non-empty reason or note).
	HasReviewEvidence bool
}

// CanCloseSpaceConsumedReadonly reports whether a bare accepted may close the task through the space
// dispatcher-self-consumption path. Work-settlement and owner-gate checks are enforced by the surrounding flow.
func CanCloseSpaceConsumedReadonly(f DispatcherReadonlyFacts) bool {
	return f.ReviewerIsOrigin && f.ReviewerInSpace && f.Readonly && f.HasReviewEvidence
}
