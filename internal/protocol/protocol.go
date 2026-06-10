package protocol

import (
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	Version        = 1
	HeaderSize     = 12
	MaxPayloadSize = 1 << 20
	MaxNicknameLen = 64
	MaxTextLen     = 64 << 10
)

var magic = [4]byte{'L', 'S', 'C', 'P'}

type Type uint8

const (
	TypeDiscovery         Type = 0x01
	TypeHandshake         Type = 0x02
	TypeHandshakeResponse Type = 0x03
	TypeText              Type = 0x04
	TypeTextAck           Type = 0x05
	TypeClose             Type = 0x06
	TypeCloseAck          Type = 0x07
	TypeError             Type = 0x08
)

func (t Type) String() string {
	switch t {
	case TypeDiscovery:
		return "DISCOVERY"
	case TypeHandshake:
		return "HANDSHAKE"
	case TypeHandshakeResponse:
		return "HANDSHAKE_RESPONSE"
	case TypeText:
		return "TEXT"
	case TypeTextAck:
		return "TEXT_ACK"
	case TypeClose:
		return "CLOSE"
	case TypeCloseAck:
		return "CLOSE_ACK"
	case TypeError:
		return "ERROR"
	default:
		return fmt.Sprintf("UNKNOWN(0x%02x)", uint8(t))
	}
}

func (t Type) Valid() bool {
	return t >= TypeDiscovery && t <= TypeError
}

type Frame struct {
	Type    Type
	Payload json.RawMessage
}

type Discovery struct {
	RecipientNickname string    `json:"recipient_nickname"`
	Deadline          time.Time `json:"deadline"`
	TCPPort           int       `json:"tcp_port"`
	RequestID         string    `json:"request_id"`
}

type Handshake struct {
	RequestID string `json:"request_id"`
	Nickname  string `json:"nickname"`
}

type HandshakeResponse struct {
	Accepted bool   `json:"accepted"`
	Reason   string `json:"reason,omitempty"`
}

type Text struct {
	Sequence uint64 `json:"sequence"`
	Body     string `json:"body"`
}

type TextAck struct {
	Sequence uint64 `json:"sequence"`
}

type Close struct {
	Reason string `json:"reason,omitempty"`
}

type CloseAck struct{}

type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func NewFrame(messageType Type, payload any) (Frame, error) {
	if !messageType.Valid() {
		return Frame{}, fmt.Errorf("invalid message type %d", messageType)
	}

	data, err := json.Marshal(payload)
	if err != nil {
		return Frame{}, fmt.Errorf("marshal %s payload: %w", messageType, err)
	}
	if len(data) > MaxPayloadSize {
		return Frame{}, fmt.Errorf("payload is %d bytes; maximum is %d", len(data), MaxPayloadSize)
	}

	return Frame{Type: messageType, Payload: data}, nil
}

func (f Frame) Decode(target any) error {
	if len(f.Payload) == 0 {
		return errors.New("empty JSON payload")
	}
	if !utf8.Valid(f.Payload) {
		return fmt.Errorf("decode %s payload: payload is not valid UTF-8", f.Type)
	}
	if err := json.Unmarshal(f.Payload, target); err != nil {
		return fmt.Errorf("decode %s payload: %w", f.Type, err)
	}
	return nil
}

func WriteFrame(w io.Writer, frame Frame) error {
	if !frame.Type.Valid() {
		return fmt.Errorf("invalid message type %d", frame.Type)
	}
	if len(frame.Payload) > MaxPayloadSize {
		return fmt.Errorf("payload is %d bytes; maximum is %d", len(frame.Payload), MaxPayloadSize)
	}

	header := make([]byte, HeaderSize)
	copy(header[:4], magic[:])
	header[4] = Version
	header[5] = byte(frame.Type)
	binary.BigEndian.PutUint16(header[6:8], 0)
	binary.BigEndian.PutUint32(header[8:12], uint32(len(frame.Payload)))

	if err := writeAll(w, header); err != nil {
		return fmt.Errorf("write frame header: %w", err)
	}
	if err := writeAll(w, frame.Payload); err != nil {
		return fmt.Errorf("write frame payload: %w", err)
	}
	return nil
}

func ReadFrame(r io.Reader) (Frame, error) {
	header := make([]byte, HeaderSize)
	if _, err := io.ReadFull(r, header); err != nil {
		return Frame{}, fmt.Errorf("read frame header: %w", err)
	}

	if !bytes.Equal(header[:4], magic[:]) {
		return Frame{}, errors.New("invalid LSCP magic")
	}
	if header[4] != Version {
		return Frame{}, fmt.Errorf("unsupported LSCP version %d", header[4])
	}

	messageType := Type(header[5])
	if !messageType.Valid() {
		return Frame{}, fmt.Errorf("unknown message type 0x%02x", header[5])
	}
	if flags := binary.BigEndian.Uint16(header[6:8]); flags != 0 {
		return Frame{}, fmt.Errorf("unsupported flags 0x%04x", flags)
	}

	payloadLength := binary.BigEndian.Uint32(header[8:12])
	if payloadLength > MaxPayloadSize {
		return Frame{}, fmt.Errorf("payload length %d exceeds maximum %d", payloadLength, MaxPayloadSize)
	}

	payload := make([]byte, payloadLength)
	if _, err := io.ReadFull(r, payload); err != nil {
		return Frame{}, fmt.Errorf("read frame payload: %w", err)
	}

	return Frame{Type: messageType, Payload: payload}, nil
}

func MarshalDatagram(frame Frame) ([]byte, error) {
	var buffer bytes.Buffer
	if err := WriteFrame(&buffer, frame); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}

func UnmarshalDatagram(data []byte) (Frame, error) {
	reader := bytes.NewReader(data)
	frame, err := ReadFrame(reader)
	if err != nil {
		return Frame{}, err
	}
	if reader.Len() != 0 {
		return Frame{}, fmt.Errorf("datagram has %d trailing bytes", reader.Len())
	}
	return frame, nil
}

func Send(w io.Writer, messageType Type, payload any) error {
	frame, err := NewFrame(messageType, payload)
	if err != nil {
		return err
	}
	return WriteFrame(w, frame)
}

func NewUUID() (string, error) {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return "", fmt.Errorf("generate UUID: %w", err)
	}

	id[6] = (id[6] & 0x0f) | 0x40
	id[8] = (id[8] & 0x3f) | 0x80

	var text [36]byte
	hex.Encode(text[0:8], id[0:4])
	text[8] = '-'
	hex.Encode(text[9:13], id[4:6])
	text[13] = '-'
	hex.Encode(text[14:18], id[6:8])
	text[18] = '-'
	hex.Encode(text[19:23], id[8:10])
	text[23] = '-'
	hex.Encode(text[24:36], id[10:16])
	return string(text[:]), nil
}

func ValidateDiscovery(discovery Discovery, now time.Time) error {
	if !utf8.ValidString(discovery.RecipientNickname) {
		return errors.New("recipient nickname must be valid UTF-8")
	}
	nicknameLength := len([]byte(discovery.RecipientNickname))
	if nicknameLength == 0 || nicknameLength > MaxNicknameLen {
		return fmt.Errorf("recipient nickname must be 1-%d UTF-8 bytes", MaxNicknameLen)
	}
	if discovery.Deadline.IsZero() {
		return errors.New("deadline is required")
	}
	if !discovery.Deadline.After(now) {
		return errors.New("deadline expired")
	}
	_, offset := discovery.Deadline.Zone()
	if offset != 0 {
		return errors.New("deadline must use UTC")
	}
	if discovery.TCPPort < 1 || discovery.TCPPort > 65535 {
		return errors.New("TCP port must be between 1 and 65535")
	}
	if !ValidUUID(discovery.RequestID) {
		return errors.New("request ID is not a valid UUID")
	}
	return nil
}

func ValidateText(text Text) error {
	if text.Sequence == 0 {
		return errors.New("text sequence must be greater than zero")
	}
	if !utf8.ValidString(text.Body) {
		return errors.New("text body must be valid UTF-8")
	}
	if len([]byte(text.Body)) > MaxTextLen {
		return fmt.Errorf("text exceeds %d UTF-8 bytes", MaxTextLen)
	}
	return nil
}

func ValidUUID(value string) bool {
	if len(value) != 36 {
		return false
	}
	for index, character := range value {
		switch index {
		case 8, 13, 18, 23:
			if character != '-' {
				return false
			}
		default:
			if !strings.ContainsRune("0123456789abcdef", character) {
				return false
			}
		}
	}
	if value[14] != '4' {
		return false
	}
	return strings.ContainsRune("89ab", rune(value[19]))
}

func writeAll(w io.Writer, data []byte) error {
	for len(data) > 0 {
		written, err := w.Write(data)
		if err != nil {
			return err
		}
		if written == 0 {
			return io.ErrShortWrite
		}
		data = data[written:]
	}
	return nil
}
