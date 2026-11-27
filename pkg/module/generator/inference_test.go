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

package generator

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"

	. "github.com/onsi/gomega"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	sigsyaml "sigs.k8s.io/yaml"

	toolApi "github.com/lburgazzoli/odh-platform-tools/pkg/module/api/v1alpha1"
	moduleerrors "github.com/lburgazzoli/odh-platform-tools/pkg/module/errors"
	"github.com/lburgazzoli/odh-platform-tools/pkg/module/linter"
	"github.com/lburgazzoli/odh-platform-tools/pkg/module/loader"
	"github.com/lburgazzoli/odh-platform-tools/pkg/module/renderer"
	"github.com/lburgazzoli/odh-platform-tools/pkg/module/source"
)

// The acquired remote fixtures every inference test resolves from.
const (
	inferRepository = "https://example.com/team/module.git"
	inferCommit     = "0123456789abcdef0123456789abcdef01234567"
	inferGitLocator = "git://example.com/team/module.git?ref=" +
		"0123456789abcdef0123456789abcdef01234567"
	inferImageRef = "quay.io/team/module:latest"
	inferImageURI = "image://" + inferImageRef
)

// remoteAcquirer serves fake remote acquisition over fixed trees,
// counting every Git call so snapshot reuse stays observable.
type remoteAcquirer struct {
	tree     fstest.MapFS
	gitCalls int
}

func (a *remoteAcquirer) gitTree(
	context.Context,
	string,
	string,
) (fs.FS, error) {
	a.gitCalls++

	return a.tree, nil
}

func (a *remoteAcquirer) imageMetadata(
	context.Context,
	string,
) (source.ImageMetadata, error) {
	return source.NewImageMetadata(inferRepository, inferCommit), nil
}

func (a *remoteAcquirer) resolver() *source.Resolver {
	return source.NewResolver(
		source.WithGitTree(a.gitTree),
		source.WithImageMetadata(a.imageMetadata))
}

// remoteModuleTree builds an acquired repository snapshot whose
// selected module root carries the backend marker, at the tree root
// or nested under module/.
func remoteModuleTree(marker string, nested bool) fstest.MapFS {
	root := ""
	if nested {
		root = "module/"
	}

	return fstest.MapFS{
		root + marker: &fstest.MapFile{Data: []byte("# marker\n")},
	}
}

// chartModuleTree builds a real, renderable Helm module inside an
// acquired repository snapshot: the CRD and controller Deployment
// come from the chart templates. Every call returns an independent
// tree, so a reload cannot share state with a disposed snapshot.
func chartModuleTree(t *testing.T) fstest.MapFS {
	t.Helper()

	crdYAML, err := sigsyaml.Marshal(moduleCRD(t, "example.com", "FooBar",
		crdVersionSpec{name: "v1alpha1", served: true, storage: true}).Object)
	if err != nil {
		t.Fatalf("marshal CRD: %v", err)
	}

	deploymentYAML, err := sigsyaml.Marshal(controllerDeployment(t, "foo-controller",
		[]containerSpec{{name: "manager", image: "quay.io/example/controller:v1"}},
		nil).Object)
	if err != nil {
		t.Fatalf("marshal deployment: %v", err)
	}

	return fstest.MapFS{
		"module/Chart.yaml":                &fstest.MapFile{Data: []byte("apiVersion: v2\nname: demo\nversion: 0.1.0\n")},
		"module/templates/crd.yaml":        &fstest.MapFile{Data: crdYAML},
		"module/templates/deployment.yaml": &fstest.MapFile{Data: deploymentYAML},
	}
}

// TestInferFromRemoteGitTrees proves inference runs entirely inside
// the acquired tree for both backends, at root and nested entries,
// and authors the canonical exact-commit Git locator of the module
// root as the manifests path.
func TestInferFromRemoteGitTrees(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name   string
		marker string
		format toolApi.Format
		nested bool
	}{
		{name: "helm root", marker: "Chart.yaml", format: toolApi.FormatHelm, nested: false},
		{name: "helm nested", marker: "Chart.yaml", format: toolApi.FormatHelm, nested: true},
		{name: "kustomize root", marker: "kustomization.yaml", format: toolApi.FormatKustomize, nested: false},
		{name: "kustomize nested", marker: "kustomization.yaml", format: toolApi.FormatKustomize, nested: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			g := NewWithT(t)

			acquirer := &remoteAcquirer{tree: remoteModuleTree(tc.marker, tc.nested)}
			resolver := acquirer.resolver()

			locator := inferGitLocator
			entry := ""
			if tc.nested {
				locator += "#module"
				entry = "module"
			}

			base, err := resolver.Resolve(t.Context(), locator)
			g.Expect(err).NotTo(HaveOccurred())

			action, stub := stubFor(t, validModuleResources(t), validModuleResources(t))

			inference, err := action.Infer(t.Context(), Input{
				Source:   base,
				Resolver: resolver,
			})
			g.Expect(err).NotTo(HaveOccurred())

			// Both renders stay inside the acquired tree: no native
			// definition file, no scratch YAML.
			calls := stub.recorded()
			g.Expect(calls).To(HaveLen(2))
			for _, call := range calls {
				g.Expect(call.file).To(BeEmpty())
			}

			// One snapshot serves the whole inference.
			g.Expect(acquirer.gitCalls).To(Equal(1))

			g.Expect(inference.Definition.Name).To(Equal("foobar"))
			g.Expect(inference.Definition.Spec.Manifests.Format).To(Equal(tc.format))

			expected, err := source.GitLocator(inferRepository, inferCommit, entry)
			g.Expect(err).NotTo(HaveOccurred())

			path := ""
			switch tc.format {
			case toolApi.FormatHelm:
				path = inference.Definition.Spec.Manifests.Helm.Path
			case toolApi.FormatKustomize:
				path = inference.Definition.Spec.Manifests.Kustomize.Path
			}
			g.Expect(path).To(Equal(expected))

			document, err := encodeDocument(inference.Document())
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(string(document)).To(ContainSubstring(expected))
		})
	}
}

// TestInferBindsPrimaryImage proves a source reached through an image
// binds its supplied reference to the effective main controller, and
// the selected init container follows whenever its rendered image is
// omitted or shared with the rendered main image, while a distinct
// init image and every unselected container are preserved.
func TestInferBindsPrimaryImage(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name       string
		containers []containerSpec
		inits      []containerSpec
		expectInit string
	}{
		{
			name:       "omitted main and init images follow the binding",
			containers: []containerSpec{{name: "manager", image: ""}},
			inits:      []containerSpec{{name: "setup", image: ""}},
		},
		{
			name:       "init sharing the rendered main image follows the binding",
			containers: []containerSpec{{name: "manager", image: "quay.io/rendered/main:v1"}},
			inits:      []containerSpec{{name: "setup", image: "quay.io/rendered/main:v1"}},
		},
		{
			name:       "distinct init image is preserved",
			containers: []containerSpec{{name: "manager", image: "quay.io/rendered/main:v1"}},
			inits:      []containerSpec{{name: "setup", image: "quay.io/rendered/init:v2"}},
			expectInit: "quay.io/rendered/init:v2",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			g := NewWithT(t)

			acquirer := &remoteAcquirer{tree: remoteModuleTree("Chart.yaml", true)}
			resolver := acquirer.resolver()

			base, err := resolver.Resolve(t.Context(), inferImageURI+"#module")
			g.Expect(err).NotTo(HaveOccurred())

			// An unselected sidecar must survive the binding untouched.
			final := []unstructured.Unstructured{
				moduleCRD(t, "example.com", "FooBar",
					crdVersionSpec{name: "v1alpha1", served: true, storage: true}),
				controllerDeployment(t, "foo-controller",
					append(tc.containers, containerSpec{name: "sidecar", image: "quay.io/example/sidecar:v1"}),
					tc.inits),
			}

			action, _ := stubFor(t, validModuleResources(t), final)

			inference, err := action.Infer(t.Context(), Input{
				Source:        base,
				Resolver:      resolver,
				InitContainer: "setup",
			})
			g.Expect(err).NotTo(HaveOccurred())

			controller := inference.Definition.Spec.Controller.Deployment

			// The supplied image reference binds the main container.
			g.Expect(controller.Container.Name).To(Equal("manager"))
			g.Expect(controller.Container.Image).To(Equal(inferImageRef))

			// The selected init follows the binding unless it rendered
			// a distinct image; a following init image is omitted.
			g.Expect(controller.InitContainer).NotTo(BeNil())
			g.Expect(controller.InitContainer.Name).To(Equal("setup"))
			g.Expect(controller.InitContainer.Image).To(Equal(tc.expectInit))

			// Unselected containers keep their rendered images.
			g.Expect(inference.Resources).To(Equal(final))

			// The wire document carries the supplied reference and the
			// portable Git locator, never the image acquisition form.
			document, err := encodeDocument(inference.Document())
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(string(document)).To(ContainSubstring(inferImageRef))
			g.Expect(string(document)).NotTo(ContainSubstring(inferImageURI))

			expected, err := source.GitLocator(inferRepository, inferCommit, "module")
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(inference.Definition.Spec.Manifests.Helm.Path).To(Equal(expected))
		})
	}
}

// TestInferReturnsFindingsWithoutPublishing proves error findings are
// data on the inference — not a failure — and inference writes
// nothing anywhere: it requires no destination and leaves the working
// directory untouched.
func TestInferReturnsFindingsWithoutPublishing(t *testing.T) {
	work := t.TempDir()
	t.Chdir(work)

	g := NewWithT(t)

	acquirer := &remoteAcquirer{tree: remoteModuleTree("kustomization.yaml", true)}
	resolver := acquirer.resolver()

	base, err := resolver.Resolve(t.Context(), inferGitLocator+"#module")
	g.Expect(err).NotTo(HaveOccurred())

	stub := newRenderStub(t, validModuleResources(t), validModuleResources(t))

	action := NewAction(stub.Render, func(
		toolApi.PlatformModuleDefinition,
		[]unstructured.Unstructured,
	) ([]linter.Diagnostic, error) {
		return []linter.Diagnostic{{
			ID: "FINDING", Severity: linter.SeverityError, Message: "defect",
		}}, nil
	})

	inference, err := action.Infer(t.Context(), Input{
		Source:   base,
		Resolver: resolver,
	})
	g.Expect(err).NotTo(HaveOccurred(), "error findings must not fail the inference")
	g.Expect(inference.Diagnostics).To(HaveLen(1))
	g.Expect(inference.Diagnostics[0].ID).To(Equal("FINDING"))

	entries, err := os.ReadDir(work)
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(entries).To(BeEmpty(), "inference must not write anything")
}

// TestInferFailures proves inference failures keep their categories
// and public messages: a bad bundle without an explicit name carries
// the explicit-name hint, an explicit name drops it, a native render
// failure names the remote source, and a Git source without a primary
// image keeps the legacy empty-image rejection.
func TestInferFailures(t *testing.T) {
	t.Parallel()

	resolveBase := func(t *testing.T) (source.Resolved, *source.Resolver) {
		t.Helper()

		acquirer := &remoteAcquirer{tree: remoteModuleTree("kustomization.yaml", true)}
		resolver := acquirer.resolver()

		base, err := resolver.Resolve(t.Context(), inferGitLocator+"#module")
		if err != nil {
			t.Fatalf("resolve base: %v", err)
		}

		return base, resolver
	}

	t.Run("bad bundle suggests an explicit name", func(t *testing.T) {
		t.Parallel()

		g := NewWithT(t)

		base, resolver := resolveBase(t)
		empty := []unstructured.Unstructured{}

		action, _ := stubFor(t, empty, empty)

		_, err := action.Infer(t.Context(), Input{Source: base, Resolver: resolver})

		g.Expect(err).To(HaveOccurred())
		g.Expect(errors.Is(err, moduleerrors.ErrInvalidDefinition)).To(BeTrue())
		g.Expect(err.Error()).To(ContainSubstring("explicit name"))
	})

	t.Run("bad bundle with explicit name carries no hint", func(t *testing.T) {
		t.Parallel()

		g := NewWithT(t)

		base, resolver := resolveBase(t)
		empty := []unstructured.Unstructured{}

		action, _ := stubFor(t, empty, empty)

		_, err := action.Infer(t.Context(), Input{
			Source:   base,
			Resolver: resolver,
			Name:     "demo",
		})

		g.Expect(err).To(HaveOccurred())
		g.Expect(errors.Is(err, moduleerrors.ErrInvalidDefinition)).To(BeTrue())
		g.Expect(err.Error()).NotTo(ContainSubstring("explicit name"))
	})

	t.Run("render failure names the remote source", func(t *testing.T) {
		t.Parallel()

		g := NewWithT(t)

		base, resolver := resolveBase(t)

		// A native renderer failure, not a public module error: the
		// raw cause must be sanitized into a stage-and-source message.
		stub := &renderStub{fail: errors.New("render boom quotes chart content")}

		action := NewAction(stub.Render, passValidation)

		_, err := action.Infer(t.Context(), Input{Source: base, Resolver: resolver})

		g.Expect(err).To(HaveOccurred())
		g.Expect(errors.Is(err, moduleerrors.ErrGenerateRender)).To(BeTrue())
		g.Expect(err.Error()).To(ContainSubstring(inferGitLocator))
		g.Expect(err.Error()).NotTo(ContainSubstring("chart content"),
			"the raw renderer text must not leak")
	})

	t.Run("git source keeps the legacy empty-image rejection", func(t *testing.T) {
		t.Parallel()

		g := NewWithT(t)

		base, resolver := resolveBase(t)

		final := []unstructured.Unstructured{
			moduleCRD(t, "example.com", "FooBar",
				crdVersionSpec{name: "v1alpha1", served: true, storage: true}),
			controllerDeployment(t, "foo-controller",
				[]containerSpec{{name: "manager", image: ""}}, nil),
		}

		action, _ := stubFor(t, validModuleResources(t), final)

		_, err := action.Infer(t.Context(), Input{Source: base, Resolver: resolver})

		g.Expect(err).To(HaveOccurred())
		g.Expect(errors.Is(err, moduleerrors.ErrInvalidDefinition)).To(BeTrue())
	})
}

// TestRunKeepsLocalReadFailures proves bare local values and related
// images files keep their legacy read-failure categories and messages
// now that source resolution replaces the direct OS read.
func TestRunKeepsLocalReadFailures(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name     string
		options  Options
		category error
		message  string
	}{
		{
			name: "missing values file",
			options: Options{
				SourceDir:  newHelmSource(t),
				ValuesFile: filepath.Join(t.TempDir(), "missing-values.yaml"),
			},
			category: moduleerrors.ErrInvalidDefinition,
			message:  "read Helm values file",
		},
		{
			name: "missing related images file",
			options: Options{
				SourceDir:         newKustomizeSource(t),
				RelatedImagesFile: filepath.Join(t.TempDir(), "missing-images.yaml"),
			},
			category: moduleerrors.ErrImageSource,
			message:  "read related images file",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			g := NewWithT(t)

			action, stub := stubFor(t, validModuleResources(t), validModuleResources(t))

			_, err := action.Run(context.Background(), tc.options)

			g.Expect(err).To(HaveOccurred())
			g.Expect(errors.Is(err, tc.category)).To(BeTrue())
			g.Expect(err.Error()).To(ContainSubstring(tc.message))
			g.Expect(stub.recorded()).To(BeEmpty(), "no render may run")
		})
	}
}

// TestInferRemoteDocumentReloadsAfterTreeDisposal proves the whole
// remote loop with the real renderer: inference renders inside the
// acquired tree, the generated document carries only the canonical
// exact-commit Git locator, and — after the original tree and
// resolver are gone — a fresh resolver reloads and re-renders the
// published document through its wire locator alone.
func TestInferRemoteDocumentReloadsAfterTreeDisposal(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	acquirer := &remoteAcquirer{tree: chartModuleTree(t)}
	resolver := acquirer.resolver()

	base, err := resolver.Resolve(t.Context(), inferGitLocator+"#module")
	g.Expect(err).NotTo(HaveOccurred())

	// The real renderer and the default pass validation: no stubs.
	action := NewAction(renderer.Render, passValidation)

	inference, err := action.Infer(t.Context(), Input{
		Source:   base,
		Resolver: resolver,
	})
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(inference.Definition.Name).To(Equal("foobar"))
	g.Expect(inference.Definition.Spec.Controller.Deployment.Container.Image).
		To(Equal("quay.io/example/controller:v1"))

	document, err := encodeDocument(inference.Document())
	g.Expect(err).NotTo(HaveOccurred())

	// The wire document carries the portable locator, never the
	// in-memory tree or a local path.
	expected, err := source.GitLocator(inferRepository, inferCommit, "module")
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(string(document)).To(ContainSubstring(expected))

	// Publish, dispose the original tree and resolver, and reload
	// through a fresh resolver over an independent snapshot: the
	// consumer resolves the document's wire locator as its source
	// base, exactly as a validator or deployer would.
	path := filepath.Join(t.TempDir(), "module.yaml")
	g.Expect(os.WriteFile(path, document, 0o600)).To(Succeed())

	acquirer = nil
	resolver = nil

	loaded, err := loader.LoadFromPath(t.Context(), path)
	g.Expect(err).NotTo(HaveOccurred())

	fresh := &remoteAcquirer{tree: chartModuleTree(t)}
	freshResolver := fresh.resolver()

	wireBase, err := freshResolver.Resolve(t.Context(), expected)
	g.Expect(err).NotTo(HaveOccurred())

	resources, err := renderer.Render(t.Context(), loaded, "",
		renderer.WithSourceBase(wireBase),
		renderer.WithSourceResolver(freshResolver))
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(fresh.gitCalls).To(Equal(1),
		"the reload must acquire the tree once through the wire locator")

	found := false
	for _, resource := range resources {
		if resource.GetKind() == "Deployment" && resource.GetName() == "foo-controller" {
			found = true
		}
	}
	g.Expect(found).To(BeTrue(), "the reloaded module must render its controller")
}
