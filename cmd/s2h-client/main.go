package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	dht "github.com/libp2p/go-libp2p-kad-dht"
	libp2p "github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/routing"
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
	peerIDStr := flag.String("peer-id", "", "server peer ID (e.g. 12D3KooW...)")
	password := flag.String("password", "", "server password")
	flag.Parse()

	if *peerIDStr == "" || *password == "" {
		fmt.Fprintln(os.Stderr, "Usage: s2h-client --peer-id <peerID> --password <pass>")
		os.Exit(1)
	}

	serverID, err := peer.Decode(*peerIDStr)
	if err != nil {
		log.Fatal("invalid peer ID:", err)
	}

	ctx := context.Background()

	var kdht *dht.IpfsDHT
	h, err := libp2p.New(
		libp2p.Routing(func(h host.Host) (routing.PeerRouting, error) {
			var err error
			kdht, err = dht.New(ctx, h)
			return kdht, err
		}),
	)
	if err != nil {
		log.Fatal("create host:", err)
	}
	defer h.Close()

	// Connect to bootstrap peers.
	log.Println("Connecting to DHT bootstrap nodes...")
	var wg sync.WaitGroup
	var mu sync.Mutex
	connected := 0
	for _, addr := range dht.DefaultBootstrapPeers {
		ai, err := peer.AddrInfoFromP2pAddr(addr)
		if err != nil {
			continue
		}
		wg.Add(1)
		go func(ai peer.AddrInfo) {
			defer wg.Done()
			if err := h.Connect(ctx, ai); err == nil {
				mu.Lock()
				connected++
				mu.Unlock()
			}
		}(*ai)
	}
	wg.Wait()

	if connected == 0 {
		log.Fatal("could not connect to any DHT bootstrap node")
	}
	log.Printf("Connected to %d bootstrap node(s)", connected)

	if err := kdht.Bootstrap(ctx); err != nil {
		log.Fatal("DHT bootstrap:", err)
	}
	// Give the DHT a moment to propagate routing tables.
	time.Sleep(500 * time.Millisecond)

	// Find server by peer ID via DHT.
	log.Printf("Looking up %s...", serverID)
	findCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	addrInfo, err := kdht.FindPeer(findCtx, serverID)
	if err != nil {
		log.Fatal("peer not found:", err)
	}
	log.Printf("Found peer at: %v", addrInfo.Addrs)

	if err := h.Connect(ctx, addrInfo); err != nil {
		log.Fatal("connect:", err)
	}

	s, err := h.NewStream(ctx, serverID, proto.ProtocolID)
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
