package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"os/exec"
	"strings"
	"sync"

	"github.com/creack/pty"
	dht "github.com/libp2p/go-libp2p-kad-dht"
	libp2p "github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/routing"

	"s2h/internal/proto"
)

var serverPassword string

type authPayload struct {
	Password string `json:"password"`
	Term     string `json:"term"`
	Cols     uint16 `json:"cols"`
	Rows     uint16 `json:"rows"`
}

func currentUserShell() string {
	if sh := os.Getenv("SHELL"); sh != "" {
		return sh
	}
	return "/bin/sh"
}

func handleStream(s network.Stream) {
	defer s.Close()
	log.Printf("connection from %s", s.Conn().RemotePeer())

	typ, payload, err := proto.ReadFrame(s)
	if err != nil {
		log.Printf("read auth frame: %v", err)
		return
	}
	if typ != proto.TypeAuth {
		log.Printf("expected TypeAuth, got 0x%02x", typ)
		proto.WriteFrame(s, proto.TypeAuthFail, []byte("expected auth frame")) //nolint
		return
	}

	var ap authPayload
	if err := json.Unmarshal(payload, &ap); err != nil {
		log.Printf("unmarshal auth: %v", err)
		proto.WriteFrame(s, proto.TypeAuthFail, []byte("invalid auth payload")) //nolint
		return
	}

	if ap.Password != serverPassword {
		log.Printf("wrong password from %s", s.Conn().RemotePeer())
		proto.WriteFrame(s, proto.TypeAuthFail, []byte("wrong password")) //nolint
		return
	}

	if err := proto.WriteFrame(s, proto.TypeAuthOK, nil); err != nil {
		return
	}
	log.Printf("auth ok from %s, starting shell", s.Conn().RemotePeer())

	cols, rows := ap.Cols, ap.Rows
	if cols == 0 {
		cols = 80
	}
	if rows == 0 {
		rows = 24
	}
	termEnv := ap.Term
	if termEnv == "" {
		termEnv = "xterm-256color"
	}

	shell := currentUserShell()

	var env []string
	for _, e := range os.Environ() {
		if !strings.HasPrefix(e, "TERM=") {
			env = append(env, e)
		}
	}
	env = append(env, "TERM="+termEnv)

	cmd := exec.Command(shell)
	cmd.Env = env

	ptmx, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: rows, Cols: cols})
	if err != nil {
		log.Printf("pty start: %v", err)
		return
	}
	defer func() {
		ptmx.Close()
		cmd.Wait() //nolint
	}()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go func() {
		defer cancel()
		buf := make([]byte, 32*1024)
		for {
			n, err := ptmx.Read(buf)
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

	go func() {
		defer cancel()
		for {
			typ, payload, err := proto.ReadFrame(s)
			if err != nil {
				return
			}
			switch typ {
			case proto.TypeData:
				if _, err := ptmx.Write(payload); err != nil {
					return
				}
			case proto.TypeResize:
				c, r := proto.ParseResize(payload)
				pty.Setsize(ptmx, &pty.Winsize{Rows: r, Cols: c}) //nolint
			}
		}
	}()

	<-ctx.Done()
	cmd.Process.Kill() //nolint
}

func generatePassword() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		log.Fatal("generate password:", err)
	}
	return hex.EncodeToString(b)
}

func loadOrCreateKey(path string) crypto.PrivKey {
	if data, err := os.ReadFile(path); err == nil {
		if key, err := crypto.UnmarshalPrivateKey(data); err == nil {
			return key
		}
	}
	key, _, err := crypto.GenerateKeyPair(crypto.Ed25519, 0)
	if err != nil {
		log.Fatal("generate key:", err)
	}
	data, err := crypto.MarshalPrivateKey(key)
	if err != nil {
		log.Fatal("marshal key:", err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		log.Printf("warning: could not save key to %s: %v", path, err)
	}
	return key
}

func connectToBootstrapPeers(ctx context.Context, h host.Host) {
	var wg sync.WaitGroup
	for _, addr := range dht.DefaultBootstrapPeers {
		ai, err := peer.AddrInfoFromP2pAddr(addr)
		if err != nil {
			continue
		}
		wg.Add(1)
		go func(ai peer.AddrInfo) {
			defer wg.Done()
			if err := h.Connect(ctx, ai); err != nil {
				log.Printf("bootstrap %s: %v", ai.ID, err)
			}
		}(*ai)
	}
	wg.Wait()
}

func main() {
	port := flag.Int("port", 4222, "TCP port to listen on")
	keyFile := flag.String("key", "server.key", "path to persistent identity key file")
	password := flag.String("password", "", "server password (random if not set)")
	flag.Parse()

	if *password != "" {
		serverPassword = *password
	} else {
		serverPassword = generatePassword()
	}

	privKey := loadOrCreateKey(*keyFile)
	ctx := context.Background()

	var kdht *dht.IpfsDHT
	h, err := libp2p.New(
		libp2p.ListenAddrStrings(
			fmt.Sprintf("/ip4/0.0.0.0/tcp/%d", *port),
			fmt.Sprintf("/ip6/::/tcp/%d", *port),
		),
		libp2p.Identity(privKey),
		libp2p.NATPortMap(),
		libp2p.Routing(func(h host.Host) (routing.PeerRouting, error) {
			var err error
			kdht, err = dht.New(ctx, h, dht.Mode(dht.ModeServer))
			return kdht, err
		}),
	)
	if err != nil {
		log.Fatal("create host:", err)
	}
	defer h.Close()

	h.SetStreamHandler(proto.ProtocolID, handleStream)

	log.Println("Connecting to DHT bootstrap nodes...")
	connectToBootstrapPeers(ctx, h)
	if err := kdht.Bootstrap(ctx); err != nil {
		log.Printf("DHT bootstrap: %v", err)
	}
	log.Println("DHT ready")

	fmt.Println("=== s2h server ===")
	fmt.Println()
	fmt.Println("Peer ID  :", h.ID())
	fmt.Println("Password :", serverPassword)
	fmt.Println()
	fmt.Printf("s2h-client --peer-id %s --password %s\n", h.ID(), serverPassword)
	fmt.Println()

	select {}
}
