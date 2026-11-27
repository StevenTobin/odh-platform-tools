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

package source

import (
	"github.com/lburgazzoli/odh-platform-tools/pkg/util/option"
)

// ResolverOptions configures a Resolver's acquisition providers.
type ResolverOptions struct {
	GitTree       GitTreeFunc
	ImageMetadata ImageMetadataFunc
}

// ResolverOption customizes a resolver; nil options are ignored.
type ResolverOption = option.Option[ResolverOptions]

// WithGitTree injects the Git tree acquisition provider.
func WithGitTree(provider GitTreeFunc) ResolverOption {
	return option.FunctionalOption[ResolverOptions](
		func(options *ResolverOptions) {
			options.GitTree = provider
		})
}

// WithImageMetadata injects the image provenance metadata provider.
func WithImageMetadata(provider ImageMetadataFunc) ResolverOption {
	return option.FunctionalOption[ResolverOptions](
		func(options *ResolverOptions) {
			options.ImageMetadata = provider
		})
}

// preset returns the default resolver options. Providers default to
// absent: resolvers that never see a remote locator need none.
func (o ResolverOptions) preset() ResolverOptions {
	return o
}
