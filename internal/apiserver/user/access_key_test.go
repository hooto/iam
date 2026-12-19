package user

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

	"github.com/hooto/iam/v2/internal/store"
	"github.com/hooto/iam/v2/pkg/iamapi"
)

type userTestCtx struct {
	req  *http.Request
	rec  *httptest.ResponseRecorder
	body []byte
}

func newUserTestCtx(method, target string, body []byte, sessionToken string) *userTestCtx {
	req := httptest.NewRequest(method, target, bytes.NewReader(body))
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	if sessionToken != "" {
		req.Header.Set("Authorization", "Bearer "+sessionToken)
	}
	return &userTestCtx{req: req, rec: httptest.NewRecorder(), body: body}
}

func (c *userTestCtx) Request() *http.Request                        { return c.req }
func (c *userTestCtx) Response() http.ResponseWriter                 { return c.rec }
func (c *userTestCtx) SetResponse(w http.ResponseWriter)             {}
func (c *userTestCtx) SetRequest(r *http.Request)                    { c.req = r }
func (c *userTestCtx) Method() string                                { return c.req.Method }
func (c *userTestCtx) Path() string                                  { return c.req.URL.Path }
func (c *userTestCtx) IP() string                                    { return "127.0.0.1" }
func (c *userTestCtx) BaseURL() string                               { return "http://localhost" }
func (c *userTestCtx) Locale() string                                { return "" }
func (c *userTestCtx) Params(key string) string                      { return c.req.PathValue(key) }
func (c *userTestCtx) Query(key string, def ...string) string        { return c.req.URL.Query().Get(key) }
func (c *userTestCtx) Header(key string, def ...string) string       { return c.req.Header.Get(key) }
func (c *userTestCtx) Body() []byte                                  { return c.body }
func (c *userTestCtx) FormValue(key string, def ...string) string    { return c.req.FormValue(key) }
func (c *userTestCtx) Bind(out any) error                            { return json.Unmarshal(c.body, out) }
func (c *userTestCtx) Translate(locale, key string, args ...any) string { return key }
func (c *userTestCtx) SetHeader(key, value string) httpsrv.Ctx {
	c.rec.Header().Set(key, value)
	return c
}
func (c *userTestCtx) Status(code int) httpsrv.Ctx {
	c.rec.WriteHeader(code)
	return c
}
func (c *userTestCtx) JSON(v any) error {
	c.rec.Header().Set("Content-Type", "application/json")
	return json.NewEncoder(c.rec).Encode(v)
}
func (c *userTestCtx) Send(b []byte) error                              { _, err := c.rec.Write(b); return err }
func (c *userTestCtx) SendString(s string) error                        { _, err := c.rec.WriteString(s); return err }
func (c *userTestCtx) Redirect(status int, url string) error            { http.Redirect(c.rec, c.req, url, status); return nil }
func (c *userTestCtx) Render(name string, bind any, layouts ...string) error { return nil }
func (c *userTestCtx) Next() error                                      { return nil }

func setupUserTestEnv(t *testing.T) string {
	t.Helper()

	prevDB := store.DB
	prevServer := store.ServerKeyMgr
	prevUser := store.UserKeyMgr

	c, err := kvrep.NewReplica(&storage.Options{
		DataDirectory: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("open test replica: %v", err)
	}

	store.DB = c
	store.ServerKeyMgr = inauth.NewAccessKeyManager()
	store.UserKeyMgr = inauth.NewAccessKeyManager()

	serverAK := &inauth.AccessKey{
		Id:     "srv00001",
		Secret: "server-secret-0123456789abcdef012345",
		State:  inauth.AccessKey_State_Active,
	}
	store.ServerKeyMgr.Set(serverAK)

	now := time.Now().Unix()
	if !store.UserSet(&iamapi.User{
		Name:    "akuser",
		Roles:   []string{iamapi.Role_User},
		Status:  iamapi.UserStatusActive,
		Updated: now,
	}) {
		t.Fatal("seed user failed")
	}

	at := inauth.NewAccessToken()
	at.Header.Kid = serverAK.Id
	at.Claims.Sub = "akuser"
	at.Claims.Jti = "jti-ak-1"
	at.Claims.Iat = now
	at.Claims.Exp = now + 3600
	sessionToken, err := at.SignToken(store.ServerKeyMgr)
	if err != nil {
		t.Fatalf("sign session token: %v", err)
	}
	st := inauth.SessionToken{
		AccessToken:   at,
		IdentityToken: &inauth.IdentityToken{Roles: []string{iamapi.Role_User}},
	}
	if rs := store.DB.NewWriter(iamapi.NsUserSession(at.Claims.Jti, uint32(at.Claims.Exp)), nil).SetJsonValue(st).Exec(); !rs.OK() {
		t.Fatalf("write session: %s", rs.ErrorMessage())
	}

	t.Cleanup(func() {
		_ = c.Close()
		store.DB = prevDB
		store.ServerKeyMgr = prevServer
		store.UserKeyMgr = prevUser
	})

	return sessionToken
}

func TestAccessKeySet_StateValidationAndDisable(t *testing.T) {
	sessionToken := setupUserTestEnv(t)

	// 1. Create an access key.
	createBody, _ := json.Marshal(AccessKeySetRequest{Description: "cli-key"})
	createCtx := newUserTestCtx(http.MethodPut, "/iam/v2/user/keys/set", createBody, sessionToken)
	if err := AccessKeySet(createCtx); err != nil {
		t.Fatalf("create AccessKeySet error: %v", err)
	}
	var createRsp AccessKeySetResponse
	if err := json.NewDecoder(createCtx.rec.Body).Decode(&createRsp); err != nil {
		t.Fatalf("decode create response: %v", err)
	}
	if createRsp.Status.Code != "200" || createRsp.AccessKeyExport == "" || createRsp.Item == nil {
		t.Fatalf("unexpected create response: %+v", createRsp)
	}

	exportedAK, err := inauth.ParseAccessKey(createRsp.AccessKeyExport)
	if err != nil {
		t.Fatalf("parse exported key: %v", err)
	}
	keyID := createRsp.Item.Id

	// 2. Table-driven state updates.
	tests := []struct {
		name     string
		state    string
		wantCode string
	}{
		{name: "reject legacy disabled typo", state: "disabled", wantCode: "400"},
		{name: "reject arbitrary state", state: "revoked", wantCode: "400"},
		{name: "accept disable state", state: inauth.AccessKey_State_Disable, wantCode: "200"},
		{name: "accept active state", state: inauth.AccessKey_State_Active, wantCode: "200"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			body, _ := json.Marshal(AccessKeySetRequest{Id: keyID, State: tc.state})
			ctx := newUserTestCtx(http.MethodPut, "/iam/v2/user/keys/set", body, sessionToken)
			if err := AccessKeySet(ctx); err != nil {
				t.Fatalf("AccessKeySet error: %v", err)
			}
			var rsp AccessKeySetResponse
			if err := json.NewDecoder(ctx.rec.Body).Decode(&rsp); err != nil {
				t.Fatalf("decode response: %v", err)
			}
			if rsp.Status.Code != tc.wantCode {
				t.Fatalf("state=%q code=%q, want %q (msg=%q)", tc.state, rsp.Status.Code, tc.wantCode, rsp.Status.Message)
			}
			if tc.wantCode == "200" && rsp.Item != nil && rsp.Item.Secret != "" {
				t.Fatalf("update response leaked secret")
			}

			if tc.state == inauth.AccessKey_State_Disable {
				// Disabled key must fail verification.
				tokStr := inauth.NewAppCredential(exportedAK).AuthToken()
				parsed, err := inauth.ParseAccessToken(tokStr)
				if err != nil {
					t.Fatalf("parse token: %v", err)
				}
				if _, err := parsed.Verify(store.UserKeyMgr); err == nil {
					t.Fatal("disabled access key unexpectedly passed Verify")
				}

				// Disabled key must remain visible in AccessKeyList.
				listCtx := newUserTestCtx(http.MethodGet, "/iam/v2/user/keys/list", nil, sessionToken)
				if err := AccessKeyList(listCtx); err != nil {
					t.Fatalf("AccessKeyList error: %v", err)
				}
				var listRsp AccessKeyListResponse
				if err := json.NewDecoder(listCtx.rec.Body).Decode(&listRsp); err != nil {
					t.Fatalf("decode list response: %v", err)
				}
				found := false
				for _, item := range listRsp.Items {
					if item.Id == keyID && item.State == inauth.AccessKey_State_Disable {
						found = true
					}
				}
				if !found {
					t.Fatalf("disabled key %q missing from AccessKeyList: %+v", keyID, listRsp.Items)
				}
			}

			if tc.state == inauth.AccessKey_State_Active {
				tokStr := inauth.NewAppCredential(exportedAK).AuthToken()
				parsed, err := inauth.ParseAccessToken(tokStr)
				if err != nil {
					t.Fatalf("parse token: %v", err)
				}
				if _, err := parsed.Verify(store.UserKeyMgr); err != nil {
					t.Fatalf("re-enabled access key failed Verify: %v", err)
				}
			}
		})
	}
}
