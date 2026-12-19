package iamserver

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/hooto/httpsrv/v2"
	"github.com/sysinner/innerstack/v2/pkg/inauth"
)

type sessionTestCtx struct {
	req *http.Request
	rec *httptest.ResponseRecorder
}

func (c *sessionTestCtx) Request() *http.Request                        { return c.req }
func (c *sessionTestCtx) Response() http.ResponseWriter                 { return c.rec }
func (c *sessionTestCtx) SetResponse(w http.ResponseWriter)             {}
func (c *sessionTestCtx) SetRequest(r *http.Request)                    { c.req = r }
func (c *sessionTestCtx) Method() string                                { return c.req.Method }
func (c *sessionTestCtx) Path() string                                  { return c.req.URL.Path }
func (c *sessionTestCtx) IP() string                                    { return "127.0.0.1" }
func (c *sessionTestCtx) BaseURL() string                               { return "http://localhost" }
func (c *sessionTestCtx) Locale() string                                { return "" }
func (c *sessionTestCtx) Params(key string) string                      { return c.req.PathValue(key) }
func (c *sessionTestCtx) Query(key string, def ...string) string        { return c.req.URL.Query().Get(key) }
func (c *sessionTestCtx) Header(key string, def ...string) string       { return c.req.Header.Get(key) }
func (c *sessionTestCtx) Body() []byte                                  { return nil }
func (c *sessionTestCtx) FormValue(key string, def ...string) string    { return c.req.FormValue(key) }
func (c *sessionTestCtx) Bind(out any) error                            { return nil }
func (c *sessionTestCtx) Translate(locale, key string, args ...any) string { return key }
func (c *sessionTestCtx) SetHeader(key, value string) httpsrv.Ctx {
	c.rec.Header().Set(key, value)
	return c
}
func (c *sessionTestCtx) Status(code int) httpsrv.Ctx {
	c.rec.WriteHeader(code)
	return c
}
func (c *sessionTestCtx) JSON(v any) error {
	c.rec.Header().Set("Content-Type", "application/json")
	return json.NewEncoder(c.rec).Encode(v)
}
func (c *sessionTestCtx) Send(b []byte) error                              { _, err := c.rec.Write(b); return err }
func (c *sessionTestCtx) SendString(s string) error                        { _, err := c.rec.WriteString(s); return err }
func (c *sessionTestCtx) Redirect(status int, url string) error            { http.Redirect(c.rec, c.req, url, status); return nil }
func (c *sessionTestCtx) Render(name string, bind any, layouts ...string) error { return nil }
func (c *sessionTestCtx) Next() error                                      { return nil }

func TestUserAuthSession_NoUnverifiedFallback(t *testing.T) {
	now := time.Now().Unix()
	forgedCookie := makeRawJWT(
		map[string]any{"alg": "HS256", "kid": "srv01"},
		map[string]any{"sub": "sysadmin", "jti": "jti-forged", "iat": now, "exp": now + 3600},
		"invalid-sig",
	)

	prevVerifier := AppVerifier
	v := newTestVerifier(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == "/v2/open/app-auth/verify" {
			return jsonHTTPResponse(http.StatusOK, map[string]any{
				"status": map[string]string{"code": "200", "message": "ok"},
			}), nil
		}
		return jsonHTTPResponse(http.StatusOK, map[string]any{
			"status": map[string]string{"code": "401", "message": "verify denied"},
		}), nil
	}))
	AppVerifier = v
	t.Cleanup(func() { AppVerifier = prevVerifier })

	req := httptest.NewRequest(http.MethodGet, "/user-auth/session", nil)
	req.AddCookie(&http.Cookie{Name: inauth.AppHttpHeaderKey, Value: forgedCookie})
	ctx := &sessionTestCtx{req: req, rec: httptest.NewRecorder()}

	if err := UserAuthSession(ctx); err != nil {
		t.Fatalf("UserAuthSession error: %v", err)
	}

	var rsp UserAuthSessionResponse
	if err := json.NewDecoder(ctx.rec.Body).Decode(&rsp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if rsp.Status.Code != "200" {
		t.Fatalf("status = %+v, want 200", rsp.Status)
	}
	if rsp.AuthClaims != nil || rsp.IdentityToken != nil {
		t.Fatalf("unverified cookie leaked claims: auth_claims=%+v identity_token=%+v", rsp.AuthClaims, rsp.IdentityToken)
	}
}

func TestUserAuthCallback_BlocksUnsafeCurrentURL(t *testing.T) {
	now := time.Now().Unix()
	validTok := makeRawJWT(
		map[string]any{"alg": "HS256", "kid": "srv01"},
		map[string]any{"sub": "alice", "jti": "jti-cb-1", "iat": now, "exp": now + 3600},
		"valid-sig",
	)

	prevVerifier := AppVerifier
	v := newTestVerifier(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
		return jsonHTTPResponse(http.StatusOK, map[string]any{
			"status":       map[string]string{"code": "200", "message": "ok"},
			"access_token": validTok,
		}), nil
	}))
	AppVerifier = v
	t.Cleanup(func() { AppVerifier = prevVerifier })

	tests := []struct {
		name         string
		cookieURL    string
		wantLocation string
	}{
		{name: "blocks external url", cookieURL: "https://evil.example.com/steal", wantLocation: "/"},
		{name: "blocks javascript scheme", cookieURL: "javascript:alert(1)", wantLocation: "/"},
		{name: "blocks protocol relative", cookieURL: "//evil.example.com/steal", wantLocation: "/"},
		{name: "allows relative path", cookieURL: "/console/home", wantLocation: "/console/home"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "https://app.example.com/user-auth/callback?code=c1", nil)
			req.AddCookie(&http.Cookie{
				Name:  inauth.AppHttpHeaderKey + "-current-url",
				Value: tc.cookieURL,
			})
			ctx := &sessionTestCtx{req: req, rec: httptest.NewRecorder()}

			if err := UserAuthCallback(ctx); err != nil {
				t.Fatalf("UserAuthCallback error: %v", err)
			}
			if got := ctx.rec.Header().Get("Location"); got != tc.wantLocation {
				t.Fatalf("Location = %q, want %q", got, tc.wantLocation)
			}
		})
	}
}
