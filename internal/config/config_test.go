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

package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	kvclient "github.com/lynkdb/kvgo/v2/pkg/client"
	"github.com/sysinner/innerstack/v2/pkg/inauth"
)

func isolateConfigGlobals(t *testing.T) {
	t.Helper()

	prevPrefix := Prefix
	prevPath := configFilePath
	prevCfg := Config

	Config = &ConfigCommon{}
	configFilePath = ""

	t.Cleanup(func() {
		Prefix = prevPrefix
		configFilePath = prevPath
		Config = prevCfg
	})
}

func TestSetup_FirstRunAndReload(t *testing.T) {
	isolateConfigGlobals(t)

	dir := t.TempDir()
	if err := Setup(dir); err != nil {
		t.Fatalf("first Setup error: %v", err)
	}

	if Config.InstanceID == "" {
		t.Fatal("expected generated InstanceID")
	}
	if Config.HttpPort != 3000 {
		t.Fatalf("HttpPort = %d, want 3000", Config.HttpPort)
	}
	if Config.ServiceName != "hooto IAM Service" {
		t.Fatalf("ServiceName = %q, want default", Config.ServiceName)
	}
	if len(Config.AccessKeys) != 1 || Config.AccessKeys[0].Id == "" || Config.AccessKeys[0].Secret == "" {
		t.Fatalf("unexpected generated AccessKeys: %+v", Config.AccessKeys)
	}

	cfgPath := filepath.Join(dir, "etc", "iam_config.toml")
	info, err := os.Stat(cfgPath)
	if err != nil {
		t.Fatalf("stat config file: %v", err)
	}
	if mode := info.Mode().Perm(); mode != 0o640 {
		t.Fatalf("config file mode = %o, want 0640", mode)
	}

	firstID := Config.InstanceID
	firstKeyID := Config.AccessKeys[0].Id
	firstSecret := Config.AccessKeys[0].Secret

	Config = &ConfigCommon{}
	if err := Setup(dir); err != nil {
		t.Fatalf("second Setup error: %v", err)
	}
	if Config.InstanceID != firstID {
		t.Fatalf("reloaded InstanceID = %q, want %q", Config.InstanceID, firstID)
	}
	if len(Config.AccessKeys) != 1 || Config.AccessKeys[0].Id != firstKeyID || Config.AccessKeys[0].Secret != firstSecret {
		t.Fatalf("reloaded AccessKeys mismatch: %+v", Config.AccessKeys)
	}
}

func TestFlushAndSetup_RoundTrip(t *testing.T) {
	isolateConfigGlobals(t)

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "etc", "iam_config.toml")
	Prefix = dir
	configFilePath = cfgPath
	Config = &ConfigCommon{
		InstanceID:  "0123456789abcdef",
		HttpPort:    4321,
		ServiceName: "Custom IAM",
		AccessKeys: []*inauth.AccessKey{
			{
				Id:     "key00001",
				Secret: "secret-0123456789abcdef",
				User:   "sysadmin",
				State:  inauth.AccessKey_State_Active,
			},
		},
		Database: &kvclient.Config{
			Addr:     "127.0.0.1:9527",
			Database: "iamdb",
			AccessKey: &inauth.AccessKey{
				Id:     "dbkey001",
				Secret: "dbsecret-0123456789",
			},
		},
		WebUiBannerTitle:         "Hidden Banner",
		ServiceLoginFormAlertMsg: "Hidden Alert",
	}

	if err := Flush(); err != nil {
		t.Fatalf("Flush error: %v", err)
	}

	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read flushed config: %v", err)
	}
	text := string(raw)
	if strings.Contains(text, "Hidden Banner") || strings.Contains(text, "Hidden Alert") {
		t.Fatalf("toml:\"-\" fields leaked into config file:\n%s", text)
	}

	Config = &ConfigCommon{}
	if err := Setup(dir); err != nil {
		t.Fatalf("reload Setup error: %v", err)
	}

	if Config.InstanceID != "0123456789abcdef" || Config.HttpPort != 4321 || Config.ServiceName != "Custom IAM" {
		t.Fatalf("reloaded basic fields mismatch: %+v", Config)
	}
	if len(Config.AccessKeys) != 1 || Config.AccessKeys[0].Id != "key00001" || Config.AccessKeys[0].Secret != "secret-0123456789abcdef" {
		t.Fatalf("reloaded AccessKeys mismatch: %+v", Config.AccessKeys)
	}
	if Config.Database == nil || Config.Database.Addr != "127.0.0.1:9527" || Config.Database.Database != "iamdb" {
		t.Fatalf("reloaded Database mismatch: %+v", Config.Database)
	}
	if Config.Database.AccessKey == nil || Config.Database.AccessKey.Id != "dbkey001" || Config.Database.AccessKey.Secret != "dbsecret-0123456789" {
		t.Fatalf("reloaded Database.AccessKey mismatch: %+v", Config.Database.AccessKey)
	}
	if Config.WebUiBannerTitle != "Account Panel" {
		t.Fatalf("WebUiBannerTitle = %q, want default Account Panel", Config.WebUiBannerTitle)
	}
}

func TestSetup_InvalidTOML(t *testing.T) {
	isolateConfigGlobals(t)

	dir := t.TempDir()
	cfgDir := filepath.Join(dir, "etc")
	if err := os.MkdirAll(cfgDir, 0o750); err != nil {
		t.Fatalf("mkdir etc: %v", err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "iam_config.toml"), []byte("http_port = [invalid\n"), 0o640); err != nil {
		t.Fatalf("write invalid config: %v", err)
	}

	if err := Setup(dir); err == nil {
		t.Fatal("expected error for invalid TOML, got nil")
	}
}
