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
	"context"
	"io/fs"

	toolApi "github.com/lburgazzoli/odh-platform-tools/pkg/module/api/v1alpha1"
	moduleerrors "github.com/lburgazzoli/odh-platform-tools/pkg/module/errors"
	"github.com/lburgazzoli/odh-platform-tools/pkg/module/source"
)

// renderTarget locates a definition's manifests for one render: a
// read-only filesystem with a virtual entry, or a native
// operating-system definition file whose directory anchors local
// paths.
type renderTarget struct {
	// filesystem and entry select the chart or kustomization
	// directory in memory; filesystem is nil for native targets.
	filesystem fs.FS
	entry      string

	// definitionFile is the native definition file of local targets;
	// its directory anchors authored relative paths exactly as the
	// local-path entrypoints always have.
	definitionFile string
}

// resolveTarget maps a definition's authored manifest path onto a
// render target relative to the resolved input the definition was
// read from.
//
// A self-contained locator — git, image, or fs URI — acquires its own
// source through the resolver, independent of the base. Local bases
// keep operating-system semantics: the definition's native placement
// anchors omission, relative, and absolute authored paths unchanged.
// Remote bases resolve inside the acquired tree: a file-shaped base
// anchors at the definition file's containing directory, while a
// directory-shaped base is its own definition location and anchors at
// the selected directory itself. Relative paths stay within the tree,
// and traversal above the repository root or absolute selections are
// rejected.
func resolveTarget(
	ctx context.Context,
	definition toolApi.PlatformModuleDefinition,
	options RenderOptions,
) (renderTarget, error) {
	authored := authoredManifestPath(definition)
	base := options.SourceBase

	resolver := options.SourceResolver
	if resolver == nil {
		resolver = source.NewResolver()
	}

	if source.IsURI(authored) {
		resolved, err := resolver.Resolve(ctx, authored)
		if err != nil {
			return renderTarget{}, err
		}

		return targetFromResolved(resolved), nil
	}

	if base.Origin().Repository() == "" {
		if base.LocalPath() == "" {
			return renderTarget{}, moduleerrors.New(moduleerrors.ErrInvalidSourceInput,
				"a local source base requires its native placement to anchor manifest paths")
		}

		if baseIsDirectory(base) {
			return renderTarget{}, moduleerrors.New(moduleerrors.ErrInvalidSourceInput,
				"a local source base must be the definition file's placement; a directory"+
					" cannot anchor local manifest paths")
		}

		return renderTarget{definitionFile: base.LocalPath()}, nil
	}

	if baseIsDirectory(base) {
		resolved, err := resolver.ResolveIn(ctx, base, authored)
		if err != nil {
			return renderTarget{}, err
		}

		return targetFromResolved(resolved), nil
	}

	resolved, err := resolver.ResolveBeside(ctx, base, authored)
	if err != nil {
		return renderTarget{}, err
	}

	return targetFromResolved(resolved), nil
}

// baseIsDirectory reports whether a resolved base's entry selects a
// directory: directory bases are their own definition location, while
// file bases anchor their containing directory. The repository root is
// always a directory; views without stat support, and entries that
// cannot be inspected, keep the definition-file anchoring.
func baseIsDirectory(base source.Resolved) bool {
	entry := base.Entry()
	if entry == "" {
		return true
	}

	statFS, ok := base.Filesystem().(fs.StatFS)
	if !ok {
		return false
	}

	info, err := statFS.Stat(entry)
	if err != nil {
		return false
	}

	return info.IsDir()
}

// targetFromResolved maps a resolved manifest input onto a render
// target. Inputs from remote origins are acquired trees; local views
// keep local load policy.
func targetFromResolved(resolved source.Resolved) renderTarget {
	return renderTarget{
		filesystem: resolved.Filesystem(),
		entry:      resolved.Entry(),
	}
}

// authoredManifestPath returns the manifest path the definition
// authored for its backend; an absent backend block or empty path
// selects the definition location itself.
func authoredManifestPath(definition toolApi.PlatformModuleDefinition) string {
	manifests := definition.Spec.Manifests

	switch manifests.Format {
	case toolApi.FormatHelm:
		if helm := manifests.Helm; helm != nil {
			return helm.Path
		}
	case toolApi.FormatKustomize:
		if kustomize := manifests.Kustomize; kustomize != nil {
			return kustomize.Path
		}
	default:
	}

	return ""
}
