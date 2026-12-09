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
// The HELLO token is `lsdp.v2` (D-15, the frozen decision row). The
// frozen spec's §3 names a second string for the same binding,
// `lsdp/2.0-tcp`; TestDialRejectsOtherWireStrings pins the D-15 reading
// this branch implements. If Mathias confirms the §3 string instead,
// change `wire` in client.go AND this test — the failure will be loud
// and local, not a silent handshake mismatch in production.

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

func TestDialRejectsDraft2Wire(t *testing.T) {
	probe, err := runHelloProbe(t, "LSDP-TCP/2.0-draft2")
	if err == nil {
		t.Fatal("Dial must refuse a draft2 HELLO reply (retired at the freeze)")
	}
	if !strings.Contains(err.Error(), "INCOMPATIBLE_HELLO") {
		t.Fatalf("expected INCOMPATIBLE_HELLO, got %v", err)
	}
	if probe.wire != "lsdp.v2" {
		t.Fatalf("HELLO wire = %q, want %q — the client must never offer draft2", probe.wire, "lsdp.v2")
	}
}

func TestDialRejectsOtherWireStrings(t *testing.T) {
	// `lsdp/2.0-tcp` is the §3 reading of the frozen spec. This branch
	// implements the D-15 reading (`lsdp.v2`); if Mathias confirms the
	// §3 string, this test must change with `wire` — see the header
	// comment above and ADR 020.
	for _, other := range []string{"lsdp/2.0-tcp", "lsdp.v2.draft2", "LSDP-TCP/2.0"} {
		_, err := runHelloProbe(t, other)
		if err == nil {
			t.Fatalf("Dial must refuse a %q HELLO reply", other)
		}
		if !strings.Contains(err.Error(), "INCOMPATIBLE_HELLO") {
			t.Fatalf("reply %q: expected INCOMPATIBLE_HELLO, got %v", other, err)
		}
	}
}
