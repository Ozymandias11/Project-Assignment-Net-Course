package protocol

import (
	"bytes"
	"encoding/binary"
	"strings"
	"testing"
	"time"
)

func TestFrameRoundTrip(t *testing.T) {
	original, err := NewFrame(TypeText, Text{Sequence: 7, Body: "hello"})
	if err != nil {
		t.Fatal(err)
	}

	var wire bytes.Buffer
	if err := WriteFrame(&wire, original); err != nil {
		t.Fatal(err)
	}

	decoded, err := ReadFrame(&wire)
	if err != nil {
		t.Fatal(err)
	}
	if decoded.Type != TypeText {
		t.Fatalf("type = %s, want TEXT", decoded.Type)
	}

	var text Text
	if err := decoded.Decode(&text); err != nil {
		t.Fatal(err)
	}
	if text.Sequence != 7 || text.Body != "hello" {
		t.Fatalf("decoded text = %#v", text)
	}
}

func TestDatagramRejectsTrailingBytes(t *testing.T) {
	frame, err := NewFrame(TypeCloseAck, CloseAck{})
	if err != nil {
		t.Fatal(err)
	}
	data, err := MarshalDatagram(frame)
	if err != nil {
		t.Fatal(err)
	}

	data = append(data, 0)
	if _, err := UnmarshalDatagram(data); err == nil {
		t.Fatal("expected trailing-byte error")
	}
}

func TestReadFrameRejectsOversizedPayload(t *testing.T) {
	header := make([]byte, HeaderSize)
	copy(header[:4], magic[:])
	header[4] = Version
	header[5] = byte(TypeText)
	binary.BigEndian.PutUint32(header[8:12], MaxPayloadSize+1)

	if _, err := ReadFrame(bytes.NewReader(header)); err == nil {
		t.Fatal("expected oversized-payload error")
	}
}

func TestDecodeRejectsInvalidUTF8(t *testing.T) {
	frame := Frame{
		Type:    TypeText,
		Payload: []byte{'{', '"', 'b', 'o', 'd', 'y', '"', ':', '"', 0xff, '"', '}'},
	}

	var text Text
	if err := frame.Decode(&text); err == nil || !strings.Contains(err.Error(), "UTF-8") {
		t.Fatalf("decode error = %v, want UTF-8 error", err)
	}
}

func TestNewUUID(t *testing.T) {
	first, err := NewUUID()
	if err != nil {
		t.Fatal(err)
	}
	second, err := NewUUID()
	if err != nil {
		t.Fatal(err)
	}

	if !ValidUUID(first) {
		t.Fatalf("invalid generated UUID %q", first)
	}
	if first == second {
		t.Fatal("two generated UUIDs are equal")
	}
	if ValidUUID("11111111-1111-1111-8111-111111111111") {
		t.Fatal("accepted a non-version-4 UUID")
	}
	if ValidUUID("11111111-1111-4111-7111-111111111111") {
		t.Fatal("accepted a UUID with the wrong variant")
	}
}

func TestValidateDiscovery(t *testing.T) {
	now := time.Now().UTC()
	discovery := Discovery{
		RecipientNickname: "bob",
		Deadline:          now.Add(time.Minute),
		TCPPort:           12345,
		RequestID:         "58b49371-8fc7-4bda-bfb7-a8a606a77d4b",
	}

	if err := ValidateDiscovery(discovery, now); err != nil {
		t.Fatalf("valid discovery rejected: %v", err)
	}

	discovery.Deadline = now.Add(-time.Second)
	if err := ValidateDiscovery(discovery, now); err == nil || !strings.Contains(err.Error(), "expired") {
		t.Fatalf("expired discovery error = %v", err)
	}
}
