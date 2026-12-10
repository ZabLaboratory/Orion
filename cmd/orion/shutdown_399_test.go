// Harness for Orion issue #399 (SEC-P0-6 / STA-P0-1): the production
// workload-identity rotation restarts the whole Orion process
// (`docker restart orion`) every ~6 min. This test measures what a live
// spectator-side WebSocket client actually observes across TWO such
// restarts, and whether the shutdown is a drain or a clean cut.
//
// Method: the test binary re-execs itself as a disposable server
// (ORION_399_HARNESS=server) that mounts the exact live WS surfaces
// main.go mounts — bespoke /api/v1/show/stream and LSDP/1.1
// /api/v1/show/stream.lsdp — on a real http.Server, then runs
// main.go's shutdown sequence on an OS interrupt: signal.NotifyContext
// + http.Server.Shutdown(10 s) + exit. The parent dials one bespoke and
// one LSDP client, confirms both receive a snapshot, sends a shutdown signal
// (SIGTERM on Unix or Ctrl+Break on Windows), and records what the read
// side observes (clean WS Close frame vs abrupt TCP loss) and how fast,
// then restarts the server and measures reconnect + resnapshot time.
// Two full cycles are run, matching the runbook's ≥ 2-cycle requirement
// (docs/runbooks/README.md, incident #399).
//
// What this does NOT measure: the real VPS prod loop (Orion was retired
// from the VPS on 2026-08-24, timer disabled, certificate expired — see
// docs/runbooks/orion-vps-retirement-2026-08-24.md). No live show, no
// Solar/Pulsar chain exists to observe from here; the numbers below are
// the server-side mechanism measured locally, which is exactly the part
// that decides drain vs clean cut.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/coder/websocket"

	lproto "github.com/Lumencast/lumencast-go/protocol"

	"github.com/ZabLaboratory/Orion/internal/adapters"
	"github.com/ZabLaboratory/Orion/internal/compiler"
	"github.com/ZabLaboratory/Orion/internal/lsdp"
	"github.com/ZabLaboratory/Orion/internal/obs"
	"github.com/ZabLaboratory/Orion/internal/protocol"
	"github.com/ZabLaboratory/Orion/internal/runtime"
	"github.com/ZabLaboratory/Orion/internal/ws"
)

const harnessEnv = "ORION_399_HARNESS"

// run399Server is the disposable server half of the harness. It mirrors
// main.go's wiring for the two live WS surfaces and main.go's shutdown
// sequence verbatim (signal.NotifyContext on SIGINT/SIGTERM, then
// http.Server.Shutdown with a 10 s timeout, then return).
func run399Server() int {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	registry := runtime.NewComputeRegistry()
	show := runtime.NewShow(registry, logger)
	defer show.Stop()

	graph := &compiler.Graph{
		SceneID:      "scene-1",
		SceneVersion: "sha256:test-1",
		Nodes: []compiler.GraphNode{
			{ID: "in.score", Kind: "input"},
			{ID: "out.score", Kind: "output", Path: "score.team_a", Compute: "core.passthrough", Upstream: []string{"in.score"}},
		},
		Defaults: map[string]json.RawMessage{"score.team_a": json.RawMessage(`0`)},
	}
	show.Load("scene-1", graph, &compiler.RenderBundle{SceneVersion: "sha256:test-1"})
	if err := show.SetActive("scene-1", nil); err != nil {
		fmt.Fprintf(os.Stderr, "set active: %v\n", err)
		return 1
	}

	// LSDP/1.1 wire, as in dual mode (the prod mode that restarted).
	wire, err := lsdp.NewWire(logger, nil)
	if err != nil {
		fmt.Fprintf(os.Stderr, "new wire: %v\n", err)
		return 1
	}
	show.SetMirrors(wire)

	inbox := adapters.NewInbox(show, logger, nil)
	metrics := obs.NewMetrics()
	wsServer := &ws.Server{Show: show, Inbox: inbox, Logger: logger, Metrics: metrics}

	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/show/stream", wsServer.ServeShowStream)
	// Same path rewrite the public router does (api.lsdpRoute).
	mux.Handle("/api/v1/show/stream.lsdp", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r2 := r.Clone(r.Context())
		r2.URL.Path = "/lsdp.v1"
		wire.Handler().ServeHTTP(w, r2)
	}))

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		fmt.Fprintf(os.Stderr, "listen: %v\n", err)
		return 1
	}
	// Install the signal handler BEFORE announcing LISTEN (as main.go
	// does at the top of run()): otherwise a SIGTERM landing between
	// the LISTEN print and NotifyContext kills the process with the
	// default disposition and no drain runs.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			fmt.Fprintf(os.Stderr, "serve: %v\n", err)
		}
	}()
	fmt.Printf("LISTEN %s\n", ln.Addr().String())
	_ = os.Stdout.Sync()

	// --- main.go shutdown sequence, verbatim, WITH the #399 drain ---
	<-ctx.Done()
	fmt.Println("shutdown signal received")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// Drain first: CloseAll sends 1001 GoingAway to every live
	// subscriber on both wires, before http.Server.Shutdown (which
	// never touches hijacked WS connections).
	wsServer.CloseAll(websocket.StatusGoingAway, "orion shutting down")
	wire.Close()
	fmt.Println("websocket drain sent")
	if err := srv.Shutdown(shutdownCtx); err != nil {
		fmt.Fprintf(os.Stderr, "shutdown error: %v\n", err)
	}
	fmt.Println("orion stopped")
	return 0
}

// clientOutcome classifies what a live WS client observes when the
// server goes away.
type clientOutcome struct {
	name     string
	clean    bool   // true iff the client received a WS Close frame
	code     string // Close code, or "none"
	latency  time.Duration
	rawError string
}

func readUntilClose(t *testing.T, c *websocket.Conn, name string) clientOutcome {
	t.Helper()
	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for {
		_, _, err := c.Read(ctx)
		if err == nil {
			continue // frames before the shutdown (ping etc.) are ignored
		}
		lat := time.Since(start)
		var ce websocket.CloseError
		if errors.As(err, &ce) {
			return clientOutcome{name: name, clean: ce.Code == websocket.StatusNormalClosure || ce.Code == websocket.StatusGoingAway, code: ce.Code.String(), latency: lat, rawError: err.Error()}
		}
		return clientOutcome{name: name, clean: false, code: "none", latency: lat, rawError: err.Error()}
	}
}

func dialBespoke(t *testing.T, base string) *websocket.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, resp, err := websocket.Dial(ctx, base+"/api/v1/show/stream", &websocket.DialOptions{HTTPHeader: http.Header{
		"X-Authenticated-User": {"user-1"},
		"X-Authenticated-Role": {"operator"},
	}})
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		t.Fatalf("dial bespoke: %v", err)
	}
	// Subscribe, then expect the snapshot (same as TestWS_OperatorEndToEnd).
	if err := c.Write(ctx, websocket.MessageText, []byte(`{"type":"subscribe","v":1,"since_sequence":null}`)); err != nil {
		t.Fatalf("bespoke subscribe: %v", err)
	}
	_, raw, err := c.Read(ctx)
	if err != nil {
		t.Fatalf("bespoke snapshot read: %v", err)
	}
	var snap protocol.Snapshot
	if err := json.Unmarshal(raw, &snap); err != nil || snap.Type != protocol.TypeSnapshot {
		t.Fatalf("bespoke first frame not a snapshot: %q / %v", raw, err)
	}
	return c
}

func dialLSDP(t *testing.T, base string) *websocket.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, resp, err := websocket.Dial(ctx, base+"/api/v1/show/stream.lsdp", &websocket.DialOptions{
		Subprotocols: []string{lproto.SubProtocolV1_1},
		HTTPHeader: http.Header{
			"X-Authenticated-User": {"user-abc"},
			"X-Authenticated-Role": {"operator"},
		},
	})
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		t.Fatalf("dial lsdp: %v", err)
	}
	sub, _ := lproto.Encode(&lproto.Subscribe{})
	if err := c.Write(ctx, websocket.MessageText, sub); err != nil {
		t.Fatalf("lsdp subscribe: %v", err)
	}
	// First frame must be the snapshot (live mode, scene active).
	_, raw, err := c.Read(ctx)
	if err != nil {
		t.Fatalf("lsdp snapshot read: %v", err)
	}
	if _, err := lproto.DecodeServer(raw); err != nil {
		t.Fatalf("lsdp first frame undecodable: %q / %v", raw, err)
	}
	return c
}

// startServer spawns this test binary in server mode and returns the
// process plus its http base URL.
func startServer(t *testing.T) (*exec.Cmd, string) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=TestOrion399HarnessServer", "-test.v")
	configureShutdownProcess(cmd)
	cmd.Env = append(os.Environ(), harnessEnv+"=server")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})
	reader := bufio.NewReader(stdout)
	// The child is a `go test` binary: it prints its own `=== RUN ...`
	// banners to stdout before the harness prints LISTEN. Skip every
	// non-LISTEN line, with a hard deadline so a wedged child fails
	// the test instead of hanging it.
	lineCh := make(chan string, 1)
	errCh := make(chan error, 1)
	go func() {
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				errCh <- err
				return
			}
			if strings.HasPrefix(line, "LISTEN ") {
				lineCh <- strings.TrimSpace(line)
				return
			}
		}
	}()
	deadline := time.After(30 * time.Second)
	for {
		select {
		case line := <-lineCh:
			return cmd, "http://" + strings.TrimPrefix(line, "LISTEN ")
		case err := <-errCh:
			_ = cmd.Wait()
			t.Fatalf("server stdout closed before LISTEN: %v", err)
		case <-deadline:
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			t.Fatalf("server did not print LISTEN within 30s")
		}
	}
}

// TestOrion399HarnessServer is the re-exec entry point. It never runs
// as a normal test; the parent drives it as a subprocess.
func TestOrion399HarnessServer(t *testing.T) {
	if os.Getenv(harnessEnv) != "server" {
		t.Skip("harness server entry point (run via TestOrion399_RestartImpact)")
	}
	os.Exit(run399Server())
}

func TestOrion399_RestartImpact(t *testing.T) {
	if os.Getenv(harnessEnv) == "server" {
		t.Skip("parent test only")
	}
	for cycle := 1; cycle <= 2; cycle++ {
		cmd, base := startServer(t)

		bespoke := dialBespoke(t, base)
		lsdpConn := dialLSDP(t, base)
		t.Logf("cycle %d: both clients live (snapshot received), base=%s", cycle, base)

		// Observe the shutdown concurrently on both clients.
		bespokeCh := make(chan clientOutcome, 1)
		lsdpCh := make(chan clientOutcome, 1)
		go func() { bespokeCh <- readUntilClose(t, bespoke, "bespoke /show/stream") }()
		go func() { lsdpCh <- readUntilClose(t, lsdpConn, "lsdp /show/stream.lsdp") }()

		// `docker restart orion` sends SIGTERM first.
		t0 := time.Now()
		if err := signalShutdown(cmd); err != nil {
			t.Fatalf("cycle %d: signal shutdown: %v", cycle, err)
		}
		bespokeOut := <-bespokeCh
		lsdpOut := <-lsdpCh
		_ = bespoke.Close(websocket.StatusNormalClosure, "")
		_ = lsdpConn.Close(websocket.StatusNormalClosure, "")
		if err := cmd.Wait(); err != nil {
			t.Fatalf("cycle %d: server exit: %v", cycle, err)
		}
		exitLatency := time.Since(t0)
		t.Logf("cycle %d: bespoke clean=%v code=%s latency=%s err=%q", cycle, bespokeOut.clean, bespokeOut.code, bespokeOut.latency, bespokeOut.rawError)
		t.Logf("cycle %d: lsdp    clean=%v code=%s latency=%s err=%q", cycle, lsdpOut.clean, lsdpOut.code, lsdpOut.latency, lsdpOut.rawError)
		t.Logf("cycle %d: process exit latency=%s (signal->exit)", cycle, exitLatency)

		// Reconnect + resnapshot: the spectator-side recovery.
		t1 := time.Now()
		cmd2, base2 := startServer(t)
		b2 := dialBespoke(t, base2)
		l2 := dialLSDP(t, base2)
		resync := time.Since(t1)
		t.Logf("cycle %d: reconnect+resnapshot both clients in %s", cycle, resync)
		_ = b2.Close(websocket.StatusNormalClosure, "")
		_ = l2.Close(websocket.StatusNormalClosure, "")
		if err := signalShutdown(cmd2); err != nil {
			t.Fatalf("cycle %d: stop second server: %v", cycle, err)
		}
		if err := cmd2.Wait(); err != nil {
			t.Fatalf("cycle %d: second server exit: %v", cycle, err)
		}

		if !bespokeOut.clean || !lsdpOut.clean {
			t.Errorf("cycle %d: expected a clean drain (WS Close frame) on both surfaces, got bespoke clean=%v code=%s lsdp clean=%v code=%s", cycle, bespokeOut.clean, bespokeOut.code, lsdpOut.clean, lsdpOut.code)
		}
		if bespokeOut.code != websocket.StatusGoingAway.String() || lsdpOut.code != websocket.StatusGoingAway.String() {
			t.Errorf("cycle %d: expected Close code 1001 GoingAway on both surfaces, got bespoke=%s lsdp=%s", cycle, bespokeOut.code, lsdpOut.code)
		}
	}
}
