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
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestKvPairsSet(t *testing.T) {
	tests := []struct {
		name    string
		initial KvPairs
		key     string
		value   string
		wantErr error
		wantVal string
		wantLen int
	}{
		{
			name:    "empty key",
			key:     "",
			value:   "v",
			wantErr: ErrKeyEmpty,
		},
		{
			name:    "key too long",
			key:     strings.Repeat("a", 101),
			value:   "v",
			wantErr: ErrKeyTooLong,
		},
		{
			name:    "key at max length boundary",
			key:     strings.Repeat("a", 100),
			value:   "ok",
			wantVal: "ok",
			wantLen: 1,
		},
		{
			name:    "insert new key",
			key:     "std",
			value:   "hash-1",
			wantVal: "hash-1",
			wantLen: 1,
		},
		{
			name:    "overwrite existing key",
			initial: KvPairs{{Key: "std", Value: "hash-1"}},
			key:     "std",
			value:   "hash-2",
			wantVal: "hash-2",
			wantLen: 1,
		},
		{
			name:    "tolerate nil element",
			initial: KvPairs{nil, {Key: "other", Value: "v1"}},
			key:     "std",
			value:   "hash-1",
			wantVal: "hash-1",
			wantLen: 3,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ls := tc.initial.Clone()
			err := ls.Set(tc.key, tc.value)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("Set error = %v, want %v", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected Set error: %v", err)
			}
			if len(ls) != tc.wantLen {
				t.Fatalf("len = %d, want %d", len(ls), tc.wantLen)
			}
			if got := ls.Get(tc.key).String(); got != tc.wantVal {
				t.Fatalf("Get(%q) = %q, want %q", tc.key, got, tc.wantVal)
			}
		})
	}

	var nilSlice *KvPairs
	if err := nilSlice.Set("std", "v"); err == nil {
		t.Fatal("expected error when calling Set on nil *KvPairs")
	}
}

func TestKvPairsGet(t *testing.T) {
	ls := KvPairs{
		nil,
		{Key: "std", Value: "secret-hash"},
	}

	if got := ls.Get("missing"); got != nil {
		t.Fatalf("Get(missing) = %+v, want nil", got)
	}
	if got := ls.Get("missing").String(); got != "" {
		t.Fatalf("nil KvPair.String() = %q, want empty", got)
	}

	got := ls.Get("std")
	if got == nil || got.String() != "secret-hash" {
		t.Fatalf("Get(std) = %+v, want secret-hash", got)
	}
	// Mutating the returned copy must not affect the underlying slice.
	got.Value = "tampered"
	if after := ls.Get("std").String(); after != "secret-hash" {
		t.Fatalf("underlying value mutated to %q, want secret-hash", after)
	}
}

func TestKvPairsDel(t *testing.T) {
	tests := []struct {
		name      string
		delKey    string
		wantKeys  []string
		wantCount int
	}{
		{name: "delete first", delKey: "a", wantKeys: []string{"b", "c"}, wantCount: 2},
		{name: "delete middle", delKey: "b", wantKeys: []string{"a", "c"}, wantCount: 2},
		{name: "delete last", delKey: "c", wantKeys: []string{"a", "b"}, wantCount: 2},
		{name: "delete missing", delKey: "z", wantKeys: []string{"a", "b", "c"}, wantCount: 3},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ls := KvPairs{
				{Key: "a", Value: "1"},
				{Key: "b", Value: "2"},
				{Key: "c", Value: "3"},
			}
			ls.Del(tc.delKey)
			if len(ls) != tc.wantCount {
				t.Fatalf("len = %d, want %d", len(ls), tc.wantCount)
			}
			for _, k := range tc.wantKeys {
				if ls.Get(k) == nil {
					t.Fatalf("expected key %q to remain", k)
				}
			}
			if tc.delKey != "z" && ls.Get(tc.delKey) != nil {
				t.Fatalf("expected key %q to be deleted", tc.delKey)
			}
		})
	}

	var nilSlice *KvPairs
	nilSlice.Del("a")
}

func TestKvPairsEqual(t *testing.T) {
	tests := []struct {
		name string
		a    KvPairs
		b    KvPairs
		want bool
	}{
		{
			name: "both empty",
			want: true,
		},
		{
			name: "same order",
			a:    KvPairs{{Key: "a", Value: "1"}, {Key: "b", Value: "2"}},
			b:    KvPairs{{Key: "a", Value: "1"}, {Key: "b", Value: "2"}},
			want: true,
		},
		{
			name: "different order",
			a:    KvPairs{{Key: "a", Value: "1"}, {Key: "b", Value: "2"}},
			b:    KvPairs{{Key: "b", Value: "2"}, {Key: "a", Value: "1"}},
			want: true,
		},
		{
			name: "nil entries ignored",
			a:    KvPairs{nil, {Key: "a", Value: "1"}},
			b:    KvPairs{{Key: "a", Value: "1"}},
			want: true,
		},
		{
			name: "value mismatch",
			a:    KvPairs{{Key: "a", Value: "1"}, {Key: "b", Value: "2"}},
			b:    KvPairs{{Key: "a", Value: "1"}, {Key: "b", Value: "3"}},
			want: false,
		},
		{
			name: "length mismatch",
			a:    KvPairs{{Key: "a", Value: "1"}},
			b:    KvPairs{{Key: "a", Value: "1"}, {Key: "b", Value: "2"}},
			want: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.a.Equal(tc.b); got != tc.want {
				t.Fatalf("Equal = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestKvPairsClone(t *testing.T) {
	var empty KvPairs
	if got := empty.Clone(); got != nil {
		t.Fatalf("empty Clone = %+v, want nil", got)
	}

	orig := KvPairs{{Key: "std", Value: "v1"}, nil}
	cp := orig.Clone()
	if err := cp.Set("std", "v2"); err != nil {
		t.Fatalf("Set on clone: %v", err)
	}
	if orig.Get("std").String() != "v1" {
		t.Fatalf("orig mutated to %q, want v1", orig.Get("std").String())
	}
	if cp[1] != nil {
		t.Fatalf("cp[1] = %+v, want nil", cp[1])
	}
}

func TestKvPairsJSONCompatibility(t *testing.T) {
	const raw = `[{"key":"std","value":"abc"}]`
	var got KvPairs
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(got) != 1 || got[0].Key != "std" || got[0].Value != "abc" {
		t.Fatalf("unmarshaled = %+v, want [{std abc}]", got)
	}

	encoded, err := json.Marshal(got)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if string(encoded) != raw {
		t.Fatalf("marshal = %s, want %s", string(encoded), raw)
	}
}

func BenchmarkKvPairsGet(b *testing.B) {
	ls := KvPairs{
		{Key: "k1", Value: "v1"},
		{Key: "k2", Value: "v2"},
		{Key: "std", Value: "hash-value"},
		{Key: "k4", Value: "v4"},
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = ls.Get("std")
	}
}

func BenchmarkKvPairsSet(b *testing.B) {
	ls := KvPairs{
		{Key: "k1", Value: "v1"},
		{Key: "k2", Value: "v2"},
		{Key: "std", Value: "hash-value"},
		{Key: "k4", Value: "v4"},
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = ls.Set("std", "hash-value-updated")
	}
}
