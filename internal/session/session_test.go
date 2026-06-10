package session

import (
	"bytes"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"lan-chat/internal/protocol"
)

func TestHandshakeAndChat(t *testing.T) {
	server, client := net.Pipe()
	defer server.Close()
	defer client.Close()

	requestID := "58b49371-8fc7-4bda-bfb7-a8a606a77d4b"
	recipientOutput := &bytes.Buffer{}
	serverResult := make(chan error, 1)

	go func() {
		_, accepted, err := ValidateIncomingHandshake(server, requestID, time.Now().Add(time.Minute))
		if err != nil {
			serverResult <- err
			return
		}
		if !accepted {
			serverResult <- errors.New("handshake unexpectedly rejected")
			return
		}
		serverResult <- SendChat(server, strings.NewReader("first\nsecond\n/quit\n"), &bytes.Buffer{}, time.Second)
	}()

	if err := RequestHandshake(client, requestID, "bob"); err != nil {
		t.Fatal(err)
	}
	if err := ReceiveChat(client, recipientOutput, time.Second); err != nil {
		t.Fatal(err)
	}
	if err := <-serverResult; err != nil {
		t.Fatal(err)
	}

	got := recipientOutput.String()
	if !strings.Contains(got, "[1] first") || !strings.Contains(got, "[2] second") {
		t.Fatalf("recipient output = %q", got)
	}
}

func TestHandshakeRejectsWrongUUID(t *testing.T) {
	server, client := net.Pipe()
	defer server.Close()
	defer client.Close()

	serverResult := make(chan bool, 1)
	go func() {
		_, accepted, _ := ValidateIncomingHandshake(
			server,
			"58b49371-8fc7-4bda-bfb7-a8a606a77d4b",
			time.Now().Add(time.Minute),
		)
		serverResult <- accepted
	}()

	err := RequestHandshake(client, "11111111-1111-4111-8111-111111111111", "bob")
	if !errors.Is(err, ErrRejected) {
		t.Fatalf("error = %v, want ErrRejected", err)
	}
	if <-serverResult {
		t.Fatal("server accepted wrong UUID")
	}
}

func TestHandshakeRejectsExpiredDeadline(t *testing.T) {
	server, client := net.Pipe()
	defer server.Close()
	defer client.Close()

	requestID := "58b49371-8fc7-4bda-bfb7-a8a606a77d4b"
	serverResult := make(chan bool, 1)
	go func() {
		_, accepted, _ := ValidateIncomingHandshake(server, requestID, time.Now().Add(-time.Second))
		serverResult <- accepted
	}()

	err := RequestHandshake(client, requestID, "bob")
	if !errors.Is(err, ErrRejected) || !strings.Contains(err.Error(), "expired") {
		t.Fatalf("error = %v, want expired ErrRejected", err)
	}
	if <-serverResult {
		t.Fatal("server accepted expired request")
	}
}

func TestReceiveChatRejectsOutOfOrderSequence(t *testing.T) {
	server, client := net.Pipe()
	defer server.Close()
	defer client.Close()

	receiverResult := make(chan error, 1)
	go func() {
		receiverResult <- ReceiveChat(client, &bytes.Buffer{}, time.Second)
	}()

	if err := protocol.Send(server, protocol.TypeText, protocol.Text{
		Sequence: 2,
		Body:     "out of order",
	}); err != nil {
		t.Fatal(err)
	}

	frame, err := protocol.ReadFrame(server)
	if err != nil {
		t.Fatal(err)
	}
	if frame.Type != protocol.TypeError {
		t.Fatalf("response type = %s, want ERROR", frame.Type)
	}
	var response protocol.Error
	if err := frame.Decode(&response); err != nil {
		t.Fatal(err)
	}
	if response.Code != "BAD_SEQUENCE" {
		t.Fatalf("error code = %q, want BAD_SEQUENCE", response.Code)
	}

	if err := <-receiverResult; err == nil || !strings.Contains(err.Error(), "expected sequence 1") {
		t.Fatalf("receiver error = %v", err)
	}
}
