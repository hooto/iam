package iamserver

import (
	"testing"

	"github.com/sysinner/innerstack/v2/pkg/inauth"
)

func TestUserSession_Allow(t *testing.T) {
	tests := []struct {
		name        string
		sess        *userSession
		targetUser  string
		permissions []string
		want        bool
	}{
		{
			name:        "unauthenticated",
			sess:        &userSession{},
			targetUser:  "alice",
			permissions: []string{"read"},
			want:        false,
		},
		{
			name: "browser owner shortcut",
			sess: &userSession{
				AuthClaims:    &inauth.AuthClaims{Sub: "alice"},
				IdentityToken: &inauth.IdentityToken{},
			},
			targetUser:  "alice",
			permissions: []string{"delete"},
			want:        true,
		},
		{
			name: "browser non-owner has all perms",
			sess: &userSession{
				AuthClaims:    &inauth.AuthClaims{Sub: "bob"},
				IdentityToken: &inauth.IdentityToken{Permissions: []string{"read", "write"}},
			},
			targetUser:  "alice",
			permissions: []string{"read", "write"},
			want:        true,
		},
		{
			name: "browser non-owner missing one required perm",
			sess: &userSession{
				AuthClaims:    &inauth.AuthClaims{Sub: "bob"},
				IdentityToken: &inauth.IdentityToken{Permissions: []string{"read"}},
			},
			targetUser:  "alice",
			permissions: []string{"read", "admin"},
			want:        false,
		},
		{
			name: "browser non-owner empty permissions",
			sess: &userSession{
				AuthClaims:    &inauth.AuthClaims{Sub: "bob"},
				IdentityToken: &inauth.IdentityToken{Permissions: []string{"read"}},
			},
			targetUser:  "alice",
			permissions: nil,
			want:        false,
		},
		{
			name: "access key skips owner shortcut",
			sess: &userSession{
				accessKey:  true,
				AuthClaims: &inauth.AuthClaims{Sub: "alice"},
				IdentityToken: &inauth.IdentityToken{
					Permissions: []string{"read", "delete"},
					Scopes:      []string{"app=app1"},
				},
			},
			targetUser:  "alice",
			permissions: []string{"delete"},
			want:        false,
		},
		{
			name: "access key empty permissions denied",
			sess: &userSession{
				accessKey:  true,
				AuthClaims: &inauth.AuthClaims{Sub: "alice"},
				IdentityToken: &inauth.IdentityToken{
					Permissions: []string{"read"},
					Scopes:      []string{"*"},
				},
			},
			targetUser:  "alice",
			permissions: nil,
			want:        false,
		},
		{
			name: "access key exact scope allowed",
			sess: &userSession{
				accessKey:  true,
				AuthClaims: &inauth.AuthClaims{Sub: "alice"},
				IdentityToken: &inauth.IdentityToken{
					Permissions: []string{"read", "write"},
					Scopes:      []string{"app=app1", "read"},
				},
			},
			targetUser:  "alice",
			permissions: []string{"read"},
			want:        true,
		},
		{
			name: "access key scope blocks write",
			sess: &userSession{
				accessKey:  true,
				AuthClaims: &inauth.AuthClaims{Sub: "alice"},
				IdentityToken: &inauth.IdentityToken{
					Permissions: []string{"read", "write"},
					Scopes:      []string{"app=app1", "read"},
				},
			},
			targetUser:  "alice",
			permissions: []string{"write"},
			want:        false,
		},
		{
			name: "access key rw covers ro",
			sess: &userSession{
				accessKey:  true,
				AuthClaims: &inauth.AuthClaims{Sub: "alice"},
				IdentityToken: &inauth.IdentityToken{
					Permissions: []string{"article:rw"},
					Scopes:      []string{"app=app1", "article:rw"},
				},
			},
			targetUser:  "alice",
			permissions: []string{"article:ro"},
			want:        true,
		},
		{
			name: "access key wildcard cannot exceed role permissions",
			sess: &userSession{
				accessKey:  true,
				AuthClaims: &inauth.AuthClaims{Sub: "alice"},
				IdentityToken: &inauth.IdentityToken{
					Permissions: []string{"read"},
					Scopes:      []string{"*"},
				},
			},
			targetUser:  "alice",
			permissions: []string{"delete"},
			want:        false,
		},
		{
			name: "access key wildcard allows granted role permissions",
			sess: &userSession{
				accessKey:  true,
				AuthClaims: &inauth.AuthClaims{Sub: "alice"},
				IdentityToken: &inauth.IdentityToken{
					Permissions: []string{"read", "write"},
					Scopes:      []string{"*"},
				},
			},
			targetUser:  "alice",
			permissions: []string{"read", "write"},
			want:        true,
		},
		{
			name: "access key perm prefix matches",
			sess: &userSession{
				accessKey:  true,
				AuthClaims: &inauth.AuthClaims{Sub: "alice"},
				IdentityToken: &inauth.IdentityToken{
					Permissions: []string{"read"},
					Scopes:      []string{"app=app1", "perm=read"},
				},
			},
			targetUser:  "alice",
			permissions: []string{"read"},
			want:        true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.sess.Allow(tc.targetUser, tc.permissions...); got != tc.want {
				t.Fatalf("Allow(%q, %v) = %v, want %v", tc.targetUser, tc.permissions, got, tc.want)
			}
		})
	}
}
