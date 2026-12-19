package data

import (
	"fmt"
	"testing"

	"github.com/lynkdb/kvgo/v2/pkg/kvrep"
	"github.com/lynkdb/kvgo/v2/pkg/storage"
	"github.com/sysinner/innerstack/v2/pkg/inauth"

	"github.com/hooto/iam/v2/pkg/iamapi"
)

func setupTestDB(t *testing.T) {
	t.Helper()

	prevData := Data
	prevServerKeyMgr := ServerKeyMgr
	prevUserKeyMgr := UserKeyMgr
	prevAppKeyMgr := AppKeyMgr
	prevUserCaches := userCaches
	prevUserGroupCaches := userGroupCaches
	prevUserGroupMaps := userGroupMaps
	prevUserRefreshed := userRefreshed

	c, err := kvrep.NewReplica(&storage.Options{
		DataDirectory: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("open test replica: %v", err)
	}

	Data = c
	ServerKeyMgr = inauth.NewAccessKeyManager()
	UserKeyMgr = inauth.NewAccessKeyManager()
	AppKeyMgr = inauth.NewAccessKeyManager()
	userCaches = map[string]*iamapi.User{}
	userGroupCaches = map[string]*iamapi.User{}
	userGroupMaps = map[string][]string{}
	userRefreshed = 0

	t.Cleanup(func() {
		_ = c.Close()
		Data = prevData
		ServerKeyMgr = prevServerKeyMgr
		UserKeyMgr = prevUserKeyMgr
		AppKeyMgr = prevAppKeyMgr
		userCaches = prevUserCaches
		userGroupCaches = prevUserGroupCaches
		userGroupMaps = prevUserGroupMaps
		userRefreshed = prevUserRefreshed
	})
}

func TestLoadAppKeys_Pagination(t *testing.T) {
	setupTestDB(t)

	const total = 1050
	for i := 0; i < total; i++ {
		app := iamapi.AppInstance{
			ID:        fmt.Sprintf("%016x", i+1),
			Name:      fmt.Sprintf("app-%d", i),
			User:      "sysadmin",
			SecretKey: fmt.Sprintf("secret-%016d", i),
		}
		if rs := Data.NewWriter(iamapi.NsAppInstance(app.ID), nil).SetJsonValue(app).Exec(); !rs.OK() {
			t.Fatalf("seed app %d: %s", i, rs.ErrorMessage())
		}
	}

	if err := loadAppKeys(); err != nil {
		t.Fatalf("loadAppKeys error: %v", err)
	}

	if got := AppKeyMgr.Count(); got != total {
		t.Fatalf("loaded keys = %d, want %d", got, total)
	}
}
