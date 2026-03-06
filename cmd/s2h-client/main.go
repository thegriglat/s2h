package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"

	libp2p "github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/multiformats/go-multiaddr"
	"golang.org/x/term"

	"s2h/internal/proto"
)

type authPayload struct {
	Password string `json:"password"`
	Term     string `json:"term"`
	Cols     uint16 `json:"cols"`
	Rows     uint16 `json:"rows"`
}

func main() {
	addrStr := flag.String("addr", "", "server multiaddr, e.g. /ip4/1.2.3.4/tcp/4222/p2p/<PeerID>")
	password := flag.String("password", "", "server password")
	flag.Parse()

	if *addrStr == "" || *password == "" {
		fmt.Fprintln(os.Stderr, "Usage: s2h-client --addr <multiaddr> --password <pass>")
		fmt.Fprintln(os.Stderr, "  The multiaddr includes the peer ID, e.g.:")
		fmt.Fprintln(os.Stderr, "  /ip4/192.168.1.10/tcp/4222/p2p/12D3KooW...")
		os.Exit(1)
	}

	maddr, err := multiaddr.NewMultiaddr(*addrStr)
	if err != nil {
		log.Fatal("invalid multiaddr:", err)
	}

	addrInfo, err := peer.AddrInfoFromP2pAddr(maddr)
	if err != nil {
		log.Fatal("parse peer addr:", err)
	}

	h, err := libp2p.New()
	if err != nil {
		log.Fatal("create host:", err)
	}
	defer h.Close()

	if err := h.Connect(context.Background(), *addrInfo); err != nil {
		log.Fatal("connect:", err)
	}

	s, err := h.NewStream(context.Background(), addrInfo.ID, proto.ProtocolID)
	if err != nil {
		log.Fatal("open stream:", err)
	}
	defer s.Close()

	// Determine current terminal size.
	cols, rows := uint16(80), uint16(24)
	if w, h, err := term.GetSize(int(os.Stdin.Fd())); err == nil {
		cols, rows = uint16(w), uint16(h)
	}

	termType := os.Getenv("TERM")
	if termType == "" {
		termType = "xterm-256color"
	}

	// Send TypeAuth frame.
	authBytes, err := json.Marshal(authPayload{
		Password: *password,
		Term:     termType,
		Cols:     cols,
		Rows:     rows,
	})
	if err != nil {
		log.Fatal("marshal auth:", err)
	}
	if err := proto.WriteFrame(s, proto.TypeAuth, authBytes); err != nil {
		log.Fatal("send auth:", err)
	}

	// Read auth response frame.
	typ, payload, err := proto.ReadFrame(s)
	if err != nil {
		log.Fatal("read auth response:", err)
	}
	switch typ {
	case proto.TypeAuthOK:
		// proceed
	case proto.TypeAuthFail:
		fmt.Fprintf(os.Stderr, "Authentication failed: %s\n", string(payload))
		os.Exit(1)
	default:
		fmt.Fprintf(os.Stderr, "Unexpected frame type 0x%02x during auth\n", typ)
		os.Exit(1)
	}

	// Switch stdin to raw mode.
	fd := int(os.Stdin.Fd())
	oldState, err := term.MakeRaw(fd)
	if err != nil {
		log.Fatal("raw mode:", err)
	}
	defer term.Restore(fd, oldState)

	done := make(chan struct{})

	// Server -> stdout
	go func() {
		defer close(done)
		buf := make([]byte, 32*1024)
		for {
			typ, payload, err := proto.ReadFrame(s)
			if err != nil {
				return
			}
			if typ == proto.TypeData {
				for len(payload) > 0 {
					n, err := os.Stdout.Write(payload)
					payload = payload[n:]
					if err != nil {
						return
					}
					_ = buf // keep buf alive
				}
			}
		}
	}()

	// stdin -> server
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := os.Stdin.Read(buf)
			if n > 0 {
				if werr := proto.WriteFrame(s, proto.TypeData, buf[:n]); werr != nil {
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()

	// Forward SIGWINCH (terminal resize) to server.
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGWINCH)
	go func() {
		for range sigCh {
			if w, h, err := term.GetSize(fd); err == nil {
				payload := proto.ResizePayload(uint16(w), uint16(h))
				proto.WriteFrame(s, proto.TypeResize, payload) //nolint
			}
		}
	}()

	<-done
	signal.Stop(sigCh)
}
