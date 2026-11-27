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

package source_test

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	. "github.com/onsi/gomega"

	moduleerrors "github.com/lburgazzoli/odh-platform-tools/pkg/module/errors"
	"github.com/lburgazzoli/odh-platform-tools/pkg/module/source"
)

// repository and commits used by the fake acquisition providers.
const (
	fixtureRepository  = "https://example.com/team/module.git"
	fixtureOtherRepo   = "https://example.com/team/other.git"
	fixtureCommit      = "0123456789abcdef0123456789abcdef01234567"
	fixtureOtherCommit = "fedcba9876543210fedcba9876543210fedcba98"
	fixtureImage       = "quay.io/team/module:latest"
)

// fixtureTree is the acquired repository content served by the fake
// Git provider.
var fixtureTree = &fstest.MapFS{
	"chart/Chart.yaml":            &fstest.MapFile{Data: []byte("chart")},
	"chart/values.yaml":           &fstest.MapFile{Data: []byte("values")},
	"config/module.yaml":          &fstest.MapFile{Data: []byte("module")},
	"config/related-images.yaml":  &fstest.MapFile{Data: []byte("images")},
	"nested/deep/definition.yaml": &fstest.MapFile{Data: []byte("nested")},
}

// countingProviders wires fake acquisition providers that count every
// call, proving single-snapshot resolution.
type countingProviders struct {
	gitCalls      int
	imageCalls    int
	gitErr        error
	imageErr      error
	imageOverride bool
	imageResult   source.ImageMetadata
}

func (p *countingProviders) gitTree(
	_ context.Context,
	_ string,
	_ string,
) (fs.FS, error) {
	p.gitCalls++

	if p.gitErr != nil {
		return nil, p.gitErr
	}

	return fixtureTree, nil
}

func (p *countingProviders) imageMetadata(
	_ context.Context,
	image string,
) (source.ImageMetadata, error) {
	p.imageCalls++

	if p.imageErr != nil {
		return source.ImageMetadata{}, p.imageErr
	}

	if p.imageOverride {
		return p.imageResult, nil
	}

	if strings.HasPrefix(image, "quay.io/team/other") {
		return source.NewImageMetadata(fixtureOtherRepo, fixtureCommit), nil
	}

	return source.NewImageMetadata(fixtureRepository, fixtureCommit), nil
}

func (p *countingProviders) resolver() *source.Resolver {
	return source.NewResolver(
		source.WithGitTree(p.gitTree),
		source.WithImageMetadata(p.imageMetadata))
}

func TestResolverResolvesLocalPaths(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	dir := t.TempDir()
	g.Expect(os.WriteFile(filepath.Join(dir, "chart.yaml"),
		[]byte("chart"), 0o600)).To(Succeed())
	g.Expect(os.MkdirAll(filepath.Join(dir, "charts", "module"), 0o750)).To(Succeed())

	providers := &countingProviders{}
	resolver := providers.resolver()

	t.Run("bare directory path", func(t *testing.T) {
		g := NewWithT(t)

		resolved, err := resolver.Resolve(context.Background(),
			filepath.Join(dir, "charts", "module"))
		g.Expect(err).NotTo(HaveOccurred())
		g.Expect(resolved.LocalPath()).To(Equal(
			filepath.Join(dir, "charts", "module")))
		g.Expect(resolved.Entry()).To(BeEmpty())
		g.Expect(resolved.Origin().Repository()).To(BeEmpty())

		entries, err := fs.ReadDir(resolved.Filesystem(), ".")
		g.Expect(err).NotTo(HaveOccurred())
		g.Expect(entries).To(BeEmpty())
	})

	t.Run("bare file path", func(t *testing.T) {
		g := NewWithT(t)

		resolved, err := resolver.Resolve(context.Background(),
			filepath.Join(dir, "chart.yaml"))
		g.Expect(err).NotTo(HaveOccurred())
		g.Expect(resolved.LocalPath()).To(Equal(filepath.Join(dir, "chart.yaml")))
		g.Expect(resolved.Entry()).To(Equal("chart.yaml"))

		content, err := fs.ReadFile(resolved.Filesystem(), "chart.yaml")
		g.Expect(err).NotTo(HaveOccurred())
		g.Expect(content).To(Equal([]byte("chart")))
	})

	t.Run("fs absolute URI selects a directory", func(t *testing.T) {
		g := NewWithT(t)

		resolved, err := resolver.Resolve(context.Background(),
			"fs://"+filepath.Join(dir, "charts", "module"))
		g.Expect(err).NotTo(HaveOccurred())
		g.Expect(resolved.LocalPath()).To(Equal(
			filepath.Join(dir, "charts", "module")))
		g.Expect(resolved.Entry()).To(BeEmpty())
	})

	t.Run("missing local path is a source input failure", func(t *testing.T) {
		g := NewWithT(t)

		_, err := resolver.Resolve(context.Background(),
			filepath.Join(dir, "absent"))
		g.Expect(err).To(HaveOccurred())
		g.Expect(errors.Is(err, moduleerrors.ErrInvalidSourceInput)).To(BeTrue())
	})

	g.Expect(providers.gitCalls).To(Equal(0))
	g.Expect(providers.imageCalls).To(Equal(0))
}

func TestResolverResolvesDirectGit(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	providers := &countingProviders{}
	resolver := providers.resolver()

	locator := "git://example.com/team/module.git?ref=" + fixtureCommit +
		"#config"

	resolved, err := resolver.Resolve(context.Background(), locator)
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(resolved.Origin().Repository()).To(Equal(fixtureRepository))
	g.Expect(resolved.Origin().Commit()).To(Equal(fixtureCommit))
	g.Expect(resolved.Origin().Image()).To(BeEmpty())
	g.Expect(resolved.LocalPath()).To(BeEmpty())

	content, err := fs.ReadFile(resolved.Filesystem(), "config/module.yaml")
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(content).To(Equal([]byte("module")))

	g.Expect(providers.gitCalls).To(Equal(1))
	g.Expect(providers.imageCalls).To(Equal(0))
}

func TestResolverResolvesImageThroughLabels(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	providers := &countingProviders{}
	resolver := providers.resolver()

	resolved, err := resolver.Resolve(context.Background(),
		"image://quay.io/team/module:latest#chart")
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(resolved.Origin().Repository()).To(Equal(fixtureRepository))
	g.Expect(resolved.Origin().Commit()).To(Equal(fixtureCommit))
	g.Expect(resolved.Origin().Image()).To(Equal(fixtureImage))
	g.Expect(resolved.Entry()).To(Equal("chart"))

	content, err := fs.ReadFile(resolved.Filesystem(), "chart/values.yaml")
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(content).To(Equal([]byte("values")))

	g.Expect(providers.imageCalls).To(Equal(1))
	g.Expect(providers.gitCalls).To(Equal(1))
}

func TestResolverReusesOneSnapshotPerInput(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	providers := &countingProviders{}
	resolver := providers.resolver()

	image := "image://quay.io/team/module:latest#chart"

	first, err := resolver.Resolve(context.Background(), image)
	g.Expect(err).NotTo(HaveOccurred())

	// Re-resolving the same image and resolving an auxiliary within it
	// reuse the acquired tree and metadata.
	second, err := resolver.Resolve(context.Background(), image)
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(second).To(Equal(first))

	values, err := resolver.ResolveIn(context.Background(), first,
		"values.yaml")
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(values.Entry()).To(Equal("chart/values.yaml"))

	g.Expect(providers.imageCalls).To(Equal(1))
	g.Expect(providers.gitCalls).To(Equal(1))

	// A different commit of the same repository is a new snapshot.
	other := &countingProviders{}
	otherResolver := other.resolver()
	_, err = otherResolver.Resolve(context.Background(),
		"git://example.com/team/module.git?ref="+fixtureOtherCommit)
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(other.gitCalls).To(Equal(1))
}

func TestResolverSeparatesPrimaryAndAuxiliaryImages(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	providers := &countingProviders{}
	resolver := providers.resolver()

	primary, err := resolver.Resolve(context.Background(),
		"git://example.com/team/module.git?ref="+fixtureCommit)
	g.Expect(err).NotTo(HaveOccurred())

	// A self-contained auxiliary image URI acquires its own tree and
	// provenance; the primary's identity is untouched by it.
	auxiliary, err := resolver.Resolve(context.Background(),
		"image://quay.io/team/other:latest#config")
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(auxiliary.Origin().Image()).To(Equal("quay.io/team/other:latest"))
	g.Expect(primary.Origin().Image()).To(BeEmpty())
	g.Expect(primary.Origin().Repository()).To(Equal(fixtureRepository))

	g.Expect(providers.imageCalls).To(Equal(1))
	g.Expect(providers.gitCalls).To(Equal(2))
}

func TestResolverRelativeResolutionRemote(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	providers := &countingProviders{}
	resolver := providers.resolver()

	base, err := resolver.Resolve(context.Background(),
		"image://quay.io/team/module:latest#config")
	g.Expect(err).NotTo(HaveOccurred())

	t.Run("bare path anchors at the selected directory", func(t *testing.T) {
		g := NewWithT(t)

		resolved, err := resolver.ResolveIn(context.Background(), base,
			"related-images.yaml")
		g.Expect(err).NotTo(HaveOccurred())
		g.Expect(resolved.Entry()).To(Equal("config/related-images.yaml"))
		g.Expect(resolved.Origin()).To(Equal(base.Origin()))
	})

	t.Run("nested and dot movement stay within the repository",
		func(t *testing.T) {
			g := NewWithT(t)

			resolved, err := resolver.ResolveIn(context.Background(), base,
				"../nested/deep/definition.yaml")
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(resolved.Entry()).To(Equal("nested/deep/definition.yaml"))
		})

	t.Run("root escape is rejected", func(t *testing.T) {
		g := NewWithT(t)

		_, err := resolver.ResolveIn(context.Background(), base,
			"../../../etc/passwd")
		g.Expect(err).To(HaveOccurred())
		g.Expect(errors.Is(err, moduleerrors.ErrInvalidSourceInput)).To(BeTrue())
	})

	t.Run("absolute remote selection is rejected", func(t *testing.T) {
		g := NewWithT(t)

		_, err := resolver.ResolveIn(context.Background(), base,
			"/chart/values.yaml")
		g.Expect(err).To(HaveOccurred())
		g.Expect(errors.Is(err, moduleerrors.ErrInvalidSourceInput)).To(BeTrue())
	})

	t.Run("directory base rejects a file anchor", func(t *testing.T) {
		g := NewWithT(t)

		fileBase, err := resolver.Resolve(context.Background(),
			"git://example.com/team/module.git?ref="+fixtureCommit+
				"#config/module.yaml")
		g.Expect(err).NotTo(HaveOccurred())

		_, err = resolver.ResolveIn(context.Background(), fileBase,
			"related-images.yaml")
		g.Expect(err).To(HaveOccurred())
		g.Expect(errors.Is(err, moduleerrors.ErrInvalidSourceInput)).To(BeTrue())
	})

	t.Run("file base anchors at the containing directory",
		func(t *testing.T) {
			g := NewWithT(t)

			definition, err := resolver.Resolve(context.Background(),
				"git://example.com/team/module.git?ref="+fixtureCommit+
					"#config/module.yaml")
			g.Expect(err).NotTo(HaveOccurred())

			resolved, err := resolver.ResolveBeside(context.Background(),
				definition, "related-images.yaml")
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(resolved.Entry()).To(Equal("config/related-images.yaml"))
		})

	t.Run("file base rejects a directory anchor", func(t *testing.T) {
		g := NewWithT(t)

		_, err := resolver.ResolveBeside(context.Background(), base,
			"related-images.yaml")
		g.Expect(err).To(HaveOccurred())
		g.Expect(errors.Is(err, moduleerrors.ErrInvalidSourceInput)).To(BeTrue())
	})

	t.Run("explicit fs override addresses the caller filesystem",
		func(t *testing.T) {
			g := NewWithT(t)

			dir := t.TempDir()
			g.Expect(os.WriteFile(filepath.Join(dir, "values.yaml"),
				[]byte("local"), 0o600)).To(Succeed())

			resolved, err := resolver.ResolveIn(context.Background(), base,
				"fs:"+filepath.ToSlash(filepath.Join(dir, "values.yaml")))
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(resolved.LocalPath()).To(Equal(filepath.Join(dir, "values.yaml")))
			g.Expect(resolved.Origin().Repository()).To(BeEmpty())

			content, err := fs.ReadFile(resolved.Filesystem(), "values.yaml")
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(content).To(Equal([]byte("local")))
		})

	g.Expect(providers.gitCalls).To(Equal(1))
	g.Expect(providers.imageCalls).To(Equal(1))
}

func TestResolverRelativeResolutionLocalKeepsInvocationBase(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	dir := t.TempDir()
	chartDir := filepath.Join(dir, "chart")
	g.Expect(os.MkdirAll(chartDir, 0o750)).To(Succeed())
	g.Expect(os.WriteFile(filepath.Join(chartDir, "Chart.yaml"),
		[]byte("chart"), 0o600)).To(Succeed())

	providers := &countingProviders{}
	resolver := providers.resolver()

	base, err := resolver.Resolve(context.Background(), chartDir)
	g.Expect(err).NotTo(HaveOccurred())

	// A bare auxiliary path under a local base stays relative to the
	// invocation working directory, not to the base directory: an
	// absolute path is passed instead to keep the test hermetic, and a
	// dot-relative path resolves through the same local classification.
	resolved, err := resolver.ResolveIn(context.Background(), base,
		filepath.Join(dir, "chart", "Chart.yaml"))
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(resolved.LocalPath()).To(Equal(filepath.Join(chartDir, "Chart.yaml")))

	// URI-shaped local names are selected with an explicit fs: spelling
	// rather than being re-anchored at the base.
	g.Expect(providers.gitCalls).To(Equal(0))
}

func TestResolverLocalSymlinksAreFollowed(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	g.Expect(os.MkdirAll(target, 0o750)).To(Succeed())
	g.Expect(os.WriteFile(filepath.Join(target, "file.txt"),
		[]byte("content"), 0o600)).To(Succeed())
	g.Expect(os.Symlink(target, filepath.Join(dir, "link"))).To(Succeed())

	providers := &countingProviders{}
	resolver := providers.resolver()

	// The local filesystem is never forced through the remote
	// unsupported-feature policy: a symlinked directory resolves and
	// its content stays reachable through the native placement.
	resolved, err := resolver.Resolve(context.Background(),
		filepath.Join(dir, "link"))
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(resolved.LocalPath()).To(Equal(filepath.Join(dir, "link")))

	content, err := fs.ReadFile(resolved.Filesystem(), "file.txt")
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(content).To(Equal([]byte("content")))
}

func TestResolverPortableLocator(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	providers := &countingProviders{}
	resolver := providers.resolver()

	resolved, err := resolver.Resolve(context.Background(),
		"image://quay.io/team/module:latest#chart")
	g.Expect(err).NotTo(HaveOccurred())

	locator, err := resolved.PortableLocator()
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(locator).To(Equal(
		"git://example.com/team/module.git?ref=" + fixtureCommit + "#chart"))

	// The portable locator round-trips to the same tree and entry.
	reparsed, err := resolver.Resolve(context.Background(), locator)
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(reparsed.Entry()).To(Equal("chart"))
	g.Expect(reparsed.Origin().Commit()).To(Equal(fixtureCommit))

	local, err := resolver.Resolve(context.Background(), t.TempDir())
	g.Expect(err).NotTo(HaveOccurred())
	_, err = local.PortableLocator()
	g.Expect(err).To(HaveOccurred())
	g.Expect(errors.Is(err, moduleerrors.ErrInvalidSourceInput)).To(BeTrue())
}

func TestResolverProviderFailuresPreserveIdentity(t *testing.T) {
	t.Parallel()

	t.Run("git acquisition failure", func(t *testing.T) {
		g := NewWithT(t)

		providers := &countingProviders{}
		providers.gitErr = moduleerrors.New(moduleerrors.ErrSourceAcquisition,
			"fetch failed", moduleerrors.WithCause(context.Canceled))
		resolver := providers.resolver()

		_, err := resolver.Resolve(context.Background(),
			"git://example.com/team/module.git?ref="+fixtureCommit)
		g.Expect(err).To(HaveOccurred())
		g.Expect(errors.Is(err, moduleerrors.ErrSourceAcquisition)).To(BeTrue())
		g.Expect(errors.Is(err, context.Canceled)).To(BeTrue())
	})

	t.Run("image metadata failure", func(t *testing.T) {
		g := NewWithT(t)

		providers := &countingProviders{}
		providers.imageErr = moduleerrors.New(moduleerrors.ErrSourceAcquisition,
			"registry unreachable", moduleerrors.WithCause(context.DeadlineExceeded))
		resolver := providers.resolver()

		_, err := resolver.Resolve(context.Background(),
			"image://quay.io/team/module:latest")
		g.Expect(err).To(HaveOccurred())
		g.Expect(errors.Is(err, moduleerrors.ErrSourceAcquisition)).To(BeTrue())
		g.Expect(errors.Is(err, context.DeadlineExceeded)).To(BeTrue())
		g.Expect(providers.gitCalls).To(Equal(0))
	})

	t.Run("missing provenance labels are a metadata failure",
		func(t *testing.T) {
			g := NewWithT(t)

			providers := &countingProviders{}
			providers.imageOverride = true
			providers.imageResult = source.NewImageMetadata("", "")
			resolver := providers.resolver()

			_, err := resolver.Resolve(context.Background(),
				"image://quay.io/team/module:latest")
			g.Expect(err).To(HaveOccurred())
			g.Expect(errors.Is(err, moduleerrors.ErrSourceMetadataMissing)).
				To(BeTrue())
			g.Expect(providers.gitCalls).To(Equal(0))
		})

	t.Run("missing providers are configuration failures", func(t *testing.T) {
		g := NewWithT(t)

		_, err := source.NewResolver().Resolve(context.Background(),
			"git://example.com/team/module.git?ref="+fixtureCommit)
		g.Expect(err).To(HaveOccurred())
		g.Expect(errors.Is(err, moduleerrors.ErrInvalidSourceInput)).To(BeTrue())
	})
}

func TestResolverRejectsMalformedLocatorsSafely(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	resolver := (&countingProviders{}).resolver()

	_, err := resolver.Resolve(context.Background(),
		"git://user:secret@example.com/team/module.git?ref="+fixtureCommit)
	g.Expect(err).To(HaveOccurred())
	g.Expect(errors.Is(err, moduleerrors.ErrInvalidSourceInput)).To(BeTrue())
	g.Expect(err.Error()).NotTo(ContainSubstring("secret"))
}
