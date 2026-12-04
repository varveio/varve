// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"runtime/metrics"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestSampleRetained(t *testing.T) {
	if os.Getenv("PTMPL_STRESS") != "1" {
		t.Skip("forced GC probe: PTMPL_STRESS=1")
	}
	runtime.GC()
	read := func() int64 {
		a := []metrics.Sample{{Name: "/gc/heap/live:bytes"}}
		metrics.Read(a)
		return int64(a[0].Value.Uint64())
	}
	base := read()
	var peak atomic.Int64
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
				runtime.GC()
				n := read() - base
				if n > peak.Load() {
					peak.Store(n)
				}
				time.Sleep(2 * time.Millisecond)
			}
		}
	}()
	r, e := Compute(context.Background(), func(add func(string, int64) error) error {
		for i := range InferenceSampleK {
			key := fmt.Sprintf("year=2024/%c%c%c%c%s-%05d.bin", 'a'+i/(26*676), 'a'+i/676%26, 'a'+i/26%26, 'a'+i%26, strings.Repeat("x", 980), i)
			if os.Getenv("PTMPL_DIRECTORY_KEYS") == "1" {
				key = strings.TrimSuffix(key, ".bin") + "/x.bin"
			}
			if err := add(key, 1); err != nil {
				return err
			}
		}
		return nil
	})
	close(stop)
	<-done
	t.Logf("65536 long-key partition families, observed GC live high-water above baseline %d bytes", peak.Load())
	if e != nil || !r.Inference.Capped || r.Distinct != int(*r.Inference.SampleSize) || *r.Inference.SampleSize != InferenceSampleK || len(r.Top) != TemplateMaxRows || peak.Load() > int64(r.sampleBytes) {
		t.Fatal(e, r.Distinct, len(r.Top), peak.Load())
	}
}
