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
// The HELLO token is `lsdp/2.0-tcp` (D-15, the frozen decision row),
// CORRIGÉ par décision Mathias 2026-12-10 ~10:06 CET : le chantier
// 2/7 (2026-12-09) avait choisi `lsdp.v2` en traitant la ligne 139
// du §3 de la spec (`wire: "lsdp/2.0-tcp"`) comme un erratum — elle
// ne l'était pas. Le token WS reste `lsdp.v2-ws` (`/` invalide en
// sous-protocole RFC 6455).
// D-15 strict (window step 5 executed 2026-12-10): the only accepted
// server HELLO wire is `lsdp/2.0-tcp`. The former transitional values
// `lsdp.v2` (the value the 2026-12-09 chantier announced),
// `LSDP-TCP/2.0-draft2` and the bare `draft2` string are now REFUSED
// (`INCOMPATIBLE_HELLO`); the client itself never offers anything but
// `lsdp/2.0-tcp`. TestDialRejectsTransitionalWireStrings pins that
// refusal; TestDialRejectsOtherWireStrings pins that anything else is
// refused too.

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
	probe, err := runHelloProbe(t, "lsdp/2.0-tcp")
	if err != nil {
		t.Fatalf("Dial against an lsdp/2.0-tcp server: %v", err)
	}
	if probe.wire != "lsdp/2.0-tcp" {
		t.Fatalf("HELLO wire = %q, want %q (D-15)", probe.wire, "lsdp/2.0-tcp")
	}
}

func TestDialRejectsTransitionalWireStrings(t *testing.T) {
	// Window step 5 (executed 2026-12-10): the former transitional
	// values are refused. A server still on the 2026-12-09 value
	// (`lsdp.v2`) or on draft2 (`LSDP-TCP/2.0-draft2`, bare `draft2`)
	// gets INCOMPATIBLE_HELLO; the bare `draft2` literal was never a
	// valid wire value. The client itself still offers only
	// `lsdp/2.0-tcp`.
	for _, transitional := range []string{"lsdp.v2", "LSDP-TCP/2.0-draft2", "draft2"} {
		probe, err := runHelloProbe(t, transitional)
		if err == nil {
			t.Fatalf("Dial must refuse a %q HELLO reply (window step 5)", transitional)
		}
		if !strings.Contains(err.Error(), "INCOMPATIBLE_HELLO") {
			t.Fatalf("reply %q: expected INCOMPATIBLE_HELLO, got %v", transitional, err)
		}
		if probe.wire != "lsdp/2.0-tcp" {
			t.Fatalf("HELLO wire = %q, want %q — the client must never offer %q", probe.wire, "lsdp/2.0-tcp", transitional)
		}
	}
}

func TestDialRejectsOtherWireStrings(t *testing.T) {
	// Anything outside {`lsdp/2.0-tcp`} is refused, including the
	// truncated `LSDP-TCP/2.0` and the former transitional values
	// (`lsdp.v2`, `LSDP-TCP/2.0-draft2`, `draft2`).
	for _, other := range []string{"lsdp.v2", "LSDP-TCP/2.0-draft2", "draft2", "lsdp.v2.draft2", "LSDP-TCP/2.0", ""} {
		_, err := runHelloProbe(t, other)
		if err == nil {
			t.Fatalf("Dial must refuse a %q HELLO reply", other)
		}
		if !strings.Contains(err.Error(), "INCOMPATIBLE_HELLO") {
			t.Fatalf("reply %q: expected INCOMPATIBLE_HELLO, got %v", other, err)
		}
	}
}
