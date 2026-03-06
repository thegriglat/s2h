# s2h — SSH over libp2p

A pair of Go programs that provide an interactive shell session over a [libp2p](https://libp2p.io/) connection. The server exposes a PTY shell and the client connects to it using the server's **Peer ID** and a **password** — no IP address, port forwarding, or certificates required beyond the peer ID.

## How it works

```
s2h-client ──libp2p/TLS──► s2h-server
              (peer ID)        │
                               └─► PTY shell (current user)
```

1. **Server** starts, generates (or loads) a persistent Ed25519 identity and prints its multiaddr + password.
2. **Client** connects using the full multiaddr (which embeds the peer ID) and the password.
3. After auth, the server opens a PTY and attaches the shell of the current user to the stream.
4. The client puts stdin into raw mode and forwards all terminal I/O, including resize events (SIGWINCH).

All data is exchanged over a simple binary framing protocol on top of the libp2p stream.

## Requirements

- Go 1.24+
- Linux (PTY support)

## Build

```bash
make          # build both → bin/s2h-server, bin/s2h-client
make server   # server only
make client   # client only
make clean
```

Or with `go install`:

```bash
go install s2h/cmd/s2h-server@latest
go install s2h/cmd/s2h-client@latest
```

## Usage

### Server

```bash
./bin/s2h-server [flags]
```

| Flag | Default | Description |
|------|---------|-------------|
| `--port` | `4222` | TCP port to listen on |
| `--key` | `server.key` | Path to the persistent identity key file |
| `--password` | *(random)* | Server password; a random 32-char hex token is generated if not set |

On startup the server prints the multiaddr and the password needed to connect:

```
=== s2h server ===

Peer ID  : 12D3KooWExample...
Password : a1b2c3d4e5f6...

Connect with:
  s2h-client --addr /ip4/0.0.0.0/tcp/4222/p2p/12D3KooWExample... --password a1b2c3d4e5f6...
```

The identity key is saved to `server.key` so the Peer ID stays the same across restarts.

### Client

```bash
./bin/s2h-client --addr <multiaddr> --password <password>
```

| Flag | Description |
|------|-------------|
| `--addr` | Full server multiaddr including Peer ID, e.g. `/ip4/1.2.3.4/tcp/4222/p2p/12D3KooW...` |
| `--password` | Server password printed on startup |

Example:

```bash
./bin/s2h-client \
  --addr /ip4/192.168.1.10/tcp/4222/p2p/12D3KooWExample... \
  --password a1b2c3d4e5f6...
```

Press `Ctrl-D` or type `exit` to end the session.

## Protocol

All frames share the same binary format:

```
[type : 1 byte][length : 4 bytes big-endian][payload : length bytes]
```

| Type | Direction | Payload |
|------|-----------|---------|
| `0x01` TypeAuth | client → server | JSON `{password, term, cols, rows}` |
| `0x02` TypeAuthOK | server → client | empty |
| `0x03` TypeAuthFail | server → client | error string |
| `0x04` TypeData | bidirectional | raw terminal bytes |
| `0x05` TypeResize | client → server | 4 bytes: uint16 cols + uint16 rows |

## Security

- The libp2p connection is authenticated and encrypted (TLS 1.3) using the server's Ed25519 key. The Peer ID is the hash of the public key, so the client verifies the server's identity implicitly.
- The password is an additional shared secret checked after the connection is established.
- The server runs the shell as the **current OS user** (the user that started the server process).
- Keep `server.key` private — it is the server's identity.
