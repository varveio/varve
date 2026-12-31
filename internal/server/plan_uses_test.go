// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
)

// TestPastItsBoundAServerEndsThePlansThatExpireFirst completes plans through
// a server that keeps few used ones. Past the bound, the used plan that
// expires first is refused as expired, whatever order the plans were begun
// or used in. A plan that expires after it completes once.
func TestPastItsBoundAServerEndsThePlansThatExpireFirst(t *testing.T) {
	// A plan is named for the hour it begins at, and expires a day later.
	type step struct {
		hour, plan float64
		// want is the refusal's reason, "" for a read published, and
		// "at fault" for a completion refused for its results.
		want string
	}
	for _, test := range []struct {
		name  string
		max   int
		begun []float64
		steps []step
	}{
		{"the plan that expires first was used last", 2, []float64{1, 1.5, 2, 3}, []step{
			{4, 2, "at fault"},
			{4, 2, ""}, // The refused completion gave it back.
			{4, 1, ""},
			{4, 3, ""}, // Ends 1.
			{4, 1, "expired"},
			{4, 2, "plan_used"},
			{4, 3, "plan_used"},
			{4, 1.5, "expired"}, // Expires before 2, rejected without evicting 2.
			{4, 2, "plan_used"},
		}},
		{"an open plan begun before the clock stepped back", 2, []float64{6, 5, 2, 3, 1, 4}, []step{
			{1, 3, ""},
			{1, 2, ""},
			{1, 5, ""}, // Ends 2.
			{1, 1, "expired"},
			{1, 4, ""}, // Ends 3.
			{1, 6, ""}, // Ends 4.
			{1, 6, "plan_used"},
			{1, 5, "plan_used"},
			{1, 4, "expired"},
			{1, 3, "expired"},
			{1, 2, "expired"},
		}},
		{"a used plan already expired goes first", 3, []float64{1, 2, 3, 4}, []step{
			{4, 2, ""},
			{4, 3, ""},
			{4, 1, ""},
			{25.5, 4, ""}, // Ends 1, which expired at 25.
			{25.5, 2, "plan_used"},
			{25.5, 3, "plan_used"},
			{4, 1, "expired"},
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			record := newPushRecord(t)
			record.register(t, "scratch", "a")
			clock, start := &setClock{}, time.Now()
			setHour := func(hour float64) { clock.set(start.Add(time.Duration(hour * float64(time.Hour)))) }
			record.backend.Refresher = record.refresherBy(clock.now)
			record.backend.PlanUses = server.NewPlanTable(test.max)
			a, _ := record.bound(t, server.HandlerLimits{})
			plans := map[float64]apiv1.PathRefreshPlan{}
			for _, hour := range test.begun {
				setHour(hour)
				plans[hour] = a.begin(t, "scratch", "a")
			}

			for index, step := range test.steps {
				setHour(step.hour)
				results, wantCode := []apiv1.PathReadResult{}, "PATH_REFRESH_CONFLICT"
				switch step.want {
				case "":
					wantCode = ""
				case "at fault":
					results, wantCode = []apiv1.PathReadResult{{Path: "b"}}, "INVALID_REQUEST"
				}
				plan := plans[step.plan]
				_, err := a.publish(t, "a", apiv1.CompletePathRefreshRequest{PlanToken: plan.PlanToken, Paths: plan.Paths, Results: results})
				var code, reason string
				if err != nil {
					var details map[string]any
					code, details = failure(t, err)
					reason, _ = details["reason"].(string)
				}
				if code != wantCode || code == "PATH_REFRESH_CONFLICT" && reason != step.want {
					t.Errorf("step %d, completePathRefresh of plan %v = %q %q, want %q %q", index+1, step.plan, code, reason, wantCode, step.want)
				}
			}
		})
	}
}

// TestAPlanGivenBackOnceEndedStaysEnded gives a plan back after the table
// ended it, as a completion that fails late does. The plan stays refused as
// ended. The plan that took its place stays used, until the next ends it.
func TestAPlanGivenBackOnceEndedStaysEnded(t *testing.T) {
	uses := server.NewPlanTable(1)
	noon := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	first := server.PlanUse{ID: [32]byte{1}, ExpiresAt: noon}
	second := server.PlanUse{ID: [32]byte{2}, ExpiresAt: noon.Add(time.Hour)}
	third := server.PlanUse{ID: [32]byte{3}, ExpiresAt: noon.Add(2 * time.Hour)}
	undo, err := uses.Use(t.Context(), first)
	if err != nil {
		t.Fatalf("Use of the first plan = %v", err)
	}
	if _, err := uses.Use(t.Context(), second); err != nil {
		t.Fatalf("Use of the second plan, past the bound = %v", err)
	}

	undo()
	if _, err := uses.Use(t.Context(), first); !errors.Is(err, server.ErrPlanEnded) {
		t.Errorf("Use of the plan given back once ended = %v, want %v", err, server.ErrPlanEnded)
	}
	if _, err := uses.Use(t.Context(), second); !errors.Is(err, server.ErrPlanUsed) {
		t.Errorf("Use of the second plan again = %v, want %v", err, server.ErrPlanUsed)
	}
	if _, err := uses.Use(t.Context(), third); err != nil {
		t.Fatalf("Use of the third plan, past the bound = %v", err)
	}
	if _, err := uses.Use(t.Context(), second); !errors.Is(err, server.ErrPlanEnded) {
		t.Errorf("Use of the second plan past the bound = %v, want %v", err, server.ErrPlanEnded)
	}
}

// TestNewPlanTableClampsNonPositiveMax ensures max < 1 is guarded to at least 1.
func TestNewPlanTableClampsNonPositiveMax(t *testing.T) {
	uses := server.NewPlanTable(0)
	noon := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	if _, err := uses.Use(t.Context(), server.PlanUse{ID: [32]byte{1}, ExpiresAt: noon}); err != nil {
		t.Fatalf("Use on NewPlanTable(0) = %v, want nil", err)
	}
	if _, err := uses.Use(t.Context(), server.PlanUse{ID: [32]byte{1}, ExpiresAt: noon}); !errors.Is(err, server.ErrPlanUsed) {
		t.Errorf("second Use on NewPlanTable(0) = %v, want ErrPlanUsed", err)
	}
}

// TestPlanTableEmptyAndLatestExpiry verifies Empty and LatestExpiry across
// insertion, out-of-order expiries, undo of the latest plan, draining back to
// empty, and retaining an ended cutoff after eviction and undo.
func TestPlanTableEmptyAndLatestExpiry(t *testing.T) {
	noon := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	t1 := noon
	t2 := noon.Add(time.Hour)
	t3 := noon.Add(2 * time.Hour)

	table := server.NewPlanTable(4)
	if !table.Empty() || !table.LatestExpiry().IsZero() {
		t.Fatalf("fresh table: Empty=%v LatestExpiry=%v, want true and zero", table.Empty(), table.LatestExpiry())
	}

	undo1, err := table.Use(t.Context(), server.PlanUse{ID: [32]byte{1}, ExpiresAt: t1})
	if err != nil {
		t.Fatalf("Use(1) = %v", err)
	}
	if table.Empty() || !table.LatestExpiry().Equal(t1) {
		t.Errorf("after Use(t1): Empty=%v LatestExpiry=%v, want false and %v", table.Empty(), table.LatestExpiry(), t1)
	}

	undo3, err := table.Use(t.Context(), server.PlanUse{ID: [32]byte{3}, ExpiresAt: t3})
	if err != nil {
		t.Fatalf("Use(3) = %v", err)
	}
	undo2, err := table.Use(t.Context(), server.PlanUse{ID: [32]byte{2}, ExpiresAt: t2})
	if err != nil {
		t.Fatalf("Use(2) = %v", err)
	}
	if !table.LatestExpiry().Equal(t3) {
		t.Errorf("after Use(t3, t2): LatestExpiry=%v, want %v", table.LatestExpiry(), t3)
	}

	// Giving back the latest plan recalculates LatestExpiry to t2.
	undo3()
	if table.Empty() || !table.LatestExpiry().Equal(t2) {
		t.Errorf("after undo(t3): Empty=%v LatestExpiry=%v, want false and %v", table.Empty(), table.LatestExpiry(), t2)
	}

	// Giving back all remaining plans without eviction returns to empty/zero.
	undo2()
	undo1()
	if !table.Empty() || !table.LatestExpiry().IsZero() {
		t.Errorf("after undoing all plans: Empty=%v LatestExpiry=%v, want true and zero", table.Empty(), table.LatestExpiry())
	}

	// After an eviction sets ended, undoing the remaining plan keeps the table
	// non-empty with LatestExpiry equal to the ended cutoff.
	bounded := server.NewPlanTable(1)
	if _, err := bounded.Use(t.Context(), server.PlanUse{ID: [32]byte{1}, ExpiresAt: t1}); err != nil {
		t.Fatalf("bounded Use(1) = %v", err)
	}
	undoEvictor, err := bounded.Use(t.Context(), server.PlanUse{ID: [32]byte{2}, ExpiresAt: t2})
	if err != nil {
		t.Fatalf("bounded Use(2) = %v", err)
	}
	if bounded.Empty() || !bounded.LatestExpiry().Equal(t2) {
		t.Errorf("after eviction: Empty=%v LatestExpiry=%v, want false and %v", bounded.Empty(), bounded.LatestExpiry(), t2)
	}
	undoEvictor()
	if bounded.Empty() || !bounded.LatestExpiry().Equal(t1) {
		t.Errorf("after undoing evictor: Empty=%v LatestExpiry=%v, want false and %v", bounded.Empty(), bounded.LatestExpiry(), t1)
	}
}

// lostUses is a PlanUses whose answer is lost once it took the plan.
type lostUses struct {
	server.PlanUses
}

func (uses lostUses) Use(ctx context.Context, plan server.PlanUse) (func(), error) {
	if _, err := uses.PlanUses.Use(ctx, plan); err != nil {
		return nil, err
	}
	return nil, errors.New("the answer was lost")
}

// TestAPlanWhoseUseIsUnknownPublishesNothing completes a plan over a host's
// PlanUses that fails without refusing it: the answer is an internal error,
// and the path has no observation.
func TestAPlanWhoseUseIsUnknownPublishesNothing(t *testing.T) {
	record := newPushRecord(t)
	record.register(t, "scratch", "a")
	record.backend.PlanUses = lostUses{server.NewPlanTable(8)}
	a, _ := record.bound(t, server.HandlerLimits{})
	plan := a.begin(t, "scratch", "a")
	_, err := a.publish(t, "a", apiv1.CompletePathRefreshRequest{PlanToken: plan.PlanToken, Paths: plan.Paths, Results: []apiv1.PathReadResult{{Path: "a", Reached: true, Observation: folder(3, 300)}}})
	if err == nil {
		t.Error("completePathRefresh of a plan whose use is unknown was published, want INTERNAL")
	} else if code, _ := failure(t, err); code != "INTERNAL" {
		t.Errorf("completePathRefresh of a plan whose use is unknown = %s, want INTERNAL", code)
	}
	if got := record.observation(t, "a"); got != nil {
		t.Errorf("a = %+v, want no observation", got)
	}
}

// faultyPublicationStore wraps a SQLite store so its first PublishPathRefresh
// runs fault instead of (or around) the real write.
type faultyPublicationStore struct {
	*sqlite.Store
	first     func(publish func() error) error
	published int
}

func (store *faultyPublicationStore) PublishPathRefresh(ctx context.Context, id extid.StorageID, read storage.PathRead) (storage.PathRefreshResult, error) {
	store.published++
	if store.published > 1 {
		return store.Store.PublishPathRefresh(ctx, id, read)
	}
	return storage.PathRefreshResult{}, store.first(func() error {
		_, err := store.Store.PublishPathRefresh(ctx, id, read)
		return err
	})
}

// TestAPlanWhosePublicationFailedIsSpentUnlessTheStoreRefusedIt fails the
// first publication of a completion and retries the same plan. A failure that
// does not confirm nothing was written (or a panic) leaves the plan spent; a
// definitive refusal gives the plan back so the retry publishes once.
func TestAPlanWhosePublicationFailedIsSpentUnlessTheStoreRefusedIt(t *testing.T) {
	unavailable := apierr.New(apierr.CodeUnavailable, "the connection was lost in the commit", nil)
	lost := func(err error) func(publish func() error) error {
		return func(publish func() error) error {
			if published := publish(); published != nil {
				t.Errorf("the publication whose answer is lost failed: %v", published)
			}
			return err
		}
	}
	refusedLate := func(refusal error) func(publish func() error) error {
		return func(func() error) error { return errors.Join(refusal, context.DeadlineExceeded) }
	}
	for _, test := range []struct {
		name       string
		first      func(publish func() error) error
		wantStatus int
		wantCode   string
		againOK    bool
	}{
		{"committed and lost its answer", lost(unavailable), http.StatusServiceUnavailable, "UNAVAILABLE", false},
		{"committed and failed without a code", lost(io.ErrUnexpectedEOF), http.StatusInternalServerError, "INTERNAL", false},
		{"committed and passed the store's own deadline", lost(context.DeadlineExceeded), http.StatusInternalServerError, "INTERNAL", false},
		{"canceled by the store", func(func() error) error { return fmt.Errorf("write: %w", context.Canceled) }, http.StatusInternalServerError, "INTERNAL", false},
		{"failed", func(func() error) error { return apierr.New(apierr.CodeInternal, "lost", nil) }, http.StatusInternalServerError, "INTERNAL", false},
		{"panicked", func(func() error) error { panic("the store") }, http.StatusInternalServerError, "INTERNAL", false},
		{"refused by a path not registered past the store's own deadline", refusedLate(storage.ErrPathRecordNotFound), http.StatusNotFound, "PATH_NOT_REGISTERED", true},
		{"refused by a storage not found past the store's own deadline", refusedLate(storage.ErrFilesystemNotFound), http.StatusNotFound, "STORAGE_NOT_FOUND", true},
		{"refused with a code", func(func() error) error { return apierr.New(apierr.CodeIncompleteCoverage, "incomplete", nil) }, http.StatusUnprocessableEntity, "INCOMPLETE_COVERAGE", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			record := newPushRecord(t)
			record.register(t, "scratch", "a")
			faulty := &faultyPublicationStore{Store: record.backend.Store.(*sqlite.Store), first: test.first}
			record.backend.Refresher = storage.NewRefresher(faulty, nil, record.backend.Service, time.Now)
			a, _ := record.bound(t, server.HandlerLimits{})
			plan := a.begin(t, "scratch", "a")
			req := apiv1.CompletePathRefreshRequest{
				PlanToken: plan.PlanToken,
				Paths:     plan.Paths,
				Results:   []apiv1.PathReadResult{folderFound("a", 2, 16)},
			}

			_, err := a.publish(t, "a", req)
			var refused *apierr.Error
			if !errors.As(err, &refused) || refused.HTTPStatus() != test.wantStatus || string(refused.Code()) != test.wantCode || faulty.published != 1 {
				t.Fatalf("first completion = %v after %d publications, want %d %s after 1", err, faulty.published, test.wantStatus, test.wantCode)
			}

			res, err := a.publish(t, "a", req)
			if test.againOK {
				if err != nil || res.JSON200 == nil {
					t.Fatalf("retry of returned plan = %v %v, want 200 OK", err, res)
				}
			} else if code, details := failure(t, err); code != "PATH_REFRESH_CONFLICT" || details["reason"] != "plan_used" {
				t.Fatalf("retry of spent plan = %s %v, want PATH_REFRESH_CONFLICT plan_used", code, details)
			}

			_, err = a.publish(t, "a", req)
			if code, details := failure(t, err); code != "PATH_REFRESH_CONFLICT" || details["reason"] != "plan_used" {
				t.Errorf("third completion = %s %v, want PATH_REFRESH_CONFLICT plan_used", code, details)
			}
		})
	}
}

// TestSharedPlanSecretVerifiesAcrossHandlers proves that two bound handlers
// sharing PlanSecret and PlanUses verify one another's refresh plan tokens and
// reject replays across handlers, while a third handler with a different secret
// refuses the token.
func TestSharedPlanSecretVerifiesAcrossHandlers(t *testing.T) {
	record := newPushRecord(t)
	record.register(t, "scratch", "a")
	record.backend.PlanUses = server.NewPlanTable(16)

	secret := []byte("shared-plan-secret-for-two-handlers")
	first, _ := record.bound(t, server.HandlerLimits{PlanSecret: secret})
	second, _ := record.bound(t, server.HandlerLimits{PlanSecret: secret})
	other, _ := record.bound(t, server.HandlerLimits{PlanSecret: []byte("different-plan-secret")})

	plan := first.begin(t, "scratch", "a")
	req := apiv1.CompletePathRefreshRequest{
		PlanToken: plan.PlanToken,
		Paths:     plan.Paths,
		Results:   []apiv1.PathReadResult{folderFound("a", 2, 16)},
	}

	if _, err := other.publish(t, "a", req); err == nil {
		t.Fatal("handler with different PlanSecret accepted plan_token")
	} else if code, details := failure(t, err); code != "PATH_REFRESH_CONFLICT" || details["reason"] != "plan_unknown" {
		t.Fatalf("different PlanSecret error = %s %v, want PATH_REFRESH_CONFLICT plan_unknown", code, details)
	}

	res, err := second.publish(t, "a", req)
	if err != nil || res.JSON200 == nil {
		t.Fatalf("second handler with same PlanSecret = %v %v, want 200 OK", err, res)
	}

	if _, err := first.publish(t, "a", req); err == nil {
		t.Fatal("first handler accepted already-consumed plan_token")
	} else if code, details := failure(t, err); code != "PATH_REFRESH_CONFLICT" || details["reason"] != "plan_used" {
		t.Fatalf("replay on first handler = %s %v, want PATH_REFRESH_CONFLICT plan_used", code, details)
	}
}
