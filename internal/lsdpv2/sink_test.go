package lsdpv2

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

// --- minimal fake LSDP/2.0 TCP server (HELLO + BEGIN/DATA/COMMIT + ACK/ERROR) ---

type fakeFrame struct {
	kind    byte
	channel uint32
	id      uint64
	body    []byte
}

func readFakeFrame(conn net.Conn, recv *uint32) (fakeFrame, error) {
	var f fakeFrame
	header := make([]byte, 32)
	if _, err := io.ReadFull(conn, header); err != nil {
		return f, err
	}
	if string(header[:4]) != "LSDP" || header[4] != 2 {
		return f, errors.New("bad header")
	}
	length := binary.BigEndian.Uint32(header[20:24])
	seq := binary.BigEndian.Uint32(header[24:28])
	*recv++
	if seq != *recv {
		return f, fmt.Errorf("sequence gap: got %d want %d", seq, *recv)
	}
	f.kind = header[5]
	f.channel = binary.BigEndian.Uint32(header[8:12])
	f.id = binary.BigEndian.Uint64(header[12:20])
	f.body = make([]byte, length)
	_, err := io.ReadFull(conn, f.body)
	return f, err
}

func writeFakeFrame(conn net.Conn, send *uint32, f fakeFrame) error {
	*send++
	header := make([]byte, 32)
	copy(header, "LSDP")
	header[4] = 2
	header[5] = f.kind
	binary.BigEndian.PutUint32(header[8:12], f.channel)
	binary.BigEndian.PutUint64(header[12:20], f.id)
	binary.BigEndian.PutUint32(header[20:24], uint32(len(f.body)))
	binary.BigEndian.PutUint32(header[24:28], *send)
	if _, err := conn.Write(header); err != nil {
		return err
	}
	_, err := conn.Write(f.body)
	return err
}

type fakeServer struct {
	t        *testing.T
	listener net.Listener
	mu       sync.Mutex
	gets     int
	applies  []map[string]any
	// stateHash the server currently reports; apply requires beforeHash == this.
	hash string
	// failApplyOnceWith makes the next apply fail with this code, once.
	failApplyOnceWith string
	dials             int
	stateDoc          map[string]any
}

func newFakeServer(t *testing.T, hash string, stateDoc map[string]any) *fakeServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &fakeServer{t: t, listener: ln, hash: hash, stateDoc: stateDoc}
	go s.serve()
	t.Cleanup(func() { ln.Close() })
	return s
}

func (s *fakeServer) addr() string { return s.listener.Addr().String() }

func (s *fakeServer) refuseNextApply(code string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failApplyOnceWith = code
}

func (s *fakeServer) serve() {
	for {
		conn, err := s.listener.Accept()
		if err != nil {
			return
		}
		s.mu.Lock()
		s.dials++
		s.mu.Unlock()
		go s.session(conn)
	}
}

func (s *fakeServer) session(conn net.Conn) {
	defer conn.Close()
	var recv, send uint32
	hello, err := readFakeFrame(conn, &recv)
	if err != nil || hello.kind != 1 {
		return
	}
	reply, _ := json.Marshal(map[string]any{
		"wire": "lsdp/2.0-tcp", "role": "server",
		"limits": map[string]any{
			"frameBytes": 65536, "windowBytes": 1048576, "channelWindowBytes": 262144,
			"mutationReserveBytes": 65536, "messageBytes": 16777216,
			"bufferedMessageBytes": 33554432, "streamBytes": 1073741824, "channels": 32,
			"controlBytes": 8192, "receiptBytes": 8192,
			"timeoutMs": 30000, "handshakeMs": 5000, "idleMs": 120000,
		},
	})
	if err := writeFakeFrame(conn, &send, fakeFrame{kind: 1, body: reply}); err != nil {
		return
	}
	pending := map[uint32][]byte{}
	for {
		f, err := readFakeFrame(conn, &recv)
		if err != nil {
			return
		}
		switch f.kind {
		case 3: // DATA
			pending[f.channel] = append(pending[f.channel], f.body...)
			credit := make([]byte, 4)
			binary.BigEndian.PutUint32(credit, uint32(len(f.body)))
			_ = writeFakeFrame(conn, &send, fakeFrame{kind: 5, channel: 0, body: credit})
			_ = writeFakeFrame(conn, &send, fakeFrame{kind: 5, channel: f.channel, body: credit})
		case 4: // COMMIT
			body := pending[f.channel]
			delete(pending, f.channel)
			var value map[string]any
			if err := json.Unmarshal(body, &value); err != nil {
				return
			}
			s.handle(conn, &send, f.channel, f.id, value)
		}
	}
}

func (s *fakeServer) handle(conn net.Conn, send *uint32, channel uint32, id uint64, value map[string]any) {
	ack := func(result any) {
		body, _ := json.Marshal(map[string]any{"result": result})
		_ = writeFakeFrame(conn, send, fakeFrame{kind: 6, channel: channel, id: id, body: body})
	}
	fail := func(code string) {
		body, _ := json.Marshal(map[string]any{"code": code, "outcome": "rejected"})
		_ = writeFakeFrame(conn, send, fakeFrame{kind: 7, channel: channel, id: id, body: body})
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if value["kind"] == "get" {
		s.gets++
		ack(map[string]any{"target": Target, "state": s.stateDoc, "stateHash": s.hash})
		return
	}
	if value["format"] == "lsdp.apply/1" {
		if s.failApplyOnceWith != "" {
			code := s.failApplyOnceWith
			s.failApplyOnceWith = ""
			fail(code)
			return
		}
		if value["beforeHash"] != s.hash {
			fail("BASE_MISMATCH")
			return
		}
		s.applies = append(s.applies, value)
		ack(map[string]any{
			"transaction_id": value["id"], "target": Target, "level": "applied",
		})
		return
	}
	fail("UNSUPPORTED_REQUEST")
}

func testDecision() Decision {
	return Decision{
		Lane: "program", SceneID: "scene-a", Version: "sha256:" + strings.Repeat("a", 64),
		StreamID: "stream-1", ActivationID: strings.Repeat("b", 32), DecidedAt: time.Now(),
	}
}

func TestEmitAddsMissingLaneAndApplies(t *testing.T) {
	hash := "tree-sha256:" + strings.Repeat("c", 64)
	srv := newFakeServer(t, hash, map[string]any{
		"scene_control": map[string]any{"defaults": map[string]any{"desired": map[string]any{}}},
	})
	sink := New(srv.addr(), "")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := sink.Emit(ctx, testDecision()); err != nil {
		t.Fatalf("Emit: %v", err)
	}
	srv.mu.Lock()
	defer srv.mu.Unlock()
	if srv.gets != 1 || len(srv.applies) != 1 {
		t.Fatalf("gets=%d applies=%d", srv.gets, len(srv.applies))
	}
	apply := srv.applies[0]
	if apply["format"] != "lsdp.apply/1" || apply["target"] != Target ||
		apply["beforeHash"] != hash || apply["id"] != strings.Repeat("b", 32) {
		t.Fatalf("bad mutation envelope: %v", apply)
	}
	ops, _ := apply["operations"].([]any)
	if len(ops) != 1 {
		t.Fatalf("operations: %v", apply["operations"])
	}
	op, _ := ops[0].(map[string]any)
	if op["op"] != "add" || op["path"] != "/scene_control/defaults/desired/program" {
		t.Fatalf("op should add the missing lane: %v", op)
	}
	value, _ := op["value"].(map[string]any)
	if value["scene_id"] != "scene-a" || value["scene_version"] != "sha256:"+strings.Repeat("a", 64) ||
		value["stream_id"] != "stream-1" {
		t.Fatalf("bad selection value: %v", value)
	}
}

func TestEmitReplacesExistingLane(t *testing.T) {
	hash := "tree-sha256:" + strings.Repeat("c", 64)
	srv := newFakeServer(t, hash, map[string]any{
		"scene_control": map[string]any{"defaults": map[string]any{"desired": map[string]any{
			"program": map[string]any{"scene_id": "old"},
		}}},
	})
	sink := New(srv.addr(), "")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := sink.Emit(ctx, testDecision()); err != nil {
		t.Fatalf("Emit: %v", err)
	}
	srv.mu.Lock()
	defer srv.mu.Unlock()
	ops, _ := srv.applies[0]["operations"].([]any)
	op, _ := ops[0].(map[string]any)
	if op["op"] != "replace" {
		t.Fatalf("op should replace the existing lane: %v", op)
	}
}

func TestEmitRetriesOnceOnBaseMismatch(t *testing.T) {
	hash := "tree-sha256:" + strings.Repeat("c", 64)
	srv := newFakeServer(t, hash, map[string]any{
		"scene_control": map[string]any{"defaults": map[string]any{"desired": map[string]any{}}},
	})
	srv.refuseNextApply("BASE_MISMATCH")
	sink := New(srv.addr(), "")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := sink.Emit(ctx, testDecision()); err != nil {
		t.Fatalf("Emit: %v", err)
	}
	srv.mu.Lock()
	defer srv.mu.Unlock()
	if srv.gets != 2 || len(srv.applies) != 1 {
		t.Fatalf("expected 2 gets + 1 apply after retry, got gets=%d applies=%d", srv.gets, len(srv.applies))
	}
}

func TestEmitSurfacesRefusalAndRedials(t *testing.T) {
	hash := "tree-sha256:" + strings.Repeat("c", 64)
	srv := newFakeServer(t, hash, map[string]any{
		"scene_control": map[string]any{"defaults": map[string]any{"desired": map[string]any{}}},
	})
	srv.refuseNextApply("AUTH_DENIED")
	sink := New(srv.addr(), "")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := sink.Emit(ctx, testDecision())
	if err == nil || !strings.Contains(err.Error(), "AUTH_DENIED") {
		t.Fatalf("expected AUTH_DENIED, got %v", err)
	}
	// The refused connection is dropped: the next Emit redials.
	if err := sink.Emit(ctx, testDecision()); err != nil {
		t.Fatalf("second Emit: %v", err)
	}
	srv.mu.Lock()
	defer srv.mu.Unlock()
	if srv.dials != 2 {
		t.Fatalf("expected a redial after refusal, dials=%d", srv.dials)
	}
}

func TestDisabledSinkIsNoop(t *testing.T) {
	sink := New("", "")
	if sink.Enabled() {
		t.Fatal("empty address must be disabled")
	}
	if err := sink.Emit(context.Background(), testDecision()); err != nil {
		t.Fatalf("disabled Emit must be nil: %v", err)
	}
	if err := sink.Emit(context.Background(), Decision{Lane: "bogus"}); err != nil {
		t.Fatalf("disabled Emit must ignore invalid decisions: %v", err)
	}
}

func TestEmitRejectsInvalidDecision(t *testing.T) {
	sink := New("127.0.0.1:1", "")
	err := sink.Emit(context.Background(), Decision{Lane: "program"})
	if err == nil || !strings.Contains(err.Error(), "incomplete") {
		t.Fatalf("expected incomplete decision, got %v", err)
	}
}

// The real server rejects an `add` whose parent path does not exist
// (PATH_MISSING): the first decision against an empty orion/state must
// create the ancestors. Each level below is covered.
func TestEmitCreatesMissingAncestors(t *testing.T) {
	hash := "tree-sha256:" + strings.Repeat("c", 64)
	cases := []struct {
		name     string
		stateDoc map[string]any
		wantPath string
		// keys to walk inside the added value to reach the selection
		walk []string
	}{
		{"empty state", map[string]any{}, "/scene_control", []string{"defaults", "desired", "program"}},
		{"no defaults", map[string]any{"scene_control": map[string]any{}}, "/scene_control/defaults", []string{"desired", "program"}},
		{"no desired", map[string]any{"scene_control": map[string]any{"defaults": map[string]any{}}}, "/scene_control/defaults/desired", []string{"program"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := newFakeServer(t, hash, tc.stateDoc)
			sink := New(srv.addr(), "")
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := sink.Emit(ctx, testDecision()); err != nil {
				t.Fatalf("Emit: %v", err)
			}
			srv.mu.Lock()
			defer srv.mu.Unlock()
			ops, _ := srv.applies[0]["operations"].([]any)
			op, _ := ops[0].(map[string]any)
			if op["op"] != "add" || op["path"] != tc.wantPath {
				t.Fatalf("expected add %s, got %v", tc.wantPath, op)
			}
			// The selection must be nested inside the added subtree.
			value, _ := op["value"].(map[string]any)
			cursor := value
			for _, key := range tc.walk {
				next, _ := cursor[key].(map[string]any)
				if next == nil {
					t.Fatalf("missing %q in added value: %v", key, value)
				}
				cursor = next
			}
			if cursor["scene_id"] != "scene-a" {
				t.Fatalf("bad nested selection: %v", cursor)
			}
		})
	}
}
