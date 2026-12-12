package tokenizer

import (
	"encoding/base64"
	"encoding/binary"
	"testing"

	"github.com/Aotricx/Clodex/internal/codexwire"
)

func TestAudioCountingUsesDuration(t *testing.T) {
	wav := make([]byte, 44+44100*4)
	copy(wav, "RIFF....WAVEfmt ")
	binary.LittleEndian.PutUint32(wav[16:], 16)
	binary.LittleEndian.PutUint32(wav[28:], 44100*4)
	copy(wav[36:], "data")
	binary.LittleEndian.PutUint32(wav[40:], 44100*4)
	mp3 := make([]byte, 384*42)
	for i := 0; i < len(mp3); i += 384 {
		copy(mp3[i:], []byte{0xff, 0xfb, 0x94, 0})
	}
	for mime, data := range map[string][]byte{"wav": wav, "mpeg": mp3} {
		prefix := "data:audio/" + mime + ";base64,"
		audio := codexwire.InputAudio{AudioURL: prefix + base64.StdEncoding.EncodeToString(data)}
		msg, n := sanitizeMessage(codexwire.Message{Content: []codexwire.ContentItem{audio}})
		tool, m := sanitizeFunctionOutputContent(codexwire.FunctionOutputContent{audio})
		if n != 20 || m != 20 || msg.Content[0].(codexwire.InputAudio).AudioURL != prefix || tool[0].(codexwire.InputAudio).AudioURL != prefix {
			t.Fatalf("%s counts %d/%d", mime, n, m)
		}
	}
}
