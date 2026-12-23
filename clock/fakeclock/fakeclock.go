package fakeclock

import (
	"math"
	"sync"
	"time"

	"go.pact.im/x/clock"
)

var _ interface {
	clock.Scheduler
	clock.NowScheduler
	clock.TimerScheduler
	clock.TickerScheduler
} = (*Clock)(nil)

// Clock is a deterministic, concurrency-safe [clock.Scheduler] with separate
// monotonic and wall-clock axes.
//
// Use [Clock.Clock] to obtain a [*clock.Clock] to pass to code under test. Use
// [Clock.Advance] and [Clock.Next] to advance time and fire scheduled events,
// timers, and tickers. Use [Clock.SetWall] and [Clock.AddWall] to simulate
// wall-clock jumps without affecting scheduled deadlines.
//
// The zero Clock starts at the zero wall time and is ready for use.
type Clock struct {
	mu    sync.Mutex
	mono  int64
	wall  time.Time
	items entryHeap
}

// Unix returns a clock set to the Unix epoch (1970-01-01 00:00:00 UTC).
func Unix() *Clock {
	return Time(time.Unix(0, 0).UTC())
}

// Go returns a clock set to the Go initial release date (2009-11-10 23:00:00
// UTC).
func Go() *Clock {
	return Time(time.Date(2009, time.November, 10, 23, 0, 0, 0, time.UTC))
}

// Y2038 returns a clock set to d after the Year 2038 boundary (2038-01-19
// 03:14:07 UTC).
func Y2038(d time.Duration) *Clock {
	return Time(time.Unix(math.MaxInt32, 0).UTC().Add(d))
}

// Time returns a clock whose wall time starts at now, stripping any host OS
// monotonic reading.
func Time(now time.Time) *Clock {
	return &Clock{
		wall: now.Round(0),
	}
}

// Clock returns a [*clock.Clock] backed by c.
func (c *Clock) Clock() *clock.Clock {
	return clock.New(c)
}

// Now implements [clock.NowScheduler] and returns the current wall time.
func (c *Clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.wall
}

// Advance moves both monotonic and wall time forward by d, fires all scheduled
// events, timers, and tickers whose deadline has been reached (delivering the
// new wall time), and returns the new wall time.
//
// Advance panics if d < 0. Use [Clock.SetWall] or [Clock.AddWall] to move wall
// time backward.
func (c *Clock) Advance(d time.Duration) time.Time {
	if d < 0 {
		panic("fakeclock: negative advance duration")
	}

	c.mu.Lock()
	c.mono = saturatingAdd(c.mono, d)
	c.wall = c.wall.Add(d)
	now := c.wall
	callbacks := c.fireDueLocked(now)
	c.mu.Unlock()

	for _, f := range callbacks {
		go f(now)
	}
	return now
}

// Next advances both monotonic and wall time to the earliest scheduled event,
// timer, or ticker deadline, triggers all items due at that instant, and
// returns the new wall time and true. If nothing is scheduled, Next leaves time
// unchanged and returns the current wall time and false.
func (c *Clock) Next() (time.Time, bool) {
	c.mu.Lock()
	if len(c.items) == 0 {
		now := c.wall
		c.mu.Unlock()
		return now, false
	}

	earliest := c.items[0].whenMono
	if earliest > c.mono {
		delta := time.Duration(earliest - c.mono)
		c.mono = earliest
		c.wall = c.wall.Add(delta)
	}
	now := c.wall
	callbacks := c.fireDueLocked(now)
	c.mu.Unlock()

	for _, f := range callbacks {
		go f(now)
	}
	return now, true
}

// SetWall sets the wall clock to t without changing monotonic time or firing
// any scheduled events, timers, or tickers. Any host monotonic reading on t is
// stripped.
func (c *Clock) SetWall(t time.Time) {
	c.mu.Lock()
	c.wall = t.Round(0)
	c.mu.Unlock()
}

// AddWall shifts the wall clock by d (which may be negative) without changing
// monotonic time or firing any scheduled events, timers, or tickers, and
// returns the resulting wall time.
func (c *Clock) AddWall(d time.Duration) time.Time {
	c.mu.Lock()
	c.wall = c.wall.Add(d)
	now := c.wall
	c.mu.Unlock()
	return now
}

func (c *Clock) scheduleLocked(e *entry, d time.Duration) {
	e.whenMono = saturatingAdd(c.mono, d)
	if e.index >= 0 {
		c.items.fix(e.index)
	} else {
		c.items.push(e)
	}
}

func (c *Clock) unscheduleLocked(e *entry) bool {
	if e.index < 0 {
		return false
	}
	c.items.remove(e.index)
	return true
}

// fireDueLocked pops and fires all entries with whenMono <= c.mono. Tickers are
// re-inserted after the loop so even saturated MaxInt64 deadlines terminate in
// a single pass.
func (c *Clock) fireDueLocked(now time.Time) []func(time.Time) {
	var callbacks []func(time.Time)
	var rescheduled []*entry

	for len(c.items) > 0 && c.items[0].whenMono <= c.mono {
		e := c.items.pop()
		switch e.kind {
		case kindEvent:
			callbacks = append(callbacks, e.f)
		case kindTimer:
			e.ch <- now
		case kindTicker:
			select {
			case e.ch <- now:
			default:
			}
			e.whenMono = nextTickerWhen(e.whenMono, e.period, c.mono)
			rescheduled = append(rescheduled, e)
		}
	}
	for _, e := range rescheduled {
		c.items.push(e)
	}
	return callbacks
}

// saturatingAdd computes mono + d clamped to [mono, math.MaxInt64].
func saturatingAdd(mono int64, d time.Duration) int64 {
	if d <= 0 {
		return mono
	}
	dd := int64(d)
	if mono > math.MaxInt64-dd {
		return math.MaxInt64
	}
	return mono + dd
}

// nextTickerWhen advances whenMono to the next periodic instant strictly after
// nowMono while preserving phase, clamped to math.MaxInt64.
func nextTickerWhen(whenMono, period, nowMono int64) int64 {
	delay := nowMono - whenMono
	q := delay / period
	if q >= (math.MaxInt64-whenMono)/period {
		return math.MaxInt64
	}
	return whenMono + period*(q+1)
}

func drainTimeChan(ch <-chan time.Time) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}
