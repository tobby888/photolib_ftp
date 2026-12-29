package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"os"
	"regexp"
	"strings"
	"time"
)

var spoolName = regexp.MustCompile(`^[0-9a-f]{32}\.upload$`)

func (s *service) removeSpool(id string, size int64) {
	if !spoolName.MatchString(id + ".upload") {
		return
	}
	err := os.Remove(s.spoolPath(id))
	if err == nil {
		s.spoolUsed.Add(-size)
	} else if !os.IsNotExist(err) {
		log.Printf("清理上传文件失败 %s", id)
	}
}

// Only touch files created by this service. A crashed upload or an ambiguous
// MySQL commit can leave an orphan. Never remove queued / processing sources.
func (s *service) sweep(startup bool) error {
	entries, err := os.ReadDir(s.cfg.spool)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !spoolName.MatchString(entry.Name()) || !entry.Type().IsRegular() {
			continue
		}
		info, err := entry.Info()
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		if startup {
			s.spoolUsed.Add(info.Size())
		}
		if time.Since(info.ModTime()) < 24*time.Hour {
			continue
		}
		id := strings.TrimSuffix(entry.Name(), ".upload")
		var finished bool
		err = s.db.QueryRow(`SELECT status='SENT' OR (status='FAILED' AND updated_at<NOW()-INTERVAL 1 DAY)
            FROM ftp_upload WHERE id=?`, id).Scan(&finished)
		if errors.Is(err, sql.ErrNoRows) || err == nil && finished {
			s.removeSpool(id, info.Size())
		} else if err != nil {
			return err
		}
	}
	return nil
}

func (s *service) runWorker(ctx context.Context) {
	for ctx.Err() == nil {
		job, err := s.claim(ctx)
		if err == nil {
			state, transferErr := s.transfer(ctx, &job)
			if err := s.finish(job, state, transferErr); err != nil {
				log.Printf("更新转发记录失败 %s (%T)", job.ID, err)
			}
			continue
		}
		if !errors.Is(err, sql.ErrNoRows) && ctx.Err() == nil {
			log.Printf("读取上传队列失败: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}

// A lease exceeds ticket + PUT + complete timeouts. A killed process leaves
// the row eligible for another attempt, with no network calls inside the lock.
func (s *service) claim(ctx context.Context) (upload, error) {
	var j upload
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return j, err
	}
	defer tx.Rollback()
	// PhotoLib deduplicates globally by source digest. Only one row per SHA
	// may issue a ticket, even across workers and after a restart. A transfer in
	// progress has priority over new arrivals, including same-millisecond ties.
	err = tx.QueryRowContext(ctx, `SELECT id,subject,project_id,file_name,size,sha256,ip,photo_id,attempts,created_at
        FROM ftp_upload AS job
        WHERE job.status IN ('QUEUED','RETRY','SENDING') AND job.next_attempt<=NOW(3)
          AND NOT EXISTS (
            SELECT 1 FROM ftp_upload AS prior
            WHERE prior.sha256=job.sha256 AND prior.status IN ('QUEUED','RETRY','SENDING')
              AND (prior.status<>'SENDING',prior.created_at,prior.id)
                  < (job.status<>'SENDING',job.created_at,job.id)
          )
        ORDER BY next_attempt,id LIMIT 1 FOR UPDATE OF job SKIP LOCKED`).
		Scan(&j.ID, &j.subject, &j.projectID, &j.FileName, &j.Size, &j.digest, &j.ip, &j.photoID, &j.attempts, &j.CreatedAt)
	if err != nil {
		return j, err
	}
	_, err = tx.ExecContext(ctx, `UPDATE ftp_upload SET status='SENDING',next_attempt=NOW(3)+INTERVAL 6 MINUTE,
        message=IF(photo_id>0,'主站正在处理','正在传输至主站') WHERE id=?`, j.ID)
	if err != nil {
		return j, err
	}
	return j, tx.Commit()
}

func result(j upload, state photoState, err error) (status, msg string, delay int) {
	if err == nil {
		switch {
		case state.ID <= 0 || (j.photoID > 0 && int64(state.ID) != j.photoID):
			err = errors.New("无法确认主站图片编号")
		case state.FailureReason != "":
			return "FAILED", "主站处理失败，请检查图片格式或联系管理员", 0
		case state.Status == "AVAILABLE" || state.Status == "ARCHIVED":
			return "SENT", fmt.Sprintf("已入库 · #%d", state.ID), 0
		case state.Status == "PROCESSING" && time.Since(j.CreatedAt) < 24*time.Hour:
			return "SENDING", "主站正在处理", 5
		case state.Status == "PROCESSING":
			return "FAILED", "主站处理超时，请核查入库结果", 0
		default:
			err = errors.New("主站未确认处理结果")
		}
	}
	var upstream *apiError
	permanent := errors.As(err, &upstream) && upstream.status >= 400 && upstream.status < 500 &&
		upstream.status != 401 && upstream.status != 408 && upstream.status != 429
	if permanent || j.attempts >= 11 {
		return "FAILED", err.Error(), 0
	}
	return "RETRY", err.Error(), min(5<<j.attempts, 900)
}

func (s *service) finish(j upload, state photoState, transferErr error) error {
	status, message, delay := result(j, state, transferErr)
	if status == "RETRY" {
		j.attempts++
	} else if state.ID > 0 {
		j.photoID = int64(state.ID)
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.Exec(`UPDATE ftp_upload SET status=?,message=?,attempts=?,photo_id=?,next_attempt=NOW(3)+INTERVAL ? SECOND WHERE id=?`,
		status, limit(message, 512), j.attempts, j.photoID, delay, j.ID)
	if err != nil {
		return err
	}
	if status != "SENDING" {
		detail := fmt.Sprintf("%s · #%d · %s · %s", j.FileName, j.projectID, j.ID, message)
		if err = audit(context.Background(), tx, j.subject, j.ip, "主站入库", detail, status == "SENT"); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if status == "SENT" {
		s.removeSpool(j.ID, j.Size)
	}
	return nil
}
