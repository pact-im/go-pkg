package traces

import (
	"context"
	"errors"
	"testing"
	"time"
)

type seqIDs struct {
	trace byte
	span  byte
}

func (s *seqIDs) NewTraceID() (id TraceID) {
	s.trace++
	id[15] = s.trace
	return id
}

func (s *seqIDs) NewSpanID() (id SpanID) {
	s.span++
	id[7] = s.span
	return id
}

func TestNew(t *testing.T) {
	t.Run("nil handler panics", func(t *testing.T) {
		defer func() {
			if recover() == nil {
				t.Fatal("expected panic for nil handler")
			}
		}()
		New(nil)
	})

	t.Run("defaults", func(t *testing.T) {
		tr := New(DiscardHandler())
		if tr.Handler() != DiscardHandler() {
			t.Fatal("expected handler to be set")
		}
		if tr.now == nil || tr.ids == nil || tr.sampler == nil {
			t.Fatal("expected default now, ids, and sampler")
		}
	})
}

func TestTracer_With(t *testing.T) {
	base := New(DiscardHandler())

	if base.WithScope("") != base {
		t.Error("WithScope with same value should return receiver")
	}
	if base.WithAttrs() != base {
		t.Error("WithAttrs with no attrs should return receiver")
	}

	scoped := base.WithScope("svc")
	if scoped == base || scoped.WithScope("svc") != scoped {
		t.Error("WithScope copy/reuse invariant violated")
	}

	withAttr := base.WithAttrs(String("a", "1"))
	if len(base.attrs) != 0 || len(withAttr.attrs) != 1 {
		t.Error("WithAttrs mutated receiver")
	}

	// Nil restores defaults without panicking.
	restored := base.WithTime(nil).WithIDs(nil).WithSampler(nil)
	if restored.now == nil || restored.ids == nil || restored.sampler == nil {
		t.Error("nil With* should restore defaults")
	}
}

func TestTracer_StartAndSpan(t *testing.T) {
	var recs []Record
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	clock := func() time.Time {
		cur := now
		now = now.Add(time.Second)
		return cur
	}

	h := HandlerFunc(func(_ context.Context, r Record) error {
		recs = append(recs, r)
		return nil
	})
	tr := New(h).
		WithTime(clock).
		WithIDs(&seqIDs{}).
		WithScope("test/scope").
		WithAttrs(String("svc", "app"))

	ctx := t.Context()
	sp := tr.Start(ctx, SpanRef{}, SpanKindServer, "op", String("k", "v1"))
	if !sp.IsRecording() || !sp.Ref().IsValid() || !sp.Ref().Sampled {
		t.Fatalf("unexpected span ref: %+v", sp.Ref())
	}

	wantErr := errors.New("boom")
	customStart := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	sp.SetName("op-renamed")
	sp.SetStart(customStart)
	sp.SetAttrs(String("k", "v2"), Int("n", 7))
	sp.SetError(wantErr)
	sp.SetError(nil) // ignored
	sp.End(ctx)

	// Mutations and End after End are no-ops.
	sp.SetName("after-end")
	sp.SetAttrs(String("k", "v3"))
	sp.SetError(errors.New("after-end"))
	sp.End(ctx)

	if len(recs) != 1 {
		t.Fatalf("got %d records, want 1", len(recs))
	}
	r := recs[0]
	if r.Name != "op-renamed" || r.Kind != SpanKindServer || r.Scope != "test/scope" {
		t.Fatalf("unexpected record: %+v", r)
	}
	if !r.Start.Equal(customStart) {
		t.Fatalf("start = %v, want %v", r.Start, customStart)
	}
	if !errors.Is(r.Err, wantErr) {
		t.Fatalf("err = %v, want %v", r.Err, wantErr)
	}
	if len(r.Attrs) != 3 || r.Attrs[0].Key != "svc" || r.Attrs[1].Key != "k" || r.Attrs[2].Key != "n" {
		t.Fatalf("attrs = %+v", r.Attrs)
	}
}

func TestEndError(t *testing.T) {
	wantErr := errors.New("db down")
	tests := []struct {
		name    string
		retErr  error
		wantErr error
	}{
		{
			name:    "nil error",
			retErr:  nil,
			wantErr: nil,
		},
		{
			name:    "non-nil error",
			retErr:  wantErr,
			wantErr: wantErr,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got Record
			tr := New(HandlerFunc(func(_ context.Context, r Record) error {
				got = r
				return nil
			}))
			run := func(ctx context.Context) (err error) {
				sp := tr.Start(ctx, SpanRef{}, SpanKindInternal, "op")
				defer EndError(ctx, sp, &err)
				return tt.retErr
			}
			_ = run(t.Context())
			if !errors.Is(got.Err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", got.Err, tt.wantErr)
			}
		})
	}
}

func TestSampler(t *testing.T) {
	sampledParent := SpanRef{TraceID: TraceID{1}, SpanID: SpanID{1}, Sampled: true}
	unsampledParent := SpanRef{TraceID: TraceID{1}, SpanID: SpanID{1}, Sampled: false}

	tests := []struct {
		name    string
		sampler Sampler
		parent  SpanRef
		want    bool
	}{
		{
			name:    "AlwaysSample",
			sampler: AlwaysSample,
			want:    true,
		},
		{
			name:    "NeverSample",
			sampler: NeverSample,
			want:    false,
		},
		{
			name:    "ParentBased follows sampled parent",
			sampler: ParentBased(NeverSample),
			parent:  sampledParent,
			want:    true,
		},
		{
			name:    "ParentBased follows unsampled parent",
			sampler: ParentBased(AlwaysSample),
			parent:  unsampledParent,
			want:    false,
		},
		{
			name:    "ParentBased delegates root to AlwaysSample",
			sampler: ParentBased(AlwaysSample),
			want:    true,
		},
		{
			name:    "ParentBased delegates root to NeverSample",
			sampler: ParentBased(NeverSample),
			want:    false,
		},
		{
			name:    "Ratio 0 never samples",
			sampler: Ratio(0),
			want:    false,
		},
		{
			name:    "Ratio 1 always samples",
			sampler: Ratio(1),
			want:    true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.sampler(t.Context(), SamplingParams{
				Parent:  tt.parent,
				TraceID: TraceID{15: 1},
			})
			if got != tt.want {
				t.Fatalf("got %v, want %v", got, tt.want)
			}
		})
	}
}

func TestDiscardAndUnsampledPropagation(t *testing.T) {
	ref := SpanRef{TraceID: TraceID{1}, SpanID: SpanID{1}, Sampled: true}

	t.Run("DiscardHandler preserves parent ref", func(t *testing.T) {
		dsp := New(DiscardHandler()).Start(t.Context(), ref, SpanKindInternal, "off")
		if dsp.IsRecording() || dsp.Ref() != ref {
			t.Fatalf("discard span = %+v", dsp)
		}
	})

	t.Run("NeverSample allocates fresh unsampled SpanID", func(t *testing.T) {
		tr := New(HandlerFunc(func(context.Context, Record) error { return nil }))
		unsampled := tr.WithSampler(NeverSample).
			Start(t.Context(), ref, SpanKindInternal, "drop")
		if unsampled.IsRecording() ||
			unsampled.Ref().Sampled ||
			unsampled.Ref().TraceID != ref.TraceID ||
			unsampled.Ref().SpanID == ref.SpanID {
			t.Fatalf("unsampled = %+v", unsampled.Ref())
		}
	})
}
