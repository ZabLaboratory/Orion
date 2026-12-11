package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/ZabLaboratory/Orion/internal/attestation"
	"github.com/ZabLaboratory/Orion/internal/continuum"
	"github.com/ZabLaboratory/Orion/internal/lsdpreception"
	"github.com/ZabLaboratory/Orion/internal/lsdpv2"
	native "github.com/ZabLaboratory/Orion/third_party/lsdpnative"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"
)

type SceneSelection struct {
	SceneID  string `json:"scene_id"`
	Version  string `json:"scene_version"`
	StreamID string `json:"stream_id"`
}
type SceneControlDocument struct {
	LSML     string         `json:"lsml"`
	Schema   string         `json:"schema"`
	SceneID  string         `json:"scene_id"`
	Layout   map[string]any `json:"layout"`
	Defaults struct {
		Desired        map[string]SceneSelection     `json:"desired"`
		Observed       map[string]any                `json:"observed"`
		LaneCommit     *lsdpreception.LaneCommit     `json:"lane_commit,omitempty"`
		ReleaseProgram *lsdpreception.ProgramRelease `json:"release_program,omitempty"`
		InspectProgram *lsdpreception.ProgramInspect `json:"inspect_program,omitempty"`
	} `json:"defaults"`
}

func NewSceneControlDocument() SceneControlDocument {
	d := SceneControlDocument{LSML: "1.2", Schema: "orion.scene-control.v1", SceneID: "orion-scene-control", Layout: map[string]any{"type": "frame", "children": []any{}}}
	d.Defaults.Desired = map[string]SceneSelection{}
	d.Defaults.Observed = map[string]any{}
	return d
}

type SceneControl struct {
	deps        SceneIntentDeps
	reception   *lsdpreception.Reception
	path        string
	headers     http.Header
	mu          sync.Mutex
	desired     map[string]SceneSelection
	current     map[string]string
	observed    map[string]any
	opMu        sync.Mutex
	seenCommit  string
	seenRelease string
	seenInspect string
	inFlight    map[string]context.CancelFunc
	// decisionSink publishes each accepted selection to the LSDP/2.0
	// server (Orion decides, the server holds the state). Nil or
	// disabled = no publication; the local decision is unaffected.
	decisionSink *lsdpv2.Sink
	// continuumEmitter journals each decision as a Continuum intent
	// before execution is requested (trinité Pulsar: Orion decides,
	// Continuum journals/replays, the engine states execution). Nil
	// or disabled = no journaling; the local decision is unaffected.
	continuumEmitter *continuum.Emitter
}

// SetDecisionSink installs the LSDP/2.0 decision sink. Call once at
// boot, before Run. A nil or disabled sink publishes nothing.
func (c *SceneControl) SetDecisionSink(sink *lsdpv2.Sink) {
	c.decisionSink = sink
}

// SetContinuumEmitter installs the Continuum decision emitter. Call
// once at boot, before Run. A nil or disabled emitter journals
// nothing and changes no behaviour.
func (c *SceneControl) SetContinuumEmitter(emitter *continuum.Emitter) {
	c.continuumEmitter = emitter
}

func OpenSceneControl(deps SceneIntentDeps, reception *lsdpreception.Reception, path string, headers http.Header) (*SceneControl, error) {
	if deps.Catalog == nil || !deps.EmbeddedLocal || !filepath.IsAbs(path) {
		return nil, errors.New("SCENE_CONTROL_CONFIG_INVALID")
	}
	c := &SceneControl{deps: deps, reception: reception, path: path, headers: headers.Clone(), desired: map[string]SceneSelection{}, current: map[string]string{}, inFlight: map[string]context.CancelFunc{}}
	raw, err := os.ReadFile(path)
	if err == nil {
		if len(raw) > 65536 {
			return nil, errors.New("SCENE_CONTROL_LIMIT")
		}
		var d SceneControlDocument
		if json.Unmarshal(raw, &d) != nil || validateSceneControl(d) != nil {
			return nil, errors.New("SCENE_CONTROL_INVALID")
		}
		c.desired = d.Defaults.Desired
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	return c, nil
}
func validateSceneControl(d SceneControlDocument) error {
	if d.LSML != "1.2" || d.Schema != "orion.scene-control.v1" || d.SceneID != "orion-scene-control" || d.Layout == nil || d.Defaults.Desired == nil || d.Defaults.Observed == nil || len(d.Defaults.Desired) > 2 {
		return errors.New("SCENE_CONTROL_INVALID")
	}
	for lane, s := range d.Defaults.Desired {
		if lane != "program" && lane != "preview" || s.SceneID == "" || s.Version == "" || s.StreamID == "" || len(s.SceneID) > 128 || len(s.Version) > 128 || len(s.StreamID) > 128 {
			return errors.New("SCENE_CONTROL_SELECTION_INVALID")
		}
	}
	return nil
}
func selectionKey(s SceneSelection) string {
	raw, _ := json.Marshal(s)
	hash := sha256.Sum256(raw)
	return hex.EncodeToString(hash[:])
}

// Run watches only the shared native resource. Changes to observed fields never
// trigger another Blue activation. Each lane cancels/joins its own predecessor.
func (c *SceneControl) Run(ctx context.Context) error {
	state, err := c.reception.Read(ctx, "orion/state")
	if err != nil {
		return err
	}
	root, _ := state.(map[string]any)
	if root["scene_control"] == nil {
		d := NewSceneControlDocument()
		d.Defaults.Desired = c.desired
		if err = c.reception.WriteLeaf(ctx, "orion/state", "/scene_control", d); err != nil {
			return err
		}
	}
	queues := map[string]chan SceneSelection{"program": make(chan SceneSelection, 1), "preview": make(chan SceneSelection, 1)}
	var workers sync.WaitGroup
	for lane, queue := range queues {
		workers.Add(1)
		go func(lane string, queue chan SceneSelection) { defer workers.Done(); c.lane(ctx, lane, queue) }(lane, queue)
	}
	defer workers.Wait()
	// Observation writes and reconnect snapshots are not new selection intent.
	// Keep failed attempts admitted once as well: otherwise their own failed
	// observation schedules another attempt and creates an unbounded write loop.
	lastDesired := map[string]SceneSelection{}
	lastControl := NewSceneControlDocument()
	c.reception.Watch(ctx, "orion/state", func(state any) {
		root, _ := state.(map[string]any)
		if root["scene_control"] == nil {
			c.recoverNative(ctx, lastControl)
			return
		}
		raw, err := json.Marshal(root["scene_control"])
		var d SceneControlDocument
		if err != nil || len(raw) > 65536 || json.Unmarshal(raw, &d) != nil || validateSceneControl(d) != nil {
			c.log("invalid native scene control", errors.New("SCENE_CONTROL_INVALID"))
			return
		}
		lastControl = d
		c.mu.Lock()
		c.desired = d.Defaults.Desired
		c.mu.Unlock()
		if d.Defaults.LaneCommit != nil {
			raw, _ := json.Marshal(d.Defaults.LaneCommit)
			if string(raw) != c.seenCommit {
				c.seenCommit = string(raw)
				if desired, committed := c.commitLaneRoles(ctx, *d.Defaults.LaneCommit, d.Defaults.Desired, d.Defaults.Observed); committed {
					d.Defaults.Desired = desired
				}
			}
		}
		if d.Defaults.InspectProgram != nil {
			raw, _ := json.Marshal(d.Defaults.InspectProgram)
			if string(raw) != c.seenInspect {
				c.seenInspect = string(raw)
				c.inspectProgram(ctx, *d.Defaults.InspectProgram)
			}
		}
		if d.Defaults.ReleaseProgram != nil {
			raw, _ := json.Marshal(d.Defaults.ReleaseProgram)
			if string(raw) != c.seenRelease {
				c.seenRelease = string(raw)
				releaseCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
				if desired, changed := c.releaseProgram(releaseCtx, *d.Defaults.ReleaseProgram, d.Defaults.Desired); changed {
					d.Defaults.Desired = desired
				}
				cancel()
			}
		}
		for lane := range lastDesired {
			if _, exists := d.Defaults.Desired[lane]; !exists {
				delete(lastDesired, lane)
			}
		}
		for lane, selection := range d.Defaults.Desired {
			if previous, exists := lastDesired[lane]; exists && previous == selection {
				continue
			}
			lastDesired[lane] = selection
			queue := queues[lane]
			select {
			case queue <- selection:
			default:
				select {
				case <-queue:
				default:
				}
				queue <- selection
			}
		}
	}, func(err error) { c.log("scene-control subscription reconnecting", err) })
	return ctx.Err()
}

// Reconnection to an empty receiver is a delivery recovery of the live owners.
// Keep activation identities and their command results; re-running selectScene
// would construct another Blue instance and repeat its on-start effects.
func (c *SceneControl) recoverNative(ctx context.Context, previous SceneControlDocument) {
	for ctx.Err() == nil {
		attempt, cancel := context.WithTimeout(ctx, 5*time.Second)
		state, err := c.reception.Read(attempt, "orion/state")
		root, _ := state.(map[string]any)
		if err == nil && root["scene_control"] != nil {
			cancel()
			return // A concurrent controller has already supplied the authority.
		}
		if err == nil && c.opMu.TryLock() {
			document := NewSceneControlDocument()
			c.mu.Lock()
			document.Defaults.Desired = maps.Clone(c.desired)
			document.Defaults.Observed = maps.Clone(previous.Defaults.Observed)
			for lane, value := range c.observed {
				document.Defaults.Observed[lane] = value
			}
			c.mu.Unlock()
			if c.deps.RecoverNative != nil {
				err = c.deps.RecoverNative(attempt)
			}
			if err == nil {
				err = c.reception.WriteLeavesFromState(attempt, "orion/state", func(state any) ([]any, error) {
					root, _ := state.(map[string]any)
					if root["scene_control"] != nil {
						return nil, nil
					}
					return []any{map[string]any{"op": "add", "path": "/scene_control", "value": document}}, nil
				})
			}
			c.opMu.Unlock()
			cancel()
			if err == nil {
				return
			}
		} else if err == nil {
			err = errors.New("NATIVE_RECOVERY_SELECTION_BUSY")
		}
		cancel()
		c.log("native scene recovery unavailable", err)
		if errors.Is(err, lsdpreception.ErrNativeRecoveryStopped) {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(250 * time.Millisecond):
		}
	}
}

func (c *SceneControl) rememberObservation(lane string, value any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.observed == nil {
		c.observed = map[string]any{}
	}
	c.observed[lane] = value
}
func (c *SceneControl) lane(ctx context.Context, lane string, queue chan SceneSelection) {
	var cancel context.CancelFunc
	var done chan struct{}
	defer func() {
		if cancel != nil {
			cancel()
		}
		if done != nil {
			<-done
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return
		case selection := <-queue:
			key := selectionKey(selection)
			c.mu.Lock()
			current := c.current[lane]
			desired := c.desired[lane]
			c.mu.Unlock()
			if key == current || selection != desired {
				continue
			}
			if cancel != nil {
				cancel()
			}
			if done != nil {
				<-done
			}
			attempt, stopAttempt := context.WithTimeout(ctx, 40*time.Second)
			cancel = stopAttempt
			c.mu.Lock()
			if c.inFlight == nil {
				c.inFlight = map[string]context.CancelFunc{}
			}
			c.inFlight[lane] = stopAttempt
			c.mu.Unlock()
			taskDone := make(chan struct{})
			done = taskDone
			go func() {
				defer close(taskDone)
				defer stopAttempt()
				c.opMu.Lock()
				defer c.opMu.Unlock()
				c.mu.Lock()
				valid := c.desired[lane] == selection && c.current[lane] != key
				c.mu.Unlock()
				if valid {
					c.selectScene(attempt, lane, selection)
				}
			}()
		}
	}
}
func (c *SceneControl) persist() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	d := NewSceneControlDocument()
	d.Defaults.Desired = c.desired
	raw, err := json.Marshal(d)
	if err != nil {
		return err
	}
	return writeControlFile(c.path, raw)
}
func (c *SceneControl) selectScene(ctx context.Context, lane string, selection SceneSelection) {
	id, err := native.NewID()
	if err != nil {
		c.log("selection identity unavailable", err)
		return
	}
	observe := func(status, reason string) {
		ackCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		value := map[string]any{"activation_id": id, "scene_id": selection.SceneID, "scene_version": selection.Version, "status": status}
		if reason != "" {
			value["reason"] = reason
		}
		c.rememberObservation(lane, value)
		if err := c.reception.WriteLeaf(ackCtx, "orion/state", "/scene_control/defaults/observed/"+lane, value); err != nil {
			c.log("selection observation unavailable", err)
		}
	}
	if err = c.persist(); err != nil {
		observe("failed", "SCENE_CONTROL_PERSIST_FAILED")
		return
	}
	observe("preparing", "")
	action := attestation.ActionPreparePreview
	if lane == "program" {
		action = attestation.ActionTakeOnAir
	}
	principal := authSource.FromHeaders(c.headers).UserID
	req, err := c.deps.Catalog.get(principal, selection.SceneID, selection.Version, selection.StreamID, string(action))
	if err != nil {
		observe("failed", "SCENE_CATALOG_UNAVAILABLE")
		return
	}
	req.IntentID = id
	req.IdempotencyKey = id
	// Continuum intent: the decision is journaled BEFORE execution
	// is requested, so the journal's causal order is intent < engine
	// take and the writer can correlate the two. Best-effort with a
	// short deadline (internal/continuum): a down writer is logged
	// and the decision stands, exactly like the LSDP/2.0 sink below.
	decision := continuum.Decision{
		Lane: lane, SceneID: selection.SceneID, Version: selection.Version,
		StreamID: selection.StreamID, ActivationID: id, DecidedAt: time.Now(),
	}
	journaled := false
	if c.continuumEmitter.Enabled() {
		// Background context: a superseded (cancelled) decision must
		// still be journaled, then aborted below — the journal is the
		// causal record, including of decisions that never took
		// effect. The emitter's own deadline bounds the wait.
		if _, err := c.continuumEmitter.Intent(context.Background(), decision); err != nil {
			c.log("continuum intent emit failed", err)
		} else {
			journaled = true
		}
	}
	abortJournaled := func(reason string) {
		if journaled {
			if _, err := c.continuumEmitter.Abort(context.Background(), decision, reason); err != nil {
				c.log("continuum abort emit failed", err)
			}
		}
	}
	raw, err := json.Marshal(req)
	if err != nil {
		abortJournaled("SCENE_CATALOG_INVALID")
		observe("failed", "SCENE_CATALOG_INVALID")
		return
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://127.0.0.1/api/v1/host/scene-intent", bytes.NewReader(raw))
	if err != nil {
		abortJournaled("SCENE_CONTROL_REQUEST_FAILED")
		observe("failed", "SCENE_CONTROL_REQUEST_FAILED")
		return
	}
	request.Header = c.headers.Clone()
	response := &controlResponse{header: http.Header{}}
	postSceneIntent(c.deps)(response, request)
	var result sceneIntentResponse
	if json.Unmarshal(response.body.Bytes(), &result) != nil {
		abortJournaled("SCENE_CONTROL_RESPONSE_INVALID")
		observe("failed", "SCENE_CONTROL_RESPONSE_INVALID")
		return
	}
	if response.status != http.StatusOK {
		status := "failed"
		if ctx.Err() != nil {
			status = "superseded"
		}
		abortJournaled(status + ":" + result.Reason)
		observe(status, result.Reason)
		return
	}
	observe("active", "")
	c.mu.Lock()
	c.current[lane] = selectionKey(selection)
	c.mu.Unlock()
	// LSDP/2.0 decision publication (Orion decides → LSDP server holds
	// the state → Solar hosts → Vision renders). Best-effort: the local
	// decision above already stands; a failed publication is logged,
	// never retried here, and never applied half-way by the server.
	if c.decisionSink != nil && c.decisionSink.Enabled() {
		if err := c.decisionSink.Emit(ctx, lsdpv2.Decision{
			Lane:         lane,
			SceneID:      selection.SceneID,
			Version:      selection.Version,
			StreamID:     selection.StreamID,
			ActivationID: id,
			DecidedAt:    time.Now(),
		}); err != nil {
			c.log("lsdpv2 decision publish failed", err)
		}
	}
}
func (c *SceneControl) log(message string, err error) {
	if c.deps.Logger != nil {
		c.deps.Logger.Warn(message, "err", err)
	}
}

type controlResponse struct {
	header http.Header
	body   bytes.Buffer
	status int
}

func (w *controlResponse) Header() http.Header { return w.header }
func (w *controlResponse) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}
func (w *controlResponse) Write(bytes []byte) (int, error) {
	if w.status == 0 {
		w.status = 200
	}
	if w.body.Len()+len(bytes) > 65536 {
		return 0, fmt.Errorf("scene control response limit")
	}
	return w.body.Write(bytes)
}
