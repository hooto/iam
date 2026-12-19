package open

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hooto/httpsrv/v2"
	"github.com/sysinner/innerstack/v2/pkg/inauth"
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
