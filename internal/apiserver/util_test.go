package apiserver

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/lynkdb/kvgo/v2/pkg/kvrep"
	"github.com/lynkdb/kvgo/v2/pkg/storage"
	"github.com/sysinner/innerstack/v2/pkg/inauth"

	"github.com/hooto/iam/v2/internal/store"
	"github.com/hooto/iam/v2/pkg/iamapi"
)

func setupSessionTestEnv(t *testing.T) (*inauth.AccessKey, *inauth.AccessKey, *inauth.AccessKey) {
	t.Helper()

	prevDB := store.DB
	prevServer := store.ServerKeyMgr
	prevUser := store.UserKeyMgr
	prevApp := store.AppKeyMgr

	c, err := kvrep.NewReplica(&storage.Options{
		DataDirectory: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("open test replica: %v", err)
	}

	store.DB = c
	store.ServerKeyMgr = inauth.NewAccessKeyManager()
	store.UserKeyMgr = inauth.NewAccessKeyManager()
	store.AppKeyMgr = inauth.NewAccessKeyManager()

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

	store.ServerKeyMgr.Set(serverAK)
	store.UserKeyMgr.Set(userAK)
	store.AppKeyMgr.Set(appAK)

	t.Cleanup(func() {
		_ = c.Close()
		store.DB = prevDB
		store.ServerKeyMgr = prevServer
		store.UserKeyMgr = prevUser
		store.AppKeyMgr = prevApp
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
	if !store.UserSet(activeUser) || !store.UserSet(bannedUser) {
		t.Fatal("seed users failed")
	}

	writeSession := func(at *inauth.AccessToken) {
		st := inauth.SessionToken{
			AccessToken:   at,
			IdentityToken: &inauth.IdentityToken{Roles: []string{iamapi.Role_User}},
		}
		key := iamapi.NsUserSession(at.Claims.Jti, uint32(at.Claims.Exp))
		if rs := store.DB.NewWriter(key, nil).SetJsonValue(st).Exec(); !rs.OK() {
			t.Fatalf("write session: %s", rs.ErrorMessage())
		}
	}

	// 1. Valid 7-day token issued 1 hour ago (beyond 60s iat window).
	validRaw, validAT := makeSessionToken(t, store.ServerKeyMgr, serverAK.Id, "testactive", "jti-valid", now-3600, now+86400*7)
	writeSession(validAT)

	// 2. Forged with user access key claiming active user.
	userForgedRaw, userForgedAT := makeSessionToken(t, store.UserKeyMgr, userAK.Id, "testactive", "jti-user-forged", now, now+3600)
	writeSession(userForgedAT)

	// 3. Forged with app secret key claiming active user.
	appForgedRaw, appForgedAT := makeSessionToken(t, store.AppKeyMgr, appAK.Id, "testactive", "jti-app-forged", now, now+3600)
	writeSession(appForgedAT)

	// 4. Expired token.
	expiredRaw, expiredAT := makeSessionToken(t, store.ServerKeyMgr, serverAK.Id, "testactive", "jti-expired", now-7200, now-10)
	writeSession(expiredAT)

	// 5. Logged-out session (no DB entry).
	loggedOutRaw, _ := makeSessionToken(t, store.ServerKeyMgr, serverAK.Id, "testactive", "jti-logged-out", now, now+3600)

	// 6. Banned user session.
	bannedRaw, bannedAT := makeSessionToken(t, store.ServerKeyMgr, serverAK.Id, "testbanned", "jti-banned", now, now+3600)
	writeSession(bannedAT)

	// 7. Tampered signature (flip a byte well before the trailing base64
	// padding bits, which RawURLEncoding.DecodeString ignores).
	sigStart := len(validRaw) - 10
	tamperedChar := "X"
	if validRaw[sigStart] == 'X' {
		tamperedChar = "Y"
	}
	tamperedRaw := validRaw[:sigStart] + tamperedChar + validRaw[sigStart+1:]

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

func TestRemoteAddr(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "ipv4 with port", in: "192.0.2.10:12345", want: "192.0.2.10"},
		{name: "ipv6 with port", in: "[::1]:8080", want: "::1"},
		{name: "bare ipv4", in: "198.51.100.5", want: "198.51.100.5"},
		{name: "bare ipv6", in: "2001:db8::1", want: "2001:db8::1"},
		{name: "empty fallback", in: "", want: "127.0.0.1"},
		{name: "invalid fallback", in: "not-an-addr", want: "127.0.0.1"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := RemoteAddr(tc.in); got != tc.want {
				t.Fatalf("RemoteAddr(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestExtractRequestToken(t *testing.T) {
	tests := []struct {
		name   string
		cookie string
		auth   string
		want   string
	}{
		{name: "cookie wins over bearer", cookie: "ck-tok", auth: "Bearer hdr-tok", want: "ck-tok"},
		{name: "bearer header", auth: "Bearer hdr-tok", want: "hdr-tok"},
		{name: "non-bearer header rejected", auth: "Basic abc123", want: ""},
		{name: "empty request", want: ""},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			if tc.cookie != "" {
				req.AddCookie(&http.Cookie{Name: inauth.AppHttpHeaderKey, Value: tc.cookie})
			}
			if tc.auth != "" {
				req.Header.Set("Authorization", tc.auth)
			}
			if got := ExtractRequestToken(req); got != tc.want {
				t.Fatalf("ExtractRequestToken() = %q, want %q", got, tc.want)
			}
		})
	}

	if got := ExtractRequestToken(nil); got != "" {
		t.Fatalf("ExtractRequestToken(nil) = %q, want empty", got)
	}
}

func TestResolveAppPermissions(t *testing.T) {
	app := &iamapi.AppInstance{
		ID:   "app1",
		User: "owner",
		Permissions: []*iamapi.AppPermission{
			{Permission: "read", Roles: []string{"user", "guest"}},
			{Permission: "read", Roles: []string{"sa"}},
			{Permission: "write", Roles: []string{"user"}},
			{Permission: "admin", Roles: []string{"sa"}},
			nil,
		},
	}

	if got := ResolveAppPermissions(app, "owner", []string{"guest"}); !slices.Equal(got, []string{"read", "write", "admin"}) {
		t.Fatalf("owner perms = %v, want [read write admin]", got)
	}
	if got := ResolveAppPermissions(app, "alice", []string{"user"}); !slices.Equal(got, []string{"read", "write"}) {
		t.Fatalf("user perms = %v, want [read write]", got)
	}
	if got := ResolveAppPermissions(app, "bob", []string{"guest"}); !slices.Equal(got, []string{"read"}) {
		t.Fatalf("guest perms = %v, want [read]", got)
	}
	if got := ResolveAppPermissions(nil, "owner", []string{"sa"}); got != nil {
		t.Fatalf("nil app perms = %v, want nil", got)
	}
}
