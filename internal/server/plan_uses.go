// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"container/heap"
	"context"
	"crypto/sha256"
	"errors"
	"sync"
	"time"
)

// PlanUses records which refresh plans completions used, so that each
// publishes at most once. It is safe for concurrent use.
//
// Use takes plan for one completion. It fails with ErrPlanUsed for a plan
// taken and not given back. It fails with ErrPlanEnded for one it ended, as
// it no longer keeps whether the plan was used. After any other error,
// whether the plan is used is unknown, and the handler publishes nothing.
//
// Without an error, undo is not nil and gives the plan back. The handler
// calls it at most once, when the completion certainly published nothing.
//
// The handler refuses a plan past its ExpiresAt without calling Use.
// Check reports whether plan is already held, used (ErrPlanUsed), or ended
// early (ErrPlanEnded) without taking or modifying it.
type PlanUses interface {
	Use(ctx context.Context, plan PlanUse) (undo func(), err error)
	Check(ctx context.Context, plan PlanUse) error
}

// PlanUse is a refresh plan that a completion uses. ID names the plan, and
// no two plans share one.
type PlanUse struct {
	ID        [sha256.Size]byte
	ExpiresAt time.Time
}

// The refusals of PlanUses.Use.
var (
	ErrPlanUsed  = errors.New("the refresh plan is used")
	ErrPlanEnded = errors.New("the refresh plan was ended before it expired")
)

// maxUsedPlans is the contract's bound on the used plans a server process
// keeps (api/v1/spec/api/beginPathRefresh.md#the-refresh-plan).
const maxUsedPlans = 1 << 18

// PlanTable is an in-memory PlanUses bounded to at most max used plans (at
// least one). Past that bound, it ends the plans that expire first and refuses
// any plan expiring at or before the latest ended expiry. It is safe for
// concurrent use.
type PlanTable struct {
	mu   sync.Mutex
	max  int
	used map[[sha256.Size]byte]struct{}

	// byExpiry holds the plans of used.
	byExpiry planHeap

	// ended is the latest expiry of a plan let go. Every plan that expires
	// no later is refused, used or not.
	ended time.Time
}

var _ PlanUses = (*PlanTable)(nil)

// NewPlanTable returns a PlanTable that keeps at most max used plans, clamped
// to at least one.
func NewPlanTable(max int) *PlanTable {
	if max < 1 {
		max = 1
	}
	return &PlanTable{max: max, used: map[[sha256.Size]byte]struct{}{}}
}

// Check reports whether plan is already used (ErrPlanUsed) or ended early
// (ErrPlanEnded) without recording it.
func (table *PlanTable) Check(_ context.Context, plan PlanUse) error {
	table.mu.Lock()
	defer table.mu.Unlock()
	if !plan.ExpiresAt.After(table.ended) {
		return ErrPlanEnded
	}
	if _, used := table.used[plan.ID]; used {
		return ErrPlanUsed
	}
	return nil
}

// Use records plan as used and returns an undo function that gives it back
// unless the table has already ended it. It refuses an already-used plan with
// ErrPlanUsed and an ended plan with ErrPlanEnded.
func (table *PlanTable) Use(_ context.Context, plan PlanUse) (func(), error) {
	table.mu.Lock()
	defer table.mu.Unlock()
	if !plan.ExpiresAt.After(table.ended) {
		return nil, ErrPlanEnded
	}
	if _, used := table.used[plan.ID]; used {
		return nil, ErrPlanUsed
	}

	if len(table.byExpiry) >= table.max {
		if !plan.ExpiresAt.After(table.byExpiry[0].ExpiresAt) {
			return nil, ErrPlanEnded
		}
		first := heap.Pop(&table.byExpiry).(*usedPlan)
		delete(table.used, first.ID)
		table.ended = first.ExpiresAt
	}
	taken := &usedPlan{PlanUse: plan}
	table.used[plan.ID] = struct{}{}
	heap.Push(&table.byExpiry, taken)
	return func() { table.giveBack(taken) }, nil
}

// Empty reports whether the table currently holds no used plans and no ended
// cutoff. A caller deciding to discard an empty table must synchronize against
// concurrent Use calls across Empty and the discard so no refusal is lost.
func (table *PlanTable) Empty() bool {
	table.mu.Lock()
	defer table.mu.Unlock()
	return len(table.used) == 0 && table.ended.IsZero()
}

// LatestExpiry returns the latest expiry time among the table's used plans and
// its ended cutoff, or the zero time when the table is empty. Once the current
// time is past LatestExpiry, every plan currently tracked by the table has
// already expired; a caller discarding the table must synchronize against
// concurrent Use calls across LatestExpiry and the discard.
func (table *PlanTable) LatestExpiry() time.Time {
	table.mu.Lock()
	defer table.mu.Unlock()
	latest := table.ended
	for _, held := range table.byExpiry {
		if held.ExpiresAt.After(latest) {
			latest = held.ExpiresAt
		}
	}
	return latest
}

// giveBack removes plan, unless the table let it go.
func (table *PlanTable) giveBack(plan *usedPlan) {
	table.mu.Lock()
	defer table.mu.Unlock()
	if plan.index < 0 {
		return
	}
	heap.Remove(&table.byExpiry, plan.index)
	delete(table.used, plan.ID)
}

// usedPlan is a plan in a planHeap, at index, or -1 once it left.
type usedPlan struct {
	PlanUse
	index int
}

// planHeap is a heap.Interface whose first plan expires first.
type planHeap []*usedPlan

func (plans planHeap) Len() int { return len(plans) }

func (plans planHeap) Less(i, j int) bool { return plans[i].ExpiresAt.Before(plans[j].ExpiresAt) }

func (plans planHeap) Swap(i, j int) {
	plans[i], plans[j] = plans[j], plans[i]
	plans[i].index, plans[j].index = i, j
}

func (plans *planHeap) Push(plan any) {
	added := plan.(*usedPlan)
	added.index = len(*plans)
	*plans = append(*plans, added)
}

func (plans *planHeap) Pop() any {
	last := len(*plans) - 1
	removed := (*plans)[last]
	(*plans)[last] = nil
	*plans = (*plans)[:last]
	removed.index = -1
	return removed
}
