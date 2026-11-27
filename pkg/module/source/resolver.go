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
	"context"
	"io/fs"
	"sync"

	moduleerrors "github.com/lburgazzoli/odh-platform-tools/pkg/module/errors"
)

// Resolver composes filesystem, direct-Git and image-to-Git
// acquisition into one origin-aware resolution service. Remote trees
// and image metadata are acquired at most once per repository, commit
// and image reference for the resolver's lifetime, so a single
// preparation never re-inspects a tag or re-fetches a tree it already
// holds. It is safe for concurrent use; acquisitions serialize on an
// internal lock, trading throughput for exactly-once retrieval.
//
// The zero value is not usable; construct it with NewResolver. The
// resolver never imports its provider implementations — Git trees and
// image metadata arrive through the injected GitTreeFunc and
// ImageMetadataFunc contracts.
type Resolver struct {
	options ResolverOptions

	mutex    sync.Mutex
	trees    map[string]fs.FS
	metadata map[string]ImageMetadata
}

// NewResolver returns a resolver using the injected acquisition
// providers. Without a Git provider, Git and image locations cannot
// resolve; without an image provider, image locations cannot resolve.
// Nil options are ignored.
func NewResolver(opts ...ResolverOption) *Resolver {
	options := ResolverOptions{}.preset()

	for _, opt := range opts {
		if opt != nil {
			opt.ApplyTo(&options)
		}
	}

	return &Resolver{
		options:  options,
		trees:    make(map[string]fs.FS),
		metadata: make(map[string]ImageMetadata),
	}
}

// Resolve turns a locator into a read-only input. Bare local paths and
// fs: URIs select the caller's operating-system filesystem, resolved
// against the invocation working directory; Git locations acquire the
// exact committed tree; image locations first read the image's
// provenance labels and then acquire the tree they identify, keeping
// the supplied image reference as origin information.
//
// Source input failures are moduleerrors.ErrInvalidSourceInput;
// retrieval failures are moduleerrors.ErrSourceAcquisition. Both keep
// cancellation and deadline causes discoverable with errors.Is.
func (r *Resolver) Resolve(
	ctx context.Context,
	locator string,
) (Resolved, error) {
	ref, err := Parse(locator)
	if err != nil {
		return Resolved{}, err
	}

	switch ref.Kind() {
	case KindFilesystem:
		return resolveLocalReference(ref)
	case KindGit:
		return r.resolveGitReference(ctx, ref)
	case KindImage:
		return r.resolveImageReference(ctx, ref)
	default:
		return Resolved{}, moduleerrors.New(moduleerrors.ErrInvalidSourceInput,
			"unsupported source location kind "+ref.Kind().String())
	}
}

// ResolveIn resolves an auxiliary locator relative to a resolved
// directory input. A bare path selects an entry within the same
// acquired tree for remote bases — reusing its tree and provenance
// without a second acquisition — while local bases keep bare paths
// relative to the invocation working directory. URI inputs are
// self-contained: an fs: URI addresses the caller's filesystem, and
// Git or image URIs acquire their own trees.
func (r *Resolver) ResolveIn(
	ctx context.Context,
	base Resolved,
	locator string,
) (Resolved, error) {
	return r.resolveRelative(ctx, base, locator, base.Entry(), false)
}

// ResolveBeside resolves an auxiliary locator relative to the
// containing directory of a resolved file input: a definition file
// anchors its siblings. Resolution rules otherwise match ResolveIn.
func (r *Resolver) ResolveBeside(
	ctx context.Context,
	base Resolved,
	locator string,
) (Resolved, error) {
	return r.resolveRelative(ctx, base, locator, parentEntry(base.Entry()), true)
}

// PortableLocator renders the canonical commit-qualified Git locator
// of a remote input, suitable for saving into a definition: the
// locator survives disposal of the in-memory tree and carries no
// credentials. Local inputs have no portable locator and are rejected
// with moduleerrors.ErrInvalidSourceInput.
func (r Resolved) PortableLocator() (string, error) {
	repository := r.origin.Repository()
	if repository == "" {
		return "", moduleerrors.New(moduleerrors.ErrInvalidSourceInput,
			"only remote inputs carry a portable git locator")
	}

	return GitLocator(repository, r.origin.Commit(), r.entry)
}

// resolveGitReference acquires the exact committed tree of a Git
// location through the injected provider, reusing any tree already
// acquired for the same repository and commit.
func (r *Resolver) resolveGitReference(
	ctx context.Context,
	ref Reference,
) (Resolved, error) {
	tree, err := r.gitTree(ctx, ref.Repository(), ref.Commit())
	if err != nil {
		return Resolved{}, err
	}

	return NewResolved(tree, ref.EntryPath(),
		NewOrigin(ref.Display(),
			WithRepository(ref.Repository()),
			WithCommit(ref.Commit())))
}

// resolveImageReference reads an image location's provenance metadata
// through the injected provider — at most once per image reference —
// validates it, and then acquires the exact committed tree the labels
// identify. The supplied image reference is preserved as origin
// information; it is never rewritten into a child digest.
func (r *Resolver) resolveImageReference(
	ctx context.Context,
	ref Reference,
) (Resolved, error) {
	metadata, err := r.imageMetadata(ctx, ref.ImageReference())
	if err != nil {
		return Resolved{}, err
	}

	if err := ValidateImageProvenance(
		metadata.Repository(), metadata.Commit()); err != nil {
		return Resolved{}, err
	}

	tree, err := r.gitTree(ctx, metadata.Repository(), metadata.Commit())
	if err != nil {
		return Resolved{}, err
	}

	return NewResolved(tree, ref.EntryPath(),
		NewOrigin(ref.Display(),
			WithRepository(metadata.Repository()),
			WithCommit(metadata.Commit()),
			WithImage(ref.ImageReference())))
}

// resolveRelative implements the origin-aware auxiliary resolution of
// ResolveIn and ResolveBeside. fileBase selects the containing-file
// anchoring of ResolveBeside; the base entry must be a directory for
// ResolveIn and a file for ResolveBeside.
func (r *Resolver) resolveRelative(
	ctx context.Context,
	base Resolved,
	locator string,
	dirBase string,
	fileBase bool,
) (Resolved, error) {
	if base.filesystem == nil {
		return Resolved{}, moduleerrors.New(moduleerrors.ErrInvalidSourceInput,
			"relative resolution requires a resolved base input")
	}

	if isURIInput(locator) {
		return r.Resolve(ctx, locator)
	}

	if base.origin.Repository() == "" {
		// Local bases keep bare auxiliary paths relative to the
		// invocation working directory, exactly like direct local
		// input; the base itself never re-anchors them.
		return r.Resolve(ctx, locator)
	}

	if err := validateBaseShape(base, fileBase); err != nil {
		return Resolved{}, err
	}

	entry, err := joinRemoteEntry(dirBase, locator)
	if err != nil {
		return Resolved{}, err
	}

	return NewResolved(base.filesystem, entry, base.origin)
}

// gitTree returns the cached tree for a repository and commit,
// acquiring it through the injected provider on first use. The lock is
// held across acquisition so a key is never acquired twice.
func (r *Resolver) gitTree(
	ctx context.Context,
	repository string,
	commit string,
) (fs.FS, error) {
	if r.options.GitTree == nil {
		return nil, moduleerrors.New(moduleerrors.ErrInvalidSourceInput,
			"git acquisition is not configured for this resolver")
	}

	key := treeKey(repository, commit)

	r.mutex.Lock()
	defer r.mutex.Unlock()

	if tree, ok := r.trees[key]; ok {
		return tree, nil
	}

	tree, err := r.options.GitTree(ctx, repository, commit)
	if err != nil {
		return nil, err
	}
	if tree == nil {
		return nil, moduleerrors.New(moduleerrors.ErrSourceAcquisition,
			"git acquisition returned no filesystem for the requested commit")
	}

	r.trees[key] = tree

	return tree, nil
}

// imageMetadata returns the cached provenance metadata for an image
// reference, reading it through the injected provider on first use.
// The lock is held across inspection so a tag is never re-read while
// preparing the same input.
func (r *Resolver) imageMetadata(
	ctx context.Context,
	image string,
) (ImageMetadata, error) {
	if r.options.ImageMetadata == nil {
		return ImageMetadata{}, moduleerrors.New(moduleerrors.ErrInvalidSourceInput,
			"image metadata inspection is not configured for this resolver")
	}

	r.mutex.Lock()
	defer r.mutex.Unlock()

	if metadata, ok := r.metadata[image]; ok {
		return metadata, nil
	}

	metadata, err := r.options.ImageMetadata(ctx, image)
	if err != nil {
		return ImageMetadata{}, err
	}

	r.metadata[image] = metadata

	return metadata, nil
}
