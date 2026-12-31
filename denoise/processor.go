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
	model  *Model       // the large model, nil in light mode
	active atomic.Int64 // callers using the large model now
}

// New returns nil without an error when the filter is turned off. When the large model cannot
// load it returns the error together with a filter that works in light mode.
func New(cfg Config) (*Filter, error) {
	if !cfg.Enabled {
		return nil, nil
	}
	f := &Filter{cfg: cfg}
	if cfg.Mode == ModeLight {
		return f, nil
	}
	m, err := Load(cfg.ModelPath, cfg.LibraryPath)
	if err != nil {
		f.cfg.Mode = ModeLight
		return f, err
	}
	f.model = m
	return f, nil
}

// Start is New for service start-up, with the settings from the environment.
func Start(log logger.Logger) *Filter {
	cfg, errs := ConfigFromEnv()
	for _, err := range errs {
		log.Warnw("noise filter setting ignored", err)
	}
	f, err := New(cfg)
	if err != nil {
		log.Errorw("noise filter: the large model could not be loaded, using light mode", err, "mode", cfg.Mode)
	}
	if f == nil {
		log.Infow("noise filter is off")
		return nil
	}
	cfg = f.cfg
	log.Infow("noise filter is on", "mode", cfg.Mode, "perNumber", cfg.PerNumber, "maxCalls", cfg.MaxCalls,
		"dereverb", cfg.Dereverb, "attnLimitDB", cfg.AttnLimitDB, "maxLoad", cfg.MaxLoad, "pause", cfg.Pause)
	return f
}

// Processor returns the media processor of one call, or nil when the call is not filtered.
// The features come from the trunk, the dispatch rule or the outbound call request.
func (f *Filter) Processor(features []livekit.SIPFeature, callID string, log logger.Logger) msdk.PCM16Processor {
	if f == nil || f.cfg.PerNumber && !slices.Contains(features, livekit.SIPFeature_KRISP_ENABLED) {
		return nil
	}
	return func(w msdk.PCM16Writer) msdk.PCM16Writer {
		out, err := f.newWriter(w, log.WithValues("callID", callID))
		if err != nil {
			log.Errorw("noise filter is off for this call", err, "callID", callID)
			return w
		}
		return out
	}
}

// acquire takes one of the MaxCalls places for the large model.
func (f *Filter) acquire() bool {
	if n := f.active.Add(1); f.cfg.MaxCalls > 0 && n > int64(f.cfg.MaxCalls) {
		f.active.Add(-1)
		return false
	}
	return true
}

func (f *Filter) release() { f.active.Add(-1) }

func (f *Filter) newCleaner(log logger.Logger) (*cleaner, error) {
	small, err := newLight(f.cfg.AttnLimitDB)
	if err != nil {
		return nil, err
	}
	c := &cleaner{mode: ModeLight, small: small}
	if f.cfg.Dereverb {
		c.rev = newReverbStage()
	}
	if f.model == nil {
		return c, nil
	}
	if !f.acquire() {
		log.Infow("noise filter uses light mode for this call: SIP_DENOISE_MAX_CALLS reached",
			"maxCalls", f.cfg.MaxCalls)
		return c, nil
	}
	net, err := f.model.newNetwork()
	if err != nil {
		f.release()
		log.Errorw("noise filter uses light mode for this call", err)
		return c, nil
	}
	c.mode = f.cfg.Mode
	c.large = newStream(net, f.cfg.AttnLimitDB)
	c.wait = newDelayLine(largeDelay - lightDelay)
	c.load = loadGuard{
		limit: time.Duration(f.cfg.MaxLoad / 100 * float64(hopDur)),
		pause: f.cfg.Pause,
	}
	return c, nil
}

func (f *Filter) newWriter(w msdk.PCM16Writer, log logger.Logger) (*writer, error) {
	rate := w.SampleRate()
	if rate < modelRate || rate%modelRate != 0 {
		return nil, fmt.Errorf("sample rate %d is not a multiple of %d", rate, modelRate)
	}
	c, err := f.newCleaner(log)
	if err != nil {
		return nil, err
	}
	factor := rate / modelRate
	return &writer{
		w: w, log: log, f: f, c: c, block: hopLen * factor,
		down: newDecimator(factor), up: newInterpolator(factor), wide: make([]float32, hopLen*factor),
	}, nil
}

// writer cleans what is written to it and passes on chunks of the same size.
type writer struct {
	w     msdk.PCM16Writer
	log   logger.Logger
	f     *Filter
	block int // samples in one hop at the outer rate

	mu     sync.Mutex
	closed bool
	c      *cleaner
	down   *decimator
	up     *interpolator
	in     []int16
	out    []int16
	wide   []float32
	narrow [hopLen]float32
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
	paused, err := d.c.hop(d.narrow[:])
	if err != nil {
		d.log.Errorw("noise filter: the large model failed, using light mode", err)
	}
	if paused {
		d.log.Warnw("noise filter paused the large model: the CPU cannot keep up", nil, "pause", d.f.cfg.Pause)
	}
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
	d.c.release()
	kv := []any{"mode", d.c.mode, "seconds", float64(d.c.hops) * hopDur.Seconds()}
	if d.c.large != nil {
		d.f.release()
		kv = append(kv, "largeModelPercent", 100*d.c.largeHops/max(d.c.hops, 1),
			"avgHopMs", float64(d.c.load.avg)/float64(time.Millisecond), "pauses", d.c.load.pauses)
	}
	d.log.Infow("noise filter closed", kv...)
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
