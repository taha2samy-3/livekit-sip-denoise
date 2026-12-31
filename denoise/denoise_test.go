package denoise

import (
	"encoding/binary"
	"math"
	"math/rand"
	"os"
	"testing"
	"time"

	msdk "github.com/livekit/media-sdk"
	"github.com/livekit/protocol/logger"
)

type sink struct {
	rate   int
	data   []int16
	sizes  map[int]int
	closed int
}

func (s *sink) String() string  { return "sink" }
func (s *sink) SampleRate() int { return s.rate }
func (s *sink) Close() error    { s.closed++; return nil }
func (s *sink) WriteSample(p msdk.PCM16Sample) error {
	s.data = append(s.data, p...)
	s.sizes[len(p)]++
	return nil
}

func speech(t testing.TB) []float32 {
	t.Helper()
	b, err := os.ReadFile("testdata/speech_8k.wav")
	if err != nil {
		t.Fatal(err)
	}
	b = b[44:]
	out := make([]float32, len(b)/2)
	for i := range out {
		out[i] = float32(int16(binary.LittleEndian.Uint16(b[2*i:]))) / 32768
	}
	return out
}

func addNoise(x []float32, snrDB float64) []float32 {
	r := rand.New(rand.NewSource(1))
	g := math.Sqrt(power(x) / math.Pow(10, snrDB/10))
	out := make([]float32, len(x))
	for i := range x {
		out[i] = x[i] + float32(g*r.NormFloat64())
	}
	return out
}

func power(x []float32) float64 {
	var s float64
	for _, v := range x {
		s += float64(v) * float64(v)
	}
	return s / float64(len(x))
}

// match finds the delay of y against ref and the scale-invariant SNR at that delay.
func match(ref, y []float32) (delay int, snr float64) {
	best := math.Inf(-1)
	for d := range 800 {
		var c float64
		for i := 0; i+d < len(y) && i < len(ref); i++ {
			c += float64(ref[i]) * float64(y[i+d])
		}
		if c > best {
			best, delay = c, d
		}
	}
	n := min(len(ref), len(y)-delay)
	ref, y = ref[:n], y[delay:delay+n]
	a := best / (power(ref) * float64(n))
	var sig, noise float64
	for i := range ref {
		s := a * float64(ref[i])
		sig += s * s
		noise += (float64(y[i]) - s) * (float64(y[i]) - s)
	}
	return delay, 10 * math.Log10(sig/noise)
}

func run(t testing.TB, s *stream, x []float32, bypass bool) []float32 {
	t.Helper()
	out := make([]float32, len(x)/hopLen*hopLen)
	for i := 0; i+hopLen <= len(x); i += hopLen {
		if err := s.hop(out[i:], x[i:], bypass); err != nil {
			t.Fatal(err)
		}
	}
	return out
}

func testFilter(t testing.TB) *Filter {
	t.Helper()
	cfg, _ := ConfigFromEnv()
	cfg.Mode = ModeFull
	if _, err := os.Stat(cfg.ModelPath); err != nil {
		t.Skip("no model: set SIP_DENOISE_MODEL and SIP_DENOISE_ONNXRUNTIME")
	}
	f, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func testStream(t testing.TB, f *Filter, limit float64) *stream {
	t.Helper()
	n, err := f.model.newNetwork()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(n.release)
	return newStream(n, limit)
}

func TestBypassOnlyDelays(t *testing.T) {
	x := speech(t)
	d, snr := match(x, run(t, newStream(nil, 0), x, true))
	if want := (modelDelayHops + 1) * hopLen; d != want || snr < 80 {
		t.Fatalf("delay %d samples (want %d), SNR %.1f dB", d, want, snr)
	}
}

func TestResampleKeepsSpeech(t *testing.T) {
	x := speech(t)
	down, up := newDecimator(6), newInterpolator(6)
	wide, out := make([]float32, hopLen*6), make([]float32, len(x)/hopLen*hopLen)
	for i := 0; i+hopLen <= len(x); i += hopLen {
		up.process(wide, x[i:i+hopLen])
		down.process(out[i:i+hopLen], wide)
	}
	if d, snr := match(x, out); d != 2*tapsPerSide || snr < 25 {
		t.Fatalf("delay %d samples, SNR %.1f dB", d, snr)
	}
}

func TestRemovesNoiseAndKeepsSpeech(t *testing.T) {
	f, x := testFilter(t), speech(t)
	noisy := addNoise(x, 5)
	_, before := match(x, noisy)
	d, after := match(x, run(t, testStream(t, f, 0), noisy, false))
	t.Logf("SNR %.1f -> %.1f dB, delay %d ms", before, after, d/8)
	if after < before+5 {
		t.Errorf("SNR went from %.1f to %.1f dB, want at least 5 dB better", before, after)
	}
	// The attenuation limit and the bypass rely on this alignment.
	if want := (modelDelayHops + 1) * hopLen; d < want-8 || d > want+8 {
		t.Errorf("model delay is %d samples, want about %d", d, want)
	}
	if _, clean := match(x, run(t, testStream(t, f, 0), x, false)); clean < 15 {
		t.Errorf("clean speech came out at %.1f dB", clean)
	}
}

func TestNoiseOnlyBecomesQuiet(t *testing.T) {
	f := testFilter(t)
	noise := make([]float32, 3*modelRate)
	r := rand.New(rand.NewSource(2))
	for i := range noise {
		noise[i] = float32(0.05 * r.NormFloat64())
	}
	drop := func(limit float64) float64 {
		y := run(t, testStream(t, f, limit), noise, false)
		return 10 * math.Log10(power(noise)/(power(y[modelRate:])+1e-12))
	}
	full, limited := drop(0), drop(12)
	t.Logf("noise lowered by %.1f dB, with a 12 dB limit by %.1f dB", full, limited)
	if full < 20 || limited < 9 || limited > 14 {
		t.Errorf("noise lowered by %.1f dB, with a 12 dB limit by %.1f dB", full, limited)
	}
}

func TestWriterKeepsFrameSizes(t *testing.T) {
	f := testFilter(t)
	for _, tc := range []struct{ rate, frame int }{{48000, 960}, {48000, 480}, {16000, 320}, {8000, 160}, {48000, 700}} {
		s := &sink{rate: tc.rate, sizes: map[int]int{}}
		w := f.Processor(nil, "test", logger.GetLogger())(s)
		for range 50 {
			if err := w.WriteSample(make(msdk.PCM16Sample, tc.frame)); err != nil {
				t.Fatal(err)
			}
		}
		_, _ = w.Close(), w.Close()
		if len(s.sizes) != 1 || s.sizes[tc.frame] != 50 || s.closed != 1 {
			t.Errorf("%+v: got frames %v, closed %d times", tc, s.sizes, s.closed)
		}
		if err := w.WriteSample(make(msdk.PCM16Sample, tc.frame)); err != nil {
			t.Errorf("write after close: %v", err)
		}
	}
}

func TestOffByEnv(t *testing.T) {
	t.Setenv("SIP_DENOISE", "false")
	cfg, _ := ConfigFromEnv()
	f, err := New(cfg)
	if err != nil || f != nil || f.Processor(nil, "x", logger.GetLogger()) != nil {
		t.Fatal("the filter must do nothing when it is off")
	}
}

func TestOverloadPausesAndResumes(t *testing.T) {
	g := loadGuard{limit: 8 * time.Millisecond, pause: 3 * time.Second}
	started := false
	for range 400 {
		started = started || g.add(3*hopDur)
	}
	if !started {
		t.Fatal("no pause under overload")
	}
	n := 0
	for g.skip() {
		n++
	}
	if want := 300; n != want {
		t.Errorf("paused for %d hops, want %d", n, want)
	}
	if g.add(time.Millisecond) {
		t.Error("paused again without load")
	}
}

func BenchmarkHop(b *testing.B) {
	f, x := testFilter(b), speech(b)
	s := testStream(b, f, 0)
	out := make([]float32, hopLen)
	for i := range b.N {
		p := i * hopLen % (len(x) - hopLen)
		_ = s.hop(out, x[p:], false)
	}
}
