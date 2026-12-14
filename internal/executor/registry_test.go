package executor

import (
	"testing"

	"go-wrkflow/app/vipex.cc/wkf/v1"
	"go-wrkflow/util/ext"
)

type fakeExec struct {
	name v1.ActionName
}

func (f *fakeExec) Name() v1.ActionName                                              { return f.name }
func (f *fakeExec) SetName(n v1.ActionName)                                          { f.name = n }
func (f *fakeExec) Execute(_ *ext.AsynCtx, _ v1.Act, _ v1.Logger) (v1.Output, error) { return nil, nil }

func TestRegisterGet(t *testing.T) {
	r := New()
	want := &fakeExec{name: "order.validate"}
	r.Register(want)

	got, err := r.Get("order.validate")
	if err != nil {
		t.Fatalf("get registered exec failed: %v", err)
	}
	if got != want {
		t.Fatal("returned executor is not the registered instance")
	}
}

func TestGetNotFound(t *testing.T) {
	r := New()
	if _, err := r.Get("not-exist"); err != v1.ErrExecutorNotFound {
		t.Fatalf("expected ErrExecutorNotFound, got %v", err)
	}
}

func TestUnregister(t *testing.T) {
	r := New()
	r.Register(&fakeExec{name: "a"})

	if err := r.Unregister("a"); err != nil {
		t.Fatalf("unregister failed: %v", err)
	}
	if _, err := r.Get("a"); err != v1.ErrExecutorNotFound {
		t.Fatalf("expected ErrExecutorNotFound after unregister, got %v", err)
	}
	if err := r.Unregister("a"); err != v1.ErrExecutorNotFound {
		t.Fatalf("expected ErrExecutorNotFound on second unregister, got %v", err)
	}
}

func TestList(t *testing.T) {
	r := New()
	r.Register(&fakeExec{name: "b"})
	r.Register(&fakeExec{name: "a"})
	r.Register(&fakeExec{name: "c"})

	names := r.List()
	if len(names) != 3 {
		t.Fatalf("list count mismatch: %d", len(names))
	}
	if names[0] != "a" || names[1] != "b" || names[2] != "c" {
		t.Fatalf("list not sorted: %v", names)
	}
}
