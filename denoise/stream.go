package denoise

import "math"

var (
	window     [winLen]float32
	cosT, sinT [winLen]float32
)

func init() {
	for i := range window {
		s := math.Sin(math.Pi / 2 * (float64(i) + 0.5) / hopLen)
		window[i] = float32(math.Sin(math.Pi / 2 * s * s))
		a := 2 * math.Pi * float64(i) / winLen
		cosT[i], sinT[i] = float32(math.Cos(a)), float32(math.Sin(a))
	}
}

// frames cuts audio into overlapping windows and puts it back together, one hop late.
type frames struct {
	in   [winLen]float32
	ola  [winLen]float32
	spec [2 * bins]float32
}

// push takes hopLen samples and computes the spectrum of the current window.
func (s *frames) push(src []float32) {
	copy(s.in[:hopLen], s.in[hopLen:])
	copy(s.in[hopLen:], src[:hopLen])
	s.analyse()
}

// pop turns the spectrum back into hopLen samples.
func (s *frames) pop(dst []float32) {
	s.synthesise()
	copy(dst[:hopLen], s.ola[:hopLen])
	copy(s.ola[:hopLen], s.ola[hopLen:])
	clear(s.ola[hopLen:])
}

// stream cleans 8 kHz audio with the large model, one hop (10 ms) at a time.
type stream struct {
	frames
	net   *network                              // nil passes audio through with the same delay
	dry   float32                               // share of the original signal kept by the attenuation limit
	delay [modelDelayHops + 1][2 * bins]float32 // past input spectra, aligned with the model output
	pos   int
}

// modelDelayHops is how many hops the model output lags its input.
const modelDelayHops = 4

func newStream(net *network, attnLimitDB float64) *stream {
	return &stream{net: net, dry: dryShare(attnLimitDB)}
}

// hop consumes hopLen samples and writes hopLen cleaned samples to dst.
// With bypass the model is skipped but the delay stays the same.
func (s *stream) hop(dst, src []float32, bypass bool) error {
	s.push(src)

	s.delay[s.pos] = s.spec
	s.pos = (s.pos + 1) % len(s.delay)
	past := &s.delay[s.pos]

	var err error
	if s.net != nil && !bypass {
		err = s.net.run(s.spec[:])
	}
	switch {
	case s.net == nil || bypass || err != nil:
		s.spec = *past
	case s.dry > 0:
		for i := range s.spec {
			s.spec[i] = s.dry*past[i] + (1-s.dry)*s.spec[i]
		}
	}

	s.pop(dst)
	return err
}

// analyse is a plain DFT: at 160 points it costs far less than the model does.
func (s *frames) analyse() {
	var w [winLen]float32
	for i := range w {
		w[i] = s.in[i] * window[i]
	}
	for k := range bins {
		var re, im float32
		p := 0
		for _, x := range w {
			re += x * cosT[p]
			im -= x * sinT[p]
			if p += k; p >= winLen {
				p -= winLen
			}
		}
		s.spec[2*k], s.spec[2*k+1] = re, im
	}
}

func (s *frames) synthesise() {
	for i := range winLen {
		sum := s.spec[0]
		if i%2 == 0 {
			sum += s.spec[2*(bins-1)]
		} else {
			sum -= s.spec[2*(bins-1)]
		}
		p := i
		for k := 1; k < bins-1; k++ {
			sum += 2 * (s.spec[2*k]*cosT[p] - s.spec[2*k+1]*sinT[p])
			if p += i; p >= winLen {
				p -= winLen
			}
		}
		s.ola[i] += sum / winLen * window[i]
	}
}
