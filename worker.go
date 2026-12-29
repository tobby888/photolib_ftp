package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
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
	dir, err := os.Open(s.cfg.spool)
	if err != nil {
		return err
	}
	defer dir.Close()
	// The spool can contain an entire event after an upstream outage.
	// Avoid loading and sorting every filename, or one SQL query per file.
	for {
		entries, err := dir.ReadDir(256)
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		if len(entries) == 0 {
			return nil
		}
		if err := s.sweepBatch(entries, startup); err != nil {
			return err
		}
	}
}

func (s *service) sweepBatch(entries []os.DirEntry, startup bool) error {
	old := make(map[string]int64)
	var ids []any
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
		old[id] = info.Size()
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	sqlIDs := strings.Repeat("?,", len(ids)-1) + "?"
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM ftp_upload WHERE id IN (`+sqlIDs+`)
		AND NOT (status='SENT' OR (status='FAILED' AND updated_at<NOW()-INTERVAL 1 DAY))`, ids...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return err
		}
		delete(old, id)
	}
	// A partial result must never be interpreted as missing rows.
	if err := rows.Err(); err != nil {
		return err
	}
	for id, size := range old {
		s.removeSpool(id, size)
	}
	return nil
}

func (s *service) runWorker(ctx context.Context) {
	var backoff time.Duration
	for ctx.Err() == nil {
		job, err := s.claim(ctx)
		if err == nil {
			state, transferErr := s.transfer(ctx, &job)
			if err = s.finish(job, state, transferErr); err != nil {
				log.Printf("更新转发记录失败 %s (%T)", job.ID, err)
			} else {
				err = transferErr
			}
		} else if !errors.Is(err, sql.ErrNoRows) && ctx.Err() == nil {
			log.Printf("读取上传队列失败: %v", err)
		}
		// Per-job retry times alone don't slow down a worker with thousands
		// of new photos waiting behind a temporarily unavailable upstream.
		pause := time.Second
		if errors.Is(err, sql.ErrNoRows) {
			backoff = 0
		} else {
			backoff = workerBackoff(backoff, err)
			if backoff == 0 {
				continue
			}
			pause = backoff
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(pause):
		}
	}
}

func permanentRejection(err error) bool {
	var upstream *apiError
	return errors.As(err, &upstream) && upstream.status >= 400 && upstream.status < 500 &&
		upstream.status != 401 && upstream.status != 408 && upstream.status != 429
}

func workerBackoff(previous time.Duration, err error) time.Duration {
	if err == nil || permanentRejection(err) {
		return 0
	}
	return min(max(time.Second, 2*previous), 15*time.Second)
}

// One equality lookup per status keeps the (status, next_attempt, id) index
// ordered. A single IN (...) followed by a filesort can lock the entire backlog
// before LIMIT 1, leaving nothing for concurrent workers using SKIP LOCKED.
// The digest check always includes all pending rows, even those not due yet.
const claimColumns = `id,subject,project_id,file_name,size,sha256,ip,photo_id,attempts,created_at`
const claimByStatus = `(SELECT ` + claimColumns + `,next_attempt
        FROM ftp_upload AS job FORCE INDEX (ix_queue)
        WHERE job.status=? AND job.next_attempt<=NOW(3)
          AND (job.status='SENDING' OR (job.status='RETRY' AND job.photo_id>0)
               OR NOT EXISTS (SELECT 1 FROM saturated))
          AND NOT EXISTS (
            SELECT 1 FROM ftp_upload AS prior
            WHERE prior.sha256=job.sha256 AND prior.status IN ('QUEUED','RETRY','SENDING')
              AND (prior.status<>'SENDING',prior.created_at,prior.id)
                  < (job.status<>'SENDING',job.created_at,job.id)
          )
        ORDER BY next_attempt,id LIMIT 1 FOR UPDATE OF job SKIP LOCKED)`

// A soft limit protects PhotoLib's shared processing queue. Don't take a
// global lock to count jobs. Concurrent claims can go slightly over the limit.
// Always allow polling and expired leases so recovery can drain the queue.
const sendingHighWater = 128
const claimSQL = `WITH saturated AS (
            SELECT 1 FROM ftp_upload WHERE status='SENDING' LIMIT ?,1
        )
        SELECT ` + claimColumns + ` FROM (
            ` + claimByStatus + ` UNION ALL ` + claimByStatus + ` UNION ALL ` + claimByStatus + `
        ) AS candidates ORDER BY next_attempt,id LIMIT 1`

func nextUpload(ctx context.Context, tx *sql.Tx) (upload, error) {
	var j upload
	err := tx.QueryRowContext(ctx, claimSQL, sendingHighWater-1, "QUEUED", "RETRY", "SENDING").
		Scan(&j.ID, &j.subject, &j.projectID, &j.FileName, &j.Size, &j.digest, &j.ip, &j.photoID, &j.attempts, &j.CreatedAt)
	return j, err
}

// A lease exceeds ticket + PUT + complete timeouts. A killed process leaves
// the row eligible for another attempt, with no network calls inside the lock.
func (s *service) claim(ctx context.Context) (upload, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return upload{}, err
	}
	defer tx.Rollback()
	j, err := nextUpload(ctx, tx)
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
		case state.Status == "PROCESSING":
			age := time.Since(j.CreatedAt)
			if age >= 24*time.Hour {
				return "FAILED", "主站处理超时，请核查入库结果", 0
			}
			// First poll promptly even if the source waited in the local queue.
			delay = 5
			if j.photoID > 0 && age >= 5*time.Minute {
				delay = 30
			} else if j.photoID > 0 && age >= time.Minute {
				delay = 15
			}
			return "SENDING", "主站正在处理", delay
		default:
			err = errors.New("主站未确认处理结果")
		}
	}
	if permanentRejection(err) || j.attempts >= 11 {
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
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Never overwrite a successful PUT checkpoint with the pre-transfer
	// value of photo_id if completion failed or its response was lost.
	_, err = tx.ExecContext(ctx, `UPDATE ftp_upload SET status=?,message=?,attempts=?,photo_id=IF(photo_id=0,?,photo_id),next_attempt=NOW(3)+INTERVAL ? SECOND WHERE id=?`,
		status, limit(message, 512), j.attempts, j.photoID, delay, j.ID)
	if err != nil {
		return err
	}
	if status != "SENDING" {
		detail := fmt.Sprintf("%s · #%d · %s · %s", j.FileName, j.projectID, j.ID, message)
		if err = audit(ctx, tx, j.subject, j.ip, "主站入库", detail, status == "SENT"); err != nil {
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
