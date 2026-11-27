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

package git

import (
	"github.com/lburgazzoli/odh-platform-tools/pkg/util/option"
)

// AcquirerOptions configures Git tree acquisition.
type AcquirerOptions struct {
	// Fetcher overrides the acquisition seam; nil selects the
	// default go-git anonymous HTTPS fetcher.
	Fetcher Fetcher
}

// ApplyTo replaces the configuration with this preset.
func (o AcquirerOptions) ApplyTo(target *AcquirerOptions) {
	*target = o
}

// AcquirerOption customizes construction; options apply in order and
// nil options are ignored.
type AcquirerOption = option.Option[AcquirerOptions]

// WithFetcher injects the acquisition seam. A nil fetcher is
// ignored, keeping the default go-git HTTPS fetcher.
func WithFetcher(fetcher Fetcher) AcquirerOption {
	return option.FunctionalOption[AcquirerOptions](func(target *AcquirerOptions) {
		if fetcher != nil {
			target.Fetcher = fetcher
		}
	})
}

// preset applies defaults to unset fields.
func (o AcquirerOptions) preset() AcquirerOptions {
	if o.Fetcher == nil {
		o.Fetcher = httpsFetcher{}
	}

	return o
}
