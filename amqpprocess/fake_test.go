package amqpprocess

import (
	"sync"
	"sync/atomic"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

type fakeChannel struct {
	mu       sync.Mutex
	closed   bool
	closeErr error
	notify   []chan *amqp.Error
	returns  []chan amqp.Return
}

func newFakeChannel() *fakeChannel {
	return &fakeChannel{}
}

func (ch *fakeChannel) Close() error {
	ch.mu.Lock()
	if ch.closed {
		ch.mu.Unlock()
		return nil
	}
	ch.closed = true
	err := ch.closeErr
	listeners := ch.notify
	rets := ch.returns
	ch.notify = nil
	ch.returns = nil
	ch.mu.Unlock()

	for _, l := range listeners {
		close(l)
	}
	for _, r := range rets {
		close(r)
	}
	return err
}

func (ch *fakeChannel) drop(e *amqp.Error) {
	ch.mu.Lock()
	if ch.closed {
		ch.mu.Unlock()
		return
	}
	ch.closed = true
	listeners := ch.notify
	rets := ch.returns
	ch.notify = nil
	ch.returns = nil
	ch.mu.Unlock()

	for _, l := range listeners {
		if e != nil {
			l <- e
		}
		close(l)
	}
	for _, r := range rets {
		close(r)
	}
}

func (ch *fakeChannel) IsClosed() bool {
	ch.mu.Lock()
	defer ch.mu.Unlock()
	return ch.closed
}

func (ch *fakeChannel) NotifyClose(c chan *amqp.Error) chan *amqp.Error {
	ch.mu.Lock()
	if ch.closed {
		ch.mu.Unlock()
		close(c)
		return c
	}
	ch.notify = append(ch.notify, c)
	ch.mu.Unlock()
	return c
}

func (ch *fakeChannel) NotifyReturn(c chan amqp.Return) chan amqp.Return {
	ch.mu.Lock()
	if ch.closed {
		ch.mu.Unlock()
		close(c)
		return c
	}
	ch.returns = append(ch.returns, c)
	ch.mu.Unlock()
	return c
}

func (ch *fakeChannel) sendReturn(r amqp.Return) {
	ch.mu.Lock()
	rets := append([]chan amqp.Return(nil), ch.returns...)
	ch.mu.Unlock()
	for _, c := range rets {
		c <- r
	}
}

type fakeConn struct {
	mu                 sync.Mutex
	closed             bool
	closeErr           error
	closeDeadline      time.Time
	closeDeadlineCalls int
	channelErr         error
	channels           []*fakeChannel
	notify             []chan *amqp.Error
	blocked            []chan amqp.Blocking
}

func newFakeConn() *fakeConn {
	return &fakeConn{}
}

func (c *fakeConn) Channel() (*fakeChannel, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil, amqp.ErrClosed
	}
	if c.channelErr != nil {
		return nil, c.channelErr
	}
	ch := newFakeChannel()
	c.channels = append(c.channels, ch)
	return ch, nil
}

func (c *fakeConn) CloseDeadline(deadline time.Time) error {
	c.mu.Lock()
	c.closeDeadline = deadline
	c.closeDeadlineCalls++
	c.mu.Unlock()
	return c.Close()
}

func (c *fakeConn) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	err := c.closeErr
	chs := c.channels
	listeners := c.notify
	blks := c.blocked
	c.notify = nil
	c.blocked = nil
	c.mu.Unlock()

	for _, ch := range chs {
		_ = ch.Close()
	}
	for _, l := range listeners {
		close(l)
	}
	for _, b := range blks {
		close(b)
	}
	return err
}

// drop marks the connection closed and cascades to all channels. If delayNotify
// is true, the connection's NotifyClose listeners are NOT signaled yet until
// signalNotifyClose is called, modeling the race where IsClosed() is observed
// before Connection's monitor loop handles NotifyClose.
func (c *fakeConn) drop(e *amqp.Error, delayNotify bool) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	chs := c.channels
	var listeners []chan *amqp.Error
	var blks []chan amqp.Blocking
	if !delayNotify {
		listeners = c.notify
		blks = c.blocked
		c.notify = nil
		c.blocked = nil
	}
	c.mu.Unlock()

	for _, ch := range chs {
		ch.drop(e)
	}
	for _, l := range listeners {
		if e != nil {
			l <- e
		}
		close(l)
	}
	for _, b := range blks {
		close(b)
	}
}

func (c *fakeConn) signalNotifyClose(e *amqp.Error) {
	c.mu.Lock()
	listeners := c.notify
	blks := c.blocked
	c.notify = nil
	c.blocked = nil
	c.mu.Unlock()

	for _, l := range listeners {
		if e != nil {
			l <- e
		}
		close(l)
	}
	for _, b := range blks {
		close(b)
	}
}

func (c *fakeConn) sendBlocked(b amqp.Blocking) {
	c.mu.Lock()
	blks := append([]chan amqp.Blocking(nil), c.blocked...)
	c.mu.Unlock()
	for _, ch := range blks {
		ch <- b
	}
}

func (c *fakeConn) closeBlocked() {
	c.mu.Lock()
	blks := c.blocked
	c.blocked = nil
	c.mu.Unlock()
	for _, ch := range blks {
		close(ch)
	}
}

func (c *fakeConn) IsClosed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closed
}

func (c *fakeConn) NotifyClose(ch chan *amqp.Error) chan *amqp.Error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		close(ch)
		return ch
	}
	c.notify = append(c.notify, ch)
	c.mu.Unlock()
	return ch
}

func (c *fakeConn) NotifyBlocked(ch chan amqp.Blocking) chan amqp.Blocking {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		close(ch)
		return ch
	}
	c.blocked = append(c.blocked, ch)
	c.mu.Unlock()
	return ch
}

type fakeConsumerChannel struct {
	deliveries chan amqp.Delivery
	consumeErr error
	cancelErr  error
	cancelGate chan struct{} // when non-nil, Cancel blocks until closed and does not close deliveries

	mu          sync.Mutex
	consumeTag  string
	canceledTag string
	cancelCount atomic.Int32
}

func newFakeConsumerChannel(buf int) *fakeConsumerChannel {
	return &fakeConsumerChannel{
		deliveries: make(chan amqp.Delivery, buf),
	}
}

func (f *fakeConsumerChannel) Consume(
	_, consumer string,
	_, _, _, _ bool,
	_ amqp.Table,
) (<-chan amqp.Delivery, error) {
	if f.consumeErr != nil {
		return nil, f.consumeErr
	}
	f.mu.Lock()
	f.consumeTag = consumer
	f.mu.Unlock()
	return f.deliveries, nil
}

func (f *fakeConsumerChannel) Cancel(consumer string, _ bool) error {
	f.mu.Lock()
	f.canceledTag = consumer
	f.mu.Unlock()
	if f.cancelGate != nil {
		<-f.cancelGate
		return f.cancelErr
	}
	if f.cancelCount.Add(1) == 1 {
		close(f.deliveries)
	}
	return f.cancelErr
}

type fakeAck struct {
	acked atomic.Int32
}

func (a *fakeAck) Ack(uint64, bool) error        { a.acked.Add(1); return nil }
func (a *fakeAck) Nack(uint64, bool, bool) error { return nil }
func (a *fakeAck) Reject(uint64, bool) error     { return nil }
