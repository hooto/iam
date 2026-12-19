package user

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/draw"
	"image/gif"
	"image/jpeg"
	"image/png"
	"net/http"
	"strings"
	"testing"

	"github.com/hooto/iam/v2/internal/store"
	"github.com/hooto/iam/v2/pkg/iamapi"
)

func TestProfilePhotoSet_Formats(t *testing.T) {
	sessionToken := setupUserTestEnv(t)

	src := image.NewRGBA(image.Rect(0, 0, 160, 120))
	draw.Draw(src, src.Bounds(), &image.Uniform{C: color.RGBA{R: 40, G: 120, B: 200, A: 255}}, image.Point{}, draw.Src)

	encode := func(mime string, fn func(*bytes.Buffer) error) string {
		var buf bytes.Buffer
		if err := fn(&buf); err != nil {
			t.Fatalf("encode %s: %v", mime, err)
		}
		return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
	}

	tests := []struct {
		name    string
		dataURI string
	}{
		{
			name: "png",
			dataURI: encode("image/png", func(b *bytes.Buffer) error {
				return png.Encode(b, src)
			}),
		},
		{
			name: "jpeg",
			dataURI: encode("image/jpeg", func(b *bytes.Buffer) error {
				return jpeg.Encode(b, src, &jpeg.Options{Quality: 85})
			}),
		},
		{
			name: "gif",
			dataURI: encode("image/gif", func(b *bytes.Buffer) error {
				return gif.Encode(b, src, nil)
			}),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			reqBody, _ := json.Marshal(UserPhotoSetRequest{Data: tc.dataURI})
			ctx := newUserTestCtx(http.MethodPost, "/iam/v2/user/photo-set", reqBody, sessionToken)
			if err := ProfilePhotoSet(ctx); err != nil {
				t.Fatalf("ProfilePhotoSet error: %v", err)
			}

			var rsp UserPhotoSetResponse
			if err := json.NewDecoder(ctx.rec.Body).Decode(&rsp); err != nil {
				t.Fatalf("decode response: %v", err)
			}
			if rsp.Status.Code != "200" {
				t.Fatalf("status = %+v, want 200", rsp.Status)
			}

			var profile iamapi.UserProfile
			rs := store.DB.NewReader(iamapi.NsUserProfile("akuser")).Exec()
			if !rs.OK() {
				t.Fatalf("read profile failed: %s", rs.ErrorMessage())
			}
			if err := rs.Item().JsonDecode(&profile); err != nil {
				t.Fatalf("decode profile: %v", err)
			}
			if !strings.HasPrefix(profile.Photo, "data:image/png;base64,") {
				t.Fatalf("unexpected photo prefix: %q", profile.Photo[:min(len(profile.Photo), 32)])
			}
			raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(profile.Photo, "data:image/png;base64,"))
			if err != nil {
				t.Fatalf("decode stored png base64: %v", err)
			}
			decoded, err := png.Decode(bytes.NewReader(raw))
			if err != nil {
				t.Fatalf("decode stored png: %v", err)
			}
			if decoded.Bounds().Dx() != 96 || decoded.Bounds().Dy() != 96 {
				t.Fatalf("thumbnail bounds = %v, want 96x96", decoded.Bounds())
			}
		})
	}
}
