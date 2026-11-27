/*
Copyright 2026 Luca Burgazzoli

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package image

import (
	"net/http"

	"github.com/google/go-containerregistry/pkg/authn"

	"github.com/lburgazzoli/odh-platform-tools/pkg/util/option"
)

// Settings configures registry inspection: the HTTP transport and the
// credential keychain used for registry access. Both are injection
// seams for deterministic tests.
type Settings struct {
	transport http.RoundTripper
	keychain  authn.Keychain
}

// Option customizes inspection settings; nil options are ignored.
type Option = option.Option[Settings]

// WithTransport sets the HTTP transport for registry requests. The
// default transport performs ordinary TLS verification.
func WithTransport(transport http.RoundTripper) Option {
	return option.FunctionalOption[Settings](
		func(settings *Settings) {
			settings.transport = transport
		})
}

// WithKeychain sets the credential keychain for registry
// authentication. The default keychain performs ordinary library
// credential discovery.
func WithKeychain(keychain authn.Keychain) Option {
	return option.FunctionalOption[Settings](
		func(settings *Settings) {
			settings.keychain = keychain
		})
}

// withDefaults fills unset settings with the production defaults:
// the standard transport with TLS verification and the library
// default keychain.
func (settings Settings) withDefaults() Settings {
	defaulted := settings
	if defaulted.transport == nil {
		defaulted.transport = http.DefaultTransport
	}
	if defaulted.keychain == nil {
		defaulted.keychain = authn.DefaultKeychain
	}

	return defaulted
}
