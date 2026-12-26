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
	"crypto/md5"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"strconv"
	"strings"

	"golang.org/x/crypto/scrypt"
)

const (
	// alphabet is the legacy radix-64 encoding scheme preserved for stored hashes.
	alphabet = "jbzB3WM6uYrPd20plhngE1U45QZLTOcsCy8mVwHkq9RFI/SKGeAXJifNaxt7oD+v"

	// AlgoDefault identifies the scrypt-based password hash format.
	AlgoDefault = "L001"

	// AlgoMD5 identifies the legacy MD5 password hash format.
	AlgoMD5 = "M501"

	defaultScryptLogN = 15 // encoded as "f" in base36 (1 << 15 == 32768)
	defaultScryptR    = 8
	defaultScryptP    = 1

	saltBytes = 15 // 120-bit salt -> 20 base64 characters
	keyBytes  = 36 // 288-bit derived key -> 48 base64 characters

	defaultHashLen = 75 // 4 (algo) + 3 (params) + 20 (salt) + 48 (key)
	md5HashLen     = 36 // 4 (algo) + 32 (hex md5)

	// maxScryptLogN caps memory cost when checking untrusted or corrupted hashes.
	maxScryptLogN = 20
)

var b64Encoding = base64.NewEncoding(alphabet)

func deriveScryptKey(passwd, salt []byte, n, r, p, keyLen int) ([]byte, error) {
	release := defaultLimiter.acquire()
	defer release()
	return scrypt.Key(passwd, salt, n, r, p, keyLen)
}

// Hash derives a password hash in the legacy L001 scrypt format.
func Hash(passwd string) (string, error) {
	saltBuf := make([]byte, saltBytes)
	if _, err := io.ReadFull(rand.Reader, saltBuf); err != nil {
		return "", errors.New("password: rand.Reader failed")
	}

	salt := b64Encoding.EncodeToString(saltBuf)
	if len(salt) != 20 {
		return "", errors.New("password: base64 salt encoding failed")
	}

	derived, err := deriveScryptKey(
		[]byte(passwd),
		saltBuf,
		1<<defaultScryptLogN,
		defaultScryptR,
		defaultScryptP,
		keyBytes,
	)
	if err != nil {
		return "", err
	}

	// Layout:
	//   [0:4]   algorithm ("L001")
	//   [4:5]   log2(N) in base36 ("f" -> 15)
	//   [5:6]   r in base36 ("8")
	//   [6:7]   p in base36 ("1")
	//   [7:27]  120-bit salt, custom base64
	//   [27:75] 288-bit derived key, custom base64
	return AlgoDefault + "f81" + salt + b64Encoding.EncodeToString(derived), nil
}

// Verify reports whether passwd matches the encoded hash.
func Verify(passwd, hash string) bool {
	if strings.HasPrefix(hash, AlgoDefault) {
		if len(hash) != defaultHashLen {
			return false
		}

		n, err := strconv.ParseUint(hash[4:5], 36, 32)
		if err != nil || n == 0 || n > maxScryptLogN {
			return false
		}
		r, err := strconv.ParseUint(hash[5:6], 36, 32)
		if err != nil || r == 0 {
			return false
		}
		p, err := strconv.ParseUint(hash[6:7], 36, 32)
		if err != nil || p == 0 {
			return false
		}

		salt, err := b64Encoding.DecodeString(hash[7:27])
		if err != nil || len(salt) != saltBytes {
			return false
		}

		key, err := deriveScryptKey([]byte(passwd), salt, 1<<n, int(r), int(p), keyBytes)
		if err != nil {
			return false
		}

		expected := b64Encoding.EncodeToString(key)
		return subtle.ConstantTimeCompare([]byte(hash[27:]), []byte(expected)) == 1
	}

	if strings.HasPrefix(hash, AlgoMD5) {
		if len(hash) != md5HashLen {
			return false
		}
		sum := md5.Sum([]byte(passwd))
		expected := hex.EncodeToString(sum[:])
		return subtle.ConstantTimeCompare([]byte(hash[4:]), []byte(expected)) == 1
	}

	return false
}
