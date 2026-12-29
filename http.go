package main

import (
	"crypto/rand"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log"
	"math/big"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/go-sql-driver/mysql"
	"golang.org/x/crypto/bcrypt"
)

//go:embed all:frontend/dist
var assets embed.FS

func webIP(r *http.Request) string {
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	if net.ParseIP(host).IsLoopback() {
		if ip := net.ParseIP(r.Header.Get("X-Real-IP")); ip != nil {
			return ip.String()
		}
	}
	return host
}

func writeOK(w http.ResponseWriter, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(map[string]any{"code": "OK", "data": data})
}
func writeError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"code": code, "message": message})
}

func failure(w http.ResponseWriter, err error) {
	var api *apiError
	var sqlErr *mysql.MySQLError
	switch {
	case errors.As(err, &api):
		code := api.status
		if code < 400 || code > 499 || code == 401 {
			code = 502
		}
		writeError(w, code, "REQUEST_FAILED", api.message)
	case errors.As(err, &sqlErr) && sqlErr.Number == 1062:
		writeError(w, 409, "CONFLICT", "每人限一个账号，且 FTP 用户名不能重复")
	case errors.Is(err, sql.ErrNoRows):
		writeError(w, 404, "NOT_FOUND", "FTP 账号不存在")
	default:
		// A database or upstream error can include sensitive request data.
		log.Printf("请求处理失败 (%T)", err)
		writeError(w, 503, "UNAVAILABLE", "暂时无法处理请求，请稍后重试")
	}
}

func (s *service) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /auth/login", s.login)
	mux.HandleFunc("GET /auth/callback", s.callback)
	mux.HandleFunc("POST /auth/logout", s.logout)
	mux.HandleFunc("/api/v1/", s.api)
	files, _ := fs.Sub(assets, "frontend/dist")
	static := http.FileServerFS(files)
	mux.Handle("GET /{$}", static)
	mux.Handle("GET /assets/", static)
	// Only serve bundled static files. Missing API routes and source directories
	// are not SPA fallbacks.
	entries, _ := fs.ReadDir(files, ".")
	for _, entry := range entries {
		if !entry.IsDir() && !strings.HasPrefix(entry.Name(), ".") && entry.Name() != "index.html" {
			mux.Handle("GET /"+entry.Name(), static)
		}
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'; base-uri 'none'; object-src 'none'")
		if !strings.HasPrefix(r.URL.Path, "/assets/") {
			w.Header().Set("Cache-Control", "no-store")
		}
		if r.Method != "GET" && r.Method != "HEAD" && r.Header.Get("Origin") != s.cfg.publicURL {
			writeError(w, 403, "FORBIDDEN", "请求来源无效")
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func (s *service) api(w http.ResponseWriter, r *http.Request) {
	u, ok := s.current(r)
	if !ok {
		writeError(w, 401, "UNAUTHORIZED", "请通过 PhotolibIdp 登录")
		return
	}
	ctx := r.Context()
	var data any
	var err error
	switch r.Method + " " + strings.TrimPrefix(r.URL.Path, "/api/v1/") {
	case "GET me":
		var cert struct {
			Ready      bool   `json:"ready"`
			RootName   string `json:"rootName"`
			RootSHA256 string `json:"rootSHA256"`
		}
		if s.cfg.certs != nil {
			status := s.cfg.certs.Status()
			cert.Ready, cert.RootName, cert.RootSHA256 = status.Ready, status.RootName, status.RootSHA256
		}
		data = struct {
			user
			Server      serverInfo `json:"server"`
			Certificate any        `json:"certificate"`
			IDPURL      string     `json:"idpUrl"`
			SiteURL     string     `json:"photoLibUrl"`
		}{u, s.cfg.info, cert, s.cfg.idpURL, s.cfg.siteURL}
	case "GET certificates/status":
		if !u.Admin {
			writeError(w, 403, "FORBIDDEN", "仅管理员可查看证书状态")
			return
		}
		data = s.cfg.certs.Status()
	case "GET certificates/cacert.pem", "GET certificates/ROOT.PEM":
		if s.cfg.certs == nil {
			writeError(w, 503, "TLS_DISABLED", "当前未启用 FTPS")
			return
		}
		s.cfg.certs.Download(w, r)
		return
	case "GET projects":
		var projects []project
		projects, err = s.projects(ctx, u.ID)
		items := make([]map[string]any, 0, len(projects))
		for _, p := range projects {
			items = append(items, map[string]any{"id": strconv.FormatInt(int64(p.ID), 10), "title": p.Title, "publicPhotosOnly": p.PublicOnly})
		}
		data = items
	case "GET account":
		data, err = loadAccount(ctx, s.db, "subject=?", u.ID)
		if errors.Is(err, sql.ErrNoRows) {
			data, err = nil, nil
		}
	case "GET uploads":
		data, err = s.uploads(ctx, u.ID)
	case "GET audit":
		data, err = s.audits(ctx, u.ID)
	case "POST account", "PUT account", "DELETE account", "POST account/reset-password":
		action := map[string]string{"POST": "创建 FTP 账号", "PUT": "切换选题", "DELETE": "删除 FTP 账号"}[r.Method]
		if strings.HasSuffix(r.URL.Path, "/reset-password") {
			action = "重置 FTP 密码"
		}
		r.Body = http.MaxBytesReader(w, r.Body, 2048)
		data, err = s.changeAccount(r, u, action)
		if err != nil {
			s.logAudit(u.ID, webIP(r), action, "操作未完成", false)
		}
	default:
		writeError(w, 404, "NOT_FOUND", "接口不存在")
		return
	}
	if err != nil {
		failure(w, err)
		return
	}
	writeOK(w, data)
}

var usernamePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{2,31}$`)

func password() string {
	const alphabet = "23456789abcdefghjkmnpqrstuvwxyz"
	var p [10]byte
	for i := range p {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(alphabet))))
		if err != nil {
			panic("crypto/rand unavailable")
		}
		p[i] = alphabet[n.Int64()]
	}
	return string(p[:])
}

func (s *service) changeAccount(r *http.Request, u user, action string) (any, error) {
	ctx := r.Context()
	create := r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/account")
	var name, plain, hash string
	var selected *project
	if create || r.Method == "PUT" {
		var in struct {
			Username  string `json:"username"`
			ProjectID string `json:"projectId"`
		}
		d := json.NewDecoder(r.Body)
		d.DisallowUnknownFields()
		if d.Decode(&in) != nil || d.Decode(new(any)) != io.EOF {
			return nil, &apiError{400, "请求格式无效"}
		}
		if create && !usernamePattern.MatchString(in.Username) {
			return nil, &apiError{400, "用户名须为 3~32 位字母、数字、下划线或短横线，以字母或数字开头"}
		}
		name = strings.ToLower(in.Username)
		projects, err := s.projects(ctx, u.ID)
		if err != nil {
			return nil, err
		}
		for _, p := range projects {
			if p.ID > 0 && strconv.FormatInt(int64(p.ID), 10) == in.ProjectID {
				selected = &p
				break
			}
		}
		if selected == nil {
			return nil, &apiError{400, "请选择正在进行且可上传的选题"}
		}
	}
	if r.Method == "POST" {
		plain = password()
		b, err := bcrypt.GenerateFromPassword([]byte(plain), bcrypt.DefaultCost)
		if err != nil {
			return nil, err
		}
		hash = string(b)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var before account
	if !create {
		before, err = loadAccount(ctx, tx, "subject=? FOR UPDATE", u.ID)
		if err != nil {
			return nil, err
		}
	}
	switch {
	case create:
		_, err = tx.ExecContext(ctx, `INSERT INTO ftp_account(subject,username,password_hash,project_id,project_title,public_only)
            VALUES(?,?,?,?,?,?)`, u.ID, name, hash, selected.ID, selected.Title, selected.PublicOnly)
	case r.Method == "PUT":
		_, err = tx.ExecContext(ctx, "UPDATE ftp_account SET project_id=?,project_title=?,public_only=? WHERE subject=?", selected.ID, selected.Title, selected.PublicOnly, u.ID)
	case r.Method == "POST":
		_, err = tx.ExecContext(ctx, "UPDATE ftp_account SET password_hash=? WHERE subject=?", hash, u.ID)
	case r.Method == "DELETE":
		_, err = tx.ExecContext(ctx, "DELETE FROM ftp_account WHERE subject=?", u.ID)
	}
	if err != nil {
		return nil, err
	}
	var result any
	detail := before.description()
	if r.Method != "DELETE" {
		a, err := loadAccount(ctx, tx, "subject=?", u.ID)
		if err != nil {
			return nil, err
		}
		a.Password = plain
		result = a
		detail = a.description()
		if r.Method == "PUT" {
			detail = before.description() + " → " + detail
		}
	}
	if err = audit(ctx, tx, u.ID, webIP(r), action, detail, true); err != nil {
		return nil, err
	}
	return result, tx.Commit()
}
