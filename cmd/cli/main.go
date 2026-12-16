package main

import (
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"go-wrkflow/app/vipex.cc/wkf/v1"

	"gopkg.in/yaml.v3"
)

const defaultServer = "http://127.0.0.1:8080"

// registerServer 在给定 FlagSet 上注册 --server；默认值由顶层全局约定传入，
// 使全局地址单一来源，子命令内同名 flag 仅用于兼容后置覆盖。
func registerServer(fs *flag.FlagSet, def string) *string {
	return fs.String("server", def, "restapi server base URL")
}

func main() {
	fs := flag.NewFlagSet("cli", flag.ExitOnError)
	server := registerServer(fs, defaultServer)
	_ = fs.Parse(os.Args[1:])

	args := fs.Args()
	if len(args) < 1 {
		usage()
		os.Exit(2)
	}
	top := args[0]

	var err error
	switch top {
	case "templates":
		err = runTemplates(*server, args[1:])
	case "instances":
		err = runInstances(*server, args[1:])
	case "run":
		err = runCreate(*server, args[1:])
	case "resume":
		err = runResume(*server, args[1:])
	case "pause":
		err = runPause(*server, args[1:])
	case "terminate":
		err = runTerminate(*server, args[1:])
	default:
		usage()
		os.Exit(2)
	}

	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

// parseScopeArgs 解析“位置参数 + 可选 flag”混合的子命令参数。
// 标准库 flag 遇到第一个非 flag 参数即停止，而本 CLI 的用法是 <id> [--node ...]，
// 若直接 Parse，id 之后的 --node 会被当成位置参数忽略。这里先分离 flag 与位置
// 参数，再交给 flag 解析，使 flag 位于 id 前后都能生效。
func parseScopeArgs(fs *flag.FlagSet, args []string) []string {
	var flagArgs, positional []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			positional = append(positional, args[i+1:]...)
			break
		}
		if len(a) > 1 && a[0] == '-' && a != "-" {
			flagArgs = append(flagArgs, a)
			name := strings.TrimLeft(a, "-")
			if strings.Contains(name, "=") {
				continue
			}
			f := fs.Lookup(name)
			if f == nil {
				continue // 未知 flag 交给 Parse 报错
			}
			if bf, ok := f.Value.(interface{ IsBoolFlag() bool }); ok && bf.IsBoolFlag() {
				continue
			}
			if i+1 < len(args) {
				flagArgs = append(flagArgs, args[i+1])
				i++
			}
			continue
		}
		positional = append(positional, a)
	}
	_ = fs.Parse(flagArgs)
	return positional
}

// templates ls | templates get <id>
func runTemplates(server string, args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: templates ls | templates get <id>")
	}
	sub := args[0]
	fs := flag.NewFlagSet("templates", flag.ExitOnError)
	srv := registerServer(fs, server)
	_ = fs.Parse(args[1:])
	c := NewClient(*srv)

	switch sub {
	case "ls":
		list, err := c.ListTemplates()
		if err != nil {
			return err
		}
		for _, t := range list {
			fmt.Printf("id=%s kind=%s version=%s description=%s creTime=%s\n", t.ID, t.Kind, t.Version, t.Description, t.CreTime.Format(time.RFC3339))
		}
		return nil
	case "get":
		if len(fs.Args()) < 1 {
			return fmt.Errorf("usage: templates get <id>")
		}
		d, err := c.GetTemplate(fs.Arg(0))
		if err != nil {
			return err
		}
		spec, err := yaml.Marshal(d.Spec)
		if err != nil {
			return err
		}
		fmt.Printf("id=%s apiVersion=%s kind=%s version=%s description=%s\nspec:\n%s\n", d.ID, d.APIVersion, d.Kind, d.Version, d.Description, spec)
		return nil
	}
	return fmt.Errorf("unknown templates subcommand: %s", sub)
}

// instances ls [--page N --size N] | instances get <id>
func runInstances(server string, args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: instances ls | instances get <id>")
	}
	sub := args[0]
	fs := flag.NewFlagSet("instances", flag.ExitOnError)
	srv := registerServer(fs, server)
	page := fs.Int("page", 1, "page number")
	size := fs.Int("size", 10, "page size")
	_ = fs.Parse(args[1:])
	c := NewClient(*srv)

	switch sub {
	case "ls":
		res, err := c.ListInstances(*page, *size)
		if err != nil {
			return err
		}
		fmt.Printf("total=%d page=%d size=%d\n", res.Total, res.Page, res.Size)
		for _, i := range res.List {
			fmt.Printf("id=%s status=%s template=%s description=%s\n", i.ID, i.Status, i.TemplateID, i.Description)
		}
		return nil
	case "get":
		if len(fs.Args()) < 1 {
			return fmt.Errorf("usage: instances get <id>")
		}
		d, err := c.GetInstance(fs.Arg(0))
		if err != nil {
			return err
		}
		printInstanceDetail(d)
		return nil
	}
	return fmt.Errorf("unknown instances subcommand: %s", sub)
}

// run --template <id> [--vars k=v,...] [--timeout D] [--no-wait]
func runCreate(server string, args []string) error {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	srv := registerServer(fs, server)
	tplID := fs.String("template", "", "template ID (required)")
	vars := fs.String("vars", "", "variables k=v,k2=v2")
	timeout := fs.Duration("timeout", 5*time.Minute, "max wait time for terminal state")
	noWait := fs.Bool("no-wait", false, "create only, do not poll for terminal state")
	_ = fs.Parse(args)

	if strings.TrimSpace(*tplID) == "" {
		return fmt.Errorf("--template is required")
	}
	c := NewClient(*srv)
	varsMap := parseVars(*vars)

	instID, err := c.CreateInstance(*tplID, varsMap)
	if err != nil {
		return err
	}
	fmt.Printf("instanceId=%s\n", instID)

	if *noWait {
		return nil
	}
	tracker := &progressTracker{last: map[string]string{}}
	d, err := c.WaitInstance(instID, *timeout, time.Second, tracker.on)
	if err != nil {
		return err
	}
	printInstanceDetail(d)
	return nil
}

// resume <id> [--node <nodeId>]
// nodeId 省略表示恢复实例根；带 nodeId 则恢复该节点作用域。
func runResume(server string, args []string) error {
	fs := flag.NewFlagSet("resume", flag.ExitOnError)
	srv := registerServer(fs, server)
	nodeID := fs.String("node", "", "node ID scope to resume (empty = instance root)")
	rest := parseScopeArgs(fs, args)
	if len(rest) < 1 {
		return fmt.Errorf("usage: resume <id> [--node <nodeId>]")
	}
	c := NewClient(*srv)
	if err := c.Resume(rest[0], strings.TrimSpace(*nodeID)); err != nil {
		return err
	}
	fmt.Println("status=resumed")
	return nil
}

// pause <id> [--node <nodeId>]
// nodeId 省略表示暂停实例根；带 nodeId 则暂停该节点及其全部后代。
func runPause(server string, args []string) error {
	fs := flag.NewFlagSet("pause", flag.ExitOnError)
	srv := registerServer(fs, server)
	nodeID := fs.String("node", "", "node ID scope to pause (empty = instance root)")
	rest := parseScopeArgs(fs, args)
	if len(rest) < 1 {
		return fmt.Errorf("usage: pause <id> [--node <nodeId>]")
	}
	c := NewClient(*srv)
	if err := c.Pause(rest[0], strings.TrimSpace(*nodeID)); err != nil {
		return err
	}
	fmt.Println("status=paused")
	return nil
}

// terminate <id> [--reason "..."]
func runTerminate(server string, args []string) error {
	fs := flag.NewFlagSet("terminate", flag.ExitOnError)
	srv := registerServer(fs, server)
	reason := fs.String("reason", "", "terminate reason")
	rest := parseScopeArgs(fs, args)
	if len(rest) < 1 {
		return fmt.Errorf("usage: terminate <id> [--reason ...]")
	}
	c := NewClient(*srv)
	if err := c.Terminate(rest[0], *reason); err != nil {
		return err
	}
	fmt.Println("status=terminated")
	return nil
}

// progressTracker 记录上一轮节点状态，仅打印发生变化的节点行。
type progressTracker struct {
	last map[string]string
}

func (t *progressTracker) on(d *v1.InstanceDetailView) {
	for _, n := range d.Nodes {
		cur := string(n.Status)
		if t.last[string(n.ID)] == cur {
			continue
		}
		line := fmt.Sprintf("[%s] node=%s level=%s status=%s", time.Now().Format("15:04:05"), n.ID, n.Level, n.Status)
		if n.Err != "" {
			line += " err=" + n.Err
		}
		fmt.Println(line)
	}
	next := make(map[string]string, len(d.Nodes))
	for _, n := range d.Nodes {
		next[string(n.ID)] = string(n.Status)
	}
	t.last = next
}

func printInstanceDetail(d *v1.InstanceDetailView) {
	fmt.Printf("instance=%s status=%s template=%s version=%s\n", d.ID, d.Status, d.TemplateID, d.TemplateVersion)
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

func parseVars(s string) map[string]any {
	out := map[string]any{}
	s = strings.TrimSpace(s)
	if s == "" {
		return out
	}
	for _, pair := range strings.Split(s, ",") {
		kv := strings.SplitN(strings.TrimSpace(pair), "=", 2)
		if len(kv) == 2 {
			out[kv[0]] = kv[1]
		}
	}
	return out
}

func usage() {
	fmt.Fprintln(os.Stderr, `wrkflow CLI (REST client)

Usage:
  cli templates ls
  cli templates get <id>
  cli instances ls [--page N --size N]
  cli instances get <id>
  cli run --template <id> [--vars k=v,...] [--timeout D] [--no-wait]
  cli resume <id> [--node <nodeId>]
  cli pause <id> [--node <nodeId>]
  cli terminate <id> [--reason ...]

Global:
  --server <url>   restapi base URL (default `+defaultServer+`); 可置于子命令前后`)
}
