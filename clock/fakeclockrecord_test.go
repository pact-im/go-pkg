package clock_test

import (
	"fmt"
	"math/rand/v2"
	"testing"
	"time"

	"go.pact.im/x/clock/fakeclock"
)

const (
	goFakeClockSeeds = 20
	goFakeClockSteps = 35
)

type goFakeClockItem struct {
	Kind       itfTag `json:"kind"`
	Active     bool   `json:"active"`
	WhenMono   itfInt `json:"whenMono"`
	OriginMono itfInt `json:"originMono"`
	Period     itfInt `json:"period"`
	Ch         itfTag `json:"ch"`
}

type goFakeClockFrame struct {
	Action string                       `json:"mbt::actionTaken"`
	Picks  map[string]itfOption[itfInt] `json:"mbt::nondetPicks"`
	State  struct {
		Mono  itfInt                          `json:"mono"`
		Wall  itfInt                          `json:"wall"`
		Items itfMap[itfInt, goFakeClockItem] `json:"items"`
	} `json:"fakeclockSmall::fakeclock::s"`
}

// TestRecordFakeClockGoTraces drives the real [fakeclock.Clock], [fakeclock.Timer],
// and [fakeclock.Ticker] across deterministic randomized sequences and writes ITF
// traces to [testing.T.ArtifactDir] for reverse validation by Lean's `tracecheck`
// (`Go → Lean`).
func TestRecordFakeClockGoTraces(t *testing.T) {
	dir := t.ArtifactDir()
	for seed := range uint64(goFakeClockSeeds) {
		t.Run(fmt.Sprintf("seed%d", seed), func(t *testing.T) {
			rng := rand.New(rand.NewPCG(seed+1, 0xC10C))
			frames := recordFakeClockRun(t, rng)
			writeITFTrace(t, dir, fmt.Sprintf("fakeclock_go%d.itf.json", seed), frames)
		})
	}
}

func recordFakeClockRun(t *testing.T, rng *rand.Rand) []goFakeClockFrame {
	t.Helper()

	const unit = time.Second
	base := time.Unix(0, 0).UTC()
	fc := fakeclock.Time(base.Add(100 * unit))
	tm := fc.Timer(time.Hour)
	tm.Stop()
	tk := fc.Ticker(time.Hour)
	tk.Stop()

	var mono int64
	tmActive := false
	var tmWhen int64
	tmChVal := int64(0)
	tmHasCh := false

	tkActive := false
	var tkWhen, tkOrigin, tkPeriod int64
	tkChVal := int64(0)
	tkHasCh := false

	syncChan := func(ch <-chan time.Time, has *bool, val *int64) {
		if *has {
			return
		}
		select {
		case ts := <-ch:
			*has = true
			*val = int64(ts.Sub(base) / unit)
		default:
		}
	}

	makePicks := func(k string, v *int64) map[string]itfOption[itfInt] {
		p := map[string]itfOption[itfInt]{
			"adv": {}, "d": {}, "dw": {}, "id": {}, "p": {}, "w": {},
		}
		if v != nil {
			p[k] = itfSome(itfInt(*v))
		}
		return p
	}

	snapshot := func(act, pickKey string, pickVal *int64) goFakeClockFrame {
		chTag := func(has bool, v int64) itfTag {
			if !has {
				return itfUnitTag("ChEmpty")
			}
			return itfValueTag("ChFull", itfInt(v))
		}
		var f goFakeClockFrame
		f.Action = act
		f.Picks = makePicks(pickKey, pickVal)
		f.State.Mono = itfInt(mono)
		f.State.Wall = itfInt(fc.Now().Sub(base) / unit)
		f.State.Items = itfMap[itfInt, goFakeClockItem]{
			1: {
				Kind:     itfUnitTag("KindTimer"),
				Active:   tmActive,
				WhenMono: itfInt(tmWhen),
				Ch:       chTag(tmHasCh, tmChVal),
			},
			2: {
				Kind:       itfUnitTag("KindTicker"),
				Active:     tkActive,
				WhenMono:   itfInt(tkWhen),
				OriginMono: itfInt(tkOrigin),
				Period:     itfInt(tkPeriod),
				Ch:         chTag(tkHasCh, tkChVal),
			},
		}
		return f
	}

	fireDueLocal := func(newMono int64) {
		if tmActive && tmWhen <= newMono {
			tmActive = false
			syncChan(tm.C(), &tmHasCh, &tmChVal)
		}
		if tkActive && tkWhen <= newMono {
			tkWhen += tkPeriod * (1 + (newMono-tkWhen)/tkPeriod)
			syncChan(tk.C(), &tkHasCh, &tkChVal)
		}
	}

	frames := []goFakeClockFrame{snapshot("init", "", nil)}

	for range goFakeClockSteps {
		op := rng.IntN(9)
		switch op {
		case 0: // timerReset
			d := int64(rng.IntN(4))
			tm.Reset(time.Duration(d) * unit)
			tmHasCh = false
			if d <= 0 {
				tmActive = false
				tmWhen = mono
				syncChan(tm.C(), &tmHasCh, &tmChVal)
			} else {
				tmActive = true
				tmWhen = mono + d
			}
			frames = append(frames, snapshot("timerReset", "d", &d))
		case 1: // timerStop
			tm.Stop()
			tmActive = false
			tmHasCh = false
			frames = append(frames, snapshot("timerStop", "", nil))
		case 2: // tickerReset
			p := int64(1 + rng.IntN(3))
			tk.Reset(time.Duration(p) * unit)
			tkActive = true
			tkOrigin = mono
			tkPeriod = p
			tkWhen = mono + p
			tkHasCh = false
			frames = append(frames, snapshot("tickerReset", "p", &p))
		case 3: // tickerStop
			tk.Stop()
			tkActive = false
			tkHasCh = false
			frames = append(frames, snapshot("tickerStop", "", nil))
		case 4: // recv
			if tmHasCh {
				tmHasCh = false
				id := int64(1)
				frames = append(frames, snapshot("recv", "id", &id))
			} else if tkHasCh {
				tkHasCh = false
				id := int64(2)
				frames = append(frames, snapshot("recv", "id", &id))
			}
		case 5: // advance
			adv := int64(rng.IntN(5))
			fc.Advance(time.Duration(adv) * unit)
			mono += adv
			fireDueLocal(mono)
			frames = append(frames, snapshot("advance", "adv", &adv))
		case 6: // nextEvent
			if !tmActive && !tkActive {
				continue
			}
			prevNow := fc.Now()
			nextNow, ok := fc.Next()
			if !ok {
				t.Fatal("fc.Next() = false with active timer/ticker")
			}
			mono += int64(nextNow.Sub(prevNow) / unit)
			fireDueLocal(mono)
			frames = append(frames, snapshot("nextEvent", "", nil))
		case 7: // setWall
			w := int64(rng.IntN(3)) * 50
			fc.SetWall(base.Add(time.Duration(w) * unit))
			frames = append(frames, snapshot("setWall", "w", &w))
		case 8: // addWall
			dw := int64(rng.IntN(3)-1) * 50
			fc.AddWall(time.Duration(dw) * unit)
			frames = append(frames, snapshot("addWall", "dw", &dw))
		}
	}

	return frames
}
