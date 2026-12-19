// Copyright 2014 Eryx <evorui at gmail dot com>, All rights reserved.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package iamserver

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/hooto/iam/v2/pkg/iamapi"
	"github.com/sysinner/innerstack/v2/pkg/inauth"
)

type Verifier interface {
	Setup(cfg *AppAuthConfig) error
	Config() *AppAuthConfig
	Ping() error
	Update(app *iamapi.AppInstance) error
	Auth(accessToken any) (*inauth.SessionToken, error)

	Session(accessToken any) UserSession

	// Resolve is the single entry point that serves both browser sessions
	// (cookie/sub token, delegated to Session) and CLI access-key tokens
	// (Authorization: Bearer, resolved via /open/app-auth/introspect). The
	// app's request handler can call Resolve for every incoming request
	// without knowing which credential type the caller used.
	Resolve(accessToken any) UserSession
}

var AppVerifier Verifier = &verifier{
	sessions:   make(map[string]*sessionCacheEntry),
	akSessions: make(map[string]*akCacheEntry),
}

// sessionCacheTTL bounds how long a verified browser session token is cached
// locally at the app before re-validating with IAM.
const sessionCacheTTL = 60 * time.Second

// accessKeyCacheTTL bounds how long an introspected access-key identity is
// trusted at the app without re-hitting IAM. It also bounds revocation
// latency: a key disabled at IAM stays usable at the app for at most this
// duration. Aligned with the 60s lifetime of an access-key-signed token.
const accessKeyCacheTTL = 60 * time.Second

// cachePruneThreshold triggers lazy eviction of expired cache entries on write.
const cachePruneThreshold = 256

// sessionCacheEntry caches a verified browser session token keyed by token digest.
type sessionCacheEntry struct {
	// token is the verified session token.
	token *inauth.SessionToken

	// expAt bounds how long this cache entry stays valid.
	expAt time.Time
}

// akCacheEntry caches a resolved access-key session keyed by token digest.
type akCacheEntry struct {
	// sess is the resolved user session.
	sess *userSession

	// expAt bounds how long this cache entry stays valid.
	expAt time.Time
}

func tokenCacheKey(rawToken string) string {
	sum := sha256.Sum256([]byte(rawToken))
	return hex.EncodeToString(sum[:])
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

type verifier struct {
	mu sync.RWMutex

	cfg *AppAuthConfig

	cfgFailCnt int
	cfgLastErr error
	cfgExpAt   time.Time

	sessions   map[string]*sessionCacheEntry
	akSessions map[string]*akCacheEntry
}

func (v *verifier) pruneExpiredLocked(now time.Time) {
	if len(v.sessions) > cachePruneThreshold {
		for k, entry := range v.sessions {
			if !now.Before(entry.expAt) || entry.token == nil || entry.token.AccessToken == nil || entry.token.AccessToken.IsExpired() {
				delete(v.sessions, k)
			}
		}
	}
	if len(v.akSessions) > cachePruneThreshold {
		for k, entry := range v.akSessions {
			if !now.Before(entry.expAt) {
				delete(v.akSessions, k)
			}
		}
	}
}

func (v *verifier) Setup(cfg *AppAuthConfig) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if cfg == nil {
		return errors.New("config is nil")
	}
	v.cfg = cfg
	return nil
}

func (v *verifier) Config() *AppAuthConfig {
	v.mu.RLock()
	defer v.mu.RUnlock()
	return v.cfg
}

func (v *verifier) Ping() error {
	v.mu.RLock()
	cfg := v.cfg
	if err := cfg.Valid(); err != nil {
		v.mu.RUnlock()
		return err
	}
	if time.Now().Before(v.cfgExpAt) {
		err := v.cfgLastErr
		v.mu.RUnlock()
		return err
	}
	v.mu.RUnlock()

	err := pingConfig(cfg)

	v.mu.Lock()
	v.cfgLastErr = err
	if err == nil {
		v.cfgFailCnt = 0
		v.cfgExpAt = time.Now().Add(300 * time.Second)
	} else {
		v.cfgFailCnt++
		sec := 1 << (v.cfgFailCnt - 1)
		if sec > 60 || v.cfgFailCnt > 6 {
			sec = 60
		}
		v.cfgExpAt = time.Now().Add(time.Duration(sec) * time.Second)
	}
	v.mu.Unlock()
	return err
}

func pingConfig(cfg *AppAuthConfig) error {
	ac, err := cfg.NewAppCredential()
	if err != nil {
		return err
	}
	at := ac.AuthToken()

	var rsp struct {
		Status inauth.ServiceStatus `json:"status"`
	}
	if err := iamPost(
		cfg.BaseURL, "/v2/open/app-auth/verify",
		at,
		map[string]string{
			"app_id": cfg.AppId,
		},
		&rsp,
	); err != nil {
		return err
	}

	if rsp.Status.Code != "200" {
		return errors.New("Verification failed: " + rsp.Status.Message)
	}

	return nil
}

// extractAccessToken pulls the raw access-token string from a string value or
// an *http.Request. When preferBearer is set, an "Authorization: Bearer"
// header wins over the session cookie (Resolve, for CLI access keys); otherwise
// only the cookie is consulted (Auth/Session, browser flow).
func (v *verifier) extractAccessToken(at any, preferBearer bool) (string, error) {
	switch ats := at.(type) {
	case string:
		return ats, nil
	case *http.Request:
		if preferBearer {
			if h := ats.Header.Get("Authorization"); h != "" {
				if parts := strings.SplitN(h, " ", 2); len(parts) == 2 && parts[0] == "Bearer" {
					return parts[1], nil
				}
			}
		}
		cookie, err := ats.Cookie(inauth.AppHttpHeaderKey)
		if err != nil {
			return "", err
		}
		return cookie.Value, nil
	default:
		return "", errors.New("invalid access token type")
	}
}

func (v *verifier) Auth(at any) (*inauth.SessionToken, error) {

	cfg := v.Config()
	if err := cfg.Valid(); err != nil {
		return nil, err
	}

	accessToken, err := v.extractAccessToken(at, false)
	if err != nil {
		return nil, err
	}

	token, err := inauth.ParseAccessToken(accessToken)
	if err != nil {
		return nil, err
	}
	if token == nil {
		return nil, errors.New("invalid access token")
	}
	if token.IsExpired() {
		return nil, errors.New("access token expired")
	}

	cacheKey := tokenCacheKey(accessToken)
	now := time.Now()

	v.mu.RLock()
	entry, ok := v.sessions[cacheKey]
	v.mu.RUnlock()
	if ok && now.Before(entry.expAt) && entry.token != nil && entry.token.AccessToken != nil && !entry.token.AccessToken.IsExpired() {
		return entry.token, nil
	}

	ac, err := cfg.NewAppCredential()
	if err != nil {
		return nil, err
	}
	aat := ac.AuthToken()

	var rsp struct {
		Status        inauth.ServiceStatus  `json:"status"`
		IdentityToken *inauth.IdentityToken `json:"identity_token,omitempty"`
	}

	err = iamPost(
		cfg.BaseURL, "/v2/open/app-auth/session",
		aat,
		map[string]string{
			"app_id":       cfg.AppId,
			"access_token": accessToken,
		},
		&rsp,
	)
	if err != nil {
		return nil, err
	}

	session := &inauth.SessionToken{
		AccessToken:   token,
		IdentityToken: rsp.IdentityToken,
	}
	expAt := minTime(time.Now().Add(sessionCacheTTL), time.Unix(token.Claims.Exp, 0))
	v.mu.Lock()
	v.pruneExpiredLocked(time.Now())
	v.sessions[cacheKey] = &sessionCacheEntry{
		token: session,
		expAt: expAt,
	}
	v.mu.Unlock()

	return session, nil
}

func (v *verifier) Update(app *iamapi.AppInstance) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.cfg == nil {
		return errors.New("config is not set")
	}
	if app == nil {
		return errors.New("app instance is nil")
	}
	if app.ID != v.cfg.AppId {
		return errors.New("app instance ID does not match config AppId")
	}

	ac, err := v.cfg.NewAppCredential()
	if err != nil {
		return err
	}
	aat := ac.AuthToken()

	var rsp struct {
		Status inauth.ServiceStatus `json:"status"`
	}

	if err = iamPost(
		v.cfg.BaseURL, "/v2/open/app-auth/update",
		aat,
		map[string]any{
			"app_id":      v.cfg.AppId,
			"version":     app.Version,
			"permissions": app.Permissions,
		},
		&rsp,
	); err != nil {
		return err
	}

	return nil
}

func (v *verifier) Session(at any) UserSession {

	cfg := v.Config()
	sess := &userSession{
		cfg: cfg,
	}

	if err := cfg.Valid(); err != nil {
		return sess
	}

	accessToken, err := v.extractAccessToken(at, false)
	if err != nil {
		sess.authError = err
		return sess
	}

	token, err := inauth.ParseAccessToken(accessToken)
	if err != nil {
		sess.authError = err
		return sess
	}
	if token == nil {
		sess.authError = errors.New("invalid access token")
		return sess
	}
	if token.IsExpired() {
		sess.authError = errors.New("access token expired")
		return sess
	}

	cacheKey := tokenCacheKey(accessToken)
	now := time.Now()

	v.mu.RLock()
	entry, ok := v.sessions[cacheKey]
	v.mu.RUnlock()
	if ok && now.Before(entry.expAt) && entry.token != nil && entry.token.AccessToken != nil && !entry.token.AccessToken.IsExpired() {
		sess.AuthClaims = &entry.token.AccessToken.Claims
		sess.IdentityToken = entry.token.IdentityToken
		return sess
	}

	ac, err := cfg.NewAppCredential()
	if err != nil {
		sess.authError = err
		return sess
	}
	aat := ac.AuthToken()

	var rsp struct {
		Status        inauth.ServiceStatus  `json:"status"`
		IdentityToken *inauth.IdentityToken `json:"identity_token,omitempty"`
	}

	err = iamPost(
		cfg.BaseURL, "/v2/open/app-auth/session",
		aat,
		map[string]string{
			"app_id":       cfg.AppId,
			"access_token": accessToken,
		},
		&rsp,
	)
	if err != nil {
		sess.authError = err
		return sess
	}

	session := &inauth.SessionToken{
		AccessToken:   token,
		IdentityToken: rsp.IdentityToken,
	}
	expAt := minTime(time.Now().Add(sessionCacheTTL), time.Unix(token.Claims.Exp, 0))
	v.mu.Lock()
	v.pruneExpiredLocked(time.Now())
	v.sessions[cacheKey] = &sessionCacheEntry{
		token: session,
		expAt: expAt,
	}
	v.mu.Unlock()

	sess.AuthClaims = &session.AccessToken.Claims
	sess.IdentityToken = session.IdentityToken
	return sess
}

// Resolve authenticates an incoming request using either a browser session
// (cookie) or a CLI access-key token (Authorization: Bearer). Browser session
// tokens carry a Sub claim and are delegated to Session. Access-key tokens
// (no Sub) are verified at IAM via /open/app-auth/introspect; reusable tokens
// without a nonce are cached by full signed token digest for accessKeyCacheTTL,
// while single-use tokens with a nonce always hit IAM.
func (v *verifier) Resolve(at any) UserSession {

	cfg := v.Config()
	sess := &userSession{cfg: cfg}

	if err := cfg.Valid(); err != nil {
		return sess
	}

	accessToken, err := v.extractAccessToken(at, true)
	if err != nil {
		sess.authError = err
		return sess
	}

	token, err := inauth.ParseAccessToken(accessToken)
	if err != nil {
		sess.authError = err
		return sess
	}
	if token == nil {
		sess.authError = errors.New("invalid access token")
		return sess
	}

	// browser session token -> reuse the existing session resolution.
	// Pass the extracted token string so a Sub token carried in the
	// Authorization header is resolved just like a cookie-based one.
	if token.Claims.Sub != "" {
		return v.Session(accessToken)
	}

	// access-key token: reject locally if already expired
	if token.IsExpired() {
		sess.authError = errors.New("access token expired")
		return sess
	}

	// Reusable access-key tokens (no nonce) are cached by full signed token
	// digest so forged tokens sharing a kid can never hit the cache.
	// Single-use tokens carrying a nonce always hit IAM for replay enforcement.
	cacheable := token.Claims.Nonce == ""
	cacheKey := tokenCacheKey(accessToken)
	if cacheable {
		now := time.Now()
		v.mu.RLock()
		entry, ok := v.akSessions[cacheKey]
		v.mu.RUnlock()
		if ok && now.Before(entry.expAt) {
			return entry.sess
		}
	}

	ac, err := cfg.NewAppCredential()
	if err != nil {
		sess.authError = err
		return sess
	}

	var rsp struct {
		Status        inauth.ServiceStatus  `json:"status"`
		User          string                `json:"user,omitempty"`
		IdentityToken *inauth.IdentityToken `json:"identity_token,omitempty"`
	}

	if err = iamPost(
		cfg.BaseURL, "/v2/open/app-auth/introspect",
		ac.AuthToken(),
		map[string]string{"access_token": accessToken},
		&rsp,
	); err != nil {
		sess.authError = err
		return sess
	}

	if rsp.Status.Code != "200" {
		if rsp.Status.Message != "" {
			sess.authError = errors.New(rsp.Status.Message)
		} else {
			sess.authError = errors.New("server error")
		}
		return sess
	}

	resolved := &userSession{
		cfg:           cfg,
		accessKey:     true,
		AuthClaims:    &inauth.AuthClaims{Sub: rsp.User, Exp: token.Claims.Exp},
		IdentityToken: rsp.IdentityToken,
	}

	if cacheable {
		expAt := minTime(time.Now().Add(accessKeyCacheTTL), time.Unix(token.Claims.Exp, 0))
		v.mu.Lock()
		v.pruneExpiredLocked(time.Now())
		v.akSessions[cacheKey] = &akCacheEntry{
			sess:  resolved,
			expAt: expAt,
		}
		v.mu.Unlock()
	}

	return resolved
}
