package protocol

import (
	"bytes"
	"testing"
)

func TestProxyFrameRoundTrip(t *testing.T) {
	want := []byte("GET / HTTP/1.1\r\nHost: localhost\r\n\r\n")
	frame := EncodeProxyFrame(OpProxyData, 42, want)
	op, _, body, err := DecodeBinaryFrame(frame)
	if err != nil || op != OpProxyData {
		t.Fatalf("DecodeBinaryFrame op=%v err=%v", op, err)
	}
	sid, payload, err := DecodeProxyFrame(body)
	if err != nil || sid != 42 || string(payload) != string(want) {
		t.Fatalf("DecodeProxyFrame sid=%d payload=%q err=%v", sid, payload, err)
	}
	if _, _, err := DecodeProxyFrame(body[:3]); err == nil {
		t.Fatal("expected error for truncated proxy frame")
	}
}

func FuzzTerminalFrames(f *testing.F) {
	f.Add(byte(3), byte(255), -1, 65536, []byte("hello"))
	f.Add(byte(1), byte(0), 80, 24, []byte{})
	f.Fuzz(func(t *testing.T, op, ch byte, x, y int, data []byte) {
		frame := EncodeBinaryFrame(op, ch, data)
		a, b, p, err := DecodeBinaryFrame(frame)
		if err != nil || a != op || b != ch || !bytes.Equal(p, data) {
			t.Fatal("binary round trip")
		}
		if _, _, _, err := DecodeBinaryFrame(frame[:1]); err == nil {
			t.Fatal("accepted short frame")
		}
		payload := EncodeTermResize(x, y)
		cols, rows, err := DecodeTermResize(payload)
		if err != nil || cols != min(65535, max(0, x)) || rows != min(65535, max(0, y)) {
			t.Fatalf("resize %d %d", cols, rows)
		}
		for i := range len(payload) {
			if _, _, err := DecodeTermResize(payload[:i]); err == nil {
				t.Fatal("accepted short resize")
			}
		}
	})
}
