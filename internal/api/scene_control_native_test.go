package api

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"github.com/ZabLaboratory/Orion/internal/attestation"
	"github.com/ZabLaboratory/Orion/internal/bluehost"
	"github.com/ZabLaboratory/Orion/internal/bluewire"
	"github.com/ZabLaboratory/Orion/internal/effects"
	"github.com/ZabLaboratory/Orion/internal/lsdp"
	"github.com/ZabLaboratory/Orion/internal/lsdpreception"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// Complete existing scene + unmodified published program + real native receiver
// + real CEF observer. Local test signatures are not production Canvas admission.
func TestRealNativeSceneControlVisual(t *testing.T) {
	if os.Getenv("ORION_TEST_SCENE_CONTROL_VISUAL") == "" {
		t.Skip("requires actual CEF scene-control observer")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Second)
	defer cancel()
	source, err := os.ReadFile(os.Getenv("ORION_TEST_LSML_PATH"))
	if err != nil {
		t.Fatal(err)
	}
	var original map[string]any
	if err := json.Unmarshal(source, &original); err != nil {
		t.Fatal(err)
	}
	id, sourceVersion := original["scene_id"].(string), original["scene_version"].(string)
	// The catalog selects an admitted artifact set; Solar fetches the published LSML address.
	artifactSet := sha256Digest([]byte("scene-control visual proof: admitted artifact set"))
	program, err := os.ReadFile("testdata/scene-lec-lck.program.json")
	if err != nil {
		t.Fatal(err)
	}
	envelopeBytes, digest := canvasEnvelopeWithBundle(program, source)
	var envelope resolvedSceneEnvelope
	if err := json.Unmarshal(envelopeBytes, &envelope); err != nil {
		t.Fatal(err)
	}
	reception, err := lsdpreception.New(os.Getenv("ORION_TEST_LSDP_NATIVE_ADDRESS"), "orion/state")
	if err != nil {
		t.Fatal(err)
	}
	producer := lsdpreception.NewProducer(ctx, reception)
	defer producer.Close()
	hub := lsdpreception.NewHub(producer, testLogger())
	pub, priv, _ := ed25519.GenerateKey(nil)
	reSign := func(version string) string {
		token := signedRef(t, priv, "canvas-key-1", attestation.ActionTakeOnAir, time.Now(), id, digest)
		parts := strings.Split(token, ".")
		raw, _ := base64.RawURLEncoding.DecodeString(parts[1])
		var claims map[string]any
		if err := json.Unmarshal(raw, &claims); err != nil {
			t.Fatal(err)
		}
		claims["artifact_set_digest"] = version
		claims["scene_digest"] = digest
		raw, _ = json.Marshal(claims)
		parts[1] = base64.RawURLEncoding.EncodeToString(raw)
		parts[2] = base64.RawURLEncoding.EncodeToString(ed25519.Sign(priv, []byte(parts[0]+"."+parts[1])))
		return strings.Join(parts, ".")
	}
	root := t.TempDir()
	catalog, err := OpenSceneCatalog(filepath.Join(root, "catalog"))
	if err != nil {
		t.Fatal(err)
	}
	deps := SceneIntentDeps{Trust: attestation.TrustSet{"canvas-key-1": pub}, LocatorPrefix: "scenes/", OwnerID: "owner-1", TenantID: "tenant-1", EmbeddedLocal: true, Host: bluehost.NewHost(), Catalog: catalog, Bridges: bluewire.NewRegistry(), WireFlush: producer.Flush, Logger: testLogger(), Idempotency: NewIdempotencyCache(),
		Effects: bluehost.EffectDeps{DB: effects.NewDBQueryClient(os.Getenv("ORION_TEST_QUERY_GATEWAY"), "", &http.Client{Timeout: 12 * time.Second}), DataSources: map[string]effects.DataSource{"truth": {Name: "truth", Svc: "truth"}, "ranking": {Name: "ranking", Svc: "ranking"}}}}
	laneFor := func(slot bluehost.Slot) *lsdpreception.Lane {
		if slot == bluehost.SlotOnAir {
			return hub.Lane("program")
		}
		return hub.Lane("preview")
	}
	wires := lsdp.IntentWires{Antenne: hub.Lane("program"), Preview: hub.Lane("preview"), Generation: hub}
	deps.MirrorFor = lsdp.SceneIntentMirrorFor(wires)
	deps.Activate = lsdp.SceneIntentActivate(wires)
	deps.EmitRoster = lsdp.SceneIntentEmitRoster(wires)
	deps.RecoverNative = hub.RecoverNative
	deps.BeginLaneTransition = func(slot bluehost.Slot) func(bool) { return laneFor(slot).BeginTransition() }
	deps.PresentScene = NativeScenePresenter(reception, func(slot bluehost.Slot, id, version string, raw []byte) (map[string]any, error) {
		return laneFor(slot).PrepareSource(id, version, raw)
	})
	defer func() {
		deps.Bridges.StopAll()
		if err := deps.Host.Release(bluehost.SlotOnAir, "test"); err != nil {
			t.Fatal(err)
		}
		if err := deps.Host.Release(bluehost.SlotPreview, "test"); err != nil {
			t.Fatal(err)
		}
	}()
	headers := http.Header{"X-Authenticated-User": []string{"operator-1"}, "X-Authenticated-Role": []string{"operator"}}
	makeReq := func(action, version string) sceneIntentRequest {
		return sceneIntentRequest{IntentID: "prepare-catalog", StreamID: "stream-1", Action: action, ResolvedSceneRef: reSign(version), BlueProgram: envelope.BlueProgram, BlueProgramDigest: envelope.BlueProgramDigest, LSMLBundle: envelope.LSMLBundle, LSMLBundleDigest: envelope.LSMLBundleDigest}
	}
	for _, action := range []string{"prepare-preview", "take-on-air"} {
		raw, _ := json.Marshal(makeReq(action, artifactSet))
		request := httptest.NewRequest("POST", "/", bytes.NewReader(raw))
		request.Header = headers.Clone()
		response := httptest.NewRecorder()
		postSceneCatalog(deps)(response, request)
		if response.Code != 200 {
			t.Fatalf("catalog admission: %s", response.Body.String())
		}
	}
	path := filepath.Join(root, "selection.lsml")
	controller, err := OpenSceneControl(deps, reception, path, headers)
	if err != nil {
		t.Fatal(err)
	}
	startControl := func(control *SceneControl) func() {
		runCtx, stop := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() {
			defer close(done)
			if err := control.Run(runCtx); err != nil && runCtx.Err() == nil {
				t.Errorf("scene controller stopped: %v", err)
			}
		}()
		return func() { stop(); <-done }
	}
	stopControl := startControl(controller)
	defer stopControl()
	wait := func(condition string, check func(map[string]any) bool) {
		t.Helper()
		until := time.Now().Add(20 * time.Second)
		for time.Now().Before(until) {
			state, err := reception.Read(ctx, "orion/state")
			if root, ok := state.(map[string]any); err == nil && ok && check(root) {
				return
			}
			time.Sleep(40 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %s", condition)
	}
	wait("scene control", func(state map[string]any) bool { return state["scene_control"] != nil })
	active := func(root map[string]any, lane string) string {
		control, _ := root["scene_control"].(map[string]any)
		defaults, _ := control["defaults"].(map[string]any)
		observed, _ := defaults["observed"].(map[string]any)
		status, _ := observed[lane].(map[string]any)
		if status["status"] != "active" || status["scene_id"] != id || status["scene_version"] != artifactSet {
			return ""
		}
		activation, _ := status["activation_id"].(string)
		return activation
	}
	publishPhase := func(phase string) {
		raw, _ := json.Marshal(map[string]any{"type": "control-proof", "phase": phase})
		request, err := http.NewRequestWithContext(ctx, http.MethodPost, os.Getenv("ORION_TEST_LOCAL_HTTP")+"/__render_diag", bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("Content-Type", "application/json")
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != http.StatusOK {
			t.Fatalf("observer rejected phase %s: %s", phase, response.Status)
		}
		time.Sleep(1200 * time.Millisecond)
	}
	selection := SceneSelection{SceneID: id, Version: artifactSet, StreamID: "stream-1"}
	if err = reception.WriteLeaf(ctx, "orion/state", "/scene_control/defaults/desired/program", selection); err != nil {
		t.Fatal(err)
	}
	wait("active program", func(state map[string]any) bool { return active(state, "program") != "" })
	if !deps.Host.Serving(bluehost.SlotOnAir, id, digest) {
		t.Fatal("Program identity not admitted")
	}
	publishPhase("program-active")
	if err = reception.WriteLeaf(ctx, "orion/state", "/scene_control/defaults/desired/preview", selection); err != nil {
		t.Fatal(err)
	}
	wait("active preview", func(state map[string]any) bool { return active(state, "preview") != "" })
	publishPhase("preview-active")
	// Discover every authored command through the same contracts an operator
	// consumes. No command name or business-output oracle selects the coverage.
	var portable struct{ Entrypoints []struct{ Kind string } }
	if err = json.Unmarshal(program, &portable); err != nil {
		t.Fatal(err)
	}
	declaredCalls := 0
	for _, entry := range portable.Entrypoints {
		if entry.Kind == "call" {
			declaredCalls++
		}
	}
	var repeatCommand func() *httptest.ResponseRecorder
	var matchPayload any
	for _, lane := range []string{"program", "preview"} {
		selector := ""
		if lane == "preview" {
			selector = "?target=preview"
		}
		contractsRequest := httptest.NewRequest("GET", "/api/v1/cockpit/contracts?stream_id=stream-1"+func() string {
			if lane == "preview" {
				return "&target=preview"
			}
			return ""
		}(), nil)
		contractsRequest.Header = headers.Clone()
		contractsResponse := httptest.NewRecorder()
		public := PublicDeps{SceneIntent: &deps, NativeLSDPFlush: producer.Flush, Logger: testLogger()}
		getCockpitContracts(public)(contractsResponse, contractsRequest)
		var contracts cockpitContracts
		if contractsResponse.Code != 200 || json.Unmarshal(contractsResponse.Body.Bytes(), &contracts) != nil || len(contracts.Triggers) != declaredCalls || declaredCalls == 0 {
			t.Fatalf("command discovery incomplete: %s", contractsResponse.Body.String())
		}
		for index, command := range contracts.Triggers {
			var ui struct{ Widget string }
			if len(command.UI) > 0 && json.Unmarshal(command.UI, &ui) != nil {
				t.Fatal("invalid declared command UI")
			}
			var payload any
			switch ui.Widget {
			case "":
			case "match-selector":
				// Test-input acquisition only, using this published UI contract.
				// Orion never knows the meaning of the operator's opaque payload.
				if matchPayload == nil {
					rows, queryErr := deps.Effects.DB.Query(ctx, deps.Effects.DataSources["truth"], json.RawMessage(`{"table":"matches","select":["id"],"order":[{"column":"played_at","direction":"desc"}],"limit":1}`))
					if queryErr != nil {
						t.Fatal(queryErr)
					}
					var actual []map[string]any
					if json.Unmarshal(rows.Rows, &actual) != nil || len(actual) != 1 || actual[0]["id"] == nil {
						t.Fatal("match-selector input unavailable")
					}
					matchPayload = map[string]any{"match_id": actual[0]["id"]}
				}
				payload = matchPayload
			default:
				t.Fatalf("test payload not provided for widget %q; command not covered", ui.Widget)
			}
			body, _ := json.Marshal(map[string]any{"payload": payload})
			path := "/api/v1/operator/call/" + url.PathEscape(command.BlueprintKey) + "/" + url.PathEscape(command.EntrypointID) + selector
			dispatch := func() *httptest.ResponseRecorder {
				request := httptest.NewRequest("POST", path, bytes.NewReader(body))
				request.Header = headers.Clone()
				request.SetPathValue("blueprint_id", command.BlueprintKey)
				request.SetPathValue("entrypoint_id", command.EntrypointID)
				response := httptest.NewRecorder()
				postOperatorCall(public)(response, request)
				if response.Code != 202 {
					t.Fatalf("operator %s/%s: %d %s", lane, command.EntrypointID, response.Code, response.Body.String())
				}
				requireDispatchReceipt(t, response, "fired")
				return response
			}
			response := dispatch()
			if lane == "preview" && index == 0 {
				repeatCommand = dispatch
			}
			state, readErr := reception.Read(ctx, "solar/"+lane)
			if readErr != nil {
				t.Fatal(readErr)
			}
			doc, _ := state.(map[string]any)
			if doc["scene_id"] != id || doc["scene_version"] != sourceVersion || doc["x-orion-artifact-set"] != artifactSet {
				t.Fatal("command delivered to a different scene")
			}
			phase := fmt.Sprintf("%s-command-%d", lane, index)
			var receipt any
			if err := json.Unmarshal(response.Body.Bytes(), &receipt); err != nil {
				t.Fatal(err)
			}
			actual, _ := json.Marshal(map[string]any{"phase": phase, "lane": lane, "entrypoint": command.EntrypointID, "path": path, "receipt": receipt, "nativeStateRead": true, "projection": doc["x-orion"]})
			t.Log("REAL_OPERATOR_NATIVE_PROOF " + string(actual))
			publishPhase(phase)
		}
	}
	bridge := deps.Bridges.Current(bluehost.SlotOnAir)
	oldDigest := deps.Host.Digest(bluehost.SlotOnAir)
	// Exercise a real prepare failure: this source revision is not published by Canvas.
	// The bytes and their transport digest still match, so the request reaches Solar.
	unavailable := maps.Clone(original)
	unavailable["scene_version"] = sha256Digest([]byte("unpublished LSML revision"))
	unavailableSource, err := json.Marshal(unavailable)
	if err != nil {
		t.Fatal(err)
	}
	bad := makeReq("take-on-air", sha256Digest([]byte("candidate artifact set")))
	bad.LSMLBundle = base64.StdEncoding.EncodeToString(unavailableSource)
	bad.LSMLBundleDigest = sha256Digest(unavailableSource)
	bad.IntentID = "failed-stage"
	bad.IdempotencyKey = "failed-stage"
	raw, _ := json.Marshal(bad)
	request := httptest.NewRequest("POST", "/", bytes.NewReader(raw))
	request.Header = headers.Clone()
	response := httptest.NewRecorder()
	postSceneIntent(deps)(response, request)
	var failure sceneIntentResponse
	if err := json.Unmarshal(response.Body.Bytes(), &failure); err != nil {
		t.Fatal(err)
	}
	if response.Code != http.StatusServiceUnavailable || failure.Reason != "SOLAR_PRESENTATION_FAILED" || !strings.Contains(failure.Message, "SOLAR_PREPARATION_FAILED: SOLAR_PRESENTATION_REJECTED: SOURCE_REQUEST_FAILED") {
		t.Fatalf("expected rejection of unpublished LSML during Solar prepare: %d %s", response.Code, response.Body.String())
	}
	if bridge == nil || deps.Host.Digest(bluehost.SlotOnAir) != oldDigest || deps.Bridges.Current(bluehost.SlotOnAir) != bridge {
		t.Fatalf("failed source selection displaced active Blue: %s", response.Body.String())
	}
	publishPhase("rollback")
	// A new socket alone cannot prove recovery. Identify the private receiver
	// and compare both active selections and their rendered documents across its exit.
	readPID := func() int {
		client := &http.Client{Timeout: time.Second}
		res, err := client.Get(os.Getenv("ORION_TEST_LOCAL_HTTP") + "/health")
		if err != nil {
			return 0
		}
		defer res.Body.Close()
		var health struct{ NativePID int }
		if res.StatusCode != http.StatusOK || json.NewDecoder(res.Body).Decode(&health) != nil {
			return 0
		}
		return health.NativePID
	}
	oldPID := readPID()
	if oldPID <= 0 {
		t.Fatal("private Solar receiver PID unavailable before crash")
	}
	state, err := reception.Read(ctx, "orion/state")
	if err != nil {
		t.Fatal(err)
	}
	rootState, _ := state.(map[string]any)
	lanes := []string{"program", "preview"}
	activations := map[string]string{}
	documents := map[string]any{}
	for _, lane := range lanes {
		activations[lane] = active(rootState, lane)
		documents[lane], err = reception.Read(ctx, "solar/"+lane)
		document, _ := documents[lane].(map[string]any)
		if err != nil || activations[lane] == "" || document["scene_id"] != id ||
			document["scene_version"] != sourceVersion || document["x-orion-artifact-set"] != artifactSet {
			t.Fatalf("invalid %s before receiver crash: %v", lane, err)
		}
	}
	genKey := lsdpreception.GenerationKey(id, artifactSet)
	readGeneration := func() map[string]any {
		registry, err := reception.Read(ctx, "solar/generations")
		if err != nil {
			t.Fatal(err)
		}
		generations, _ := registry.(map[string]any)
		gen, _ := generations[genKey].(map[string]any)
		return gen
	}
	generation := readGeneration()
	if generation["scene_id"] != id || generation["x-orion-artifact-set"] != artifactSet {
		t.Fatal("live generation absent before crash")
	}
	// The crash observer kills only the owned Rust child after this marker.
	publishPhase("ready-for-crash")
	wait("replacement receiver and both active lane documents", func(state map[string]any) bool {
		pid := readPID()
		if pid <= 0 || pid == oldPID {
			return false
		}
		for _, lane := range lanes {
			if active(state, lane) != activations[lane] {
				return false
			}
			document, err := reception.Read(ctx, "solar/"+lane)
			if err != nil || !reflect.DeepEqual(document, documents[lane]) {
				return false
			}
		}
		return true
	})
	if !reflect.DeepEqual(generation, readGeneration()) {
		t.Fatal("live generation changed across receiver crash")
	}
	if err = producer.Check(ctx); err != nil {
		t.Fatal(err)
	}
	publishPhase("after-crash")
	// Exercise both normal writers after recovery. A slot assignment is an
	// absolute native delta on Preview and on the current generation it owns.
	repeatCommand()
	hub.Lane("preview").EmitSlotAssignment("recovery-check", "camera-after-crash")
	if err := producer.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	preview, err := reception.Read(ctx, "solar/preview")
	if err != nil {
		t.Fatal(err)
	}
	previewDoc, _ := preview.(map[string]any)
	for _, doc := range []map[string]any{previewDoc, readGeneration()} {
		defaults, _ := doc["defaults"].(map[string]any)
		if defaults["__cam.slots.recovery-check"] != "camera-after-crash" {
			t.Fatal("post-recovery delta missing on Preview or its live generation")
		}
	}
	// Fresh controller + fresh Blue host reconstruct from the durable desired
	// config and reopened immutable catalog, after the native control is removed.
	stopControl()
	deps.Bridges.StopAll()
	if err := deps.Host.Release(bluehost.SlotOnAir, "restart"); err != nil {
		t.Fatal(err)
	}
	if err := deps.Host.Release(bluehost.SlotPreview, "restart"); err != nil {
		t.Fatal(err)
	}
	deps.Host = bluehost.NewHost()
	deps.Bridges = bluewire.NewRegistry()
	deps.Catalog, err = OpenSceneCatalog(filepath.Join(root, "catalog"))
	if err != nil {
		t.Fatal(err)
	}
	if err = reception.WriteLeaf(ctx, "orion/state", "/scene_control", nil); err != nil {
		t.Fatal(err)
	}
	controller, err = OpenSceneControl(deps, reception, path, headers)
	if err != nil {
		t.Fatal(err)
	}
	stopRestored := startControl(controller)
	defer stopRestored()
	wait("selection on fresh Orion hosts", func(state map[string]any) bool {
		for _, lane := range lanes {
			if activation := active(state, lane); activation == "" || activation == activations[lane] {
				return false
			}
		}
		return true
	})
	if !deps.Host.Serving(bluehost.SlotOnAir, id, digest) || !deps.Host.Serving(bluehost.SlotPreview, id, digest) {
		t.Fatal("fresh hosts not restored from owned cache")
	}
	publishPhase("orion-restart")
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var persisted SceneControlDocument
	if json.Unmarshal(saved, &persisted) != nil || len(persisted.Defaults.Desired) != 2 || len(persisted.Defaults.Observed) != 0 {
		t.Fatal("durable selection contains runtime state")
	}
	if after, err := os.ReadFile(os.Getenv("ORION_TEST_LSML_PATH")); err != nil || !bytes.Equal(source, after) {
		t.Fatal("source LSML mutated")
	}
	t.Log("REAL_SCENE_CONTROL_PROOF PASS: signed catalog, desired LSML, two Solar lanes, every discovered command, exact old bridge after failed stage, receiver recovery, immutable source")
}
