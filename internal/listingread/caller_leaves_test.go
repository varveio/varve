// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"testing"
)

// leavingIn is an admission (Options.Admit) that admits each read, but the
// first one made, once armed, from a function whose name holds frame: it
// ends that read's caller's context, as a client that leaves while its
// read waits, and fails the read with the context's cause, as a host's
// admission does. It counts the reads it is asked for after that.
type leavingIn struct {
	mu    sync.Mutex
	frame string
	leave context.CancelCauseFunc
	left  bool
	after int
}

// arm makes the first read from frame end its caller's context with leave.
func (hook *leavingIn) arm(frame string, leave context.CancelCauseFunc) {
	hook.mu.Lock()
	defer hook.mu.Unlock()
	hook.frame, hook.leave, hook.left, hook.after = frame, leave, false, 0
}

// disarm admits every read again, and reports whether the caller left and
// how many reads were asked for after it did.
func (hook *leavingIn) disarm() (bool, int) {
	hook.mu.Lock()
	defer hook.mu.Unlock()
	hook.frame, hook.leave = "", nil
	return hook.left, hook.after
}

func (hook *leavingIn) AdmitRead(ctx context.Context) (context.Context, func(), error) {
	hook.mu.Lock()
	defer hook.mu.Unlock()
	switch {
	case hook.left:
		hook.after++
		return ctx, func() {}, nil
	case hook.frame == "" || !calledFrom(hook.frame):
		return ctx, func() {}, nil
	}
	hook.left = true
	hook.leave(errGone)
	return nil, nil, context.Cause(ctx)
}

func (*leavingIn) AdmitWrite(context.Context) error { return nil }

// calledFrom reports whether a function whose name holds frame is among
// the callers.
func calledFrom(frame string) bool {
	pcs := make([]uintptr, 128)
	frames := runtime.CallersFrames(pcs[:runtime.Callers(2, pcs)])
	for {
		caller, more := frames.Next()
		if strings.Contains(caller.Function, frame) {
			return true
		}
		if !more {
			return false
		}
	}
}

// serveLeaving answers method on target with body through handler, with a
// request whose context hook ends at the first read from frame. It fails
// unless the caller left, and reports how many reads were asked for after.
func serveLeaving(t *testing.T, handler http.Handler, hook *leavingIn, frame, method, target, body string) int {
	t.Helper()
	ctx, leave := context.WithCancelCause(t.Context())
	defer leave(nil)
	hook.arm(frame, leave)
	request := httptest.NewRequestWithContext(ctx, method, target, strings.NewReader(body))
	if body != "" {
		request.Header.Set("Content-Type", "application/json")
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	left, after := hook.disarm()
	if !left {
		t.Fatalf("%s %s read nothing from %s: %d %s", method, target, frame, response.Code, response.Body)
	}
	return after
}

// encoded is answer as JSON, for a comparison.
func encoded(t *testing.T, answer map[string]any) string {
	t.Helper()
	content, err := json.Marshal(answer)
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}
