package main

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"log"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

type service struct {
	cfg       config
	db        *sql.DB
	sessions  sync.Map
	receiving chan struct{}
	waiting   atomic.Int64
	overload  atomic.Int64
	reserveMu sync.Mutex
	reserved  int64
	// Bytes on disk plus the full allowance of each unfinished transfer.
	spoolUsed atomic.Int64
}

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	if _, err := fs.Stat(assets, "frontend/dist/index.html"); err != nil {
		return errors.New("缺少 Svelte 构建产物，请先运行 npm --prefix frontend ci 和 npm --prefix frontend run build，再编译 Go 服务")
	}
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	db, err := openStore(cfg.dsn)
	if err != nil {
		return err
	}
	defer db.Close()
	s := &service{cfg: cfg, db: db}
	if err := os.MkdirAll(cfg.spool, 0700); err != nil {
		return err
	}
	if err := s.sweep(true); err != nil {
		return err
	}

	camera := s.cameraServer()
	if err := camera.Listen(); err != nil {
		return err
	}
	if cfg.info.TLS != "required" {
		log.Print("警告：允许明文 FTP，仅应在受信任的专网中启用")
	}
	web := &http.Server{Addr: cfg.webAddr, Handler: s.routes(), ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout: 15 * time.Second, WriteTimeout: 45 * time.Second, IdleTimeout: 90 * time.Second}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	failures := make(chan error, 2)
	var workers sync.WaitGroup
	if cfg.certs != nil {
		workers.Go(func() { cfg.certs.Run(ctx) })
	}
	for range cfg.forwardWorkers {
		workers.Go(func() { s.runWorker(ctx) })
	}
	go func() { failures <- camera.Serve() }()
	go func() { failures <- web.ListenAndServe() }()
	log.Printf("PhotoLib FTP: web=%s ftp=%s TLS=%s clients=%d uploads=%d wait=%s workers=%d",
		cfg.webAddr, camera.Addr(), cfg.info.TLS, cfg.maxClients, cfg.maxUploads, cfg.uploadWait, cfg.forwardWorkers)
	timer := time.NewTicker(time.Hour)
	defer timer.Stop()
	metrics := time.NewTicker(time.Minute)
	defer metrics.Stop()
	for ctx.Err() == nil {
		select {
		case err = <-failures:
			cancel()
		case <-ctx.Done():
		case <-metrics.C:
			busy, waiting, refused, used := len(s.receiving), s.waiting.Load(), s.overload.Swap(0), s.spoolUsed.Load()
			if busy > 0 || waiting > 0 || refused > 0 || used > 0 {
				log.Printf("FTP 接收中=%d 等待=%d 本分钟容量拒绝=%d 暂存含预留=%d/%d B", busy, waiting, refused, used, cfg.maxSpool)
			}
		case <-timer.C:
			if cleanErr := s.sweep(false); cleanErr != nil {
				log.Printf("清理接收目录失败: %v", cleanErr)
			}
		}
	}
	_ = camera.Stop()
	stop, done := context.WithTimeout(context.Background(), 10*time.Second)
	defer done()
	_ = web.Shutdown(stop)
	workers.Wait()
	return err
}
