package workload

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

const testSAN = "spiffe://zab/workload/orion/production/orion-1"

// testPKI is a miniature ZabAuth: one CA, P-256 keys, client certs with
// the exact Orion SAN and clientAuth EKU, server certs for 127.0.0.1.
type testPKI struct {
	caCert *x509.Certificate
	caKey  *ecdsa.PrivateKey
	caPEM  []byte
	pool   *x509.CertPool
}

func newTestPKI(t *testing.T) *testPKI {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "test workload CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(48 * time.Hour),
		IsCA:                  true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	return &testPKI{
		caCert: cert,
		caKey:  key,
		caPEM:  pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pool:   pool,
	}
}

func (p *testPKI) issueClient(t *testing.T, san string, notAfter time.Time, withClientAuth bool) (certPEM, keyPEM []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject:      pkix.Name{CommonName: "orion-workload"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     notAfter,
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	if san != "" {
		u, err := url.Parse(san)
		if err != nil {
			t.Fatal(err)
		}
		tmpl.URIs = []*url.URL{u}
	}
	if !withClientAuth {
		tmpl.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, p.caCert, &key.PublicKey, p.caKey)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
}

func (p *testPKI) issueServer(t *testing.T, notAfter time.Time) (certPEM, keyPEM []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject:      pkix.Name{CommonName: "zabgate.internal"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     notAfter,
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		DNSNames:     []string{"localhost"},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, p.caCert, &key.PublicKey, p.caKey)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
}

// materialDir holds the three files the coordinator manages.
type materialDir struct {
	dir      string
	certPath string
	keyPath  string
	caPath   string
}

func newMaterialDir(t *testing.T, pki *testPKI, certPEM, keyPEM []byte) *materialDir {
	t.Helper()
	dir := t.TempDir()
	m := &materialDir{
		dir:      dir,
		certPath: filepath.Join(dir, "orion-client-cert.pem"),
		keyPath:  filepath.Join(dir, "orion-client-key.pem"),
		caPath:   filepath.Join(dir, "ca.pem"),
	}
	mustWrite(t, m.certPath, certPEM)
	mustWrite(t, m.keyPath, keyPEM)
	mustWrite(t, m.caPath, pki.caPEM)
	return m
}

func mustWrite(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// install mimics the coordinator: stage then os.Rename (atomic replace),
// cert first, key second — so a reader between the two sees a mismatched
// pair and must keep the old identity.
func (m *materialDir) install(t *testing.T, certPEM, keyPEM []byte) {
	t.Helper()
	stage := func(name string, data []byte) string {
		p := filepath.Join(m.dir, "."+name+".staging")
		mustWrite(t, p, data)
		return p
	}
	certStage := stage("cert", certPEM)
	keyStage := stage("key", keyPEM)
	if err := os.Rename(certStage, m.certPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(keyStage, m.keyPath); err != nil {
		t.Fatal(err)
	}
}

func (m *materialDir) installCA(t *testing.T, caPEM []byte) {
	t.Helper()
	staged := filepath.Join(m.dir, ".ca.staging")
	mustWrite(t, staged, caPEM)
	if err := os.Rename(staged, m.caPath); err != nil {
		t.Fatal(err)
	}
}

func newTestReloader(t *testing.T, m *materialDir) *CertReloader {
	t.Helper()
	r, err := NewCertReloader(m.certPath, m.keyPath, m.caPath, testSAN, "127.0.0.1", nil)
	if err != nil {
		t.Fatalf("NewCertReloader: %v", err)
	}
	return r
}

func certFingerprint(t *testing.T, certPEM []byte) string {
	t.Helper()
	block, _ := pem.Decode(certPEM)
	if block == nil {
		t.Fatal("no PEM block")
	}
	return FingerprintCert(block.Bytes)
}

// pemDER extracts the DER bytes of the first PEM block.
func pemDER(t *testing.T, certPEM []byte) []byte {
	t.Helper()
	block, _ := pem.Decode(certPEM)
	if block == nil {
		t.Fatal("no PEM block")
	}
	return block.Bytes
}

func TestCertReloader_LoadsAndValidates(t *testing.T) {
	pki := newTestPKI(t)
	good := time.Now().Add(time.Hour)

	certPEM, keyPEM := pki.issueClient(t, testSAN, good, true)
	m := newMaterialDir(t, pki, certPEM, keyPEM)
	r := newTestReloader(t, m)
	if got := r.Fingerprint(); got != certFingerprint(t, certPEM) {
		t.Fatalf("fingerprint %q, want %q", got, certFingerprint(t, certPEM))
	}

	// Wrong SAN, missing clientAuth EKU, expired cert, mismatched key and
	// empty CA must all fail closed at boot — the validator must bite.
	otherKeyPEM := func() []byte {
		_, k := pki.issueClient(t, testSAN, good, true)
		return k
	}()
	cases := []struct {
		name    string
		certPEM []byte
		keyPEM  []byte
		caPEM   []byte
	}{
		{"wrong SAN", mustIssue(t, pki, "spiffe://zab/workload/orion/production/orion-2", good, true), keyPEM, pki.caPEM},
		{"no SAN", mustIssue(t, pki, "", good, true), keyPEM, pki.caPEM},
		{"no clientAuth EKU", mustIssue(t, pki, testSAN, good, false), keyPEM, pki.caPEM},
		{"expired", mustIssue(t, pki, testSAN, time.Now().Add(-time.Hour), true), keyPEM, pki.caPEM},
		{"mismatched key", certPEM, otherKeyPEM, pki.caPEM},
		{"garbage cert", []byte("not a pem"), keyPEM, pki.caPEM},
		{"empty CA", certPEM, keyPEM, []byte("not a pem")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			certPath := filepath.Join(dir, "cert.pem")
			keyPath := filepath.Join(dir, "key.pem")
			caPath := filepath.Join(dir, "ca.pem")
			mustWrite(t, certPath, tc.certPEM)
			mustWrite(t, keyPath, tc.keyPEM)
			mustWrite(t, caPath, tc.caPEM)
			if _, err := NewCertReloader(certPath, keyPath, caPath, testSAN, "127.0.0.1", nil); err == nil {
				t.Fatalf("expected NewCertReloader to fail for %s", tc.name)
			}
		})
	}
}

func mustIssue(t *testing.T, pki *testPKI, san string, notAfter time.Time, clientAuth bool) []byte {
	t.Helper()
	certPEM, _ := pki.issueClient(t, san, notAfter, clientAuth)
	return certPEM
}

func TestCertReloader_RotatesWithoutRestart(t *testing.T) {
	pki := newTestPKI(t)
	good := time.Now().Add(time.Hour)
	certA, keyA := pki.issueClient(t, testSAN, good, true)
	certB, keyB := pki.issueClient(t, testSAN, good, true)
	if certA == nil || certB == nil || string(certA) == string(certB) {
		t.Fatal("expected two distinct client certificates")
	}
	m := newMaterialDir(t, pki, certA, keyA)
	r := newTestReloader(t, m)

	got, err := r.GetClientCertificate(nil)
	if err != nil {
		t.Fatal(err)
	}
	if FingerprintCert(got.Certificate[0]) != certFingerprint(t, certA) {
		t.Fatal("expected pair A before rotation")
	}

	// Rotation, exactly as the coordinator installs it.
	m.install(t, certB, keyB)

	got, err = r.GetClientCertificate(nil)
	if err != nil {
		t.Fatal(err)
	}
	if FingerprintCert(got.Certificate[0]) != certFingerprint(t, certB) {
		t.Fatal("expected pair B after rotation")
	}
	if r.Fingerprint() != certFingerprint(t, certB) {
		t.Fatal("Fingerprint() did not follow the rotation")
	}
}

func TestCertReloader_KeepsOldOnBadRotation(t *testing.T) {
	pki := newTestPKI(t)
	good := time.Now().Add(time.Hour)
	certA, keyA := pki.issueClient(t, testSAN, good, true)
	certB, keyB := pki.issueClient(t, testSAN, good, true)
	m := newMaterialDir(t, pki, certA, keyA)
	r := newTestReloader(t, m)
	fpA := certFingerprint(t, certA)

	// Garbage cert file: the old identity keeps serving.
	mustWrite(t, m.certPath, []byte("garbage"))
	if got, _ := r.GetClientCertificate(nil); FingerprintCert(got.Certificate[0]) != fpA {
		t.Fatal("garbage rotation must keep serving pair A")
	}
	// Torn write (half a PEM, as a non-atomic writer could leave).
	mustWrite(t, m.certPath, certB[:len(certB)/2])
	if got, _ := r.GetClientCertificate(nil); FingerprintCert(got.Certificate[0]) != fpA {
		t.Fatal("torn write must keep serving pair A")
	}
	// Complete cert but the old key (the coordinator's cert-before-key
	// window): mismatched pair, still A.
	mustWrite(t, m.certPath, certB)
	if got, _ := r.GetClientCertificate(nil); FingerprintCert(got.Certificate[0]) != fpA {
		t.Fatal("cert-before-key window must keep serving pair A")
	}
	// Wrong SAN installed: still A.
	wrongSAN, _ := pki.issueClient(t, "spiffe://zab/workload/orion/production/orion-2", good, true)
	m.install(t, wrongSAN, keyB)
	if got, _ := r.GetClientCertificate(nil); FingerprintCert(got.Certificate[0]) != fpA {
		t.Fatal("wrong-SAN rotation must keep serving pair A")
	}
	// A coherent rotation finally lands: B takes over, and the retry
	// that was suppressed by the failed states happens on the next call.
	m.install(t, certB, keyB)
	if got, _ := r.GetClientCertificate(nil); FingerprintCert(got.Certificate[0]) != certFingerprint(t, certB) {
		t.Fatal("expected pair B once a coherent rotation lands")
	}
}

func TestCertReloader_VerifyPeerCertificate(t *testing.T) {
	pki := newTestPKI(t)
	good := time.Now().Add(time.Hour)
	certA, keyA := pki.issueClient(t, testSAN, good, true)
	m := newMaterialDir(t, pki, certA, keyA)
	r := newTestReloader(t, m)

	serverCert, _ := pki.issueServer(t, good)
	leafDER := pemDER(t, serverCert)

	if err := r.VerifyPeerCertificate([][]byte{leafDER}, nil); err != nil {
		t.Fatalf("valid server cert must verify: %v", err)
	}
	// No certificate at all.
	if err := r.VerifyPeerCertificate(nil, nil); err == nil {
		t.Fatal("expected an error for an empty chain")
	}
	// Server cert from another CA.
	other := newTestPKI(t)
	otherServer, _ := other.issueServer(t, good)
	if err := r.VerifyPeerCertificate([][]byte{pemDER(t, otherServer)}, nil); err == nil {
		t.Fatal("expected rejection of a server cert from an unknown CA")
	}
	// Expired server cert.
	expiredServer, _ := pki.issueServer(t, time.Now().Add(-time.Hour))
	if err := r.VerifyPeerCertificate([][]byte{pemDER(t, expiredServer)}, nil); err == nil {
		t.Fatal("expected rejection of an expired server cert")
	}
	// Wrong DNS name: this reloader expects 127.0.0.1.
	rWrongName, err := NewCertReloader(m.certPath, m.keyPath, m.caPath, testSAN, "zabgate.internal", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := rWrongName.VerifyPeerCertificate([][]byte{leafDER}, nil); err == nil {
		t.Fatal("expected rejection when the server name does not match the cert")
	}

	// CA rotation: the server is re-issued by CA2; the old CA must stop
	// verifying and the new one must start, with no restart.
	pki2 := newTestPKI(t)
	server2, _ := pki2.issueServer(t, good)
	leaf2DER := pemDER(t, server2)
	if err := r.VerifyPeerCertificate([][]byte{leaf2DER}, nil); err == nil {
		t.Fatal("CA2 server must not verify before the CA rotation")
	}
	m.installCA(t, pki2.caPEM)
	if err := r.VerifyPeerCertificate([][]byte{leaf2DER}, nil); err != nil {
		t.Fatalf("CA2 server must verify after the CA rotation: %v", err)
	}
	if err := r.VerifyPeerCertificate([][]byte{leafDER}, nil); err == nil {
		t.Fatal("CA1 server must stop verifying after the CA rotation")
	}
}

func TestCertReloader_ConcurrentUse(t *testing.T) {
	pki := newTestPKI(t)
	good := time.Now().Add(time.Hour)
	certA, keyA := pki.issueClient(t, testSAN, good, true)
	certB, keyB := pki.issueClient(t, testSAN, good, true)
	m := newMaterialDir(t, pki, certA, keyA)
	r := newTestReloader(t, m)

	var wg sync.WaitGroup
	stop := make(chan struct{})
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				cert, err := r.GetClientCertificate(nil)
				if err != nil || cert == nil || len(cert.Certificate) == 0 {
					t.Errorf("GetClientCertificate: cert=%v err=%v", cert, err)
					return
				}
				_ = r.Fingerprint()
			}
		}()
	}
	for i := 0; i < 20; i++ {
		if i%2 == 0 {
			m.install(t, certB, keyB)
		} else {
			m.install(t, certA, keyA)
		}
		time.Sleep(time.Millisecond)
	}
	close(stop)
	wg.Wait()
}

func TestNewMTLSHTTPClientWithReloader_Config(t *testing.T) {
	pki := newTestPKI(t)
	certA, keyA := pki.issueClient(t, testSAN, time.Now().Add(time.Hour), true)
	m := newMaterialDir(t, pki, certA, keyA)
	r := newTestReloader(t, m)
	c := NewMTLSHTTPClientWithReloader(r)
	tr, ok := c.Transport.(*http.Transport)
	if !ok || tr.TLSClientConfig == nil {
		t.Fatal("expected an *http.Transport with a TLS config")
	}
	cfg := tr.TLSClientConfig
	if cfg.GetClientCertificate == nil {
		t.Fatal("expected GetClientCertificate to be set")
	}
	// InsecureSkipVerify is only ever acceptable together with the
	// replacement verifier — if either side of that pair is ever
	// removed, this test must fail loudly.
	if !cfg.InsecureSkipVerify || cfg.VerifyPeerCertificate == nil {
		t.Fatal("InsecureSkipVerify must be paired with VerifyPeerCertificate, never alone")
	}
}

func TestNewClient_AcceptsReloaderTransport(t *testing.T) {
	pki := newTestPKI(t)
	certA, keyA := pki.issueClient(t, testSAN, time.Now().Add(time.Hour), true)
	m := newMaterialDir(t, pki, certA, keyA)
	r := newTestReloader(t, m)
	c := NewMTLSHTTPClientWithReloader(r)
	if _, err := NewClient("https://gate.internal", testIdentity(), c); err != nil {
		t.Fatalf("NewClient must accept a reloader transport: %v", err)
	}
}

// TestWorkloadClient_HotReloadEndToEnd replays a real rotation against a
// real mTLS server: mint with pair A, rotate the files on disk, mint
// again — the second mint must present pair B AND carry B's fingerprint
// header, with no restart and no client change in between. (The
// transport disables keep-alives on purpose, so header and presented
// peer certificate can never disagree across a rotation — see
// NewMTLSHTTPClientWithReloader. The 0-coupure property for connections
// that already exist is proven separately by
// TestHeldTLSConnectionSurvivesRotation.)
func TestWorkloadClient_HotReloadEndToEnd(t *testing.T) {
	pki := newTestPKI(t)
	good := time.Now().Add(24 * time.Hour)
	certA, keyA := pki.issueClient(t, testSAN, good, true)
	certB, keyB := pki.issueClient(t, testSAN, good, true)
	fpA, fpB := certFingerprint(t, certA), certFingerprint(t, certB)

	m := newMaterialDir(t, pki, certA, keyA)
	reloader := newTestReloader(t, m)

	serverCertPEM, serverKeyPEM := pki.issueServer(t, good)
	serverCert, err := tls.X509KeyPair(serverCertPEM, serverKeyPEM)
	if err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var seen []string // peer fingerprints per request, in order
	var seenHeaders []string
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if len(r.TLS.PeerCertificates) == 0 {
			t.Error("server saw no peer certificate")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		seen = append(seen, FingerprintCert(r.TLS.PeerCertificates[0].Raw))
		seenHeaders = append(seenHeaders, r.Header.Get("x-workload-certificate-sha256"))
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "opaque-delegation", "token_type": "bearer",
			"jti": "jti-1", "status": "issued", "expires_at": "2026-08-17T21:00:00Z",
			"canvas_request_key": "c", "retry_sequence": 0,
			"gate_request_id": "g",
		})
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	tlsLn := tls.NewListener(ln, &tls.Config{
		Certificates: []tls.Certificate{serverCert},
		ClientAuth:   tls.RequireAndVerifyClientCert,
		ClientCAs:    pki.pool,
		MinVersion:   tls.VersionTLS13,
	})
	srv := &http.Server{Handler: handler}
	go func() { _ = srv.Serve(tlsLn) }()
	defer srv.Close()
	baseURL := "https://" + ln.Addr().String()

	httpClient := NewMTLSHTTPClientWithReloader(reloader)
	client, err := NewClient(baseURL, Identity{San: testSAN, CertSHA256: fpA}, httpClient)
	if err != nil {
		t.Fatal(err)
	}
	client.SetCertificateFingerprintFunc(reloader.Fingerprint)

	intent := json.RawMessage(`{"intent_id":"intent-1"}`)
	mint := func() {
		t.Helper()
		if _, err := client.MintDelegation(context.Background(), "opaque-ticket", intent); err != nil {
			t.Fatalf("MintDelegation: %v", err)
		}
	}

	// 1. Mint on pair A.
	mint()
	// 2. Rotate the files on disk (no restart, no client rebuild).
	m.install(t, certB, keyB)
	// 3. The next mint must present pair B with B's fingerprint header:
	// each workload call handshakes fresh, so the presented identity
	// is always the current one.
	mint()
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 2 || seen[0] != fpA || seen[1] != fpB {
		t.Fatalf("expected peer fingerprints [A B], saw %v", seen)
	}
	if seenHeaders[0] != fpA || seenHeaders[1] != fpB {
		t.Fatalf("expected fingerprint headers [A B], saw %v", seenHeaders)
	}
}

// TestHeldTLSConnectionSurvivesRotation proves the "0 coupure" property
// at the connection level: a TLS connection negotiated with pair A stays
// fully usable for a request issued after the on-disk rotation to pair B.
func TestHeldTLSConnectionSurvivesRotation(t *testing.T) {
	pki := newTestPKI(t)
	good := time.Now().Add(24 * time.Hour)
	certA, keyA := pki.issueClient(t, testSAN, good, true)
	certB, keyB := pki.issueClient(t, testSAN, good, true)
	m := newMaterialDir(t, pki, certA, keyA)
	reloader := newTestReloader(t, m)

	serverCertPEM, serverKeyPEM := pki.issueServer(t, good)
	serverCert, err := tls.X509KeyPair(serverCertPEM, serverKeyPEM)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	tlsLn := tls.NewListener(ln, &tls.Config{
		Certificates: []tls.Certificate{serverCert},
		ClientAuth:   tls.RequireAndVerifyClientCert,
		ClientCAs:    pki.pool,
		MinVersion:   tls.VersionTLS13,
	})
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})}
	go func() { _ = srv.Serve(tlsLn) }()
	defer srv.Close()

	// Open a TLS connection with pair A and hold it.
	conn, err := tls.DialWithDialer(&net.Dialer{Timeout: 5 * time.Second}, "tcp", ln.Addr().String(),
		&tls.Config{
			GetClientCertificate:  reloader.GetClientCertificate,
			VerifyPeerCertificate: reloader.VerifyPeerCertificate,
			InsecureSkipVerify:    true,
			ServerName:            "127.0.0.1",
			MinVersion:            tls.VersionTLS13,
		})
	if err != nil {
		t.Fatalf("dial with pair A: %v", err)
	}
	defer conn.Close()
	if err := conn.Handshake(); err != nil {
		t.Fatalf("handshake with pair A: %v", err)
	}

	// Rotate on disk while the connection is open.
	m.install(t, certB, keyB)
	// The next handshake elsewhere would use B — prove it, without
	// touching the held connection.
	if got, _ := reloader.GetClientCertificate(nil); FingerprintCert(got.Certificate[0]) != certFingerprint(t, certB) {
		t.Fatal("expected pair B after rotation")
	}

	// The held connection still serves a request: 0 coupure.
	req, err := http.NewRequest(http.MethodGet, "https://127.0.0.1/", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := req.Write(conn); err != nil {
		t.Fatalf("write on held connection after rotation: %v", err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), req)
	if err != nil {
		t.Fatalf("read on held connection after rotation: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("held connection returned %d, want 200", resp.StatusCode)
	}
}
