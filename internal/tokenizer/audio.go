package tokenizer

import (
	"encoding/base64"
	"encoding/binary"
	"strings"

	"github.com/Aotricx/Clodex/internal/codexwire"
)

// The live catalog does not specify audio tokenization. Two WAV probes
// differed by 188 tokens for 9.41 additional seconds. Estimate 20/s and
// count the JSON envelope separately. Never tokenize the base64 payload.
func sanitizeAudio(item codexwire.InputAudio) (codexwire.InputAudio, int) {
	prefix, encoded, ok := strings.Cut(item.AudioURL, ",")
	if !ok || !strings.HasPrefix(prefix, "data:audio/") {
		return item, 0
	}
	item.AudioURL = prefix + ","
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return item, 0
	}
	if prefix == "data:audio/wav;base64" {
		if size, rate := waveSize(data); rate > 0 {
			return item, divideCeil(size*20, rate)
		}
		return item, divideCeil(len(data), 1600) // 16 kHz mono PCM16
	}
	return item, mp3Tokens(data)
}

func waveSize(data []byte) (size, rate int) {
	if len(data) < 12 || string(data[:4]) != "RIFF" || string(data[8:12]) != "WAVE" {
		return 0, 0
	}
	for data = data[12:]; len(data) >= 8; {
		n := int(binary.LittleEndian.Uint32(data[4:8]))
		if n < 0 || n > len(data)-8 {
			break
		}
		switch string(data[:4]) {
		case "fmt ":
			if n >= 16 {
				rate = int(binary.LittleEndian.Uint32(data[16:20]))
			}
		case "data":
			return n, rate
		}
		if 8+n == len(data) {
			break
		}
		data = data[8+n+n%2:]
	}
	return 0, 0
}

// Count Layer III frames so variable bitrate recordings scale with duration.
// Skip ID3 metadata, which does not contribute any samples.
func mp3Tokens(data []byte) int {
	if len(data) >= 10 && string(data[:3]) == "ID3" {
		size := 0
		for _, b := range data[6:10] {
			size = size<<7 | int(b&127)
		}
		data = data[min(len(data), size+10):]
	}
	var seconds float64
	for len(data) >= 4 && data[0] == 0xff && data[1]&0xe6 == 0xe2 {
		version := data[1] >> 3 & 3
		rate := []int{44100, 48000, 32000, 0}[data[2]>>2&3]
		idx := data[2] >> 4
		if version == 1 || rate == 0 || idx == 0 || idx == 15 {
			break
		}
		kbps := []int{0, 32, 40, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320}[idx]
		samples := 1152
		if version != 3 {
			kbps = []int{0, 8, 16, 24, 32, 40, 48, 56, 64, 80, 96, 112, 128, 144, 160}[idx]
			samples = 576
			rate /= 2
			if version == 0 {
				rate /= 2
			}
		}
		frame := samples*125*kbps/rate + int(data[2]>>1&1)
		if frame > len(data) {
			break
		}
		seconds += float64(samples) / float64(rate)
		data = data[frame:]
	}
	if seconds == 0 {
		return divideCeil(len(data), 800) // 128 kb/s fallback
	}
	return int(seconds*20 + 0.5)
}
