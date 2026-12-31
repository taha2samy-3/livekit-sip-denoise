package denoise

import "math"

// Dereverberation by weighted prediction error (WPE), in its recursive single-channel form.
//
// Each frequency bin learns how its own past leaks into the present, which is what a room
// does to a voice, and subtracts that prediction. The newest wpeDelay hops are left out of the
// prediction, so the voice itself and its early reflections stay.
//
// Method: Nakatani et al., "Speech Dereverberation Based on Variance-Normalized Delayed
// Linear Prediction", 2010.
const (
	wpeTaps   = 10    // past hops used to predict the tail
	wpeDelay  = 3     // hops kept out of the prediction (30 ms)
	wpeForget = 0.995 // about two seconds of memory
	wpeFloor  = 1e-7  // power below this counts as digital silence
	wpeMaxCov = 1e4   // restart the estimate when it stops being reliable
)

// reverbStage runs dereverb on 8 kHz audio. Its output is one hop late.
type reverbStage struct {
	frames
	d *dereverb
}

func newReverbStage() *reverbStage { return &reverbStage{d: newDereverb()} }

func (r *reverbStage) hop(dst, src []float32) {
	r.push(src)
	r.d.process(&r.spec)
	r.pop(dst)
}

type dereverb struct {
	bins [bins]wpeBin
	past [wpeTaps + wpeDelay][bins]complex128 // ring of input spectra
	pos  int                                  // where the current spectrum goes
}

type wpeBin struct {
	cov    [wpeTaps][wpeTaps]complex128 // inverse covariance of the past, Hermitian
	filter [wpeTaps]complex128
	power  float64
}

func newDereverb() *dereverb {
	d := &dereverb{}
	for k := range d.bins {
		d.bins[k].power = wpeFloor
		d.bins[k].reset()
	}
	return d
}

func (b *wpeBin) reset() {
	b.cov = [wpeTaps][wpeTaps]complex128{}
	for i := range b.cov {
		b.cov[i][i] = 1
	}
}

// process removes the predicted tail from spec (interleaved real, imaginary) in place.
func (d *dereverb) process(spec *[2 * bins]float32) {
	n := len(d.past)
	for k := range d.bins {
		x := complex(float64(spec[2*k]), float64(spec[2*k+1]))
		var w [wpeTaps]complex128
		for i := range w {
			w[i] = d.past[(d.pos-wpeDelay-i+2*n)%n][k]
		}
		y := d.bins[k].step(x, &w)
		spec[2*k], spec[2*k+1] = float32(real(y)), float32(imag(y))
		d.past[d.pos][k] = x
	}
	d.pos = (d.pos + 1) % n
}

func (b *wpeBin) step(x complex128, w *[wpeTaps]complex128) complex128 {
	y := x
	for i, v := range w {
		y -= conj(b.filter[i]) * v
	}
	px := abs2(x)
	b.power = max(0.5*b.power+0.5*px, wpeFloor)

	// In silence there is nothing to learn, and updating would let the estimate grow without limit.
	if b.power > wpeFloor {
		b.update(y, w)
	}

	// Taking reverb away never makes a bin louder.
	if py := abs2(y); py > px {
		y *= complex(math.Sqrt(px/py), 0)
	}
	return y
}

func (b *wpeBin) update(y complex128, w *[wpeTaps]complex128) {
	var num [wpeTaps]complex128
	den := wpeForget * b.power
	for i := range num {
		for j, v := range w {
			num[i] += b.cov[i][j] * v
		}
		den += real(conj(w[i]) * num[i])
	}
	inv := complex(1/den, 0)
	var trace float64
	for i := range num {
		gain := num[i] * inv
		b.filter[i] += gain * conj(y)
		for j := i; j < wpeTaps; j++ {
			c := (b.cov[i][j] - gain*conj(num[j])) * (1 / wpeForget)
			b.cov[i][j], b.cov[j][i] = c, conj(c)
		}
		b.cov[i][i] = complex(real(b.cov[i][i]), 0)
		trace += real(b.cov[i][i])
	}
	if !(trace > 0 && trace < wpeTaps*wpeMaxCov) { // also true for NaN
		b.reset()
		b.filter = [wpeTaps]complex128{}
	}
}

func conj(c complex128) complex128 { return complex(real(c), -imag(c)) }
func abs2(c complex128) float64    { return real(c)*real(c) + imag(c)*imag(c) }
