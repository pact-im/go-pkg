package clock

import "time"

var _ interface {
	Scheduler
	NowScheduler
	TimerScheduler
	TickerScheduler
} = runtimeClock{}

var (
	systemSched Scheduler = runtimeClock{}
	systemClock           = Clock{systemSched}
)

// System returns the [Clock] backed by the Go runtime and host operating system.
func System() *Clock {
	return &systemClock
}

type runtimeClock struct{}

func (runtimeClock) Schedule(d time.Duration, f func(now time.Time)) Event {
	return time.AfterFunc(d, func() {
		f(time.Now())
	})
}

func (runtimeClock) Now() time.Time {
	return time.Now()
}

func (runtimeClock) Timer(d time.Duration) Timer {
	return runtimeTimer{time.NewTimer(d)}
}

func (runtimeClock) Ticker(d time.Duration) Ticker {
	return runtimeTicker{time.NewTicker(d)}
}

type runtimeTimer struct {
	*time.Timer
}

func (r runtimeTimer) C() <-chan time.Time {
	return r.Timer.C
}

func (r runtimeTimer) Reset(d time.Duration) {
	_ = r.Timer.Reset(d)
}

type runtimeTicker struct {
	*time.Ticker
}

func (r runtimeTicker) C() <-chan time.Time {
	return r.Ticker.C
}
