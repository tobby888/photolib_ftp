package main

import (
	"bytes"
	"crypto/sha256"
	"crypto/tls"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
	client "github.com/jlaffaye/ftp"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// Integration runs only against an explicitly designated, empty MySQL 8 test
// database. Do not auto-discover credentials or connect to production.
func testService(t *testing.T) (*service, string) {
	t.Helper()
	dsn := os.Getenv("FTP_TEST_DB_DSN")
	if dsn == "" {
		t.Skip("set FTP_TEST_DB_DSN to run the MySQL + FTPS integration test")
	}
	d, err := mysql.ParseDSN(dsn)
	must(t, err)
	if !strings.HasSuffix(d.DBName, "_test") {
		t.Fatal("test database name must end in _test")
	}
	d.ParseTime = true
	d.Params = map[string]string{"time_zone": "'+00:00'"}
	db, err := openStore(d.FormatDSN())
	must(t, err)
	t.Cleanup(func() { db.Close() })
	subject := strconv.FormatInt(time.Now().UnixNano(), 10)
	for _, table := range []string{"ftp_upload", "ftp_account", "ftp_audit"} {
		var count int
		must(t, db.QueryRow("SELECT COUNT(*) FROM "+table).Scan(&count))
		if count != 0 {
			t.Fatalf("requires empty %s", table)
		}
		t.Cleanup(func() {
			_, err := db.Exec("DELETE FROM "+table+" WHERE subject=?", subject)
			if err != nil {
				t.Error(err)
			}
		})
	}
	cfg := config{publicURL: "https://camera.example", ftpAddr: "127.0.0.1:0",
		maxClients: 128, maxUploads: 16, uploadWait: 15 * time.Second, forwardWorkers: 2,
		firstPort: 48200, lastPort: 48300, passiveIP: "127.0.0.1", spool: t.TempDir(), maxSpool: 16 << 20,
		clientID: "photolib-ftp", clientSecret: randomToken(), token: randomToken(),
		info: serverInfo{TLS: "required", MaxBytes: 1 << 20}}
	return &service{cfg: cfg, db: db}, subject
}

func (s *service) webCall(t *testing.T, sid, method, path, body string, want int) []byte {
	t.Helper()
	req := httptest.NewRequest(method, "/api/v1/"+path, strings.NewReader(body))
	req.Header.Set("Origin", s.cfg.publicURL)
	req.AddCookie(&http.Cookie{Name: s.cookieName(sessionCookie), Value: sid})
	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, req)
	if w.Code != want {
		t.Fatalf("%s %s -> %d, want %d", method, path, w.Code, want)
	}
	var res struct {
		Data json.RawMessage `json:"data"`
	}
	must(t, json.Unmarshal(w.Body.Bytes(), &res))
	return res.Data
}

func stubMain(t *testing.T, s *service, subject string, image []byte) *httptest.Server {
	t.Helper()
	var putAttempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/v1/ftp/") &&
			(r.Header.Get("X-PhotoLib-Subject") != subject || r.Header.Get("X-PhotoLib-FTP-Token") != s.cfg.token) {
			t.Error("wrong service headers")
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v1/oauth/users/" + subject:
			if r.Header.Get("X-Idp-Client-Secret") != s.cfg.clientSecret {
				t.Error("missing IdP client secret")
			}
			writeOK(w, map[string]any{"id": subject, "enabled": true})
		case "GET /api/v1/ftp/projects":
			writeOK(w, []project{{ID: 70, Title: "校园活动"}, {ID: 81, Title: "新选题", PublicOnly: true}})
		case "POST /api/v1/ftp/projects/81/tickets":
			var ticketInput struct {
				FileName, SHA256, TakenAt string
				Size                      int
			}
			if err := json.NewDecoder(r.Body).Decode(&ticketInput); err != nil {
				t.Error(err)
			}
			hash := sha256.Sum256(image)
			if ticketInput.FileName != "DSC0001.JPG" || ticketInput.SHA256 != hex.EncodeToString(hash[:]) ||
				ticketInput.Size != len(image) || ticketInput.TakenAt != "2020-03-20T09:25:24" {
				t.Error("wrong ticket metadata")
			}
			writeOK(w, ticket{PhotoID: 119, Status: "UPLOADING", ContentType: "image/jpeg", UploadURL: "http://" + r.Host + "/signed?secret=hidden"})
		case "PUT /signed":
			source, err := io.ReadAll(r.Body)
			if err != nil || !bytes.Equal(source, image) || r.ContentLength != int64(len(source)) || r.Header.Get("Content-Type") != "image/jpeg" ||
				r.Header.Get("X-PhotoLib-FTP-Token") != "" || r.Header.Get("X-PhotoLib-Subject") != "" {
				t.Error("PUT request differs from source or leaked credentials")
			}
			if putAttempts.Add(1) == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		case "POST /api/v1/ftp/photos/119/complete":
			writeOK(w, photoState{ID: 119, Status: "PROCESSING"})
		case "GET /api/v1/ftp/photos/119":
			writeOK(w, photoState{ID: 119, Status: "AVAILABLE"})
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	s.cfg.baseURL, s.cfg.idpURL = server.URL, server.URL
	return server
}

type rotateReader struct {
	data    []byte
	rotate  func()
	started bool
}

func (r *rotateReader) Read(buf []byte) (int, error) {
	if len(r.data) == 0 {
		return 0, io.EOF
	}
	if r.started && r.rotate != nil {
		r.rotate()
		r.rotate = nil
	}
	r.started = true
	n := copy(buf[:min(len(buf), 512)], r.data)
	r.data = r.data[n:]
	return n, nil
}

func TestMySQLCameraUpload(t *testing.T) {
	s, subject := testService(t)
	jpeg := exampleJPEG(t)
	upstream := stubMain(t, s, subject, jpeg)
	defer upstream.Close()
	sid := randomToken()
	s.sessions.Store(sid, &session{user: user{ID: subject}, verified: time.Now(), expires: time.Now().Add(time.Hour)})
	s.webCall(t, sid, "POST", "account", `{"username":"test_1","projectId":"404"}`, 400)
	created := s.webCall(t, sid, "POST", "account", `{"username":"Test_1","projectId":"70"}`, 200)
	var a account
	must(t, json.Unmarshal(created, &a))
	if len(a.Password) != 10 || a.Username != "test_1" || a.ProjectID != 70 {
		t.Fatal("create account")
	}
	s.webCall(t, sid, "POST", "account", `{"username":"test_2","projectId":"70"}`, 409)
	if bytes.Contains(s.webCall(t, sid, "GET", "account", "", 200), []byte("password")) {
		t.Fatal("password is readable after creation")
	}

	const domain = "ftp.example.com"
	mgr, roots, rotate := makeTestCert(t, domain)
	s.cfg.certs = mgr
	s.webCall(t, sid, "GET", "certificates/status", "", 403)
	adminSID := randomToken()
	s.sessions.Store(adminSID, &session{user: user{ID: subject, Admin: true}, verified: time.Now(), expires: time.Now().Add(time.Hour)})
	status := s.webCall(t, adminSID, "GET", "certificates/status", "", 200)
	for _, file := range []string{"cacert.pem", "ROOT.PEM"} {
		r := httptest.NewRequest("GET", "/api/v1/certificates/"+file, nil)
		denied := httptest.NewRecorder()
		s.routes().ServeHTTP(denied, r)
		if denied.Code != 401 {
			t.Fatal("public download")
		}
		r.AddCookie(&http.Cookie{Name: s.cookieName(sessionCookie), Value: sid})
		download := httptest.NewRecorder()
		s.routes().ServeHTTP(download, r)
		if download.Code != 200 || !strings.Contains(download.Header().Get("Content-Disposition"), file) || !strings.HasPrefix(download.Body.String(), "-----BEGIN CERTIFICATE-----") || strings.Contains(download.Body.String(), "PRIVATE KEY") {
			t.Fatal("invalid root download")
		}
	}
	if !bytes.Contains(status, []byte(domain)) || bytes.Contains(status, []byte("PRIVATE KEY")) {
		t.Fatal("invalid administrative certificate response")
	}

	srv := s.cameraServer()
	must(t, srv.Listen())
	defer srv.Stop()
	go srv.Serve()
	dial := client.DialWithTimeout(5 * time.Second)
	plain, err := client.Dial(srv.Addr(), dial)
	must(t, err)
	if err := plain.Login(a.Username, a.Password); err == nil {
		t.Fatal("unencrypted login accepted")
	}
	plain.Quit()
	assertDataTLSRequired(t, srv.Addr(), a, &tls.Config{RootCAs: roots, ServerName: domain, MinVersion: tls.VersionTLS12})
	var serials []string
	explicit := client.DialWithExplicitTLS(&tls.Config{RootCAs: roots, ServerName: domain, MinVersion: tls.VersionTLS12,
		VerifyConnection: func(cs tls.ConnectionState) error {
			serials = append(serials, cs.PeerCertificates[0].SerialNumber.String())
			return nil
		}})
	conn, err := client.Dial(srv.Addr(), dial, explicit, client.DialWithDisabledEPSV(true))
	must(t, err)
	defer conn.Quit()
	must(t, conn.Login(a.Username, a.Password))
	must(t, conn.MakeDir("DCIM"))
	must(t, conn.ChangeDir("DCIM"))
	s.webCall(t, sid, "PUT", "account", `{"projectId":"81"}`, 200)
	must(t, conn.Stor("DSC0001.JPG", &rotateReader{data: jpeg, rotate: rotate}))
	if len(serials) < 2 || serials[0] != serials[1] {
		t.Fatal("expected TLS on control and data connection")
	}
	if _, err := conn.Retr("DSC0001.JPG"); err == nil {
		t.Fatal("download unexpectedly permitted")
	}
	if err := conn.Stor("forbidden.exe", bytes.NewReader(jpeg)); err == nil {
		t.Fatal("unsupported extension")
	}
	next, err := client.Dial(srv.Addr(), dial, explicit)
	must(t, err)
	defer next.Quit()
	must(t, next.Login(a.Username, a.Password))
	if serials[len(serials)-1] == serials[0] {
		t.Fatal("new control connection used obsolete certificate")
	}
	files, err := next.List("/")
	must(t, err)
	if len(files) > 0 {
		t.Fatal("camera paths leaked between sessions")
	}
	s.webCall(t, sid, "PUT", "account", `{"projectId":"70"}`, 200)
	reset := s.webCall(t, sid, "POST", "account/reset-password", "", 200)
	if bytes.Contains(reset, []byte(a.Password)) {
		t.Fatal("password not rotated")
	}
	if err := conn.Stor("revoked.JPG", bytes.NewReader(jpeg)); err == nil {
		t.Fatal("old session survived password reset")
	}

	otherSID := randomToken()
	s.sessions.Store(otherSID, &session{user: user{ID: "2"}, verified: time.Now(), expires: time.Now().Add(time.Hour)})
	for _, endpoint := range []string{"uploads", "audit", "account"} {
		data := string(s.webCall(t, otherSID, "GET", endpoint, "", 200))
		if data != "null" && data != "[]" {
			t.Fatal("cross-user data leak")
		}
	}
	for _, want := range []string{"RETRY", "SENDING", "SENT"} {
		j, err := s.claim(t.Context())
		must(t, err)
		if j.projectID != 81 {
			t.Fatal("routing did not snapshot project at STOR")
		}
		if _, err := s.claim(t.Context()); !errors.Is(err, sql.ErrNoRows) {
			t.Fatal("duplicate claim")
		}
		state, transferErr := s.transfer(t.Context(), &j)
		must(t, s.finish(j, state, transferErr))
		rows, err := s.uploads(t.Context(), subject)
		must(t, err)
		if len(rows) != 1 || rows[0].Status != want {
			t.Fatalf("want %s, rows %+v; %v", want, rows, transferErr)
		}
		if want == "SENT" && rows[0].PhotoID != 119 {
			t.Fatal("missing PhotoLib link")
		}
		_, err = s.db.Exec("UPDATE ftp_upload SET next_attempt=NOW() WHERE id=?", j.ID)
		must(t, err)
	}
	if s.spoolUsed.Load() != 0 {
		t.Fatalf("retained %d bytes", s.spoolUsed.Load())
	}
	s.webCall(t, sid, "DELETE", "account", "", 200)
	if string(s.webCall(t, sid, "GET", "account", "", 200)) != "null" {
		t.Fatal("account not deleted")
	}
	entries := s.webCall(t, sid, "GET", "audit", "", 200)
	for _, secret := range []string{a.Password, "secret=hidden", s.cfg.token, "$2a$"} {
		if bytes.Contains(entries, []byte(secret)) {
			t.Fatal("audit leaked a credential")
		}
	}
	if !bytes.Contains(entries, []byte("主站入库")) {
		t.Fatal("missing audit")
	}

}

func assertDataTLSRequired(t *testing.T, addr string, a account, config *tls.Config) {
	t.Helper()
	raw, err := net.DialTimeout("tcp", addr, 3*time.Second)
	must(t, err)
	defer raw.Close()
	must(t, raw.SetDeadline(time.Now().Add(10*time.Second)))
	conn := textproto.NewConn(raw)
	expect := func(code int, command string) {
		t.Helper()
		if command != "" {
			must(t, conn.PrintfLine("%s", command))
		}
		_, _, err := conn.ReadResponse(code)
		must(t, err)
	}
	expect(220, "")
	expect(234, "AUTH TLS")
	secure := tls.Client(raw, config)
	defer secure.Close()
	conn = textproto.NewConn(secure)
	expect(331, "USER "+a.Username)
	expect(230, "PASS "+a.Password)
	expect(200, "PBSZ 0")
	expect(200, "PROT C")
	expect(229, "EPSV")
	expect(421, "STOR unprotected.jpg")
	expect(221, "QUIT")
}

func TestQueueSerializesIdenticalPhotosOnly(t *testing.T) {
	s, subject := testService(t)
	ctx := t.Context()
	for _, pair := range [][2]string{{"a", "1"}, {"b", "1"}, {"c", "2"}} {
		_, err := s.db.Exec(`INSERT INTO ftp_upload(id,subject,username,project_id,project_title,file_name,size,sha256,ip)
            VALUES(?,?,'sample',1,'校园','DSC0001.JPG',10,?,'127.0.0.1')`, strings.Repeat(pair[0], 32), subject, strings.Repeat(pair[1], 64))
		must(t, err)
	}
	first, err := s.claim(ctx)
	must(t, err)
	second, err := s.claim(ctx)
	must(t, err)
	if first.digest == second.digest {
		t.Fatal("two workers claimed the same image")
	}
	if _, err := s.claim(ctx); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("third worker claimed a duplicate")
	}
	must(t, s.finish(first, photoState{ID: 4, Status: "PROCESSING"}, nil))
	if _, err := s.claim(ctx); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("duplicate claimed during processing")
	}
	must(t, s.finish(first, photoState{ID: 4, Status: "AVAILABLE"}, nil))
	duplicate, err := s.claim(ctx)
	must(t, err)
	if duplicate.ID == first.ID || duplicate.digest != first.digest {
		t.Fatal("duplicate never released")
	}
}
