# LAN Chat Protocol

This project implements a custom application-layer protocol for discovering a
chat recipient on a local network and sending simplex, acknowledged text
messages over TCP.

## Requirements

- Go 1.23 or newer
- Two terminals on one computer, or two computers on the same LAN
- Firewall rules that allow the selected UDP discovery port and TCP listener
  port

## Run locally

Start the recipient:

```powershell
go run ./cmd/recipient -nickname bob
```

Start the initiator in a second terminal:

```powershell
go run ./cmd/initiator -recipient bob -broadcast 127.0.0.1:9999
```

Enter one message per line in the initiator terminal. Enter `/quit`, or send
end-of-file, to close the session.

## Run on a LAN

On the recipient machine:

```powershell
go run ./cmd/recipient -nickname bob -udp-port 9999
```

On the initiator machine:

```powershell
go run ./cmd/initiator -recipient bob -broadcast 255.255.255.255:9999
```

If the limited broadcast address is blocked by the network, use the subnet's
directed broadcast address, such as `192.168.1.255:9999`.

Useful initiator options:

- `-tcp-port 0`: choose an available TCP port automatically
- `-timeout 30s`: discovery request lifetime
- `-response-timeout 30s`: maximum time to wait for each TCP response

Useful recipient options:

- `-accept=true`: accept matching, unexpired requests
- `-connect-timeout 5s`: TCP connection and handshake timeout

## Verification

```powershell
go test ./...
go vet ./...
```

The complete wire format, state machines, error rules, and workflow diagrams
are in [docs/protocol-specification.md](docs/protocol-specification.md).
