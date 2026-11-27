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

package kustomize

import (
	"errors"
	"io"
	"io/fs"
	"testing"
	"testing/fstest"

	moduleerrors "github.com/lburgazzoli/odh-platform-tools/pkg/module/errors"
	. "github.com/onsi/gomega"
)

// TestMaterializeTreeCopiesTheWholeTree proves materialization
// copies files above the entry — same-repository bases stay
// reachable — and roots the loader path at the entry.
func TestMaterializeTreeCopiesTheWholeTree(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	tree := baseTree()

	memory, root, err := materializeTree(tree, "module/manifests/overlays/development")
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(root).To(Equal("/module/manifests/overlays/development"))

	data, err := memory.ReadFile("/module/manifests/base/service.yaml")
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(data).NotTo(BeEmpty())

	entry, err := memory.ReadFile("/module/manifests/overlays/development/kustomization.yaml")
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(entry).NotTo(BeEmpty())
}

// acquiredTreeFS reproduces the acquired-tree contract for
// unsupported entries: ReadDir enumerates them with their type bits
// the way the Git tree filesystem does, but opening one fails with a
// support-boundary error.
type acquiredTreeFS struct {
	fstest.MapFS
}

// Open implements fs.FS.
func (f acquiredTreeFS) Open(name string) (fs.File, error) {
	if file, ok := f.MapFS[name]; ok && file.Mode&fs.ModeSymlink != 0 {
		return nil, fs.ErrInvalid
	}

	return f.MapFS.Open(name)
}

// unsupportedContentFS reproduces the acquired-tree contract for
// entries whose content cannot be supplied: a Git LFS pointer
// enumerates as a regular file — its blob metadata is honest — but
// reading it fails with the tree filesystem's unsupported-content
// classification, while a genuine object failure keeps the
// acquisition category.
type unsupportedContentFS struct {
	fstest.MapFS
}

// lfsPointerPath is the regular tree entry whose content needs LFS
// hydration; objectFailurePath is the entry whose object is missing.
const (
	lfsPointerPath    = "assets/model.bin"
	objectFailurePath = "assets/corrupt.bin"
)

// Open implements fs.FS.
func (f unsupportedContentFS) Open(name string) (fs.File, error) {
	switch name {
	case lfsPointerPath:
		return nil, moduleerrors.New(moduleerrors.ErrInvalidSourceInput,
			"git source path "+name+" is a Git LFS pointer; "+
				"content requiring LFS hydration is not supported",
			moduleerrors.WithCause(&fs.PathError{
				Op: "open", Path: name, Err: fs.ErrInvalid,
			}))
	case objectFailurePath:
		return nil, moduleerrors.New(moduleerrors.ErrSourceAcquisition,
			"git source path "+name+" could not be read from the acquired objects",
			moduleerrors.WithCause(&fs.PathError{
				Op: "open", Path: name, Err: errors.New("object not found"),
			}))
	}

	return f.MapFS.Open(name)
}

// ReadFile implements fs.ReadFileFS through Open: the embedded MapFS
// answers ReadFile directly, which would bypass this wrapper's
// failures, while the real tree filesystem exposes no ReadFileFS and
// is always read through Open.
func (f unsupportedContentFS) ReadFile(name string) ([]byte, error) {
	file, err := f.Open(name)
	if err != nil {
		return nil, err
	}
	defer file.Close() //nolint:errcheck // read-only probe of an in-memory file

	return io.ReadAll(file)
}

// TestMaterializeTreeSkipsUnsupportedContent proves materialization
// omits regular entries whose content the tree cannot supply — Git
// LFS pointers needing hydration, wherever they sit in the repository
// — instead of failing the whole copy, while genuine acquisition
// failures still fail it: only a kustomization referencing an
// omitted path fails, on the missing copy.
func TestMaterializeTreeSkipsUnsupportedContent(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	tree := baseTree()
	tree[lfsPointerPath] = &fstest.MapFile{
		Data: []byte("version https://git-lfs.github.com/spec/v1\noid sha256:abc\nsize 123\n"),
	}

	memory, root, err := materializeTree(unsupportedContentFS{tree},
		"module/manifests/overlays/development")
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(root).To(Equal("/module/manifests/overlays/development"))

	// Regular content above and below the entry still lands.
	data, err := memory.ReadFile("/module/manifests/base/service.yaml")
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(data).NotTo(BeEmpty())

	// The unsupported content is omitted, not copied.
	_, err = memory.ReadFile("/" + lfsPointerPath)
	g.Expect(err).To(HaveOccurred())

	// A genuine acquisition failure fails the whole copy.
	failing := baseTree()
	failing[objectFailurePath] = &fstest.MapFile{
		Data: []byte("unreachable"),
	}

	_, _, err = materializeTree(unsupportedContentFS{failing},
		"module/manifests/overlays/development")
	g.Expect(err).To(HaveOccurred())
	g.Expect(errors.Is(err, moduleerrors.ErrSourceAcquisition)).To(BeTrue())
}

// TestMaterializeTreeSkipsUnsupportedEntries proves materialization
// omits unsupported entry kinds instead of failing the whole copy:
// an unaccessed symbolic link or submodule gitlink anywhere in an
// acquired tree — repositories ship them outside module content —
// cannot break a render that never opens those paths, while a
// kustomization that does reference one fails on the missing copy.
func TestMaterializeTreeSkipsUnsupportedEntries(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	tree := baseTree()
	tree[".claude/skills/tool"] = &fstest.MapFile{
		Data: []byte("../../tools"),
		Mode: fs.ModeSymlink,
	}
	tree["vendor/submodule"] = &fstest.MapFile{
		Data: []byte("1234567890abcdef1234567890abcdef12345678"),
		Mode: fs.ModeIrregular,
	}

	memory, root, err := materializeTree(acquiredTreeFS{tree},
		"module/manifests/overlays/development")
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(root).To(Equal("/module/manifests/overlays/development"))

	// Regular content above and below the entry still lands.
	data, err := memory.ReadFile("/module/manifests/base/service.yaml")
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(data).NotTo(BeEmpty())

	// The unsupported entries are omitted, not copied.
	_, err = memory.ReadFile("/.claude/skills/tool")
	g.Expect(err).To(HaveOccurred())
	_, err = memory.ReadFile("/vendor/submodule")
	g.Expect(err).To(HaveOccurred())
}

// baseTree builds a tree whose entry kustomization at
// module/manifests/overlays/development references the given
// kustomization content, plus the standard sibling base.
func baseTree() fstest.MapFS {
	return fstest.MapFS{
		"module/manifests/overlays/development/kustomization.yaml": &fstest.MapFile{
			Data: []byte(overlayTreeYAML),
		},
		"module/manifests/base/kustomization.yaml": &fstest.MapFile{
			Data: []byte("apiVersion: kustomize.config.k8s.io/v1beta1\nkind: Kustomization\nresources:\n- service.yaml\n"),
		},
		"module/manifests/base/service.yaml": &fstest.MapFile{
			Data: []byte("apiVersion: v1\nkind: Service\nmetadata:\n  name: module-service\n"),
		},
		"module/manifests/overlays/development/resource.yaml": &fstest.MapFile{
			Data: []byte("apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: module-config\n"),
		},
	}
}

const overlayTreeYAML = `apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
resources:
- ../../base
`
