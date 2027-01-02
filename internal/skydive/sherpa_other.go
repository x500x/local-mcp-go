//go:build !windows || !amd64

package skydive

import "errors"

type sherpaStreamSession struct{}

func sherpaRuntimeProbe(_ string) (dllPath, version string, loaded bool) {
	return "", "", false
}

func sherpaIsLoading() bool { return false }

func ensureSherpaLoaded() error {
	return errors.New("built-in Sherpa-ONNX C-API dynamic loader is only enabled on windows/amd64")
}

// PrewarmLocalNeuralASR preloads local neural speech models into memory in the background when available.
func PrewarmLocalNeuralASR() {}

// IsLocalNeuralASRReady reports whether at least one local open-source Sherpa-ONNX model is ready for inference.
func IsLocalNeuralASRReady() bool { return false }

// HasLocalStreamingNeuralASR reports whether the 20ms frame-by-frame Streaming Zipformer recognizer is ready.
func HasLocalStreamingNeuralASR() bool { return false }

// IsLocalNeuralSpeakerReady reports whether the Sherpa-ONNX 3D-Speaker CAM++ neural speaker model is ready.
func IsLocalNeuralSpeakerReady() bool { return false }

func sherpaExtractSpeakerEmbedding16K(_ []float32, _ int) ([]float64, int, error) {
	return nil, 0, errors.New("unsupported platform")
}

func sherpaRecognizePCM16K(_ []byte, _ int) (text, engine string, conf float64) {
	return "", "", 0
}

func sherpaBenchmarkPCM16K(_ []byte, _ int) (text, engine string, avgStepMs, finalDecodeMs float64, err error) {
	return "", "", 0, 0, errors.New("unsupported platform")
}

func newSherpaStreamSession(_ func(partial string), _ func(pcm16k []byte, text, streamingText, engine string, conf float64)) *sherpaStreamSession {
	return nil
}

func (s *sherpaStreamSession) SetSkipOfflinePass(_ bool) {}
func (s *sherpaStreamSession) SetFastReflex(_ func(pcm16k []byte, onlineText, engine string, conf float64) bool) {
}
func (s *sherpaStreamSession) PushPCM16K(_ []byte, _ float64) bool { return false }
func (s *sherpaStreamSession) Flush()                              {}
func (s *sherpaStreamSession) Reset()                              {}
func (s *sherpaStreamSession) Close()                              {}
func closeSherpaEngine()                                           {}
