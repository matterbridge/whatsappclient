package whatsappclient

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"

	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/types"

	"github.com/sirupsen/logrus"
)

func TestSetRedactMessageLogsParsing(t *testing.T) {
	var nilClient *Client
	nilClient.SetRedactMessageLogs("all")

	var buf bytes.Buffer

	c := New(Credentials{})
	c.rootLogger.SetOutput(&buf)
	c.rootLogger.SetLevel(logrus.WarnLevel)

	cases := []struct {
		in      string
		want    int32
		wantWrn bool
	}{
		{"", redactLevelOff, false},
		{"off", redactLevelOff, false},
		{"false", redactLevelOff, false},
		{"content", redactLevelContent, false},
		{"true", redactLevelContent, false},
		{"users", redactLevelUsers, false},
		{"all", redactLevelAll, false},
		{"bad", redactLevelAll, true},
	}

	for _, tc := range cases {
		buf.Reset()
		c.SetRedactMessageLogs(tc.in)

		if got := c.redactLevel(); got != tc.want {
			t.Fatalf("SetRedactMessageLogs(%q) = %d, want %d", tc.in, got, tc.want)
		}

		hasWarn := strings.Contains(buf.String(), "Failed to parse specified redact-message-logs level")
		if hasWarn != tc.wantWrn {
			t.Fatalf("SetRedactMessageLogs(%q): warn=%v, want %v", tc.in, hasWarn, tc.wantWrn)
		}
	}
}

func TestWALogrusAdapterRedactsOnlyAtAll(t *testing.T) {
	var apiBuf bytes.Buffer

	c := New(Credentials{})
	c.rootAPILogger.SetOutput(&apiBuf)
	c.SetLogAPICalls("debug")

	root := newWALogger(c.apiLogger, "whatsmeow", &c.redactLogs)
	recv := root.Sub("Recv")
	qr := root.Sub("QRChannel")

	node := &waBinary.Node{
		Tag: "message",
		Attrs: waBinary.Attrs{
			"from":   "15551234567@s.whatsapp.net",
			"notify": "Alice PushName",
		},
	}

	// "off", "content", "users": SDK adapter preserves output (except QRChannel, always redacted).
	for _, lvl := range []string{"off", "content", "users"} {
		apiBuf.Reset()
		c.SetRedactMessageLogs(lvl)

		recv.Debugf("%s", node)
		root.Warnf("Push name of %s changed to %s", "15551234567@s.whatsapp.net", "Alice PushName")
		qr.Debugf("Emitting QR code %s", "qr-raw-secret")

		out := apiBuf.String()
		if !strings.Contains(out, "Alice PushName") || !strings.Contains(out, "15551234567@s.whatsapp.net") {
			t.Fatalf("level %q should retain whatsmeow SDK output:\n%s", lvl, out)
		}

		if strings.Contains(out, "qr-raw-secret") {
			t.Fatalf("level %q leaked QR code:\n%s", lvl, out)
		}
	}

	// "all": SDK adapter redacts node stanzas (preserving tag only) and all other SDK lines.
	apiBuf.Reset()
	c.SetRedactMessageLogs("all")

	recv.Debugf("%s", node)
	root.Warnf("Push name of %s changed to %s", "15551234567@s.whatsapp.net", "Alice PushName")
	root.Errorf("Failed to handle stream error %s", node)

	out := apiBuf.String()
	for _, sensitive := range []string{"Alice PushName", "15551234567@s.whatsapp.net"} {
		if strings.Contains(out, sensitive) {
			t.Fatalf("level all leaked %q via SDK adapter:\n%s", sensitive, out)
		}
	}

	if !strings.Contains(out, "[whatsmeow/Recv] <message> [redacted]") || !strings.Contains(out, "[whatsmeow] [redacted]") {
		t.Fatalf("level all expected tag-only redacted SDK logs:\n%s", out)
	}
}

func TestRedactPhoneJIDAndAPIErrors(t *testing.T) {
	var apiBuf bytes.Buffer

	c := New(Credentials{})
	c.rootAPILogger.SetOutput(&apiBuf)

	phoneJID := types.NewJID("15551234567", types.DefaultUserServer)
	lidJID := types.NewJID("99887766", types.HiddenUserServer)
	groupJID := types.NewJID("1203630001", types.GroupServer)

	c.SetRedactMessageLogs("off")

	if got := c.redactJID(phoneJID); got != "15551234567@s.whatsapp.net" {
		t.Fatalf("off level should keep phone JID, got %q", got)
	}

	c.SetRedactMessageLogs("content")

	if got := c.redactJID(phoneJID); got != redactedMarker {
		t.Fatalf("content level should redact phone JID, got %q", got)
	}

	if got := c.redactJID(lidJID); got != "99887766@lid" {
		t.Fatalf("content level should preserve opaque LID, got %q", got)
	}

	if got := c.redactJID(groupJID); got != "1203630001@g.us" {
		t.Fatalf("content level should preserve opaque group JID, got %q", got)
	}

	if got := c.redactCacheKey(phoneJID, "15551234567@s.whatsapp.net:MSG-1"); got != "[redacted]:MSG-1" {
		t.Fatalf("content level should redact phone prefix in cacheKey, got %q", got)
	}

	c.logAPICallOnly("GetUserInfo", 0, time.Now(), errors.New("no LID found for 15551234567@s.whatsapp.net"))

	out := apiBuf.String()
	if strings.Contains(out, "15551234567") || !strings.Contains(out, "[redacted,") {
		t.Fatalf("content level should redact API error containing phone JID: %q", out)
	}
}
