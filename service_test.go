package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/bep/imagemeta"
)

func TestPasswordAndNames(t *testing.T) {
	safe := regexp.MustCompile(`^[23456789abcdefghjkmnpqrstuvwxyz]{10}$`)
	seen := map[string]bool{}
	for range 256 {
		p := password()
		if !safe.MatchString(p) || seen[p] {
			t.Fatal("invalid generated password")
		}
		seen[p] = true
	}
	for _, v := range []string{"a1b", "a_bc", "User-1"} {
		if !usernamePattern.MatchString(v) {
			t.Error(v)
		}
	}
	for _, v := range []string{"_a1", "aa", "测试名", "ab/1", "a.2", strings.Repeat("a", 33)} {
		if usernamePattern.MatchString(v) {
			t.Error(v)
		}
	}
	for _, v := range []string{"P001.NEF", "sony.ARW", "R5.cr3", "scan.DNG", "JPG.jpg", "测试.PNG"} {
		if !validFile(v) {
			t.Error(v)
		}
	}
	for _, v := range []string{".jpg", "a.jpg.exe", "C:/a.jpg", "x\ny.png", "../x.png", "a.mp4"} {
		if validFile(v) {
			t.Error(v)
		}
	}
}

func TestSSOPKCEAndOrigin(t *testing.T) {
	s := &service{cfg: config{publicURL: "https://camera.example", clientID: "photolib-ftp", clientSecret: randomToken()}}
	challenge := ""
	idp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/oauth/token" {
			writeOK(w, nil)
			return
		}
		var payload map[string]string
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Error(err)
		}
		h := sha256.Sum256([]byte(payload["verifier"]))
		if base64.RawURLEncoding.EncodeToString(h[:]) != challenge || payload["redirectUri"] != s.cfg.publicURL+"/auth/callback" ||
			r.Header.Get("X-Idp-Client-Secret") != s.cfg.clientSecret {
			t.Error("PKCE or app credentials mismatch")
		}
		writeOK(w, map[string]any{"id": "27", "accessToken": randomToken(), "displayName": "测试成员"})
	}))
	defer idp.Close()
	s.cfg.idpURL = idp.URL
	rec := httptest.NewRecorder()
	s.routes().ServeHTTP(rec, httptest.NewRequest("GET", "/auth/login", nil))
	location, err := rec.Result().Location()
	if err != nil {
		t.Fatal(err)
	}
	challenge = location.Query().Get("code_challenge")
	cookie := rec.Result().Cookies()[0]
	if !cookie.HttpOnly || !cookie.Secure || cookie.SameSite != http.SameSiteLaxMode || !strings.HasPrefix(cookie.Name, "__Host-") {
		t.Fatal("insecure cookie")
	}
	callback := func(state string) (user, bool) {
		req := httptest.NewRequest("GET", "/auth/callback?code="+randomToken()+"&state="+state, nil)
		req.AddCookie(cookie)
		return s.exchange(req)
	}
	if _, ok := callback(randomToken()); ok {
		t.Fatal("accepted wrong state")
	}
	u, ok := callback(location.Query().Get("state"))
	if !ok || u.ID != "27" {
		t.Fatal("SSO failed")
	}
	rec = httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/api/v1/account", nil)
	req.Header.Set("Origin", "https://another.example")
	s.routes().ServeHTTP(rec, req)
	if rec.Code != 403 {
		t.Fatalf("cross-origin write: %d", rec.Code)
	}
}

func exampleJPEG(t *testing.T) []byte {
	t.Helper()
	var data, tagged bytes.Buffer
	if err := jpeg.Encode(&data, image.NewRGBA(image.Rect(0, 0, 64, 64)), nil); err != nil {
		t.Fatal(err)
	}
	err := imagemeta.Write(imagemeta.WriteOptions{R: &data, W: &tagged, ImageFormat: imagemeta.JPEG,
		Meta: imagemeta.Meta{Date: time.Date(2020, 3, 20, 9, 25, 24, 0, time.FixedZone("CST", 8*60*60))}})
	if err != nil {
		t.Fatal(err)
	}
	return tagged.Bytes()
}

func TestCaptureTime(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "shot")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if got := captureTime(f); got != "" {
		t.Fatalf("unexpected timestamp: %s", got)
	}
	if _, err := f.Write(exampleJPEG(t)); err != nil {
		t.Fatal(err)
	}
	if got := captureTime(f); got != "2020-03-20T09:25:24" {
		t.Fatalf("unexpected capture time: %s", got)
	}
}

func TestQueueClassification(t *testing.T) {
	j := upload{CreatedAt: time.Now()}
	for _, tc := range []struct {
		state photoState
		err   error
		want  string
	}{
		{photoState{ID: 4, Status: "PROCESSING"}, nil, "SENDING"},
		{photoState{ID: 4, Status: "AVAILABLE"}, nil, "SENT"},
		{photoState{ID: 4, Status: "ARCHIVED"}, nil, "SENT"},
		{photoState{ID: 4, Status: "UPLOADING", FailureReason: "sensitive URL"}, nil, "FAILED"},
		{photoState{}, errors.New("timeout"), "RETRY"},
		{photoState{}, &apiError{403, "not allowed"}, "FAILED"},
		{photoState{}, &apiError{429, "busy"}, "RETRY"},
	} {
		got, message, _ := result(j, tc.state, tc.err)
		if got != tc.want || strings.Contains(message, "sensitive URL") {
			t.Errorf("%s %s", got, message)
		}
	}
}

func TestSpoolLimits(t *testing.T) {
	s := &service{cfg: config{spool: t.TempDir(), maxSpool: 12, info: serverInfo{MaxBytes: 8}}}
	f, err := os.CreateTemp(s.cfg.spool, "source")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	upload := &incoming{camera: &camera{service: s}, file: f, digest: sha256.New()}
	must(t, s.reserveSpool())
	if _, err := upload.Write([]byte("123456789")); err == nil || upload.size != 0 {
		t.Fatal("single file quota")
	}
	if err := s.reserveSpool(); err == nil || s.spoolUsed.Load() != 8 {
		t.Fatal("aggregate quota")
	}
	s.settleSpool(4)
	must(t, s.reserveSpool())
	s.settleSpool(0)
	if s.spoolUsed.Load() != 4 || s.reserved != 0 {
		t.Fatal("unused quota was not released")
	}
}

func TestMainSiteLongIDs(t *testing.T) {
	const want = 9223372036854775807
	for _, raw := range []string{"9223372036854775807", `"9223372036854775807"`} {
		input := []byte(`{"id":` + raw + `,"photoId":` + raw + `}`)
		var project project
		var issued ticket
		var state photoState
		must(t, json.Unmarshal(input, &project))
		must(t, json.Unmarshal(input, &issued))
		must(t, json.Unmarshal(input, &state))
		if project.ID != want || issued.PhotoID != want || state.ID != want {
			t.Fatal("Long ID lost precision")
		}
	}
	for _, bad := range []string{"0", "-1", "1.1", "1e3", "null", `"123x"`, `"9223372036854775808"`} {
		var id mainID
		if json.Unmarshal([]byte(bad), &id) == nil {
			t.Errorf("accepted invalid ID: %s", bad)
		}
	}
}

func TestFTPSDefaultAndExplicitPlainOptIn(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, name := range []string{"FTP_LISTEN_ADDR", "FTP_PUBLIC_PORT", "FTP_PASSIVE_IP", "FTP_PASSIVE_MIN", "FTP_PASSIVE_MAX",
		"FTP_MAX_FILE_MB", "FTP_MAX_SPOOL_MB", "FTP_MAX_CLIENTS", "FTP_MAX_UPLOADS", "FTP_UPLOAD_WAIT", "FTP_FORWARD_WORKERS", "FTP_MIN_FREE_MB",
		"FTP_TLS_REQUIRED", "FTP_TLS_DOMAIN", "FTP_TLS_CERT_FILE", "FTP_TLS_KEY_FILE", "FTP_TLS_RELOAD_INTERVAL", "PHOTOLIB_PUBLIC_URL"} {
		t.Setenv(name, "")
	}
	for k, v := range map[string]string{
		"FTP_PUBLIC_URL": "https://camera.example.com", "FTP_PUBLIC_HOST": "camera.example.com", "FTP_TLS_CADDY_STORAGE": t.TempDir(),
		"IDP_PUBLIC_URL": "https://idp.example.com", "IDP_CLIENT_SECRET": randomToken(),
		"PHOTOLIB_BASE_URL": "https://photolib.example.com", "PHOTOLIB_FTP_TOKEN": randomToken(),
		"FTP_DB_DSN": "demo:unused@tcp(127.0.0.1:3306)/photolib_ftp_test",
	} {
		t.Setenv(k, v)
	}
	cfg, err := loadConfig()
	must(t, err)
	if cfg.info.Port != 21 || cfg.info.TLS != "required" || cfg.certs == nil || cfg.certs.Status().Ready {
		t.Fatal("missing certificate changed default encryption or port")
	}
	t.Setenv("FTP_TLS_REQUIRED", "invalid")
	if _, err := loadConfig(); err == nil {
		t.Fatal("invalid opt-in accepted")
	}
	t.Setenv("FTP_TLS_REQUIRED", "false")
	cfg, err = loadConfig()
	must(t, err)
	if cfg.info.TLS != "optional" || cfg.certs == nil {
		t.Fatal("configured TLS was dropped")
	}
	t.Setenv("FTP_TLS_CADDY_STORAGE", "")
	cfg, err = loadConfig()
	must(t, err)
	if cfg.info.TLS != "off" || cfg.certs != nil {
		t.Fatal("explicit, isolated cleartext mode unavailable")
	}
}
