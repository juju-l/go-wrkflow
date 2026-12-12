package main

import (
	"flag"
	"fmt"
	"os"

	"vipex.cc/wkf/app/vipex.cc/wkf/v1"
	"vipex.cc/wkf/internal/engine"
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

	// 注册内置示例执行器，供 demo 模板跑通；业务执行器可经 WithRegistry 替换。
	reg := executor.New()
	registerSamples(reg)
	e := engine.New(engine.WithRegistry(reg))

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

	detail, err := e.GetInstance(instID)
	if err != nil {
		fmt.Fprintln(os.Stderr, "get instance:", err)
		os.Exit(1)
	}
	printDetail(detail)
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
