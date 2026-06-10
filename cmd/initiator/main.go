package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"time"

	"lan-chat/internal/protocol"
	"lan-chat/internal/session"
)

type config struct {
	recipient       string
	broadcast       string
	tcpPort         int
	requestTimeout  time.Duration
	responseTimeout time.Duration
}

func main() {
	cfg := parseFlags()
	if err := run(cfg, os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "initiator:", err)
		os.Exit(1)
	}
}

func parseFlags() config {
	var cfg config
	flag.StringVar(&cfg.recipient, "recipient", "", "nickname of the intended recipient (required)")
	flag.StringVar(&cfg.broadcast, "broadcast", "255.255.255.255:9999", "UDP broadcast host and port")
	flag.IntVar(&cfg.tcpPort, "tcp-port", 0, "TCP listen port; 0 chooses an available port")
	flag.DurationVar(&cfg.requestTimeout, "timeout", 30*time.Second, "discovery request lifetime")
	flag.DurationVar(&cfg.responseTimeout, "response-timeout", 30*time.Second, "TCP response timeout")
	flag.Parse()
	return cfg
}

func run(cfg config, input io.Reader, output io.Writer) error {
	if cfg.recipient == "" {
		return errors.New("-recipient is required")
	}
	if len([]byte(cfg.recipient)) > protocol.MaxNicknameLen {
		return fmt.Errorf("-recipient exceeds %d UTF-8 bytes", protocol.MaxNicknameLen)
	}
	if cfg.tcpPort < 0 || cfg.tcpPort > 65535 {
		return errors.New("-tcp-port must be between 0 and 65535")
	}
	if cfg.requestTimeout <= 0 {
		return errors.New("-timeout must be positive")
	}
	if cfg.responseTimeout <= 0 {
		return errors.New("-response-timeout must be positive")
	}

	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{Port: cfg.tcpPort})
	if err != nil {
		return fmt.Errorf("open TCP listener: %w", err)
	}
	defer listener.Close()

	requestID, err := protocol.NewUUID()
	if err != nil {
		return err
	}
	deadline := time.Now().UTC().Add(cfg.requestTimeout)
	actualPort := listener.Addr().(*net.TCPAddr).Port
	discovery := protocol.Discovery{
		RecipientNickname: cfg.recipient,
		Deadline:          deadline,
		TCPPort:           actualPort,
		RequestID:         requestID,
	}
	if err := sendDiscovery(cfg.broadcast, discovery); err != nil {
		return err
	}

	fmt.Fprintf(output, "broadcast request %s for %q\n", requestID, cfg.recipient)
	fmt.Fprintf(output, "listening on TCP port %d until %s\n", actualPort, deadline.Format(time.RFC3339))

	conn, nickname, err := awaitRecipient(listener, requestID, deadline, cfg.responseTimeout, output)
	if err != nil {
		return err
	}
	defer conn.Close()

	fmt.Fprintf(output, "accepted recipient %q from %s\n", nickname, conn.RemoteAddr())
	fmt.Fprintln(output, "type a message, or /quit to close")
	return session.SendChat(conn, input, output, cfg.responseTimeout)
}

func sendDiscovery(address string, discovery protocol.Discovery) error {
	if err := protocol.ValidateDiscovery(discovery, time.Now()); err != nil {
		return fmt.Errorf("invalid discovery: %w", err)
	}
	remoteAddress, err := net.ResolveUDPAddr("udp4", address)
	if err != nil {
		return fmt.Errorf("resolve broadcast address: %w", err)
	}

	conn, err := net.DialUDP("udp4", nil, remoteAddress)
	if err != nil {
		return fmt.Errorf("open UDP socket: %w", err)
	}
	defer conn.Close()

	frame, err := protocol.NewFrame(protocol.TypeDiscovery, discovery)
	if err != nil {
		return err
	}
	data, err := protocol.MarshalDatagram(frame)
	if err != nil {
		return err
	}
	if _, err := conn.Write(data); err != nil {
		return fmt.Errorf("send discovery broadcast: %w", err)
	}
	return nil
}

func awaitRecipient(
	listener *net.TCPListener,
	requestID string,
	deadline time.Time,
	responseTimeout time.Duration,
	output io.Writer,
) (net.Conn, string, error) {
	if err := listener.SetDeadline(deadline); err != nil {
		return nil, "", fmt.Errorf("set listener deadline: %w", err)
	}

	for {
		conn, err := listener.Accept()
		if err != nil {
			if netErr, ok := err.(net.Error); ok && netErr.Timeout() {
				return nil, "", errors.New("discovery deadline expired without a valid recipient")
			}
			return nil, "", fmt.Errorf("accept TCP connection: %w", err)
		}

		handshakeDeadline := deadline
		if candidate := time.Now().Add(responseTimeout); candidate.Before(handshakeDeadline) {
			handshakeDeadline = candidate
		}
		_ = conn.SetDeadline(handshakeDeadline)

		nickname, accepted, handshakeErr := session.ValidateIncomingHandshake(conn, requestID, deadline)
		if handshakeErr != nil {
			fmt.Fprintf(output, "rejected connection from %s: %v\n", conn.RemoteAddr(), handshakeErr)
			conn.Close()
			continue
		}
		if !accepted {
			fmt.Fprintf(output, "rejected connection from %s\n", conn.RemoteAddr())
			conn.Close()
			continue
		}

		_ = conn.SetDeadline(time.Time{})
		return conn, nickname, nil
	}
}
