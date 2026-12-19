package store

import (
	"bytes"
	"fmt"
	"testing"

	"github.com/lynkdb/kvgo/v2/pkg/kvrep"
	"github.com/lynkdb/kvgo/v2/pkg/storage"
	"github.com/sysinner/innerstack/v2/pkg/inauth"

	"github.com/hooto/iam/v2/pkg/iamapi"
)

func setupTestDB(t *testing.T) {
	t.Helper()

	prevDB := DB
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

	DB = c
	ServerKeyMgr = inauth.NewAccessKeyManager()
	UserKeyMgr = inauth.NewAccessKeyManager()
	AppKeyMgr = inauth.NewAccessKeyManager()
	userCaches = map[string]*iamapi.User{}
	userGroupCaches = map[string]*iamapi.User{}
	userGroupMaps = map[string][]string{}
	userRefreshed = 0

	t.Cleanup(func() {
		_ = c.Close()
		DB = prevDB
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
		if rs := DB.NewWriter(iamapi.NsAppInstance(app.ID), nil).SetJsonValue(app).Exec(); !rs.OK() {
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

func TestPrefixEnd_NoMutation(t *testing.T) {
	raw := make([]byte, 5, 16)
	copy(raw, "iam/u")
	end := PrefixEnd(raw)
	if !bytes.Equal(end, []byte("iam/u\xff")) {
		t.Fatalf("PrefixEnd = %q, want %q", end, "iam/u\xff")
	}
	if len(raw) != 5 || string(raw) != "iam/u" {
		t.Fatalf("original prefix mutated: %q", raw)
	}
	end[0] = 'x'
	if raw[0] != 'i' {
		t.Fatalf("mutating PrefixEnd aliased original slice")
	}
}

func TestAccessKeyInitData_ShortSecret(t *testing.T) {
	setupTestDB(t)

	ak := &inauth.AccessKey{
		Id:     "akshort1",
		User:   "sysadmin",
		Secret: "abc",
	}
	if err := AccessKeyInitData(ak); err != nil {
		t.Fatalf("AccessKeyInitData with short secret failed: %v", err)
	}
	if got := UserKeyMgr.Key("akshort1"); got == nil {
		t.Fatal("expected short-secret key in UserKeyMgr")
	}
}

func TestAppInstanceRegister_UpdatePersists(t *testing.T) {
	setupTestDB(t)

	const id = "0123456789abcdef"
	initial := iamapi.AppInstance{
		ID:        id,
		Name:      "demo",
		User:      "sysadmin",
		Version:   "1.0.0",
		Status:    1,
		Url:       "http://127.0.0.1:8080/cb",
		SecretKey: "secret-v1-0123456789abcdef",
	}
	if err := AppInstanceRegister(initial); err != nil {
		t.Fatalf("initial AppInstanceRegister: %v", err)
	}

	updated := initial
	updated.Version = "2.0.0"
	updated.Url = "http://127.0.0.1:9090/cb"
	if err := AppInstanceRegister(updated); err != nil {
		t.Fatalf("update AppInstanceRegister: %v", err)
	}

	var stored iamapi.AppInstance
	rs := DB.NewReader(iamapi.NsAppInstance(id)).Exec()
	if !rs.OK() {
		t.Fatalf("read stored app: %s", rs.ErrorMessage())
	}
	if err := rs.Item().JsonDecode(&stored); err != nil {
		t.Fatalf("decode stored app: %v", err)
	}
	if stored.Version != "2.0.0" || stored.Url != "http://127.0.0.1:9090/cb" {
		t.Fatalf("stored app did not persist updates: %+v", stored)
	}
}
