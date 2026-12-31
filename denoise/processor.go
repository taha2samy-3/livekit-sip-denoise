package denoise

import (
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	msdk "github.com/livekit/media-sdk"
	"github.com/livekit/protocol/livekit"
	"github.com/livekit/protocol/logger"
)

const hopDur = 10 * time.Millisecond

// Filter hands out one cleaner per call. A nil Filter is valid and does nothing.
type Filter struct {
	cfg    Config
	model  *Model
	active atomic.Int64 // callers being filtered now
}

// New loads the model. It returns nil without an error when the filter is turned off.
func New(cfg Config) (*Filter, error) {
	if !cfg.Enabled {
		return nil, nil
	}
	m, err := Load(cfg.ModelPath, cfg.LibraryPath)
	if err != nil {
		return nil, err
	}
	return &Filter{cfg: cfg, model: m}, nil
}

// Start is New for service start-up: a filter that cannot load is logged, and calls go on
// without it.
func Start(log logger.Logger) *Filter {
	cfg, errs := ConfigFromEnv()
	for _, err := range errs {
		log.Warnw("noise filter setting ignored", err)
	}
	f, err := New(cfg)
	switch {
	case err != nil:
		log.Errorw("noise filter is off: it could not be loaded", err)
	case f == nil:
		log.Infow("noise filter is off")
	default:
		log.Infow("noise filter is on", "model", cfg.ModelPath, "perNumber", cfg.PerNumber,
			"maxCalls", cfg.MaxCalls, "dereverb", cfg.Dereverb, "attnLimitDB", cfg.AttnLimitDB,
			"maxLoad", cfg.MaxLoad, "pause", cfg.Pause)
	}
	return f
}

// Processor returns the media processor of one call, or nil when the call is not filtered.
// The features come from the trunk, the dispatch rule or the outbound call request.
func (f *Filter) Processor(features []livekit.SIPFeature, callID string, log logger.Logger) msdk.PCM16Processor {
	if f == nil || f.cfg.PerNumber && !slices.Contains(features, livekit.SIPFeature_KRISP_ENABLED) {
		return nil
	}
	return func(w msdk.PCM16Writer) msdk.PCM16Writer {
		if !f.acquire() {
			log.Infow("noise filter is off for this call: SIP_DENOISE_MAX_CALLS reached",
				"callID", callID, "maxCalls", f.cfg.MaxCalls)
			return w
		}
		out, err := f.newWriter(w, log.WithValues("callID", callID))
		if err != nil {
			f.release()
			log.Errorw("noise filter is off for this call", err, "callID", callID)
			return w
		}
		return out
	}
}

// acquire takes one of the MaxCalls places.
func (f *Filter) acquire() bool {
	if n := f.active.Add(1); f.cfg.MaxCalls > 0 && n > int64(f.cfg.MaxCalls) {
		f.active.Add(-1)
		return false
	}
	return true
}

func (f *Filter) release() { f.active.Add(-1) }

func (f *Filter) newWriter(w msdk.PCM16Writer, log logger.Logger) (*writer, error) {
	rate := w.SampleRate()
	if rate < modelRate || rate%modelRate != 0 {
		return nil, fmt.Errorf("sample rate %d is not a multiple of %d", rate, modelRate)
	}
	net, err := f.model.newNetwork()
	if err != nil {
		return nil, err
	}
	factor := rate / modelRate
	s := newStream(net, f.cfg.AttnLimitDB)
	if f.cfg.Dereverb {
		s.rev = newDereverb()
	}
	return &writer{
		w: w, log: log, net: net, block: hopLen * factor, done: f.release,
		load: loadGuard{
			limit: time.Duration(f.cfg.MaxLoad / 100 * float64(hopDur)),
			pause: f.cfg.Pause,
		},
		s: s, down: newDecimator(factor), up: newInterpolator(factor),
		wide: make([]float32, hopLen*factor),
	}, nil
}

// writer cleans what is written to it and passes on chunks of the same size.
type writer struct {
	w     msdk.PCM16Writer
	log   logger.Logger
	block int    // samples in one hop at the outer rate
	done  func() // gives the place back

	mu     sync.Mutex
	closed bool
	net    *network
	s      *stream
	down   *decimator
	up     *interpolator
	in     []int16
	out    []int16
	wide   []float32
	narrow [hopLen]float32
	load   loadGuard
	hops   uint64
	failed atomic.Bool
}

func (d *writer) String() string {
	return fmt.Sprintf("Denoise(%d) -> %s", d.SampleRate(), d.w.String())
}
func (d *writer) SampleRate() int { return d.w.SampleRate() }

func (d *writer) WriteSample(sample msdk.PCM16Sample) error {
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return nil
	}
	d.in = append(d.in, sample...)
	used := 0
	for ; len(d.in)-used >= d.block; used += d.block {
		d.hop(d.in[used : used+d.block])
	}
	d.in = d.in[:copy(d.in, d.in[used:])]

	// The next writer expects the frame size it was given. Until enough audio is ready,
	// silence goes first; that happens only for frames that are not a multiple of 10 ms.
	res := make(msdk.PCM16Sample, len(sample))
	missing := max(0, len(sample)-len(d.out))
	n := copy(res[missing:], d.out)
	d.out = d.out[:copy(d.out, d.out[n:])]
	d.mu.Unlock()
	return d.w.WriteSample(res)
}

func (d *writer) hop(in []int16) {
	for i, v := range in {
		d.wide[i] = float32(v) / 32768
	}
	d.down.process(d.narrow[:], d.wide)
	bypass := d.failed.Load() || d.load.skip()
	start := time.Now()
	err := d.s.hop(d.narrow[:], d.narrow[:], bypass)
	if err != nil {
		d.failed.Store(true)
		d.log.Errorw("noise filter failed, the call goes on without it", err)
	}
	if !bypass && d.load.add(time.Since(start)) {
		d.log.Warnw("noise filter paused: the CPU cannot keep up", nil, "pause", d.load.pause)
	}
	d.hops++
	d.up.process(d.wide, d.narrow[:])
	for _, v := range d.wide {
		d.out = append(d.out, toInt16(v))
	}
}

func (d *writer) Close() error {
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return nil
	}
	d.closed = true
	d.net.release()
	d.done()
	d.log.Infow("noise filter closed", "seconds", float64(d.hops)*hopDur.Seconds(),
		"avgHopMs", float64(d.load.avg)/float64(time.Millisecond), "pauses", d.load.pauses)
	d.mu.Unlock()
	return d.w.Close()
}

func toInt16(v float32) int16 {
	v *= 32768
	switch {
	case v >= 32767:
		return 32767
	case v <= -32768:
		return -32768
	case v >= 0:
		return int16(v + 0.5)
	default:
		return int16(v - 0.5)
	}
}

// loadGuard pauses the filter when a hop takes about as long as the audio it covers.
// Noisy audio is better than late audio.
type loadGuard struct {
	limit  time.Duration // longest acceptable average hop
	pause  time.Duration
	avg    time.Duration
	left   int // hops left in the current pause
	pauses int
}

func (g *loadGuard) skip() bool {
	if g.left == 0 {
		return false
	}
	g.left--
	return true
}

// add records the time of one hop and reports whether a pause starts.
func (g *loadGuard) add(d time.Duration) bool {
	g.avg += (d - g.avg) / 50
	if g.avg < g.limit {
		return false
	}
	g.avg = 0
	g.left = int(g.pause / hopDur)
	g.pauses++
	return true
}
