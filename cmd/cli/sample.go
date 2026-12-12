package main

import "vipex.cc/wkf/app/vipex.cc/wkf/v1"

// sampleExec 内置示例执行器：返回确定性输出，不做真实业务，仅供 CLI demo / 自测。
type sampleExec struct {
	name v1.ActionName
	out  v1.Output
}

func (s *sampleExec) Name() v1.ActionName          { return s.name }
func (s *sampleExec) SetName(n v1.ActionName)      { s.name = n }
func (s *sampleExec) Execute(_ v1.Context, _ v1.Act) (v1.Output, error) {
	return s.out, nil
}

// sampleNames 内置示例动作名，覆盖 examples 模板中的常用动作。
var sampleNames = []string{
	"hello", "echo", "noop",
	"log-start", "log-end",
	"check-stock", "lock-stock", "reserve-coupon", "create-order", "ship-order",
}

// registerSamples 向注册表注册一组内置示例动作。
func registerSamples(reg v1.Registry) {
	for _, n := range sampleNames {
		reg.Register(&sampleExec{
			name: v1.ActionName(n),
			out:  v1.Output{"action": n, "status": "ok"},
		})
	}
}
