package main

import (
	"context"
	"errors"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	ftp "github.com/fclairamb/ftpserverlib"
)

func TestCapacitySettings(t *testing.T) {
	var cfg config
	for _, key := range []string{"FTP_MAX_CLIENTS", "FTP_MAX_UPLOADS", "FTP_UPLOAD_WAIT", "FTP_FORWARD_WORKERS", "FTP_MIN_FREE_MB"} {
		t.Setenv(key, "")
	}
	must(t, cfg.loadCapacity())
	if cfg.maxClients != 128 || cfg.maxUploads != 16 || cfg.uploadWait != 15*time.Second || cfg.forwardWorkers != 2 || cfg.minFree != 1<<30 {
		t.Fatal("unexpected defaults")
	}
	for key, bad := range map[string]string{
		"FTP_MAX_CLIENTS": "513", "FTP_MAX_UPLOADS": "0", "FTP_UPLOAD_WAIT": "31s",
		"FTP_FORWARD_WORKERS": "9", "FTP_MIN_FREE_MB": "-1",
	} {
		t.Setenv(key, bad)
		if cfg.loadCapacity() == nil {
			t.Errorf("accepted invalid %s", key)
		}
		t.Setenv(key, "")
	}
}

func TestReceiverWaitAndDisconnect(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &service{cfg: config{uploadWait: time.Second}, receiving: make(chan struct{}, 1)}
		must(t, s.acquireUpload(t.Context()))
		ctx, cancel := context.WithCancel(t.Context())
		result := make(chan error, 1)
		go func() { result <- s.acquireUpload(ctx) }()
		synctest.Wait()
		if s.waiting.Load() != 1 || s.spoolUsed.Load() != 0 {
			t.Fatal("waiting camera should not reserve disk")
		}
		cancel()
		if err := <-result; !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		if err := s.acquireUpload(t.Context()); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(err)
		}
		go func() { result <- s.acquireUpload(t.Context()) }()
		synctest.Wait()
		<-s.receiving
		must(t, <-result)
		if len(s.receiving) != 1 || s.waiting.Load() != 0 {
			t.Fatal("slot or waiter leaked")
		}
	})
}

func TestConcurrentSpoolReservation(t *testing.T) {
	s := &service{cfg: config{maxSpool: 32, info: serverInfo{MaxBytes: 8}}}
	var writers sync.WaitGroup
	var accepted atomic.Int32
	for range 100 {
		writers.Go(func() {
			if err := s.reserveSpool(); err == nil {
				accepted.Add(1)
			} else if !errors.Is(err, ftp.ErrStorageExceeded) {
				t.Error(err)
			}
		})
	}
	writers.Wait()
	if accepted.Load() != 4 || s.spoolUsed.Load() != 32 {
		t.Fatal("overbooked spool")
	}
	for range 4 {
		s.settleSpool(1)
	}
	if s.spoolUsed.Load() != 4 || s.reserved != 0 {
		t.Fatal("did not release unused space")
	}
	s.cfg.spool = t.TempDir()
	free, err := availableBytes(s.cfg.spool)
	must(t, err)
	s.cfg.minFree = int64(free) + (1 << 30)
	if !errors.Is(s.reserveSpool(), ftp.ErrStorageExceeded) || s.spoolUsed.Load() != 4 {
		t.Fatal("disk margin was ignored")
	}
}

func TestInterruptedAndRevokedUploadsReleaseCapacity(t *testing.T) {
	s, subject := testService(t)
	s.receiving = make(chan struct{}, 1)
	_, err := s.db.Exec(`INSERT INTO ftp_account(subject,username,password_hash,project_id,project_title,public_only)
		VALUES (?,'camera','test',1,'test',false)`, subject)
	must(t, err)
	c := &camera{service: s, session: t.Context(), verified: time.Now(), subject: subject, hash: "test"}
	for _, reason := range []string{"interrupted", "oversize", "revoked", "invalid binding"} {
		h, err := c.GetHandle("/DSC.jpg", os.O_WRONLY, 0)
		if reason == "invalid binding" {
			if err == nil {
				t.Fatal("revoked camera accepted")
			}
		} else {
			must(t, err)
			_, err = h.Write([]byte("small"))
			must(t, err)
			switch reason {
			case "interrupted":
				h.(ftp.FileTransferError).TransferError(errors.New("broken connection"))
			case "oversize":
				if _, err = h.Write(make([]byte, s.cfg.info.MaxBytes)); !errors.Is(err, ftp.ErrStorageExceeded) {
					t.Fatal(err)
				}
			case "revoked":
				_, err = s.db.Exec("DELETE FROM ftp_account WHERE subject=?", subject)
				must(t, err)
			}
			if h.Close() == nil {
				t.Fatalf("%s accepted", reason)
			}
		}
		files, err := os.ReadDir(s.cfg.spool)
		must(t, err)
		if len(files) != 0 || len(s.receiving) != 0 || s.reserved != 0 || s.spoolUsed.Load() != 0 {
			t.Fatalf("%s leaked resources", reason)
		}
	}
}
