package traces

import (
	"context"
	"encoding/binary"
	"errors"
	"math"
	"sync"
	"testing"
	"time"

	"go.pact.im/x/traces/internal/spanctx"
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
		var got Record
		live := New(HandlerFunc(func(_ context.Context, r Record) error {
			got = r
			return nil
		}))
		sp := live.Start(t.Context(), SpanRef{}, SpanKindInternal, "op")
		sp.End(t.Context())
		if !got.Ref.IsValid() || !got.Ref.Sampled || got.Start.IsZero() || got.End.IsZero() {
			t.Fatalf("default tracer record missing IDs, sampled flag, or timestamps: %+v", got)
		}
	})
}

func TestTracer_With(t *testing.T) {
	var recs []Record
	base := New(HandlerFunc(func(_ context.Context, r Record) error {
		recs = append(recs, r)
		return nil
	}))

	if base.WithScope(Scope{}) != base {
		t.Error("WithScope with same value should return receiver")
	}
	if base.WithAttrs() != base {
		t.Error("WithAttrs with no attrs should return receiver")
	}

	svcScope := Scope{Name: "svc", Version: "1.0.0", SchemaURL: "https://example.com/schema"}
	scoped := base.WithScope(svcScope)
	if scoped == base || scoped.WithScope(svcScope) != scoped {
		t.Error("WithScope copy/reuse invariant violated")
	}

	withAttr := base.WithAttrs(String("a", "1"))
	base.Start(t.Context(), SpanRef{}, SpanKindInternal, "base").End(t.Context())
	withAttr.Start(t.Context(), SpanRef{}, SpanKindInternal, "withAttr").End(t.Context())
	if len(recs[0].Attrs) != 0 || len(recs[1].Attrs) != 1 || recs[1].Attrs[0] != String("a", "1") {
		t.Fatalf("WithAttrs mutated receiver or lost attr: base=%+v child=%+v", recs[0].Attrs, recs[1].Attrs)
	}

	// WithAttrs deduplicates keys on the tracer (last wins).
	dedup := base.WithAttrs(String("a", "1"), String("b", "2"), String("a", "3"))
	dedup.Start(t.Context(), SpanRef{}, SpanKindInternal, "dedup").End(t.Context())
	gotAttrs := recs[2].Attrs
	if len(gotAttrs) != 2 || gotAttrs[0] != String("a", "3") || gotAttrs[1] != String("b", "2") {
		t.Fatalf("WithAttrs dedup = %+v", gotAttrs)
	}

	// Nil restores defaults (clock, random IDs, default sampler).
	fixedTime := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	restored := base.
		WithTime(func() time.Time { return fixedTime }).
		WithIDs(&seqIDs{}).
		WithSampler(NeverSample()).
		WithTime(nil).
		WithIDs(nil).
		WithIDs(RandomIDs(nil)).
		WithSampler(nil)
	sp := restored.Start(t.Context(), SpanRef{}, SpanKindInternal, "restored")
	sp.End(t.Context())
	r := recs[3]
	if !r.Ref.IsValid() || !r.Ref.Sampled || r.Start.Equal(fixedTime) {
		t.Fatalf("nil With* did not restore defaults: %+v", r)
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
	wantScope := Scope{Name: "test/scope", Version: "0.1.0", SchemaURL: "https://example.com/1"}
	tr := New(h).
		WithTime(clock).
		WithIDs(&seqIDs{}).
		WithScope(wantScope).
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
	sp.SetStart(time.Time{}) // zero time ignored
	sp.SetAttrs(String("k", "v2"), Int("n", 7))
	sp.SetError(wantErr)
	sp.SetError(nil) // ignored
	sp.End(ctx)

	// Mutations and End after End are no-ops.
	sp.SetName("after-end")
	sp.SetStart(now)
	sp.SetAttrs(String("k", "v3"))
	sp.SetError(errors.New("after-end"))
	sp.End(ctx)

	if len(recs) != 1 {
		t.Fatalf("got %d records, want 1", len(recs))
	}
	r := recs[0]
	if r.Name != "op-renamed" || r.Kind != SpanKindServer || r.Scope != wantScope {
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
			sampler: AlwaysSample(),
			want:    true,
		},
		{
			name:    "NeverSample",
			sampler: NeverSample(),
			want:    false,
		},
		{
			name:    "ParentBased nil defaults to AlwaysSample",
			sampler: ParentBased(nil),
			want:    true,
		},
		{
			name:    "ParentBased follows sampled parent",
			sampler: ParentBased(NeverSample()),
			parent:  sampledParent,
			want:    true,
		},
		{
			name:    "ParentBased follows unsampled parent",
			sampler: ParentBased(AlwaysSample()),
			parent:  unsampledParent,
			want:    false,
		},
		{
			name:    "ParentBased delegates root to AlwaysSample",
			sampler: ParentBased(AlwaysSample()),
			want:    true,
		},
		{
			name:    "ParentBased delegates root to NeverSample",
			sampler: ParentBased(NeverSample()),
			want:    false,
		},
		{
			name:    "Ratio 0 never samples",
			sampler: Ratio(0),
			want:    false,
		},
		{
			name:    "Ratio NaN never samples",
			sampler: Ratio(math.NaN()),
			want:    false,
		},
		{
			name:    "Ratio 1 always samples",
			sampler: Ratio(1),
			want:    true,
		},
		{
			name:    "Ratio 0.5 samples low trace ID",
			sampler: Ratio(0.5),
			want:    true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.sampler.ShouldSample(t.Context(), SamplingParams{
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

	t.Run("DiscardHandler preserves valid parent ref", func(t *testing.T) {
		dsp := New(DiscardHandler()).Start(t.Context(), ref, SpanKindInternal, "off")
		if dsp.IsRecording() || dsp.Ref() != ref {
			t.Fatalf("discard span = %+v", dsp)
		}
	})

	t.Run("DiscardHandler normalizes invalid non-zero parent to zero ref", func(t *testing.T) {
		invalid := SpanRef{Sampled: true, Remote: true}
		dsp := New(DiscardHandler()).Start(t.Context(), invalid, SpanKindInternal, "off")
		if dsp != noopSpan || dsp.Ref() != (SpanRef{}) {
			t.Fatalf("discard invalid parent span = %+v, want noopSpan", dsp)
		}
		dsp2 := New(DiscardHandler()).StartFunc(t.Context(), invalid, SpanKindInternal, nil)
		if dsp2 != noopSpan {
			t.Fatalf("StartFunc discard invalid parent span = %+v, want noopSpan", dsp2)
		}
	})

	t.Run("NeverSample allocates fresh unsampled SpanID", func(t *testing.T) {
		tr := New(HandlerFunc(func(context.Context, Record) error { return nil }))
		unsampled := tr.WithSampler(NeverSample()).
			Start(t.Context(), ref, SpanKindInternal, "drop")
		if unsampled.IsRecording() ||
			unsampled.Ref().Sampled ||
			unsampled.Ref().TraceID != ref.TraceID ||
			unsampled.Ref().SpanID == ref.SpanID {
			t.Fatalf("unsampled = %+v", unsampled.Ref())
		}
	})

	t.Run("RandomIDs custom func skips zero IDs", func(t *testing.T) {
		vals := []uint64{0, 0, 1, 2, 0, 3}
		i := 0
		ids := RandomIDs(func() uint64 {
			v := vals[i]
			i++
			return v
		})
		tid := ids.NewTraceID()
		if !tid.IsValid() {
			t.Fatal("expected valid trace ID")
		}
		sid := ids.NewSpanID()
		if !sid.IsValid() {
			t.Fatal("expected valid span ID")
		}
		if i != len(vals) {
			t.Fatalf("consumed %d values, want %d", i, len(vals))
		}
	})

	t.Run("Start inherits TraceState and clears Remote", func(t *testing.T) {
		ts, err := ParseTraceState("congo=t61rcWkgMzE,rojo=00f067aa0ba902b7")
		if err != nil {
			t.Fatal(err)
		}
		parent := SpanRef{
			TraceID:    TraceID{1},
			SpanID:     SpanID{2},
			Sampled:    true,
			Remote:     true,
			TraceState: ts,
		}
		tr := New(HandlerFunc(func(context.Context, Record) error { return nil })).
			WithIDs(&seqIDs{})
		sp := tr.Start(t.Context(), parent, SpanKindServer, "child")
		if sp.Ref().Remote {
			t.Fatal("local child span should not be Remote")
		}
		if sp.Ref().TraceState != ts {
			t.Fatalf("TraceState = %q, want %q", sp.Ref().TraceState, ts)
		}
		sp.End(t.Context())

		root := tr.Start(t.Context(), SpanRef{}, SpanKindInternal, "root")
		if !root.Ref().TraceState.IsEmpty() || root.Ref().Remote {
			t.Fatalf("root span = %+v, want empty TraceState and Remote=false", root.Ref())
		}
		root.End(t.Context())
	})
}

func TestSpanInlineAttrsSpill(t *testing.T) {
	var got Record
	tr := New(HandlerFunc(func(_ context.Context, r Record) error {
		got = r
		return nil
	}))
	startAttrs := make([]Attr, inlineAttrsCap+2)
	for i := range startAttrs {
		startAttrs[i] = Int(string(rune('a'+i)), i)
	}
	sp := tr.Start(t.Context(), SpanRef{}, SpanKindInternal, "many", startAttrs...)
	sp.SetAttrs(Int("z", 99))
	sp.End(t.Context())

	if len(got.Attrs) != inlineAttrsCap+3 {
		t.Fatalf("len(Attrs) = %d, want %d", len(got.Attrs), inlineAttrsCap+3)
	}
}

func TestRefContext(t *testing.T) {
	t.Run("FromContext nil returns zero", func(t *testing.T) {
		var nilCtx context.Context
		if got := FromContext(nilCtx); got != (SpanRef{}) {
			t.Fatalf("FromContext(nil) = %+v, want zero", got)
		}
	})

	t.Run("NilParentPanics", func(t *testing.T) {
		defer func() {
			if recover() == nil {
				t.Fatal("NewContext(nil, ref) did not panic")
			}
		}()
		var nilCtx context.Context
		_ = NewContext(nilCtx, SpanRef{})
	})

	t.Run("WrappedContextAndCancel", func(t *testing.T) {
		type otherKey struct{}
		ref := SpanRef{
			TraceID: TraceID{1},
			SpanID:  SpanID{2},
			Sampled: true,
		}
		base, cancel := context.WithCancelCause(context.WithValue(t.Context(), otherKey{}, "v"))
		defer cancel(nil)

		ctx := NewContext(base, ref)
		if got := FromContext(ctx); got != ref {
			t.Fatalf("FromContext(direct) = %+v, want %+v", got, ref)
		}
		if got := ctx.Value(otherKey{}); got != "v" {
			t.Fatalf("Value(otherKey) = %v, want v", got)
		}

		// Wrap refContext with another WithValue and WithCancel to verify
		// lookup through arbitrary layers and cancellation propagation.
		type innerKey struct{}
		wrapped := context.WithValue(ctx, innerKey{}, 123)
		child, childCancel := context.WithCancel(wrapped)
		defer childCancel()
		if got := FromContext(child); got != ref {
			t.Fatalf("FromContext(wrapped) = %+v, want %+v", got, ref)
		}
		cancel(errors.New("boom"))
		<-child.Done()
		if got := context.Cause(child); got == nil || got.Error() != "boom" {
			t.Fatalf("Cause(child) = %v, want boom", got)
		}
	})
}

func TestSamplerAndStartFunc(t *testing.T) {
	sampledParent := SpanRef{TraceID: TraceID{1}, SpanID: SpanID{2}, Sampled: true}
	unsampledParent := SpanRef{TraceID: TraceID{1}, SpanID: SpanID{2}, Sampled: false}

	// Verify ParentBased unwraps nested ParentBased.
	if pb := ParentBased(ParentBased(AlwaysSample())); pb != ParentBased(AlwaysSample()) {
		t.Fatalf("nested ParentBased not flattened: %#v", pb)
	}

	// Verify ParentBased(NeverSample()) follows sampled parents and drops roots.
	tr := New(HandlerFunc(func(context.Context, Record) error { return nil })).
		WithSampler(ParentBased(NeverSample()))
	if sp := tr.Start(t.Context(), SpanRef{}, SpanKindInternal, "root"); sp.IsRecording() {
		t.Fatal("ParentBased(NeverSample()) root should not record")
	}
	if sp := tr.Start(t.Context(), sampledParent, SpanKindInternal, "child"); !sp.IsRecording() {
		t.Fatal("ParentBased(NeverSample()) sampled parent child should record")
	}
	if sp := tr.Start(t.Context(), unsampledParent, SpanKindInternal, "child"); sp.IsRecording() {
		t.Fatal("ParentBased(NeverSample()) unsampled parent child should not record")
	}

	// Verify Ratio and ParentBased(Ratio) with deterministic IDs covering both
	// sampled and unsampled root paths, including StartFunc skipping init.
	var seq uint64
	trRatio := New(HandlerFunc(func(context.Context, Record) error { return nil })).
		WithSampler(ParentBased(Ratio(0.5))).
		WithIDs(RandomIDs(func() uint64 {
			seq++
			switch seq {
			case 1, 2: // TraceID: low 56 bits == 0 < 0.5 -> sampled
				if seq == 1 {
					return 1
				}
				return 0
			case 3: // SpanID
				return 1
			case 4, 5: // TraceID: high low-56-bits (0xff... >= 0.5 -> unsampled)
				return ^uint64(0)
			default:
				return 1
			}
		}))
	if sp := trRatio.Start(t.Context(), sampledParent, SpanKindInternal, "sampled-parent", String("k", "v")); !sp.IsRecording() {
		t.Fatal("ParentBased(Ratio) with sampled parent should record")
	}
	if sp := trRatio.Start(t.Context(), unsampledParent, SpanKindInternal, "unsampled-parent", String("k", "v")); sp.IsRecording() {
		t.Fatal("ParentBased(Ratio) with unsampled parent should not record")
	}
	seq = 0
	if sp := trRatio.Start(t.Context(), SpanRef{}, SpanKindInternal, "root-sampled", String("k", "v")); !sp.IsRecording() {
		t.Fatal("ParentBased(Ratio) low trace ID should record")
	}
	if sp := trRatio.Start(t.Context(), SpanRef{}, SpanKindInternal, "root-unsampled", String("k", "v")); sp.IsRecording() {
		t.Fatal("ParentBased(Ratio) high trace ID should not record")
	}

	t.Run("StartFunc skips init when unsampled", func(t *testing.T) {
		initCalled := false
		initFn := func(s *SpanInit) {
			initCalled = true
			s.SetName("should-not-run")
		}
		if sp := New(DiscardHandler()).StartFunc(t.Context(), SpanRef{}, SpanKindInternal, initFn); sp.IsRecording() {
			t.Fatal("DiscardHandler StartFunc should not record")
		}
		if sp := New(DiscardHandler()).StartFunc(t.Context(), sampledParent, SpanKindInternal, initFn); sp.Ref() != sampledParent {
			t.Fatalf("DiscardHandler StartFunc ref = %+v, want %+v", sp.Ref(), sampledParent)
		}
		if sp := tr.WithSampler(NeverSample()).StartFunc(t.Context(), SpanRef{}, SpanKindInternal, initFn); sp.IsRecording() {
			t.Fatal("NeverSample StartFunc should not record")
		}
		if sp := trRatio.StartFunc(t.Context(), unsampledParent, SpanKindInternal, initFn); sp.IsRecording() {
			t.Fatal("unsampled parent StartFunc should not record")
		}
		seq = 3 // next IDs (4, 5, 6) produce unsampled root TraceID
		if sp := trRatio.StartFunc(t.Context(), SpanRef{}, SpanKindInternal, initFn); sp.IsRecording() {
			t.Fatal("unsampled Ratio root StartFunc should not record")
		}
		if initCalled {
			t.Fatal("StartFunc called init on unsampled/discarded span")
		}
	})

	t.Run("StartFunc sampled sets name, start, attrs and invalidates SpanInit", func(t *testing.T) {
		var got Record
		trRec := New(HandlerFunc(func(_ context.Context, r Record) error {
			got = r
			return nil
		})).WithAttrs(String("base", "1"))
		customStart := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)
		var retained *SpanInit
		sp := trRec.StartFunc(t.Context(), SpanRef{}, SpanKindClient, func(s *SpanInit) {
			retained = s
			s.SetName("db.query")
			s.SetStart(customStart)
			s.SetAttrs(String("base", "override"), Int("n", 42))
		})

		// Methods on nil, zero, or retained post-return SpanInit are safe no-ops.
		var nilInit *SpanInit
		nilInit.SetName("x")
		nilInit.SetStart(time.Now())
		nilInit.SetAttrs(String("x", "1"))
		var zeroInit SpanInit
		zeroInit.SetName("x")
		zeroInit.SetStart(time.Now())
		zeroInit.SetAttrs(String("x", "1"))
		retained.SetName("mutated-after-return")
		retained.SetStart(time.Now())
		retained.SetAttrs(String("mutated", "yes"))

		sp.End(t.Context())
		if got.Name != "db.query" || !got.Start.Equal(customStart) {
			t.Fatalf("got record name=%q start=%v", got.Name, got.Start)
		}
		if len(got.Attrs) != 2 || got.Attrs[0] != String("base", "override") || got.Attrs[1] != Int("n", 42) {
			t.Fatalf("attrs = %+v", got.Attrs)
		}
	})

	t.Run("StartFunc custom sampler receives deduplicated init name and attrs", func(t *testing.T) {
		var gotRec Record
		var sawName string
		var sawAttrs []Attr
		allow := true
		trCustom := New(HandlerFunc(func(_ context.Context, r Record) error {
			gotRec = r
			return nil
		})).WithAttrs(String("base", "1")).WithSampler(SamplerFunc(func(_ context.Context, p SamplingParams) bool {
			sawName = p.Name
			sawAttrs = append([]Attr(nil), p.Attrs...)
			if len(p.Attrs) > 1 {
				p.Attrs[1] = String("k", "mutated")
			}
			return allow
		}))

		sp := trCustom.StartFunc(t.Context(), SpanRef{}, SpanKindInternal, func(s *SpanInit) {
			s.SetName("custom-op")
			s.SetAttrs(String("base", "override"), String("k", "orig"))
		})
		sp.End(t.Context())
		if sawName != "custom-op" || len(sawAttrs) != 2 || sawAttrs[0] != String("base", "override") {
			t.Fatalf("sampler saw name=%q attrs=%+v", sawName, sawAttrs)
		}
		if gotRec.Name != "custom-op" || len(gotRec.Attrs) != 2 || gotRec.Attrs[1] != String("k", "orig") {
			t.Fatalf("record mutated or missing attrs: %+v", gotRec)
		}

		// Spill (> inlineAttrsCap) with custom sampler.
		spSpill := trCustom.StartFunc(t.Context(), SpanRef{}, SpanKindInternal, func(s *SpanInit) {
			s.SetName("spill")
			for i := range inlineAttrsCap + 2 {
				s.SetAttrs(Int(string(rune('a'+i)), i))
			}
		})
		spSpill.End(t.Context())
		if len(gotRec.Attrs) != inlineAttrsCap+3 {
			t.Fatalf("spill attrs len = %d, want %d", len(gotRec.Attrs), inlineAttrsCap+3)
		}

		// Custom sampler rejects.
		allow = false
		spDrop := trCustom.StartFunc(t.Context(), SpanRef{}, SpanKindInternal, func(s *SpanInit) {
			s.SetName("dropped")
		})
		if spDrop.IsRecording() {
			t.Fatal("expected dropped span from custom sampler")
		}

		// ParentBased(custom) fast-paths valid parent without invoking custom sampler.
		called := false
		trPBCustom := New(HandlerFunc(func(context.Context, Record) error { return nil })).
			WithSampler(ParentBased(SamplerFunc(func(context.Context, SamplingParams) bool {
				called = true
				return true
			})))
		if sp := trPBCustom.StartFunc(t.Context(), unsampledParent, SpanKindInternal, nil); sp.IsRecording() {
			t.Fatal("ParentBased(custom) unsampled parent should not record")
		}
		if called {
			t.Fatal("ParentBased(custom) should not invoke root sampler when parent is valid")
		}
	})

	t.Run("Start custom sampler sees deduplicated attrs and does not mutate caller slice", func(t *testing.T) {
		callerAttrs := []Attr{String("base", "override"), String("k", "orig")}
		var gotRec Record
		var sawAttrs []Attr
		trCustom := New(HandlerFunc(func(_ context.Context, r Record) error {
			gotRec = r
			return nil
		})).
			WithAttrs(String("base", "1")).
			WithSampler(SamplerFunc(func(_ context.Context, p SamplingParams) bool {
				sawAttrs = append([]Attr(nil), p.Attrs...)
				p.Attrs[1] = String("k", "mutated")
				return true
			}))
		sp := trCustom.Start(t.Context(), SpanRef{}, SpanKindInternal, "custom", callerAttrs...)
		sp.End(t.Context())
		if len(sawAttrs) != 2 || sawAttrs[0] != String("base", "override") || sawAttrs[1] != String("k", "orig") {
			t.Fatalf("Start custom sampler saw %+v, want deduplicated [base=override k=orig]", sawAttrs)
		}
		if callerAttrs[1] != String("k", "orig") {
			t.Fatalf("callerAttrs mutated: %+v", callerAttrs)
		}
		if len(gotRec.Attrs) != 2 || gotRec.Attrs[1] != String("k", "orig") {
			t.Fatalf("gotRec.Attrs = %+v", gotRec.Attrs)
		}
	})

	t.Run("invalid non-zero parent normalized to zero in Record and SamplingParams", func(t *testing.T) {
		invalid := SpanRef{SpanID: SpanID{7: 9}, Sampled: true, Remote: true}
		var recs []Record
		var sawParams []SamplingParams
		tr := New(HandlerFunc(func(_ context.Context, r Record) error {
			recs = append(recs, r)
			return nil
		}))

		tr.Start(t.Context(), invalid, SpanKindInternal, "start").End(t.Context())
		tr.StartFunc(t.Context(), invalid, SpanKindInternal, func(s *SpanInit) {
			s.SetName("startfunc")
		}).End(t.Context())

		trCustom := tr.WithSampler(SamplerFunc(func(_ context.Context, p SamplingParams) bool {
			sawParams = append(sawParams, p)
			return true
		}))
		trCustom.Start(t.Context(), invalid, SpanKindInternal, "custom-start").End(t.Context())
		trCustom.StartFunc(t.Context(), invalid, SpanKindInternal, func(s *SpanInit) {
			s.SetName("custom-startfunc")
		}).End(t.Context())

		for i, r := range recs {
			if r.Parent != (SpanRef{}) {
				t.Errorf("recs[%d].Parent = %+v, want zero", i, r.Parent)
			}
		}
		for i, p := range sawParams {
			if p.Parent != (SpanRef{}) {
				t.Errorf("sawParams[%d].Parent = %+v, want zero", i, p.Parent)
			}
		}
	})

	t.Run("unsampled child span passes through unsampled parent unchanged without generating IDs", func(t *testing.T) {
		ids := &seqIDs{}
		ts, _ := ParseTraceState("k=v")
		unsampledParent := SpanRef{
			TraceID:    TraceID{15: 7},
			SpanID:     SpanID{7: 8},
			Sampled:    false,
			Remote:     true,
			TraceState: ts,
		}

		tr := New(HandlerFunc(func(context.Context, Record) error { return nil })).
			WithIDs(ids)

		sp1 := tr.Start(t.Context(), unsampledParent, SpanKindClient, "child")
		sp2 := tr.StartFunc(t.Context(), unsampledParent, SpanKindClient, func(*SpanInit) {
			t.Fatal("StartFunc init should not be called for unsampled built-in parent")
		})
		if sp1.IsRecording() || sp1.Ref() != unsampledParent {
			t.Fatalf("Start unsampled child = %+v, want %+v", sp1.Ref(), unsampledParent)
		}
		if sp2.IsRecording() || sp2.Ref() != unsampledParent {
			t.Fatalf("StartFunc unsampled child = %+v, want %+v", sp2.Ref(), unsampledParent)
		}
		if ids.trace != 0 || ids.span != 0 {
			t.Fatalf("IDSource called on unsampled child pass-through: trace=%d span=%d", ids.trace, ids.span)
		}

		// Custom sampler rejecting an already-unsampled parent also passes parent through
		// without invoking the ID source.
		trCustom := tr.WithSampler(SamplerFunc(func(context.Context, SamplingParams) bool { return false }))
		sp3 := trCustom.Start(t.Context(), unsampledParent, SpanKindClient, "custom-drop")
		sp4 := trCustom.StartFunc(t.Context(), unsampledParent, SpanKindClient, nil)
		if sp3.Ref() != unsampledParent || sp4.Ref() != unsampledParent {
			t.Fatalf("custom unsampled drop refs = (%+v, %+v), want %+v", sp3.Ref(), sp4.Ref(), unsampledParent)
		}
		if ids.trace != 0 || ids.span != 0 {
			t.Fatalf("IDSource called on custom unsampled drop: trace=%d span=%d", ids.trace, ids.span)
		}

		// Custom sampler accepting an unsampled parent generates a fresh SpanID.
		trAccept := tr.WithSampler(SamplerFunc(func(context.Context, SamplingParams) bool { return true }))
		sp5 := trAccept.Start(t.Context(), unsampledParent, SpanKindClient, "custom-accept")
		sp6 := trAccept.StartFunc(t.Context(), unsampledParent, SpanKindClient, nil)
		if !sp5.IsRecording() || !sp5.Ref().SpanID.IsValid() || sp5.Ref().SpanID == unsampledParent.SpanID {
			t.Fatalf("custom Start accept ref = %+v", sp5.Ref())
		}
		if !sp6.IsRecording() || !sp6.Ref().SpanID.IsValid() || sp6.Ref().SpanID == unsampledParent.SpanID {
			t.Fatalf("custom StartFunc accept ref = %+v", sp6.Ref())
		}
		if ids.trace != 0 || ids.span != 2 {
			t.Fatalf("IDSource counts = (trace=%d, span=%d), want (0, 2)", ids.trace, ids.span)
		}
		sp5.End(t.Context())
		sp6.End(t.Context())
	})

	t.Run("custom sampler rejecting root and sampled parent mints unsampled SpanID", func(t *testing.T) {
		ids := &seqIDs{}
		trReject := New(HandlerFunc(func(context.Context, Record) error {
			t.Fatal("rejected span should not be handled")
			return nil
		})).WithIDs(ids).WithSampler(SamplerFunc(func(context.Context, SamplingParams) bool { return false }))

		spRoot := trReject.Start(t.Context(), SpanRef{}, SpanKindServer, "root-drop")
		if spRoot.IsRecording() || !spRoot.Ref().IsValid() || spRoot.Ref().Sampled {
			t.Fatalf("root drop ref = %+v", spRoot.Ref())
		}
		sampledParent := SpanRef{TraceID: TraceID{15: 9}, SpanID: SpanID{7: 9}, Sampled: true}
		spChild := trReject.Start(t.Context(), sampledParent, SpanKindClient, "child-drop")
		if spChild.IsRecording() || spChild.Ref().TraceID != sampledParent.TraceID || spChild.Ref().SpanID == sampledParent.SpanID || spChild.Ref().Sampled {
			t.Fatalf("sampled parent drop ref = %+v", spChild.Ref())
		}
	})

	t.Run("DiscardHandler Handle and default RandomIDs direct contracts", func(t *testing.T) {
		if err := DiscardHandler().Handle(t.Context(), Record{}); err != nil {
			t.Fatalf("DiscardHandler.Handle = %v, want nil", err)
		}
		src := RandomIDs(nil)
		tid1, tid2 := src.NewTraceID(), src.NewTraceID()
		sid1, sid2 := src.NewSpanID(), src.NewSpanID()
		if !tid1.IsValid() || !tid2.IsValid() || tid1 == tid2 || len(tid1.String()) != 32 {
			t.Fatalf("default RandomIDs TraceIDs = (%v, %v)", tid1, tid2)
		}
		if !sid1.IsValid() || !sid2.IsValid() || sid1 == sid2 || len(sid1.String()) != 16 {
			t.Fatalf("default RandomIDs SpanIDs = (%v, %v)", sid1, sid2)
		}

		// Custom RandomIDs skips zero draws.
		vals := []uint64{0, 0, 1, 2, 0, 3}
		i := 0
		custom := RandomIDs(func() uint64 {
			v := vals[i]
			i++
			return v
		})
		if !custom.NewTraceID().IsValid() || !custom.NewSpanID().IsValid() {
			t.Fatal("custom RandomIDs failed to skip zero values")
		}
	})

	t.Run("WithAttrs plus Start attrs spilling inlineAttrsCap", func(t *testing.T) {
		var got Record
		tr := New(HandlerFunc(func(_ context.Context, r Record) error {
			got = r
			return nil
		})).WithAttrs(
			String("t0", "0"), String("t1", "1"), String("t2", "2"),
			String("t3", "3"), String("t4", "4"), String("t5", "5"),
			String("t6", "6"), String("t7", "7"),
		)
		sp := tr.Start(t.Context(), SpanRef{}, SpanKindInternal, "spill",
			String("s0", "0"), String("s1", "1"), String("s2", "2"),
			String("s3", "3"), String("s4", "4"), String("s5", "5"),
		)
		sp.SetAttrs() // empty no-op on recording span
		sp.End(t.Context())
		if len(got.Attrs) != 14 {
			t.Fatalf("len(Attrs) = %d, want 14", len(got.Attrs))
		}
	})

	t.Run("non-recording span mutators and FromContext lookup variants", func(t *testing.T) {
		tr := New(DiscardHandler())
		sp := tr.Start(t.Context(), SpanRef{}, SpanKindInternal, "noop")
		sp.SetName("ignored")
		sp.SetStart(time.Unix(1, 0))
		sp.SetAttrs(String("k", "v"))
		sp.SetError(errors.New("ignored"))
		err := errors.New("ignored")
		EndError(t.Context(), sp, &err)

		if ref := FromContext(t.Context()); ref != (SpanRef{}) {
			t.Fatalf("FromContext(Background) = %+v, want zero", ref)
		}

		recTr := New(HandlerFunc(func(context.Context, Record) error { return nil }))
		recSp := recTr.Start(t.Context(), SpanRef{}, SpanKindServer, "s")
		type spanKey struct{}
		ctxSpan := spanctx.WithSpan(t.Context(), spanKey{}, recSp)
		if got := FromContext(ctxSpan); got != recSp.Ref() {
			t.Fatalf("FromContext(WithSpan) = %+v, want %+v", got, recSp.Ref())
		}
		ctxEmbed, _ := spanctx.WithEmbeddedSpan[int](t.Context(), recSp)
		if got := FromContext(ctxEmbed); got != recSp.Ref() {
			t.Fatalf("FromContext(WithEmbeddedSpan) = %+v, want %+v", got, recSp.Ref())
		}
		if got := FromContext(spanctx.WithSpan(t.Context(), spanKey{}, (*Span)(nil))); got != (SpanRef{}) {
			t.Fatalf("FromContext(typed nil *Span) = %+v, want zero", got)
		}
		if got := FromContext(spanctx.WithSpan(t.Context(), spanKey{}, (*SpanRef)(nil))); got != (SpanRef{}) {
			t.Fatalf("FromContext(typed nil *SpanRef) = %+v, want zero", got)
		}
		recSp.End(t.Context())
	})

	t.Run("Ratio boundary and non-finite inputs", func(t *testing.T) {
		var low, high TraceID
		binary.BigEndian.PutUint64(low[8:], (1<<55)-1)
		binary.BigEndian.PutUint64(high[8:], 1<<55)
		half := Ratio(0.5)
		if !half.ShouldSample(t.Context(), SamplingParams{TraceID: low}) {
			t.Fatal("Ratio(0.5) should sample 1<<55 - 1")
		}
		if half.ShouldSample(t.Context(), SamplingParams{TraceID: high}) {
			t.Fatal("Ratio(0.5) should not sample 1<<55")
		}
		if Ratio(-0.5).ShouldSample(t.Context(), SamplingParams{TraceID: low}) {
			t.Fatal("Ratio(-0.5) should never sample")
		}
		if !Ratio(1.5).ShouldSample(t.Context(), SamplingParams{TraceID: high}) {
			t.Fatal("Ratio(1.5) should always sample")
		}
		if Ratio(math.Inf(-1)).ShouldSample(t.Context(), SamplingParams{TraceID: low}) {
			t.Fatal("Ratio(-Inf) should never sample")
		}
		if !Ratio(math.Inf(1)).ShouldSample(t.Context(), SamplingParams{TraceID: high}) {
			t.Fatal("Ratio(+Inf) should always sample")
		}
	})

	t.Run("concurrent Span mutations and End", func(t *testing.T) {
		var count int
		tr := New(HandlerFunc(func(context.Context, Record) error {
			count++
			return nil
		}))
		sp := tr.Start(t.Context(), SpanRef{}, SpanKindInternal, "conc")

		// Phase 1: concurrent mutations strictly before End (deterministic counts).
		const workers = 4
		var wg sync.WaitGroup
		for range workers {
			wg.Go(func() {
				sp.SetName("updated")
				sp.SetStart(time.Unix(10, 0))
				sp.SetAttrs(String("k", "v"))
				sp.SetError(errors.New("boom"))
			})
		}
		wg.Wait()

		// Phase 2: concurrent End calls (always exactly 1 winner, workers-1 no-ops).
		for range workers {
			wg.Go(func() {
				sp.End(t.Context())
			})
		}
		wg.Wait()

		if count != 1 {
			t.Fatalf("Handler called %d times, want 1", count)
		}
	})
}
