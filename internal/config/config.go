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
	"errors"
	"os"
	"path/filepath"

	toml "github.com/pelletier/go-toml/v2"
	kvclient "github.com/lynkdb/kvgo/v2/pkg/client"
	"github.com/sysinner/innerstack/v2/pkg/inauth"
)

const (
	Version       = "2.0.0-dev"
	GroupMember   = 100
	GroupSysAdmin = 1
)

var (
	VersionHash     = Version
	Prefix          = "/opt/hooto/iam"
	AllowUserSignUp = false
	Config          = &ConfigCommon{}
	configFilePath  = ""
)

type ConfigCommon struct {
	InstanceID  string              `json:"instance_id" toml:"instance_id"`
	HttpPort    uint16              `json:"http_port,omitempty" toml:"http_port,omitempty"`
	ServiceName string              `json:"service_name" toml:"service_name"`
	AccessKeys  []*inauth.AccessKey `json:"access_keys" toml:"access_keys"`

	Database *kvclient.Config `json:"database,omitempty" toml:"database,omitempty"`

	WebUiBannerTitle         string `json:"-" toml:"-"`
	ServiceLoginFormAlertMsg string `json:"-" toml:"-"`
}

func (it *ConfigCommon) reset() {

	if it.InstanceID == "" {
		it.InstanceID = inauth.RandHexString(16)
	}

	if it.HttpPort == 0 {
		it.HttpPort = 3000
	}

	if it.ServiceName == "" {
		it.ServiceName = "hooto IAM Service"
	}

	if it.WebUiBannerTitle == "" {
		it.WebUiBannerTitle = "Account Panel"
	}

	if len(it.AccessKeys) < 1 {
		key, _ := inauth.GenerateSecretKeyBase62(40)
		it.AccessKeys = append(it.AccessKeys, &inauth.AccessKey{
			Id:     inauth.RandHexString(8),
			Secret: key,
		})
	}
}

func resolvePrefix(prefix string) string {
	if prefix != "" {
		return filepath.Clean(prefix)
	}
	abs, _ := filepath.Abs(filepath.Join(filepath.Dir(os.Args[0]), ".."))
	return abs
}

func Setup(prefix string) error {
	Prefix = resolvePrefix(prefix)
	configFilePath = filepath.Join(Prefix, "etc", "iam_config.toml")

	raw, err := os.ReadFile(configFilePath)
	if err == nil {
		if err := toml.Unmarshal(raw, Config); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	Config.reset()

	return Flush()
}

func SetupConfig(prefix string, cfg *ConfigCommon) error {
	Prefix = resolvePrefix(prefix)

	if cfg == nil {
		cfg = &ConfigCommon{}
	}
	cfg.reset()

	Config = cfg
	return nil
}

func Flush() error {
	if configFilePath == "" {
		return nil
	}
	raw, err := toml.Marshal(Config)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(configFilePath), 0o750); err != nil {
		return err
	}
	return os.WriteFile(configFilePath, raw, 0o640)
}
