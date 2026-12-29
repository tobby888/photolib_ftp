package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	client "github.com/jlaffaye/ftp"
	"golang.org/x/crypto/bcrypt"
)

// All cameras share one public IP and send the same file names. The upstream
// is initially stopped; only the durable FTP queue can absorb this burst.
func TestCameraBurst(t *testing.T) {
	s, subject := testService(t)
	cameras, size, cost := 48, 128<<10, bcrypt.MinCost
	if os.Getenv("FTP_TEST_BURST") == "large" {
		cameras, size, cost = 100, 4<<20, bcrypt.DefaultCost
	}
	const shots = 2
	s.cfg.info.MaxBytes = int64(size)
	s.cfg.maxSpool = int64(cameras * shots * size)
	s.cfg.minFree = 1 << 20
	s.cfg.maxUploads = 16
	s.cfg.lastPort = s.cfg.firstPort + 49 // same width as the production default
	password := randomToken()
	hash, err := bcrypt.GenerateFromPassword([]byte(password), cost)
	must(t, err)
	base, err := strconv.ParseInt(subject, 10, 64)
	must(t, err)
	owner := func(i int) string { return strconv.FormatInt(base+int64(i), 10) }
	login := func(i int) string { return fmt.Sprintf("camera_%03d", i) }
	// testService only knows the first subject. Delete just this run's other IDs.
	t.Cleanup(func() {
		ids := make([]any, cameras-1)
		for i := range ids {
			ids[i] = owner(i + 1)
		}
		markers := strings.Repeat("?,", len(ids)-1) + "?"
		for _, table := range []string{"ftp_account", "ftp_upload", "ftp_audit"} {
			if _, err := s.db.Exec("DELETE FROM "+table+" WHERE subject IN ("+markers+")", ids...); err != nil {
				t.Error(err)
			}
		}
	})
	for i := range cameras {
		_, err := s.db.Exec(`INSERT INTO ftp_account(subject,username,password_hash,project_id,project_title,public_only)
			VALUES (?,?,?,1,'event',false)`, owner(i), login(i), hash)
		must(t, err)
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/api/v1/oauth/users/"):
			writeOK(w, map[string]any{"id": strings.TrimPrefix(r.URL.Path, "/api/v1/oauth/users/"), "enabled": true})
		case r.URL.Path == "/api/v1/ftp/projects/1/tickets":
			var input struct {
				FileName, SHA256 string
				Size             int
			}
			if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
				t.Error(err)
				w.WriteHeader(400)
				return
			}
			// All photos have different digests. Carry that value across the mock
			// ticket boundary and verify the forwarded stream against it.
			writeOK(w, ticket{PhotoID: 41, Status: "UPLOADING", ContentType: "image/jpeg",
				UploadURL: "http://" + r.Host + "/put/" + r.Header.Get("X-PhotoLib-Subject") + "/" + input.FileName + "/" + input.SHA256})
		case r.Method == "PUT" && strings.HasPrefix(r.URL.Path, "/put/"):
			parts := strings.Split(r.URL.Path, "/")
			digest := sha256.New()
			prefix := []byte(parts[2] + "/" + parts[3])
			got := make([]byte, len(prefix))
			reader := io.TeeReader(r.Body, digest)
			_, err := io.ReadFull(reader, got)
			n, copyErr := io.Copy(io.Discard, reader)
			if err != nil || copyErr != nil || !bytes.Equal(prefix, got) || n+int64(len(got)) != int64(size) || hex.EncodeToString(digest.Sum(nil)) != parts[4] {
				t.Error("damaged or misrouted photo")
			}
			w.WriteHeader(http.StatusNoContent)
		case r.URL.Path == "/api/v1/ftp/photos/41/complete":
			writeOK(w, photoState{ID: 41, Status: "AVAILABLE"})
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer upstream.Close()
	s.cfg.idpURL, s.cfg.baseURL = upstream.URL, upstream.URL
	const host = "camera.example.com"
	manager, roots, _ := makeTestCert(t, host)
	s.cfg.certs = manager
	srv := s.cameraServer()
	must(t, srv.Listen())
	defer srv.Stop()
	go srv.Serve()

	var connected, done sync.WaitGroup
	connected.Add(cameras)
	start := make(chan struct{})
	begin := time.Now()
	for i := range cameras {
		done.Go(func() {
			conn, err := client.Dial(srv.Addr(), client.DialWithTimeout(10*time.Second),
				client.DialWithExplicitTLS(&tls.Config{RootCAs: roots, ServerName: host, MinVersion: tls.VersionTLS12}),
				client.DialWithDisabledEPSV(i%2 == 0))
			if err == nil {
				defer conn.Quit()
				err = conn.Login(login(i), password)
			}
			connected.Done()
			if err != nil {
				t.Errorf("login %d: %v", i, err)
				return
			}
			<-start
			body := make([]byte, size)
			for shot := range shots {
				file := fmt.Sprintf("DSC%04d.JPG", shot)
				copy(body, owner(i)+"/"+file)
				if err := conn.Stor(file, bytes.NewReader(body)); err != nil {
					t.Errorf("camera %d %s: %v", i, file, err)
					return
				}
			}
		})
	}
	connected.Wait()
	ready := time.Now()
	close(start)
	done.Wait()
	t.Logf("logins=%d (%v), FTPS uploads=%d (%d MiB in %v)", cameras, ready.Sub(begin), cameras*shots, s.cfg.maxSpool>>20, time.Since(ready))
	if t.Failed() {
		return
	}
	var queued, owners, unique int
	must(t, s.db.QueryRow("SELECT COUNT(*),COUNT(DISTINCT subject),COUNT(DISTINCT sha256) FROM ftp_upload WHERE status='QUEUED'").
		Scan(&queued, &owners, &unique))
	if queued != cameras*shots || owners != cameras || unique != queued || len(s.receiving) != 0 || s.spoolUsed.Load() != s.cfg.maxSpool {
		t.Fatalf("queued=%d owners=%d unique=%d spool=%d", queued, owners, unique, s.spoolUsed.Load())
	}
	// Simulate a process restart. Recover the on-disk budget, then drain the
	// queue with the normal workers and verify every transfer.
	restarted := &service{cfg: s.cfg, db: s.db}
	must(t, restarted.sweep(true))
	if restarted.spoolUsed.Load() != s.cfg.maxSpool {
		t.Fatal("lost spool accounting on restart")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	var workers sync.WaitGroup
	defer func() { cancel(); workers.Wait() }()
	for range s.cfg.forwardWorkers {
		workers.Go(func() { restarted.runWorker(ctx) })
	}
	for restarted.spoolUsed.Load() != 0 && ctx.Err() == nil && !t.Failed() {
		time.Sleep(20 * time.Millisecond)
	}
	var sent int
	must(t, s.db.QueryRow("SELECT COUNT(*) FROM ftp_upload WHERE status='SENT'").Scan(&sent))
	if sent != queued || restarted.spoolUsed.Load() != 0 {
		t.Fatalf("sent=%d/%d spool=%d", sent, queued, restarted.spoolUsed.Load())
	}
	t.Logf("%d/%d transferred after restart", sent, queued)
}
