package streamlife

import (
	"context"
	"io"
	"sync"
	"time"
)

const DefaultTimeout = 30 * time.Second

type Lifecycle struct {
	ctx       context.Context
	parent    context.Context
	cancel    context.CancelCauseFunc
	idle      bool
	timeout   time.Duration
	timer     *time.Timer
	timerGen  uint64
	watchDone chan struct{}
	watchOnce sync.Once
	closeDone chan struct{}

	mu           sync.Mutex
	finished     bool
	result       error
	body         io.ReadCloser
	closeStarted bool
	closeErr     error
}

func New(parent context.Context, timeout time.Duration, idle bool) *Lifecycle {
	ctx, cancel := context.WithCancelCause(context.WithoutCancel(parent))
	l := &Lifecycle{
		ctx:       ctx,
		parent:    parent,
		cancel:    cancel,
		idle:      idle,
		timeout:   timeout,
		watchDone: make(chan struct{}),
	}
	l.mu.Lock()
	l.armTimerLocked()
	l.mu.Unlock()
	go l.watch(parent)
	return l
}

func (l *Lifecycle) watch(parent context.Context) {
	select {
	case <-parent.Done():
		l.Fail(context.Cause(parent))
	case <-l.watchDone:
	}
}

func (l *Lifecycle) Context() context.Context { return l.ctx }

func (l *Lifecycle) Err() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.finished {
		return l.result
	}
	if err := context.Cause(l.ctx); err != nil {
		return err
	}
	return context.Cause(l.parent)
}

func (l *Lifecycle) WrapBody(body io.ReadCloser) io.ReadCloser {
	l.mu.Lock()
	closed := l.closeStarted
	if !closed {
		l.body = body
	}
	l.mu.Unlock()
	if closed {
		l.closeExternal(body)
	}
	return &activityBody{body: body, lifecycle: l}
}

func (l *Lifecycle) Reset() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.idle && !l.finished && !l.closeStarted {
		l.armTimerLocked()
	}
}

func (l *Lifecycle) armTimerLocked() {
	l.timerGen++
	generation := l.timerGen
	if l.timer != nil {
		l.timer.Stop()
	}
	l.timer = time.AfterFunc(l.timeout, func() { l.expire(generation) })
}

func (l *Lifecycle) expire(generation uint64) {
	l.mu.Lock()
	if l.finished || generation != l.timerGen {
		l.mu.Unlock()
		return
	}
	l.finished = true
	l.result = context.DeadlineExceeded
	l.mu.Unlock()
	l.cancel(context.DeadlineExceeded)
	l.cleanup()
}

func (l *Lifecycle) Cancel() { l.Fail(context.Canceled) }

func (l *Lifecycle) Complete() { l.finish(nil) }

func (l *Lifecycle) Fail(err error) {
	if err == nil {
		err = context.Canceled
	}
	l.finish(err)
}

func (l *Lifecycle) finish(result error) {
	l.mu.Lock()
	if l.finished {
		l.mu.Unlock()
		return
	}
	l.finished = true
	l.result = result
	l.mu.Unlock()
	if result != nil {
		l.cancel(result)
	}
	l.cleanup()
}

func (l *Lifecycle) cleanup() {
	l.mu.Lock()
	if l.timer != nil {
		l.timer.Stop()
		l.timer = nil
	}
	l.watchOnce.Do(func() { close(l.watchDone) })
	if l.closeStarted {
		done := l.closeDone
		l.mu.Unlock()
		<-done
		return
	}
	l.closeStarted = true
	l.closeDone = make(chan struct{})
	done := l.closeDone
	body := l.body
	l.body = nil
	l.mu.Unlock()
	if body != nil {
		l.closeExternal(body)
	}
	close(done)
}

func (l *Lifecycle) CloseError() error {
	l.mu.Lock()
	done := l.closeDone
	started := l.closeStarted
	l.mu.Unlock()
	if started {
		<-done
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.closeErr
}

func (l *Lifecycle) closeExternal(body io.ReadCloser) {
	if err := body.Close(); err != nil {
		l.mu.Lock()
		if l.closeErr == nil {
			l.closeErr = err
		}
		l.mu.Unlock()
	}
}

type activityBody struct {
	body      io.ReadCloser
	lifecycle *Lifecycle
}

func (b *activityBody) Read(p []byte) (int, error) {
	n, err := b.body.Read(p)
	if n > 0 {
		b.lifecycle.Reset()
	}
	return n, err
}

func (b *activityBody) Close() error {
	b.lifecycle.cleanup()
	return b.lifecycle.CloseError()
}
