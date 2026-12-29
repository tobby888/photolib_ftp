package main

import (
	"context"
	"errors"
	"log"

	ftp "github.com/fclairamb/ftpserverlib"
)

// One STOR can wait per control session. Do not hold a DB connection, a
// file handle or disk quota while waiting for a receiver.
func (s *service) acquireUpload(session context.Context) error {
	ctx, cancel := context.WithTimeout(session, s.cfg.uploadWait)
	defer cancel()
	s.waiting.Add(1)
	defer s.waiting.Add(-1)
	select {
	case s.receiving <- struct{}{}:
		if err := ctx.Err(); err != nil {
			<-s.receiving
			return err
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// STOR does not specify a length. Reserve the worst case before accepting
// bytes, so racing writers cannot all run out of quota halfway through.
func (s *service) reserveSpool() error {
	s.reserveMu.Lock()
	defer s.reserveMu.Unlock()
	size := s.cfg.info.MaxBytes
	if s.spoolUsed.Load() > s.cfg.maxSpool-size {
		return ftp.ErrStorageExceeded
	}
	if s.cfg.minFree > 0 {
		// Include every active writer, even if some bytes are already on
		// disk. This errs on the safe side without a statfs per packet.
		need := uint64(s.cfg.minFree + s.reserved + size)
		free, err := availableBytes(s.cfg.spool)
		if err != nil {
			log.Printf("检查暂存盘剩余空间失败 (%T)", err)
			return errors.New("spool unavailable")
		}
		if free < need {
			return ftp.ErrStorageExceeded
		}
	}
	s.spoolUsed.Add(size)
	s.reserved += size
	return nil
}

func (s *service) settleSpool(written int64) {
	s.reserveMu.Lock()
	defer s.reserveMu.Unlock()
	s.reserved -= s.cfg.info.MaxBytes
	s.spoolUsed.Add(written - s.cfg.info.MaxBytes)
}
