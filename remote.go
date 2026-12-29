package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"time"

	"github.com/bep/imagemeta"
)

type apiError struct {
	status  int
	message string
}

func (e *apiError) Error() string { return e.message }

var noRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
var apiClient = &http.Client{Timeout: 15 * time.Second, CheckRedirect: noRedirect}
var putClient = &http.Client{Timeout: 4 * time.Minute, CheckRedirect: noRedirect}

func request(ctx context.Context, method, target string, headers map[string]string, input, output any) error {
	var reader io.Reader
	if input != nil {
		buf, err := json.Marshal(input)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(buf)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, reader)
	if err != nil {
		return errors.New("服务地址无效")
	}
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	if input != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := apiClient.Do(req)
	if err != nil {
		return errors.New("暂时无法连接服务")
	}
	defer res.Body.Close()
	var env struct {
		Code    string          `json:"code"`
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(&env); err != nil {
		return errors.New("服务返回的内容无法解析")
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 || env.Code != "OK" {
		msg := "服务拒绝请求"
		if env.Message != "" && res.StatusCode >= 400 && res.StatusCode < 500 {
			msg = limit(env.Message, 240)
		}
		return &apiError{res.StatusCode, msg}
	}
	if output != nil && (len(env.Data) == 0 || bytes.Equal(env.Data, []byte("null")) || json.Unmarshal(env.Data, output) != nil) {
		return errors.New("服务响应数据无效")
	}
	return nil
}

func (s *service) idp(ctx context.Context, path string, input, output any) error {
	method := http.MethodGet
	if input != nil {
		method = http.MethodPost
	}
	return request(ctx, method, s.cfg.idpURL+"/api/v1/oauth"+path,
		map[string]string{"X-Idp-Client-Id": s.cfg.clientID, "X-Idp-Client-Secret": s.cfg.clientSecret}, input, output)
}

func (s *service) photoLib(ctx context.Context, subject, method, path string, input, output any) error {
	return request(ctx, method, s.cfg.baseURL+"/api/v1/ftp"+path,
		map[string]string{"X-PhotoLib-FTP-Token": s.cfg.token, "X-PhotoLib-Subject": subject}, input, output)
}

// PhotoLib returns Long IDs either as JSON numbers or as decimal strings
// when they exceed JavaScript's safe integer range. Never pass through float64.
type mainID int64

func (id *mainID) UnmarshalJSON(data []byte) error {
	var value json.Number
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	n, err := value.Int64()
	if err != nil || n <= 0 {
		return errors.New("主站返回的编号无效")
	}
	*id = mainID(n)
	return nil
}

type project struct {
	ID         mainID `json:"id"`
	Title      string `json:"title"`
	PublicOnly bool   `json:"publicPhotosOnly"`
}

func (s *service) projects(ctx context.Context, subject string) ([]project, error) {
	var items []project
	err := s.photoLib(ctx, subject, http.MethodGet, "/projects", nil, &items)
	return items, err
}

// JPEG and PNG EXIF without a zone use PhotoLib's local time. For RAW,
// PhotoLib reads the capture metadata on the server. If no valid timestamp
// is found it keeps the receipt time recorded when issuing the ticket.
func captureTime(f *os.File) string {
	var header [16]byte
	if _, err := f.ReadAt(header[:], 0); err != nil {
		return ""
	}
	var format imagemeta.ImageFormat
	switch http.DetectContentType(header[:]) {
	case "image/jpeg":
		format = imagemeta.JPEG
	case "image/png":
		format = imagemeta.PNG
	default:
		return ""
	}
	zone := time.FixedZone("CST", 8*60*60)
	dates := map[string]string{}
	_, _ = imagemeta.Decode(imagemeta.Options{
		R: io.NewSectionReader(f, 0, 4<<20), Sources: imagemeta.EXIF, ImageFormat: format,
		LimitNumTags: 512, LimitTagSize: 128, Timeout: time.Second,
		ShouldHandleTag: func(tag imagemeta.TagInfo) bool {
			switch tag.Tag {
			case "DateTimeOriginal", "CreateDate", "OffsetTimeOriginal", "OffsetTimeDigitized":
				return true
			}
			return false
		},
		HandleTag: func(tag imagemeta.TagInfo) error {
			if v, ok := tag.Value.(string); ok {
				dates[tag.Tag] = v
			}
			return nil
		},
	})
	for _, pair := range [][2]string{{"DateTimeOriginal", "OffsetTimeOriginal"}, {"CreateDate", "OffsetTimeDigitized"}} {
		layout, raw := "2006:01:02 15:04:05", dates[pair[0]]
		if offset := dates[pair[1]]; offset != "" {
			layout += "-07:00"
			raw += offset
		}
		if t, err := time.ParseInLocation(layout, raw, zone); err == nil && t.Year() >= 1970 && !t.After(time.Now()) {
			return t.In(zone).Format("2006-01-02T15:04:05")
		}
	}
	return ""
}

type ticket struct {
	PhotoID     mainID `json:"photoId"`
	Status      string `json:"status"`
	UploadURL   string `json:"uploadUrl"`
	ContentType string `json:"contentType"`
}

type photoState struct {
	ID            mainID `json:"id"`
	Status        string `json:"status"`
	FailureReason string `json:"failureReason"`
}

// The signed URL is a credential. Use a fresh request with no service headers,
// no redirects, and never persist the URL or return net/http's URL-bearing errors.
func putSource(ctx context.Context, t ticket, f *os.File, size int64) error {
	u, err := url.Parse(t.UploadURL)
	if err != nil || u.User != nil || u.Hostname() == "" || t.ContentType == "" ||
		(u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "localhost" || net.ParseIP(u.Hostname()).IsLoopback()))) {
		return errors.New("存储上传地址或类型无效")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, t.UploadURL, io.NewSectionReader(f, 0, size))
	if err != nil {
		return errors.New("存储请求无效")
	}
	req.Header.Set("Content-Type", t.ContentType)
	req.ContentLength = size
	res, err := putClient.Do(req)
	if err != nil {
		return errors.New("存储上传中断")
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return fmt.Errorf("存储上传失败（HTTP %d）", res.StatusCode)
	}
	return nil
}

func (s *service) transfer(ctx context.Context, j *upload) (photoState, error) {
	var state photoState
	if j.photoID > 0 {
		err := s.photoLib(ctx, j.subject, http.MethodGet, fmt.Sprintf("/photos/%d", j.photoID), nil, &state)
		// A previous worker may have stopped after PUT but before the
		// completion request, or the response may have been lost.
		if err == nil && int64(state.ID) == j.photoID && state.Status == "UPLOADING" && state.FailureReason == "" {
			return s.completeStored(ctx, j.subject, state.ID)
		}
		return state, err
	}
	f, err := os.Open(s.spoolPath(j.ID))
	if err != nil {
		return state, errors.New("找不到接收文件")
	}
	defer f.Close()
	input := struct {
		FileName string `json:"fileName"`
		Size     int64  `json:"size"`
		SHA      string `json:"sha256"`
		TakenAt  string `json:"takenAt,omitempty"`
	}{j.FileName, j.Size, j.digest, captureTime(f)}
	var t ticket
	if err := s.photoLib(ctx, j.subject, http.MethodPost, fmt.Sprintf("/projects/%d/tickets", j.projectID), input, &t); err != nil {
		return state, err
	}
	if t.PhotoID <= 0 {
		return state, errors.New("主站未返回图片编号")
	}
	if t.Status != "UPLOADING" {
		return photoState{ID: t.PhotoID, Status: t.Status}, nil
	}
	if err := putSource(ctx, t, f, j.Size); err != nil {
		return state, err
	}
	// Record the successful PUT before notifying PhotoLib. A restart can
	// now resume with the photo ID alone, without saving a signed URL.
	// Allow an in-progress shutdown to persist the checkpoint as well.
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	res, err := s.db.ExecContext(saveCtx, `UPDATE ftp_upload SET photo_id=?,message='已上传，等待主站确认'
		WHERE id=? AND status='SENDING' AND photo_id=0`, t.PhotoID, j.ID)
	if err != nil {
		return state, errors.New("记录存储上传结果失败")
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return state, errors.New("无法确认存储上传记录")
	}
	return s.completeStored(ctx, j.subject, t.PhotoID)
}

func (s *service) completeStored(ctx context.Context, subject string, id mainID) (photoState, error) {
	var state photoState
	err := s.photoLib(ctx, subject, http.MethodPost, fmt.Sprintf("/photos/%d/complete", id), nil, &state)
	if err == nil && state.ID != id {
		return photoState{}, errors.New("无法确认主站图片编号")
	}
	return state, err
}
