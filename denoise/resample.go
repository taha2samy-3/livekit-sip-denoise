package denoise

import "math"

const tapsPerSide = 16 // filter length on each side, in 8 kHz samples

// lowpass is a windowed-sinc filter that keeps the telephone band when changing between
// 8 kHz and factor*8 kHz. It has unity gain and an odd length.
func lowpass(factor int) []float32 {
	half := tapsPerSide * factor
	h := make([]float32, 2*half+1)
	var sum float64
	for i := range h {
		x := float64(i-half) / float64(factor)
		v := 1.0
		if x != 0 {
			v = math.Sin(math.Pi*x) / (math.Pi * x)
		}
		v *= 0.5 + 0.5*math.Cos(math.Pi*float64(i-half)/float64(half+1))
		h[i] = float32(v)
		sum += v
	}
	for i := range h {
		h[i] /= float32(sum)
	}
	return h
}

// decimator lowers the rate by factor, factor input samples per output sample.
type decimator struct {
	factor int
	h      []float32
	hist   []float32
}

func newDecimator(factor int) *decimator {
	h := lowpass(factor)
	return &decimator{factor: factor, h: h, hist: make([]float32, len(h)-1)}
}

func (d *decimator) process(dst, src []float32) {
	if d.factor == 1 {
		copy(dst, src)
		return
	}
	d.hist = append(d.hist, src...)
	for i := range dst {
		var sum float32
		for j, x := range d.hist[i*d.factor : i*d.factor+len(d.h)] {
			sum += x * d.h[j]
		}
		dst[i] = sum
	}
	n := copy(d.hist, d.hist[len(d.hist)-len(d.h)+1:])
	d.hist = d.hist[:n]
}

// interpolator raises the rate by factor, factor output samples per input sample.
type interpolator struct {
	factor int
	h      []float32
	hist   []float32
}

func newInterpolator(factor int) *interpolator {
	return &interpolator{factor: factor, h: lowpass(factor), hist: make([]float32, 2*tapsPerSide)}
}

func (p *interpolator) process(dst, src []float32) {
	if p.factor == 1 {
		copy(dst, src)
		return
	}
	p.hist = append(p.hist, src...)
	for i := range src {
		newest := i + 2*tapsPerSide
		for ph := range p.factor {
			var sum float32
			for j, t := newest, ph; t < len(p.h); j, t = j-1, t+p.factor {
				sum += p.hist[j] * p.h[t]
			}
			dst[i*p.factor+ph] = sum * float32(p.factor)
		}
	}
	n := copy(p.hist, p.hist[len(p.hist)-2*tapsPerSide:])
	p.hist = p.hist[:n]
}
