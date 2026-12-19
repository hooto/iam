package store

import (
	"fmt"
	"sync"
	"testing"

	"github.com/hooto/iam/v2/pkg/iamapi"
)

func TestUserCache_CloneIsolationAndUpdate(t *testing.T) {
	setupTestDB(t)

	u := &iamapi.User{
		Name:        "alice",
		Email:       "alice@example.com",
		DisplayName: "Alice",
		Roles:       []string{iamapi.Role_User},
		Status:      iamapi.UserStatusActive,
		Updated:     100,
	}
	u.Keys.Set(iamapi.UserKeyDefault, "hash-v1")

	if !UserSet(u) {
		t.Fatal("initial UserSet failed")
	}

	got := UserGet("alice")
	if got == nil {
		t.Fatal("UserGet returned nil")
	}
	got.Roles[0] = iamapi.Role_Sysadmin
	got.Keys.Set(iamapi.UserKeyDefault, "tampered")
	got.Email = "tampered@example.com"

	cached := UserGet("alice")
	if cached.Email != "alice@example.com" {
		t.Fatalf("cache mutated email = %q, want alice@example.com", cached.Email)
	}
	if cached.Roles[0] != iamapi.Role_User {
		t.Fatalf("cache mutated role = %q, want %q", cached.Roles[0], iamapi.Role_User)
	}
	if cached.Keys.Get(iamapi.UserKeyDefault).String() != "hash-v1" {
		t.Fatalf("cache mutated key = %q, want hash-v1", cached.Keys.Get(iamapi.UserKeyDefault).String())
	}

	// Update with newer timestamp must persist to both cache and database.
	updated := cloneUser(cached)
	updated.Updated = 200
	updated.Email = "alice-new@example.com"
	updated.Keys.Set(iamapi.UserKeyDefault, "hash-v2")
	if !UserSet(updated) {
		t.Fatal("update UserSet failed")
	}

	after := UserGet("alice")
	if after.Email != "alice-new@example.com" {
		t.Fatalf("after update email = %q, want alice-new@example.com", after.Email)
	}
	if after.Keys.Get(iamapi.UserKeyDefault).String() != "hash-v2" {
		t.Fatalf("after update key = %q, want hash-v2", after.Keys.Get(iamapi.UserKeyDefault).String())
	}

	// Verify DB also persisted the newer value after clearing cache.
	userMu.Lock()
	userCaches = map[string]*iamapi.User{}
	userRefreshed = 0
	userMu.Unlock()

	fromDB := UserGet("alice")
	if fromDB == nil || fromDB.Email != "alice-new@example.com" {
		t.Fatalf("db value after update = %+v, want email alice-new@example.com", fromDB)
	}
}

func TestUserCache_ConcurrentAccess(t *testing.T) {
	setupTestDB(t)

	for i := 0; i < 10; i++ {
		u := &iamapi.User{
			Name:    fmt.Sprintf("user%d", i),
			Email:   fmt.Sprintf("user%d@example.com", i),
			Roles:   []string{iamapi.Role_User},
			Status:  iamapi.UserStatusActive,
			Updated: 1,
		}
		if !UserSet(u) {
			t.Fatalf("seed user %d failed", i)
		}
	}

	var wg sync.WaitGroup
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				name := fmt.Sprintf("miss%d", (id*7+i)%20)
				_ = UserGet(name)
				users := UserList()
				for _, u := range users {
					u.Email = "mutated@example.com"
				}
				_ = UserSet(&iamapi.User{
					Name:    fmt.Sprintf("group%d", i%5),
					Type:    iamapi.UserTypeGroup,
					Members: []string{name},
					Updated: int64(i + 1),
				})
				_ = UserGroups(name)
			}
		}(g)
	}
	wg.Wait()
}
