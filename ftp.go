package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"database/sql"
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
	s.receiving = make(chan struct{}, s.cfg.maxUploads)
	d := &cameraServer{service: s, clients: make(chan struct{}, s.cfg.maxClients), authSlots: make(chan struct{}, 8), missingHash: dummy}
	if s.cfg.certs != nil {
		d.tlsConfig = s.cfg.certs.TLSConfig()
	}
	return ftp.NewFtpServer(d)
}

func (d *cameraServer) GetSettings() (*ftp.Settings, error) {
	settings := &ftp.Settings{
		ListenAddr: d.cfg.ftpAddr, PublicHost: d.cfg.passiveIP, Banner: "PhotoLib FTP",
		PassiveTransferPortRange: ftp.PortRange{Start: d.cfg.firstPort, End: d.cfg.lastPort},
		// The library keeps shared listeners open until Stop. For very wide
		// custom ranges prefer transient listeners to unbounded descriptor use.
		PassiveTransferPortMultiplexing: d.cfg.lastPort-d.cfg.firstPort < 256,
		IdleTimeout:                     300, ConnectionTimeout: 30, DisableSite: true, DisableMFMT: true,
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

type cameraSession struct {
	ctx    context.Context
	cancel context.CancelFunc
}

func (d *cameraServer) ClientConnected(cc ftp.ClientContext) (string, error) {
	select {
	case d.clients <- struct{}{}:
		ctx, cancel := context.WithCancel(context.Background())
		cc.SetExtra(cameraSession{ctx, cancel})
		return "PhotoLib camera upload", nil
	default:
		d.overload.Add(1)
		return "Server busy, retry later", errors.New("server busy")
	}
}
func (d *cameraServer) ClientDisconnected(cc ftp.ClientContext) {
	if session, ok := cc.Extra().(cameraSession); ok {
		session.cancel()
		<-d.clients
	}
}

var denied = errors.New("login denied")

// Each waiting PASS already holds a control connection slot. Queue here before
// reserving a failed attempt, so cameras sharing a NAT can log in in waves.
func (d *cameraServer) beginLogin(ip, name string) (finish func(failed bool), err error) {
	select {
	case d.authSlots <- struct{}{}:
	case <-time.After(10 * time.Second):
		return nil, context.DeadlineExceeded
	}
	d.limitMu.Lock()
	defer d.limitMu.Unlock()
	if time.Since(d.window) >= time.Minute {
		d.window = time.Now()
		d.counts = make(map[string]int)
	}
	counts := d.counts
	ipKey, userKey := "ip:"+ip, "user:"+name
	if len(counts) >= 20000 || counts[ipKey] >= 40 || counts[userKey] >= 12 {
		<-d.authSlots
		return nil, denied
	}
	counts[ipKey]++
	counts[userKey]++
	return func(failed bool) {
		if !failed {
			// Refund just this attempt in its original window, before letting
			// the next waiter in. A success must not erase concurrent failures.
			d.limitMu.Lock()
			for _, key := range []string{ipKey, userKey} {
				counts[key]--
				if counts[key] == 0 {
					delete(counts, key)
				}
			}
			d.limitMu.Unlock()
		}
		<-d.authSlots
	}, nil
}

func (d *cameraServer) AuthUser(cc ftp.ClientContext, name, pass string) (ftp.ClientDriver, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	ip, _, _ := net.SplitHostPort(cc.RemoteAddr().String())
	// Once AUTH TLS succeeds, require encrypted data even when plain FTP was
	// explicitly enabled for older cameras on a trusted network.
	if cc.HasTLSForControl() {
		if err := cc.SetTLSRequirement(ftp.MandatoryEncryption); err != nil {
			return nil, denied
		}
	} else if d.cfg.certs != nil && !d.cfg.certs.Status().Ready {
		d.logAuditContext(ctx, "", ip, "相机登录", "证书不可用，拒绝降级为明文登录", false)
		return nil, denied
	}
	name = strings.ToLower(name)
	if !usernamePattern.MatchString(name) {
		d.logAuditContext(ctx, "", ip, "相机登录", "用户名格式无效", false)
		return nil, denied
	}
	finish, err := d.beginLogin(ip, name)
	if err != nil {
		reason := "登录过于频繁"
		if errors.Is(err, context.DeadlineExceeded) {
			d.overload.Add(1)
			reason = "登录排队超时"
		}
		d.logAuditContext(ctx, "", ip, "相机登录", reason, false)
		return nil, denied
	}
	var failed bool
	defer func() { finish(failed) }()
	a, err := loadAccount(ctx, d.db, "username=?", name)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		d.logAuditContext(ctx, "", ip, "相机登录", "无法读取账号", false)
		return nil, denied
	}
	candidate := d.missingHash
	if err == nil {
		candidate = []byte(a.hash)
	}
	if bcrypt.CompareHashAndPassword(candidate, []byte(pass)) != nil || err != nil {
		failed = true
		d.logAuditContext(ctx, a.subject, ip, "相机登录", name+" · 凭据无效", false)
		return nil, denied
	}
	if _, ok := d.membership(ctx, a.subject); !ok {
		failed = true
		d.logAuditContext(ctx, a.subject, ip, "相机登录", name+" · 无法确认 IdP 授权", false)
		return nil, denied
	}
	if d.logAuditContext(ctx, a.subject, ip, "相机登录", a.description(), true) != nil {
		return nil, denied
	}
	dirs := afero.NewMemMapFs()
	return &camera{Fs: afero.NewReadOnlyFs(dirs), dirs: dirs, service: d.service,
		session: cc.Extra().(cameraSession).ctx,
		subject: a.subject, hash: a.hash, ip: ip, verified: time.Now()}, nil
}

// Only empty camera-created directories exist in this virtual filesystem.
// No command can navigate to, list or read the service's spool directory.
type camera struct {
	afero.Fs
	dirs afero.Fs
	*service
	session           context.Context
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
	if err := c.acquireUpload(c.session); err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			c.overload.Add(1)
			c.logAudit(c.subject, c.ip, "接收照片", name+" · 等待上传超时，请稍后重传", false)
		}
		return nil, errors.New("upload busy, retry later")
	}
	file, err := c.openUpload(name)
	if err != nil {
		<-c.receiving
		return nil, err
	}
	// The driver always closes a returned handle, including on data connection
	// failure. A control disconnect alone does not end a running transfer.
	return file, nil
}

func (c *camera) openUpload(name string) (*incoming, error) {
	ctx, cancel := context.WithTimeout(c.session, 15*time.Second)
	defer cancel()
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
	if err := c.reserveSpool(); err != nil {
		c.overload.Add(1)
		c.logAudit(c.subject, c.ip, "接收照片", name+" · 暂存空间不足或不可用，请稍后重传", false)
		return nil, err
	}
	var b [16]byte
	rand.Read(b[:])
	id := hex.EncodeToString(b[:])
	f, err := os.OpenFile(c.spoolPath(id), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		c.settleSpool(0)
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
	if int64(len(p)) > f.cfg.info.MaxBytes-f.size {
		f.interrupted = true
		return 0, ftp.ErrStorageExceeded
	}
	n, err := f.file.Write(p)
	f.size += int64(n)
	_, _ = f.digest.Write(p[:n])
	if err != nil {
		f.interrupted = true
		return n, errors.New("write failed")
	}
	return n, nil
}

func (f *incoming) Close() error {
	defer func() { <-f.receiving }()
	ok := !f.interrupted && f.size > 0 && f.file.Sync() == nil
	if f.file.Close() != nil {
		ok = false
	}
	// From here only the bytes actually present count, including if COMMIT
	// becomes ambiguous or removing a rejected file fails.
	f.settleSpool(f.size)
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
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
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
