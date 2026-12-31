package denoise

import (
	"math"
	"math/rand"
	"testing"
)

// room adds a decaying tail to x: reverb time rt60 seconds, reverb as strong as the voice.
// It returns the voice with its first 30 ms of reflections, and the full reverberant signal.
func room(x []float32, rt60 float64) (early, full []float32) {
	r := rand.New(rand.NewSource(3))
	h := make([]float64, int(rt60*modelRate))
	var e float64
	for i := 40; i < len(h); i++ {
		h[i] = r.NormFloat64() * math.Pow(10, -3*float64(i)/float64(len(h)))
		e += h[i] * h[i]
	}
	for i := range h {
		h[i] /= math.Sqrt(e)
	}
	h[0] = 1
	early, full = make([]float32, len(x)), make([]float32, len(x))
	for n := range x {
		var a, b float64
		for i := 0; i < len(h) && i <= n; i++ {
			b += h[i] * float64(x[n-i])
			if i <= 240 {
				a = b
			}
		}
		early[n], full[n] = float32(a/4), float32(b/4)
	}
	return early, full
}

func passDereverb(t testing.TB, x []float32) []float32 {
	t.Helper()
	s := newStream(nil, 0)
	d := newDereverb()
	out := make([]float32, len(x)/hopLen*hopLen)
	for i := 0; i+hopLen <= len(x); i += hopLen {
		copy(s.in[:hopLen], s.in[hopLen:])
		copy(s.in[hopLen:], x[i:i+hopLen])
		s.analyse()
		d.process(&s.spec)
		s.synthesise()
		copy(out[i:], s.ola[:hopLen])
		copy(s.ola[:hopLen], s.ola[hopLen:])
		clear(s.ola[hopLen:])
	}
	return out
}

func TestDereverbLowersReverbAndKeepsDrySpeech(t *testing.T) {
	x := speech(t)
	early, full := room(x, 0.6)
	_, before := match(early, full)
	_, after := match(early, passDereverb(t, full))
	_, dry := match(x, passDereverb(t, x))
	t.Logf("voice to reverb %.1f -> %.1f dB, dry speech kept at %.1f dB", before, after, dry)
	if after < before+1 {
		t.Errorf("voice to reverb went from %.1f to %.1f dB", before, after)
	}
	if dry < 8 {
		t.Errorf("dry speech came out at %.1f dB", dry)
	}
}

// A long call has silence, sudden loud parts and noise. The estimate has to survive all of it.
func TestDereverbStaysStable(t *testing.T) {
	d, r := newDereverb(), rand.New(rand.NewSource(4))
	var spec, in [2 * bins]float32
	for hop := range 60000 { // ten minutes
		var g float64
		switch hop / 1000 % 5 {
		case 1:
			g = 1e-5
		case 2:
			g = 60
		case 3:
			g = 0.01
		}
		for i := range in {
			in[i] = float32(g * r.NormFloat64())
		}
		spec = in
		d.process(&spec)
		for k := range bins {
			pi := in[2*k]*in[2*k] + in[2*k+1]*in[2*k+1]
			po := spec[2*k]*spec[2*k] + spec[2*k+1]*spec[2*k+1]
			if !(po <= pi*1.001+1e-20) {
				t.Fatalf("hop %d bin %d: power %g became %g", hop, k, pi, po)
			}
		}
	}
	for k := range d.bins {
		for i := range wpeTaps {
			if v := real(d.bins[k].cov[i][i]); !(v > 0 && v < wpeTaps*wpeMaxCov) {
				t.Fatalf("bin %d: covariance %g", k, v)
			}
		}
	}
}

func BenchmarkDereverb(b *testing.B) {
	d, r := newDereverb(), rand.New(rand.NewSource(5))
	var spec [2 * bins]float32
	for range b.N {
		for i := range spec {
			spec[i] = float32(r.NormFloat64())
		}
		d.process(&spec)
	}
}
