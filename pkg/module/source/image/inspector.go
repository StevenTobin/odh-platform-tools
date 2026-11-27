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

// Package image reads Git provenance metadata from container image
// registries: the git.url and git.commit labels Konflux builds record
// in their image configurations. Inspection fetches manifests, indexes
// and configuration blobs only — never image layers — and preserves
// the caller's image reference as the controller identity instead of
// rewriting tags into digests or index references into child
// references.
package image

import (
	"bytes"
	"context"
	"fmt"
	"strings"

	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/remote"

	moduleerrors "github.com/lburgazzoli/odh-platform-tools/pkg/module/errors"
	"github.com/lburgazzoli/odh-platform-tools/pkg/module/source"
)

// Git label keys read from image configurations. No other label can
// stand in for a missing one.
const (
	gitURLLabel    = "git.url"
	gitCommitLabel = "git.commit"
)

// Inspector reads Git provenance metadata from container images over
// the registry protocol. An inspector is immutable and safe for
// concurrent use; every Inspect call resolves its image freshly, with
// no cross-invocation caching and no claim that a tag is immutable.
type Inspector struct {
	settings Settings
}

// New returns an inspector with the given settings applied over the
// production defaults: ordinary TLS verification and ordinary library
// credential discovery.
func New(opts ...Option) Inspector {
	settings := Settings{}
	for _, opt := range opts {
		if opt != nil {
			opt.ApplyTo(&settings)
		}
	}

	return Inspector{settings: settings.withDefaults()}
}

// Inspect resolves an image reference into the Git repository and
// commit its image configurations declare, without changing the
// supplied image reference.
//
// A single manifest supplies its own labels. Indexes — including
// nested indexes — are traversed and every runnable variant must
// declare the same valid git.url/git.commit pair; build dates and
// architecture labels are never compared. Recognized non-runnable
// artifact and attestation descriptors are ignored without fetching
// their payloads; an index with no runnable variant is invalid input.
// Missing labels are moduleerrors.ErrSourceMetadataMissing, malformed
// values and non-runnable references are moduleerrors.ErrInvalidSourceInput,
// and registry access failures are moduleerrors.ErrSourceAcquisition
// with the raw cause — including cancellation and deadline causes —
// reachable through errors.Is.
func (i Inspector) Inspect(ctx context.Context, image string) (Result, error) {
	if strings.TrimSpace(image) == "" {
		return Result{}, moduleerrors.New(moduleerrors.ErrInvalidSourceInput,
			"the image reference must not be blank")
	}
	if err := ctx.Err(); err != nil {
		return Result{}, i.failed("inspect "+image, err)
	}

	ref, err := name.ParseReference(image)
	if err != nil {
		return Result{}, moduleerrors.New(moduleerrors.ErrInvalidSourceInput,
			"the image reference is not a valid registry reference",
			moduleerrors.WithCause(err))
	}

	descriptor, err := remote.Get(ref, i.remoteOptions(ctx)...)
	if err != nil {
		return Result{}, i.failed("fetch the manifest of "+image, err)
	}

	pair, err := i.resolve(ctx, ref.Context(), image, descriptor)
	if err != nil {
		return Result{}, err
	}

	return Result{
		image:    image,
		metadata: source.NewImageMetadata(pair.repository, pair.commit),
	}, nil
}

// Inspect resolves an image reference with a fresh inspector; see
// Inspector.Inspect.
func Inspect(ctx context.Context, image string, opts ...Option) (Result, error) {
	return New(opts...).Inspect(ctx, image)
}

// MetadataFunc adapts the inspector to the source acquisition
// contract, so resolvers compose it without importing this package's
// types.
func (i Inspector) MetadataFunc() source.ImageMetadataFunc {
	return func(ctx context.Context, image string) (source.ImageMetadata, error) {
		result, err := i.Inspect(ctx, image)
		return result.metadata, err
	}
}

// Result is the outcome of one inspection: the provenance metadata
// the image declares, paired with the controller identity — the
// original image reference exactly as supplied. Child digests
// consulted while traversing an index are inspection details and
// never replace the runtime image reference.
type Result struct {
	image    string
	metadata source.ImageMetadata
}

// Image returns the original tag, digest or index image string as the
// controller identity.
func (r Result) Image() string {
	return r.image
}

// Metadata returns the Git repository and commit the image's runnable
// variants declare.
func (r Result) Metadata() source.ImageMetadata {
	return r.metadata
}

// resolve classifies the fetched manifest and reads its provenance:
// indexes are traversed, image manifests supply their own labels.
func (i Inspector) resolve(
	ctx context.Context,
	repo name.Repository,
	image string,
	descriptor *remote.Descriptor,
) (gitPair, error) {
	kind, err := classifyManifest(image, descriptor)
	if err != nil {
		return gitPair{}, err
	}

	if kind == manifestIndex {
		index, err := v1.ParseIndexManifest(bytes.NewReader(descriptor.Manifest))
		if err != nil {
			return gitPair{}, i.failed("read the index of "+image, err)
		}

		return i.indexPair(ctx, repo, image, index)
	}

	pair, runnable, err := i.variantPair(image, descriptor)
	if err != nil {
		return gitPair{}, err
	}
	if !runnable {
		return gitPair{}, moduleerrors.New(moduleerrors.ErrInvalidSourceInput,
			"the image "+image+" is not a runnable container image")
	}

	return pair, nil
}

// indexPair traverses an index, including nested indexes, and returns
// the single Git label pair every runnable variant declares. No
// variant is selected by host, default or first member: all runnable
// variants must agree, and an index with no runnable variant is
// invalid input rather than successful empty metadata.
func (i Inspector) indexPair(
	ctx context.Context,
	repo name.Repository,
	image string,
	index *v1.IndexManifest,
) (gitPair, error) {
	var found gitPair
	runnable := 0

	for _, child := range index.Manifests {
		if isArtifactDescriptor(child) {
			continue
		}

		childRef := repo.Digest(child.Digest.String())
		childDesc, err := remote.Get(childRef, i.remoteOptions(ctx)...)
		if err != nil {
			return gitPair{}, i.failed(fmt.Sprintf(
				"fetch the child manifest %s of %s", child.Digest, image), err)
		}

		kind, err := classifyManifest(image, childDesc)
		if err != nil {
			return gitPair{}, err
		}

		var pair gitPair
		runnableChild := false
		if kind == manifestIndex {
			nested, err := v1.ParseIndexManifest(bytes.NewReader(childDesc.Manifest))
			if err != nil {
				return gitPair{}, i.failed(fmt.Sprintf(
					"read the nested index %s of %s", child.Digest, image), err)
			}

			pair, err = i.indexPair(ctx, repo, image, nested)
			if err != nil {
				return gitPair{}, err
			}
			// A nested index only returns with at least one runnable
			// variant of its own; its empty case is an error.
			runnableChild = true
		} else {
			pair, runnableChild, err = i.variantPair(image, childDesc)
			if err != nil {
				return gitPair{}, err
			}
		}

		if !runnableChild {
			continue
		}
		if runnable > 0 && found != pair {
			return gitPair{}, moduleerrors.New(moduleerrors.ErrSourceMetadataMissing,
				"the runnable variants of "+image+
					" declare conflicting "+gitURLLabel+" and "+gitCommitLabel+" labels")
		}
		if runnable == 0 {
			found = pair
		}
		runnable++
	}

	if runnable == 0 {
		return gitPair{}, moduleerrors.New(moduleerrors.ErrInvalidSourceInput,
			"the image index "+image+" declares no runnable container image variant")
	}

	return found, nil
}

// variantPair reads one image manifest's Git provenance from its
// configuration labels. The boolean reports whether the manifest is a
// runnable container image: recognized artifact manifests return
// false without fetching their payload, and unclassifiable manifests
// fail explicitly rather than silently skipping a potentially
// runnable image.
func (i Inspector) variantPair(
	image string,
	descriptor *remote.Descriptor,
) (gitPair, bool, error) {
	manifest, err := v1.ParseManifest(bytes.NewReader(descriptor.Manifest))
	if err != nil {
		return gitPair{}, false, i.failed(fmt.Sprintf(
			"read the image manifest %s of %s", descriptor.Digest, image), err)
	}

	if !isRunnableConfigMediaType(manifest.Config.MediaType) {
		if isArtifactConfigMediaType(manifest.Config.MediaType) {
			return gitPair{}, false, nil
		}

		return gitPair{}, false, moduleerrors.New(moduleerrors.ErrInvalidSourceInput,
			fmt.Sprintf(
				"the image variant %s of %s carries the unrecognized config media type %q; "+
					"refusing to classify it as a runnable image or an artifact",
				descriptor.Digest, image, manifest.Config.MediaType))
	}

	img, err := descriptor.Image()
	if err != nil {
		return gitPair{}, false, i.failed(fmt.Sprintf(
			"read the image variant %s of %s", descriptor.Digest, image), err)
	}
	config, err := img.ConfigFile()
	if err != nil {
		return gitPair{}, false, i.failed(fmt.Sprintf(
			"fetch the configuration of the image variant %s of %s",
			descriptor.Digest, image), err)
	}

	labels := config.Config.Labels
	repository := strings.TrimSpace(labels[gitURLLabel])
	commit := strings.TrimSpace(labels[gitCommitLabel])
	if repository == "" || commit == "" {
		return gitPair{}, false, moduleerrors.New(moduleerrors.ErrSourceMetadataMissing,
			fmt.Sprintf(
				"the image variant %s of %s does not declare the %s and %s labels; "+
					"no other label can stand in for them",
				descriptor.Digest, image, gitURLLabel, gitCommitLabel))
	}
	if err := source.ValidateImageProvenance(repository, commit); err != nil {
		return gitPair{}, false, err
	}

	return gitPair{
		repository: repository,
		commit:     strings.ToLower(commit),
	}, true, nil
}
