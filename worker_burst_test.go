package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"
)

func TestWorkerBackoff(t *testing.T) {
	var delay time.Duration
	for _, want := range []time.Duration{1, 2, 4, 8, 15, 15} {
		delay = workerBackoff(delay, &apiError{429, "busy"})
		if delay != want*time.Second {
			t.Fatalf("unexpected worker pause %s", delay)
		}
	}
	for _, err := range []error{nil, &apiError{403, "not allowed"}, &apiError{409, "duplicate"}} {
		if workerBackoff(delay, err) != 0 {
			t.Fatalf("worker stalled after %v", err)
		}
	}
	for _, err := range []error{errors.New("offline"), &apiError{503, "busy"}} {
		if workerBackoff(0, err) != time.Second {
			t.Fatalf("worker did not pause after %v", err)
		}
	}
}

func TestProcessingPollIntervals(t *testing.T) {
	for _, tc := range []struct {
		age     time.Duration
		photoID int64
		status  string
		delay   int
	}{
		{10 * time.Minute, 0, "SENDING", 5}, // first response after a local backlog
		{10 * time.Second, 1, "SENDING", 5},
		{time.Minute, 1, "SENDING", 15},
		{5 * time.Minute, 1, "SENDING", 30},
		{24 * time.Hour, 1, "FAILED", 0},
	} {
		j := upload{CreatedAt: time.Now().Add(-tc.age), photoID: tc.photoID}
		status, _, delay := result(j, photoState{ID: 1, Status: "PROCESSING"}, nil)
		if status != tc.status || delay != tc.delay {
			t.Errorf("age=%s photo=%d: got %s in %ds", tc.age, tc.photoID, status, delay)
		}
	}
}

func insertBacklog(t *testing.T, s *service, subject string, count int) {
	t.Helper()
	_, err := s.db.Exec(`INSERT INTO ftp_upload(id,subject,username,project_id,project_title,file_name,size,sha256,ip)
        WITH RECURSIVE seq(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM seq WHERE n<?)
        SELECT LPAD(n,32,'0'),?,'sample',1,'校园','DSC0001.JPG',10,LPAD(n,64,'0'),'127.0.0.1' FROM seq`, count, subject)
	must(t, err)
}

func TestWorkerCanClaimWhileAnotherHoldsQueueHead(t *testing.T) {
	s, subject := testService(t)
	insertBacklog(t, s, subject, 256)
	// Keep the first two rows identical. A concurrent worker must skip the
	// locked row AND its duplicate without skipping unrelated photos.
	_, err := s.db.Exec("UPDATE ftp_upload SET sha256=LPAD(1,64,'0') WHERE id=LPAD(2,32,'0')")
	must(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	must(t, err)
	defer tx.Rollback()
	first, err := nextUpload(ctx, tx)
	must(t, err)
	second, err := s.claim(ctx)
	must(t, err)
	if first.ID != fmt.Sprintf("%032d", 1) || second.ID != fmt.Sprintf("%032d", 3) {
		t.Fatalf("unexpected concurrent claims %s and %s", first.ID, second.ID)
	}
}

func TestWorkerDrainsWhenPhotoLibIsSaturated(t *testing.T) {
	s, subject := testService(t)
	insertBacklog(t, s, subject, sendingHighWater+3)
	ctx := t.Context()
	_, err := s.db.Exec(`UPDATE ftp_upload SET status='SENDING',next_attempt=NOW(3)+INTERVAL 6 MINUTE
        WHERE id>LPAD(3,32,'0')`)
	must(t, err)
	_, err = s.db.Exec("UPDATE ftp_upload SET status='RETRY' WHERE id IN (LPAD(1,32,'0'),LPAD(2,32,'0'))")
	must(t, err)
	if _, err := s.claim(ctx); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected new tickets to pause: %v", err)
	}
	// A poll retry and an expired lease (even without a photo ID) must pass.
	_, err = s.db.Exec("UPDATE ftp_upload SET photo_id=100 WHERE id=LPAD(2,32,'0')")
	must(t, err)
	_, err = s.db.Exec("UPDATE ftp_upload SET next_attempt=NOW(3)-INTERVAL 1 MINUTE WHERE id=LPAD(4,32,'0')")
	must(t, err)
	expired, err := s.claim(ctx)
	must(t, err)
	poll, err := s.claim(ctx)
	must(t, err)
	if expired.ID != fmt.Sprintf("%032d", 4) || poll.photoID != 100 {
		t.Fatalf("failed to drain pending jobs %s and %s", expired.ID, poll.ID)
	}
	must(t, s.finish(expired, photoState{ID: 99, Status: "AVAILABLE"}, nil))
	must(t, s.finish(poll, photoState{ID: 100, Status: "AVAILABLE"}, nil))
	resumed, err := s.claim(ctx)
	must(t, err)
	if resumed.ID != fmt.Sprintf("%032d", 1) {
		t.Fatalf("expected earliest retry on resumption, got %s", resumed.ID)
	}
}

func TestSweepRetainsBacklogAndRecentFailures(t *testing.T) {
	s, subject := testService(t)
	insertBacklog(t, s, subject, 300)
	_, err := s.db.Exec(`UPDATE ftp_upload SET status=CASE
		WHEN id=LPAD(1,32,'0') THEN 'SENT'
		WHEN id IN (LPAD(2,32,'0'),LPAD(3,32,'0')) THEN 'FAILED'
		WHEN id=LPAD(4,32,'0') THEN 'SENDING'
		WHEN id=LPAD(5,32,'0') THEN 'RETRY'
		ELSE status END, updated_at=IF(id=LPAD(2,32,'0'),NOW()-INTERVAL 2 DAY,NOW())
		WHERE subject=?`, subject)
	must(t, err)
	old := time.Now().Add(-48 * time.Hour)
	for i := 1; i <= 302; i++ {
		name := s.spoolPath(fmt.Sprintf("%032d", i))
		must(t, os.WriteFile(name, []byte("0123456789"), 0600))
		if i != 302 {
			must(t, os.Chtimes(name, old, old))
		}
	}
	must(t, s.sweep(true))
	must(t, s.sweep(false))
	if s.spoolUsed.Load() != 2990 {
		t.Fatalf("unexpected retained bytes %d", s.spoolUsed.Load())
	}
	for i := 1; i <= 302; i++ {
		_, err := os.Stat(s.spoolPath(fmt.Sprintf("%032d", i)))
		if i == 1 || i == 2 || i == 301 {
			if !os.IsNotExist(err) {
				t.Fatalf("expected removal of %d", i)
			}
		} else {
			must(t, err)
		}
	}
}
