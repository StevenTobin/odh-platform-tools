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

// Package source defines the location model for module source inputs
// and the injected contracts that turn locations into read-only
// content.
//
// A location is one of three forms: a literal filesystem path, a
// container image carrying provenance labels, or a commit-qualified
// HTTPS Git repository. Locators are classified before parsing: only
// explicit scheme:// forms and the fs:/, fs:./ and fs:../ spellings
// are URI inputs; every other bare path is kept as literal
// operating-system path bytes, never URL-parsed or unescaped, so a
// local name containing %, #, ? or colons survives verbatim. A
// URI-shaped local name is selected with a ./ prefix.
package source

import (
	"strings"

	moduleerrors "github.com/lburgazzoli/odh-platform-tools/pkg/module/errors"
)

// Kind identifies the acquisition strategy a location selects.
type Kind uint8

const (
	// KindFilesystem selects the caller's operating-system filesystem.
	KindFilesystem Kind = iota

	// KindImage selects a container image whose provenance labels
	// identify a commit-qualified Git repository.
	KindImage

	// KindGit selects an HTTPS Git repository at an exact commit.
	KindGit
)

// String returns the location family name.
func (k Kind) String() string {
	switch k {
	case KindFilesystem:
		return "filesystem"
	case KindImage:
		return "image"
	case KindGit:
		return "git"
	default:
		return "unknown"
	}
}

// Reference is a parsed, validated source location. The zero value is
// not a valid reference; Parse and NewGitReference construct them.
//
// Native local-path information (FilesystemPath) stays separate from
// virtual remote entry paths (EntryPath): the former is operating
// system bytes for the caller's disk, the latter a repository-relative
// slash-separated path inside a remote tree.
type Reference struct {
	kind           Kind
	display        string
	filesystemPath string
	imageReference string
	repository     string
	commit         string
	entryPath      string
}

// Parse classifies and parses a source locator into a Reference.
//
// Supported forms are bare local paths, fs:///absolute/path (or
// fs:/absolute/path), fs:./relative/path, image://registry/
// repository:tag#repo/path (a digest may stand in for the tag), and
// git://host/owner/repo.git?ref=<commit>#repo/path. The fragment is a
// repository-relative selected path; an absent fragment selects the
// repository root. The git scheme is an HTTPS repository locator with
// an explicit commit, not the native Git transport.
//
// Rejections carry moduleerrors.ErrInvalidSourceInput and a safe
// display identity: rejected userinfo and secret query data are never
// echoed, and a nonsecret placeholder stands in when safe redaction
// cannot be guaranteed.
func Parse(locator string) (Reference, error) {
	if strings.TrimSpace(locator) == "" {
		return Reference{}, moduleerrors.New(moduleerrors.ErrInvalidSourceInput,
			"source location must not be blank")
	}

	if !isURIInput(locator) {
		return Reference{
			kind:           KindFilesystem,
			display:        locator,
			filesystemPath: locator,
		}, nil
	}

	return parseURI(locator)
}

// IsURI reports whether a locator is a self-contained URI input — a
// git, image, or fs URI — rather than a bare path anchored at a base
// location. Consumers that resolve authored paths relative to a
// resolved input use it to detect locators that must acquire their
// own source instead.
func IsURI(locator string) bool {
	return isURIInput(locator)
}

// Kind reports the acquisition strategy selected by the location.
func (r Reference) Kind() Kind {
	return r.kind
}

// Display returns the safe display identity of the location: the
// authored locator for parsed references. It never contains
// credentials; rejected locators report their identity through their
// error message instead.
func (r Reference) Display() string {
	return r.display
}

// FilesystemPath returns the native operating-system path of a
// filesystem location, exactly as classified or as decoded from its
// fs: URI. It is empty for image and Git locations, which have no
// native disk path.
func (r Reference) FilesystemPath() string {
	return r.filesystemPath
}

// ImageReference returns the authored registry reference of an image
// location — authority and repository path with tag or digest, exactly
// as spelled by the user apart from the removed locator scheme and
// fragment. It is empty for filesystem and Git locations.
func (r Reference) ImageReference() string {
	return r.imageReference
}

// Repository returns the canonical HTTPS repository URL of a Git
// location. It is empty for filesystem and image locations.
func (r Reference) Repository() string {
	return r.repository
}

// Commit returns the exact commit of a Git location as a full
// 40-character hexadecimal SHA. It is empty for filesystem and image
// locations.
func (r Reference) Commit() string {
	return r.commit
}

// EntryPath returns the repository-relative selected entry path of a
// remote location; the empty value selects the repository root. It is
// empty for filesystem locations, whose entry is the native path
// itself.
func (r Reference) EntryPath() string {
	return r.entryPath
}
