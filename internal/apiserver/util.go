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

package apiserver

import (
	"crypto/hmac"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/hooto/httpsrv/v2"
	"github.com/sysinner/innerstack/v2/pkg/inauth"

	"github.com/hooto/iam/v2/internal/store"
	"github.com/hooto/iam/v2/pkg/iamapi"
)

// StatusResponse wraps an inauth.ServiceStatus for JSON API responses.
type StatusResponse struct {
	// Status holds the response code and message.
	Status inauth.ServiceStatus `json:"status"`
}

// NewStatusResponse constructs a StatusResponse with the given code and message.
func NewStatusResponse(code, message string) *StatusResponse {
	return &StatusResponse{
		Status: inauth.NewServiceStatus(code, message),
	}
}

// ExtractRequestToken returns the token from the session cookie or the
// "Authorization: Bearer <token>" header.
func ExtractRequestToken(r *http.Request) string {
	if r == nil {
		return ""
	}
	if cookie, err := r.Cookie(inauth.AppHttpHeaderKey); err == nil && cookie.Value != "" {
		return cookie.Value
	}
	if h := r.Header.Get("Authorization"); h != "" {
		if token, ok := strings.CutPrefix(h, "Bearer "); ok {
			return token
		}
	}
	return ""
}

// AuthUser extracts and validates the session token from cookie or Authorization
// header. Returns the authenticated user or writes a 401 JSON response.
func AuthUser(ctx httpsrv.Ctx) *iamapi.User {
	tokenStr := ExtractRequestToken(ctx.Request())
	if tokenStr == "" {
		_ = ctx.JSON(NewStatusResponse("401", "Unauthorized"))
		return nil
	}
	_, user, err := VerifySessionToken(tokenStr)
	if err != nil || user == nil {
		_ = ctx.JSON(NewStatusResponse("401", "Unauthorized"))
		return nil
	}
	return user
}

// ResolveAppPermissions returns the deduplicated permissions on app granted to
// username given their roles. The app owner receives all app permissions.
func ResolveAppPermissions(app *iamapi.AppInstance, username string, roles []string) []string {
	if app == nil || len(app.Permissions) == 0 {
		return nil
	}
	var out []string
	for _, perm := range app.Permissions {
		if perm == nil || slices.Contains(out, perm.Permission) {
			continue
		}
		if app.User != username && !hasAnyRole(roles, perm.Roles) {
			continue
		}
		out = append(out, perm.Permission)
	}
	return out
}

func hasAnyRole(userRoles, allowed []string) bool {
	for _, r := range allowed {
		if slices.Contains(userRoles, r) {
			return true
		}
	}
	return false
}

// VerifySessionToken validates a long-lived browser session token against
// ServerKeyMgr, the persisted session record, and the active user status.
// Unlike inauth.AccessToken.Verify, it does not apply the 60s iat window.
func VerifySessionToken(rawToken string) (*inauth.SessionToken, *iamapi.User, error) {
	if rawToken == "" {
		return nil, nil, errors.New("access token is empty")
	}

	dotIdx := strings.LastIndexByte(rawToken, '.')
	if dotIdx < 0 {
		return nil, nil, errors.New("invalid access token")
	}
	signingString := rawToken[:dotIdx]
	signString := rawToken[dotIdx+1:]

	token, err := inauth.ParseAccessToken(rawToken)
	if err != nil {
		return nil, nil, err
	}
	if token.Header.Kid == "" || token.Claims.Sub == "" || token.Claims.Jti == "" {
		return nil, nil, errors.New("invalid access token claims")
	}
	if token.IsExpired() {
		return nil, nil, errors.New("access token expired")
	}
	if token.Header.Alg != "HS256" && token.Header.Alg != "HS512" {
		return nil, nil, errors.New("unsupported signing algorithm")
	}

	ak := store.ServerKeyMgr.Key(token.Header.Kid)
	if ak == nil || ak.State == inauth.AccessKey_State_Disable || ak.Secret == "" {
		return nil, nil, fmt.Errorf("server key(%s) not found or disabled", token.Header.Kid)
	}

	expectedSig, err := inauth.Signers.Signer(token.Header.Alg).Sign(signingString, ak.Secret)
	if err != nil {
		return nil, nil, err
	}
	gotSig, err := base64.RawURLEncoding.DecodeString(signString)
	if err != nil || !hmac.Equal(expectedSig, gotSig) {
		return nil, nil, errors.New("verify denied")
	}

	key := iamapi.NsUserSession(token.Claims.Jti, uint32(token.Claims.Exp))
	rs := store.DB.NewReader(key).Exec()
	if !rs.OK() {
		return nil, nil, errors.New("session not found")
	}

	var st inauth.SessionToken
	if err := rs.Item().JsonDecode(&st); err != nil {
		return nil, nil, errors.New("failed to decode session")
	}
	if st.AccessToken == nil || st.AccessToken.Claims.Sub != token.Claims.Sub {
		return nil, nil, errors.New("session mismatch")
	}

	user := store.UserGet(token.Claims.Sub)
	if user == nil || user.Status != iamapi.UserStatusActive {
		return nil, nil, errors.New("user not found or inactive")
	}

	return &st, user, nil
}

// RemoteAddr extracts the host IP address from a host:port string or bare IP.
// Falls back to "127.0.0.1" when ra cannot be parsed.
func RemoteAddr(ra string) string {
	if host, _, err := net.SplitHostPort(ra); err == nil && host != "" {
		return host
	}
	if ip := net.ParseIP(ra); ip != nil {
		return ip.String()
	}
	return "127.0.0.1"
}

// UserAuthDenyCheck checks if the user+IP combination has exceeded the auth
// deny threshold. Returns (denyCount, denyKey, error) where error is non-nil
// when the request should be rejected.
func UserAuthDenyCheck(username string, req *http.Request) (int, []byte, error) {
	addr := RemoteAddr(req.RemoteAddr)
	denyCount := 0
	denyKey := iamapi.NsUserAuthDeny(username, addr)
	if rs := store.DB.NewReader(denyKey).Exec(); rs.OK() {
		if denyCount = int(rs.Item().Int64Value()); denyCount >= 20 {
			return denyCount, denyKey, fmt.Errorf(
				"too many requests (%d), please try again in 1 day later", denyCount)
		}
	}
	return denyCount, denyKey, nil
}

// UserAuthDenyIncr increments the deny counter for the given denyKey.
func UserAuthDenyIncr(denyCount int, denyKey []byte) {
	store.DB.NewWriter(denyKey, []byte(strconv.Itoa(denyCount+1))).
		SetTTL(86400e3).Exec()
}
