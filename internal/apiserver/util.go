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
	"net/http"
	"strings"

	"github.com/sysinner/innerstack/v2/pkg/inauth"

	"github.com/hooto/iam/v2/internal/data"
	"github.com/hooto/iam/v2/pkg/iamapi"
)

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

	ak := data.ServerKeyMgr.Key(token.Header.Kid)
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
	rs := data.Data.NewReader(key).Exec()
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

	user := data.UserGet(token.Claims.Sub)
	if user == nil || user.Status != iamapi.UserStatusActive {
		return nil, nil, errors.New("user not found or inactive")
	}

	return &st, user, nil
}

// RemoteAddr extracts the IP address from a RemoteAddr string (host:port format).
func RemoteAddr(ra string) string {
	if addridx := strings.Index(ra, ":"); addridx > 0 {
		return ra[:addridx]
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
	if rs := data.Data.NewReader(denyKey).Exec(); rs.OK() {
		if denyCount = int(rs.Item().Int64Value()); denyCount >= 20 {
			return denyCount, denyKey, fmt.Errorf(
				"too many requests (%d), please try again in 1 day later", denyCount)
		}
	}
	return denyCount, denyKey, nil
}

// UserAuthDenyIncr increments the deny counter for the given denyKey.
func UserAuthDenyIncr(denyCount int, denyKey []byte) {
	data.Data.NewWriter(denyKey, []byte(fmt.Sprintf("%d", denyCount+1))).
		SetTTL(86400e3).Exec()
}
