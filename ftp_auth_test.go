package main

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

func TestCameraLoginBurstSharesOneIP(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := &cameraServer{authSlots: make(chan struct{}, 8)}
		var clients sync.WaitGroup
		start := time.Now()
		for i := range 96 {
			clients.Go(func() {
				finish, err := d.beginLogin("192.0.2.5", "camera"+strconv.Itoa(i))
				if err != nil {
					t.Error(err)
					return
				}
				time.Sleep(100 * time.Millisecond)
				finish(false)
			})
		}
		clients.Wait()
		if elapsed := time.Since(start); elapsed != 12*100*time.Millisecond {
			t.Errorf("expected 12 waves of 8 logins, took %v", elapsed)
		}
		if len(d.counts) != 0 || len(d.authSlots) != 0 {
			t.Fatal("successful logins retained attempts or slots")
		}
	})
}

func TestCameraLoginQueueTimeoutDoesNotSpendAttempts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := &cameraServer{authSlots: make(chan struct{}, 1)}
		finish, err := d.beginLogin("192.0.2.5", "camera")
		must(t, err)
		start := time.Now()
		_, err = d.beginLogin("192.0.2.5", "camera")
		if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) != 10*time.Second {
			t.Fatalf("unexpected queue timeout: %v after %v", err, time.Since(start))
		}
		finish(false)
		if len(d.counts) != 0 || len(d.authSlots) != 0 {
			t.Fatal("queue timeout retained attempts or slots")
		}
	})
}

func TestCameraLoginFailureLimitsSurviveConcurrentSuccess(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := &cameraServer{authSlots: make(chan struct{}, 8)}
		const ip = "192.0.2.5"
		previous, err := d.beginLogin(ip, "camera")
		must(t, err)
		// Start the next window before the previous login finishes.
		time.Sleep(time.Minute)
		current, err := d.beginLogin(ip, "camera")
		must(t, err)
		for i := range 40 {
			name := "camera"
			if i >= 12 {
				name += strconv.Itoa(i)
			}
			finish, err := d.beginLogin(ip, name)
			must(t, err)
			finish(true)
			if i == 0 {
				current(false)
				previous(false)
			}
		}
		if _, err := d.beginLogin("192.0.2.6", "camera"); !errors.Is(err, denied) {
			t.Fatal("per-account limit bypassed")
		}
		if _, err := d.beginLogin(ip, "another"); !errors.Is(err, denied) {
			t.Fatal("per-IP limit bypassed")
		}
		if len(d.authSlots) != 0 {
			t.Fatal("rate-limited logins retained slots")
		}
	})
}
