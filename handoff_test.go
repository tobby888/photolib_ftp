package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
)

// Losing a response or a worker between PUT and complete must not result
// in another large PUT. The only recovery credential is the photo ID.
func TestStoredPhotoHandoff(t *testing.T) {
	for _, scenario := range []string{"before commit", "after commit", "worker restart"} {
		t.Run(scenario, func(t *testing.T) {
			s, subject := testService(t)
			insertBacklog(t, s, subject, 1)
			ctx := t.Context()
			j, err := s.claim(ctx)
			must(t, err)
			must(t, os.WriteFile(s.spoolPath(j.ID), []byte("0123456789"), 0600))
			s.spoolUsed.Store(10)
			var puts, completions atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "POST /api/v1/ftp/projects/1/tickets":
					writeOK(w, ticket{PhotoID: 71, Status: "UPLOADING", ContentType: "image/jpeg", UploadURL: "http://" + r.Host + "/put"})
				case "PUT /put":
					n, err := io.Copy(io.Discard, r.Body)
					if n != 10 || err != nil {
						t.Error("invalid PUT")
					}
					puts.Add(1)
					w.WriteHeader(204)
				case "POST /api/v1/ftp/photos/71/complete":
					if completions.Add(1) == 1 {
						writeError(w, 503, "BUSY", "try later")
					} else {
						writeOK(w, photoState{ID: 71, Status: "AVAILABLE"})
					}
				case "GET /api/v1/ftp/photos/71":
					status := "UPLOADING"
					if scenario == "after commit" {
						status = "AVAILABLE"
					}
					writeOK(w, photoState{ID: 71, Status: status})
				default:
					t.Errorf("unexpected request %s", r.URL.Path)
					w.WriteHeader(404)
				}
			}))
			defer server.Close()
			s.cfg.baseURL = server.URL
			state, transferErr := s.transfer(ctx, &j)
			if transferErr == nil {
				t.Fatal("first completion unexpectedly succeeded")
			}
			if scenario != "worker restart" {
				must(t, s.finish(j, state, transferErr))
			}
			_, err = s.db.Exec("UPDATE ftp_upload SET next_attempt=NOW(3) WHERE id=?", j.ID)
			must(t, err)
			retry, err := s.claim(ctx)
			must(t, err)
			if retry.photoID != 71 {
				t.Fatalf("lost checkpoint: %d", retry.photoID)
			}
			state, transferErr = s.transfer(ctx, &retry)
			must(t, transferErr)
			must(t, s.finish(retry, state, nil))
			want := int32(2)
			if scenario == "after commit" {
				want = 1
			}
			if puts.Load() != 1 || completions.Load() != want || s.spoolUsed.Load() != 0 {
				t.Fatalf("PUTs=%d complete=%d bytes=%d", puts.Load(), completions.Load(), s.spoolUsed.Load())
			}
		})
	}
}
