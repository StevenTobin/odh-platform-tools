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
	"strings"

	moduleerrors "github.com/lburgazzoli/odh-platform-tools/pkg/module/errors"
	"github.com/lburgazzoli/odh-platform-tools/pkg/util/option"
)

// Resolved is a read-only source input ready for consumption: a
// filesystem view, the selected entry path within it, and where it
// came from. Renderers receive this capability, never a fake native
// disk path; the entry path is a virtual slash-separated path inside
// the filesystem view, kept separate from any native local path the
// origin started from.
type Resolved struct {
	filesystem fs.FS
	entry      string
	origin     Origin
	localPath  string
}

// NewResolved validates and constructs a resolved input. The
// filesystem must be non-nil, the entry path must be a valid
// repository-relative selection (empty selects the root), and the
// origin must carry a display identity. Failures are
// moduleerrors.ErrInvalidSourceInput.
func NewResolved(
	filesystem fs.FS,
	entry string,
	origin Origin,
) (Resolved, error) {
	if filesystem == nil {
		return Resolved{}, moduleerrors.New(moduleerrors.ErrInvalidSourceInput,
			"resolved input requires a filesystem")
	}
	if strings.TrimSpace(origin.display) == "" {
		return Resolved{}, moduleerrors.New(moduleerrors.ErrInvalidSourceInput,
			"resolved input requires an origin display identity")
	}

	normalizedEntry, err := normalizeEntry(entry)
	if err != nil {
		return Resolved{}, moduleerrors.New(moduleerrors.ErrInvalidSourceInput,
			"invalid resolved entry path: "+err.Error())
	}

	return Resolved{
		filesystem: filesystem,
		entry:      normalizedEntry,
		origin:     origin,
	}, nil
}

// Filesystem returns the read-only filesystem view of the input.
func (r Resolved) Filesystem() fs.FS {
	return r.filesystem
}

// Entry returns the selected entry path within the filesystem view;
// the empty value selects the root.
func (r Resolved) Entry() string {
	return r.entry
}

// Origin returns the provenance of the input.
func (r Resolved) Origin() Origin {
	return r.origin
}

// LocalPath returns the native operating-system placement of a local
// input — the absolute path of the selected file or directory on the
// caller's disk. It is empty for remote inputs, whose entry is a
// virtual path inside an acquired tree.
func (r Resolved) LocalPath() string {
	return r.localPath
}

// Origin describes where a resolved input came from: a safe display
// identity plus optional remote provenance. Local inputs carry only
// the display identity; remote inputs add the repository and exact
// commit they were acquired at, and image-derived inputs add the
// primary image reference the content was found through.
type Origin struct {
	display    string
	repository string
	commit     string
	image      string
}

// OriginOption customizes an Origin; nil options are ignored.
type OriginOption = option.Option[Origin]

// WithRepository records the canonical HTTPS repository URL the input
// was acquired from.
func WithRepository(repository string) OriginOption {
	return option.FunctionalOption[Origin](
		func(origin *Origin) {
			origin.repository = repository
		})
}

// WithCommit records the exact commit the input was acquired at.
func WithCommit(commit string) OriginOption {
	return option.FunctionalOption[Origin](
		func(origin *Origin) {
			origin.commit = commit
		})
}

// WithImage records the primary image reference the input's content
// was found through.
func WithImage(image string) OriginOption {
	return option.FunctionalOption[Origin](
		func(origin *Origin) {
			origin.image = image
		})
}

// NewOrigin builds an Origin from a nonblank safe display identity —
// typically a parsed reference's Display value, which never carries
// credentials.
func NewOrigin(display string, opts ...OriginOption) Origin {
	origin := Origin{
		display: display,
	}

	for _, opt := range opts {
		if opt != nil {
			opt.ApplyTo(&origin)
		}
	}

	return origin
}

// Display returns the safe display identity of the origin location.
func (o Origin) Display() string {
	return o.display
}

// Repository returns the canonical HTTPS repository URL, or empty for
// local inputs.
func (o Origin) Repository() string {
	return o.repository
}

// Commit returns the exact commit, or empty for local inputs.
func (o Origin) Commit() string {
	return o.commit
}

// Image returns the primary image reference, or empty when the input
// was not reached through an image.
func (o Origin) Image() string {
	return o.image
}

// ImageMetadata is the provenance metadata read from a container
// image's manifest and config labels: which repository and exact
// commit produced it. It never carries executable or image layer
// content.
type ImageMetadata struct {
	repository string
	commit     string
}

// NewImageMetadata builds provenance metadata from git.url and
// git.commit label values.
func NewImageMetadata(repository string, commit string) ImageMetadata {
	return ImageMetadata{
		repository: repository,
		commit:     commit,
	}
}

// Repository returns the git.url label value.
func (m ImageMetadata) Repository() string {
	return m.repository
}

// Commit returns the git.commit label value.
func (m ImageMetadata) Commit() string {
	return m.commit
}

// GitTreeFunc acquires a read-only filesystem view of a Git repository
// at an exact commit over anonymous HTTPS. Implementations must wrap
// retrieval failures as moduleerrors.ErrSourceAcquisition and keep
// cancellation and deadline causes discoverable with errors.Is.
type GitTreeFunc func(
	ctx context.Context,
	repository string,
	commit string,
) (fs.FS, error)

// ImageMetadataFunc inspects a container image's manifest and config
// labels — never its layers — and reports the image's provenance
// metadata. Implementations must wrap retrieval failures as
// moduleerrors.ErrSourceAcquisition and keep cancellation and deadline
// causes discoverable with errors.Is.
type ImageMetadataFunc func(
	ctx context.Context,
	image string,
) (ImageMetadata, error)

// ResolveFunc resolves a parsed reference into a read-only input,
// acquiring remote trees and metadata through injected providers.
// Source input failures stay moduleerrors.ErrInvalidSourceInput;
// retrieval failures are moduleerrors.ErrSourceAcquisition; both keep
// cancellation and deadline causes discoverable with errors.Is.
type ResolveFunc func(
	ctx context.Context,
	ref Reference,
) (Resolved, error)
