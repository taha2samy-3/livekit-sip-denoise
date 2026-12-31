// Package denoise removes background noise from phone audio with DPDFNet.
//
// The model runs at 8 kHz, the bandwidth of a G.711 call. Each caller gets its own state;
// the loaded model is shared.
package denoise

import (
	"math"
	"os"
	"strconv"
)

// DefaultModelPath is where the container image keeps the model.
const DefaultModelPath = "/usr/share/livekit-sip/dpdfnet2_8khz.onnx"

// Config is read from the environment, so the upstream config file stays unchanged.
type Config struct {
	Enabled bool
	// AttnLimitDB caps how far noise is lowered. Zero means no cap.
	AttnLimitDB float64
	// Dereverb takes room reverb out before the noise model runs.
	Dereverb    bool
	ModelPath   string
	LibraryPath string
}

// ConfigFromEnv reads SIP_DENOISE, SIP_DEREVERB, SIP_DENOISE_ATTN_LIMIT_DB, SIP_DENOISE_MODEL
// and SIP_DENOISE_ONNXRUNTIME.
func ConfigFromEnv() Config {
	c := Config{
		Enabled:     true,
		ModelPath:   DefaultModelPath,
		LibraryPath: os.Getenv("SIP_DENOISE_ONNXRUNTIME"),
	}
	if v, err := strconv.ParseBool(os.Getenv("SIP_DENOISE")); err == nil {
		c.Enabled = v
	}
	if v, err := strconv.ParseBool(os.Getenv("SIP_DEREVERB")); err == nil {
		c.Dereverb = v
	}
	if v, err := strconv.ParseFloat(os.Getenv("SIP_DENOISE_ATTN_LIMIT_DB"), 64); err == nil && v > 0 && !math.IsInf(v, 0) {
		c.AttnLimitDB = v
	}
	if v := os.Getenv("SIP_DENOISE_MODEL"); v != "" {
		c.ModelPath = v
	}
	return c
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
