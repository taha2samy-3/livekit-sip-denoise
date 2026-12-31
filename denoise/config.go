// Package denoise removes background noise from phone audio.
//
// It has two models: RNNoise, which is small and cheap, and DPDFNet, which is large and cleaner.
// Audio is handled at 8 kHz, the bandwidth of a G.711 call. Each caller gets its own state; the
// loaded large model is shared.
package denoise

import (
	"fmt"
	"math"
	"os"
	"strconv"
	"time"
)

const (
	// DefaultModelPath is where the container image keeps the large model.
	DefaultModelPath = "/usr/share/livekit-sip/dpdfnet2_8khz.onnx"

	defaultMaxLoad = 80 // percent of real time
	defaultPause   = 10 * time.Second
)

// Mode says how much CPU the filter may spend on quality.
type Mode string

const (
	ModeLight    Mode = "light"    // small model only
	ModeBalanced Mode = "balanced" // large model while the caller speaks, small model otherwise
	ModeFull     Mode = "full"     // large model all the time
)

func parseMode(s string) (Mode, error) { return Mode(s), nil }

func (m Mode) valid() bool { return m == ModeLight || m == ModeBalanced || m == ModeFull }

// Config is read from the environment, so the upstream config file stays unchanged.
// The README explains each variable.
type Config struct {
	Enabled bool
	Mode    Mode
	// PerNumber filters only calls whose trunk or dispatch rule has krisp_enabled set.
	PerNumber bool
	// MaxCalls caps how many callers use the large model at once; the others get the small one.
	// Zero means no cap.
	MaxCalls int
	// Dereverb takes room reverb out before the noise models run.
	Dereverb bool
	// AttnLimitDB caps how far noise is lowered. Zero means no cap.
	AttnLimitDB float64
	// MaxLoad is the share of real time, in percent, the large model may use before it pauses.
	MaxLoad float64
	// Pause is how long the small model takes over after that.
	Pause       time.Duration
	ModelPath   string
	LibraryPath string
}

// ConfigFromEnv reads the SIP_DENOISE* and SIP_DEREVERB variables. A value that is not valid is
// returned as an error, and its default is used.
func ConfigFromEnv() (Config, []error) {
	c := Config{
		Enabled:     true,
		Mode:        ModeLight,
		MaxLoad:     defaultMaxLoad,
		Pause:       defaultPause,
		ModelPath:   DefaultModelPath,
		LibraryPath: os.Getenv("SIP_DENOISE_ONNXRUNTIME"),
	}
	var errs []error
	env(&errs, "SIP_DENOISE", &c.Enabled, strconv.ParseBool, nil)
	env(&errs, "SIP_DENOISE_MODE", &c.Mode, parseMode, Mode.valid)
	env(&errs, "SIP_DENOISE_PER_NUMBER", &c.PerNumber, strconv.ParseBool, nil)
	env(&errs, "SIP_DENOISE_MAX_CALLS", &c.MaxCalls, strconv.Atoi, func(n int) bool { return n >= 0 })
	env(&errs, "SIP_DEREVERB", &c.Dereverb, strconv.ParseBool, nil)
	env(&errs, "SIP_DENOISE_ATTN_LIMIT_DB", &c.AttnLimitDB, parseFloat, func(v float64) bool { return v >= 0 && !math.IsInf(v, 0) })
	env(&errs, "SIP_DENOISE_MAX_LOAD", &c.MaxLoad, parseFloat, func(v float64) bool { return v >= 10 && v <= 100 })
	env(&errs, "SIP_DENOISE_PAUSE", &c.Pause, time.ParseDuration, func(d time.Duration) bool { return d >= time.Second })
	if v := os.Getenv("SIP_DENOISE_MODEL"); v != "" {
		c.ModelPath = v
	}
	return c, errs
}

func parseFloat(s string) (float64, error) { return strconv.ParseFloat(s, 64) }

// env sets dst from the variable name when it holds a valid value.
func env[T any](errs *[]error, name string, dst *T, parse func(string) (T, error), valid func(T) bool) {
	s := os.Getenv(name)
	if s == "" {
		return
	}
	v, err := parse(s)
	if err != nil || (valid != nil && !valid(v)) {
		*errs = append(*errs, fmt.Errorf("%s=%q is not valid, using %v", name, s, *dst))
		return
	}
	*dst = v
}

// MixerInputFrames is the size of the room-to-phone buffer in 20 ms frames, from
// SIP_MIXER_INPUT_FRAMES. Zero keeps the upstream default of 5 frames (100 ms).
func MixerInputFrames() int {
	n, err := strconv.Atoi(os.Getenv("SIP_MIXER_INPUT_FRAMES"))
	if err != nil || n < 0 || n > 100 {
		return 0
	}
	return n
}
