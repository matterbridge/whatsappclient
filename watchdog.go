package whatsappclient

import (
	"context"
	"time"

	"go.mau.fi/whatsmeow"
)

const (
	suspendWatchdogInterval = 30 * time.Second
	suspendWatchdogDrift    = 15 * time.Second
)

func (c *Client) runSuspendWatchdog(ctx context.Context, wa *whatsmeow.Client) {
	ticker := time.NewTicker(suspendWatchdogInterval)
	defer ticker.Stop()

	c.runSuspendWatchdogLoop(ctx, wa, ticker.C, time.Now, suspendWatchdogInterval+suspendWatchdogDrift)
}

func (c *Client) runSuspendWatchdogLoop(ctx context.Context, wa *whatsmeow.Client, tickCh <-chan time.Time, nowFn func() time.Time, threshold time.Duration) {
	// Strip monotonic reading via .Round(0) so wall-clock jumps across laptop
	// suspend/resume are detected immediately on the first tick after wake.
	prevWall := nowFn().Round(0)

	for {
		select {
		case <-ctx.Done():
			return
		case <-tickCh:
			nowWall := nowFn().Round(0)
			wallDelta := nowWall.Sub(prevWall)
			prevWall = nowWall

			if wallDelta <= threshold {
				continue
			}

			c.handleSuspendResume(ctx, wa, wallDelta)
		}
	}
}

func (c *Client) handleSuspendResume(ctx context.Context, wa *whatsmeow.Client, wallDelta time.Duration) {
	if ctx.Err() != nil || !c.connected.Load() {
		return
	}

	if !c.keepAliveResetInFlight.CompareAndSwap(false, true) {
		return
	}

	c.RLock()
	stillCurrent := wa == nil || c.wa == wa
	resetFn := c.resetConnectionFunc
	c.RUnlock()

	if !stillCurrent {
		c.keepAliveResetInFlight.Store(false)

		return
	}

	if resetFn == nil {
		if wa == nil {
			c.keepAliveResetInFlight.Store(false)

			return
		}

		resetFn = wa.ResetConnection
	}

	c.logger.Warnf("WhatsApp wall-clock jump detected (%s, system suspend/resume); forcing reconnect", wallDelta.Round(time.Second))

	go func() {
		if ctx.Err() != nil || !c.connected.Load() {
			c.keepAliveResetInFlight.Store(false)

			return
		}

		resetFn()
	}()
}
