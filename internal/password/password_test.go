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

package password

import (
	"strings"
	"testing"
)

// legacyL001Changeme was generated with github.com/lessos/lessgo/pass.HashDefault("changeme").
const legacyL001Changeme = "L001f8102pxtVEdpjCoyS97K15dOWkCtqgcdmmicjM/O018wilMlLSz31fHYWw6bUhkK/OEaqBb"

// legacyMD5123456 is "M501" + hex(md5("123456")).
const legacyMD5123456 = "M501e10adc3949ba59abbe56e057f20f883e"

func TestHashAndVerify(t *testing.T) {
	tests := []struct {
		name   string
		passwd string
	}{
		{name: "ascii password", passwd: "correct-horse-battery"},
		{name: "empty password", passwd: ""},
		{name: "unicode password", passwd: "p@ssw0rd-\u4e2d\u6587"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h1, err := Hash(tc.passwd)
			if err != nil {
				t.Fatalf("Hash error: %v", err)
			}
			if len(h1) != defaultHashLen {
				t.Fatalf("hash length = %d, want %d", len(h1), defaultHashLen)
			}
			if !strings.HasPrefix(h1, AlgoDefault+"f81") {
				t.Fatalf("unexpected hash prefix: %q", h1[:7])
			}
			if !Verify(tc.passwd, h1) {
				t.Fatalf("Verify failed for matching password")
			}
			if Verify(tc.passwd+"x", h1) {
				t.Fatalf("Verify unexpectedly succeeded for wrong password")
			}

			h2, err := Hash(tc.passwd)
			if err != nil {
				t.Fatalf("second Hash error: %v", err)
			}
			if h1 == h2 {
				t.Fatalf("expected randomized salts to yield distinct hashes")
			}
		})
	}
}

func TestVerifyVectorsAndMalformed(t *testing.T) {
	tests := []struct {
		name   string
		passwd string
		hash   string
		want   bool
	}{
		{
			name:   "legacy L001 match",
			passwd: "changeme",
			hash:   legacyL001Changeme,
			want:   true,
		},
		{
			name:   "legacy L001 mismatch",
			passwd: "wrong-password",
			hash:   legacyL001Changeme,
			want:   false,
		},
		{
			name:   "legacy M501 match",
			passwd: "123456",
			hash:   legacyMD5123456,
			want:   true,
		},
		{
			name:   "legacy M501 mismatch",
			passwd: "654321",
			hash:   legacyMD5123456,
			want:   false,
		},
		{
			name:   "empty hash",
			passwd: "changeme",
			hash:   "",
			want:   false,
		},
		{
			name:   "short hash",
			passwd: "changeme",
			hash:   "L001f81short",
			want:   false,
		},
		{
			name:   "wrong L001 length",
			passwd: "changeme",
			hash:   legacyL001Changeme + "x",
			want:   false,
		},
		{
			name:   "wrong M501 length",
			passwd: "123456",
			hash:   legacyMD5123456 + "0",
			want:   false,
		},
		{
			name:   "unknown algorithm prefix",
			passwd: "changeme",
			hash:   "X999" + legacyL001Changeme[4:],
			want:   false,
		},
		{
			name:   "invalid base36 N param",
			passwd: "changeme",
			hash:   AlgoDefault + "!81" + legacyL001Changeme[7:],
			want:   false,
		},
		{
			name:   "zero N param",
			passwd: "changeme",
			hash:   AlgoDefault + "081" + legacyL001Changeme[7:],
			want:   false,
		},
		{
			name:   "excessive N param rejected without OOM",
			passwd: "changeme",
			hash:   AlgoDefault + "z81" + legacyL001Changeme[7:],
			want:   false,
		},
		{
			name:   "invalid base36 r param",
			passwd: "changeme",
			hash:   AlgoDefault + "f01" + legacyL001Changeme[7:],
			want:   false,
		},
		{
			name:   "invalid base36 p param",
			passwd: "changeme",
			hash:   AlgoDefault + "f80" + legacyL001Changeme[7:],
			want:   false,
		},
		{
			name:   "invalid base64 salt",
			passwd: "changeme",
			hash:   AlgoDefault + "f81" + strings.Repeat("!", 20) + legacyL001Changeme[27:],
			want:   false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := Verify(tc.passwd, tc.hash); got != tc.want {
				t.Fatalf("Verify(%q, %q) = %v, want %v", tc.passwd, tc.hash, got, tc.want)
			}
		})
	}
}

func BenchmarkHash(b *testing.B) {
	for i := 0; i < b.N; i++ {
		if _, err := Hash("changeme"); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkVerify(b *testing.B) {
	for i := 0; i < b.N; i++ {
		if !Verify("changeme", legacyL001Changeme) {
			b.Fatal("Verify returned false")
		}
	}
}
