package denoise

import (
	"math"
	"testing"

	"github.com/livekit/protocol/logger"
)

// call is speech with a pause of the same length after it, in noise.
func call(t testing.TB) (ref, noisy []float32) {
	x := speech(t)
	x = x[:min(len(x), 3*modelRate)]
	ref = append(append([]float32{}, x...), make([]float32, len(x))...)
	return ref, addNoise(ref, 10)
}

func testCleaner(t testing.TB, mode Mode) *cleaner {
	t.Helper()
	f := &Filter{cfg: Config{Mode: ModeLight}}
	if mode != ModeLight {
		f = testFilter(t)
		f.cfg.Mode = mode
		f.cfg.MaxLoad = 1e6 // a slow test machine must not change the result
	}
	c, err := f.newCleaner(logger.GetLogger())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.release)
	return c
}

func clean(t testing.TB, c *cleaner, x []float32) []float32 {
	t.Helper()
	out := append([]float32{}, x[:len(x)/hopLen*hopLen]...)
	for i := 0; i < len(out); i += hopLen {
		if _, err := c.hop(out[i : i+hopLen]); err != nil {
			t.Fatal(err)
		}
	}
	return out
}

func TestModes(t *testing.T) {
	ref, noisy := call(t)
	_, before := match(ref, noisy)
	pause := func(x []float32) float64 { return 10 * math.Log10(power(x[len(x)*3/4:])+1e-12) }
	for _, tc := range []struct {
		mode           Mode
		delay          int
		better         float64 // dB, at least
		minUse, maxUse uint64  // percent of the time the large model runs
	}{
		{ModeLight, lightDelay, 1, 0, 0},
		{ModeBalanced, largeDelay, 4, 25, 75},
		{ModeFull, largeDelay, 4, 100, 100},
	} {
		t.Run(string(tc.mode), func(t *testing.T) {
			c := testCleaner(t, tc.mode)
			y := clean(t, c, noisy)
			d, after := match(ref, y)
			use := 100 * c.largeHops / c.hops
			quieter := pause(noisy) - pause(y)
			t.Logf("SNR %.1f -> %.1f dB, delay %d ms, pauses %.0f dB quieter, large model %d%%", before, after, d/8, quieter, use)
			if d < tc.delay-8 || d > tc.delay+8 {
				t.Errorf("delay is %d samples, want about %d", d, tc.delay)
			}
			if after < before+tc.better || quieter < 15 {
				t.Errorf("not clean enough")
			}
			if use < tc.minUse || use > tc.maxUse {
				t.Errorf("large model ran %d%% of the time, want %d to %d", use, tc.minUse, tc.maxUse)
			}
		})
	}
}

// When the large model pauses, the small one takes over without a gap or a shift.
func TestPauseFallsBackToLight(t *testing.T) {
	ref, noisy := call(t)
	c := testCleaner(t, ModeFull)
	c.load.left = math.MaxInt
	d, snr := match(ref, clean(t, c, noisy))
	if c.largeHops != 0 || d < largeDelay-8 || d > largeDelay+8 {
		t.Errorf("large model ran %d hops, delay %d samples", c.largeHops, d)
	}
	if _, before := match(ref, noisy); snr < before+1 {
		t.Errorf("SNR went from %.1f to %.1f dB", before, snr)
	}
}

func TestLightLimit(t *testing.T) {
	_, noisy := call(t)
	drop := func(limit float64) float64 {
		l, err := newLight(limit)
		if err != nil {
			t.Fatal(err)
		}
		defer l.release()
		y := make([]float32, len(noisy))
		for i := 0; i+hopLen <= len(noisy); i += hopLen {
			l.hop(y[i:], noisy[i:])
		}
		n := len(noisy) * 3 / 4
		return 10 * math.Log10(power(noisy[n:])/(power(y[n:])+1e-12))
	}
	full, limited := drop(0), drop(12)
	t.Logf("pause lowered by %.1f dB, with a 12 dB limit by %.1f dB", full, limited)
	if full < 20 || limited < 9 || limited > 14 {
		t.Error("the limit does not hold")
	}
}

func TestMissingModelMeansLight(t *testing.T) {
	f, err := New(Config{Enabled: true, Mode: ModeFull, ModelPath: "/none.onnx", LibraryPath: "/none.so"})
	if err == nil || f == nil || f.cfg.Mode != ModeLight || f.model != nil {
		t.Fatalf("got %+v, %v", f, err)
	}
}

func BenchmarkModes(b *testing.B) {
	_, noisy := call(b)
	for _, m := range []Mode{ModeLight, ModeBalanced, ModeFull} {
		b.Run(string(m), func(b *testing.B) {
			c := testCleaner(b, m)
			buf := make([]float32, hopLen)
			for i := range b.N {
				p := i * hopLen % (len(noisy) - hopLen)
				copy(buf, noisy[p:])
				_, _ = c.hop(buf)
			}
		})
	}
}
