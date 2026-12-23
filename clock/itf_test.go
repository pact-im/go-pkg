package clock_test

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"go.pact.im/x/clock"
)

// Minimal Quint ITF JSON decoders using encoding/json/v2 shared across the
// model replay tests.

type itfInt int64

func (n *itfInt) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	var raw struct {
		BigInt string `json:"#bigint"`
	}
	if err := json.UnmarshalDecode(dec, &raw); err != nil {
		return err
	}
	v, err := strconv.ParseInt(raw.BigInt, 10, 64)
	if err != nil {
		return err
	}
	*n = itfInt(v)
	return nil
}

type itfTag struct {
	Tag   string         `json:"tag"`
	Value jsontext.Value `json:"value"`
}

type itfOption[T any] struct {
	Value T
	Valid bool
}

func (o *itfOption[T]) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	var raw itfTag
	if err := json.UnmarshalDecode(dec, &raw); err != nil {
		return err
	}
	switch raw.Tag {
	case "None":
		*o = itfOption[T]{}
		return nil
	case "Some":
		var v T
		if err := json.Unmarshal(raw.Value, &v); err != nil {
			return err
		}
		*o = itfOption[T]{Value: v, Valid: true}
		return nil
	default:
		return fmt.Errorf("unexpected option tag %q", raw.Tag)
	}
}

func (o itfOption[T]) must(t *testing.T) T {
	t.Helper()
	if !o.Valid {
		t.Fatal("expected Some pick, got None")
	}
	return o.Value
}

type itfMap[K comparable, V any] map[K]V

func (m *itfMap[K, V]) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	var raw struct {
		Entries [][2]jsontext.Value `json:"#map"`
	}
	if err := json.UnmarshalDecode(dec, &raw); err != nil {
		return err
	}
	out := make(map[K]V, len(raw.Entries))
	for _, pair := range raw.Entries {
		var k K
		if err := json.Unmarshal(pair[0], &k); err != nil {
			return err
		}
		var v V
		if err := json.Unmarshal(pair[1], &v); err != nil {
			return err
		}
		out[k] = v
	}
	*m = out
	return nil
}

type itfTrace[S any] struct {
	name   string
	states []S
}

func loadITFTraces[S any](t *testing.T, pattern string) []itfTrace[S] {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join("testdata", pattern))
	if err != nil {
		t.Fatalf("glob %s: %v", pattern, err)
	}
	if len(paths) == 0 {
		t.Fatalf("no Quint traces matched testdata/%s", pattern)
	}
	traces := make([]itfTrace[S], 0, len(paths))
	for _, path := range paths {
		f, err := os.Open(path)
		if err != nil {
			t.Fatalf("open trace %s: %v", path, err)
		}
		var doc struct {
			States []S `json:"states"`
		}
		err = json.UnmarshalRead(f, &doc)
		_ = f.Close()
		if err != nil {
			t.Fatalf("unmarshal trace %s: %v", path, err)
		}
		traces = append(traces, itfTrace[S]{
			name:   filepath.Base(path),
			states: doc.States,
		})
	}
	return traces
}

func assertITFActionCoverage[S any](t *testing.T, traces []itfTrace[S], actionOf func(S) string, want []string) {
	t.Helper()
	seen := make(map[string]bool, len(want))
	for _, tr := range traces {
		for _, st := range tr.states {
			if act := actionOf(st); act != "" && act != "init" {
				seen[act] = true
			}
		}
	}
	wantSet := make(map[string]bool, len(want))
	var missing []string
	for _, act := range want {
		wantSet[act] = true
		if !seen[act] {
			missing = append(missing, act)
		}
	}
	var extra []string
	for act := range seen {
		if !wantSet[act] {
			extra = append(extra, act)
		}
	}
	slices.Sort(extra)
	if len(missing) > 0 || len(extra) > 0 {
		t.Fatalf("ITF action coverage mismatch: missing=%v extra=%v", missing, extra)
	}
}

type ownerKey struct {
	kind string
	id   int
}

// replayScheduler parks eventTimer/eventTicker goroutines at each Schedule and
// Event.Stop boundary so Quint --mbt traces drive exact interleavings under
// synctest.Test.
type replayScheduler struct {
	mu             sync.Mutex
	passthrough    bool
	draining       bool
	nextID         int
	events         map[int]*replayEvent
	pendingCB      map[int]func(time.Time)
	nextSchedOwner ownerKey
	nextStopOwner  ownerKey
	schedEntry     map[ownerKey]chan struct{}
	schedRet       map[ownerKey]chan struct{}
	stopGate       map[ownerKey]chan struct{}
}

type replayEvent struct {
	s     *replayScheduler
	id    int
	f     func(time.Time)
	mu    sync.Mutex
	state scriptedEventState
}

func newReplayScheduler() *replayScheduler {
	return &replayScheduler{
		passthrough: true,
		events:      make(map[int]*replayEvent),
		pendingCB:   make(map[int]func(time.Time)),
		schedEntry:  make(map[ownerKey]chan struct{}),
		schedRet:    make(map[ownerKey]chan struct{}),
		stopGate:    make(map[ownerKey]chan struct{}),
	}
}

func (s *replayScheduler) arm() {
	s.mu.Lock()
	s.passthrough = false
	s.nextID = 0
	s.events = make(map[int]*replayEvent)
	s.pendingCB = make(map[int]func(time.Time))
	s.mu.Unlock()
}

func (s *replayScheduler) drainAll() {
	s.mu.Lock()
	s.draining = true
	for _, m := range []map[ownerKey]chan struct{}{s.schedEntry, s.schedRet, s.stopGate} {
		for k, ch := range m {
			close(ch)
			delete(m, k)
		}
	}
	s.mu.Unlock()
}

func (s *replayScheduler) Schedule(_ time.Duration, f func(now time.Time)) clock.Event {
	s.mu.Lock()
	if s.passthrough || s.draining {
		ev := &replayEvent{s: s, f: f, state: evActive}
		s.mu.Unlock()
		return ev
	}
	owner := s.nextSchedOwner
	entryCh := make(chan struct{})
	s.schedEntry[owner] = entryCh
	s.mu.Unlock()

	<-entryCh

	s.mu.Lock()
	s.nextID++
	id := s.nextID
	ev := &replayEvent{s: s, id: id, f: f, state: evActive}
	s.events[id] = ev
	if s.draining {
		s.mu.Unlock()
		return ev
	}
	retCh := make(chan struct{})
	s.schedRet[owner] = retCh
	s.mu.Unlock()

	<-retCh
	return ev
}

func (e *replayEvent) Stop() bool {
	e.s.mu.Lock()
	park := !e.s.passthrough && !e.s.draining
	var gate chan struct{}
	if park {
		gate = make(chan struct{})
		e.s.stopGate[e.s.nextStopOwner] = gate
	}
	e.s.mu.Unlock()

	if park {
		<-gate
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	if e.state == evActive {
		e.state = evStopped
		return true
	}
	return false
}

func (e *replayEvent) Reset(time.Duration) bool { return false }

func (e *replayEvent) State() scriptedEventState {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.state
}

func (s *replayScheduler) releaseGate(t *testing.T, m map[ownerKey]chan struct{}, owner ownerKey, label string) {
	t.Helper()
	s.mu.Lock()
	ch, ok := m[owner]
	delete(m, owner)
	s.mu.Unlock()
	if !ok {
		t.Fatalf("no parked %s for %v", label, owner)
	}
	close(ch)
	synctest.Wait()
}

func (s *replayScheduler) releaseSchedRet(t *testing.T, owner ownerKey) {
	t.Helper()
	s.mu.Lock()
	s.nextStopOwner = owner
	s.mu.Unlock()
	s.releaseGate(t, s.schedRet, owner, "Schedule return")
}

func (s *replayScheduler) releaseStopGate(t *testing.T, owner ownerKey, nextSched *ownerKey) {
	t.Helper()
	if nextSched != nil {
		s.mu.Lock()
		s.nextSchedOwner = *nextSched
		s.mu.Unlock()
	}
	s.releaseGate(t, s.stopGate, owner, "Stop gate")
}

func (s *replayScheduler) expire(t *testing.T, eid int) {
	t.Helper()
	s.mu.Lock()
	ev := s.events[eid]
	s.mu.Unlock()
	if ev == nil {
		t.Fatalf("schedExpire: event %d does not exist", eid)
	}
	ev.mu.Lock()
	if ev.state != evActive {
		ev.mu.Unlock()
		t.Fatalf("schedExpire: event %d state=%v, want evActive", eid, ev.state)
	}
	ev.state = evFired
	cb := ev.f
	ev.mu.Unlock()

	s.mu.Lock()
	s.pendingCB[eid] = cb
	s.mu.Unlock()
}

func checkReplayEvents[E interface{ eventStateTag() string }](
	t *testing.T,
	step int,
	action string,
	s *replayScheduler,
	spec itfMap[itfInt, E],
) {
	t.Helper()
	for rawID, specEv := range spec {
		eid := int(rawID)
		s.mu.Lock()
		ev := s.events[eid]
		s.mu.Unlock()
		if ev == nil {
			t.Fatalf("step %d (%s): missing Go event %d", step, action, eid)
		}
		var want scriptedEventState
		switch tag := specEv.eventStateTag(); tag {
		case "EvActive":
			want = evActive
		case "EvStopped":
			want = evStopped
		case "EvFired":
			want = evFired
		default:
			t.Fatalf("unknown Quint EventState tag %q", tag)
		}
		if got := ev.State(); got != want {
			t.Fatalf("step %d (%s): event %d state=%v, want %v", step, action, eid, got, want)
		}
	}
}
