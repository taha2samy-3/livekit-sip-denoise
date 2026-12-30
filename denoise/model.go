package denoise

import (
	"fmt"
	"strconv"
	"strings"
	"sync"

	ort "github.com/yalue/onnxruntime_go"
)

const (
	modelRate = 8000
	winLen    = 160 // 20 ms
	hopLen    = winLen / 2
	bins      = winLen/2 + 1
)

// Model is a loaded network. It is safe for concurrent use.
type Model struct {
	session   *ort.DynamicAdvancedSession
	initState []float32
}

var envOnce struct {
	sync.Once
	err error
}

// Load starts ONNX Runtime and reads the model.
func Load(modelPath, libraryPath string) (*Model, error) {
	envOnce.Do(func() {
		if libraryPath != "" {
			ort.SetSharedLibraryPath(libraryPath)
		}
		envOnce.err = ort.InitializeEnvironment()
	})
	if envOnce.err != nil {
		return nil, fmt.Errorf("start onnxruntime: %w", envOnce.err)
	}
	ins, outs, err := ort.GetInputOutputInfo(modelPath)
	if err != nil {
		return nil, fmt.Errorf("read model: %w", err)
	}
	if len(ins) != 2 || len(outs) != 2 {
		return nil, fmt.Errorf("unexpected model signature: %d inputs, %d outputs", len(ins), len(outs))
	}
	if d := ins[0].Dimensions; len(d) != 4 || d[2] != bins {
		return nil, fmt.Errorf("model is not an 8 kHz streaming model: input shape %v", d)
	}
	opts, err := ort.NewSessionOptions()
	if err != nil {
		return nil, err
	}
	defer opts.Destroy()
	// One thread per call: many calls share the CPU, and a frame is too small to split.
	if err := opts.SetIntraOpNumThreads(1); err != nil {
		return nil, err
	}
	if err := opts.SetInterOpNumThreads(1); err != nil {
		return nil, err
	}
	s, err := ort.NewDynamicAdvancedSession(modelPath,
		[]string{ins[0].Name, ins[1].Name}, []string{outs[0].Name, outs[1].Name}, opts)
	if err != nil {
		return nil, fmt.Errorf("load model: %w", err)
	}
	state, err := initialState(s)
	if err != nil {
		_ = s.Destroy()
		return nil, err
	}
	return &Model{session: s, initState: state}, nil
}

// Close frees the model. No stream may be in use.
func (m *Model) Close() error { return m.session.Destroy() }

// initialState builds the starting state from the values stored in the model file.
func initialState(s *ort.DynamicAdvancedSession) ([]float32, error) {
	meta, err := s.GetModelMetadata()
	if err != nil {
		return nil, err
	}
	defer meta.Destroy()
	get := func(key string) (string, error) {
		v, ok, err := meta.LookupCustomMetadataMap(key)
		if err != nil {
			return "", err
		}
		if !ok {
			return "", fmt.Errorf("model metadata has no %q", key)
		}
		return v, nil
	}
	v, err := get("state_size")
	if err != nil {
		return nil, err
	}
	size, err := strconv.Atoi(v)
	if err != nil {
		return nil, fmt.Errorf("state_size: %w", err)
	}
	state := make([]float32, 0, size)
	for _, key := range []string{"erb_norm_init", "spec_norm_init"} {
		v, err := get(key)
		if err != nil {
			return nil, err
		}
		for _, f := range strings.Split(v, ",") {
			x, err := strconv.ParseFloat(strings.TrimSpace(f), 32)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", key, err)
			}
			state = append(state, float32(x))
		}
	}
	if len(state) > size {
		return nil, fmt.Errorf("initial state has %d values, model expects %d", len(state), size)
	}
	return state[:size], nil
}

// network is the per-call half of a Model: its tensors and recurrent state.
type network struct {
	m        *Model
	in, out  *ort.Tensor[float32]
	state    [2]*ort.Tensor[float32]
	cur      int
	released bool
}

func (m *Model) newNetwork() (*network, error) {
	n := &network{m: m}
	var err error
	shape := ort.NewShape(1, 1, bins, 2)
	if n.in, err = ort.NewEmptyTensor[float32](shape); err != nil {
		return nil, err
	}
	if n.out, err = ort.NewEmptyTensor[float32](shape); err != nil {
		n.release()
		return nil, err
	}
	for i := range n.state {
		if n.state[i], err = ort.NewEmptyTensor[float32](ort.NewShape(int64(len(m.initState)))); err != nil {
			n.release()
			return nil, err
		}
	}
	copy(n.state[0].GetData(), m.initState)
	return n, nil
}

// run replaces spec (interleaved real, imaginary) with the cleaned spectrum.
func (n *network) run(spec []float32) error {
	copy(n.in.GetData(), spec)
	next := 1 - n.cur
	err := n.m.session.Run([]ort.Value{n.in, n.state[n.cur]}, []ort.Value{n.out, n.state[next]})
	if err != nil {
		return err
	}
	n.cur = next
	copy(spec, n.out.GetData())
	return nil
}

func (n *network) release() {
	if n.released {
		return
	}
	n.released = true
	for _, t := range []*ort.Tensor[float32]{n.in, n.out, n.state[0], n.state[1]} {
		if t != nil {
			_ = t.Destroy()
		}
	}
}
