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

package renderer

import (
	enginetypes "github.com/k8s-manifest-kit/engine/pkg/types"

	"github.com/lburgazzoli/odh-platform-tools/pkg/module/source"
	"github.com/lburgazzoli/odh-platform-tools/pkg/util/option"
)

// RenderOptions configures namespace handling and post-rendering.
type RenderOptions struct {
	// Namespace becomes Helm's release namespace or Kustomize's namespace
	// transform target. Empty leaves namespace handling to the source.
	Namespace string

	// PostRenderers run after apply ordering, in the supplied order.
	PostRenderers []enginetypes.PostRenderer

	// SourceBase is the resolved input the definition was read from.
	// When set, authored manifest paths resolve against that input
	// instead of the definition file's native directory; without it,
	// rendering keeps its local-path semantics.
	SourceBase source.Resolved

	// SourceResolver acquires self-contained manifest locators and
	// resolves paths inside remote bases. When nil, a provider-less
	// resolver stands in: in-tree resolution keeps working and remote
	// acquisition fails closed.
	SourceResolver *source.Resolver
}

// ApplyTo replaces the options and clones the processor slice.
func (opts RenderOptions) ApplyTo(target *RenderOptions) {
	preset := RenderOptions{
		Namespace:      opts.Namespace,
		PostRenderers:  make([]enginetypes.PostRenderer, len(opts.PostRenderers)),
		SourceBase:     opts.SourceBase,
		SourceResolver: opts.SourceResolver,
	}
	copy(preset.PostRenderers, opts.PostRenderers)

	*target = preset
}

// RenderOption customizes rendering; nil options are ignored.
type RenderOption = option.Option[RenderOptions]

// WithNamespace sets the backend namespace.
func WithNamespace(namespace string) RenderOption {
	return option.FunctionalOption[RenderOptions](func(target *RenderOptions) {
		target.Namespace = namespace
	})
}

// WithPostRenderer appends a processor.
func WithPostRenderer(postRenderer enginetypes.PostRenderer) RenderOption {
	return option.FunctionalOption[RenderOptions](func(target *RenderOptions) {
		target.PostRenderers = append(target.PostRenderers, postRenderer)
	})
}

// WithSourceBase sets the resolved input the definition was read
// from. Authored manifest paths then resolve relative to that input:
// local bases keep operating-system semantics anchored at the
// definition's native placement, remote bases resolve within their
// acquired tree, and self-contained locators acquire their own
// source through the resolver.
func WithSourceBase(base source.Resolved) RenderOption {
	return option.FunctionalOption[RenderOptions](func(target *RenderOptions) {
		target.SourceBase = base
	})
}

// WithSourceResolver injects the source resolver used to acquire
// self-contained manifest locators and to resolve paths inside
// remote bases. Without one, in-tree resolution still works and
// remote acquisition fails closed.
func WithSourceResolver(resolver *source.Resolver) RenderOption {
	return option.FunctionalOption[RenderOptions](func(target *RenderOptions) {
		target.SourceResolver = resolver
	})
}
