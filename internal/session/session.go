package session

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"time"

	"lan-chat/internal/protocol"
)

var ErrRejected = errors.New("handshake rejected")

func ValidateIncomingHandshake(conn net.Conn, requestID string, deadline time.Time) (string, bool, error) {
	frame, err := protocol.ReadFrame(conn)
	if err != nil {
		return "", false, fmt.Errorf("read handshake: %w", err)
	}
	if frame.Type != protocol.TypeHandshake {
		reason := fmt.Sprintf("expected HANDSHAKE, received %s", frame.Type)
		if sendErr := protocol.Send(conn, protocol.TypeHandshakeResponse, protocol.HandshakeResponse{
			Accepted: false,
			Reason:   reason,
		}); sendErr != nil {
			return "", false, fmt.Errorf("%s; send rejection: %w", reason, sendErr)
		}
		return "", false, errors.New(reason)
	}

	var handshake protocol.Handshake
	if err := frame.Decode(&handshake); err != nil {
		_ = protocol.Send(conn, protocol.TypeHandshakeResponse, protocol.HandshakeResponse{
			Accepted: false,
			Reason:   "malformed handshake",
		})
		return "", false, err
	}

	reason := ""
	switch {
	case !time.Now().Before(deadline):
		reason = "deadline expired"
	case handshake.RequestID != requestID:
		reason = "request UUID does not match"
	case handshake.Nickname == "":
		reason = "nickname is required"
	}
	if reason != "" {
		if err := protocol.Send(conn, protocol.TypeHandshakeResponse, protocol.HandshakeResponse{
			Accepted: false,
			Reason:   reason,
		}); err != nil {
			return handshake.Nickname, false, fmt.Errorf("send handshake rejection: %w", err)
		}
		return handshake.Nickname, false, nil
	}

	if err := protocol.Send(conn, protocol.TypeHandshakeResponse, protocol.HandshakeResponse{
		Accepted: true,
	}); err != nil {
		return handshake.Nickname, false, fmt.Errorf("send handshake acceptance: %w", err)
	}
	return handshake.Nickname, true, nil
}

func RequestHandshake(conn net.Conn, requestID, nickname string) error {
	if err := protocol.Send(conn, protocol.TypeHandshake, protocol.Handshake{
		RequestID: requestID,
		Nickname:  nickname,
	}); err != nil {
		return fmt.Errorf("send handshake: %w", err)
	}

	frame, err := protocol.ReadFrame(conn)
	if err != nil {
		return fmt.Errorf("read handshake response: %w", err)
	}
	if frame.Type == protocol.TypeError {
		return remoteError(frame)
	}
	if frame.Type != protocol.TypeHandshakeResponse {
		return fmt.Errorf("expected HANDSHAKE_RESPONSE, received %s", frame.Type)
	}

	var response protocol.HandshakeResponse
	if err := frame.Decode(&response); err != nil {
		return err
	}
	if !response.Accepted {
		if response.Reason == "" {
			response.Reason = "no reason provided"
		}
		return fmt.Errorf("%w: %s", ErrRejected, response.Reason)
	}
	return nil
}

func SendChat(conn net.Conn, input io.Reader, output io.Writer, responseTimeout time.Duration) error {
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 4096), protocol.MaxTextLen)

	var sequence uint64 = 1
	for {
		if _, err := fmt.Fprint(output, "> "); err != nil {
			return fmt.Errorf("write prompt: %w", err)
		}
		if !scanner.Scan() {
			if err := scanner.Err(); err != nil {
				return fmt.Errorf("read input: %w", err)
			}
			return closeSession(conn, "initiator input ended", responseTimeout)
		}

		body := scanner.Text()
		if body == "/quit" {
			return closeSession(conn, "user requested close", responseTimeout)
		}
		text := protocol.Text{Sequence: sequence, Body: body}
		if err := protocol.ValidateText(text); err != nil {
			return err
		}

		if err := setWriteDeadline(conn, responseTimeout); err != nil {
			return err
		}
		if err := protocol.Send(conn, protocol.TypeText, text); err != nil {
			return fmt.Errorf("send TEXT %d: %w", sequence, err)
		}

		if err := setReadDeadline(conn, responseTimeout); err != nil {
			return err
		}
		frame, err := protocol.ReadFrame(conn)
		if err != nil {
			return fmt.Errorf("read response to TEXT %d: %w", sequence, err)
		}
		if frame.Type == protocol.TypeError {
			return remoteError(frame)
		}
		if frame.Type != protocol.TypeTextAck {
			_ = sendProtocolError(conn, "UNEXPECTED_MESSAGE",
				fmt.Sprintf("expected TEXT_ACK, received %s", frame.Type))
			return fmt.Errorf("expected TEXT_ACK, received %s", frame.Type)
		}

		var acknowledgement protocol.TextAck
		if err := frame.Decode(&acknowledgement); err != nil {
			return err
		}
		if acknowledgement.Sequence != sequence {
			_ = sendProtocolError(conn, "BAD_ACK",
				fmt.Sprintf("expected sequence %d, received %d", sequence, acknowledgement.Sequence))
			return fmt.Errorf("acknowledgement sequence %d does not match %d",
				acknowledgement.Sequence, sequence)
		}

		if _, err := fmt.Fprintf(output, "delivered message %d\n", sequence); err != nil {
			return fmt.Errorf("write status: %w", err)
		}
		sequence++
	}
}

func ReceiveChat(conn net.Conn, output io.Writer, idleTimeout time.Duration) error {
	var expectedSequence uint64 = 1

	for {
		if err := setReadDeadline(conn, idleTimeout); err != nil {
			return err
		}
		frame, err := protocol.ReadFrame(conn)
		if err != nil {
			return fmt.Errorf("read chat frame: %w", err)
		}

		switch frame.Type {
		case protocol.TypeText:
			var text protocol.Text
			if err := frame.Decode(&text); err != nil {
				_ = sendProtocolError(conn, "MALFORMED_PAYLOAD", err.Error())
				return err
			}
			if err := protocol.ValidateText(text); err != nil {
				_ = sendProtocolError(conn, "INVALID_TEXT", err.Error())
				return err
			}
			if text.Sequence != expectedSequence {
				message := fmt.Sprintf("expected sequence %d, received %d", expectedSequence, text.Sequence)
				_ = sendProtocolError(conn, "BAD_SEQUENCE", message)
				return errors.New(message)
			}

			if _, err := fmt.Fprintf(output, "[%d] %s\n", text.Sequence, text.Body); err != nil {
				return fmt.Errorf("display message: %w", err)
			}
			if err := setWriteDeadline(conn, idleTimeout); err != nil {
				return err
			}
			if err := protocol.Send(conn, protocol.TypeTextAck, protocol.TextAck{
				Sequence: text.Sequence,
			}); err != nil {
				return fmt.Errorf("send TEXT_ACK %d: %w", text.Sequence, err)
			}
			expectedSequence++

		case protocol.TypeClose:
			var closeMessage protocol.Close
			if err := frame.Decode(&closeMessage); err != nil {
				_ = sendProtocolError(conn, "MALFORMED_PAYLOAD", err.Error())
				return err
			}
			if err := setWriteDeadline(conn, idleTimeout); err != nil {
				return err
			}
			if err := protocol.Send(conn, protocol.TypeCloseAck, protocol.CloseAck{}); err != nil {
				return fmt.Errorf("send CLOSE_ACK: %w", err)
			}
			if closeMessage.Reason != "" {
				_, _ = fmt.Fprintf(output, "session closed: %s\n", closeMessage.Reason)
			}
			return nil

		case protocol.TypeError:
			return remoteError(frame)

		default:
			message := fmt.Sprintf("expected TEXT or CLOSE, received %s", frame.Type)
			_ = sendProtocolError(conn, "UNEXPECTED_MESSAGE", message)
			return errors.New(message)
		}
	}
}

func closeSession(conn net.Conn, reason string, timeout time.Duration) error {
	if err := setWriteDeadline(conn, timeout); err != nil {
		return err
	}
	if err := protocol.Send(conn, protocol.TypeClose, protocol.Close{Reason: reason}); err != nil {
		return fmt.Errorf("send CLOSE: %w", err)
	}

	if err := setReadDeadline(conn, timeout); err != nil {
		return err
	}
	frame, err := protocol.ReadFrame(conn)
	if err != nil {
		return fmt.Errorf("read CLOSE_ACK: %w", err)
	}
	if frame.Type == protocol.TypeError {
		return remoteError(frame)
	}
	if frame.Type != protocol.TypeCloseAck {
		return fmt.Errorf("expected CLOSE_ACK, received %s", frame.Type)
	}
	var acknowledgement protocol.CloseAck
	if err := frame.Decode(&acknowledgement); err != nil {
		return err
	}
	return nil
}

func sendProtocolError(conn net.Conn, code, message string) error {
	return protocol.Send(conn, protocol.TypeError, protocol.Error{
		Code:    code,
		Message: message,
	})
}

func remoteError(frame protocol.Frame) error {
	var message protocol.Error
	if err := frame.Decode(&message); err != nil {
		return err
	}
	return fmt.Errorf("remote protocol error %s: %s", message.Code, message.Message)
}

func setReadDeadline(conn net.Conn, timeout time.Duration) error {
	if timeout <= 0 {
		return conn.SetReadDeadline(time.Time{})
	}
	return conn.SetReadDeadline(time.Now().Add(timeout))
}

func setWriteDeadline(conn net.Conn, timeout time.Duration) error {
	if timeout <= 0 {
		return conn.SetWriteDeadline(time.Time{})
	}
	return conn.SetWriteDeadline(time.Now().Add(timeout))
}

func IsExpectedDisconnect(err error) bool {
	return errors.Is(err, io.EOF) ||
		errors.Is(err, net.ErrClosed) ||
		strings.Contains(err.Error(), "forcibly closed") ||
		strings.Contains(err.Error(), "connection reset")
}
