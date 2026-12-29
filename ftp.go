package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"log"
	"net"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	ftp "github.com/fclairamb/ftpserverlib"
	"github.com/spf13/afero"
	"golang.org/x/crypto/bcrypt"
)

type cameraServer struct {
	*service
	clients     chan struct{}
	authSlots   chan struct{}
	missingHash []byte
	tlsConfig   *tls.Config
	limitMu     sync.Mutex
	counts      map[string]int
	window      time.Time
}

func (s *service) cameraServer() *ftp.FtpServer {
	dummy, err := bcrypt.GenerateFromPassword([]byte(randomToken()), bcrypt.DefaultCost)
	if err != nil {
		panic(err)
	}
	d := &cameraServer{service: s, clients: make(chan struct{}, 128), authSlots: make(chan struct{}, 8), missingHash: dummy}
	if s.cfg.certs != nil {
		d.tlsConfig = s.cfg.certs.TLSConfig()
	}
	return ftp.NewFtpServer(d)
}

func (d *cameraServer) GetSettings() (*ftp.Settings, error) {
	settings := &ftp.Settings{
		ListenAddr: d.cfg.ftpAddr, PublicHost: d.cfg.passiveIP, Banner: "PhotoLib FTP",
		PassiveTransferPortRange: ftp.PortRange{Start: d.cfg.firstPort, End: d.cfg.lastPort},
		IdleTimeout:              300, ConnectionTimeout: 30, DisableSite: true, DisableMFMT: true,
		DisableActiveMode: true, DisableASCIIConversion: true, PasvConnectionsCheck: ftp.IPMatchRequired,
	}
	if d.cfg.info.TLS == "required" {
		settings.TLSRequired = ftp.MandatoryEncryption
	}
	return settings, nil
}

func (d *cameraServer) GetTLSConfig() (*tls.Config, error) {
	return d.tlsConfig, nil
}

// The FTP library times out passive accepts and idle control connections, but
// deliberately extends the control timeout during STOR. Bound idle data reads
// too, so an interrupted camera cannot leave a spool file open indefinitely.
type passiveListener struct{ net.Listener }
type passiveConn struct{ net.Conn }

func (d *cameraServer) WrapPassiveListener(l net.Listener) (net.Listener, error) {
	return passiveListener{l}, nil
}
func (l passiveListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return passiveConn{c}, nil
}
func (c passiveConn) Read(buf []byte) (int, error) {
	if err := c.SetReadDeadline(time.Now().Add(2 * time.Minute)); err != nil {
		return 0, err
	}
	return c.Conn.Read(buf)
}
func (c passiveConn) Write(buf []byte) (int, error) {
	if err := c.SetWriteDeadline(time.Now().Add(2 * time.Minute)); err != nil {
		return 0, err
	}
	return c.Conn.Write(buf)
}

func (d *cameraServer) ClientConnected(cc ftp.ClientContext) (string, error) {
	select {
	case d.clients <- struct{}{}:
		cc.SetExtra(true)
		return "PhotoLib camera upload", nil
	default:
		return "", errors.New("server busy")
	}
}
func (d *cameraServer) ClientDisconnected(cc ftp.ClientContext) {
	if cc.Extra() == true {
		<-d.clients
	}
}

func (d *cameraServer) allow(ip, name string) bool {
	d.limitMu.Lock()
	defer d.limitMu.Unlock()
	if time.Since(d.window) >= time.Minute {
		d.window = time.Now()
		d.counts = make(map[string]int)
	}
	if len(d.counts) >= 20000 || d.counts["ip:"+ip] >= 40 || d.counts["user:"+name] >= 12 {
		return false
	}
	d.counts["ip:"+ip]++
	d.counts["user:"+name]++
	return true
}

var denied = errors.New("login denied")

func (d *cameraServer) AuthUser(cc ftp.ClientContext, name, pass string) (ftp.ClientDriver, error) {
	ip, _, _ := net.SplitHostPort(cc.RemoteAddr().String())
	// Once AUTH TLS succeeds, require encrypted data even when plain FTP was
	// explicitly enabled for older cameras on a trusted network.
	if cc.HasTLSForControl() {
		if err := cc.SetTLSRequirement(ftp.MandatoryEncryption); err != nil {
			return nil, denied
		}
	} else if d.cfg.certs != nil && !d.cfg.certs.Status().Ready {
		d.logAudit("", ip, "相机登录", "证书不可用，拒绝降级为明文登录", false)
		return nil, denied
	}
	name = strings.ToLower(name)
	if !usernamePattern.MatchString(name) || !d.allow(ip, name) {
		d.logAudit("", ip, "相机登录", "格式无效或登录过于频繁", false)
		return nil, denied
	}
	select {
	case d.authSlots <- struct{}{}:
		defer func() { <-d.authSlots }()
	default:
		return nil, denied
	}
	ctx := context.Background()
	a, err := loadAccount(ctx, d.db, "username=?", name)
	candidate := d.missingHash
	if err == nil {
		candidate = []byte(a.hash)
	}
	if bcrypt.CompareHashAndPassword(candidate, []byte(pass)) != nil || err != nil {
		d.logAudit(a.subject, ip, "相机登录", name+" · 凭据无效", false)
		return nil, denied
	}
	if _, ok := d.membership(ctx, a.subject); !ok {
		d.logAudit(a.subject, ip, "相机登录", name+" · 无法确认 IdP 授权", false)
		return nil, denied
	}
	if d.logAudit(a.subject, ip, "相机登录", a.description(), true) != nil {
		return nil, denied
	}
	// A camera may reconnect for every exposure. Count failed probes, not
	// successful shots, against the login limit.
	d.limitMu.Lock()
	delete(d.counts, "user:"+name)
	d.counts["ip:"+ip] = max(0, d.counts["ip:"+ip]-1)
	d.limitMu.Unlock()
	dirs := afero.NewMemMapFs()
	return &camera{Fs: afero.NewReadOnlyFs(dirs), dirs: dirs, service: d.service,
		subject: a.subject, hash: a.hash, ip: ip, verified: time.Now()}, nil
}

// Only empty camera-created directories exist in this virtual filesystem.
// No command can navigate to, list or read the service's spool directory.
type camera struct {
	afero.Fs
	dirs afero.Fs
	*service
	subject, hash, ip string
	verified          time.Time
	directoryCount    int
}

func (c *camera) Mkdir(name string, mode os.FileMode) error {
	if c.directoryCount >= 256 || len(name) > 512 || strings.Count(name, "/") > 16 {
		return os.ErrPermission
	}
	c.directoryCount++
	return c.dirs.Mkdir(name, mode)
}

func validFile(name string) bool {
	ext := path.Ext(name)
	return len(name) > len(ext) && len(name) <= 255 && utf8.ValidString(name) &&
		strings.IndexFunc(name, unicode.IsControl) == -1 && !strings.ContainsAny(name, "/\\:") &&
		slices.Contains(extensions, strings.TrimPrefix(strings.ToLower(ext), "."))
}

func (s *service) spoolPath(id string) string { return filepath.Join(s.cfg.spool, id+".upload") }

func (c *camera) GetHandle(fullName string, flags int, offset int64) (ftp.FileTransfer, error) {
	if flags&os.O_WRONLY == 0 || flags&os.O_APPEND != 0 || offset != 0 {
		return nil, os.ErrPermission
	}
	name := path.Base(fullName)
	if !validFile(name) {
		c.logAudit(c.subject, c.ip, "接收照片", "文件名或扩展名无效", false)
		return nil, errors.New("invalid image filename")
	}
	ctx := context.Background()
	// Re-read the binding per STOR so an already connected camera picks up a
	// changed project. Password reset / delete also revokes existing sessions.
	a, err := loadAccount(ctx, c.db, "subject=? AND password_hash=?", c.subject, c.hash)
	if err != nil {
		return nil, denied
	}
	if time.Since(c.verified) >= 2*time.Minute {
		if _, ok := c.membership(ctx, c.subject); !ok {
			return nil, denied
		}
		c.verified = time.Now()
	}
	var b [16]byte
	rand.Read(b[:])
	id := hex.EncodeToString(b[:])
	f, err := os.OpenFile(c.spoolPath(id), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		c.logAudit(c.subject, c.ip, "接收照片", name+" · 本地存储不可用", false)
		return nil, errors.New("spool unavailable")
	}
	return &incoming{camera: c, account: a, id: id, name: name, file: f, digest: sha256.New()}, nil
}

type incoming struct {
	*camera
	account     account
	id, name    string
	file        *os.File
	digest      hash.Hash
	size        int64
	interrupted bool
}

func (f *incoming) TransferError(error)            { f.interrupted = true }
func (f *incoming) Read([]byte) (int, error)       { return 0, os.ErrPermission }
func (f *incoming) Seek(int64, int) (int64, error) { return 0, os.ErrPermission }
func (f *incoming) Write(p []byte) (int, error) {
	reserve := int64(len(p))
	if f.size+reserve > f.cfg.info.MaxBytes {
		f.interrupted = true
		return 0, errors.New("file too large")
	}
	if f.spoolUsed.Add(reserve) > f.cfg.maxSpool {
		f.spoolUsed.Add(-reserve)
		f.interrupted = true
		return 0, errors.New("spool full")
	}
	n, err := f.file.Write(p)
	f.spoolUsed.Add(int64(n) - reserve)
	f.size += int64(n)
	_, _ = f.digest.Write(p[:n])
	if err != nil {
		f.interrupted = true
		return n, errors.New("write failed")
	}
	return n, nil
}

func (f *incoming) Close() error {
	ok := !f.interrupted && f.size > 0 && f.file.Sync() == nil
	if f.file.Close() != nil {
		ok = false
	}
	if ok {
		committed, err := f.enqueue()
		if err == nil {
			return nil
		}
		log.Printf("持久化上传记录失败 %s (%T)", f.id, err)
		// On a lost COMMIT acknowledgement the row may already exist. Leave
		// the file for the recovery sweep to reconcile with MySQL.
		if committed {
			return errors.New("queue acknowledgement unavailable")
		}
	}
	f.removeSpool(f.id, f.size)
	f.logAudit(f.subject, f.ip, "接收照片", f.name+" · 传输中断、超限或入队失败", false)
	return errors.New("upload rejected")
}

func (f *incoming) enqueue() (bool, error) {
	ctx := context.Background()
	tx, err := f.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	if _, err = loadAccount(ctx, tx, "subject=? AND password_hash=? FOR SHARE", f.subject, f.hash); err != nil {
		return false, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO ftp_upload(id,subject,username,project_id,project_title,file_name,size,sha256,ip)
        VALUES(?,?,?,?,?,?,?,?,?)`, f.id, f.subject, f.account.Username, f.account.ProjectID, f.account.ProjectTitle, f.name, f.size, hex.EncodeToString(f.digest.Sum(nil)), f.ip)
	if err != nil {
		return false, err
	}
	detail := fmt.Sprintf("%s · %s · %d B · %s", f.account.description(), f.name, f.size, f.id)
	if err = audit(ctx, tx, f.subject, f.ip, "接收照片", detail, true); err != nil {
		return false, err
	}
	return true, tx.Commit()
}
