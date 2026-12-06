package reviewgate

import "testing"

func TestCanCloseSpaceConsumedReadonly(t *testing.T) {
	cases := []struct {
		name string
		f    DispatcherReadonlyFacts
		want bool
	}{
		{
			"space dispatcher consumed readonly with evidence",
			DispatcherReadonlyFacts{ReviewerIsOrigin: true, ReviewerInSpace: true, Readonly: true, HasReviewEvidence: true},
			true,
		},
		{
			"main conversation keeps the owner result gate",
			DispatcherReadonlyFacts{ReviewerIsOrigin: true, ReviewerInSpace: false, Readonly: true, HasReviewEvidence: true},
			false,
		},
		{
			"ordinary conversation keeps the owner result gate",
			DispatcherReadonlyFacts{ReviewerIsOrigin: true, ReviewerInSpace: false, Readonly: true, HasReviewEvidence: true},
			false,
		},
		{
			"reviewer is not the dispatching origin",
			DispatcherReadonlyFacts{ReviewerIsOrigin: false, ReviewerInSpace: true, Readonly: true, HasReviewEvidence: true},
			false,
		},
		{
			"writable task is not on this path",
			DispatcherReadonlyFacts{ReviewerIsOrigin: true, ReviewerInSpace: true, Readonly: false, HasReviewEvidence: true},
			false,
		},
		{
			"no review evidence recorded",
			DispatcherReadonlyFacts{ReviewerIsOrigin: true, ReviewerInSpace: true, Readonly: true, HasReviewEvidence: false},
			false,
		},
		{
			"zero facts refuse",
			DispatcherReadonlyFacts{},
			false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := CanCloseSpaceConsumedReadonly(tc.f); got != tc.want {
				t.Fatalf("CanCloseSpaceConsumedReadonly(%+v) = %v, want %v", tc.f, got, tc.want)
			}
		})
	}
}
