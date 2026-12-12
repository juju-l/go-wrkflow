package ext

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestNew_DefaultRunning(t *testing.T) {
	c := New(nil)
	if c.State() != Running {
		t.Fatalf("state = %v, want Running", c.State())
	}
	if c.Err() != nil {
		t.Fatalf("err = %v, want nil", c.Err())
	}
	select {
	case <-c.Done():
		t.Fatal("Done closed unexpectedly")
	default:
	}
}

func TestPauseResume_WaitPause(t *testing.T) {
	c := New(nil)
	c.Pause()

	done := make(chan error, 1)
	go func() { done <- c.WaitPause() }()

	select {
	case err := <-done:
		t.Fatalf("WaitPause returned before Resume: %v", err)
	case <-time.After(30 * time.Millisecond):
	}

	c.Resume()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("WaitPause err = %v, want nil", err)
		}
	case <-time.After(time.Second):
		t.Fatal("WaitPause did not return after Resume")
	}
	if c.State() != Running {
		t.Fatalf("state = %v, want Running", c.State())
	}
}

func TestResume_IgnoreWhenNotPaused(t *testing.T) {
	c := New(nil)
	c.Resume()
	if c.State() != Running {
		t.Fatalf("state = %v, want Running", c.State())
	}
}

func TestCancel_SetsStateAndDone(t *testing.T) {
	c := New(nil)
	c.Cancel()

	if c.State() != Cancelled {
		t.Fatalf("state = %v, want Cancelled", c.State())
	}
	select {
	case <-c.Done():
	default:
		t.Fatal("Done not closed after Cancel")
	}
	if c.Err() == nil {
		t.Fatal("Err nil after Cancel")
	}
}

func TestCancel_Idempotent(t *testing.T) {
	c := New(nil)
	c.Cancel()
	c.Cancel() // 不应 panic
	if c.State() != Cancelled {
		t.Fatalf("state = %v, want Cancelled", c.State())
	}
}

func TestWaitPause_DoneWakeup(t *testing.T) {
	parent, cancel := context.WithCancel(context.Background())
	c := New(parent)
	c.Pause()

	done := make(chan error, 1)
	go func() { done <- c.WaitPause() }()

	select {
	case <-done:
		t.Fatal("WaitPause returned before parent cancel")
	case <-time.After(30 * time.Millisecond):
	}

	cancel()

	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("WaitPause not woken by parent Done")
	}
}

func TestWithTimeout_DeadlineExceeded(t *testing.T) {
	child := New(nil).WithTimeout(20 * time.Millisecond)

	select {
	case <-child.Done():
	case <-time.After(time.Second):
		t.Fatal("child Done not closed after deadline")
	}
	if !errors.Is(child.Err(), context.DeadlineExceeded) {
		t.Fatalf("err = %v, want DeadlineExceeded", child.Err())
	}
}

func TestGlobal_SnapshotIsolation(t *testing.T) {
	c := New(nil)
	c.SetGlobal("k", 1)

	g := c.Global()
	g["k"] = 2

	if v, _ := c.GetGlobal("k"); v != 1 {
		t.Fatalf("internal global = %v, want 1", v)
	}
}

func TestGlobal_SharedBetweenParentChild(t *testing.T) {
	parent := New(nil)
	parent.SetGlobal("k", 1)
	child := parent.WithTimeout(0)

	if v, ok := child.GetGlobal("k"); !ok || v != 1 {
		t.Fatalf("child global = %v,%v, want 1,true", v, ok)
	}
	child.SetGlobal("k", 2)
	if v, _ := parent.GetGlobal("k"); v != 2 {
		t.Fatalf("parent global = %v, want 2 (shared map)", v)
	}
}

func TestAsync_OK(t *testing.T) {
	c := New(nil)
	out := c.Async(func(x *AsynCtx) error { return nil })

	select {
	case err := <-out:
		if err != nil {
			t.Fatalf("err = %v, want nil", err)
		}
	case <-time.After(time.Second):
		t.Fatal("Async did not return")
	}
}

func TestAsync_PanicRecover(t *testing.T) {
	c := New(nil)
	out := c.Async(func(x *AsynCtx) error { panic("boom") })

	select {
	case err := <-out:
		if err == nil {
			t.Fatal("err nil, want panic wrapped")
		}
	case <-time.After(time.Second):
		t.Fatal("Async did not return")
	}
}
