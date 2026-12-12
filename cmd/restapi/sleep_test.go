package main

import (
	"testing"
	"time"

	"vipex.cc/wkf/app/vipex.cc/wkf/v1"
	"vipex.cc/wkf/util/ext"
)

func TestSleepDuration(t *testing.T) {
	cases := []struct {
		name string
		act  v1.Act
		want time.Duration
	}{
		{"duration 字符串", v1.Act{Params: map[string]any{"duration": "60s"}}, 60 * time.Second},
		{"delay 字符串", v1.Act{Params: map[string]any{"delay": "1500ms"}}, 1500 * time.Millisecond},
		{"seconds 数值", v1.Act{Params: map[string]any{"seconds": 2}}, 2 * time.Second},
		{"非法值归零", v1.Act{Params: map[string]any{"duration": "bogus"}}, 0},
		{"nil 参数归零", v1.Act{}, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if d := sleepDuration(c.act.Params); d != c.want {
				t.Fatalf("duration = %v, want %v", d, c.want)
			}
		})
	}
}

func TestSleepRun_Success(t *testing.T) {
	ctx := ext.New(nil)
	out, err := sleepRun(ctx, v1.Act{Params: map[string]any{"duration": "20ms"}}, nil)
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if got := out["slept_ms"].(int64); got < 20 {
		t.Fatalf("slept_ms = %d, want >= 20", got)
	}
}

func TestSleepRun_Cancelled(t *testing.T) {
	ctx := ext.New(nil)
	ctx.Cancel()
	start := time.Now()
	_, err := sleepRun(ctx, v1.Act{Params: map[string]any{"duration": "500ms"}}, nil)
	if err == nil {
		t.Fatal("want cancel error, got nil")
	}
	if elapsed := time.Since(start); elapsed > 200*time.Millisecond {
		t.Fatalf("should be interrupted quickly, elapsed %v", elapsed)
	}
}
