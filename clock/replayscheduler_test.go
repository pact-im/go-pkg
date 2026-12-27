package clock_test

import (
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"go.pact.im/x/clock"
)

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
