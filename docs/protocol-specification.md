# Local Network Chat Protocol Specification

**Protocol name:** Local Simplex Chat Protocol (LSCP)  
**Version:** 1  
**Transport:** UDP for discovery, TCP for handshake and chat  
**Default UDP port:** 9999

## 1. Overview

LSCP lets an Initiator find a Recipient by nickname on a local network, prove
that a TCP connection belongs to a current discovery request, and send
acknowledged text messages. It is an application-layer protocol inspired by:

- HTTP's explicit message metadata, framing rules, and response correlation
- SMTP's ordered command/reply conversation
- FTP's distinction between control exchanges and transferred content

LSCP uses a small fixed binary header to provide unambiguous framing over TCP.
Its payloads are JSON so that captures and logs remain easy to inspect.

Primary standards consulted:

- [RFC 9110, HTTP Semantics](https://www.rfc-editor.org/rfc/rfc9110.html)
- [RFC 5321, Simple Mail Transfer Protocol](https://www.rfc-editor.org/rfc/rfc5321.html)
- [RFC 959, File Transfer Protocol](https://www.rfc-editor.org/rfc/rfc959.html)
- [RFC 9562, Universally Unique IDentifiers](https://www.rfc-editor.org/rfc/rfc9562.html)

## 2. Design Goals

1. Discover a named Recipient without a directory server.
2. Correlate UDP discovery and TCP handshake with an unpredictable UUID.
3. Reject stale requests using an absolute deadline.
4. Preserve TCP message boundaries with length-prefixed frames.
5. Enforce simplex, stop-and-wait text delivery.
6. Fail predictably on malformed, oversized, or out-of-order messages.

LSCP does not provide encryption, authentication, or guaranteed identity. The
UUID correlates a request; it is not a password.

## 3. Terminology and Encoding

- All integers use network byte order (big endian).
- JSON payloads use UTF-8.
- Field names are case-sensitive.
- Nickname comparison is exact and case-sensitive.
- Request IDs are random UUIDv4 values using RFC 9562's lowercase
  hexadecimal-and-dash textual form:
  `xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx`.
- Timestamps use UTC RFC 3339 with optional fractional seconds, for example
  `2026-06-10T09:30:00.123Z`.
- A deadline is expired when the receiver's time is equal to or later than it.
- Unknown JSON fields are ignored for forward compatibility.
- The maximum payload is 1 MiB. A discovery datagram must additionally fit in
  one UDP datagram.

## 4. Common Frame Format

Every UDP datagram and every TCP message contains exactly one LSCP frame.
TCP receivers read the 12-byte header first and then read exactly
`Payload Length` bytes.

| Offset | Size | Field | Value |
|---:|---:|---|---|
| 0 | 4 bytes | Magic/type prefix | ASCII `LSCP` |
| 4 | 1 byte | Version | `0x01` |
| 5 | 1 byte | Message type | See message type table |
| 6 | 2 bytes | Flags | `0x0000` in version 1 |
| 8 | 4 bytes | Payload length | Number of JSON payload bytes |
| 12 | variable | Payload | UTF-8 JSON object |

The magic and message type together form the required type prefix. A receiver
must reject invalid magic, unsupported versions, nonzero version-1 flags,
unknown message types, and payloads over the limit.

## 5. Message Types

| Code | Name | Transport | Direction | Purpose |
|---:|---|---|---|---|
| `0x01` | `DISCOVERY` | UDP | Initiator to LAN | Find a named Recipient |
| `0x02` | `HANDSHAKE` | TCP | Recipient to Initiator | Correlate the TCP connection |
| `0x03` | `HANDSHAKE_RESPONSE` | TCP | Initiator to Recipient | Accept or reject |
| `0x04` | `TEXT` | TCP | Initiator to Recipient | Deliver one text message |
| `0x05` | `TEXT_ACK` | TCP | Recipient to Initiator | Acknowledge one text message |
| `0x06` | `CLOSE` | TCP | Initiator to Recipient | Request orderly termination |
| `0x07` | `CLOSE_ACK` | TCP | Recipient to Initiator | Confirm termination |
| `0x08` | `ERROR` | TCP | Either direction | Report a protocol failure |

### 5.1 DISCOVERY (`0x01`)

```json
{
  "recipient_nickname": "bob",
  "deadline": "2026-06-10T09:30:00Z",
  "tcp_port": 54321,
  "request_id": "58b49371-8fc7-4bda-bfb7-a8a606a77d4b"
}
```

| Field | Type | Rules |
|---|---|---|
| `recipient_nickname` | string | Required, 1-64 UTF-8 bytes |
| `deadline` | string | Required UTC RFC 3339 timestamp in the future |
| `tcp_port` | integer | Required, 1-65535 |
| `request_id` | string | Required UUID |

The Recipient obtains the Initiator IP from the UDP datagram's source address.
The payload deliberately does not advertise an IP because it may be wrong on a
multi-homed host.

### 5.2 HANDSHAKE (`0x02`)

```json
{
  "request_id": "58b49371-8fc7-4bda-bfb7-a8a606a77d4b",
  "nickname": "bob"
}
```

Both fields are required. The request UUID must equal the Initiator's active
request. The nickname records which discovered identity is connecting.

### 5.3 HANDSHAKE_RESPONSE (`0x03`)

Accepted:

```json
{"accepted":true}
```

Rejected:

```json
{"accepted":false,"reason":"deadline expired"}
```

`accepted` is required. A rejected response should include a human-readable
reason. The sender closes TCP after a rejection.

### 5.4 TEXT (`0x04`)

```json
{"sequence":1,"body":"Hello"}
```

`sequence` starts at 1 and increases by exactly one. `body` is a UTF-8 string
of at most 64 KiB. Empty text is valid.

### 5.5 TEXT_ACK (`0x05`)

```json
{"sequence":1}
```

The acknowledged sequence must equal the preceding `TEXT` sequence. The
Initiator must not send another `TEXT` until this acknowledgement arrives.

### 5.6 CLOSE (`0x06`)

```json
{"reason":"user requested close"}
```

The reason is optional. Only the Initiator sends `CLOSE` during a normal
session.

### 5.7 CLOSE_ACK (`0x07`)

```json
{}
```

After sending `CLOSE_ACK`, the Recipient closes its TCP connection. After
receiving it, the Initiator does the same.

### 5.8 ERROR (`0x08`)

```json
{"code":"UNEXPECTED_MESSAGE","message":"expected TEXT or CLOSE"}
```

`code` is a stable uppercase identifier. `message` is a diagnostic intended
for people. A fatal protocol error is followed by closing TCP.

## 6. Communication Workflow

```mermaid
sequenceDiagram
    participant I as Initiator
    participant LAN as UDP Broadcast
    participant R as Recipient

    I->>I: Open TCP listener and create UUID/deadline
    I->>LAN: DISCOVERY(nickname, deadline, port, UUID)
    LAN-->>R: DISCOVERY plus Initiator source IP
    R->>R: Match nickname and check deadline
    R->>I: Open TCP connection
    R->>I: HANDSHAKE(UUID, nickname)
    I->>I: Verify UUID and deadline
    I-->>R: HANDSHAKE_RESPONSE(accepted=true)
    I->>R: TEXT(sequence=1, body)
    R-->>I: TEXT_ACK(sequence=1)
    I->>R: TEXT(sequence=2, body)
    R-->>I: TEXT_ACK(sequence=2)
    I->>R: CLOSE(reason)
    R-->>I: CLOSE_ACK
    I-xR: Close TCP
```

The implementation opens the TCP socket before broadcasting to prevent a fast
Recipient from encountering a race. Logically, accepting connections starts
immediately after the broadcast is sent.

## 7. State Machines

### 7.1 Initiator

```mermaid
stateDiagram-v2
    [*] --> Prepared: Open TCP listener
    Prepared --> AwaitingHandshake: Send DISCOVERY
    AwaitingHandshake --> AwaitingHandshake: Invalid UUID; reject connection
    AwaitingHandshake --> Closed: Discovery deadline expires
    AwaitingHandshake --> ReadyToSend: Valid HANDSHAKE / accept
    ReadyToSend --> AwaitingAck: Send TEXT
    AwaitingAck --> ReadyToSend: Matching TEXT_ACK
    AwaitingAck --> Closed: ERROR, timeout, or wrong ACK
    ReadyToSend --> AwaitingCloseAck: Send CLOSE
    AwaitingCloseAck --> Closed: Receive CLOSE_ACK
    Closed --> [*]
```

### 7.2 Recipient

```mermaid
stateDiagram-v2
    [*] --> Listening
    Listening --> Listening: Ignore malformed, expired, or other nickname
    Listening --> Connecting: Matching DISCOVERY and policy accepts
    Connecting --> AwaitingDecision: Connect and send HANDSHAKE
    AwaitingDecision --> Listening: Rejected or connection fails
    AwaitingDecision --> AwaitingText: Accepted
    AwaitingText --> AwaitingText: TEXT with next sequence / send TEXT_ACK
    AwaitingText --> Listening: CLOSE / send CLOSE_ACK
    AwaitingText --> Listening: Fatal protocol error
```

## 8. Error Handling

| Condition | Required behavior |
|---|---|
| Malformed UDP frame | Ignore and continue listening |
| Nickname does not match | Ignore |
| Discovery deadline passed | Ignore |
| Invalid TCP frame | Send `ERROR` when possible, then close |
| First TCP message is not `HANDSHAKE` | Send rejected `HANDSHAKE_RESPONSE`, close |
| UUID does not match | Send rejected `HANDSHAKE_RESPONSE`, close; Initiator keeps listening until deadline |
| Deadline passes before validation | Send rejected `HANDSHAKE_RESPONSE`, close |
| Wrong or repeated text sequence | Send `ERROR` with code `BAD_SEQUENCE`, close |
| Wrong acknowledgement sequence | Send `ERROR` with code `BAD_ACK`, close |
| Response timeout or unexpected EOF | Close TCP and report locally |
| Payload exceeds limit | Reject frame and close TCP |

TCP and UDP checksums, retransmission, duplicate packet suppression, and
congestion behavior are delegated to the transport and IP layers. LSCP does
not retry text after an acknowledgement timeout because doing so would require
persistent duplicate-delivery state.

## 9. Security Considerations

- LAN users can read and alter unencrypted messages.
- Any host that sees a discovery datagram can race the intended Recipient.
- UUID randomness prevents accidental collision but does not authenticate a
  person or machine.
- Broadcast discovery can reveal nicknames and listening ports.
- Payload and text limits reduce memory-exhaustion risk but do not prevent
  denial-of-service attacks.

Production use should add TLS, authenticated identities, rate limiting, and a
trusted discovery mechanism.

## 10. Assumptions and Limitations

- IPv4 is used because limited and directed broadcast are IPv4 concepts.
- Initiator and Recipient are on the same broadcast-capable local network.
- Routers usually do not forward the discovery datagram.
- One Recipient session is active at a time.
- Text flows only from Initiator to Recipient; acknowledgements flow back.
- There is no message history, offline delivery, file transfer, or group chat.
- Clocks must be close enough for deadline checks to be meaningful.
- Some host firewalls or Wi-Fi client-isolation policies block discovery or
  inbound TCP.

## 11. Conformance Checklist

An implementation conforms to LSCP version 1 when it:

1. Produces and validates the common 12-byte frame header.
2. Uses all required discovery fields and the UDP source IP.
3. Validates UUID and deadline before accepting a session.
4. Sends no second `TEXT` before the prior matching `TEXT_ACK`.
5. Performs the `CLOSE`/`CLOSE_ACK` exchange for normal termination.
6. Enforces message, sequence, and size rules described above.
