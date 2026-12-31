package denoise

/*
#cgo LDFLAGS: -lrnnoise -lm
#include <rnnoise.h>
*/
import "C"

import (
	"errors"
	"math"
)

const (
	rnnFactor = 6 // RNNoise works at 48 kHz
	rnnFrame  = hopLen * rnnFactor

	// lightDelay is how far the output lags the input, in 8 kHz samples: 20 ms in RNNoise and
	// 4 ms in the two resamplers.
	lightDelay = 160 + 2*tapsPerSide
)

// light cleans 8 kHz audio with RNNoise, a small recurrent network written in C.
type light struct {
	st   *C.DenoiseState
	up   *interpolator
	down *decimator
	wide [rnnFrame]float32
	dry  float32 // share of the original signal kept by the attenuation limit
	past *delayLine
	kept [hopLen]float32
}

func newLight(attnLimitDB float64) (*light, error) {
	if n := int(C.rnnoise_get_frame_size()); n != rnnFrame {
		return nil, errors.New("rnnoise: unexpected frame size")
	}
	st := C.rnnoise_create(nil)
	if st == nil {
		return nil, errors.New("rnnoise: out of memory")
	}
	return &light{
		st: st, up: newInterpolator(rnnFactor), down: newDecimator(rnnFactor),
		dry: dryShare(attnLimitDB), past: newDelayLine(lightDelay),
	}, nil
}

// hop writes hopLen cleaned samples to dst and returns how likely it is that someone speaks,
// from 0 to 1. dst and src may be the same.
func (l *light) hop(dst, src []float32) (voice float32) {
	l.past.process(l.kept[:], src[:hopLen])
	l.up.process(l.wide[:], src[:hopLen])
	for i := range l.wide {
		l.wide[i] *= 32768
	}
	p := (*C.float)(&l.wide[0])
	voice = float32(C.rnnoise_process_frame(l.st, p, p))
	for i := range l.wide {
		l.wide[i] /= 32768
	}
	l.down.process(dst[:hopLen], l.wide[:])
	if l.dry > 0 {
		for i, v := range l.kept {
			dst[i] = l.dry*v + (1-l.dry)*dst[i]
		}
	}
	return voice
}

func (l *light) release() {
	if l.st != nil {
		C.rnnoise_destroy(l.st)
		l.st = nil
	}
}

// dryShare is the part of the original signal that caps the attenuation at limitDB.
func dryShare(limitDB float64) float32 {
	if limitDB <= 0 {
		return 0
	}
	return float32(math.Pow(10, -limitDB/20))
}

// delayLine delays audio by a fixed number of samples.
type delayLine struct {
	buf []float32
	pos int
}

func newDelayLine(n int) *delayLine { return &delayLine{buf: make([]float32, n)} }

// process works in place: dst and src may be the same.
func (d *delayLine) process(dst, src []float32) {
	for i, v := range src {
		dst[i], d.buf[d.pos] = d.buf[d.pos], v
		d.pos = (d.pos + 1) % len(d.buf)
	}
}
