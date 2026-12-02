package embed

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
)

func parseWeights(data []byte) ([]float32, int, int, error) {
	if len(data) < 8 {
		return nil, 0, 0, fmt.Errorf("missing safetensors header length")
	}
	length := binary.LittleEndian.Uint64(data)
	if length == 0 || length > min(uint64(len(data)-8), 100<<20) {
		return nil, 0, 0, fmt.Errorf("invalid safetensors header length")
	}
	var header map[string]json.RawMessage
	if err := json.Unmarshal(data[8:8+length], &header); err != nil {
		return nil, 0, 0, err
	}
	delete(header, "__metadata__")
	var tensor struct {
		DType   string `json:"dtype"`
		Shape   []int  `json:"shape"`
		Offsets []int  `json:"data_offsets"`
	}
	if len(header) != 1 || header["embeddings"] == nil {
		return nil, 0, 0, fmt.Errorf("expected a single embeddings tensor")
	}
	if err := json.Unmarshal(header["embeddings"], &tensor); err != nil {
		return nil, 0, 0, err
	}
	var width int
	switch tensor.DType {
	case "F32":
		width = 4
	case "F16", "BF16":
		width = 2
	default:
		return nil, 0, 0, fmt.Errorf("unsupported embeddings dtype %q", tensor.DType)
	}
	payload := data[8+length:]
	if len(tensor.Offsets) != 2 || tensor.Offsets[0] != 0 || tensor.Offsets[1] != len(payload) {
		return nil, 0, 0, fmt.Errorf("invalid embeddings data offsets")
	}
	if len(tensor.Shape) != 2 || tensor.Shape[0] <= 0 || tensor.Shape[1] <= 0 {
		return nil, 0, 0, fmt.Errorf("invalid embeddings shape %v", tensor.Shape)
	}
	rows, dim := tensor.Shape[0], tensor.Shape[1]
	elements := len(payload) / width
	if len(payload)%width != 0 || rows > elements/dim || rows*dim != elements {
		return nil, 0, 0, fmt.Errorf("embeddings shape %v does not match the payload", tensor.Shape)
	}
	weights := make([]float32, elements)
	for i := range weights {
		bits := payload[i*width:]
		switch tensor.DType {
		case "F32":
			weights[i] = math.Float32frombits(binary.LittleEndian.Uint32(bits))
		case "F16":
			weights[i] = halfFloat(binary.LittleEndian.Uint16(bits))
		case "BF16":
			weights[i] = math.Float32frombits(uint32(binary.LittleEndian.Uint16(bits)) << 16)
		}
	}
	return weights, rows, dim, nil
}

func halfFloat(bits uint16) float32 {
	sign := uint32(bits&0x8000) << 16
	exponent := uint32(bits>>10) & 31
	fraction := uint32(bits & 1023)
	switch exponent {
	case 0:
		if sign != 0 {
			return -float32(math.Ldexp(float64(fraction), -24))
		}
		return float32(math.Ldexp(float64(fraction), -24))
	case 31:
		return math.Float32frombits(sign | 0x7f800000 | fraction<<13)
	default:
		return math.Float32frombits(sign | (exponent+112)<<23 | fraction<<13)
	}
}
