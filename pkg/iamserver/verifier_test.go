package iamserver

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hooto/iam/v2/pkg/iamapi"
)

type roundTripFunc func(req *http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return fn(req)
}

func jsonHTTPResponse(status int, payload any) *http.Response {
	b, _ := json.Marshal(payload)
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(bytes.NewReader(b)),
	}
}

func makeRawJWT(header, claims map[string]any, sig string) string {
	hb, _ := json.Marshal(header)
	cb, _ := json.Marshal(claims)
	return base64.RawURLEncoding.EncodeToString(hb) + "." +
		base64.RawURLEncoding.EncodeToString(cb) + "." + sig
}

func newTestVerifier(t *testing.T, rt http.RoundTripper) *verifier {
	t.Helper()

	prev := iamHttpClient
	iamHttpClient = &http.Client{
		Timeout:   10 * time.Second,
		Transport: rt,
	}
	t.Cleanup(func() {
		iamHttpClient = prev
	})

	v := &verifier{
		sessions:   make(map[string]*sessionCacheEntry),
		akSessions: make(map[string]*akCacheEntry),
	}
	if err := v.Setup(&AppAuthConfig{
		AppId:     "app00001",
		SecretKey: "app-secret-0123456789abcdef01234567",
		BaseURL:   "https://iam.test",
	}); err != nil {
		t.Fatalf("setup verifier: %v", err)
	}
	return v
}

func TestVerifier_BrowserSessionCacheByDigest(t *testing.T) {
	now := time.Now().Unix()
	validTok := makeRawJWT(
		map[string]any{"alg": "HS256", "kid": "srv01"},
		map[string]any{"sub": "alice", "jti": "jti-same", "iat": now, "exp": now + 3600},
		"valid-signature",
	)
	forgedTok := makeRawJWT(
		map[string]any{"alg": "HS256", "kid": "srv01"},
		map[string]any{"sub": "alice", "jti": "jti-same", "iat": now, "exp": now + 3600},
		"forged-signature",
	)
	expiredTok := makeRawJWT(
		map[string]any{"alg": "HS256", "kid": "srv01"},
		map[string]any{"sub": "alice", "jti": "jti-exp", "iat": now - 7200, "exp": now - 10},
		"valid-signature",
	)

	var calls atomic.Int32
	v := newTestVerifier(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
		calls.Add(1)
		var body struct {
			AccessToken string `json:"access_token"`
		}
		_ = json.NewDecoder(req.Body).Decode(&body)
		if body.AccessToken == validTok {
			return jsonHTTPResponse(http.StatusOK, map[string]any{
				"status":         map[string]string{"code": "200", "message": "ok"},
				"identity_token": map[string]any{"roles": []string{"user"}},
			}), nil
		}
		return jsonHTTPResponse(http.StatusOK, map[string]any{
			"status": map[string]string{"code": "401", "message": "verify denied"},
		}), nil
	}))

	// 1. Valid token hits IAM once, then reuses cache.
	if _, err := v.Auth(validTok); err != nil {
		t.Fatalf("first Auth failed: %v", err)
	}
	if _, err := v.Auth(validTok); err != nil {
		t.Fatalf("cached Auth failed: %v", err)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("expected 1 IAM call for cached token, got %d", got)
	}

	// 2. Forged token with identical jti must NOT hit cache.
	if _, err := v.Auth(forgedTok); err == nil {
		t.Fatal("forged token with same jti unexpectedly succeeded in Auth")
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("expected forged token to hit IAM (2 calls), got %d", got)
	}

	// 3. Session() also rejects forged token with same jti.
	if sess := v.Session(forgedTok); sess.(*userSession).AuthClaims != nil {
		t.Fatal("forged token unexpectedly returned AuthClaims in Session")
	}

	// 4. Expired token is rejected locally without calling IAM.
	callsBefore := calls.Load()
	if _, err := v.Auth(expiredTok); err == nil {
		t.Fatal("expired token unexpectedly succeeded")
	}
	if calls.Load() != callsBefore {
		t.Fatalf("expired token should not call IAM: before=%d after=%d", callsBefore, calls.Load())
	}
}

func TestVerifier_AccessKeyResolveCacheAndNonce(t *testing.T) {
	now := time.Now().Unix()
	validAKTok := makeRawJWT(
		map[string]any{"alg": "HS256", "kid": "ak001"},
		map[string]any{"iat": now, "exp": now + 60},
		"valid-ak-sig",
	)
	forgedAKTok := makeRawJWT(
		map[string]any{"alg": "HS256", "kid": "ak001"},
		map[string]any{"iat": now, "exp": now + 60},
		"forged-ak-sig",
	)
	nonceAKTok := makeRawJWT(
		map[string]any{"alg": "HS256", "kid": "ak001"},
		map[string]any{"iat": now, "exp": now + 60, "nonce": "n-123"},
		"valid-nonce-sig",
	)

	var calls atomic.Int32
	v := newTestVerifier(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
		calls.Add(1)
		var body struct {
			AccessToken string `json:"access_token"`
		}
		_ = json.NewDecoder(req.Body).Decode(&body)
		if body.AccessToken == validAKTok || body.AccessToken == nonceAKTok {
			return jsonHTTPResponse(http.StatusOK, map[string]any{
				"status":         map[string]string{"code": "200", "message": "ok"},
				"user":           "alice",
				"identity_token": map[string]any{"roles": []string{"user"}, "scopes": []string{"app=app00001", "read"}},
			}), nil
		}
		return jsonHTTPResponse(http.StatusOK, map[string]any{
			"status": map[string]string{"code": "401", "message": "verify denied"},
		}), nil
	}))

	// 1. Reusable access-key token (no nonce) caches by full token digest.
	s1 := v.Resolve(validAKTok).(*userSession)
	if s1.AuthClaims == nil || s1.AuthClaims.Sub != "alice" || !s1.accessKey {
		t.Fatalf("unexpected resolved session: %+v", s1)
	}
	s2 := v.Resolve(validAKTok).(*userSession)
	if s2.AuthClaims == nil || s2.AuthClaims.Sub != "alice" {
		t.Fatalf("unexpected cached resolved session: %+v", s2)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("expected 1 introspect call for cached AK token, got %d", got)
	}

	// 2. Forged token sharing the same kid must NOT hit cache.
	sForged := v.Resolve(forgedAKTok).(*userSession)
	if sForged.AuthClaims != nil {
		t.Fatal("forged AK token with same kid unexpectedly bypassed verification")
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("expected forged AK token to hit IAM (2 calls), got %d", got)
	}

	// 3. Single-use token carrying a nonce must always hit IAM.
	_ = v.Resolve(nonceAKTok)
	_ = v.Resolve(nonceAKTok)
	if got := calls.Load(); got != 4 {
		t.Fatalf("expected nonce token to bypass cache every time (4 calls), got %d", got)
	}
}

func TestVerifier_Ping_ConcurrentAndTimeout(t *testing.T) {
	if iamHttpClient.Timeout <= 0 {
		t.Fatalf("iamHttpClient.Timeout = %v, want > 0", iamHttpClient.Timeout)
	}

	// Test concurrent success path.
	vOK := newTestVerifier(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
		return jsonHTTPResponse(http.StatusOK, map[string]any{
			"status": map[string]string{"code": "200", "message": "ok"},
		}), nil
	}))
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := vOK.Ping(); err != nil {
				t.Errorf("unexpected Ping error: %v", err)
			}
		}()
	}
	wg.Wait()

	// Test concurrent failure backoff path.
	vErr := newTestVerifier(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
		return jsonHTTPResponse(http.StatusOK, map[string]any{
			"status": map[string]string{"code": "500", "message": "iam down"},
		}), nil
	}))
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := vErr.Ping(); err == nil {
				t.Errorf("expected Ping error, got nil")
			}
		}()
	}
	wg.Wait()
}

func TestVerifier_Update_DoesNotHoldLock(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})

	v := newTestVerifier(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
		close(entered)
		<-release
		return jsonHTTPResponse(http.StatusOK, map[string]any{
			"status": map[string]string{"code": "200", "message": "ok"},
		}), nil
	}))

	done := make(chan error, 1)
	go func() {
		done <- v.Update(&iamapi.AppInstance{ID: "app00001", Version: "1.0.0"})
	}()

	<-entered
	cfgDone := make(chan *AppAuthConfig, 1)
	go func() {
		cfgDone <- v.Config()
	}()

	select {
	case cfg := <-cfgDone:
		if cfg == nil || cfg.AppId != "app00001" {
			t.Fatalf("unexpected cfg: %+v", cfg)
		}
	case <-time.After(500 * time.Millisecond):
		close(release)
		t.Fatal("v.Config() blocked while v.Update() was performing network I/O")
	}

	close(release)
	if err := <-done; err != nil {
		t.Fatalf("Update failed: %v", err)
	}
}

func TestIsSameSite(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "https://app.example.com/login", nil)
	tests := []struct {
		name string
		raw  string
		want bool
	}{
		{name: "relative path", raw: "/dashboard", want: true},
		{name: "relative with query", raw: "/dashboard?tab=1", want: true},
		{name: "same host https", raw: "https://app.example.com/dashboard", want: true},
		{name: "same host case insensitive", raw: "https://APP.EXAMPLE.COM/dashboard", want: true},
		{name: "external host", raw: "https://evil.example.com/phish", want: false},
		{name: "protocol relative", raw: "//evil.example.com/phish", want: false},
		{name: "triple slash relative", raw: "///evil.example.com", want: false},
		{name: "javascript scheme", raw: "javascript:alert(1)", want: false},
		{name: "data scheme", raw: "data:text/html,hi", want: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			u, err := url.Parse(tc.raw)
			if err != nil {
				t.Fatalf("parse %q: %v", tc.raw, err)
			}
			if got := isSameSite(u, req); got != tc.want {
				t.Fatalf("isSameSite(%q) = %v, want %v", tc.raw, got, tc.want)
			}
		})
	}
}
