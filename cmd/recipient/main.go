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
	nickname       string
	udpPort        int
	accept         bool
	connectTimeout time.Duration
	idleTimeout    time.Duration
}

func main() {
	cfg := parseFlags()
	if err := run(cfg, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "recipient:", err)
		os.Exit(1)
	}
}

func parseFlags() config {
	var cfg config
	flag.StringVar(&cfg.nickname, "nickname", "", "recipient nickname (required)")
	flag.IntVar(&cfg.udpPort, "udp-port", 9999, "UDP discovery port")
	flag.BoolVar(&cfg.accept, "accept", true, "accept matching discovery requests")
	flag.DurationVar(&cfg.connectTimeout, "connect-timeout", 5*time.Second, "TCP connect and handshake timeout")
	flag.DurationVar(&cfg.idleTimeout, "idle-timeout", 5*time.Minute, "maximum wait between chat frames")
	flag.Parse()
	return cfg
}

func run(cfg config, output io.Writer) error {
	if cfg.nickname == "" {
		return errors.New("-nickname is required")
	}
	if len([]byte(cfg.nickname)) > protocol.MaxNicknameLen {
		return fmt.Errorf("-nickname exceeds %d UTF-8 bytes", protocol.MaxNicknameLen)
	}
	if cfg.udpPort < 1 || cfg.udpPort > 65535 {
		return errors.New("-udp-port must be between 1 and 65535")
	}
	if cfg.connectTimeout <= 0 {
		return errors.New("-connect-timeout must be positive")
	}
	if cfg.idleTimeout <= 0 {
		return errors.New("-idle-timeout must be positive")
	}

	udpConn, err := net.ListenUDP("udp4", &net.UDPAddr{Port: cfg.udpPort})
	if err != nil {
		return fmt.Errorf("listen for UDP discovery: %w", err)
	}
	defer udpConn.Close()

	fmt.Fprintf(output, "listening as %q on UDP port %d\n", cfg.nickname, cfg.udpPort)
	buffer := make([]byte, 65535)

	for {
		count, source, err := udpConn.ReadFromUDP(buffer)
		if err != nil {
			return fmt.Errorf("read UDP discovery: %w", err)
		}

		discovery, ok := matchingDiscovery(buffer[:count], cfg.nickname)
		if !ok {
			continue
		}
		fmt.Fprintf(output, "discovered request %s from %s\n", discovery.RequestID, source.IP)

		if !cfg.accept {
			fmt.Fprintln(output, "matching request ignored by acceptance policy")
			continue
		}

		if err := connectAndReceive(cfg, source.IP, discovery, output); err != nil {
			fmt.Fprintf(output, "request %s failed: %v\n", discovery.RequestID, err)
			continue
		}
		fmt.Fprintln(output, "ready for another discovery request")
	}
}

func matchingDiscovery(data []byte, nickname string) (protocol.Discovery, bool) {
	frame, err := protocol.UnmarshalDatagram(data)
	if err != nil || frame.Type != protocol.TypeDiscovery {
		return protocol.Discovery{}, false
	}

	var discovery protocol.Discovery
	if err := frame.Decode(&discovery); err != nil {
		return protocol.Discovery{}, false
	}
	if discovery.RecipientNickname != nickname {
		return protocol.Discovery{}, false
	}
	if err := protocol.ValidateDiscovery(discovery, time.Now().UTC()); err != nil {
		return protocol.Discovery{}, false
	}
	return discovery, true
}

func connectAndReceive(
	cfg config,
	initiatorIP net.IP,
	discovery protocol.Discovery,
	output io.Writer,
) error {
	address := &net.TCPAddr{IP: initiatorIP, Port: discovery.TCPPort}
	dialer := net.Dialer{Timeout: cfg.connectTimeout}
	conn, err := dialer.Dial("tcp4", address.String())
	if err != nil {
		return fmt.Errorf("connect to initiator at %s: %w", address, err)
	}
	defer conn.Close()

	handshakeDeadline := discovery.Deadline
	if candidate := time.Now().Add(cfg.connectTimeout); candidate.Before(handshakeDeadline) {
		handshakeDeadline = candidate
	}
	if err := conn.SetDeadline(handshakeDeadline); err != nil {
		return fmt.Errorf("set handshake deadline: %w", err)
	}
	if err := session.RequestHandshake(conn, discovery.RequestID, cfg.nickname); err != nil {
		return err
	}
	if err := conn.SetDeadline(time.Time{}); err != nil {
		return fmt.Errorf("clear handshake deadline: %w", err)
	}

	fmt.Fprintf(output, "connected to initiator at %s\n", address)
	err = session.ReceiveChat(conn, output, cfg.idleTimeout)
	if err != nil && session.IsExpectedDisconnect(err) {
		return fmt.Errorf("initiator disconnected without CLOSE: %w", err)
	}
	return err
}
