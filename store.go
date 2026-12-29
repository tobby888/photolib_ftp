package main

import (
	"context"
	"database/sql"
	_ "embed"
	"fmt"
	"log"
	"strings"
	"time"
)

//go:embed schema.sql
var schema string

func openStore(dsn string) (*sql.DB, error) {
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(24)
	db.SetMaxIdleConns(8)
	db.SetConnMaxLifetime(3 * time.Minute)
	for _, stmt := range strings.Split(schema, ";") {
		if strings.TrimSpace(stmt) == "" {
			continue
		}
		if _, err = db.Exec(stmt); err != nil {
			db.Close()
			return nil, err
		}
	}
	return db, nil
}

type executor interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func audit(ctx context.Context, db executor, subject, ip, action, detail string, success bool) error {
	_, err := db.ExecContext(ctx, "INSERT INTO ftp_audit(subject,ip,action,detail,success) VALUES (?,?,?,?,?)",
		subject, ip, action, limit(detail, 1024), success)
	return err
}

func limit(s string, max int) string {
	r := []rune(s)
	if len(r) > max {
		return string(r[:max])
	}
	return s
}

func (s *service) logAudit(subject, ip, action, detail string, success bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return s.logAuditContext(ctx, subject, ip, action, detail, success)
}

func (s *service) logAuditContext(ctx context.Context, subject, ip, action, detail string, success bool) error {
	err := audit(ctx, s.db, subject, ip, action, detail, success)
	if err != nil {
		log.Printf("审计记录失败 (%s): %v", action, err)
	}
	return err
}

type binding struct {
	ProjectID    int64  `json:"projectId,string"`
	ProjectTitle string `json:"projectTitle"`
	PublicOnly   bool   `json:"publicPhotosOnly"`
}

type account struct {
	binding
	Username      string    `json:"username"`
	CreatedAt     time.Time `json:"createdAt"`
	Password      string    `json:"password,omitempty"`
	subject, hash string
}

func (a account) description() string {
	return fmt.Sprintf("%s · %s (#%d)", a.Username, a.ProjectTitle, a.ProjectID)
}

type queryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func loadAccount(ctx context.Context, q queryer, where string, args ...any) (account, error) {
	var a account
	err := q.QueryRowContext(ctx, `SELECT subject,username,password_hash,project_id,project_title,public_only,created_at
        FROM ftp_account WHERE `+where, args...).Scan(&a.subject, &a.Username, &a.hash, &a.ProjectID, &a.ProjectTitle, &a.PublicOnly, &a.CreatedAt)
	return a, err
}

type upload struct {
	ID                  string    `json:"id"`
	FileName            string    `json:"fileName"`
	ProjectTitle        string    `json:"projectTitle"`
	Size                int64     `json:"size"`
	Status              string    `json:"status"`
	Message             string    `json:"message"`
	CreatedAt           time.Time `json:"createdAt"`
	subject, digest, ip string
	projectID, photoID  int64
	PhotoID             int64 `json:"photoId,string,omitempty"`
	attempts            int
}

func (s *service) uploads(ctx context.Context, subject string) ([]upload, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,file_name,project_title,size,status,message,created_at,IF(status='SENT',photo_id,0)
        FROM ftp_upload WHERE subject=? ORDER BY created_at DESC,id DESC LIMIT 50`, subject)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := make([]upload, 0)
	for rows.Next() {
		var item upload
		if err := rows.Scan(&item.ID, &item.FileName, &item.ProjectTitle, &item.Size, &item.Status, &item.Message, &item.CreatedAt, &item.PhotoID); err != nil {
			return nil, err
		}
		list = append(list, item)
	}
	return list, rows.Err()
}

type auditEntry struct {
	ID        int64     `json:"id,string"`
	Action    string    `json:"action"`
	Detail    string    `json:"detail"`
	Success   bool      `json:"success"`
	IP        string    `json:"ip"`
	CreatedAt time.Time `json:"createdAt"`
}

func (s *service) audits(ctx context.Context, subject string) ([]auditEntry, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,action,detail,success,ip,created_at
        FROM ftp_audit WHERE subject=? ORDER BY id DESC LIMIT 100`, subject)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := make([]auditEntry, 0)
	for rows.Next() {
		var item auditEntry
		if err := rows.Scan(&item.ID, &item.Action, &item.Detail, &item.Success, &item.IP, &item.CreatedAt); err != nil {
			return nil, err
		}
		list = append(list, item)
	}
	return list, rows.Err()
}
