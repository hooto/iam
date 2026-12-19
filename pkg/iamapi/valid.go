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
	"errors"
	"fmt"
	"net/mail"
	"regexp"
	"strings"
)

// Validator checks a string value and returns a descriptive error when invalid.
type Validator func(string) error

// dnsLabelRegexp matches a single RFC 1123 DNS label:
// - lowercase letters, digits, and hyphens only
// - must not start or end with a hyphen
var dnsLabelRegexp = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// permissionNameRegexp matches a permission name composed of one or more
// RFC 1123 DNS labels separated by dots (e.g. "sys.user.read"):
// - each segment follows dns_label rules (lowercase letters, digits, hyphens)
// - segments are separated by a single dot
// - no leading/trailing dots, no consecutive dots
var permissionNameRegexp = regexp.MustCompile(
	`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)*$`,
)

var (
	UsernameValid = newAlphanumValidator("username", 3, 30)

	RoleValid = newAlphanumValidator("role", 2, 20)

	AppIdValid = newAlphanumValidator("app_id", 8, 30)

	ObjectIdValid = regexp.MustCompile("^[0-9a-f]{12,16}$")

	EmailValid Validator = validateEmail

	// DNSLabelValid validates an RFC 1123 DNS label (3..63 chars).
	DNSLabelValid = newRegexpValidator("dns label", 3, 63, dnsLabelRegexp)

	// PermissionNameValid validates dot-separated DNS labels (e.g. sys.user.read).
	PermissionNameValid = newRegexpValidator("permission name", 3, 253, permissionNameRegexp)
)

func isASCIIAlnum(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') {
			continue
		}
		return false
	}
	return true
}

func newAlphanumValidator(field string, minLen, maxLen int) Validator {
	return func(s string) error {
		if s == "" {
			return fmt.Errorf("%s is required", field)
		}
		if len(s) < minLen {
			return fmt.Errorf("%s must be at least %d characters in length", field, minLen)
		}
		if len(s) > maxLen {
			return fmt.Errorf("%s must be a maximum of %d characters in length", field, maxLen)
		}
		if !isASCIIAlnum(s) {
			return fmt.Errorf("%s can only contain alphanumeric characters", field)
		}
		return nil
	}
}

func newRegexpValidator(field string, minLen, maxLen int, re *regexp.Regexp) Validator {
	return func(s string) error {
		if s == "" {
			return fmt.Errorf("%s is required", field)
		}
		if len(s) < minLen {
			return fmt.Errorf("%s must be at least %d characters in length", field, minLen)
		}
		if len(s) > maxLen {
			return fmt.Errorf("%s must be a maximum of %d characters in length", field, maxLen)
		}
		if !re.MatchString(s) {
			return fmt.Errorf("%s format is invalid", field)
		}
		return nil
	}
}

func validateEmail(s string) error {
	if s == "" {
		return errors.New("email is required")
	}
	if len(s) > 254 {
		return errors.New("email must be a valid email address")
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c <= ' ' || c == 0x7f || c == '<' || c == '>' {
			return errors.New("email must be a valid email address")
		}
	}

	addr, err := mail.ParseAddress(s)
	if err != nil || addr.Name != "" || addr.Address != s {
		return errors.New("email must be a valid email address")
	}

	local, domain, ok := strings.Cut(s, "@")
	if !ok || len(local) == 0 || len(local) > 64 || len(domain) < 3 {
		return errors.New("email must be a valid email address")
	}
	if !strings.Contains(domain, ".") ||
		strings.HasPrefix(domain, ".") ||
		strings.HasSuffix(domain, ".") ||
		strings.Contains(domain, "..") {
		return errors.New("email must be a valid email address")
	}

	return nil
}
