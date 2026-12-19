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

package admin

import (
	"slices"

	"github.com/hooto/httpsrv/v2"
	"github.com/hooto/iam/v2/internal/apiserver"
	"github.com/hooto/iam/v2/pkg/iamapi"
)

// userMgrPasswdHidden is the masked sentinel returned to the frontend for the
// password field. When the admin submits it back unchanged, the password is
// left untouched on update.
const userMgrPasswdHidden = "************"

// authCtx extracts and validates the session token from cookie or Authorization
// header. Returns the authenticated user or renders 401.
func authCtx(ctx httpsrv.Ctx) *iamapi.User {
	return apiserver.AuthUser(ctx)
}

// authAdmin is authCtx with the additional requirement that the user holds the
// sysadmin role. Renders 403 and returns nil otherwise.
func authAdmin(ctx httpsrv.Ctx) *iamapi.User {
	u := authCtx(ctx)
	if u == nil {
		return nil
	}

	if !slices.Contains(u.Roles, iamapi.Role_Sysadmin) {
		_ = ctx.JSON(apiserver.NewStatusResponse("403", "Forbidden"))
		return nil
	}

	return u
}
