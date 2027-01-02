package whatsappclient

import (
	"errors"
	"strconv"
	"strings"
	"sync/atomic"

	"go.mau.fi/whatsmeow/types"
)

const (
	redactLevelOff     int32 = 0
	redactLevelContent int32 = 1
	redactLevelUsers   int32 = 2
	redactLevelAll     int32 = 3

	redactedMarker = "[redacted]"
)

func parseRedactLogLevel(level string) (int32, bool) {
	norm := strings.ToLower(strings.TrimSpace(level))
	switch norm {
	case "", "off":
		return redactLevelOff, true
	case "content":
		return redactLevelContent, true
	case "users":
		return redactLevelUsers, true
	case "all":
		return redactLevelAll, true
	}

	if len(norm) >= 4 {
		b, err := strconv.ParseBool(norm)
		if err == nil {
			if b {
				return redactLevelContent, true
			}

			return redactLevelOff, true
		}
	}

	// Fail safe to strictest level so a typo never leaks more than intended.
	return redactLevelAll, false
}

func redactLevelFromAtomic(a *atomic.Int32) int32 {
	if a == nil {
		return redactLevelOff
	}

	return a.Load()
}

func redactPayloadBytes(n int) string {
	if n < 0 {
		n = 0
	}

	return "[redacted, " + strconv.Itoa(n) + "B]"
}

func redactErrValue(level int32, err error) error {
	if level < redactLevelContent || err == nil {
		return err
	}

	return errors.New(redactPayloadBytes(len(err.Error())))
}

func (c *Client) redactLevel() int32 {
	if c == nil {
		return redactLevelOff
	}

	return c.redactLogs.Load()
}

func (c *Client) redactErr(err error) error {
	return redactErrValue(c.redactLevel(), err)
}

// redactJID redacts phone-number JIDs (<E164>@s.whatsapp.net) starting at
// "content" level (hard PII) while preserving opaque LID and group JIDs.
func (c *Client) redactJID(jid types.JID) string {
	if c.redactLevel() >= redactLevelContent && jid.Server == types.DefaultUserServer {
		return redactedMarker
	}

	return jid.String()
}

func (c *Client) redactCacheKey(chatJID types.JID, cacheKey string) string {
	if c.redactLevel() < redactLevelContent || chatJID.Server != types.DefaultUserServer {
		return cacheKey
	}

	if _, msgID, ok := strings.Cut(cacheKey, ":"); ok {
		return redactedMarker + ":" + msgID
	}

	return redactedMarker
}

// SetRedactMessageLogs configures sensitive log redaction ("off", "content",
// "users", "all"; boolean aliases "false"/"true" are also accepted). Invalid
// non-empty values log a warning and fail safe to "all".
func (c *Client) SetRedactMessageLogs(level string) {
	if c == nil {
		return
	}

	parsed, ok := parseRedactLogLevel(level)
	c.redactLogs.Store(parsed)

	if !ok && c.logger != nil {
		c.logger.Warnf("Failed to parse specified redact-message-logs level '%s': defaulting to 'all'", level)
	}
}
