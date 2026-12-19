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

package store

import (
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/hooto/iam/v2/pkg/iamapi"
)

func cloneUser(u *iamapi.User) *iamapi.User {
	if u == nil {
		return nil
	}
	cp := *u
	cp.Roles = slices.Clone(u.Roles)
	cp.Owners = slices.Clone(u.Owners)
	cp.Members = slices.Clone(u.Members)
	cp.Keys = u.Keys.Clone()
	return &cp
}

func indexUserGroupLocked(user *iamapi.User) {
	if user.Type != iamapi.UserTypeGroup {
		return
	}
	userGroupCaches[user.Name] = user
	for _, kv := range append(slices.Clone(user.Members), user.Owners...) {
		if !slices.Contains(userGroupMaps[kv], user.Name) {
			userGroupMaps[kv] = append(userGroupMaps[kv], user.Name)
		}
	}
}

var (
	userMu          sync.RWMutex
	userCaches      = map[string]*iamapi.User{}
	userGroupCaches = map[string]*iamapi.User{}
	userGroupMaps   = map[string][]string{}
	userRefreshed   = int64(0)
)

func UserList() map[string]*iamapi.User {

	userCacheRefresh()

	userMu.RLock()
	defer userMu.RUnlock()

	out := make(map[string]*iamapi.User, len(userCaches))
	for k, v := range userCaches {
		out[k] = cloneUser(v)
	}
	return out
}

func UserGet(name string) *iamapi.User {

	userCacheRefresh()

	userMu.RLock()
	if p, ok := userCaches[name]; ok {
		userMu.RUnlock()
		return cloneUser(p)
	}
	userMu.RUnlock()

	userMu.Lock()
	defer userMu.Unlock()

	if p, ok := userCaches[name]; ok {
		return cloneUser(p)
	}

	var user iamapi.User
	if rs := DB.NewReader(iamapi.NsUser(name)).Exec(); !rs.OK() {
		return nil
	} else if err := rs.Item().JsonDecode(&user); err != nil {
		return nil
	}

	userCaches[name] = &user
	indexUserGroupLocked(&user)

	return cloneUser(&user)
}

func UserSet(user *iamapi.User) bool {

	userCacheRefresh()

	userMu.Lock()
	defer userMu.Unlock()

	if rs := DB.NewWriter(iamapi.NsUser(user.Name), nil).SetJsonValue(user).
		Exec(); !rs.OK() {
		return false
	}

	cp := cloneUser(user)
	userCaches[user.Name] = cp
	indexUserGroupLocked(cp)
	return true
}

func UserGroupList() map[string]*iamapi.User {

	userCacheRefresh()

	userMu.RLock()
	defer userMu.RUnlock()

	out := make(map[string]*iamapi.User, len(userGroupCaches))
	for k, v := range userGroupCaches {
		out[k] = cloneUser(v)
	}
	return out
}

func UserGroups(name string) []string {

	userMu.RLock()
	defer userMu.RUnlock()

	if v, ok := userGroupMaps[name]; ok {
		return slices.Clone(v)
	}
	return nil
}

func userCacheRefresh() {
	tn := time.Now().Unix()

	userMu.RLock()
	if (userRefreshed + 600) > tn {
		userMu.RUnlock()
		return
	}
	userMu.RUnlock()

	userMu.Lock()
	defer userMu.Unlock()

	if (userRefreshed + 600) > tn {
		return
	}

	offset := iamapi.NsUser("")
	cutset := PrefixEnd(offset)

	for {

		rs := DB.NewRanger(offset, cutset).SetLimit(1000).Exec()
		if !rs.OK() {
			break
		}

		for _, obj := range rs.Items {

			var user iamapi.User
			if err := obj.JsonDecode(&user); err != nil {
				continue
			}

			offset = iamapi.NsUser(user.Name)

			p, ok := userCaches[user.Name]
			if ok && p.Updated >= user.Updated {
				continue
			}

			userCaches[user.Name] = &user
			indexUserGroupLocked(&user)
		}

		if !rs.NextResultSet {
			break
		}
	}

	slog.Debug("store/user cache refreshed", "count", len(userCaches))

	userRefreshed = tn
}
