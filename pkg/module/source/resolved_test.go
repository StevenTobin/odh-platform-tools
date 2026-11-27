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
	"errors"
	"io/fs"
	"testing"
	"testing/fstest"

	. "github.com/onsi/gomega"

	moduleerrors "github.com/lburgazzoli/odh-platform-tools/pkg/module/errors"
	"github.com/lburgazzoli/odh-platform-tools/pkg/util/option"
)

// fixtureFilesystem is a complete in-memory filesystem fixture.
var fixtureFilesystem fstest.MapFS = map[string]*fstest.MapFile{
	"charts/mod/definition.yaml": {
		Data: []byte("kind: PlatformModuleDefinition\n"),
	},
}

// fixtureDisplayLocation is a complete safe display identity.
const fixtureDisplayLocation = "git://github.com/owner/repo.git?ref=" +
	"0123456789abcdef0123456789abcdef01234567#charts/mod"

// TestNewOriginOptions proves the Origin option machinery: provenance
// options target the origin directly and a nil option is ignored.
func TestNewOriginOptions(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	origin := NewOrigin(fixtureDisplayLocation,
		nil,
		option.FunctionalOption[Origin](func(origin *Origin) {
			origin.repository = "https://github.com/owner/repo.git"
		}),
		WithCommit("0123456789abcdef0123456789abcdef01234567"),
		WithImage("quay.io/org/repo:1.2.3"),
	)

	g.Expect(origin.Display()).To(Equal(fixtureDisplayLocation))
	g.Expect(origin.Repository()).To(Equal("https://github.com/owner/repo.git"))
	g.Expect(origin.Commit()).To(Equal("0123456789abcdef0123456789abcdef01234567"))
	g.Expect(origin.Image()).To(Equal("quay.io/org/repo:1.2.3"))

	local := NewOrigin("/opt/modules/definition.yaml")
	g.Expect(local.Display()).To(Equal("/opt/modules/definition.yaml"))
	g.Expect(local.Repository()).To(BeEmpty())
	g.Expect(local.Commit()).To(BeEmpty())
	g.Expect(local.Image()).To(BeEmpty())
}

// TestNewResolvedValidatesInput proves resolved inputs require a
// filesystem, a display identity, and a valid repository-relative
// entry path.
func TestNewResolvedValidatesInput(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fs       fs.FS
		entry    string
		origin   Origin
		wantText string
	}{
		{
			name:     "nil filesystem",
			fs:       nil,
			entry:    "charts/mod",
			origin:   NewOrigin(fixtureDisplayLocation),
			wantText: "requires a filesystem",
		},
		{
			name:     "blank origin display",
			fs:       fixtureFilesystem,
			entry:    "charts/mod",
			origin:   NewOrigin(""),
			wantText: "requires an origin display identity",
		},
		{
			name:     "absolute entry",
			fs:       fixtureFilesystem,
			entry:    "/charts/mod",
			origin:   NewOrigin(fixtureDisplayLocation),
			wantText: "must be repository-relative",
		},
		{
			name:     "entry above root",
			fs:       fixtureFilesystem,
			entry:    "../charts/mod",
			origin:   NewOrigin(fixtureDisplayLocation),
			wantText: "must not traverse above the repository root",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			g := NewWithT(t)

			_, err := NewResolved(tc.fs, tc.entry, tc.origin)

			g.Expect(err).To(HaveOccurred())
			g.Expect(errors.Is(err, moduleerrors.ErrInvalidSourceInput)).To(BeTrue())
			g.Expect(err.Error()).To(ContainSubstring(tc.wantText))
		})
	}
}

// TestResolvedAccessors proves a resolved input exposes its read-only
// filesystem, its cleaned virtual entry path, and its origin — with
// valid ../ movement retained within the repository.
func TestResolvedAccessors(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	origin := NewOrigin(fixtureDisplayLocation,
		WithRepository("https://github.com/owner/repo.git"),
		WithCommit("0123456789abcdef0123456789abcdef01234567"),
		WithImage("quay.io/org/repo:1.2.3"),
	)

	resolved, err := NewResolved(fixtureFilesystem, "charts/other/../mod", origin)

	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(resolved.Filesystem()).To(Equal(fs.FS(fixtureFilesystem)))
	g.Expect(resolved.Entry()).To(Equal("charts/mod"))
	g.Expect(resolved.Origin()).To(Equal(origin))

	root, err := NewResolved(fixtureFilesystem, "", origin)
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(root.Entry()).To(BeEmpty(),
		"the empty entry selects the filesystem root")
}

// TestImageMetadataAccessors proves provenance metadata carries
// repository and commit only.
func TestImageMetadataAccessors(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	metadata := NewImageMetadata(
		"https://github.com/owner/repo.git",
		"0123456789abcdef0123456789abcdef01234567",
	)

	g.Expect(metadata.Repository()).To(Equal("https://github.com/owner/repo.git"))
	g.Expect(metadata.Commit()).To(Equal("0123456789abcdef0123456789abcdef01234567"))
}

// TestAcquisitionContractSignatures locks the injected provider
// signatures at compile time: contexts in, read-only trees and
// metadata out, never implementation packages.
func TestAcquisitionContractSignatures(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	var gitTree GitTreeFunc = func(
		_ context.Context,
		_ string,
		_ string,
	) (fs.FS, error) {
		return fixtureFilesystem, nil
	}
	var imageMetadata ImageMetadataFunc = func(
		_ context.Context,
		_ string,
	) (ImageMetadata, error) {
		return NewImageMetadata(
			"https://github.com/owner/repo.git",
			"0123456789abcdef0123456789abcdef01234567",
		), nil
	}
	var resolve ResolveFunc = func(
		_ context.Context,
		ref Reference,
	) (Resolved, error) {
		return NewResolved(fixtureFilesystem, ref.EntryPath(),
			NewOrigin(ref.Display()))
	}

	filesystem, err := gitTree(context.Background(),
		"https://github.com/owner/repo.git",
		"0123456789abcdef0123456789abcdef01234567")
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(filesystem).NotTo(BeNil())

	metadata, err := imageMetadata(context.Background(), "quay.io/org/repo:1.2.3")
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(metadata.Repository()).NotTo(BeEmpty())

	ref, err := Parse(fixtureDisplayLocation)
	g.Expect(err).NotTo(HaveOccurred())

	resolved, err := resolve(context.Background(), ref)
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(resolved.Entry()).To(Equal("charts/mod"))
	g.Expect(resolved.Origin().Display()).To(Equal(fixtureDisplayLocation))
}
