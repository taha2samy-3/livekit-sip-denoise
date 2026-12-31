package denoise

import "time"

const (
	voiceLevel = 0.5 // voice probability that brings in the large model
	voiceHold  = 20  // hops it stays after the last voice (200 ms)

	largeDelay = (modelDelayHops + 1) * hopLen
)

// cleaner is the filter of one caller, at 8 kHz and one hop (10 ms) at a time:
//
//	audio ─► reverb removal (optional) ─┬─► small model ─► delay ─┬─► out
//	                                    └─► large model ──────────┘
//
// The small model always runs. It costs little, tells when someone speaks, and its output is
// used whenever the large model is resting, paused or not wanted.
type cleaner struct {
	mode  Mode
	rev   *reverbStage // nil when reverb removal is off
	small *light
	large *stream // nil in light mode
	wait  *delayLine
	load  loadGuard

	hold   int
	share  float32 // of the large model in the output, 0 to 1
	failed bool

	hops, largeHops uint64
	quiet, clean    [hopLen]float32
}

// hop cleans buf in place. It reports when the large model had to pause and the error that
// stopped it for good; the audio is usable either way.
func (c *cleaner) hop(buf []float32) (paused bool, err error) {
	c.hops++
	if c.rev != nil {
		c.rev.hop(buf, buf)
	}
	voice := c.small.hop(c.quiet[:], buf)
	if c.large == nil {
		copy(buf, c.quiet[:])
		return false, nil
	}
	c.wait.process(c.quiet[:], c.quiet[:])

	if voice > voiceLevel {
		c.hold = voiceHold + 1
	} else if c.hold > 0 {
		c.hold--
	}
	resting := c.load.skip()
	use := !c.failed && !resting && (c.mode == ModeFull || c.hold > 0)

	start := time.Now()
	if err = c.large.hop(c.clean[:], buf, !use); err != nil {
		c.failed, use = true, false
	}
	if use {
		c.largeHops++
		paused = c.load.add(time.Since(start))
	}

	// Change over within one hop, so there is no click.
	var target float32
	if use {
		target = 1
	}
	step := (target - c.share) / hopLen
	for i := range hopLen {
		c.share += step
		buf[i] = c.share*c.clean[i] + (1-c.share)*c.quiet[i]
	}
	c.share = target
	return paused, err
}

func (c *cleaner) release() {
	c.small.release()
	if c.large != nil && c.large.net != nil {
		c.large.net.release()
	}
}

// loadGuard pauses the large model when a hop takes about as long as the audio it covers.
// Slightly noisier audio is better than late audio.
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
