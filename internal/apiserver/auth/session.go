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

package auth

import (
	"github.com/hooto/httpsrv/v2"
	"github.com/sysinner/innerstack/v2/pkg/inauth"

	"github.com/hooto/iam/v2/internal/apiserver"
)

type SessionRequest struct {
	AccessToken string `json:"access_token,omitempty"`
}

type SessionResponse struct {
	Status        inauth.ServiceStatus  `json:"status"`
	AuthClaims    *inauth.AuthClaims    `json:"auth_claims,omitempty"`
	IdentityToken *inauth.IdentityToken `json:"identity_token,omitempty"`
}

// resolveSessionToken returns bodyToken if non-empty, otherwise falls back to
// the HTTP-only session cookie.
func resolveSessionToken(ctx httpsrv.Ctx, bodyToken string) string {
	if bodyToken != "" {
		return bodyToken
	}
	if cookie, err := ctx.Request().Cookie(inauth.AppHttpHeaderKey); err == nil {
		return cookie.Value
	}
	return ""
}

// Session retrieves the current user session info including identity token.
func Session(ctx httpsrv.Ctx) error {

	var (
		req SessionRequest
		rsp = SessionResponse{}
	)
	defer ctx.JSON(&rsp)

	_ = ctx.Bind(&req)

	tokenStr := resolveSessionToken(ctx, req.AccessToken)
	if tokenStr == "" {
		rsp.Status = inauth.NewServiceStatus("401", "access token not found")
		return nil
	}

	st, _, err := apiserver.VerifySessionToken(tokenStr)
	if err != nil {
		rsp.Status = inauth.NewServiceStatus("401", "invalid access token : "+err.Error())
		return nil
	}

	rsp.Status = inauth.NewServiceStatus("200", "ok")
	rsp.AuthClaims = &st.AccessToken.Claims
	rsp.IdentityToken = st.IdentityToken

	return nil
}
