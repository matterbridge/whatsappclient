package whatsappclient

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types/events"
)

func TestHandleKeepAliveTimeoutAndRestored(t *testing.T) {
	t.Run("first timeout logs without resetting and KeepAliveRestored clears state", func(t *testing.T) {
		c := New(Credentials{})
		c.Ctx = t.Context()
		c.connected.Store(true)

		var resets atomic.Int32

		c.resetConnectionFunc = func() {
			resets.Add(1)
		}

		c.handleWhatsAppEvent(&events.KeepAliveTimeout{
			ErrorCount:  1,
			LastSuccess: time.Now().Add(-30 * time.Second),
		})

		if resets.Load() != 0 {
			t.Fatalf("expected 0 resets after 1 timeout, got %d", resets.Load())
		}

		if c.keepAliveResetInFlight.Load() {
			t.Fatal("keepAliveResetInFlight should remain false below threshold")
		}

		c.handleWhatsAppEvent(&events.KeepAliveRestored{})

		if c.keepAliveResetInFlight.Load() {
			t.Fatal("KeepAliveRestored must clear keepAliveResetInFlight")
		}
	})

	t.Run("threshold timeouts trigger single reset until reconnect or disconnect", func(t *testing.T) {
		c := New(Credentials{})
		c.Ctx = t.Context()
		c.connected.Store(true)

		resetCh := make(chan struct{}, 4)

		var resets atomic.Int32

		c.resetConnectionFunc = func() {
			resets.Add(1)

			resetCh <- struct{}{}
		}

		c.handleWhatsAppEvent(&events.KeepAliveTimeout{
			ErrorCount:  keepAliveTimeoutResetThreshold,
			LastSuccess: time.Now().Add(-55 * time.Second),
		})

		select {
		case <-resetCh:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for forced connection reset")
		}

		// Subsequent timeouts while the first reset is in flight must not duplicate resets.
		c.handleWhatsAppEvent(&events.KeepAliveTimeout{
			ErrorCount: keepAliveTimeoutResetThreshold + 1,
		})

		if resets.Load() != 1 {
			t.Fatalf("expected exactly 1 reset while in flight, got %d", resets.Load())
		}

		// Disconnected clears the in-flight guard and marks disconnected; later Connected re-enables resets.
		c.handleWhatsAppEvent(&events.Disconnected{})

		if c.keepAliveResetInFlight.Load() {
			t.Fatal("Disconnected must clear keepAliveResetInFlight")
		}

		// Timeouts while already disconnected must be ignored.
		c.handleWhatsAppEvent(&events.KeepAliveTimeout{ErrorCount: keepAliveTimeoutResetThreshold})

		if resets.Load() != 1 {
			t.Fatalf("expected no reset while disconnected, got %d", resets.Load())
		}

		c.handleWhatsAppEvent(&events.Connected{})
		c.handleWhatsAppEvent(&events.KeepAliveTimeout{ErrorCount: keepAliveTimeoutResetThreshold})

		select {
		case <-resetCh:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for reset after reconnect")
		}

		if resets.Load() != 2 {
			t.Fatalf("expected 2 total resets, got %d", resets.Load())
		}
	})

	t.Run("canceled context suppresses reset", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()

		c := New(Credentials{})
		c.Ctx = ctx
		c.connected.Store(true)

		var resets atomic.Int32

		c.resetConnectionFunc = func() {
			resets.Add(1)
		}

		c.handleWhatsAppEvent(&events.KeepAliveTimeout{ErrorCount: keepAliveTimeoutResetThreshold})

		if resets.Load() != 0 {
			t.Fatalf("expected 0 resets with canceled context, got %d", resets.Load())
		}

		if c.keepAliveResetInFlight.Load() {
			t.Fatal("keepAliveResetInFlight must be cleared when context is canceled")
		}
	})
}

func TestHandleAutoReconnectErrorCapsBackoffAndHonorsCancel(t *testing.T) {
	c := New(Credentials{})
	wa := &whatsmeow.Client{}

	// Below the cap, AutoReconnectErrors is preserved and reconnect continues.
	wa.AutoReconnectErrors = 5
	if !c.handleAutoReconnectError(t.Context(), wa, errors.New("dial tcp: timeout")) {
		t.Fatal("expected auto-reconnect to continue while context is active")
	}

	if wa.AutoReconnectErrors != 5 {
		t.Fatalf("expected AutoReconnectErrors=5 below cap, got %d", wa.AutoReconnectErrors)
	}

	// Above the cap, AutoReconnectErrors is clamped so delay stays bounded at 60s.
	wa.AutoReconnectErrors = maxAutoReconnectErrors + 15
	if !c.handleAutoReconnectError(t.Context(), wa, errors.New("network unreachable")) {
		t.Fatal("expected auto-reconnect to continue after clamping")
	}

	if wa.AutoReconnectErrors != maxAutoReconnectErrors {
		t.Fatalf("expected AutoReconnectErrors clamped to %d, got %d", maxAutoReconnectErrors, wa.AutoReconnectErrors)
	}

	// Canceled session context must stop whatsmeow's auto-reconnect loop.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	if c.handleAutoReconnectError(ctx, wa, errors.New("network unreachable")) {
		t.Fatal("expected auto-reconnect to stop when session context is canceled")
	}
}
