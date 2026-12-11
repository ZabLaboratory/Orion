// Package config parses Orion's runtime configuration from environment
// variables. Per ADR 004 § 1.6 there is no config file format — env only,
// loaded once at startup into a typed struct that the rest of the
// service treats as immutable.
package config

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

type LogFormat string

const (
	LogFormatJSON LogFormat = "json"
	LogFormatText LogFormat = "text"
)

// LSDPMode is the Lumencast-convergence migration flag (ADR 007 §C.5).
// It gates the additive LSML persist/serve path so a deploy of the C2
// code with the flag unset changes nothing (no-op parallel-run).
//
//   - bespoke (default): today's behaviour only. The LSML bundle is
//     neither persisted on push nor served. The bespoke RenderBundle
//     serve is the only render artefact path.
//   - dual: the LSML bundle is ALSO persisted on push and served at the
//     dedicated LSML endpoint, beside the untouched bespoke serve.
//   - lsdp: the end state (flipped after B+C prove out). For C2 it
//     behaves like dual on the serve side; the wire cutover is C3/C5.
//
// The full ORION_LSDP_MODE flag (including the WS-wire semantics) lands
// in C5; C2 introduces only the persist/serve dimension it needs, inert
// by default.
type LSDPMode string

const (
	LSDPModeBespoke LSDPMode = "bespoke"
	LSDPModeDual    LSDPMode = "dual"
	LSDPModeLSDP    LSDPMode = "lsdp"
)

// PersistsLSML reports whether the mode persists + serves the LSML
// bundle. False for bespoke (the no-op default).
func (m LSDPMode) PersistsLSML() bool {
	return m == LSDPModeDual || m == LSDPModeLSDP
}

// Profile selects the only supported Orion execution posture. Orion is an
// embedded Prism sidecar now: it binds loopback, uses the local operator
// handshake, and is never started as a remotely reachable service.
type Profile string

const (
	// ProfileAntenne is retained as an in-memory fixture value for the
	// preview/program lane model. Load deliberately rejects it: there is no
	// remote Orion profile anymore.
	ProfileAntenne       Profile = "antenne"
	ProfileEmbeddedLocal Profile = "embedded-local"
)

// IsEmbeddedLocal reports whether the embedded-local edge wiring is
// selected. The hot path never consults this — only boot wiring does.
func (p Profile) IsEmbeddedLocal() bool { return p == ProfileEmbeddedLocal }

// IsAntenne reports whether an in-memory fixture names the on-air lane. It is
// not a loadable network profile; the live and preview lanes both run inside
// the same local Orion process.
func (p Profile) IsAntenne() bool { return p == ProfileAntenne }

// Config is the typed view of Orion's environment. Every field maps to
// a single env var; empty defaults are filled in by Load.
type Config struct {
	NativeLSDPAddress  string
	NativeLSDPResource string
	// LSDP2Address is the LSDP/2.0 server (Rust lsdpd) receiving Orion
	// scene decisions. Empty = decision sink disabled.
	LSDP2Address string
	// ContinuumSocket is the continuum_writer Unix socket receiving
	// Orion decisions as Continuum intents (trinité Pulsar). Empty =
	// emitter disabled, default behaviour unchanged.
	ContinuumSocket string
	// ContinuumToken is the optional shared writer token.
	ContinuumToken   string
	StreamIntentPath string
	SceneControlPath string
	SceneCachePath   string
	OverlayAppsPath  string
	ListenAddr       string
	InternalAddr     string
	PublicBaseURL    string
	DatabaseURL      string
	AssetRoot        string
	SolarRoot        string
	// CompilerCacheDir roots the compiler's content-addressed disk cache for
	// immutable upstream fetches (Canvas layout + pinned Blue blueprint
	// graph), ORION_COMPILER_CACHE_DIR. Empty disables the cache (every push
	// re-fetches over the WAN, the pre-cache behaviour). Content-addressed →
	// no eviction / TTL; a changed artefact carries a new key.
	CompilerCacheDir   string
	ZabAuthValidateURL string
	ServiceToken       string
	ServicePaths       []string
	QuasarBaseURL      string
	CanvasBaseURL      string
	BlueBaseURL        string
	TickHz             int
	PushTimeout        time.Duration

	// --- durable service token (ADR ZabAuth 003 Am.3 § A3.3 parts 1/2/5) ---
	//
	// ServiceRefreshToken is the étage-1 bootstrap refresh token
	// (ORION_SERVICE_REFRESH_TOKEN, ADR ZabAuth 003 Am.3 § A3.3 part 1). It is
	// an amorce: resolved only when the database holds nothing, consumed by the
	// first rotation, then purged at étage 1 — never rewritten by the service.
	ServiceRefreshToken string
	// ServiceTokenStatePath is the encrypted local state file used by the
	// embedded runtime. No remote Orion profile owns durable state anymore.
	ServiceTokenStatePath string
	// EncryptionKey is base64 of the 32 random bytes that encrypt the durable
	// refresh token at rest (ORION_ENCRYPTION_KEY, § A3.3 part 2). Absent or
	// malformed ⇒ the durable manager refuses to arm; it never degrades to a
	// plaintext write, and it never fails the boot either.
	EncryptionKey string

	// --- scene-validation gate (ADR 003 §3.2, issue #87) ---
	// ValidationMaxSteps / ValidationMaxWall bound one entrypoint's proof
	// (env-tunable, ADR §3.2.1 defaults 1 M steps / 5 s). The budget
	// bounds the PROOF, never the engine: a divergent logic crosses it,
	// fails validation, and never reaches air. ValidationTimeout bounds a
	// whole campaign's persist context.
	ValidationMaxSteps uint64
	ValidationMaxWall  time.Duration
	ValidationTimeout  time.Duration

	// --- phase-3 async effects (ADR 003 §3.1.3, issue #85) ---
	// Parsed and validated here so the étage-1 contract is fixed; the
	// runtime wiring is gated behind the phase-4 validation gate (R9 —
	// exec stays dormant in prod until #87).
	//
	// HTTPEgressAllowHosts is the `http.request` host allowlist
	// (ORION_HTTP_EGRESS_ALLOW_HOSTS, CSV of hostnames). Empty =
	// deny-all (fail-closed).
	HTTPEgressAllowHosts []string
	// HTTPEgressAllowHTTP relaxes the https-only egress policy
	// (ORION_HTTP_EGRESS_ALLOW_HTTP, default false).
	HTTPEgressAllowHTTP bool
	// DataSources is the parsed ORION_DATASOURCES allowlist
	// (`<logical_name>=<zabgate_svc>`, CSV). Empty = no db.query
	// DataSource declared (DATASOURCE_NOT_DECLARED at compile).
	DataSources map[string]string
	// ZabGateURL is the gateway base the `_query` delegation calls
	// (ORION_ZABGATE_URL). Required iff DataSources is non-empty.
	ZabGateURL string
	// EffectWorkers / EffectQueue bound the async-effect worker pool
	// (ORION_EFFECT_WORKERS / ORION_EFFECT_QUEUE).
	EffectWorkers int
	EffectQueue   int

	// EgressBudgetPerStream / EgressBudgetWindowS are the per-stream
	// `core.service.call@1` egress budget (ADR Blue 009 Amendment 2 §B,
	// item 9 — the R3 condition of the G0 Bastion clearance). At most
	// EgressBudgetPerStream curated egress calls per EgressBudgetWindowS
	// seconds, PER STREAM (the live show, or an isolated preview / test
	// session). Over budget ⇒ the node fails closed to its `error` port
	// (EGRESS_BUDGET_EXCEEDED), never a request. ORION_EGRESS_BUDGET_PER_STREAM
	// (default 60) and ORION_EGRESS_BUDGET_WINDOW_S (default 10). Setting
	// the budget to 0 disables the bound (opt-out, logged at boot).
	EgressBudgetPerStream int
	EgressBudgetWindowS   int

	// IdempotencyTTLS / IdempotencyMaxEntries bound the scene-intent
	// replay/dedup cache (ADR-BLUE-012 §6.4/§12, B3-R6-OPS-ORION —
	// "fenêtres de replay/déduplication"). A replayed intent scoped to the
	// same (principal, owner, tenant, stream, action, scene_digest, ref_id,
	// idempotency_key) tuple within IdempotencyTTLS seconds of the first
	// answer gets the cached typed result; outside the window it is
	// processed fresh (fail-open on window expiry, matching Gate B's
	// "no crash-safe durability promised" replay posture, §12 line 167).
	// IdempotencyMaxEntries additionally bounds the cache's memory
	// footprint regardless of TTL — an unbounded map is the "surcharge
	// non bornée" risk §12/B8 names explicitly. ORION_IDEMPOTENCY_TTL_S
	// (default 60) and ORION_IDEMPOTENCY_MAX_ENTRIES (default 4096).
	IdempotencyTTLS       int
	IdempotencyMaxEntries int

	// ViewerCredsRefreshS is the rotation interval for the stream-level Meet
	// viewer-credentials arming on the LSDP wire (ADR Blue 009 §3.2, issue
	// #261 — R1). Every ViewerCredsRefreshS seconds Orion re-fetches the
	// receive-only viewer credentials of the armed rooms and re-emits them on
	// `__cam.viewer`, so a short-lived/rotated token is replaced before it
	// expires. ORION_VIEWER_CREDS_REFRESH_S (default 240). 0 disables the
	// ticker (arming still re-runs on a slot-assignment change).
	ViewerCredsRefreshS int

	LogLevel  string
	LogFormat LogFormat
	LSDPMode  LSDPMode
	// Profile selects the execution-profile edge wiring at boot
	// (ORION_PROFILE). Only embedded-local is supported.
	Profile Profile

	// SQLitePath is the local store file (ORION_SQLITE_PATH).
	// SceneBundlePath is the frozen scene bundle the bundledFetcher serves
	// (#224), ORION_SCENE_BUNDLE_PATH. Since #246 it is OPTIONAL in
	// embedded-local — an offline fallback only; unset selects the nominal
	// httpFetcher path.
	SQLitePath        string
	SceneBundlePath   string
	LocalArtifactRoot string

	// ValidationMirrorRoot is the embedded-local validation mirror root
	// (ORION_VALIDATION_MIRROR_ROOT, ADR 016 Amendment 1 / #247): the
	// directory that contains `canvas/validated/<scene_id>/<bare-64hex>.json`
	// seeds. In embedded-local the air-eligibility gate imports the
	// `validated` record from this mirror instead of a DB row; required
	// there, unused when no mirror is configured.
	ValidationMirrorRoot string

	// LocalAuthSecret is the Prism↔Orion handshake secret used by
	// localOperatorAuth (ORION_LOCAL_OPERATOR_SECRET, ADR 016 §3.2-2). Prism
	// generates it at sidecar spawn and passes it via env; Orion requires
	// it on every loopback request before granting operator. Consulted
	// ONLY in embedded-local; required there (boot fails without it so the
	// sidecar can never grant operator unguarded — ADR 016 §5 R2).
	LocalAuthSecret string
	// LocalAuthUser is the cosmetic user id stamped on the local operator
	// Identity (ORION_LOCAL_AUTH_USER). Optional; role is what gates.
	LocalAuthUser string
	// LocalViewerToken is a loopback-only viewer capability for Solar, which
	// cannot attach a custom HTTP header to its browser WebSocket.
	LocalViewerToken string
	// LocalEditorToken is a separate loopback-only capability for the
	// editable Preview sideband. It is never accepted on the live/generation
	// wires and is only meaningful in the embedded-local profile.
	LocalEditorToken string

	// --- stateless-cutover workload surface (#331, ADR-BLUE-012 §4.7/§6.2) ---
	// All optional and dark by default: cmd/orion wires SceneIntentDeps
	// only when WorkloadZabGateURL AND the mTLS cert/key AND at least one
	// Canvas trust key are present. Absent ⇒ POST /api/v1/host/scene-intent
	// is not registered — byte-for-byte the pre-#331 boot.
	//
	// WorkloadZabGateURL is the base URL of ZabGate's internal workload
	// surface (ORION_WORKLOAD_ZABGATE_URL), e.g. https://zabgate.internal.
	WorkloadZabGateURL string
	// WorkloadClientCertPath / WorkloadClientKeyPath are the PEM files
	// backing Orion's short-lived mTLS workload identity
	// (ORION_WORKLOAD_CLIENT_CERT_PATH / ORION_WORKLOAD_CLIENT_KEY_PATH).
	// The private key is generated and rotated by the deployment
	// substrate (§4.7) — Orion only reads the files, never mints them.
	WorkloadClientCertPath string
	WorkloadClientKeyPath  string
	// WorkloadCAPath pins the trust anchor for ZabGate's server
	// certificate (ORION_WORKLOAD_CA_PATH). Required alongside the client
	// cert — no default system trust store is consulted for this leg.
	WorkloadCAPath string
	// WorkloadSAN is Orion's own SPIFFE SAN as provisioned by the
	// substrate (ORION_WORKLOAD_SAN,
	// spiffe://zab/workload/orion/<environment>/<instance_id>, §4.7),
	// surfaced on every workload call as x-workload-san.
	WorkloadSAN string

	// CanvasTrustPath points to a JSON file `{"<kid>":"<base64 Ed25519
	// pubkey>", ...}` — ZabCanvas's published resolved-scene-ref signing
	// keys (ORION_CANVAS_TRUST_PATH, §6.2). Rotation is a file update, no
	// URL is ever consulted from inside an attestation.
	CanvasTrustPath string
	// CanvasLocatorPrefix confines every accepted canvas_locator
	// (ORION_CANVAS_LOCATOR_PREFIX, §6.2), e.g. "/api/v1/scenes/".
	CanvasLocatorPrefix string
	// OwnerID / TenantID are the Canvas domain-of-authority this Orion
	// instance serves (ORION_OWNER_ID / ORION_TENANT_ID, §6.2) — every
	// accepted attestation must carry exactly these.
	OwnerID  string
	TenantID string
}

// Load reads env vars, applies defaults, and validates required fields.
// It returns the parsed Config and an error describing every missing
// or malformed value at once (so an operator setting up the service
// sees the full punch list, not one fix-and-retry per round).
func Load() (Config, error) {
	var problems []string

	cfg := Config{
		NativeLSDPAddress:  strings.TrimSpace(os.Getenv("ORION_LSDP_NATIVE_ADDRESS")),
		NativeLSDPResource: getenv("ORION_LSDP_NATIVE_RESOURCE", "orion/state"),
		// LSDP2Address is the LSDP/2.0 server (Rust lsdpd) that receives
		// Orion scene decisions as orion.scene-control.v1 mutations.
		// Empty disables the LSDP/2.0 decision sink; the local decision
		// path is unaffected. ORION_LSDP2_ADDRESS, host:port.
		LSDP2Address:          strings.TrimSpace(os.Getenv("ORION_LSDP2_ADDRESS")),
		ContinuumSocket:       strings.TrimSpace(os.Getenv("ORION_CONTINUUM_SOCKET")),
		ContinuumToken:        os.Getenv("ORION_CONTINUUM_TOKEN"),
		StreamIntentPath:      strings.TrimSpace(os.Getenv("ORION_STREAM_INTENT_PATH")),
		SceneControlPath:      strings.TrimSpace(os.Getenv("ORION_SCENE_CONTROL_PATH")),
		SceneCachePath:        strings.TrimSpace(os.Getenv("ORION_SCENE_CACHE_PATH")),
		OverlayAppsPath:       strings.TrimSpace(os.Getenv("ORION_OVERLAY_APPS_PATH")),
		ListenAddr:            getenv("ORION_LISTEN_ADDR", "127.0.0.1:4007"),
		InternalAddr:          getenv("ORION_INTERNAL_ADDR", "127.0.0.1:4017"),
		PublicBaseURL:         strings.TrimRight(getenv("ORION_PUBLIC_BASE_URL", ""), "/"),
		DatabaseURL:           os.Getenv("ORION_DATABASE_URL"),
		AssetRoot:             getenv("ORION_ASSET_ROOT", "/var/lib/orion/assets"),
		SolarRoot:             getenv("ORION_SOLAR_ROOT", "/var/lib/orion/solar"),
		CompilerCacheDir:      getenv("ORION_COMPILER_CACHE_DIR", "/var/lib/orion/compiler-cache"),
		ZabAuthValidateURL:    strings.TrimRight(getenv("ORION_ZABAUTH_VALIDATE_URL", ""), "/"),
		ServiceToken:          os.Getenv("ORION_SERVICE_TOKEN"),
		ServicePaths:          splitCSV(getenv("ORION_SERVICE_PATHS", "quasar.credentials.read")),
		ServiceRefreshToken:   os.Getenv("ORION_SERVICE_REFRESH_TOKEN"),
		ServiceTokenStatePath: strings.TrimSpace(os.Getenv("ORION_SERVICE_TOKEN_STATE_PATH")),
		EncryptionKey:         os.Getenv("ORION_ENCRYPTION_KEY"),
		QuasarBaseURL:         strings.TrimRight(getenv("ORION_QUASAR_BASE_URL", ""), "/"),
		CanvasBaseURL:         strings.TrimRight(getenv("ORION_CANVAS_BASE_URL", ""), "/"),
		BlueBaseURL:           strings.TrimRight(getenv("ORION_BLUE_BASE_URL", ""), "/"),
		SQLitePath:            getenv("ORION_SQLITE_PATH", ""),
		SceneBundlePath:       getenv("ORION_SCENE_BUNDLE_PATH", ""),
		LocalArtifactRoot:     getenv("ORION_LOCAL_ARTIFACT_ROOT", ""),
		ValidationMirrorRoot:  getenv("ORION_VALIDATION_MIRROR_ROOT", ""),
		LogLevel:              strings.ToLower(getenv("ORION_LOG_LEVEL", "info")),

		WorkloadZabGateURL:     strings.TrimRight(getenv("ORION_WORKLOAD_ZABGATE_URL", ""), "/"),
		WorkloadClientCertPath: getenv("ORION_WORKLOAD_CLIENT_CERT_PATH", ""),
		WorkloadClientKeyPath:  getenv("ORION_WORKLOAD_CLIENT_KEY_PATH", ""),
		WorkloadCAPath:         getenv("ORION_WORKLOAD_CA_PATH", ""),
		WorkloadSAN:            getenv("ORION_WORKLOAD_SAN", ""),
		CanvasTrustPath:        getenv("ORION_CANVAS_TRUST_PATH", ""),
		CanvasLocatorPrefix:    getenv("ORION_CANVAS_LOCATOR_PREFIX", "/api/v1/scenes/"),
		OwnerID:                getenv("ORION_OWNER_ID", ""),
		TenantID:               getenv("ORION_TENANT_ID", ""),
	}

	switch strings.ToLower(getenv("ORION_LOG_FORMAT", "json")) {
	case "json":
		cfg.LogFormat = LogFormatJSON
	case "text":
		cfg.LogFormat = LogFormatText
	default:
		problems = append(problems, "ORION_LOG_FORMAT must be 'json' or 'text'")
	}

	switch LSDPMode(strings.ToLower(getenv("ORION_LSDP_MODE", string(LSDPModeBespoke)))) {
	case LSDPModeBespoke:
		cfg.LSDPMode = LSDPModeBespoke
	case LSDPModeDual:
		cfg.LSDPMode = LSDPModeDual
	case LSDPModeLSDP:
		cfg.LSDPMode = LSDPModeLSDP
	default:
		problems = append(problems, "ORION_LSDP_MODE must be 'bespoke', 'dual', or 'lsdp'")
	}

	// Orion is a local Prism sidecar. Keep the profile switch explicit so a
	// stale deployment environment cannot silently resurrect the retired
	// remote profile.
	switch Profile(strings.ToLower(getenv("ORION_PROFILE", string(ProfileEmbeddedLocal)))) {
	case ProfileEmbeddedLocal:
		cfg.Profile = ProfileEmbeddedLocal
		// Handshake secret (ADR 016 §3.2-2, RC-4). Required in
		// embedded-local: without it localOperatorAuth would grant operator
		// to any loopback caller (R2). Fail the boot rather than open that.
		cfg.LocalAuthSecret = os.Getenv("ORION_LOCAL_OPERATOR_SECRET")
		cfg.LocalAuthUser = getenv("ORION_LOCAL_AUTH_USER", "local-operator")
		cfg.LocalViewerToken = os.Getenv("ORION_LOCAL_VIEWER_TOKEN")
		cfg.LocalEditorToken = os.Getenv("ORION_LOCAL_EDITOR_TOKEN")
		if cfg.LocalAuthSecret == "" {
			problems = append(problems, "ORION_LOCAL_OPERATOR_SECRET is required when ORION_PROFILE=embedded-local")
		}
	default:
		problems = append(problems, "ORION_PROFILE must be 'embedded-local'; the remote Orion profile is retired")
	}

	// The local runtime must never bind a wildcard, public, or DNS-resolved
	// address. Rejecting instead of silently rewriting an explicit value makes
	// a bad launch configuration visible and prevents an accidental remote
	// Orion listener.
	if problem := requireLoopbackAddr("ORION_LISTEN_ADDR", cfg.ListenAddr); problem != "" {
		problems = append(problems, problem)
	}
	if problem := requireLoopbackAddr("ORION_INTERNAL_ADDR", cfg.InternalAddr); problem != "" {
		problems = append(problems, problem)
	}
	if cfg.PublicBaseURL != "" {
		if problem := requireLoopbackURL("ORION_PUBLIC_BASE_URL", cfg.PublicBaseURL); problem != "" {
			problems = append(problems, problem)
		}
	}

	if v, err := getInt("ORION_TICK_HZ", 60); err != nil {
		problems = append(problems, err.Error())
	} else if v <= 0 || v > 1000 {
		problems = append(problems, "ORION_TICK_HZ must be in [1, 1000]")
	} else {
		cfg.TickHz = v
	}

	if v, err := getInt("ORION_PUSH_TIMEOUT_S", 10); err != nil {
		problems = append(problems, err.Error())
	} else if v <= 0 {
		problems = append(problems, "ORION_PUSH_TIMEOUT_S must be > 0")
	} else {
		cfg.PushTimeout = time.Duration(v) * time.Second
	}

	// Phase-3 async-effect config (issue #85). Parsed fail-closed: the
	// egress allowlist defaults to empty (deny-all), https-only.
	cfg.HTTPEgressAllowHosts = splitCSV(getenv("ORION_HTTP_EGRESS_ALLOW_HOSTS", ""))
	switch strings.ToLower(getenv("ORION_HTTP_EGRESS_ALLOW_HTTP", "false")) {
	case "false", "0", "no":
		cfg.HTTPEgressAllowHTTP = false
	case "true", "1", "yes":
		cfg.HTTPEgressAllowHTTP = true
	default:
		problems = append(problems, "ORION_HTTP_EGRESS_ALLOW_HTTP must be a boolean")
	}
	cfg.ZabGateURL = strings.TrimRight(getenv("ORION_ZABGATE_URL", ""), "/")
	cfg.DataSources = map[string]string{}
	for _, part := range splitCSV(getenv("ORION_DATASOURCES", "")) {
		name, svc, ok := strings.Cut(part, "=")
		name, svc = strings.TrimSpace(name), strings.TrimSpace(svc)
		if !ok || name == "" || svc == "" {
			problems = append(problems, fmt.Sprintf("ORION_DATASOURCES entry %q is not <name>=<svc>", part))
			continue
		}
		if _, dup := cfg.DataSources[name]; dup {
			problems = append(problems, fmt.Sprintf("ORION_DATASOURCES duplicate name %q", name))
			continue
		}
		cfg.DataSources[name] = svc
	}
	if len(cfg.DataSources) > 0 && cfg.ZabGateURL == "" {
		problems = append(problems, "ORION_ZABGATE_URL is required when ORION_DATASOURCES is set")
	}
	if v, err := getInt("ORION_EFFECT_WORKERS", 8); err != nil {
		problems = append(problems, err.Error())
	} else if v <= 0 {
		problems = append(problems, "ORION_EFFECT_WORKERS must be > 0")
	} else {
		cfg.EffectWorkers = v
	}
	if v, err := getInt("ORION_EFFECT_QUEUE", 256); err != nil {
		problems = append(problems, err.Error())
	} else if v <= 0 {
		problems = append(problems, "ORION_EFFECT_QUEUE must be > 0")
	} else {
		cfg.EffectQueue = v
	}

	// Per-stream egress budget (ADR Blue 009 §B / R3). 0 disables the
	// bound; the window must be > 0 whenever the budget is enabled.
	if v, err := getInt("ORION_EGRESS_BUDGET_PER_STREAM", 60); err != nil {
		problems = append(problems, err.Error())
	} else if v < 0 {
		problems = append(problems, "ORION_EGRESS_BUDGET_PER_STREAM must be >= 0")
	} else {
		cfg.EgressBudgetPerStream = v
	}
	if v, err := getInt("ORION_EGRESS_BUDGET_WINDOW_S", 10); err != nil {
		problems = append(problems, err.Error())
	} else if v <= 0 {
		problems = append(problems, "ORION_EGRESS_BUDGET_WINDOW_S must be > 0")
	} else {
		cfg.EgressBudgetWindowS = v
	}

	// Scene-intent idempotency window/cap (ADR-BLUE-012 §6.4/§12). Both
	// must be > 0 — unlike the egress budget, the dedup cache has no
	// documented opt-out: §6.4 requires the tuple to be scoped, and an
	// unbounded/disabled cache reintroduces the "surcharge non bornée"
	// risk. Defaults chosen from the scene-intent path's own latency
	// budget (§ Resolution criteria: scene switch ≤ 100ms, poll cadence
	// 5Hz) — 60s covers many retry cycles of a flaky Prism/Canvas caller
	// without holding results indefinitely; 4096 entries bounds worst-case
	// memory to a few MB of small typed responses.
	if v, err := getInt("ORION_IDEMPOTENCY_TTL_S", 60); err != nil {
		problems = append(problems, err.Error())
	} else if v <= 0 {
		problems = append(problems, "ORION_IDEMPOTENCY_TTL_S must be > 0")
	} else {
		cfg.IdempotencyTTLS = v
	}
	if v, err := getInt("ORION_IDEMPOTENCY_MAX_ENTRIES", 4096); err != nil {
		problems = append(problems, err.Error())
	} else if v <= 0 {
		problems = append(problems, "ORION_IDEMPOTENCY_MAX_ENTRIES must be > 0")
	} else {
		cfg.IdempotencyMaxEntries = v
	}

	// Viewer-credentials rotation interval (ADR Blue 009 §3.2 / R1). 0
	// disables the refresh ticker; a slot-assignment change still re-arms.
	if v, err := getInt("ORION_VIEWER_CREDS_REFRESH_S", 240); err != nil {
		problems = append(problems, err.Error())
	} else if v < 0 {
		problems = append(problems, "ORION_VIEWER_CREDS_REFRESH_S must be >= 0")
	} else {
		cfg.ViewerCredsRefreshS = v
	}

	// Scene-validation budgets (issue #87). 0 = use the ADR default
	// (1 M steps / 5 s). A campaign persist context defaults to 60 s.
	if v, err := getInt("ORION_VALIDATION_MAX_STEPS", 1_000_000); err != nil {
		problems = append(problems, err.Error())
	} else if v < 0 {
		problems = append(problems, "ORION_VALIDATION_MAX_STEPS must be >= 0")
	} else {
		cfg.ValidationMaxSteps = uint64(v)
	}
	if v, err := getInt("ORION_VALIDATION_MAX_WALL_S", 5); err != nil {
		problems = append(problems, err.Error())
	} else if v < 0 {
		problems = append(problems, "ORION_VALIDATION_MAX_WALL_S must be >= 0")
	} else {
		cfg.ValidationMaxWall = time.Duration(v) * time.Second
	}
	if v, err := getInt("ORION_VALIDATION_TIMEOUT_S", 60); err != nil {
		problems = append(problems, err.Error())
	} else if v <= 0 {
		problems = append(problems, "ORION_VALIDATION_TIMEOUT_S must be > 0")
	} else {
		cfg.ValidationTimeout = time.Duration(v) * time.Second
	}

	// Required-field punch list for the local sidecar. The frozen scene bundle
	// and validation mirror are optional offline fallbacks. A legacy PostgreSQL
	// DSN is rejected rather than ignored so a stale deployment environment
	// cannot make the local runtime open a remote state connection.
	if cfg.Profile.IsEmbeddedLocal() {
		if strings.TrimSpace(cfg.DatabaseURL) != "" {
			problems = append(problems, "ORION_DATABASE_URL must be empty in the embedded-local profile")
		}
		if cfg.SQLitePath == "" {
			problems = append(problems, "ORION_SQLITE_PATH is required in the embedded-local profile")
		}
		// ORION_SCENE_BUNDLE_PATH is OPTIONAL here (offline fallback) — see #246.
		if cfg.CanvasBaseURL == "" {
			problems = append(problems, "ORION_CANVAS_BASE_URL is required in the embedded-local profile")
		}
		if cfg.BlueBaseURL == "" {
			problems = append(problems, "ORION_BLUE_BASE_URL is required in the embedded-local profile")
		}
		if cfg.ZabGateURL == "" {
			problems = append(problems, "ORION_ZABGATE_URL is required in the embedded-local profile")
		}
		// ORION_VALIDATION_MIRROR_ROOT is OPTIONAL (full-prod model): the local
		// push→validate→activate chain writes the `validated` record to the
		// store, which the air gate reads. Set it only to opt into a seeded
		// validated-record mirror as an offline fallback (see cmd/orion).
	}
	if cfg.ZabAuthValidateURL == "" {
		problems = append(problems, "ORION_ZABAUTH_VALIDATE_URL is required")
	}

	if len(problems) > 0 {
		return Config{}, errors.New("invalid config: " + strings.Join(problems, "; "))
	}
	return cfg, nil
}

func getenv(key, def string) string {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		return v
	}
	return def
}

// requireLoopbackAddr validates a host:port endpoint without resolving DNS.
// Resolving a hostname here would make startup depend on the network and
// could turn a seemingly local configuration into a remote listener later.
func requireLoopbackAddr(key, raw string) string {
	host, _, err := net.SplitHostPort(strings.TrimSpace(raw))
	if err != nil || host == "" {
		return fmt.Sprintf("%s must be a loopback host:port (got %q)", key, raw)
	}
	if strings.EqualFold(host, "localhost") {
		return ""
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return ""
	}
	return fmt.Sprintf("%s must use a loopback host (got %q)", key, raw)
}

// requireLoopbackURL applies the same boundary to an optional externally
// advertised base URL. A local Orion must never mint asset or callback URLs
// that point at a retired remote Orion deployment.
func requireLoopbackURL(key, raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme == "" || u.Hostname() == "" {
		return fmt.Sprintf("%s must be an absolute loopback URL (got %q)", key, raw)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Sprintf("%s must use http or https (got %q)", key, raw)
	}
	if strings.EqualFold(u.Hostname(), "localhost") {
		return ""
	}
	if ip := net.ParseIP(u.Hostname()); ip != nil && ip.IsLoopback() {
		return ""
	}
	return fmt.Sprintf("%s must use a loopback host (got %q)", key, raw)
}

// splitCSV splits a comma-separated list into trimmed non-empty parts.
// Used for the service-token `paths` claim ; ZabAuth wants a JSON array.
func splitCSV(raw string) []string {
	var out []string
	for _, p := range strings.Split(raw, ",") {
		if v := strings.TrimSpace(p); v != "" {
			out = append(out, v)
		}
	}
	return out
}

func getInt(key string, def int) (int, error) {
	v, ok := os.LookupEnv(key)
	if !ok || v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return 0, fmt.Errorf("%s must be an integer (got %q)", key, v)
	}
	return n, nil
}
