package main

import (
	"testing"
	"time"

	"go-wrkflow/app/vipex.cc/wkf/v1"
	"go-wrkflow/util/ext"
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

// 分段等待下暂停即时生效：暂停期间不推进剩余时长，恢复后继续并最终返回。
func TestSleepRun_PauseResume(t *testing.T) {
	ctx := ext.New(nil)
	done := make(chan error, 1)
	start := time.Now()
	go func() {
		_, err := sleepRun(ctx, v1.Act{Params: map[string]any{"duration": "400ms"}}, nil)
		done <- err
	}()

	time.Sleep(100 * time.Millisecond)
	ctx.Pause()
	pausedAt := time.Since(start)

	select {
	case err := <-done:
		t.Fatalf("sleep finished while paused: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	// 暂停时不应提前收敛，且已等待时长明显小于暂停加观察窗口。
	if elapsed := time.Since(start); elapsed < pausedAt+250*time.Millisecond {
		t.Fatalf("elapsed %v unexpected", elapsed)
	}

	ctx.Resume()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("err = %v, want nil", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("sleep did not finish after resume")
	}
}
