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

package iamapi

import (
	"strings"
	"testing"
)

func TestValidators(t *testing.T) {
	tests := []struct {
		name    string
		fn      Validator
		input   string
		wantErr bool
	}{
		{name: "username valid", fn: UsernameValid, input: "alice01", wantErr: false},
		{name: "username empty", fn: UsernameValid, input: "", wantErr: true},
		{name: "username too short", fn: UsernameValid, input: "ab", wantErr: true},
		{name: "username too long", fn: UsernameValid, input: strings.Repeat("a", 31), wantErr: true},
		{name: "username invalid char", fn: UsernameValid, input: "alice_1", wantErr: true},

		{name: "role valid", fn: RoleValid, input: "sa", wantErr: false},
		{name: "role too short", fn: RoleValid, input: "a", wantErr: true},
		{name: "role too long", fn: RoleValid, input: strings.Repeat("r", 21), wantErr: true},
		{name: "role invalid char", fn: RoleValid, input: "role-1", wantErr: true},

		{name: "appid valid", fn: AppIdValid, input: "myapp1234", wantErr: false},
		{name: "appid too short", fn: AppIdValid, input: "short1", wantErr: true},
		{name: "appid invalid char", fn: AppIdValid, input: "my-app-123", wantErr: true},

		{name: "email valid", fn: EmailValid, input: "alice@example.com", wantErr: false},
		{name: "email valid subdomain", fn: EmailValid, input: "user.name+tag@sub.example.co", wantErr: false},
		{name: "email empty", fn: EmailValid, input: "", wantErr: true},
		{name: "email display name rejected", fn: EmailValid, input: "Alice <alice@example.com>", wantErr: true},
		{name: "email whitespace rejected", fn: EmailValid, input: "alice@example.com ", wantErr: true},
		{name: "email missing domain dot", fn: EmailValid, input: "alice@localhost", wantErr: true},
		{name: "email double dot domain", fn: EmailValid, input: "alice@example..com", wantErr: true},
		{name: "email leading dot domain", fn: EmailValid, input: "alice@.example.com", wantErr: true},
		{name: "email trailing dot domain", fn: EmailValid, input: "alice@example.com.", wantErr: true},
		{name: "email local too long", fn: EmailValid, input: strings.Repeat("a", 65) + "@example.com", wantErr: true},

		{name: "dns label valid", fn: DNSLabelValid, input: "my-app-1", wantErr: false},
		{name: "dns label too short", fn: DNSLabelValid, input: "ab", wantErr: true},
		{name: "dns label leading hyphen", fn: DNSLabelValid, input: "-app", wantErr: true},
		{name: "dns label trailing hyphen", fn: DNSLabelValid, input: "app-", wantErr: true},
		{name: "dns label uppercase rejected", fn: DNSLabelValid, input: "MyApp", wantErr: true},

		{name: "permission valid", fn: PermissionNameValid, input: "sys.user.read", wantErr: false},
		{name: "permission single segment", fn: PermissionNameValid, input: "admin", wantErr: false},
		{name: "permission too short", fn: PermissionNameValid, input: "ab", wantErr: true},
		{name: "permission leading dot", fn: PermissionNameValid, input: ".sys.read", wantErr: true},
		{name: "permission trailing dot", fn: PermissionNameValid, input: "sys.read.", wantErr: true},
		{name: "permission double dot", fn: PermissionNameValid, input: "sys..read", wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.fn(tc.input)
			if tc.wantErr && err == nil {
				t.Fatalf("expected error for %q, got nil", tc.input)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("unexpected error for %q: %v", tc.input, err)
			}
		})
	}
}

func TestObjectIdValid(t *testing.T) {
	if !ObjectIdValid.MatchString("0123456789abcdef") {
		t.Fatal("expected 16-char hex to match")
	}
	if !ObjectIdValid.MatchString("0123456789ab") {
		t.Fatal("expected 12-char hex to match")
	}
	if ObjectIdValid.MatchString("0123456789a") {
		t.Fatal("expected 11-char hex not to match")
	}
	if ObjectIdValid.MatchString("0123456789abcdeg") {
		t.Fatal("expected non-hex char not to match")
	}
}

func TestUserNameFilter(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{name: "lowercase and trim", input: "  Alice  ", want: "alice"},
		{name: "keep digits dash underscore", input: "User_01-Test", want: "user_01-test"},
		{name: "strip invalid chars", input: "a!b@c#d$%e f/g", want: "abcdefg"},
		{name: "empty", input: "   ", want: ""},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := UserNameFilter(tc.input); got != tc.want {
				t.Fatalf("UserNameFilter(%q) = %q, want %q", tc.input, got, tc.want)
			}
		})
	}
}

func TestServiceRedirectToken(t *testing.T) {
	rt := &ServiceRedirectToken{
		RedirectUri: "/iam/" + strings.Repeat("a", 250),
		State:       strings.Repeat("s", 120),
		ClientId:    strings.Repeat("c", 60),
		Persistent:  1,
	}
	encoded := rt.Encode()
	if !ServiceRedirectTokenValid(encoded) {
		t.Fatal("expected encoded token to be valid base64")
	}
	if ServiceRedirectTokenValid("not-base64!!!") {
		t.Fatal("expected invalid base64 to return false")
	}

	decoded := ServiceRedirectTokenDecode(encoded)
	if len(decoded.RedirectUri) != 200 {
		t.Fatalf("RedirectUri len = %d, want 200", len(decoded.RedirectUri))
	}
	if len(decoded.State) != 100 {
		t.Fatalf("State len = %d, want 100", len(decoded.State))
	}
	if len(decoded.ClientId) != 40 {
		t.Fatalf("ClientId len = %d, want 40", len(decoded.ClientId))
	}
	if decoded.Persistent != 1 {
		t.Fatalf("Persistent = %d, want 1", decoded.Persistent)
	}
}
