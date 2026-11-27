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
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"testing/fstest"

	. "github.com/onsi/gomega"

	toolApi "github.com/lburgazzoli/odh-platform-tools/pkg/module/api/v1alpha1"
	moduleerrors "github.com/lburgazzoli/odh-platform-tools/pkg/module/errors"
	"github.com/lburgazzoli/odh-platform-tools/pkg/module/loader"
	"github.com/lburgazzoli/odh-platform-tools/pkg/module/source"
)

// fixtureRepository and fixtureCommit identify the acquired remote
// tree every fixture in this file renders from.
const (
	fixtureRepository = "https://example.com/team/module.git"
	fixtureCommit     = "0123456789abcdef0123456789abcdef01234567"
	fixtureLocator    = "git://example.com/team/module.git?ref=" +
		"0123456789abcdef0123456789abcdef01234567"
)

// helmTreeFixture is the standard Helm module tree as one acquired
// repository snapshot, vendored subchart included.
func helmTreeFixture(t *testing.T) fstest.MapFS {
	t.Helper()

	archive := buildArchive(t, map[string]string{
		"vendored/Chart.yaml":         helmVendoredChartYAML,
		"vendored/templates/svc.yaml": helmVendoredTemplateYAML,
	})

	return fstest.MapFS{
		"module/definition.yaml":                    &fstest.MapFile{Data: []byte(helmDefinitionYAML)},
		"module/manifests/chart/Chart.yaml":         &fstest.MapFile{Data: []byte(helmChartYAML)},
		"module/manifests/chart/values.yaml":        &fstest.MapFile{Data: []byte(helmValuesYAML)},
		"module/manifests/chart/values.schema.json": &fstest.MapFile{Data: []byte(helmValuesSchemaJSON)},
		"module/manifests/chart/templates/deployment.yaml": &fstest.MapFile{
			Data: []byte(helmTemplateYAML),
		},
		"module/manifests/chart/charts/vendored-1.2.3.tgz": &fstest.MapFile{Data: archive},
	}
}

// kustomizeTreeFixture is the standard Kustomize module tree as one
// acquired repository snapshot: the overlay references a sibling
// base above its own directory, exactly as local modules do.
func kustomizeTreeFixture(t *testing.T) fstest.MapFS {
	t.Helper()

	return fstest.MapFS{
		"module/definition.yaml": &fstest.MapFile{Data: []byte(kustomizeDefinitionYAML)},
		"module/manifests/overlays/development/kustomization.yaml": &fstest.MapFile{
			Data: []byte(overlayKustomizationYAML),
		},
		"module/manifests/overlays/development/deployment.yaml": &fstest.MapFile{
			Data: []byte(deploymentResourceYAML),
		},
		"module/manifests/overlays/development/rolebinding.yaml": &fstest.MapFile{
			Data: []byte(roleBindingResourceYAML),
		},
		"module/manifests/overlays/development/crd.yaml": &fstest.MapFile{
			Data: []byte(clusterScopedResourceYAML),
		},
		"module/manifests/overlays/development/patch.yaml": &fstest.MapFile{
			Data: []byte(patchYAML),
		},
		"module/manifests/overlays/development/params.env": &fstest.MapFile{
			Data: []byte(paramsEnv),
		},
		"module/manifests/base/kustomization.yaml": &fstest.MapFile{
			Data: []byte(baseKustomizationYAML),
		},
		"module/manifests/base/service.yaml": &fstest.MapFile{
			Data: []byte(serviceResourceYAML),
		},
	}
}

// treeResolver serves counting fake acquisition over a fixed tree:
// remote fixtures render without any network or subprocess access.
type treeResolver struct {
	tree     fstest.MapFS
	gitCalls int
}

func (r *treeResolver) gitTree(
	_ context.Context,
	_ string,
	_ string,
) (fs.FS, error) {
	r.gitCalls++

	return r.tree, nil
}

func (r *treeResolver) resolver() *source.Resolver {
	return source.NewResolver(source.WithGitTree(r.gitTree))
}

// acquireDefinition resolves and loads the module definition from an
// acquired tree through the fake resolver.
func acquireDefinition(
	t *testing.T,
	g *GomegaWithT,
	acquirer *treeResolver,
) (source.Resolved, toolApi.PlatformModuleDefinition) {
	t.Helper()

	base, err := acquirer.resolver().Resolve(t.Context(),
		fixtureLocator+"#module/definition.yaml")
	g.Expect(err).NotTo(HaveOccurred())

	definition, err := loader.LoadResolved(t.Context(), base)
	g.Expect(err).NotTo(HaveOccurred())

	return base, definition
}

// TestRenderHelmFromAcquiredTreeMatchesLocal proves a Helm module
// read from an acquired tree renders, entirely in memory, the same
// payload as the identical module on disk — chart, values, schema,
// and vendored subchart included.
func TestRenderHelmFromAcquiredTreeMatchesLocal(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	acquirer := &treeResolver{tree: helmTreeFixture(t)}
	base, definition := acquireDefinition(t, g, acquirer)

	resources, err := Render(t.Context(), definition, "",
		WithSourceBase(base),
		WithSourceResolver(acquirer.resolver()))
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(findResource(t, resources, "Deployment",
		"synthetic-controller")).NotTo(BeZero())
	g.Expect(findResource(t, resources, "Service",
		"synthetic-service")).NotTo(BeZero())

	// The identical module on disk renders the same payload.
	root := t.TempDir()
	writeHelmChartFixture(t, root)

	local, err := Render(t.Context(), definition, filepath.Join(root, "definition.yaml"))
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(resources).To(Equal(local))
}

// TestRenderKustomizeFromAcquiredTreeMatchesLocal proves a Kustomize
// module read from an acquired tree renders the same payload as on
// disk, with the overlay's sibling base above the entry still
// reachable under RootOnly restrictions.
func TestRenderKustomizeFromAcquiredTreeMatchesLocal(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	acquirer := &treeResolver{tree: kustomizeTreeFixture(t)}
	base, definition := acquireDefinition(t, g, acquirer)

	resources, err := Render(t.Context(), definition, "",
		WithSourceBase(base),
		WithSourceResolver(acquirer.resolver()))
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(findResource(t, resources, "Deployment",
		"module-controller")).NotTo(BeZero())
	g.Expect(findResource(t, resources, "Service",
		"module-service")).NotTo(BeZero())

	root := t.TempDir()
	writeKustomizeFixture(t, root)

	local, err := Render(t.Context(), definition, filepath.Join(root, "definition.yaml"))
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(resources).To(Equal(local))
}

// TestRenderLocalBaseKeepsOSResults proves a local resolved base
// preserves the local-path entrypoint's semantics: the definition's
// native placement anchors the authored manifest path, and the
// rendered payload is unchanged.
func TestRenderLocalBaseKeepsOSResults(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	root := t.TempDir()
	writeHelmChartFixture(t, root)

	acquirer := &treeResolver{tree: helmTreeFixture(t)}
	base, err := acquirer.resolver().Resolve(t.Context(),
		filepath.Join(root, "definition.yaml"))
	g.Expect(err).NotTo(HaveOccurred())

	definition, err := loader.LoadResolved(t.Context(), base)
	g.Expect(err).NotTo(HaveOccurred())

	resources, err := Render(t.Context(), definition, "",
		WithSourceBase(base),
		WithSourceResolver(acquirer.resolver()))
	g.Expect(err).NotTo(HaveOccurred())

	local, err := Render(t.Context(), definition, filepath.Join(root, "definition.yaml"))
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(resources).To(Equal(local))
	g.Expect(acquirer.gitCalls).To(Equal(0))
}

// TestRenderSelfContainedLocatorAcquires proves an authored
// self-contained git locator selects its own source through the
// resolver instead of resolving inside the definition's tree.
func TestRenderSelfContainedLocatorAcquires(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	tree := helmTreeFixture(t)
	// The definition lives in one repository; its chart path points
	// at a self-contained locator for the same tree's chart, spelled
	// as an acquisition of a distinct repository identity.
	remote := fstest.MapFS{}
	for path, file := range tree {
		remote[path] = file
	}
	remote["module/definition.yaml"] = &fstest.MapFile{Data: []byte(
		`apiVersion: config.opendatahub.io/v1alpha1
kind: PlatformModuleDefinition
metadata:
  name: synthetic
spec:
  instance:
    type:
      group: components.platform.opendatahub.io
      version: v1alpha1
      kind: SyntheticModule
  manifests:
    format: helm
    helm:
      path: ` + fixtureLocator + `#module/manifests/chart
  controller:
    deployment:
      name: synthetic-controller
      container:
        image: quay.io/example/controller:v1
`)}

	acquirer := &treeResolver{tree: remote}
	base, definition := acquireDefinition(t, g, acquirer)

	resources, err := Render(t.Context(), definition, "",
		WithSourceBase(base),
		WithSourceResolver(acquirer.resolver()))
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(findResource(t, resources, "Deployment",
		"synthetic-controller")).NotTo(BeZero())

	// The definition tree and the chart acquisition are two snapshots.
	g.Expect(acquirer.gitCalls).To(Equal(2))
}

// TestRenderLegacyDefinitionFileAcquiresSelfContainedLocator proves
// a definition rendered without a source base — the legacy local
// config path of lint and deploy — still acquires an authored
// self-contained manifest locator through the resolver instead of
// treating it as a local path, and fails closed without providers:
// a portable remote-generated document renders from any local
// definition file.
func TestRenderLegacyDefinitionFileAcquiresSelfContainedLocator(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	tree := helmTreeFixture(t)

	// The definition authors a self-contained git locator for its
	// chart, the way a remote-generated portable document does.
	remote := fstest.MapFS{}
	for path, file := range tree {
		remote[path] = file
	}
	remote["module/definition.yaml"] = &fstest.MapFile{Data: []byte(
		`apiVersion: config.opendatahub.io/v1alpha1
kind: PlatformModuleDefinition
metadata:
  name: synthetic
spec:
  instance:
    type:
      group: components.platform.opendatahub.io
      version: v1alpha1
      kind: SyntheticModule
  manifests:
    format: helm
    helm:
      path: ` + fixtureLocator + `#module/manifests/chart
  controller:
    deployment:
      name: synthetic-controller
      container:
        image: quay.io/example/controller:v1
`)}

	acquirer := &treeResolver{tree: remote}
	_, definition := acquireDefinition(t, g, acquirer)

	// No source base and no definition file semantics apply: the
	// self-contained locator acquires its own tree.
	resources, err := Render(t.Context(), definition, "definition.yaml",
		WithSourceResolver(acquirer.resolver()))
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(findResource(t, resources, "Deployment",
		"synthetic-controller")).NotTo(BeZero())

	// The same render without providers fails closed instead of
	// falling back to any disk path.
	_, err = Render(t.Context(), definition, "definition.yaml")
	g.Expect(err).To(HaveOccurred())
	g.Expect(errors.Is(err, moduleerrors.ErrInvalidSourceInput)).To(BeTrue())
}

// TestRenderFSLocatorUsesLocalTree proves an authored fs locator
// addresses the caller's filesystem and renders through the local
// load policy.
func TestRenderFSLocatorUsesLocalTree(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	root := t.TempDir()
	writeHelmChartFixture(t, root)

	chartRoot := filepath.ToSlash(filepath.Join(root, "manifests", "chart"))
	tree := fstest.MapFS{
		"module/definition.yaml": &fstest.MapFile{Data: []byte(
			`apiVersion: config.opendatahub.io/v1alpha1
kind: PlatformModuleDefinition
metadata:
  name: synthetic
spec:
  instance:
    type:
      group: components.platform.opendatahub.io
      version: v1alpha1
      kind: SyntheticModule
  manifests:
    format: helm
    helm:
      path: fs:` + chartRoot + `
  controller:
    deployment:
      name: synthetic-controller
      container:
        image: quay.io/example/controller:v1
`)},
	}

	acquirer := &treeResolver{tree: tree}
	base, definition := acquireDefinition(t, g, acquirer)

	resources, err := Render(t.Context(), definition, "",
		WithSourceBase(base),
		WithSourceResolver(acquirer.resolver()))
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(findResource(t, resources, "Deployment",
		"synthetic-controller")).NotTo(BeZero())
	g.Expect(acquirer.gitCalls).To(Equal(1))
}

// TestRenderRemoteBaseRejectsAbsoluteManifestPath proves an authored
// absolute path cannot escape the acquired tree's anchoring rules.
func TestRenderRemoteBaseRejectsAbsoluteManifestPath(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	tree := helmTreeFixture(t)
	tree["module/definition.yaml"] = &fstest.MapFile{Data: []byte(
		`apiVersion: config.opendatahub.io/v1alpha1
kind: PlatformModuleDefinition
metadata:
  name: synthetic
spec:
  instance:
    type:
      group: components.platform.opendatahub.io
      version: v1alpha1
      kind: SyntheticModule
  manifests:
    format: helm
    helm:
      path: /manifests/chart
  controller:
    deployment:
      name: synthetic-controller
      container:
        image: quay.io/example/controller:v1
`)}

	acquirer := &treeResolver{tree: tree}
	base, definition := acquireDefinition(t, g, acquirer)

	_, err := Render(t.Context(), definition, "",
		WithSourceBase(base),
		WithSourceResolver(acquirer.resolver()))
	g.Expect(err).To(HaveOccurred())
	g.Expect(errors.Is(err, moduleerrors.ErrInvalidSourceInput)).To(BeTrue())
}

// TestRenderWithoutResolverFailsClosed proves a remote manifest
// locator without acquisition providers fails closed instead of
// falling back to any disk path.
func TestRenderWithoutResolverFailsClosed(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	acquirer := &treeResolver{tree: helmTreeFixture(t)}
	base, definition := acquireDefinition(t, g, acquirer)

	// An in-tree path needs no providers: a provider-less resolver
	// stands in and rendering still succeeds.
	resources, err := Render(t.Context(), definition, "", WithSourceBase(base))
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(resources).NotTo(BeEmpty())

	// A self-contained remote locator without providers fails closed.
	remote := helmTreeFixture(t)
	remote["module/definition.yaml"] = &fstest.MapFile{Data: []byte(
		`apiVersion: config.opendatahub.io/v1alpha1
kind: PlatformModuleDefinition
metadata:
  name: synthetic
spec:
  instance:
    type:
      group: components.platform.opendatahub.io
      version: v1alpha1
      kind: SyntheticModule
  manifests:
    format: helm
    helm:
      path: ` + fixtureLocator + `#module/manifests/chart
  controller:
    deployment:
      name: synthetic-controller
      container:
        image: quay.io/example/controller:v1
`)}

	failed := &treeResolver{tree: remote}
	failedBase, failedDefinition := acquireDefinition(t, g, failed)

	_, err = Render(t.Context(), failedDefinition, "", WithSourceBase(failedBase))
	g.Expect(err).To(HaveOccurred())
	g.Expect(errors.Is(err, moduleerrors.ErrInvalidSourceInput)).To(BeTrue())
}

// TestRenderSourceBasePropagatesCancellation proves cancellation is
// observed before any rendering starts.
func TestRenderSourceBasePropagatesCancellation(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	acquirer := &treeResolver{tree: helmTreeFixture(t)}
	base, definition := acquireDefinition(t, g, acquirer)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	_, err := Render(ctx, definition, "",
		WithSourceBase(base),
		WithSourceResolver(acquirer.resolver()))
	g.Expect(err).To(HaveOccurred())
	g.Expect(errors.Is(err, context.Canceled)).To(BeTrue())
}

// TestRenderKustomizeFromTreeRootEntry proves a definition at the
// tree root anchors an omitted manifest path at the root itself,
// exercising the root entry of the in-memory materialization.
func TestRenderKustomizeFromTreeRootEntry(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	tree := fstest.MapFS{
		"definition.yaml": &fstest.MapFile{
			Data: []byte(kustomizeCoLocatedDefinitionYAML),
		},
		"kustomization.yaml": &fstest.MapFile{
			Data: []byte("apiVersion: kustomize.config.k8s.io/v1beta1\nkind: Kustomization\nresources:\n- service.yaml\n"),
		},
		"service.yaml": &fstest.MapFile{
			Data: []byte(serviceResourceYAML),
		},
	}

	acquirer := &treeResolver{tree: tree}
	base, err := acquirer.resolver().Resolve(t.Context(), fixtureLocator+"#definition.yaml")
	g.Expect(err).NotTo(HaveOccurred())

	definition, err := loader.LoadResolved(t.Context(), base)
	g.Expect(err).NotTo(HaveOccurred())

	resources, err := Render(t.Context(), definition, "",
		WithSourceBase(base),
		WithSourceResolver(acquirer.resolver()))
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(findResource(t, resources, "Service", "module-service")).NotTo(BeZero())
}

// TestRenderFromDirectoryShapedBase proves a directory-shaped remote
// base — the module root a source-first command resolves — anchors an
// omitted manifest path at the selected directory itself, at the
// tree root and at a nested entry alike.
func TestRenderFromDirectoryShapedBase(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name  string
		entry string
		root  string
	}{
		{name: "tree root", entry: "", root: ""},
		{name: "nested module root", entry: "module", root: "module/"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			g := NewWithT(t)

			tree := fstest.MapFS{
				tc.root + "definition.yaml": &fstest.MapFile{
					Data: []byte(kustomizeCoLocatedDefinitionYAML),
				},
				tc.root + "kustomization.yaml": &fstest.MapFile{
					Data: []byte("apiVersion: kustomize.config.k8s.io/v1beta1\nkind: Kustomization\nresources:\n- service.yaml\n"),
				},
				tc.root + "service.yaml": &fstest.MapFile{
					Data: []byte(serviceResourceYAML),
				},
			}

			acquirer := &treeResolver{tree: tree}

			// The definition loads through its file-shaped placement,
			// the way every authored definition is read.
			locator := fixtureLocator + "#" + tc.root + "definition.yaml"
			fileBase, err := acquirer.resolver().Resolve(t.Context(), locator)
			g.Expect(err).NotTo(HaveOccurred())

			definition, err := loader.LoadResolved(t.Context(), fileBase)
			g.Expect(err).NotTo(HaveOccurred())

			// The render anchors at the directory-shaped module root.
			dirLocator := fixtureLocator
			if tc.entry != "" {
				dirLocator += "#" + tc.entry
			}

			dirBase, err := acquirer.resolver().Resolve(t.Context(), dirLocator)
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(baseIsDirectory(dirBase)).To(BeTrue(),
				"a directory-shaped base must be recognized")

			resources, err := Render(t.Context(), definition, "",
				WithSourceBase(dirBase),
				WithSourceResolver(acquirer.resolver()))
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(findResource(t, resources, "Service", "module-service")).NotTo(BeZero())
		})
	}
}

const nestedHTTPKustomization = `resources:
- %s/service.yaml
`

const nestedHTTPResource = `apiVersion: v1
kind: Service
metadata:
  name: from-http
`

func TestKustomizeUsesNativeLoaderForNestedHTTPResource(t *testing.T) {
	t.Parallel()
	g := NewWithT(t)
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		_, _ = writer.Write([]byte(nestedHTTPResource))
	}))
	t.Cleanup(server.Close)

	tree := kustomizeTreeFixture(t)
	acquirer := &treeResolver{tree: tree}
	base, definition := acquireDefinition(t, g, acquirer)
	overlay := "module/manifests/overlays/development/kustomization.yaml"
	tree[overlay] = &fstest.MapFile{Data: []byte(fmt.Sprintf(nestedHTTPKustomization, server.URL))}

	resources, err := Render(t.Context(), definition, "", WithSourceBase(base))
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(findResource(t, resources, "Service", "from-http")).NotTo(BeZero())
}
