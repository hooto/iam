package open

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

	"github.com/hooto/iam/v2/internal/data"
	"github.com/hooto/iam/v2/pkg/iamapi"
)

type testCtx struct {
	req  *http.Request
	rec  *httptest.ResponseRecorder
	body []byte
}

func newTestCtx(method, target string, body []byte) *testCtx {
	req := httptest.NewRequest(method, target, bytes.NewReader(body))
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	return &testCtx{
		req:  req,
		rec:  httptest.NewRecorder(),
		body: body,
	}
}

func (c *testCtx) Request() *http.Request                        { return c.req }
func (c *testCtx) Response() http.ResponseWriter                 { return c.rec }
func (c *testCtx) SetResponse(w http.ResponseWriter)             {}
func (c *testCtx) SetRequest(r *http.Request)                    { c.req = r }
func (c *testCtx) Method() string                                { return c.req.Method }
func (c *testCtx) Path() string                                  { return c.req.URL.Path }
func (c *testCtx) IP() string                                    { return "127.0.0.1" }
func (c *testCtx) BaseURL() string                               { return "http://localhost" }
func (c *testCtx) Locale() string                                { return "" }
func (c *testCtx) Params(key string) string                      { return c.req.PathValue(key) }
func (c *testCtx) Query(key string, def ...string) string        { return c.req.URL.Query().Get(key) }
func (c *testCtx) Header(key string, def ...string) string       { return c.req.Header.Get(key) }
func (c *testCtx) Body() []byte                                  { return c.body }
func (c *testCtx) FormValue(key string, def ...string) string    { return c.req.FormValue(key) }
func (c *testCtx) Bind(out any) error                            { return json.Unmarshal(c.body, out) }
func (c *testCtx) Translate(locale, key string, args ...any) string { return key }
func (c *testCtx) SetHeader(key, value string) httpsrv.Ctx {
	c.rec.Header().Set(key, value)
	return c
}
func (c *testCtx) Status(code int) httpsrv.Ctx {
	c.rec.WriteHeader(code)
	return c
}
func (c *testCtx) JSON(v any) error {
	c.rec.Header().Set("Content-Type", "application/json")
	return json.NewEncoder(c.rec).Encode(v)
}
func (c *testCtx) Send(b []byte) error                              { _, err := c.rec.Write(b); return err }
func (c *testCtx) SendString(s string) error                        { _, err := c.rec.WriteString(s); return err }
func (c *testCtx) Redirect(status int, url string) error            { http.Redirect(c.rec, c.req, url, status); return nil }
func (c *testCtx) Render(name string, bind any, layouts ...string) error { return nil }
func (c *testCtx) Next() error                                      { return nil }

func TestAppAuth_InvalidTokens(t *testing.T) {
	tests := []struct {
		name       string
		authHeader string
		wantCode   string
	}{
		{
			name:       "missing authorization header",
			authHeader: "",
			wantCode:   "401",
		},
		{
			name:       "malformed token",
			authHeader: "Bearer not-a-jwt",
			wantCode:   "401",
		},
		{
			name:       "valid jwt with empty kid",
			authHeader: "Bearer eyJhbGciOiJIUzI1NiJ9.e30.x",
			wantCode:   "401",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx := newTestCtx(http.MethodPost, "/iam/v2/open/app-auth/verify", nil)
			if tc.authHeader != "" {
				ctx.req.Header.Set("Authorization", tc.authHeader)
			}

			if err := AppAuth_Verify(ctx); err != nil {
				t.Fatalf("handler returned error: %v", err)
			}

			var body struct {
				Status inauth.ServiceStatus `json:"status"`
			}
			if err := json.NewDecoder(ctx.rec.Body).Decode(&body); err != nil {
				t.Fatalf("decode response: %v", err)
			}
			if body.Status.Code != tc.wantCode {
				t.Fatalf("status code = %q, want %q (msg=%q)", body.Status.Code, tc.wantCode, body.Status.Message)
			}
		})
	}
}

func setupOpenTestEnv(t *testing.T) (*inauth.AccessKey, *inauth.AccessKey, string) {
	t.Helper()

	prevData := data.Data
	prevServer := data.ServerKeyMgr
	prevUser := data.UserKeyMgr
	prevApp := data.AppKeyMgr

	c, err := kvrep.NewReplica(&storage.Options{
		DataDirectory: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("open test replica: %v", err)
	}

	data.Data = c
	data.ServerKeyMgr = inauth.NewAccessKeyManager()
	data.UserKeyMgr = inauth.NewAccessKeyManager()
	data.AppKeyMgr = inauth.NewAccessKeyManager()

	serverAK := &inauth.AccessKey{
		Id:     "srv00001",
		Secret: "server-secret-0123456789abcdef012345",
		State:  inauth.AccessKey_State_Active,
	}
	appA := &inauth.AccessKey{
		Id:     "app0000a",
		User:   "alice",
		Secret: "app-a-secret-0123456789abcdef0123456",
		Type:   "App",
		State:  inauth.AccessKey_State_Active,
	}
	appB := &inauth.AccessKey{
		Id:     "app0000b",
		User:   "bob",
		Secret: "app-b-secret-0123456789abcdef0123456",
		Type:   "App",
		State:  inauth.AccessKey_State_Active,
	}
	data.ServerKeyMgr.Set(serverAK)
	data.AppKeyMgr.Set(appA)
	data.AppKeyMgr.Set(appB)

	now := time.Now().Unix()
	if !data.UserSet(&iamapi.User{
		Name:    "exuser",
		Roles:   []string{iamapi.Role_User},
		Status:  iamapi.UserStatusActive,
		Updated: now,
	}) {
		t.Fatal("seed user failed")
	}

	at := inauth.NewAccessToken()
	at.Header.Kid = serverAK.Id
	at.Claims.Sub = "exuser"
	at.Claims.Jti = "jti-ex-1"
	at.Claims.Iat = now
	at.Claims.Exp = now + 3600
	sessionToken, err := at.SignToken(data.ServerKeyMgr)
	if err != nil {
		t.Fatalf("sign session token: %v", err)
	}
	st := inauth.SessionToken{
		AccessToken:   at,
		IdentityToken: &inauth.IdentityToken{Roles: []string{iamapi.Role_User}},
	}
	if rs := data.Data.NewWriter(iamapi.NsUserSession(at.Claims.Jti, uint32(at.Claims.Exp)), nil).SetJsonValue(st).Exec(); !rs.OK() {
		t.Fatalf("write session: %s", rs.ErrorMessage())
	}

	t.Cleanup(func() {
		_ = c.Close()
		data.Data = prevData
		data.ServerKeyMgr = prevServer
		data.UserKeyMgr = prevUser
		data.AppKeyMgr = prevApp
	})

	return appA, appB, sessionToken
}

func TestAppAuth_TokenExchange_AuthAndBinding(t *testing.T) {
	appA, appB, sessionToken := setupOpenTestEnv(t)

	const code = "code-for-app-a"
	entry := &iamapi.SignInAuthCode{
		AccessToken: sessionToken,
		Username:    "exuser",
		AppId:       appA.Id,
	}
	if rs := data.Data.NewWriter(iamapi.NsAuthCode(code), nil).SetJsonValue(entry).Exec(); !rs.OK() {
		t.Fatalf("write auth code: %s", rs.ErrorMessage())
	}

	callExchange := func(appAK *inauth.AccessKey) AppAuth_TokenExchangeResponse {
		body, _ := json.Marshal(AppAuth_TokenExchangeRequest{Code: code})
		ctx := newTestCtx(http.MethodPost, "/iam/v2/open/app-auth/token-exchange", body)
		if appAK != nil {
			tok := inauth.NewAppCredential(appAK).AuthToken()
			ctx.req.Header.Set("Authorization", "Bearer "+tok)
		}
		if err := AppAuth_TokenExchange(ctx); err != nil {
			t.Fatalf("handler error: %v", err)
		}
		var rsp AppAuth_TokenExchangeResponse
		if err := json.NewDecoder(ctx.rec.Body).Decode(&rsp); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		return rsp
	}

	// 1. Unauthenticated caller must be rejected.
	if rsp := callExchange(nil); rsp.Status.Code != "401" || rsp.AccessToken != "" {
		t.Fatalf("unauth exchange = %+v, want 401 and empty token", rsp)
	}

	// 2. Wrong app must receive 403 and NOT consume app A's code.
	if rsp := callExchange(appB); rsp.Status.Code != "403" || rsp.AccessToken != "" {
		t.Fatalf("wrong app exchange = %+v, want 403 and empty token", rsp)
	}

	// 3. Rightful app exchanges successfully once.
	if rsp := callExchange(appA); rsp.Status.Code != "200" || rsp.AccessToken != sessionToken {
		t.Fatalf("rightful app exchange = %+v, want 200 and session token", rsp)
	}

	// 4. Replay must fail with 404.
	if rsp := callExchange(appA); rsp.Status.Code != "404" || rsp.AccessToken != "" {
		t.Fatalf("replay exchange = %+v, want 404 and empty token", rsp)
	}
}
