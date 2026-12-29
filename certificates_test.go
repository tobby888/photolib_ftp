package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// Local test hierarchy only. No system trust changes or real CA private
// keys are needed to exercise the production load and handshake paths.
type testIssuer struct {
	root, issuer *x509.Certificate
	issuerKey    *ecdsa.PrivateKey
}

func issueTestCertificate(t *testing.T, template, parent *x509.Certificate, public, signer any) *x509.Certificate {
	t.Helper()
	der, err := x509.CreateCertificate(rand.Reader, template, parent, public, signer)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return cert
}

func testCA(t *testing.T) testIssuer {
	t.Helper()
	t.Setenv("FTP_PUBLIC_HOST", "")
	rootKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	issuerKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ca := x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "PhotoLib Test Root"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(120 * 24 * time.Hour),
		BasicConstraintsValid: true, IsCA: true, KeyUsage: x509.KeyUsageCertSign}
	root := issueTestCertificate(t, &ca, &ca, &rootKey.PublicKey, rootKey)
	ca.SerialNumber = big.NewInt(2)
	ca.Subject.CommonName = "PhotoLib Test Intermediate"
	issuer := issueTestCertificate(t, &ca, root, &issuerKey.PublicKey, rootKey)
	return testIssuer{root, issuer, issuerKey}
}

func certPEM(c *x509.Certificate) []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: c.Raw})
}

func (ca testIssuer) writePair(t *testing.T, domain, crt, key string, serial int64, validity time.Duration) {
	t.Helper()
	private, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(serial), Subject: pkix.Name{CommonName: domain},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(validity),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	if ip := net.ParseIP(domain); ip != nil {
		template.IPAddresses = []net.IP{ip}
	} else {
		template.DNSNames = []string{domain}
	}
	leaf := issueTestCertificate(t, template, ca.issuer, &private.PublicKey, ca.issuerKey)
	if err := os.WriteFile(crt, append(certPEM(leaf), certPEM(ca.issuer)...), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(key, pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(private)}), 0600); err != nil {
		t.Fatal(err)
	}
}

func makeTestCert(t *testing.T, domain string) (*CertManager, *x509.CertPool, func()) {
	t.Helper()
	ca := testCA(t)
	dir := t.TempDir()
	crt, key := filepath.Join(dir, "site.crt"), filepath.Join(dir, "site.key")
	t.Setenv("FTP_TLS_CERT_FILE", crt)
	t.Setenv("FTP_TLS_KEY_FILE", key)
	t.Setenv("FTP_TLS_RELOAD_INTERVAL", "1m")
	ca.writePair(t, domain, crt, key, 10, 60*24*time.Hour)
	manager, err := newCertManager(domain, []*x509.Certificate{ca.root})
	if err != nil {
		t.Fatal(err)
	}
	if !manager.Status().Ready {
		t.Fatal(manager.Status())
	}
	pool := x509.NewCertPool()
	pool.AddCert(ca.root)
	serial := int64(10)
	return manager, pool, func() {
		serial++
		ca.writePair(t, domain, crt, key, serial, 7*24*time.Hour)
		if err := manager.Reload(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestEmbeddedCertificatePins(t *testing.T) {
	roots, err := trustedRoots()
	if err != nil {
		t.Fatal(err)
	}
	if len(roots) != 4 || roots[0].Subject.CommonName != "ISRG Root X1" ||
		fingerprint(roots[0]) != "96BCEC06264976F37460779ACF28C5A7CFE8A3C0AAE11A8FFCEE05C0BDDF08C6" {
		t.Fatal("unexpected public root set")
	}
	for _, root := range roots {
		if !root.IsCA || root.CheckSignatureFrom(root) != nil {
			t.Fatal("unverified anchor")
		}
	}
}

func TestCertificateUsesRootOfVerifiedPath(t *testing.T) {
	// The same signing key is a trust anchor for a short chain and an
	// intermediate for the default, cross-signed compatibility chain.
	ca := testCA(t)
	selfSigned := issueTestCertificate(t, ca.issuer, ca.issuer, &ca.issuerKey.PublicKey, ca.issuerKey)
	const domain = "ftp.example.org"
	dir := t.TempDir()
	crt, key := filepath.Join(dir, "site.crt"), filepath.Join(dir, "site.key")
	t.Setenv("FTP_TLS_CERT_FILE", crt)
	t.Setenv("FTP_TLS_KEY_FILE", key)
	t.Setenv("FTP_TLS_RELOAD_INTERVAL", "1m")
	ca.writePair(t, domain, crt, key, 16, time.Hour)
	m, err := newCertManager(domain, []*x509.Certificate{ca.root, selfSigned})
	if err != nil || m.Status().RootSHA256 != fingerprint(ca.root) {
		t.Fatal("cross-signed chain failed to reach the compatibility anchor")
	}
	pair, _ := m.TLSConfig().GetCertificate(nil)
	if err := os.WriteFile(crt, certPEM(pair.Leaf), 0644); err != nil {
		t.Fatal(err)
	}
	if err := m.Reload(); err != nil || m.Status().RootSHA256 != fingerprint(selfSigned) {
		t.Fatal("short path returned a root the camera cannot verify", err)
	}
	w := httptest.NewRecorder()
	m.Download(w, httptest.NewRequest("GET", "/api/v1/certificates/ROOT.PEM", nil))
	if !bytes.Equal(w.Body.Bytes(), certPEM(selfSigned)) {
		t.Fatal("download did not follow the renewed chain")
	}
}

func TestCertificateRotationAndDownload(t *testing.T) {
	m, roots, rotate := makeTestCert(t, "ftp.example.org")
	cfg := m.TLSConfig()
	before, err := cfg.GetCertificate(nil)
	if err != nil || len(before.Certificate) != 2 || m.Status().ExpiresSoon {
		t.Fatal("expected leaf and intermediate")
	}
	rotate()
	after, err := cfg.GetCertificate(nil)
	status := m.Status()
	if err != nil || before == after || before.Leaf.SerialNumber.Int64() != 10 || after.Leaf.SerialNumber.Int64() != 11 ||
		status.Domain != "ftp.example.org" || !status.Ready || status.Source != "manual" || !status.ExpiresSoon ||
		status.DaysRemaining > 7 || status.LastSuccess == "" || status.Issuer != "CN=PhotoLib Test Intermediate" {
		t.Fatal("rotation did not publish expected certificate", status)
	}
	for _, file := range []string{"cacert.pem", "ROOT.PEM"} {
		w := httptest.NewRecorder()
		m.Download(w, httptest.NewRequest("GET", "/api/v1/certificates/"+file, nil))
		if w.Code != http.StatusOK || w.Header().Get("Content-Disposition") != `attachment; filename="`+file+`"` {
			t.Fatal("incorrect attachment", w.Code, w.Header())
		}
		block, rest := pem.Decode(w.Body.Bytes())
		if block == nil || block.Type != "CERTIFICATE" || len(rest) != 0 {
			t.Fatal("expected exactly one public certificate")
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil || !cert.IsCA || cert.CheckSignatureFrom(cert) != nil ||
			fingerprint(cert) != status.RootSHA256 || cert.Subject.CommonName != status.RootName {
			t.Fatal("wrong downloaded root")
		}
		if _, err := cert.Verify(x509.VerifyOptions{Roots: roots}); err != nil {
			t.Fatal(err)
		}
	}
	w := httptest.NewRecorder()
	m.Download(w, httptest.NewRequest("GET", "/api/v1/certificates/site.key", nil))
	if w.Code != 404 {
		t.Fatal("unexpected file available")
	}

	// Production trust never derives from an uploaded certificate bundle,
	// local system trust store, or the test-only issuer.
	prod, err := NewCertManager("ftp.example.org")
	if err != nil || prod.Status().Ready {
		t.Fatal("unexpected trust")
	}
	w = httptest.NewRecorder()
	prod.Download(w, httptest.NewRequest("GET", "/api/v1/certificates/ROOT.PEM", nil))
	if w.Code != 503 || strings.Contains(w.Body.String(), "BEGIN") {
		t.Fatal("untrusted download")
	}
}

func TestCertificateNewAndResumedHandshakes(t *testing.T) {
	const domain = "ftp.example.org"
	m, roots, rotate := makeTestCert(t, domain)
	server := m.TLSConfig()
	client := &tls.Config{
		RootCAs: roots, ServerName: domain, MaxVersion: tls.VersionTLS12,
		ClientSessionCache: tls.NewLRUClientSessionCache(1),
	}
	handshake := func(wantSerial int64, resumed bool) {
		t.Helper()
		a, b := net.Pipe()
		defer a.Close()
		defer b.Close()
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		defer cancel()
		done := make(chan error, 1)
		go func() { done <- tls.Server(a, server).HandshakeContext(ctx) }()
		conn := tls.Client(b, client)
		clientErr := conn.HandshakeContext(ctx)
		serverErr := <-done
		if ctx.Err() != nil {
			t.Fatal("TLS handshake timed out")
		}
		if wantSerial == 0 {
			if serverErr == nil || clientErr == nil {
				t.Fatal("TLS handshake accepted after expiry")
			}
			return
		}
		state := conn.ConnectionState()
		if clientErr != nil || serverErr != nil || state.DidResume != resumed || state.PeerCertificates[0].SerialNumber.Int64() != wantSerial {
			t.Fatal("unexpected TLS handshake", clientErr, serverErr, state.DidResume)
		}
	}
	handshake(10, false)
	handshake(10, true)
	expired := *m.current.Load()
	expired.until = time.Now().Add(-time.Second)
	m.current.Store(&expired)
	handshake(0, true)
	client.ClientSessionCache = nil
	handshake(0, false)
	rotate()
	handshake(11, false)
}

func TestCertificateFailurePreservesOnlyValidSnapshot(t *testing.T) {
	m, _, rotate := makeTestCert(t, "ftp.example.org")
	cfg := m.TLSConfig()
	prev, _ := cfg.GetCertificate(nil)
	var output bytes.Buffer
	original := log.Writer()
	log.SetOutput(&output)
	defer log.SetOutput(original)
	secret := "PRIVATE SENTINEL DO NOT COPY"
	if err := os.WriteFile(m.keyFile, []byte(secret), 0600); err != nil {
		t.Fatal(err)
	}
	if err := m.Reload(); err == nil {
		t.Fatal("broken key accepted")
	}
	current, err := cfg.GetCertificate(nil)
	status := m.Status()
	public, _ := json.Marshal(status)
	if current != prev || err != nil || !status.Ready || status.Warning == "" || output.Len() == 0 {
		t.Fatal("lost valid certificate")
	}
	for _, bad := range []string{secret, "PRIVATE KEY", m.keyFile, m.certFile} {
		if strings.Contains(output.String(), bad) || strings.Contains(string(public), bad) {
			t.Fatal("sensitive data disclosed")
		}
	}
	expired := *m.current.Load()
	expired.until = time.Now().Add(-time.Second)
	m.current.Store(&expired)
	if m.Status().Ready || cfg.VerifyConnection(tls.ConnectionState{DidResume: true}) == nil {
		t.Fatal("expired TLS allowed")
	}
	if c, err := cfg.GetCertificate(nil); c != nil || err == nil {
		t.Fatal("expired certificate returned")
	}
	w := httptest.NewRecorder()
	m.Download(w, httptest.NewRequest("GET", "/api/v1/certificates/cacert.pem", nil))
	if w.Code != 503 {
		t.Fatal("expired certificate available")
	}
	rotate()
	if !m.Status().Ready || m.Status().Warning != "" {
		t.Fatal("did not recover")
	}
}

func TestCertificateCaddyBootAndWatch(t *testing.T) {
	const domain = "ftp.example.org"
	ca := testCA(t)
	storage := t.TempDir()
	t.Setenv("FTP_TLS_CERT_FILE", "")
	t.Setenv("FTP_TLS_KEY_FILE", "")
	t.Setenv("FTP_TLS_CADDY_STORAGE", storage)
	t.Setenv("FTP_TLS_RELOAD_INTERVAL", "1s")
	m, err := newCertManager(domain, []*x509.Certificate{ca.root})
	if err != nil || m.Status().Ready || m.Status().Source != "caddy" {
		t.Fatal("expected pending first certificate")
	}
	dir := filepath.Join(storage, "certificates", "acme-v02.api.letsencrypt.org-directory", domain)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	crt, key := filepath.Join(dir, domain+".crt"), filepath.Join(dir, domain+".key")
	ca.writePair(t, domain, crt, key, 12, 60*24*time.Hour)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go m.Run(ctx)
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline) && !m.Status().Ready; {
		time.Sleep(25 * time.Millisecond)
	}
	cancel()
	if !m.Status().Ready {
		t.Fatal(m.Status())
	}
	t.Setenv("FTP_TLS_CERT_FILE", filepath.Join(storage, "missing.crt"))
	t.Setenv("FTP_TLS_KEY_FILE", filepath.Join(storage, "missing.key"))
	manual, err := newCertManager(domain, []*x509.Certificate{ca.root})
	if err != nil || manual.Status().Ready || manual.Status().Source != "manual" {
		t.Fatal("manual override silently ignored")
	}
	t.Setenv("FTP_TLS_KEY_FILE", "")
	if _, err := NewCertManager(domain); err == nil {
		t.Fatal("partial explicit configuration accepted")
	}
}

func TestCertificateRejectsInvalidInputs(t *testing.T) {
	for _, bad := range []string{"", "../x", "acme/ftp", "a..b", "*", "host:21", "ftp.example.org\\private"} {
		if _, err := NewCertManager(bad); err == nil {
			t.Fatal("invalid domain", bad)
		}
	}
	const domain = "ftp.example.org"
	ca := testCA(t)
	dir := t.TempDir()
	crt, key := filepath.Join(dir, "cert"), filepath.Join(dir, "key")
	t.Setenv("FTP_TLS_CERT_FILE", crt)
	t.Setenv("FTP_TLS_KEY_FILE", key)
	t.Setenv("FTP_TLS_RELOAD_INTERVAL", "1m")
	ca.writePair(t, "another.example.org", crt, key, 20, time.Hour)
	m, err := newCertManager(domain, []*x509.Certificate{ca.root})
	if err != nil || m.Status().Ready {
		t.Fatal("wrong SAN accepted")
	}
	ca.writePair(t, domain, crt, key, 21, -time.Minute)
	if m.Reload() == nil || m.Status().Ready {
		t.Fatal("expired certificate accepted")
	}
	ca.writePair(t, domain, crt, key, 22, time.Hour)
	t.Setenv("FTP_PUBLIC_HOST", "camera.example.org")
	alias, err := newCertManager(domain, []*x509.Certificate{ca.root})
	if err != nil || alias.Status().Ready || !strings.Contains(alias.Status().Warning, "FTP_PUBLIC_HOST") {
		t.Fatal("camera host missing from certificate")
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(key, 0644); err != nil {
			t.Fatal(err)
		}
		if m.Reload() == nil || m.Status().Ready {
			t.Fatal("publicly readable key accepted")
		}
		if err := os.Chmod(key, 0640); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.Reload(); err != nil {
		t.Fatal(err)
	}
	pair, _ := m.TLSConfig().GetCertificate(nil)
	if err := os.WriteFile(crt, certPEM(pair.Leaf), 0644); err != nil {
		t.Fatal(err)
	}
	if m.Reload() == nil {
		t.Fatal("missing intermediate accepted")
	}
}
