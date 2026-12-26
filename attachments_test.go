package whatsappclient

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
)

func TestExtractMediaContentAndDownloadAttachment(t *testing.T) {
	mediaKey := []byte("media-key-32-bytes-0123456789abc")
	sha := []byte("plain-sha256")
	encSHA := []byte("enc-sha256")

	cases := []struct {
		name      string
		msg       *waE2E.Message
		wantType  whatsmeow.MediaType
		wantMIME  string
		wantFile  string
		wantCap   string
		wantBytes uint64
	}{
		{
			name: "image",
			msg: &waE2E.Message{
				ImageMessage: &waE2E.ImageMessage{
					Caption:       new("sunset"),
					Mimetype:      new("image/jpeg"),
					FileLength:    new(uint64(12345)),
					DirectPath:    new("/v/t62.7118-24/image1"),
					MediaKey:      bytes.Clone(mediaKey),
					FileSHA256:    bytes.Clone(sha),
					FileEncSHA256: bytes.Clone(encSHA),
				},
			},
			wantType:  whatsmeow.MediaImage,
			wantMIME:  "image/jpeg",
			wantCap:   "sunset",
			wantBytes: 12345,
		},
		{
			name: "video",
			msg: &waE2E.Message{
				VideoMessage: &waE2E.VideoMessage{
					Caption:       new("clip"),
					Mimetype:      new("video/mp4"),
					FileLength:    new(uint64(54321)),
					DirectPath:    new("/v/t62.7161-24/vid1"),
					MediaKey:      bytes.Clone(mediaKey),
					FileSHA256:    bytes.Clone(sha),
					FileEncSHA256: bytes.Clone(encSHA),
				},
			},
			wantType:  whatsmeow.MediaVideo,
			wantMIME:  "video/mp4",
			wantCap:   "clip",
			wantBytes: 54321,
		},
		{
			name: "document",
			msg: &waE2E.Message{
				DocumentMessage: &waE2E.DocumentMessage{
					Caption:       new("specs"),
					FileName:      new("spec.pdf"),
					Mimetype:      new("application/pdf"),
					FileLength:    new(uint64(9999)),
					DirectPath:    new("/v/t62.7119-24/doc1"),
					MediaKey:      bytes.Clone(mediaKey),
					FileSHA256:    bytes.Clone(sha),
					FileEncSHA256: bytes.Clone(encSHA),
				},
			},
			wantType:  whatsmeow.MediaDocument,
			wantMIME:  "application/pdf",
			wantFile:  "spec.pdf",
			wantCap:   "specs",
			wantBytes: 9999,
		},
		{
			name: "audio",
			msg: &waE2E.Message{
				AudioMessage: &waE2E.AudioMessage{
					Mimetype:      new("audio/ogg; codecs=opus"),
					FileLength:    new(uint64(4096)),
					DirectPath:    new("/v/t62.7117-24/aud1"),
					MediaKey:      bytes.Clone(mediaKey),
					FileSHA256:    bytes.Clone(sha),
					FileEncSHA256: bytes.Clone(encSHA),
				},
			},
			wantType:  whatsmeow.MediaAudio,
			wantMIME:  "audio/ogg; codecs=opus",
			wantBytes: 4096,
		},
		{
			name: "sticker",
			msg: &waE2E.Message{
				StickerMessage: &waE2E.StickerMessage{
					Mimetype:      new("image/webp"),
					FileLength:    new(uint64(2048)),
					DirectPath:    new("/v/t62.15575-24/stk1"),
					MediaKey:      bytes.Clone(mediaKey),
					FileSHA256:    bytes.Clone(sha),
					FileEncSHA256: bytes.Clone(encSHA),
				},
			},
			wantType:  whatsmeow.MediaImage,
			wantMIME:  "image/webp",
			wantBytes: 2048,
		},
	}

	c := New(Credentials{})

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			capText, atts, _ := extractMediaContent(tc.msg)
			if capText != tc.wantCap {
				t.Fatalf("caption = %q, want %q", capText, tc.wantCap)
			}

			if len(atts) != 1 {
				t.Fatalf("expected 1 attachment, got %d", len(atts))
			}

			att := atts[0]
			if att.Filename != tc.wantFile || att.ContentType != tc.wantMIME || att.Size != tc.wantBytes {
				t.Fatalf("unexpected attachment metadata: %+v", att)
			}

			if !att.Downloadable() {
				t.Fatal("expected attachment to be downloadable")
			}

			if gotType := whatsmeow.GetMediaType(att.ref.handle); gotType != tc.wantType {
				t.Fatalf("whatsmeow.GetMediaType() = %q, want %q", gotType, tc.wantType)
			}

			wantPayload := []byte("payload-" + tc.name)
			c.downloadAttachmentFunc = func(_ context.Context, msg whatsmeow.DownloadableMessage) ([]byte, error) {
				if !bytes.Equal(msg.GetMediaKey(), mediaKey) || !bytes.Equal(msg.GetFileSHA256(), sha) || !bytes.Equal(msg.GetFileEncSHA256(), encSHA) {
					t.Fatalf("unexpected media handle fields")
				}

				return wantPayload, nil
			}

			got, err := c.DownloadAttachment(context.Background(), att)
			if err != nil {
				t.Fatalf("DownloadAttachment() error: %v", err)
			}

			if !bytes.Equal(got, wantPayload) {
				t.Fatalf("DownloadAttachment() = %q, want %q", got, wantPayload)
			}
		})
	}

	// Attachment without DirectPath is not downloadable.
	_, attsNoPath, _ := extractMediaContent(&waE2E.Message{
		ImageMessage: &waE2E.ImageMessage{Mimetype: new("image/png")},
	})
	if len(attsNoPath) != 1 || attsNoPath[0].Downloadable() {
		t.Fatalf("expected attachment without DirectPath not to be downloadable: %+v", attsNoPath)
	}

	_, err := c.DownloadAttachment(context.Background(), attsNoPath[0])
	if !errors.Is(err, ErrAttachmentNotDownloadable) {
		t.Fatalf("expected ErrAttachmentNotDownloadable, got %v", err)
	}

	// Logged-out / nil wa rejects downloads.
	c.downloadAttachmentFunc = nil
	_, validAtts, _ := extractMediaContent(cases[0].msg)

	_, err = c.DownloadAttachment(context.Background(), validAtts[0])
	if err == nil {
		t.Fatal("expected error when client is not logged in")
	}

	// Closing client rejects downloads even with hook.
	c.downloadAttachmentFunc = func(context.Context, whatsmeow.DownloadableMessage) ([]byte, error) {
		return []byte("nope"), nil
	}
	c.closing.Store(true)

	_, err = c.DownloadAttachment(context.Background(), validAtts[0])
	if err == nil {
		t.Fatal("expected error when client is closing")
	}
}
