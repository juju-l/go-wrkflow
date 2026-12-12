package main

import (
	"flag"
	"fmt"
	"os"
	"time"

	"vipex.cc/wkf/app/vipex.cc/wkf/v1"
	"vipex.cc/wkf/cmd/demoexec"
	"vipex.cc/wkf/internal/audit"
	"vipex.cc/wkf/internal/engine"
	"vipex.cc/wkf/internal/eventbus"
	"vipex.cc/wkf/internal/executor"
)

func main() {
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: cli run <template.yaml>")
	}
	flag.Parse()

	args := flag.Args()
	if len(args) != 2 || args[0] != "run" {
		flag.Usage()
		os.Exit(2)
	}

	f, err := os.Open(args[1])
	if err != nil {
		fmt.Fprintln(os.Stderr, "open template:", err)
		os.Exit(1)
	}
	defer f.Close()

	// 共享总线与审计器：CLI 订阅总线实时打印进度，引擎发布的事件同步入审计。
	bus := eventbus.New()
	au := audit.New()
	reg := executor.New()
	demoexec.Register(reg)
	e := engine.New(engine.WithRegistry(reg), engine.WithEventBus(bus), engine.WithAudit(au))

	subscribeEvents(bus)

	tpl, err := e.ParseTemplate(f)
	if err != nil {
		fmt.Fprintln(os.Stderr, "parse template:", err)
		os.Exit(1)
	}

	instID, err := e.Run(tpl, nil)
	if err != nil {
		fmt.Fprintln(os.Stderr, "run instance:", err)
		os.Exit(1)
	}
	if err := e.WaitInstance(instID, 30*time.Second); err != nil {
		fmt.Fprintln(os.Stderr, "wait instance:", err)
		os.Exit(1)
	}

	// 留出订阅 goroutine 排空尾部事件的时间，避免终态事件在详情之后打印。
	time.Sleep(120 * time.Millisecond)

	detail, err := e.GetInstance(instID)
	if err != nil {
		fmt.Fprintln(os.Stderr, "get instance:", err)
		os.Exit(1)
	}
	printDetail(detail)
}

// subscribeEvents 订阅事件总线，按时间顺序实时滚动打印节点/动作流转进度。
func subscribeEvents(bus v1.EventBus) {
	ch := make(chan *v1.Event, 32)
	bus.Subscribe(ch)
	go func() {
		for evt := range ch {
			fmt.Printf("[%s] %s inst=%s node=%s act=%s\n",
				evt.Timestamp.Format("15:04:05.000"),
				evt.Type, evt.InstanceID, evt.NodeID, evt.ActKind)
		}
	}()
}

func printDetail(d *v1.InstanceDetailView) {
	fmt.Printf("instance=%s status=%s template=%s version=%s\n",
		d.ID, d.Status, d.TemplateID, d.TemplateVersion)
	for _, n := range d.Nodes {
		fmt.Printf("  node=%s level=%s status=%s", n.ID, n.Level, n.Status)
		if n.Err != "" {
			fmt.Printf(" err=%s", n.Err)
		}
		fmt.Println()
		for _, a := range n.Acts {
			fmt.Printf("    act=%s %s status=%s", a.Kind, a.Name, a.Status)
			if a.Err != "" {
				fmt.Printf(" err=%s", a.Err)
			}
			fmt.Println()
		}
	}
}
