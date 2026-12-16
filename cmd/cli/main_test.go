package main

import (
	"flag"
	"testing"
)

// TestParseScopeArgs_FlagAfterID 回归：pause/resume <id> --node <id> 中 --node 位于 id 之后。
// 标准库 flag 在第一个位置参数后停止解析，曾导致 --node 被忽略、退化为实例级暂停。
func TestParseScopeArgs_FlagAfterID(t *testing.T) {
	cases := []struct {
		name     string
		args     []string
		wantNode string
		wantID   string
	}{
		{"node after id", []string{"inst-1", "--node", "t1"}, "t1", "inst-1"},
		{"node before id", []string{"--node", "s1", "inst-1"}, "s1", "inst-1"},
		{"node equals form", []string{"inst-1", "--node=st1"}, "st1", "inst-1"},
		{"instance scope", []string{"inst-1"}, "", "inst-1"},
		{"double dash terminator", []string{"--node", "t1", "--", "inst-1"}, "t1", "inst-1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fs := flag.NewFlagSet("pause", flag.ContinueOnError)
			node := fs.String("node", "", "node scope")
			rest := parseScopeArgs(fs, tc.args)
			if len(rest) != 1 || rest[0] != tc.wantID {
				t.Fatalf("positional = %v, want [%s]", rest, tc.wantID)
			}
			if *node != tc.wantNode {
				t.Fatalf("node = %q, want %q", *node, tc.wantNode)
			}
		})
	}
}

func TestParseScopeArgs_ReasonWithSpace(t *testing.T) {
	fs := flag.NewFlagSet("terminate", flag.ContinueOnError)
	reason := fs.String("reason", "", "reason")
	rest := parseScopeArgs(fs, []string{"inst-1", "--reason", "manual stop"})
	if len(rest) != 1 || rest[0] != "inst-1" {
		t.Fatalf("positional = %v", rest)
	}
	if *reason != "manual stop" {
		t.Fatalf("reason = %q", *reason)
	}
}
