package auth

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/hooto/httpsrv/v2"
	"github.com/lynkdb/kvgo/v2/pkg/kvrep"
	"github.com/lynkdb/kvgo/v2/pkg/storage"
	"github.com/sysinner/innerstack/v2/pkg/inauth"

	"github.com/hooto/iam/v2/internal/password"
	"github.com/hooto/iam/v2/internal/store"
	"github.com/hooto/iam/v2/pkg/iamapi"
)

type authTestCtx struct {
	req  *http.Request
	rec  *httptest.ResponseRecorder
	body []byte
}

func newAuthTestCtx(method, target string, body []byte) *authTestCtx {
	req := httptest.NewRequest(method, target, bytes.NewReader(body))
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	return &authTestCtx{req: req, rec: httptest.NewRecorder(), body: body}
}

func (c *authTestCtx) Request() *http.Request                        { return c.req }
func (c *authTestCtx) Response() http.ResponseWriter                 { return c.rec }
func (c *authTestCtx) SetResponse(w http.ResponseWriter)             {}
func (c *authTestCtx) SetRequest(r *http.Request)                    { c.req = r }
func (c *authTestCtx) Method() string                                { return c.req.Method }
func (c *authTestCtx) Path() string                                  { return c.req.URL.Path }
func (c *authTestCtx) IP() string                                    { return "127.0.0.1" }
func (c *authTestCtx) BaseURL() string                               { return "http://localhost" }
func (c *authTestCtx) Locale() string                                { return "" }
func (c *authTestCtx) Params(key string) string                      { return c.req.PathValue(key) }
func (c *authTestCtx) Query(key string, def ...string) string        { return c.req.URL.Query().Get(key) }
func (c *authTestCtx) Header(key string, def ...string) string       { return c.req.Header.Get(key) }
func (c *authTestCtx) Body() []byte                                  { return c.body }
func (c *authTestCtx) FormValue(key string, def ...string) string    { return c.req.FormValue(key) }
func (c *authTestCtx) Bind(out any) error                            { return json.Unmarshal(c.body, out) }
func (c *authTestCtx) Translate(locale, key string, args ...any) string { return key }
func (c *authTestCtx) SetHeader(key, value string) httpsrv.Ctx {
	c.rec.Header().Set(key, value)
	return c
}
func (c *authTestCtx) Status(code int) httpsrv.Ctx {
	c.rec.WriteHeader(code)
	return c
}
func (c *authTestCtx) JSON(v any) error {
	c.rec.Header().Set("Content-Type", "application/json")
	return json.NewEncoder(c.rec).Encode(v)
}
func (c *authTestCtx) Send(b []byte) error                              { _, err := c.rec.Write(b); return err }
func (c *authTestCtx) SendString(s string) error                        { _, err := c.rec.WriteString(s); return err }
func (c *authTestCtx) Redirect(status int, url string) error            { http.Redirect(c.rec, c.req, url, status); return nil }
func (c *authTestCtx) Render(name string, bind any, layouts ...string) error { return nil }
func (c *authTestCtx) Next() error                                      { return nil }

func TestIsSafeRelativeRedirect(t *testing.T) {
	tests := []struct {
		name string
		uri  string
		want bool
	}{
		{name: "empty", uri: "", want: false},
		{name: "external https", uri: "https://evil.com/steal", want: false},
		{name: "external http", uri: "http://evil.com/steal", want: false},
		{name: "protocol relative", uri: "//evil.com/steal", want: false},
		{name: "javascript uri", uri: "javascript:alert(1)", want: false},
		{name: "relative without slash", uri: "user/profile", want: false},
		{name: "valid path", uri: "/iam/user/profile", want: true},
		{name: "valid path with query", uri: "/iam/user/profile?tab=keys", want: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := isSafeRelativeRedirect(tc.uri); got != tc.want {
				t.Fatalf("isSafeRelativeRedirect(%q) = %v, want %v", tc.uri, got, tc.want)
			}
		})
	}
}

func TestSignIn_RedirectTokenRestrictions(t *testing.T) {
	prevDB := store.DB
	prevServer := store.ServerKeyMgr

	c, err := kvrep.NewReplica(&storage.Options{
		DataDirectory: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("open test replica: %v", err)
	}
	store.DB = c
	store.ServerKeyMgr = inauth.NewAccessKeyManager()
	store.ServerKeyMgr.Set(&inauth.AccessKey{
		Id:     "srv00001",
		Secret: "server-secret-0123456789abcdef012345",
		State:  inauth.AccessKey_State_Active,
	})
	t.Cleanup(func() {
		_ = c.Close()
		store.DB = prevDB
		store.ServerKeyMgr = prevServer
	})

	hashed, err := password.Hash("password123")
	if err != nil {
		t.Fatalf("hash password: %v", err)
	}
	u := &iamapi.User{
		Name:    "rduser",
		Roles:   []string{iamapi.Role_User},
		Status:  iamapi.UserStatusActive,
		Updated: time.Now().Unix(),
	}
	u.Keys.Set(iamapi.UserKeyDefault, hashed)
	if !store.UserSet(u) {
		t.Fatal("seed user failed")
	}

	tests := []struct {
		name        string
		redirectURI string
		wantURI     string
	}{
		{
			name:        "blocks external redirect",
			redirectURI: "https://evil.com/steal",
			wantURI:     "/iam",
		},
		{
			name:        "blocks javascript uri",
			redirectURI: "javascript:alert(1)",
			wantURI:     "/iam",
		},
		{
			name:        "allows safe relative path",
			redirectURI: "/iam/user/profile",
			wantURI:     "/iam/user/profile",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rt := (&iamapi.ServiceRedirectToken{RedirectUri: tc.redirectURI}).Encode()
			body, _ := json.Marshal(SignInRequest{
				Username:      "rduser",
				Password:      "password123",
				RedirectToken: rt,
			})
			ctx := newAuthTestCtx(http.MethodPost, "/iam/v2/auth/sign-in", body)
			if err := SignIn(ctx); err != nil {
				t.Fatalf("SignIn error: %v", err)
			}
			var rsp SignInResponse
			if err := json.NewDecoder(ctx.rec.Body).Decode(&rsp); err != nil {
				t.Fatalf("decode response: %v", err)
			}
			if rsp.Status.Code != "200" {
				t.Fatalf("status = %+v, want 200", rsp.Status)
			}
			if rsp.RedirectUri != tc.wantURI {
				t.Fatalf("redirect_uri = %q, want %q", rsp.RedirectUri, tc.wantURI)
			}
		})
	}
}
