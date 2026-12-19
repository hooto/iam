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

import "errors"

var (
	// ErrKeyEmpty is returned when a KvPairs key is empty.
	ErrKeyEmpty = errors.New("key cannot be empty")

	// ErrKeyTooLong is returned when a KvPairs key exceeds 100 bytes.
	ErrKeyTooLong = errors.New("length of the key must be less than 100")
)

const maxKvKeyLen = 100

// KvPair represents a single key-value entry.
type KvPair struct {
	// Key is the entry identifier.
	Key string `json:"key" toml:"key"`

	// Value is the string payload associated with Key.
	Value string `json:"value,omitempty" toml:"value,omitempty"`
}

// String returns the entry value, or an empty string if the receiver is nil.
func (kv *KvPair) String() string {
	if kv == nil {
		return ""
	}
	return kv.Value
}

// KvPairs is a list of key-value entries.
type KvPairs []*KvPair

// Set creates or updates the key-value entry for key.
func (ls *KvPairs) Set(key, value string) error {
	if ls == nil {
		return errors.New("kv pairs is nil")
	}
	if len(key) == 0 {
		return ErrKeyEmpty
	}
	if len(key) > maxKvKeyLen {
		return ErrKeyTooLong
	}

	for _, prev := range *ls {
		if prev == nil {
			continue
		}
		if prev.Key == key {
			prev.Value = value
			return nil
		}
	}

	*ls = append(*ls, &KvPair{
		Key:   key,
		Value: value,
	})
	return nil
}

// Get returns a copy of the entry matching key, or nil if not found.
func (ls KvPairs) Get(key string) *KvPair {
	for _, prev := range ls {
		if prev == nil {
			continue
		}
		if prev.Key == key {
			return &KvPair{
				Key:   prev.Key,
				Value: prev.Value,
			}
		}
	}
	return nil
}

// Del removes the first entry matching key.
func (ls *KvPairs) Del(key string) {
	if ls == nil {
		return
	}
	for i, prev := range *ls {
		if prev == nil {
			continue
		}
		if prev.Key == key {
			*ls = append((*ls)[:i], (*ls)[i+1:]...)
			break
		}
	}
}

// Equal reports whether ls and items contain the same non-nil key-value entries
// regardless of order.
func (ls KvPairs) Equal(items KvPairs) bool {
	countA := 0
	for _, v := range ls {
		if v != nil {
			countA++
		}
	}
	countB := 0
	for _, v := range items {
		if v != nil {
			countB++
		}
	}
	if countA != countB {
		return false
	}
	if countA == 0 {
		return true
	}

	matched := make([]bool, len(items))
	for _, v := range ls {
		if v == nil {
			continue
		}
		hit := false
		for j, v2 := range items {
			if v2 == nil || matched[j] {
				continue
			}
			if v.Key == v2.Key && v.Value == v2.Value {
				matched[j] = true
				hit = true
				break
			}
		}
		if !hit {
			return false
		}
	}
	return true
}

// Clone returns a deep copy of ls.
func (ls KvPairs) Clone() KvPairs {
	if len(ls) == 0 {
		return nil
	}
	cp := make(KvPairs, len(ls))
	for i, kv := range ls {
		if kv != nil {
			item := *kv
			cp[i] = &item
		}
	}
	return cp
}
