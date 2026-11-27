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
	"bytes"
	"context"

	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/types"

	moduleerrors "github.com/lburgazzoli/odh-platform-tools/pkg/module/errors"
)

// gitPair is the git.url/git.commit label pair one runnable image
// variant declares.
type gitPair struct {
	repository string
	commit     string
}

// manifestKind distinguishes image manifests from indexes.
type manifestKind int

const (
	manifestImage manifestKind = iota
	manifestIndex
)

// Descriptor annotation conventions marking recognized non-runnable
// artifacts — buildx provenance and SBOM attestations — which carry no
// container image and no Git labels. Recognition happens on the
// descriptor alone, without fetching the artifact's manifest.
const (
	referenceTypeAnnotation = "vnd.docker.reference.type"
	attestationManifestType = "attestation-manifest"
)

// isArtifactDescriptor reports whether an index child descriptor is a
// recognized non-runnable artifact. An unknown or missing descriptor
// platform alone is never evidence of an artifact: potentially
// runnable children are inspected, not skipped.
func isArtifactDescriptor(descriptor v1.Descriptor) bool {
	return descriptor.Annotations[referenceTypeAnnotation] == attestationManifestType
}

// isRunnableConfigMediaType reports whether a manifest's config media
// type carries a runnable container image configuration.
func isRunnableConfigMediaType(mediaType types.MediaType) bool {
	return mediaType == types.OCIConfigJSON || mediaType == types.DockerConfigJSON
}

// isArtifactConfigMediaType reports whether a manifest's config media
// type marks a recognized non-runnable artifact — attestation and
// signature manifests built on the empty OCI config — whose payload
// must not be fetched.
func isArtifactConfigMediaType(mediaType types.MediaType) bool {
	return mediaType == types.OCIEmptyJSON
}

// classifyManifest decides whether a fetched descriptor carries an
// image manifest or an index. The registry-reported media type leads;
// when it is missing or unrecognized the decision falls back to the
// manifest bytes — an index declares child manifests, an image
// manifest declares a config blob. Content that cannot be classified
// is invalid input, never a silent skip.
func classifyManifest(image string, descriptor *remote.Descriptor) (manifestKind, error) {
	mediaType := descriptor.MediaType
	switch {
	case mediaType.IsIndex():
		return manifestIndex, nil
	case mediaType.IsImage():
		return manifestImage, nil
	case mediaType == types.DockerManifestSchema1 ||
		mediaType == types.DockerManifestSchema1Signed:
		return manifestImage, moduleerrors.New(moduleerrors.ErrInvalidSourceInput,
			"the image "+image+" uses a legacy docker schema 1 manifest, "+
				"which is not supported")
	}

	if index, err := v1.ParseIndexManifest(bytes.NewReader(descriptor.Manifest)); err == nil && len(index.Manifests) > 0 {
		return manifestIndex, nil
	}
	if manifest, err := v1.ParseManifest(bytes.NewReader(descriptor.Manifest)); err == nil && manifest.Config.Digest.Hex != "" {
		return manifestImage, nil
	}

	return manifestImage, moduleerrors.New(moduleerrors.ErrInvalidSourceInput,
		"the manifest of "+image+" is neither a recognizable image index "+
			"nor an image manifest")
}

// remoteOptions builds the registry client options for one
// invocation: the caller's context, the configured transport and the
// configured keychain. No platform is ever selected.
func (i Inspector) remoteOptions(ctx context.Context) []remote.Option {
	return []remote.Option{
		remote.WithContext(ctx),
		remote.WithTransport(i.settings.transport),
		remote.WithAuthFromKeychain(i.settings.keychain),
	}
}

// failed classifies a registry access failure — network, transport or
// registry error — as a source acquisition failure whose raw cause
// stays wrapped, keeping cancellation and deadline identities
// reachable with errors.Is.
func (i Inspector) failed(action string, cause error) error {
	return moduleerrors.New(moduleerrors.ErrSourceAcquisition,
		"could not "+action,
		moduleerrors.WithCause(cause))
}
