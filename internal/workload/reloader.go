// CertReloader is the hot-reload side of Orion issue #399 (SEC-P0-6).
//
// The VPS rotation coordinator replaces Orion's short-lived mTLS workload
// material on disk every ~10 minutes (TTL ~600 s, ZabAuth policy cap) and
// used to restart the whole process (`docker restart orion`) so the new
// pair would take effect — cutting every live LSDP WebSocket with a 1006.
// Orion loaded the keypair exactly once at boot (tls.LoadX509KeyPair in
// cmd/orion/scene_intent_wiring.go) and had no way to pick a rotation up.
//
// A CertReloader owns the three material files (client cert, client key,
// workload CA) and serves them to crypto/tls through callbacks:
//
//   - GetClientCertificate: the client-certificate callback. On every
//     handshake it re-reads and hashes the files; when any bytes changed
//     it reloads and re-validates the pair (exact SPIFFE SAN, clientAuth
//     EKU, key/cert match, currently valid) and atomically swaps it in.
//     New handshakes present the new identity; already-established
//     connections — including live LSDP WebSockets and keep-alive
//     workload calls — are never touched, because no restart and no
//     connection close happens.
//   - VerifyPeerCertificate: the server-certificate verifier, run against
//     the CURRENTLY loaded CA pool. The coordinator rewrites ca.pem on
//     every rotation (same long-lived CA re-emitted, valid until Nov 2028),
//     so the pool is reloaded the same way; if the CA ever changes
//     identity (a rev5 migration), verification follows it without a
//     restart. Verification itself is x509.Certificate.Verify with the
//     same inputs Go's built-in verifier uses (current roots, peer chain,
//     expected DNS name, serverAuth EKU, current time) — see the comment
//     on VerifyPeerCertificate.
//
// Failure posture is fail-safe, never fail-dead: a reload that fails
// (torn write, mismatched pair — the coordinator replaces the cert file
// BEFORE the key file, so a transient mismatch is expected on every
// rotation — wrong SAN, expired cert) keeps serving the previous pair
// and logs the error. The previous pair stays valid until its own
// expiry, and the next handshake retries the reload. Only a boot-time
// load failure is fatal (NewCertReloader returns an error), matching
// the previous behaviour of failing the boot on unreadable material.
//
// The reloader only READS files. The deployment substrate owns the key
// and the replacement decision (§4.7); Orion never mints, writes, or
// exports key material. It also never logs certificate bodies, keys, or
// challenge material — only fingerprints and expiry metadata.
package workload

import (
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"sync"
	"time"
)

// fileHash is the change detector for one material file: the SHA-256 of
// its bytes. mtime+size was tried first and proved too weak — two P-256
// rotations issued within one timestamp tick have identical sizes and
// indistinguishable mtimes, so a fast rotation was silently missed. The
// files are ~1 KB and workload calls are infrequent (one per scene
// intent), so hashing them on every handshake is negligible.
type fileHash [32]byte

func hashBytes(b []byte) fileHash { return sha256.Sum256(b) }

// loadedMaterial is one validated snapshot of the three files.
type loadedMaterial struct {
	cert        tls.Certificate
	fingerprint string // hex SHA-256 of the leaf DER, also sent as x-workload-certificate-sha256
	roots       *x509.CertPool
	certHash    fileHash
	keyHash     fileHash
	caHash      fileHash
}

type CertReloader struct {
	certPath string
	keyPath  string
	caPath   string
	san      string
	server   string // expected DNS name of the ZabGate server certificate
	logger   *slog.Logger

	mu         sync.RWMutex
	current    loadedMaterial
	lastFail   string
	lastFailAt time.Time
}

// NewCertReloader loads and validates the workload material once, failing
// closed on any problem — the same boot-time contract as the previous
// tls.LoadX509KeyPair call. serverName is the DNS name the ZabGate server
// certificate must carry (the host of the workload base URL); it is used
// by VerifyPeerCertificate because that callback receives no server name.
func NewCertReloader(certPath, keyPath, caPath, expectedSAN, serverName string, logger *slog.Logger) (*CertReloader, error) {
	if certPath == "" || keyPath == "" || caPath == "" {
		return nil, errors.New("workload: cert, key and CA paths are required")
	}
	if expectedSAN == "" {
		return nil, errors.New("workload: expected SAN is required")
	}
	if serverName == "" {
		return nil, errors.New("workload: ZabGate server name is required")
	}
	if logger == nil {
		logger = slog.Default()
	}
	r := &CertReloader{
		certPath: certPath,
		keyPath:  keyPath,
		caPath:   caPath,
		san:      expectedSAN,
		server:   serverName,
		logger:   logger,
	}
	mat, err := r.load()
	if err != nil {
		return nil, err
	}
	r.current = mat
	r.logger.Info("workload identity loaded",
		"san", expectedSAN,
		"cert_sha256", mat.fingerprint,
		"cert_not_after", leafNotAfter(mat.cert),
	)
	return r, nil
}

func leafNotAfter(cert tls.Certificate) time.Time {
	if len(cert.Certificate) == 0 {
		return time.Time{}
	}
	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil {
		return time.Time{}
	}
	return leaf.NotAfter
}

// load reads the three files and validates them (see loadFrom). It
// returns the validated snapshot without touching r.current.
func (r *CertReloader) load() (loadedMaterial, error) {
	certPEM, err := os.ReadFile(r.certPath)
	if err != nil {
		return loadedMaterial{}, fmt.Errorf("workload: read client cert: %w", err)
	}
	keyPEM, err := os.ReadFile(r.keyPath)
	if err != nil {
		return loadedMaterial{}, fmt.Errorf("workload: read client key: %w", err)
	}
	caPEM, err := os.ReadFile(r.caPath)
	if err != nil {
		return loadedMaterial{}, fmt.Errorf("workload: read workload CA: %w", err)
	}
	return r.loadFrom(certPEM, keyPEM, caPEM)
}

// loadFrom validates one snapshot of the three files exactly the way the
// rotation coordinator does before installing it (validate_material):
// key matches certificate, exact SPIFFE SAN, clientAuth EKU, currently
// valid. The CA file must parse into a non-empty pool.
func (r *CertReloader) loadFrom(certPEM, keyPEM, caPEM []byte) (loadedMaterial, error) {
	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return loadedMaterial{}, fmt.Errorf("workload: load client keypair: %w", err)
	}
	if len(cert.Certificate) == 0 {
		return loadedMaterial{}, errors.New("workload: client cert file carries no certificate")
	}
	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil {
		return loadedMaterial{}, fmt.Errorf("workload: parse client cert: %w", err)
	}
	if err := validateWorkloadLeaf(leaf, r.san, time.Now()); err != nil {
		return loadedMaterial{}, err
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(caPEM) {
		return loadedMaterial{}, errors.New("workload: workload CA file carries no usable certificate")
	}
	if remaining := time.Until(leaf.NotAfter); remaining < time.Minute {
		r.logger.Warn("workload identity nearly expired",
			"san", r.san, "cert_sha256", FingerprintCert(cert.Certificate[0]),
			"remaining", remaining.String())
	}
	return loadedMaterial{
		cert:        cert,
		fingerprint: FingerprintCert(cert.Certificate[0]),
		roots:       roots,
		certHash:    hashBytes(certPEM),
		keyHash:     hashBytes(keyPEM),
		caHash:      hashBytes(caPEM),
	}, nil
}

// validateWorkloadLeaf mirrors the coordinator's validate_material: exact
// SAN, clientAuth EKU, currently valid. It is also what the coordinator
// guarantees before installing a pair, so a rejection here means the
// material on disk is not (yet) a coherent rotation — never a reason to
// drop the previous identity.
func validateWorkloadLeaf(leaf *x509.Certificate, expectedSAN string, now time.Time) error {
	found := false
	for _, uri := range leaf.URIs {
		if uri.String() == expectedSAN {
			found = true
			break
		}
	}
	if !found {
		return fmt.Errorf("workload: client cert SAN mismatch: want %q", expectedSAN)
	}
	clientAuth := false
	for _, usage := range leaf.ExtKeyUsage {
		if usage == x509.ExtKeyUsageClientAuth {
			clientAuth = true
			break
		}
	}
	if !clientAuth {
		return errors.New("workload: client cert lacks clientAuth EKU")
	}
	if now.Before(leaf.NotBefore) || !now.Before(leaf.NotAfter) {
		return fmt.Errorf("workload: client cert not valid at %s (valid %s–%s)",
			now.Format(time.RFC3339), leaf.NotBefore.Format(time.RFC3339), leaf.NotAfter.Format(time.RFC3339))
	}
	return nil
}

// maybeReload re-reads the three files and, when any bytes changed,
// validates and swaps the snapshot in. On failure it keeps the previous
// snapshot: the coordinator replaces cert before key, so a transient
// mismatch is part of every rotation, and a permanently bad file must
// never take a live identity down. Failures are logged at most once per
// distinct error or once a minute for a repeated one, so a stuck-bad
// file cannot spam.
func (r *CertReloader) maybeReload() {
	certPEM, err1 := os.ReadFile(r.certPath)
	keyPEM, err2 := os.ReadFile(r.keyPath)
	caPEM, err3 := os.ReadFile(r.caPath)
	if err1 != nil || err2 != nil || err3 != nil {
		// Unreadable files: keep serving the current snapshot; the next
		// handshake retries.
		return
	}
	certHash, keyHash, caHash := hashBytes(certPEM), hashBytes(keyPEM), hashBytes(caPEM)
	r.mu.RLock()
	unchanged := certHash == r.current.certHash && keyHash == r.current.keyHash && caHash == r.current.caHash
	r.mu.RUnlock()
	if unchanged {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	// Re-check under the write lock: another handshake may have just
	// reloaded the same bytes.
	if certHash == r.current.certHash && keyHash == r.current.keyHash && caHash == r.current.caHash {
		return
	}
	old := r.current
	mat, err := r.loadFrom(certPEM, keyPEM, caPEM)
	if err != nil {
		if err.Error() != r.lastFail || time.Since(r.lastFailAt) > time.Minute {
			r.logger.Warn("workload identity reload rejected, keeping previous identity",
				"error", err.Error(), "previous_sha256", old.fingerprint)
			r.lastFail = err.Error()
			r.lastFailAt = time.Now()
		}
		return
	}
	r.current = mat
	r.lastFail = ""
	r.logger.Info("workload identity reloaded",
		"san", r.san,
		"previous_sha256", old.fingerprint,
		"cert_sha256", mat.fingerprint,
		"cert_not_after", leafNotAfter(mat.cert),
	)
}

// GetClientCertificate is the tls.Config callback: every new handshake
// gets the currently valid pair. Already-established connections are
// unaffected — crypto/tls calls this only when negotiating a new one.
func (r *CertReloader) GetClientCertificate(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
	r.maybeReload()
	r.mu.RLock()
	defer r.mu.RUnlock()
	cert := r.current.cert
	return &cert, nil
}

// Fingerprint returns the hex SHA-256 of the currently loaded leaf — the
// value the workload client sends as x-workload-certificate-sha256. It
// follows rotations, so Gate's cross-check against the presented peer
// certificate never sees a stale fingerprint after a reload.
func (r *CertReloader) Fingerprint() string {
	r.maybeReload()
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.current.fingerprint
}

// VerifyPeerCertificate verifies the ZabGate server chain against the
// CURRENTLY loaded CA pool. It runs in place of Go's built-in server
// verification (InsecureSkipVerify must be set alongside it — see
// NewMTLSHTTPClientWithReloader), using the same primitive and inputs
// Go's verifier uses: x509.Certificate.Verify with the current roots,
// the peer chain, the expected DNS name, serverAuth EKU and the current
// time. It exists because crypto/tls has no callback to reload RootCAs;
// without it a CA-identity change would be the one rotation that still
// needs a restart. The CA on disk is long-lived (valid until Nov 2028,
// re-emitted verbatim by the coordinator), so this path is a completeness
// guard, not the 10-minute loop — the pair reload above is.
func (r *CertReloader) VerifyPeerCertificate(rawCerts [][]byte, _ [][]*x509.Certificate) error {
	if len(rawCerts) == 0 {
		return errors.New("workload: server presented no certificate")
	}
	r.maybeReload()
	leaf, err := x509.ParseCertificate(rawCerts[0])
	if err != nil {
		return fmt.Errorf("workload: parse server certificate: %w", err)
	}
	intermediates := x509.NewCertPool()
	for _, raw := range rawCerts[1:] {
		inter, err := x509.ParseCertificate(raw)
		if err != nil {
			return fmt.Errorf("workload: parse server intermediate: %w", err)
		}
		intermediates.AddCert(inter)
	}
	r.mu.RLock()
	roots := r.current.roots
	r.mu.RUnlock()
	_, err = leaf.Verify(x509.VerifyOptions{
		DNSName:       r.server,
		Roots:         roots,
		Intermediates: intermediates,
		KeyUsages:     []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		CurrentTime:   time.Now(),
	})
	if err != nil {
		return fmt.Errorf("workload: verify server certificate: %w", err)
	}
	return nil
}

// ServerNameFromURL extracts the DNS name a workload server certificate
// must carry from the workload base URL (host, without port).
func ServerNameFromURL(rawURL string) (string, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", fmt.Errorf("workload: parse ZabGate URL: %w", err)
	}
	if u.Hostname() == "" {
		return "", fmt.Errorf("workload: ZabGate URL %q carries no host", rawURL)
	}
	return u.Hostname(), nil
}
