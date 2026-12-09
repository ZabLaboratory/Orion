package lsdpnative

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

// --- D-15 wire-rename pins (LSDP/2.0 freeze, branch Anaïs-Recherche-orion-lsdp2-gel) ---
//
// The HELLO token is `lsdp.v2` (D-15, the frozen decision row), tranché
// chantier 2/7 (2026-12-09) : valeur unique. La ligne 139 du §3 de la
// spec (`wire: "lsdp/2.0-tcp"`) était un erratum, corrigé côté
// `lumencast-protocol` (branche `Anaïs-Recherche-lsdp-2-wire-d15`).
// D15-WINDOW: a server HELLO is also accepted under `lsdp/2.0-tcp`
// and `LSDP-TCP/2.0-draft2` (transitional, window step 5 removes them);
// the client itself never offers anything but `lsdp.v2`.
// TestDialAcceptsTransitionalWireStrings pins that window acceptance;
// TestDialRejectsOtherWireStrings pins that anything else is refused.

type helloProbe struct {
	wire string
}

func runHelloProbe(t *testing.T, replyWire string) (*helloProbe, error) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	probe := &helloProbe{}
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		header := make([]byte, 32)
		if _, err := io.ReadFull(conn, header); err != nil {
			return
		}
		length := binary.BigEndian.Uint32(header[20:24])
		body := make([]byte, length)
		if _, err := io.ReadFull(conn, body); err != nil {
			return
		}
		var hello struct {
			Wire string `json:"wire"`
		}
		_ = json.Unmarshal(body, &hello)
		probe.wire = hello.Wire
		reply, _ := json.Marshal(map[string]any{
			"wire": replyWire, "role": "server",
			"limits": map[string]any{
				"frameBytes": 65536, "windowBytes": 1048576, "channelWindowBytes": 262144,
				"mutationReserveBytes": 65536, "messageBytes": 16777216,
				"bufferedMessageBytes": 33554432, "streamBytes": 1073741824, "channels": 32,
				"controlBytes": 8192, "receiptBytes": 8192,
				"timeoutMs": 30000, "handshakeMs": 5000, "idleMs": 120000,
			},
		})
		out := make([]byte, 32)
		copy(out, "LSDP")
		out[4] = 2
		out[5] = 1
		binary.BigEndian.PutUint32(out[20:24], uint32(len(reply)))
		binary.BigEndian.PutUint32(out[24:28], 1)
		_, _ = conn.Write(out)
		_, _ = conn.Write(reply)
		// Hold the connection briefly so Dial can return before we close.
		time.Sleep(200 * time.Millisecond)
	}()
	t.Cleanup(func() {
		ln.Close()
		<-done
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	client, err := Dial(ctx, ln.Addr().String(), "", nil)
	if err == nil {
		_ = client.Close()
	}
	return probe, err
}

func TestDialSendsFrozenWire(t *testing.T) {
	probe, err := runHelloProbe(t, "lsdp.v2")
	if err != nil {
		t.Fatalf("Dial against an lsdp.v2 server: %v", err)
	}
	if probe.wire != "lsdp.v2" {
		t.Fatalf("HELLO wire = %q, want %q (D-15)", probe.wire, "lsdp.v2")
	}
}

func TestDialAcceptsTransitionalWireStrings(t *testing.T) {
	// D15-WINDOW: a server still on the §3 string (`lsdp/2.0-tcp`,
	// announced by the previous native branch) or on draft2 answers
	// with that string; the client accepts it so any side can migrate
	// first inside the window. The client itself still offers only
	// `lsdp.v2`. Window step 5 removes this acceptance (and this test
	// becomes a refusal test again).
	for _, transitional := range []string{"lsdp/2.0-tcp", "LSDP-TCP/2.0-draft2"} {
		probe, err := runHelloProbe(t, transitional)
		if err != nil {
			t.Fatalf("Dial against a %q server: %v", transitional, err)
		}
		if probe.wire != "lsdp.v2" {
			t.Fatalf("HELLO wire = %q, want %q — the client must never offer %q", probe.wire, "lsdp.v2", transitional)
		}
	}
}

func TestDialRejectsOtherWireStrings(t *testing.T) {
	// Anything outside {`lsdp.v2`, `lsdp/2.0-tcp`, `LSDP-TCP/2.0-draft2`}
	// is refused, including the draft2 WS sub-protocol name and the
	// truncated `LSDP-TCP/2.0`.
	for _, other := range []string{"lsdp.v2.draft2", "LSDP-TCP/2.0", ""} {
		_, err := runHelloProbe(t, other)
		if err == nil {
			t.Fatalf("Dial must refuse a %q HELLO reply", other)
		}
		if !strings.Contains(err.Error(), "INCOMPATIBLE_HELLO") {
			t.Fatalf("reply %q: expected INCOMPATIBLE_HELLO, got %v", other, err)
		}
	}
}
