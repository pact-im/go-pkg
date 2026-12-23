package fakeclock

import "time"

type entryKind uint8

const (
	kindEvent entryKind = iota
	kindTimer
	kindTicker
)

// entry represents a single scheduled event, timer, or ticker stored in a
// Clock's monotonic min-heap.
type entry struct {
	kind     entryKind
	whenMono int64
	period   int64 // > 0 for kindTicker
	index    int   // position in entryHeap, or -1 when not scheduled

	f  func(time.Time) // kindEvent callback
	ch chan time.Time  // cap 1 channel for kindTimer and kindTicker
}

// entryHeap is a typed binary min-heap of *entry ordered by whenMono. Using a
// typed slice avoids interface boxing allocations from container/heap.
type entryHeap []*entry

func (h *entryHeap) push(e *entry) {
	e.index = len(*h)
	*h = append(*h, e)
	h.up(e.index)
}

func (h *entryHeap) pop() *entry {
	return h.remove(0)
}

func (h *entryHeap) remove(i int) *entry {
	s := *h
	last := len(s) - 1
	e := s[i]
	if i != last {
		s[i] = s[last]
		s[i].index = i
	}
	s[last] = nil
	*h = s[:last]
	e.index = -1
	if i < last {
		h.fix(i)
	}
	return e
}

func (h *entryHeap) fix(i int) {
	if !h.down(i) {
		h.up(i)
	}
}

func (h *entryHeap) up(i int) {
	s := *h
	for i > 0 {
		p := (i - 1) / 2
		if s[p].whenMono <= s[i].whenMono {
			break
		}
		s[p], s[i] = s[i], s[p]
		s[p].index = p
		s[i].index = i
		i = p
	}
}

func (h *entryHeap) down(i0 int) bool {
	s := *h
	n := len(s)
	i := i0
	for {
		left := 2*i + 1
		if left >= n || left < 0 {
			break
		}
		smallest := left
		if right := left + 1; right < n && s[right].whenMono < s[left].whenMono {
			smallest = right
		}
		if s[i].whenMono <= s[smallest].whenMono {
			break
		}
		s[i], s[smallest] = s[smallest], s[i]
		s[i].index = i
		s[smallest].index = smallest
		i = smallest
	}
	return i > i0
}
