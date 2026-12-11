package continuum

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// fakeWriter is a contract-faithful stand-in for continuum_writer:
// JSON-lines in, ack per event, frontier enforced for emitter orion.
type fakeWriter struct {
	ln     net.Listener
	mu     sync.Mutex
	events []map[string]any
	seq    uint64
}

func startFakeWriter(t *testing.T) (*fakeWriter, string) {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "writer.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeWriter{ln: ln}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go f.serve(conn)
		}
	}()
	t.Cleanup(func() { _ = ln.Close() })
	return f, sock
}

func (f *fakeWriter) serve(conn net.Conn) {
	defer conn.Close()
	r := bufio.NewReader(conn)
	for {
		line, err := r.ReadBytes('\n')
		if err != nil {
			return
		}
		var ev map[string]any
		if json.Unmarshal(line, &ev) != nil {
			return
		}
		f.mu.Lock()
		typ, _ := ev["type"].(string)
		if ev["emitter"] != "orion" || (typ != "intent" && typ != "abort" && typ != "marker") {
			f.mu.Unlock()
			_, _ = conn.Write([]byte(`{"ok":false,"error":"frontier"}` + "\n"))
			continue
		}
		f.seq++
		seq := f.seq
		f.events = append(f.events, ev)
		f.mu.Unlock()
		ack, _ := json.Marshal(map[string]any{"ok": true, "seq": seq, "hash": "h"})
		_, _ = conn.Write(append(ack, '\n'))
	}
}

func (f *fakeWriter) snapshot() []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]map[string]any(nil), f.events...)
}

func TestEmitterDisabledIsInert(t *testing.T) {
	e := New("", "")
	if e.Enabled() {
		t.Fatal("empty socket must disable the emitter")
	}
	seq, err := e.Intent(context.Background(), Decision{Lane: "program", SceneID: "s", ActivationID: "a"})
	if err != nil || seq != 0 {
		t.Fatalf("disabled emit = %d, %v", seq, err)
	}
	var nilEmitter *Emitter
	if nilEmitter.Enabled() {
		t.Fatal("nil emitter must be disabled")
	}
}

func TestEmitterIntentAbortMarker(t *testing.T) {
	f, sock := startFakeWriter(t)
	e := New(sock, "tok")
	defer e.Close()
	d := Decision{Lane: "program", SceneID: "scene-a", Version: "sha256:v", StreamID: "stream-1", ActivationID: "act-1", DecidedAt: time.Now()}
	seq, err := e.Intent(context.Background(), d)
	if err != nil || seq != 1 {
		t.Fatalf("intent = %d, %v", seq, err)
	}
	d2 := d
	d2.Lane = "preview"
	d2.ActivationID = "act-2"
	if seq, err = e.Intent(context.Background(), d2); err != nil || seq != 2 {
		t.Fatalf("preview intent = %d, %v", seq, err)
	}
	if seq, err = e.Abort(context.Background(), d2, "superseded:X"); err != nil || seq != 3 {
		t.Fatalf("abort = %d, %v", seq, err)
	}
	evs := f.snapshot()
	if len(evs) != 3 {
		t.Fatalf("events = %d", len(evs))
	}
	if evs[0]["output_id"] != "PGM" || evs[1]["output_id"] != "PVW" {
		t.Fatalf("output mapping: %v %v", evs[0]["output_id"], evs[1]["output_id"])
	}
	if evs[0]["media_time_ns"].(float64) != -1 || evs[0]["source_id"] != "scene-a" || evs[0]["token"] != "tok" {
		t.Fatalf("intent fields: %v", evs[0])
	}
	acked, failed, latency := e.Stats()
	if acked != 3 || failed != 0 || latency <= 0 {
		t.Fatalf("stats acked=%d failed=%d latency=%v", acked, failed, latency)
	}
}

func TestEmitterWriterDownFailsBounded(t *testing.T) {
	e := New(filepath.Join(t.TempDir(), "absent.sock"), "")
	start := time.Now()
	_, err := e.Intent(context.Background(), Decision{Lane: "program", SceneID: "s", ActivationID: "a"})
	if err == nil {
		t.Fatal("down writer must error (caller logs, decision stands)")
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("emission blocked decision path for %v", elapsed)
	}
	if _, failed, _ := e.Stats(); failed != 1 {
		t.Fatalf("failed = %d", failed)
	}
}

func BenchmarkEmitterIntent(b *testing.B) {
	sock := filepath.Join(b.TempDir(), "writer.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		b.Fatal(err)
	}
	defer ln.Close()
	f := &fakeWriter{ln: ln}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go f.serve(conn)
		}
	}()
	e := New(sock, "")
	defer e.Close()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		d := Decision{Lane: "program", SceneID: "scene-a", ActivationID: "act", DecidedAt: time.Now()}
		if _, err := e.Intent(context.Background(), d); err != nil {
			b.Fatal(err)
		}
	}
}
