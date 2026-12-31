package denoise

import (
	"testing"
	"time"

	"github.com/livekit/protocol/livekit"
	"github.com/livekit/protocol/logger"
)

func TestConfigDefaults(t *testing.T) {
	for _, k := range []string{"SIP_DENOISE", "SIP_DENOISE_MODE", "SIP_DENOISE_PER_NUMBER", "SIP_DENOISE_MAX_CALLS", "SIP_DEREVERB",
		"SIP_DENOISE_ATTN_LIMIT_DB", "SIP_DENOISE_MAX_LOAD", "SIP_DENOISE_PAUSE"} {
		t.Setenv(k, "")
	}
	c, errs := ConfigFromEnv()
	c.ModelPath, c.LibraryPath = "", ""
	if want := (Config{Enabled: true, Mode: ModeLight, MaxLoad: 80, Pause: 10 * time.Second}); c != want || len(errs) != 0 {
		t.Fatalf("got %+v %v, want %+v", c, errs, want)
	}
}

func TestConfigValues(t *testing.T) {
	for _, tc := range []struct {
		name, value string
		ok          bool
		get         func(Config) any
		want        any
	}{
		{"SIP_DENOISE", "false", true, func(c Config) any { return c.Enabled }, false},
		{"SIP_DENOISE", "maybe", false, func(c Config) any { return c.Enabled }, true},
		{"SIP_DENOISE_MODE", "balanced", true, func(c Config) any { return c.Mode }, ModeBalanced},
		{"SIP_DENOISE_MODE", "best", false, func(c Config) any { return c.Mode }, ModeLight},
		{"SIP_DENOISE_PER_NUMBER", "true", true, func(c Config) any { return c.PerNumber }, true},
		{"SIP_DENOISE_MAX_CALLS", "2", true, func(c Config) any { return c.MaxCalls }, 2},
		{"SIP_DENOISE_MAX_CALLS", "-1", false, func(c Config) any { return c.MaxCalls }, 0},
		{"SIP_DEREVERB", "true", true, func(c Config) any { return c.Dereverb }, true},
		{"SIP_DENOISE_ATTN_LIMIT_DB", "15", true, func(c Config) any { return c.AttnLimitDB }, 15.0},
		{"SIP_DENOISE_ATTN_LIMIT_DB", "NaN", false, func(c Config) any { return c.AttnLimitDB }, 0.0},
		{"SIP_DENOISE_MAX_LOAD", "50", true, func(c Config) any { return c.MaxLoad }, 50.0},
		{"SIP_DENOISE_MAX_LOAD", "500", false, func(c Config) any { return c.MaxLoad }, 80.0},
		{"SIP_DENOISE_PAUSE", "30s", true, func(c Config) any { return c.Pause }, 30 * time.Second},
		{"SIP_DENOISE_PAUSE", "30", false, func(c Config) any { return c.Pause }, 10 * time.Second},
	} {
		t.Run(tc.name+"="+tc.value, func(t *testing.T) {
			t.Setenv(tc.name, tc.value)
			c, errs := ConfigFromEnv()
			if got := tc.get(c); got != tc.want || (len(errs) == 0) != tc.ok {
				t.Errorf("got %v %v, want %v, valid %v", got, errs, tc.want, tc.ok)
			}
		})
	}
}

func TestPerNumber(t *testing.T) {
	f := &Filter{cfg: Config{PerNumber: true}}
	if f.Processor(nil, "x", logger.GetLogger()) != nil {
		t.Error("filtered a number without krisp_enabled")
	}
	if f.Processor([]livekit.SIPFeature{livekit.SIPFeature_KRISP_ENABLED}, "x", logger.GetLogger()) == nil {
		t.Error("did not filter a number with krisp_enabled")
	}
}

func TestMaxCalls(t *testing.T) {
	f := testFilter(t)
	f.cfg.MaxCalls = 1
	open := func() (large bool, closeCall func()) {
		s := &sink{rate: 8000, sizes: map[int]int{}}
		w := f.Processor(nil, "x", logger.GetLogger())(s)
		return w.(*writer).c.large != nil, func() { _, _ = w.Close(), w.Close() }
	}
	first, closeFirst := open()
	second, closeSecond := open()
	closeSecond()
	third, _ := open()
	closeFirst()
	fourth, closeFourth := open()
	closeFourth()
	if !first || second || third || !fourth || f.active.Load() != 0 {
		t.Errorf("large model used: %v %v %v %v, still counted: %d", first, second, third, fourth, f.active.Load())
	}
}
