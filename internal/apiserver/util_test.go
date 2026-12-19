package apiserver

import (
	"encoding/base64"
	"encoding/json"
	"testing"
	"time"

	"github.com/lynkdb/kvgo/v2/pkg/kvrep"
	"github.com/lynkdb/kvgo/v2/pkg/storage"
	"github.com/sysinner/innerstack/v2/pkg/inauth"

	"github.com/hooto/iam/v2/internal/data"
	"github.com/hooto/iam/v2/pkg/iamapi"
)

func setupSessionTestEnv(t *testing.T) (*inauth.AccessKey, *inauth.AccessKey, *inauth.AccessKey) {
	t.Helper()

	prevData := data.Data
	prevServer := data.ServerKeyMgr
	prevUser := data.UserKeyMgr
	prevApp := data.AppKeyMgr

	c, err := kvrep.NewReplica(&storage.Options{
		DataDirectory: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("open test replica: %v", err)
	}

	data.Data = c
	data.ServerKeyMgr = inauth.NewAccessKeyManager()
	data.UserKeyMgr = inauth.NewAccessKeyManager()
	data.AppKeyMgr = inauth.NewAccessKeyManager()

	serverAK := &inauth.AccessKey{
		Id:     "srv00001",
		Secret: "server-secret-0123456789abcdef012345",
		State:  inauth.AccessKey_State_Active,
	}
	userAK := &inauth.AccessKey{
		Id:     "usr00001",
		User:   "alice",
		Secret: "user-secret-0123456789abcdef01234567",
		Type:   "User",
		State:  inauth.AccessKey_State_Active,
	}
	appAK := &inauth.AccessKey{
		Id:     "app00001",
		User:   "alice",
		Secret: "app-secret-0123456789abcdef012345678",
		Type:   "App",
		State:  inauth.AccessKey_State_Active,
	}

	data.ServerKeyMgr.Set(serverAK)
	data.UserKeyMgr.Set(userAK)
	data.AppKeyMgr.Set(appAK)

	t.Cleanup(func() {
		_ = c.Close()
		data.Data = prevData
		data.ServerKeyMgr = prevServer
		data.UserKeyMgr = prevUser
		data.AppKeyMgr = prevApp
	})

	return serverAK, userAK, appAK
}

func makeSessionToken(t *testing.T, mgr *inauth.AccessKeyManager, kid, sub, jti string, iat, exp int64) (string, *inauth.AccessToken) {
	t.Helper()
	at := inauth.NewAccessToken()
	at.Header.Kid = kid
	at.Claims.Sub = sub
	at.Claims.Jti = jti
	at.Claims.Iat = iat
	at.Claims.Exp = exp

	raw, err := at.SignToken(mgr)
	if err != nil {
		t.Fatalf("sign token: %v", err)
	}
	return raw, at
}

func makeAlgNoneToken(sub, jti string, exp int64) string {
	hdr, _ := json.Marshal(map[string]string{"alg": "none", "kid": "srv00001"})
	clm, _ := json.Marshal(map[string]any{"sub": sub, "jti": jti, "iat": exp - 60, "exp": exp})
	return base64.RawURLEncoding.EncodeToString(hdr) + "." +
		base64.RawURLEncoding.EncodeToString(clm) + "."
}

func TestVerifySessionToken(t *testing.T) {
	serverAK, userAK, appAK := setupSessionTestEnv(t)

	now := time.Now().Unix()

	activeUser := &iamapi.User{
		Name:    "testactive",
		Roles:   []string{iamapi.Role_User},
		Status:  iamapi.UserStatusActive,
		Updated: now,
	}
	bannedUser := &iamapi.User{
		Name:    "testbanned",
		Roles:   []string{iamapi.Role_User},
		Status:  iamapi.UserStatusBanned,
		Updated: now,
	}
	if !data.UserSet(activeUser) || !data.UserSet(bannedUser) {
		t.Fatal("seed users failed")
	}

	writeSession := func(at *inauth.AccessToken) {
		st := inauth.SessionToken{
			AccessToken:   at,
			IdentityToken: &inauth.IdentityToken{Roles: []string{iamapi.Role_User}},
		}
		key := iamapi.NsUserSession(at.Claims.Jti, uint32(at.Claims.Exp))
		if rs := data.Data.NewWriter(key, nil).SetJsonValue(st).Exec(); !rs.OK() {
			t.Fatalf("write session: %s", rs.ErrorMessage())
		}
	}

	// 1. Valid 7-day token issued 1 hour ago (beyond 60s iat window).
	validRaw, validAT := makeSessionToken(t, data.ServerKeyMgr, serverAK.Id, "testactive", "jti-valid", now-3600, now+86400*7)
	writeSession(validAT)

	// 2. Forged with user access key claiming active user.
	userForgedRaw, userForgedAT := makeSessionToken(t, data.UserKeyMgr, userAK.Id, "testactive", "jti-user-forged", now, now+3600)
	writeSession(userForgedAT)

	// 3. Forged with app secret key claiming active user.
	appForgedRaw, appForgedAT := makeSessionToken(t, data.AppKeyMgr, appAK.Id, "testactive", "jti-app-forged", now, now+3600)
	writeSession(appForgedAT)

	// 4. Expired token.
	expiredRaw, expiredAT := makeSessionToken(t, data.ServerKeyMgr, serverAK.Id, "testactive", "jti-expired", now-7200, now-10)
	writeSession(expiredAT)

	// 5. Logged-out session (no DB entry).
	loggedOutRaw, _ := makeSessionToken(t, data.ServerKeyMgr, serverAK.Id, "testactive", "jti-logged-out", now, now+3600)

	// 6. Banned user session.
	bannedRaw, bannedAT := makeSessionToken(t, data.ServerKeyMgr, serverAK.Id, "testbanned", "jti-banned", now, now+3600)
	writeSession(bannedAT)

	// 7. Tampered signature.
	tamperedRaw := validRaw[:len(validRaw)-1] + "X"
	if tamperedRaw == validRaw {
		tamperedRaw = validRaw[:len(validRaw)-1] + "Y"
	}

	// 8. alg=none token.
	algNoneRaw := makeAlgNoneToken("testactive", "jti-valid", now+3600)

	tests := []struct {
		name    string
		token   string
		wantErr bool
	}{
		{name: "valid 7d session older than 60s", token: validRaw, wantErr: false},
		{name: "forged with user access key", token: userForgedRaw, wantErr: true},
		{name: "forged with app secret key", token: appForgedRaw, wantErr: true},
		{name: "expired session token", token: expiredRaw, wantErr: true},
		{name: "logged-out session missing in db", token: loggedOutRaw, wantErr: true},
		{name: "banned user session", token: bannedRaw, wantErr: true},
		{name: "tampered signature", token: tamperedRaw, wantErr: true},
		{name: "alg none token", token: algNoneRaw, wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			st, u, err := VerifySessionToken(tc.token)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got nil (user=%v)", u)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if st == nil || u == nil || u.Name != "testactive" {
				t.Fatalf("unexpected result: st=%v u=%v", st, u)
			}
		})
	}
}
