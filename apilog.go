package whatsappclient

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"go.mau.fi/whatsmeow"
	waBinary "go.mau.fi/whatsmeow/binary"
	waLog "go.mau.fi/whatsmeow/util/log"

	prefixed "github.com/matterbridge/logrus-prefixed-formatter"
	"github.com/sirupsen/logrus"
)

const (
	logPrefix    = "whatsappclient"
	apiLogPrefix = "whatsappclient: API"
)

func newPrefixedLogger(prefix string) *logrus.Logger {
	l := logrus.New()
	l.SetFormatter(&prefixed.TextFormatter{
		PrefixPadding: len(prefix) + 1,
		DisableColors: false,
		FullTimestamp: true,
	})

	return l
}

func newLoggers() (*logrus.Logger, *logrus.Logger) {
	// Logger for whatsappclient internals.
	rootLogger := newPrefixedLogger(logPrefix)

	// Logger for whatsmeow / WhatsApp API calls (default ErrorLevel).
	rootAPILogger := newPrefixedLogger(apiLogPrefix)
	rootAPILogger.SetLevel(logrus.ErrorLevel)

	return rootLogger, rootAPILogger
}

// waLogrusAdapter forwards whatsmeow waLog output into whatsappclient's API logrus logger.
type waLogrusAdapter struct {
	entry      *logrus.Entry
	module     string
	redactLogs *atomic.Int32
}

func newWALogger(entry *logrus.Entry, module string, redactLogs ...*atomic.Int32) waLog.Logger {
	var rl *atomic.Int32
	if len(redactLogs) > 0 {
		rl = redactLogs[0]
	}

	return &waLogrusAdapter{
		entry:      entry,
		module:     module,
		redactLogs: rl,
	}
}

func (w *waLogrusAdapter) format(msg string, args ...any) string {
	if redactLevelFromAtomic(w.redactLogs) >= redactLevelAll {
		return w.formatRedacted(args...)
	}

	text := fmt.Sprintf(msg, args...)
	if w.module != "" {
		return "[" + w.module + "] " + text
	}

	return text
}

func (w *waLogrusAdapter) formatRedacted(args ...any) string {
	body := redactedMarker
	if tag := extractWANodeTag(args); tag != "" {
		body = "<" + tag + "> " + redactedMarker
	}

	if w.module != "" {
		return "[" + w.module + "] " + body
	}

	return body
}

func extractWANodeTag(args []any) string {
	for _, arg := range args {
		switch n := arg.(type) {
		case *waBinary.Node:
			if n != nil && n.Tag != "" {
				return n.Tag
			}
		case waBinary.Node:
			if n.Tag != "" {
				return n.Tag
			}
		}
	}

	return ""
}

func (w *waLogrusAdapter) Errorf(msg string, args ...any) {
	if !w.entry.Logger.IsLevelEnabled(logrus.ErrorLevel) {
		return
	}

	w.entry.Error(w.format(msg, args...))
}

func (w *waLogrusAdapter) Warnf(msg string, args ...any) {
	if !w.entry.Logger.IsLevelEnabled(logrus.WarnLevel) {
		return
	}

	w.entry.Warn(w.format(msg, args...))
}

func (w *waLogrusAdapter) Infof(msg string, args ...any) {
	if !w.entry.Logger.IsLevelEnabled(logrus.InfoLevel) {
		return
	}

	w.entry.Info(w.format(msg, args...))
}

func (w *waLogrusAdapter) Debugf(msg string, args ...any) {
	if !w.entry.Logger.IsLevelEnabled(logrus.DebugLevel) {
		return
	}

	if strings.HasSuffix(w.module, "/QRChannel") && strings.HasPrefix(msg, "Emitting QR code") {
		if w.module != "" {
			w.entry.Debug("[" + w.module + "] Emitting QR code [redacted]")
		} else {
			w.entry.Debug("Emitting QR code [redacted]")
		}

		return
	}

	w.entry.Debug(w.format(msg, args...))
}

func (w *waLogrusAdapter) Sub(module string) waLog.Logger {
	sub := module
	if w.module != "" {
		sub = w.module + "/" + module
	}

	return &waLogrusAdapter{
		entry:      w.entry,
		module:     sub,
		redactLogs: w.redactLogs,
	}
}

const (
	maxAPIRetries  = 3
	baseAPIBackoff = time.Second
	maxRetryAfter  = 30 * time.Second
)

func (c *Client) logAPICall(op string, start time.Time, err error) {
	c.recordAPICall(time.Since(start), err)
	c.logAPICallOnly(op, 0, start, err)
}

func (c *Client) logAPICallOnly(op string, attempt int, start time.Time, err error) {
	if c.apiLogger == nil {
		return
	}

	dur := time.Since(start).Round(time.Millisecond)
	if err != nil {
		c.apiLogger.Errorf("%s #%d failed (%s): %v", op, attempt, dur, c.redactErr(err))

		return
	}

	c.apiLogger.Warnf("%s #%d (%s)", op, attempt, dur)
}

// retryAPICall executes fn with bounded exponential backoff on transient WhatsApp
// rate limits and 5xx/timeout responses, respecting context cancellation.
func (c *Client) retryAPICall(ctx context.Context, op string, fn func() error) error {
	start := time.Now()

	var (
		err     error
		attempt int
	)

	for attempt = range maxAPIRetries + 1 {
		attemptStart := time.Now()

		err = fn()
		c.recordAPICall(time.Since(attemptStart), err)

		if err == nil {
			c.logAPICallOnly(op, attempt, start, nil)

			return nil
		}

		if ctx.Err() != nil || attempt == maxAPIRetries {
			break
		}

		wait, retryable := retryBackoff(err, attempt)
		if !retryable {
			break
		}

		if c.apiLogger != nil {
			c.apiLogger.Warnf("%s #%d retryable error, retrying in %s: %v", op, attempt, wait.Round(time.Millisecond), c.redactErr(err))
		}

		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			c.logAPICallOnly(op, attempt, start, ctx.Err())

			return ctx.Err()
		case <-timer.C:
		}
	}

	c.logAPICallOnly(op, attempt, start, err)

	return err
}

func retryBackoff(err error, attempt int) (time.Duration, bool) {
	if errors.Is(err, whatsmeow.ErrIQTimedOut) || errors.Is(err, whatsmeow.ErrMessageTimedOut) {
		return min(baseAPIBackoff<<attempt, maxRetryAfter), true
	}

	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "rate-overlimit") ||
		strings.Contains(msg, "status 429") ||
		strings.Contains(msg, "status: 429") ||
		strings.Contains(msg, "500") ||
		strings.Contains(msg, "502") ||
		strings.Contains(msg, "503") ||
		strings.Contains(msg, "504") {
		return min(baseAPIBackoff<<attempt, maxRetryAfter), true
	}

	return 0, false
}
