package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/niuniu-dev/niuniu/internal/api"
	"github.com/niuniu-dev/niuniu/internal/config"
	"github.com/niuniu-dev/niuniu/internal/node"
)

// probeCapabilities is a seam for tests to avoid running real CLI probes.
var probeCapabilities = node.ProbeCapabilities

func handleNodeCommand() {
	err := executeNodeCommand(context.Background(), os.Args[2:], os.Stdout, os.Stderr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "node: %v\n", err)
		os.Exit(1)
	}
}

func nodeUsage(w io.Writer) {
	fmt.Fprintln(w, "Usage: niuniu-server node <command> [flags]")
	fmt.Fprintln(w, "Commands:")
	fmt.Fprintln(w, "  init      Generate/load the local Ed25519 node identity and print its fingerprint")
	fmt.Fprintln(w, "  status    Show local identity and pairing/credential state (never prints the token)")
	fmt.Fprintln(w, "  pair      Create a pairing code on the control plane and wait for confirmation")
	fmt.Fprintln(w, "  run       Pair if needed, then connect outbound to the control plane and report heartbeats/inventory")
}

func executeNodeCommand(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		nodeUsage(stderr)
		return errors.New("missing node subcommand")
	}
	switch args[0] {
	case "init":
		return runNodeInit(args[1:], stdout, stderr)
	case "status":
		return runNodeStatus(args[1:], stdout, stderr)
	case "pair":
		return runNodePair(ctx, args[1:], stdout, stderr)
	case "run":
		return runNodeRun(ctx, args[1:], stdout, stderr)
	case "help", "-h", "--help":
		nodeUsage(stdout)
		return nil
	default:
		nodeUsage(stderr)
		return fmt.Errorf("unknown node subcommand %q", args[0])
	}
}

func nodeFlagSet(name string, stderr io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet("node "+name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	return fs
}

func defaultNodeDataDir() string {
	if cfg, err := config.Load(); err == nil && cfg.DataDir != "" {
		return cfg.DataDir
	}
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, ".niuniu")
	}
	return ".niuniu"
}

func resolveNodeDataDir(flagValue string) string {
	if strings.TrimSpace(flagValue) != "" {
		return flagValue
	}
	return defaultNodeDataDir()
}

func runNodeInit(args []string, stdout, stderr io.Writer) error {
	fs := nodeFlagSet("init", stderr)
	dataDir := fs.String("data-dir", "", "data directory (defaults to niuniu data dir)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	dir := resolveNodeDataDir(*dataDir)
	identity, created, err := node.LoadOrCreateIdentity(dir)
	if err != nil {
		return err
	}
	if created {
		fmt.Fprintln(stdout, "generated new node identity")
	} else {
		fmt.Fprintln(stdout, "loaded existing node identity")
	}
	fmt.Fprintf(stdout, "fingerprint: %s\n", identity.Fingerprint)
	fmt.Fprintf(stdout, "identity_file: %s\n", identity.Path)
	return nil
}

func runNodeStatus(args []string, stdout, stderr io.Writer) error {
	fs := nodeFlagSet("status", stderr)
	dataDir := fs.String("data-dir", "", "data directory (defaults to niuniu data dir)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	dir := resolveNodeDataDir(*dataDir)
	identity, created, err := node.LoadOrCreateIdentity(dir)
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "identity: %s (fingerprint %s)\n", identity.Path, identity.Fingerprint)
	if created {
		fmt.Fprintln(stdout, "pairing: not paired (new identity generated)")
		return nil
	}
	creds, err := node.LoadCredentials(dir)
	if errors.Is(err, node.ErrNotPaired) {
		fmt.Fprintln(stdout, "pairing: not paired")
		return nil
	}
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "pairing: paired\nnode_id: %d\nserver: %s\nfingerprint: %s\npaired_at: %s\n",
		creds.NodeID, creds.ServerURL, creds.Fingerprint, creds.PairedAt.Format(time.RFC3339))
	return nil
}

func pairWithControlPlane(ctx context.Context, hc *http.Client, serverURL, dataDir, name string, identity *node.StoredIdentity, caps node.Capabilities, pairTimeout, pollInterval time.Duration, stdout io.Writer) (*node.Credentials, error) {
	pairCtx, cancel := context.WithTimeout(ctx, pairTimeout)
	defer cancel()
	created, err := node.StartPairing(pairCtx, hc, serverURL, identity, name, caps)
	if err != nil {
		return nil, fmt.Errorf("start pairing: %w", err)
	}
	fmt.Fprintf(stdout, "pairing_id: %s\n", created.PairingID)
	fmt.Fprintf(stdout, "pairing_code: %s\n", created.Code)
	fmt.Fprintf(stdout, "pairing_link: niuniu://node-pair?code=%s\n", created.Code)
	fmt.Fprintf(stdout, "expires_at: %s\n", created.ExpiresAt.Format(time.RFC3339))
	polled, err := node.WaitForPairing(pairCtx, hc, serverURL, created.PairingID, created.PairSecret, pollInterval)
	if err != nil {
		return nil, err
	}
	if polled.NodeID <= 0 {
		return nil, errors.New("pairing confirmed without node id")
	}
	creds := node.Credentials{
		ServerURL:   strings.TrimRight(strings.TrimSpace(serverURL), "/"),
		NodeID:      polled.NodeID,
		NodeToken:   polled.NodeToken,
		Fingerprint: identity.Fingerprint,
		PairedAt:    time.Now().UTC(),
	}
	if err := node.SaveCredentials(dataDir, creds); err != nil {
		return nil, err
	}
	fmt.Fprintf(stdout, "paired: node_id=%d\n", creds.NodeID)
	return &creds, nil
}

func runNodePair(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := nodeFlagSet("pair", stderr)
	serverURL := fs.String("server", "", "control plane base URL, e.g. http://127.0.0.1:3000")
	name := fs.String("name", "", "node display name (defaults to hostname)")
	dataDirFlag := fs.String("data-dir", "", "data directory (defaults to niuniu data dir)")
	pairTimeout := fs.Duration("timeout", 10*time.Minute, "how long to wait for pairing confirmation")
	pollInterval := fs.Duration("poll-interval", time.Second, "pairing status poll interval")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*serverURL) == "" {
		return errors.New("--server is required")
	}
	dir := resolveNodeDataDir(*dataDirFlag)
	identity, created, err := node.LoadOrCreateIdentity(dir)
	if err != nil {
		return err
	}
	if created {
		fmt.Fprintf(stdout, "generated node identity: %s\n", identity.Fingerprint)
	}
	nodeName := strings.TrimSpace(*name)
	if nodeName == "" {
		nodeName, _ = os.Hostname()
	}
	caps := probeCapabilities(api.Version)
	_, err = pairWithControlPlane(ctx, &http.Client{}, *serverURL, dir, nodeName, identity, caps, *pairTimeout, *pollInterval, stdout)
	return err
}

func runNodeRun(parentCtx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := nodeFlagSet("run", stderr)
	serverURL := fs.String("server", "", "control plane base URL (defaults to saved credentials)")
	name := fs.String("name", "", "node display name (defaults to hostname)")
	dataDirFlag := fs.String("data-dir", "", "data directory (defaults to niuniu data dir)")
	heartbeat := fs.Duration("heartbeat", node.DefaultHeartbeatInterval, "heartbeat interval (15-30s recommended)")
	inventoryDB := fs.String("inventory-db", "", "path to a local niuniu sqlite db for read-only inventory (defaults to <data-dir>/niuniu.db)")
	pairTimeout := fs.Duration("pair-timeout", 10*time.Minute, "how long to wait for pairing confirmation when not paired")
	pollInterval := fs.Duration("poll-interval", time.Second, "pairing status poll interval")
	if err := fs.Parse(args); err != nil {
		return err
	}
	dir := resolveNodeDataDir(*dataDirFlag)
	identity, created, err := node.LoadOrCreateIdentity(dir)
	if err != nil {
		return err
	}
	if created {
		fmt.Fprintf(stdout, "generated node identity: %s\n", identity.Fingerprint)
	}
	nodeName := strings.TrimSpace(*name)
	if nodeName == "" {
		nodeName, _ = os.Hostname()
	}

	server := strings.TrimRight(strings.TrimSpace(*serverURL), "/")
	creds, err := node.LoadCredentials(dir)
	needsPair := false
	switch {
	case errors.Is(err, node.ErrNotPaired):
		needsPair = true
	case err != nil:
		return err
	default:
		if creds.Fingerprint != identity.Fingerprint {
			needsPair = true
		} else if server == "" {
			server = creds.ServerURL
		} else if creds.ServerURL != server {
			needsPair = true
		}
	}
	if server == "" {
		return errors.New("--server is required when the node is not paired")
	}

	caps := probeCapabilities(api.Version)
	if needsPair {
		creds, err = pairWithControlPlane(parentCtx, &http.Client{}, server, dir, nodeName, identity, caps, *pairTimeout, *pollInterval, stdout)
		if err != nil {
			return err
		}
	}

	ctx, stop := signal.NotifyContext(parentCtx, os.Interrupt, syscall.SIGTERM)
	defer stop()

	inventoryFn := func() node.Inventory {
		return node.CollectInventory(dir, *inventoryDB)
	}
	fmt.Fprintf(stdout, "node starting: id=%d server=%s fingerprint=%s\n", creds.NodeID, server, identity.Fingerprint)
	sender := &nodeSenderBox{}
	executor, err := node.NewExecutor(node.ExecutorOptions{
		DataDir:   dir,
		ServerURL: server,
		Version:   api.Version,
		Send: func(typ string, payload any) error {
			return sender.send(typ, payload)
		},
	})
	if err != nil {
		return err
	}
	defer executor.Close()
	client := node.NewClient(node.RunOptions{
		ServerURL:         server,
		NodeID:            creds.NodeID,
		NodeToken:         creds.NodeToken,
		Identity:          identity.Identity,
		Fingerprint:       identity.Fingerprint,
		Version:           api.Version,
		Capabilities:      caps,
		Inventory:         inventoryFn,
		HeartbeatInterval: *heartbeat,
		OnConnected: func(ack node.HelloAckFrame) {
			fmt.Fprintf(stdout, "connected: node_id=%d heartbeat_interval=%ds\n", ack.NodeID, ack.HeartbeatIntervalSec)
		},
		OnSender: func(send func(typ string, payload any) error) {
			sender.set(send)
		},
		OnServerFrame: func(typ string, payload json.RawMessage) {
			switch typ {
			case node.FrameJobStart, node.FrameJobMessage, node.FrameJobCancel, node.FrameJobClear,
				node.FrameJobReconcile, node.FrameTermOpen, node.FrameTermInput, node.FrameTermResize, node.FrameTermClose:
				executor.HandleCommand(ctx, typ, payload)
			}
		},
		OnDisconnected: func(err error) {
			sender.clear()
			if err != nil {
				fmt.Fprintf(stderr, "node disconnected: %v\n", err)
			}
		},
	})
	err = client.Run(ctx)
	if err != nil {
		return err
	}
	fmt.Fprintln(stdout, "node stopped")
	return nil
}

// nodeSenderBox holds the current connection's signed frame sender so the
// executor can emit job frames across reconnects.
type nodeSenderBox struct {
	mu sync.RWMutex
	fn func(typ string, payload any) error
}

func (b *nodeSenderBox) set(fn func(typ string, payload any) error) {
	b.mu.Lock()
	b.fn = fn
	b.mu.Unlock()
}

func (b *nodeSenderBox) clear() {
	b.mu.Lock()
	b.fn = nil
	b.mu.Unlock()
}

func (b *nodeSenderBox) send(typ string, payload any) error {
	b.mu.RLock()
	fn := b.fn
	b.mu.RUnlock()
	if fn == nil {
		return errors.New("node: not connected")
	}
	return fn(typ, payload)
}
