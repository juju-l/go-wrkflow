package executor

import (
	"context"
	"errors"
	"testing"

	"vipex.cc/wkf/app/vipex.cc/wkf/v1"
	"vipex.cc/wkf/util/ext"
)

type stubExec struct {
	name   v1.ActionName
	called bool
	out    v1.Output
	err    error
}

func (s *stubExec) Name() v1.ActionName       { return s.name }
func (s *stubExec) SetName(n v1.ActionName)  { s.name = n }
func (s *stubExec) Execute(_ *ext.AsynCtx, _ v1.Act, _ v1.Logger) (v1.Output, error) {
	s.called = true
	return s.out, s.err
}

func cancelledCtx() *ext.AsynCtx {
	ctx := ext.New(context.Background())
	ctx.Cancel()
	return ctx
}

func TestFuncExecutor_ShortCircuitOnCancel(t *testing.T) {
	ran := false
	fe := &v1.FuncExecutor{
		Action: "sleep",
		Run: func(_ *ext.AsynCtx, _ v1.Act, _ v1.Logger) (v1.Output, error) {
			ran = true
			return nil, nil
		},
	}

	_, err := fe.Execute(cancelledCtx(), v1.Act{}, nil)
	if err == nil {
		t.Fatal("expect canceled ctx error, got nil")
	}
	if ran {
		t.Fatal("Run must not be invoked after ctx canceled")
	}
}

func TestFuncExecutor_RunNil(t *testing.T) {
	fe := &v1.FuncExecutor{Action: "noop"}
	if _, err := fe.Execute(ext.New(context.Background()), v1.Act{}, nil); !errors.Is(err, v1.ErrExecutorRunNil) {
		t.Fatalf("expect ErrExecutorRunNil, got %v", err)
	}
}

func TestFuncExecutor_OK(t *testing.T) {
	fe := &v1.FuncExecutor{
		Action: "echo",
		Run: func(_ *ext.AsynCtx, _ v1.Act, _ v1.Logger) (v1.Output, error) {
			return v1.Output{"k": "v"}, nil
		},
	}
	out, err := fe.Execute(ext.New(context.Background()), v1.Act{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if out["k"] != "v" {
		t.Fatalf("unexpected output %v", out)
	}
}

func TestWrapInterrupt_ShortCircuitOnCancel(t *testing.T) {
	inner := &stubExec{name: "inner"}
	wrapped := v1.WrapInterrupt(inner)

	if _, err := wrapped.Execute(cancelledCtx(), v1.Act{}, nil); err == nil {
		t.Fatal("expect canceled ctx error, got nil")
	}
	if inner.called {
		t.Fatal("inner must not be invoked after ctx canceled")
	}
}

func TestWrapInterrupt_OK(t *testing.T) {
	inner := &stubExec{name: "inner", out: v1.Output{"a": 1}}
	wrapped := v1.WrapInterrupt(inner)

	out, err := wrapped.Execute(ext.New(context.Background()), v1.Act{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !inner.called || out["a"] != 1 {
		t.Fatalf("inner not transparently invoked, out=%v", out)
	}
}
