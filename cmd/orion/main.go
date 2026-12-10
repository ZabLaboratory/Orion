// Command orion is the Orion v2 service entry point.
// Wires config → runtime → adapters → ws → api into a single process.
// Per ADR 004 § 1, this is the only place global state lives; everything
// else is constructed and passed in. Stateless since #15/#331
// (ADR-BLUE-012): no store, the scene path is attestation-driven.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/coder/websocket"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/ZabLaboratory/Orion/internal/adapters"
	"github.com/ZabLaboratory/Orion/internal/api"
	"github.com/ZabLaboratory/Orion/internal/auth"
	"github.com/ZabLaboratory/Orion/internal/bluehost"
	"github.com/ZabLaboratory/Orion/internal/bluewire"
	"github.com/ZabLaboratory/Orion/internal/config"
	"github.com/ZabLaboratory/Orion/internal/effects"
	"github.com/ZabLaboratory/Orion/internal/lsdp"
	"github.com/ZabLaboratory/Orion/internal/lsdpreception"
	"github.com/ZabLaboratory/Orion/internal/obs"
	"github.com/ZabLaboratory/Orion/internal/providers"
	"github.com/ZabLaboratory/Orion/internal/runtime"
	"github.com/ZabLaboratory/Orion/internal/ws"
)

func main() {
	if err := run(); err != nil {
		_, _ = os.Stderr.WriteString("orion: " + err.Error() + "\n")
		os.Exit(1)
	}
}

// run holds the actual main body so deferred cleanup runs on every
// exit path. main() only handles the final os.Exit, sidestepping the
// "exit-after-defer" trap.
func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	logger := obs.NewLogger(cfg)
	slog.SetDefault(logger)
	metrics := obs.NewMetrics()

	logger.Info("orion starting",
		"listen", cfg.ListenAddr,
		"internal", cfg.InternalAddr,
		"public_base_url", cfg.PublicBaseURL,
		"tick_hz", cfg.TickHz,
		"profile", string(cfg.Profile),
	)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if cfg.NativeLSDPAddress == "" {
		return errors.New("ORION_LSDP_NATIVE_ADDRESS_REQUIRED")
	}
	reception, err := lsdpreception.New(cfg.NativeLSDPAddress, cfg.NativeLSDPResource)
	if err != nil {
		return err
	}
	if err := reception.Check(ctx); err != nil {
		return fmt.Errorf("shared native LSDP not ready: %w", err)
	}
	producer := lsdpreception.NewProducer(ctx, reception)
	defer producer.Close()
	nativeHub := lsdpreception.NewHub(producer, logger)
	if reception.PhysicalLanes.Load() {
		nativeHub.EnablePhysicalLanes()
	}

	// Orion has one executable posture now: the Prism-embedded local sidecar.
	// config.Load rejects the retired remote profile; keep this guard at the
	// process boundary as well so a hand-built Config cannot select
	// header-trusted remote wiring in a future launcher.
	if !cfg.Profile.IsEmbeddedLocal() {
		return errors.New("orion: only the embedded-local profile is supported")
	}
	local, err := auth.NewLocalOperatorAuth(cfg.LocalAuthSecret, cfg.LocalAuthUser)
	if err != nil {
		return err
	}
	var authSource auth.AuthSource = local
	logger.Info("auth source selected", "profile", string(cfg.Profile), "source", "local-operator")

	// Scene persistence and the validated-record store remain retired. The
	// scene path is driven by ZabCanvas's resolved-scene-ref attestation. The
	// encrypted service-token state below is file-backed in Prism's local
	// user-data directory; this process opens no database connection.

	// Runtime: compute registry → show → tick → test sessions.
	registry := runtime.NewComputeRegistry()
	show := runtime.NewShow(registry, logger)
	// Exec-layer observability (ADR 003 §3.1.6, issue #82):
	// orion_event_shed_total / orion_task_preempt_total /
	// orion_parked_tasks land on the internal scrape endpoint.
	show.SetExecMetrics(metrics)
	// WS fanout back-pressure observability (Orion#274, ADR-BLUE-012
	// §12/B8): orion_ws_dropped_total{reason="collapse"|"stuck_timeout"}.
	show.SetWSMetrics(metrics)
	defer show.Stop()

	// One native receiver is supervised by Prism. Orion publishes source LSML,
	// authored leaf mutations and isolated generations; it owns no LSDP listener.
	antenneWire := nativeHub.Lane("program")
	streamStore, streamControl, closeApps, err := wireStreamControl(cfg, antenneWire)
	if err != nil {
		return err
	}
	defer closeApps()
	nativeFlush := func(ctx context.Context) error {
		if err := producer.Flush(ctx); err != nil {
			return err
		}
		return streamControl.Error()
	}
	receptionCheck := func(ctx context.Context) error {
		if err := producer.Check(ctx); err != nil {
			return err
		}
		return streamControl.Error()
	}
	previewWire := nativeHub.Lane("preview")
	generationWires := nativeHub
	show.SetMirrors(streamMirrors{MirrorRegistry: antenneWire, controller: streamControl})
	previewSlot := runtime.NewPreviewSlot(ctx, registry, previewWire, logger)
	previewSlot.SetEditableProgramWire(antenneWire)
	previewSlot.SetEditableAirWire(generationWires)
	defer previewSlot.Close()

	testMgr := runtime.NewTestSessionManager(registry, logger, 5*time.Minute)
	testMgr.SetSessionWires(nativeHub)
	go testMgr.RunSweep(ctx)
	defer testMgr.Close()

	// Scene-validation harness (ADR 003 §3.2, issue #87). CPU-bound and
	// off the live path — it builds its own isolated clone scenes per
	// campaign and never touches the show. The budget bounds the PROOF,
	// never the engine (a divergent logic fails validation, never airs).
	harness := runtime.NewHarness(registry, logger,
		runtime.ValidationBudgetFrom(cfg.ValidationMaxSteps, cfg.ValidationMaxWall))

	tick := runtime.NewTick(cfg.TickHz, show)
	tick.Run()
	defer tick.Stop()

	// Engine B egress uses a durable family only to obtain exact, short-lived
	// route tokens. The family bearer is never sent to a data route, and an
	// absent/expired exchange fails closed in the effect. The local sidecar
	// stores encrypted state in Prism's user-data directory; a static token is
	// retained only as a test-only convenience.
	staticServiceToken := cfg.ServiceToken
	serviceTokens, tokenErr := auth.NewServiceTokenManagerWithStatePath(
		ctx,
		"",
		auth.ServiceTokenRefreshURL(cfg.ZabAuthValidateURL),
		cfg.ServiceRefreshToken,
		cfg.EncryptionKey,
		staticServiceToken,
		cfg.ServiceTokenStatePath,
		logger,
	)
	if tokenErr != nil {
		logger.Error("service-token state unavailable; Engine B outbound calls fail closed", "err", tokenErr)
	}
	if serviceTokens != nil {
		if err := serviceTokens.Start(ctx); err != nil {
			logger.Error("service-token manager start failed; Engine B outbound calls fail closed", "err", err)
		}
		defer serviceTokens.Stop()
	}
	if cfg.Profile.IsEmbeddedLocal() && serviceTokens != nil {
		state := serviceTokens.State()
		if state != auth.ServiceTokenArmed && state != auth.ServiceTokenStatic {
			return fmt.Errorf("embedded-local service-token manager is not ready: %s", state)
		}
	}
	familyTokenFn := func() string { return "" }
	if serviceTokens != nil {
		familyTokenFn = serviceTokens.Token
	}
	serviceTokenMinter := effects.NewServiceTokenExchangeMinterWithTokenFunc(cfg.ZabGateURL, familyTokenFn, nil)
	serviceTokenFn := serviceTokenMinter.Token
	// The runtime must resolve every curated service route against the same
	// Blue-published registry used by Orion's compiler. Antenne fetches it from
	// Blue once at boot; embedded-local reads the synchronized immutable bundle
	// so the hot path and local boot stay independent of Blue HTTP.
	egressRoutes, egressErr := loadEgressRoutes(ctx, cfg, serviceTokenFn)
	if egressErr != nil {
		return egressErr
	}

	// Async-effect bundle (ADR 003 §3.1.3 / R9 lift ADR 006 §3.4).
	// Installed on the show so a VALIDATED, exec-bearing scene registers
	// the world-effect ops on load (the show's len(progs) > 0 seam). The
	// bundle confers no capability on its own. `db.query` rides topology A
	// (POST $ZABGATE/<svc>/api/v1/_query, service token via serviceTokens
	// — zero DB credential in Orion); `http.request` is bounded by the
	// fail-closed egress policy (anti-SSRF, post-DNS). The worker pool
	// starts here and drains on shutdown.
	effectRunner := effects.NewRunner(cfg.EffectWorkers, cfg.EffectQueue, logger)
	effectRunner.Start()
	defer effectRunner.Stop()
	dataSources := map[string]effects.DataSource{}
	for name, svc := range cfg.DataSources {
		dataSources[name] = effects.DataSource{Name: name, Svc: svc}
	}
	serviceCallClient := effects.NewServiceCallClient(cfg.ZabGateURL, serviceTokenFn, nil)
	// The direct bluehost ABI has no stream identity in EffectFunc, so its
	// conservative fallback budget is shared under one host key. Engine A's
	// scene runtime keeps the same limiter but supplies its per-stream key.
	egressBudget := effects.NewStreamEgressLimiter(cfg.EgressBudgetPerStream, cfg.EgressBudgetWindowS)
	// Build one dependency bundle for both Engine A's SceneEffects and the
	// scene-intent bluehost. The generic core.effect.invoke@1 adapter and the
	// direct EffectHandlers use different contracts, but must share the same
	// worker pool, egress policy, topology-A DB client, and datasource map.
	effectDeps := bluehost.EffectDeps{
		Runner:              effectRunner,
		Egress:              effects.NewEgressPolicy(cfg.HTTPEgressAllowHosts, cfg.HTTPEgressAllowHTTP),
		DB:                  effects.NewDBQueryClientWithPathTokenFunc(cfg.ZabGateURL, serviceTokenMinter.Token, nil),
		DataSources:         dataSources,
		ServiceCall:         serviceCallClient,
		ResolveServiceRoute: bluehostRouteResolver(egressRoutes),
		EgressBudget:        egressBudget,
		EgressBudgetKey:     "orion-bluehost",
		StreamID:            "live",
		Logger:              logger,
	}
	// Editor-authored Meet slots and Blue assign-slot effects share the same
	// bounded native projection fan-out to separate Program and Preview resources.
	cameraSlots := newCameraSlotMirror(previewWire, antenneWire)
	effectDeps.SlotMirror = cameraSlots
	// Curated service-egress (ADR Blue 002 §3.3) no longer uses a standing
	// operator credential. The viewer armer below uses the durable service-token
	// manager to exchange for the exact ZabCam credentials-read scope, so it
	// remains least-privilege and fail-closed when the family token is absent.
	//
	// Stream-level Meet viewer-credentials arming on the antenne LSDP wire
	// (ADR Blue 009 §3.2, issue #261 — R1, Bastion-gated). Orion resolves the
	// armed `peer_label`s (the stream-level slot bindings) to their live room
	// receive-only viewer credentials via ZabCam and carries them on
	// `__cam.viewer` so Solar #28 can join the Meet room(s) on air. The token
	// is short-lived: re-fetched + re-emitted every ViewerCredsRefreshS. The
	// The meet_token rides a reserved leaf (off the
	// blueprint/_query surface) and is never logged. Antenne wire only —
	// preview keeps the Prism global.
	if antenneWire != nil {
		// Both Blue execution paths publish overlay control to native orion/state.
		effectDeps.OverlayMirror = streamControl
		credsFetcher := lsdp.NewZabCamCredsFetcher(cfg.ZabGateURL, serviceTokenMinter.Token, logger)
		antenneWire.EnableViewerCreds(ctx,
			credsFetcher, time.Duration(cfg.ViewerCredsRefreshS)*time.Second)
		logger.Info("viewer creds arming enabled", "refresh_s", cfg.ViewerCredsRefreshS)
	}
	// Per-stream egress budget (ADR Blue 009 §B / R3): the bound the G0
	// clearance requires before a WRITE route opens on the antenna path. A
	// runaway scene / chat feedback loop can spend at most
	// EgressBudgetPerStream curated egress calls per window per stream;
	// over budget the node fails closed to its `error` port. Surface
	// flagged for Bastion (R3).
	sceneEffects := &runtime.SceneEffects{
		Runner:       effectDeps.Runner,
		Egress:       effectDeps.Egress,
		DB:           effectDeps.DB,
		ServiceCall:  serviceCallClient,
		EgressBudget: egressBudget,
		DataSources:  effectDeps.DataSources,
		Metrics:      metrics,
	}
	show.SetEffects(sceneEffects)
	// The preview slot shares the SAME effects bundle (read-only): a preview
	// clone must run db.query / http.request just like the antenne, else its
	// on-call chain dies on the first world-effect op (unregistered exec op).
	if previewSlot != nil {
		previewSlot.SetEffects(sceneEffects)
	}
	logger.Info("async effects configured",
		"workers", cfg.EffectWorkers,
		"queue", cfg.EffectQueue,
		"datasources", len(dataSources),
		"egress_allow_hosts", len(cfg.HTTPEgressAllowHosts),
		"egress_budget_per_stream", cfg.EgressBudgetPerStream,
		"egress_budget_window_s", cfg.EgressBudgetWindowS,
	)
	if cfg.EgressBudgetPerStream <= 0 {
		logger.Warn("per-stream egress budget DISABLED (ORION_EGRESS_BUDGET_PER_STREAM<=0) — service.call is unbounded; R3 requires a positive bound before a WRITE route opens on the antenna path")
	}

	// Cold-start scene reseed — RETIRED (#15, #331): loadActiveScenes read
	// the persisted active-scene pointer + pushed versions from the store.
	// Orion boots with an empty roster now; the on-air/preview slots are
	// populated by the scene-intent surface (attestation-driven Prepare/
	// Take) below, never by a boot-time reseed.

	// Adapter inbox for authenticated platform/system writes.
	inbox := adapters.NewInbox(show, logger, metrics)
	// `show.emit` active-only injection sink (ADR 009 §3.6, issue #155):
	// the inbox owns the audit ring + the system-write path, so it is the
	// Emitter. Wired before live traffic; scenes loaded earlier read it at
	// call time.
	show.SetEmitter(inbox)
	// HTTP compiler fetcher / blueprint-direct stream-rule reseed — RETIRED
	// (#15, #331): both `selectFetcher` and `api.ReloadBlueprintStreamRules`
	// (deleted with internal/api/stream_rules.go) existed solely to compile
	// FROM the legacy push/store path. The scene-intent surface below
	// resolves scenes from the ZabCanvas attestation directly, with its own
	// fetch inside internal/api/scene_intent.go — no boot-time fetcher.

	wsServer := &ws.Server{
		Show:    show,
		Inbox:   inbox,
		Test:    testMgr,
		Logger:  logger,
		Metrics: metrics,
		// Same identity seam as the HTTP gates (ADR 016 §3.2-2): on antenne
		// this is HeaderAuthSource (byte-for-byte header-trust); on
		// embedded-local it is localOperatorAuth, so the loopback handshake
		// header X-Orion-Local-Auth is honoured on /show/stream too.
		AuthSource:       authSource,
		LocalViewerToken: cfg.LocalViewerToken,
		LocalViewerUser:  cfg.LocalAuthUser,
	}

	// Additive stateless-cutover surface (#331, ADR-BLUE-012). Dark by
	// default (nil) unless every ORION_WORKLOAD_*/ORION_CANVAS_TRUST_PATH
	// var is set — see cmd/orion/scene_intent_wiring.go. A config error
	// here is NOT a boot failure: the legacy path stays fully live either
	// way (Phase A of the #331 cutover plan).
	sceneIntent, sierr := wireSceneIntent(cfg, logger, effectDeps)
	if sierr != nil {
		logger.Error("scene-intent surface not wired; legacy path unaffected", "err", sierr)
	} else if sceneIntent != nil {
		logger.Info("scene-intent surface wired", "workload_zabgate_url", cfg.WorkloadZabGateURL)
		// Request-replay idempotence (§6.4/§6.7): a repeated intent with the
		// same dedup tuple + idempotency_key returns the prior typed result
		// instead of re-running Prepare/Take and restarting the bridge.
		// Unconditional — applies whether or not a bridge is wired below.
		sceneIntent.Idempotency = api.NewIdempotencyCacheWithLimits(
			time.Duration(cfg.IdempotencyTTLS)*time.Second,
			cfg.IdempotencyMaxEntries,
			metrics,
		)
		// Pair the bluehost instance with the SAME lsdp.Wire scene the
		// legacy Show-backed path already drives (B3-R6-12-ORION-PROJECTION,
		// Conduit's verdict on #331: internal/lsdp is the sole Solar
		// consumer and stays the wire, unmodified — only what feeds it
		// gains a second producer). Only wired when the antenne LSDP wire
		// actually exists (dual/lsdp mode); a bespoke-mode boot leaves
		// MirrorFor nil, so startBridge stays a no-op — Prepare/Take still
		// run and answer, nothing reaches Solar over this path yet.
		if antenneWire != nil {
			// sceneVersion is the real digest startBridge passes
			// (ORION-TAKE-SLOT-IDENTITY, Blue#345), not a hardcoded "" —
			// the LSDP kit tells Solar its scene_version is whatever value
			// lands here, and Solar echoes that back as ?v= on GET
			// .../render-bundle. A hardcoded "" told every client the wrong
			// value to send, independent of #401's own fix. lsdp.
			// SceneIntentMirrorFor now threads it straight through to
			// whichever wire it picks, instead of hardcoding "" itself.
			//
			// The FLUX is a required parameter of the resolution itself
			// (#398), not an argument a call site can forget to consult:
			// lsdp.SceneIntentMirrorFor closes over BOTH wires and the
			// returned function's own signature carries bluehost.Slot, so
			// startBridge's slot (already computed from the attestation
			// action) determines which wire gets the mirror — a
			// prepare-preview can never again land on the antenne wire the
			// way the prior 1-wire, sceneID-only signature allowed.
			// previewWire is guaranteed non-nil here: it is constructed in
			// the SAME cfg.LSDPMode dual/lsdp guard as antenneWire, above.
			//
			// bundle is the slot's LSML render-bundle bytes (deps.Host.
			// Bundle(slot), threaded by startBridge) — the only render-
			// bundle artefact this path ever holds. MirrorForLSML derives
			// the bound-leaf gate from it directly (#396): a hardcoded nil
			// here left boundLeafSet permanently disabled on the stateless
			// path even though the SAME mechanism is already proven safe on
			// the legacy Show-backed path.
			intentWires := lsdp.IntentWires{Preview: previewWire, Antenne: antenneWire, Generation: generationWires}
			sceneIntent.MirrorFor = lsdp.SceneIntentMirrorFor(intentWires)
			sceneIntent.WireFlush = nativeFlush
			sceneIntent.RecoverNative = nativeHub.RecoverNative
			activateWire := lsdp.SceneIntentActivate(intentWires)
			sceneIntent.Activate = func(sceneID, version string, slot bluehost.Slot) {
				if slot == bluehost.SlotPreview {
					previewSlot.ReleasePreview(sceneID)
				}
				if slot == bluehost.SlotOnAir {
					previewSlot.ReleaseEditableAir()
				}
				activateWire(sceneID, version, slot)
			}
			sceneIntent.EmitRoster = lsdp.SceneIntentEmitRoster(intentWires)
			sceneIntent.Bridges = bluewire.NewRegistry()
			sceneIntent.BeginLaneTransition = func(slot bluehost.Slot) func(bool) {
				if slot == bluehost.SlotOnAir {
					return antenneWire.BeginTransition()
				}
				return previewWire.BeginTransition()
			}
			sceneIntent.PresentScene = api.NativeScenePresenter(reception, func(slot bluehost.Slot, id, version string, raw []byte) (map[string]any, error) {
				if slot == bluehost.SlotOnAir {
					return antenneWire.PrepareSource(id, version, raw)
				}
				return previewWire.PrepareSource(id, version, raw)
			}, func(slot bluehost.Slot) string {
				if slot == bluehost.SlotOnAir {
					return antenneWire.Target()
				}
				return previewWire.Target()
			})
			sceneIntent.Logger = logger
			sceneIntent.CommitLaneRoles = api.NativeLaneCommitter(nativeHub, sceneIntent.Host, sceneIntent.Bridges, previewSlot)
			sceneIntent.CheckProgramRelease = api.NativeProgramReleaseChecker(nativeHub, previewSlot)
			sceneIntent.InspectProgram = api.NativeProgramInspector(nativeHub, sceneIntent.Host, previewSlot)
			sceneIntent.ReleaseProgram = api.NativeProgramReleaser(nativeHub, sceneIntent.Host, sceneIntent.Bridges, previewSlot)
		}
		if sceneIntent.Host != nil {
			inbox.SetPlatformEventSink(newStatelessPlatformEventSink(
				sceneIntent.Host.WritePlatformEvent,
				sceneIntent.Bridges.Forward,
				logger,
				func(slot bluehost.Slot) (func(), error) { return sceneIntent.Host.AcquireSceneCommit(ctx, slot) },
			))
		}
	}

	sceneControl, sceneControlErr := wireSceneControl(cfg, sceneIntent, reception)
	if sceneControlErr != nil {
		return fmt.Errorf("scene control startup: %w", sceneControlErr)
	}
	// Global Engine B rules run independently of the preview/on-air scenes.
	// Orion persists their published programs and overlay intent in one LSML;
	// restart restores them without compiling or contacting an upstream service.
	rulePlane := bluehost.NewRulePlane(
		providers.Registry(),
		providers.Policy(len(cfg.HTTPEgressAllowHosts) > 0),
		effectDeps,
		cfg.TickHz,
		logger,
	)
	defer rulePlane.Stop()
	rulePlane.SetStore(streamStore)
	if sceneIntent != nil && sceneIntent.Host != nil {
		showEvents := bluehost.NewShowEventRouter(func(topic string, payload any) {
			rulePlane.EmitEvent(topic, payload)
			for _, slot := range []bluehost.Slot{bluehost.SlotPreview, bluehost.SlotOnAir} {
				release, leaseErr := sceneIntent.Host.AcquireSceneCommit(ctx, slot)
				if leaseErr != nil {
					continue
				}
				result, err := sceneIntent.Host.EmitEventProjected(slot, topic, payload)
				if err == nil && sceneIntent.Bridges != nil {
					err = sceneIntent.Bridges.Forward(slot, bluewire.StepResult{RuntimeSequence: result.RuntimeSequence, Outputs: result.Outputs})
				}
				if err != nil && !errors.Is(err, bluehost.ErrNotLoaded) {
					logger.Warn("stateless show.emit delivery failed", "slot", slot, "topic", topic, "error", err)
				}
				release()
			}
		}, func() { logger.Error("Blue show event cascade exceeded budget") })
		rulePlane.SetShowEmitSink(showEvents)
		sceneIntent.Host.SetShowEmitSink(showEvents)
		if sceneIntent.Bridges != nil {
			sceneIntent.Host.SetSceneMutationSink(sceneIntent.Bridges.Mutate)
			rulePlane.SetSceneMutationSink(sceneIntent.Bridges.Mutate)
		}
	}
	inbox.SetStreamRulePlatformSink(rulePlane)
	startupIntent := streamStore.Snapshot()
	for id, rule := range startupIntent.Rules {
		if err := rulePlane.Promote(id, rule.Digest, rule.Program); err != nil {
			return fmt.Errorf("restore stream rule %s: %w", id, err)
		}
	}
	for id, app := range startupIntent.Apps {
		streamControl.EmitOverlayApp(id, &app.Running, &app.OnAir)
	}
	if err := streamControl.Error(); err != nil {
		logger.Error("overlay intent restore failed", "error", err)
	}
	controlCtx, stopControl := context.WithCancel(ctx)
	controlDone := make(chan struct{})
	go func() { defer close(controlDone); streamControl.Run(controlCtx) }()
	defer func() { stopControl(); <-controlDone }()

	// Public mux: HTTP + WS surface routed through ZabGate.
	publicMux := http.NewServeMux()
	api.RegisterPublic(publicMux, api.PublicDeps{
		NativeLSDPCheck:    receptionCheck,
		NativeLSDPFlush:    nativeFlush,
		NativeLSDPStatus:   func() any { return producer.Status() },
		Logger:             logger,
		Metrics:            metrics,
		Config:             cfg,
		Show:               show,
		Inbox:              inbox,
		Test:               testMgr,
		WSServer:           wsServer,
		Harness:            harness,
		StaticDir:          http.Dir(cfg.SolarRoot),
		QuasarBaseURL:      cfg.QuasarBaseURL,
		LSDPHandler:        nil,
		Preview:            previewSlot,
		EditablePreview:    previewSlot,
		LocalEditorToken:   cfg.LocalEditorToken,
		StaticAssetBaseURL: strings.TrimRight(cfg.CanvasBaseURL, "/") + "/api/v1/scene-assets",
		PreviewLSDP:        nil,
		GenerationLSDP:     nil,
		CameraSlots:        effectDeps,
		AuthSource:         authSource,
		OverlayStatus:      streamControl.Status,
		HostEffects:        &effectDeps,
		// Read-only DB catalog (ADR Blue 008 §3.4): same gateway as the
		// db.query client; both use the same exact-route exchange callback.
		SchemaClient: effects.NewSchemaClientWithPathTokenFunc(cfg.ZabGateURL, serviceTokenMinter.Token, nil),
		SceneIntent:  sceneIntent,
		StreamRules: &api.StreamRulesDeps{
			Plane:       rulePlane,
			BlueBaseURL: cfg.BlueBaseURL,
			TokenFunc: func() string {
				// Blue's blueprint read and program compile endpoints are
				// authenticated surfaces but do not require a Blue path scope.
				// Use Orion's durable service bearer here: the ephemeral
				// exchange token is reserved for scoped egress and is rejected
				// by the gateway on this internal read path.
				return familyTokenFn()
			},
		},
	})

	// Internal-only HTTP surface for prom scrape + dev probes.
	internalMux := http.NewServeMux()
	internalMux.Handle("/orion/internal/metrics", promhttp.HandlerFor(metrics.Registry, promhttp.HandlerOpts{Registry: metrics.Registry}))
	internalMux.HandleFunc("/orion/internal/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})

	// embedded-local (#223, ADR 016 D4): in-process loopback guard, the
	// complement to the loopback-only listen addr. Even a mis-bind to a
	// routable interface would refuse off-host callers before any handler
	// (incl. the operator grant) runs. No-op on antenne — never wrapped.
	var publicHandler http.Handler = obs.Recover(logger, publicMux)
	if cfg.Profile.IsEmbeddedLocal() {
		publicHandler = auth.LoopbackOnly(publicHandler)
	}
	publicSrv := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           publicHandler,
		ReadHeaderTimeout: 10 * time.Second,
	}
	internalSrv := &http.Server{
		Addr:              cfg.InternalAddr,
		Handler:           obs.Recover(logger, internalMux),
		ReadHeaderTimeout: 5 * time.Second,
	}

	go func() {
		if err := sceneControl.Run(ctx); err != nil && ctx.Err() == nil {
			logger.Error("native scene control stopped", "err", err)
		}
	}()
	errs := make(chan error, 2)
	go func() {
		logger.Info("public server listening", "addr", cfg.ListenAddr)
		if err := publicSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errs <- err
		}
	}()
	go func() {
		logger.Info("internal server listening", "addr", cfg.InternalAddr)
		if err := internalSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errs <- err
		}
	}()

	select {
	case <-ctx.Done():
		logger.Info("shutdown signal received")
	case err := <-errs:
		logger.Error("server error", "err", err)
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// Drain the live WebSocket surfaces BEFORE http.Server.Shutdown
	// (Orion #399): Shutdown never touches hijacked WS connections, so
	// without this step the process exit cuts every live subscriber with
	// no Close frame (observed EOF / 1006). CloseAll sends 1001
	// GoingAway; subscribers resync via snapshot / since_sequence on
	// reconnect. The LSDP/1.1 kit wires (lsdp.Wire / GenerationWires)
	// expose the same Close() for the dual-mode wiring; they are nil in
	// the current embedded-local boot (LSDPHandler nil) and therefore
	// have nothing to drain here.
	wsServer.CloseAll(websocket.StatusGoingAway, "orion shutting down")
	logger.Info("websocket drain sent")
	if err := publicSrv.Shutdown(shutdownCtx); err != nil {
		logger.Error("public shutdown error", "err", err)
	}
	if err := internalSrv.Shutdown(shutdownCtx); err != nil {
		logger.Error("internal shutdown error", "err", err)
	}
	logger.Info("orion stopped")
	return nil
}
