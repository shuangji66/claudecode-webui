package wsframe

import (
	"bytes"
	"testing"
)

func TestReaderFragmentedMessageWithInterleavedPing(t *testing.T) {
	var stream bytes.Buffer
	stream.Write(encode(OpText, []byte("hello "), false))
	stream.Write(Encode(OpPing, []byte("ka")))
	stream.Write(encode(OpContinuation, []byte("world"), true))

	var r Reader
	op, payload, err := r.ReadMessage(&stream, DefaultMaxMessageBytes)
	if err != nil || op != OpPing || string(payload) != "ka" {
		t.Fatalf("first read = op %d %q err %v, want Ping ka", op, payload, err)
	}
	op, payload, err = r.ReadMessage(&stream, DefaultMaxMessageBytes)
	if err != nil || op != OpText || string(payload) != "hello world" {
		t.Fatalf("second read = op %d %q err %v, want Text 'hello world'", op, payload, err)
	}
}
