package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"embed"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Only self-signed public roots from https://letsencrypt.org/certificates/.
// Keep exact file names here. A server certificate or private key next to
// the source tree must never be embedded or exposed by the download API.
//
//go:embed roots/isrgrootx1.pem roots/isrg-root-x2.pem roots/root-yr.pem roots/root-ye.pem
var publicRoots embed.FS

func fingerprint(cert *x509.Certificate) string {
	return fmt.Sprintf("%X", sha256.Sum256(cert.Raw))
}

func trustedRoots() ([]*x509.Certificate, error) {
	// Verify against one anchor at a time. A cross-signed intermediate in
	// the default compatibility chain should lead to X1, even when a
	// shorter path to a newer root also exists.
	var roots []*x509.Certificate
	for _, pin := range []struct{ file, digest string }{
		{"isrgrootx1.pem", "96BCEC06264976F37460779ACF28C5A7CFE8A3C0AAE11A8FFCEE05C0BDDF08C6"},
		{"isrg-root-x2.pem", "69729B8E15A86EFC177A57AFB7171DFC64ADD28C2FCA8CF1507E34453CCB1470"},
		{"root-yr.pem", "E57B7E6F150C419102E8D5C055729FF967B9D1A829BF00CEC89CA604EBF4A86F"},
		{"root-ye.pem", "E14FFCAD5B0025731006CAA43A121A22D8E9700F4FB9CF852F02A708AA5D5666"},
	} {
		data, err := publicRoots.ReadFile("roots/" + pin.file)
		block, tail := pem.Decode(data)
		if err != nil || block == nil || block.Type != "CERTIFICATE" || len(bytes.TrimSpace(tail)) != 0 {
			return nil, errors.New("内置根证书格式无效")
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil || !cert.IsCA || !bytes.Equal(cert.RawSubject, cert.RawIssuer) ||
			cert.CheckSignatureFrom(cert) != nil || fingerprint(cert) != pin.digest {
			return nil, errors.New("内置根证书签名或指纹校验失败")
		}
		roots = append(roots, cert)
	}
	return roots, nil
}

type CertificateStatus struct {
	Enabled       bool   `json:"enabled"`
	Ready         bool   `json:"ready"`
	Domain        string `json:"domain"`
	Source        string `json:"source"`
	Issuer        string `json:"issuer"`
	NotBefore     string `json:"notBefore"`
	NotAfter      string `json:"notAfter"`
	DaysRemaining int    `json:"daysRemaining"`
	ExpiresSoon   bool   `json:"expiresSoon"`
	RootName      string `json:"rootName"`
	RootSHA256    string `json:"rootSHA256"`
	LastAttempt   string `json:"lastAttempt"`
	LastSuccess   string `json:"lastSuccess"`
	Warning       string `json:"warning"`
}

// Published snapshots are immutable. Handshakes never wait for filesystem
// I/O and established control and data connections keep their own keys.
type certificateSnapshot struct {
	pair                              *tls.Certificate
	root                              *x509.Certificate
	from, until                       time.Time
	lastAttempt, lastSuccess, warning string
}

func (s *certificateSnapshot) valid(now time.Time) bool {
	return s != nil && s.pair != nil && !now.Before(s.from) && now.Before(s.until)
}

type CertManager struct {
	domain, publicHost, source, certFile, keyFile string
	interval                                      time.Duration
	roots                                         []*x509.Certificate
	reloadMu                                      sync.Mutex
	current                                       atomic.Pointer[certificateSnapshot]
}

const caddyIssuer = "acme-v02.api.letsencrypt.org-directory"

var domainLabel = regexp.MustCompile("^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$")

func NewCertManager(domain string) (*CertManager, error) {
	roots, err := trustedRoots()
	if err != nil {
		return nil, err
	}
	return newCertManager(domain, roots)
}

func newCertManager(domain string, roots []*x509.Certificate) (*CertManager, error) {
	domain = strings.ToLower(strings.TrimSpace(domain))
	for _, label := range strings.Split(domain, ".") {
		if len(domain) > 253 || !domainLabel.MatchString(label) {
			return nil, errors.New("FTP_TLS_DOMAIN 必须是有效的站点域名")
		}
	}
	interval, err := time.ParseDuration(env("FTP_TLS_RELOAD_INTERVAL", "1m"))
	if err != nil || interval < time.Second || interval > 24*time.Hour {
		return nil, errors.New("FTP_TLS_RELOAD_INTERVAL 应为 1s 到 24h 之间的时长")
	}
	m := &CertManager{domain: domain, publicHost: env("FTP_PUBLIC_HOST", domain), source: "manual", roots: roots, interval: interval,
		certFile: env("FTP_TLS_CERT_FILE", ""), keyFile: env("FTP_TLS_KEY_FILE", "")}
	if (m.certFile == "") != (m.keyFile == "") {
		return nil, errors.New("FTP_TLS_CERT_FILE 和 FTP_TLS_KEY_FILE 必须同时设置")
	}
	if m.certFile == "" {
		// CertMagic's exact production issuer and domain. No directory
		// listing, wildcard, staging area or other site's key is needed.
		m.source = "caddy"
		dir := env("FTP_TLS_CADDY_STORAGE", "/var/lib/caddy/.local/share/caddy")
		base := filepath.Join(dir, "certificates", caddyIssuer, domain, domain)
		m.certFile, m.keyFile = base+".crt", base+".key"
	}
	if filepath.Clean(m.certFile) == filepath.Clean(m.keyFile) {
		return nil, errors.New("证书链和私钥必须存放在不同文件")
	}
	// Caddy may still be obtaining the first certificate. Keep the admin
	// panel available and fail all TLS handshakes until a verified load.
	_ = m.Reload()
	return m, nil
}

func (m *CertManager) Run(ctx context.Context) {
	ticker := time.NewTicker(m.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			_ = m.Reload()
		}
	}
}

func (m *CertManager) Reload() error {
	m.reloadMu.Lock()
	defer m.reloadMu.Unlock()
	now := time.Now().UTC()
	stamp := now.Format(time.RFC3339)
	next, err := m.load(now)
	if err != nil {
		// Only sanitized errors from load may reach logs and admin JSON.
		next = &certificateSnapshot{}
		if old := m.current.Load(); old != nil {
			*next = *old
		}
		next.warning = err.Error()
		log.Printf("FTPS 证书加载失败，来源 %s，保留有效旧证书 %t，原因 %s", m.source, next.valid(now), next.warning)
	} else {
		next.lastSuccess = stamp
	}
	next.lastAttempt = stamp
	m.current.Store(next)
	return err
}

func readTLSFile(name string, private bool) ([]byte, error) {
	const limit = 256 << 10
	invalid := errors.New("证书链文件不可读、格式或大小异常")
	if private {
		invalid = errors.New("私钥文件不可读、权限或大小异常")
	}
	before, err := os.Lstat(name)
	if err != nil || !before.Mode().IsRegular() {
		return nil, invalid
	}
	f, err := os.Open(name)
	if err != nil {
		return nil, invalid
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || !os.SameFile(before, info) ||
		info.Size() <= 0 || info.Size() > limit || (private && !privateKeyAccessOK(f, info)) {
		return nil, invalid
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(data)) != info.Size() {
		return nil, invalid
	}
	return data, nil
}

func (m *CertManager) load(now time.Time) (*certificateSnapshot, error) {
	if m.source == "caddy" {
		dir := filepath.Dir(m.certFile)
		for range 3 { // domain, issuer and certificates must be real directories
			fi, err := os.Lstat(dir)
			if err != nil || !fi.IsDir() {
				return nil, errors.New("Caddy 域名证书目录不可用")
			}
			dir = filepath.Dir(dir)
		}
	}
	chain, err := readTLSFile(m.certFile, false)
	if err != nil {
		return nil, err
	}
	if bytes.Contains(chain, []byte("PRIVATE KEY")) {
		clear(chain)
		return nil, errors.New("证书链文件不得包含私钥")
	}
	key, err := readTLSFile(m.keyFile, true)
	if err != nil {
		return nil, err
	}
	defer clear(key)
	pair, err := tls.X509KeyPair(chain, key)
	if err != nil || len(pair.Certificate) > 10 {
		return nil, errors.New("证书链格式错误或与私钥不匹配")
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil || leaf.IsCA || leaf.VerifyHostname(m.domain) != nil {
		return nil, errors.New("服务器证书无效或与 FTPS 域名不匹配")
	}
	if m.publicHost != m.domain && leaf.VerifyHostname(m.publicHost) != nil {
		return nil, errors.New("服务器证书未覆盖相机使用的 FTP_PUBLIC_HOST")
	}
	if now.Before(leaf.NotBefore) || !now.Before(leaf.NotAfter) {
		return nil, errors.New("服务器证书尚未生效或已过期")
	}
	intermediates := x509.NewCertPool()
	for _, der := range pair.Certificate[1:] {
		issuer, err := x509.ParseCertificate(der)
		if err != nil || !issuer.IsCA {
			return nil, errors.New("证书链包含无效的签发机构")
		}
		intermediates.AddCert(issuer)
	}
	for _, root := range m.roots {
		anchors := x509.NewCertPool()
		anchors.AddCert(root)
		chains, err := leaf.Verify(x509.VerifyOptions{DNSName: m.domain, CurrentTime: now, Roots: anchors, Intermediates: intermediates})
		if err != nil {
			continue
		}
		// Send precisely the validated path, excluding the trust anchor.
		// Downloads re-encode the pinned root, never any user-supplied PEM.
		verified := chains[0]
		verifiedPair := pair
		verifiedPair.Leaf, verifiedPair.Certificate = leaf, nil
		s := &certificateSnapshot{pair: &verifiedPair, root: root, from: leaf.NotBefore, until: leaf.NotAfter}
		for i, cert := range verified {
			if cert.NotBefore.After(s.from) {
				s.from = cert.NotBefore
			}
			if cert.NotAfter.Before(s.until) {
				s.until = cert.NotAfter
			}
			if i < len(verified)-1 {
				verifiedPair.Certificate = append(verifiedPair.Certificate, cert.Raw)
			}
		}
		if s.valid(now) {
			return s, nil
		}
	}
	return nil, errors.New("无法验证到受信任的 Let's Encrypt 根证书，请检查完整证书链及有效期")
}

var errCertificateUnavailable = errors.New("FTPS 证书不可用")

func (m *CertManager) TLSConfig() *tls.Config {
	return &tls.Config{
		MinVersion: tls.VersionTLS12,
		GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
			current := m.current.Load()
			if !current.valid(time.Now()) {
				return nil, errCertificateUnavailable
			}
			return current.pair, nil
		},
		// A resumed FTPS data connection may skip GetCertificate.
		VerifyConnection: func(tls.ConnectionState) error {
			if !m.current.Load().valid(time.Now()) {
				return errCertificateUnavailable
			}
			return nil
		},
	}
}

func (m *CertManager) Status() CertificateStatus {
	if m == nil {
		return CertificateStatus{Source: "disabled"}
	}
	s := m.current.Load()
	now := time.Now()
	status := CertificateStatus{Enabled: true, Domain: m.domain, Source: m.source, Ready: s.valid(now),
		LastAttempt: s.lastAttempt, LastSuccess: s.lastSuccess, Warning: s.warning}
	if s.pair != nil {
		status.Issuer = s.pair.Leaf.Issuer.String()
		status.NotBefore = s.from.UTC().Format(time.RFC3339)
		status.NotAfter = s.until.UTC().Format(time.RFC3339)
		status.DaysRemaining = max(0, int(s.until.Sub(now)/(24*time.Hour)))
		status.ExpiresSoon = status.Ready && s.until.Sub(now) <= 14*24*time.Hour
		if status.Ready {
			status.RootName, status.RootSHA256 = s.root.Subject.CommonName, fingerprint(s.root)
		} else if status.Warning == "" {
			status.Warning = "当前证书链已失效"
		}
	}
	return status
}

func (m *CertManager) Download(w http.ResponseWriter, r *http.Request) {
	name := path.Base(r.URL.Path)
	w.Header().Set("Cache-Control", "private, no-store")
	if r.Method != http.MethodGet || (name != "cacert.pem" && name != "ROOT.PEM") {
		http.NotFound(w, r)
		return
	}
	if m != nil {
		if s := m.current.Load(); s.valid(time.Now()) {
			w.Header().Set("Content-Type", "application/x-pem-file")
			w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
			w.Header().Set("X-Content-Type-Options", "nosniff")
			_ = pem.Encode(w, &pem.Block{Type: "CERTIFICATE", Bytes: s.root.Raw})
			return
		}
	}
	http.Error(w, "当前无可验证的 FTPS 根证书", http.StatusServiceUnavailable)
}
