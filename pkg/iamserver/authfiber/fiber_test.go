package authfiber

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/sysinner/innerstack/v2/pkg/inauth"

	"github.com/hooto/iam/v2/pkg/iamapi"
	"github.com/hooto/iam/v2/pkg/iamserver"
)

type stubVerifier struct {
	cfg *iamserver.AppAuthConfig
}

func (s *stubVerifier) Setup(cfg *iamserver.AppAuthConfig) error { s.cfg = cfg; return nil }
func (s *stubVerifier) Config() *iamserver.AppAuthConfig         { return s.cfg }
func (s *stubVerifier) Ping() error                              { return nil }
func (s *stubVerifier) Update(app *iamapi.AppInstance) error     { return nil }
func (s *stubVerifier) Auth(at any) (*inauth.SessionToken, error) {
	return nil, errors.New("verify denied")
}
func (s *stubVerifier) Session(at any) iamserver.UserSession { return nil }
func (s *stubVerifier) Resolve(at any) iamserver.UserSession { return nil }

func makeForgedToken() string {
	now := time.Now().Unix()
	hb, _ := json.Marshal(map[string]any{"alg": "HS256", "kid": "srv01"})
	cb, _ := json.Marshal(map[string]any{"sub": "sysadmin", "jti": "jti-forged", "iat": now, "exp": now + 3600})
	return base64.RawURLEncoding.EncodeToString(hb) + "." +
		base64.RawURLEncoding.EncodeToString(cb) + ".invalid-sig"
}

func TestUserAuthSession_NoUnverifiedFallback(t *testing.T) {
	prev := iamserver.AppVerifier
	iamserver.AppVerifier = &stubVerifier{
		cfg: &iamserver.AppAuthConfig{
			AppId:     "app00001",
			SecretKey: "app-secret-0123456789abcdef01234567",
			BaseURL:   "https://iam.test",
		},
	}
	t.Cleanup(func() { iamserver.AppVerifier = prev })

	app := fiber.New()
	RegisterAuthRoutes(app.Group("/user-auth"))

	req := httptest.NewRequest(http.MethodGet, "/user-auth/session", nil)
	req.AddCookie(&http.Cookie{Name: inauth.AppHttpHeaderKey, Value: makeForgedToken()})

	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("app.Test error: %v", err)
	}
	defer resp.Body.Close()

	var rsp iamserver.UserAuthSessionResponse
	if err := json.NewDecoder(resp.Body).Decode(&rsp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if rsp.Status.Code != "200" {
		t.Fatalf("status = %+v, want 200", rsp.Status)
	}
	if rsp.AuthClaims != nil || rsp.IdentityToken != nil {
		t.Fatalf("unverified cookie leaked claims: auth_claims=%+v identity_token=%+v", rsp.AuthClaims, rsp.IdentityToken)
	}
}
