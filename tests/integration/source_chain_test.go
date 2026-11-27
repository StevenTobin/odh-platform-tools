//go:build integration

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

// Source-mode chain scenarios across command boundaries. The
// image-first workflow acquires a registry image's Git provenance,
// generates the portable definition, and a second command lints the
// saved document from another working directory through its exact
// Git commit; the kustomize backend tolerates unaccessed unsupported
// entries in the acquired tree; source-mode deploy applies the bound
// images and the current related-image environment; broken Git
// provenance fails before any cluster contact; and local paths with
// literal %, #, ?, and colon bytes keep their operating-system
// meaning through the real binary.
package integration

import (
	"context"
	"io"
	"log"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp/capability"
	"github.com/go-git/go-git/v5/plumbing/transport"
	"github.com/go-git/go-git/v5/plumbing/transport/client"
	"github.com/go-git/go-git/v5/plumbing/transport/server"
	"github.com/go-git/go-git/v5/storage"
	"github.com/go-git/go-git/v5/storage/memory"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/random"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	. "github.com/onsi/gomega"

	"github.com/lburgazzoli/gomega-matchers/pkg/matchers/jq"
	generatecli "github.com/lburgazzoli/odh-platform-tools/cmd/module/generate"
	lintcli "github.com/lburgazzoli/odh-platform-tools/cmd/module/lint"
	toolApi "github.com/lburgazzoli/odh-platform-tools/pkg/module/api/v1alpha1"
	"github.com/lburgazzoli/odh-platform-tools/pkg/module/deployer"
	"github.com/lburgazzoli/odh-platform-tools/pkg/module/generator"
	"github.com/lburgazzoli/odh-platform-tools/pkg/module/linter"
	"github.com/lburgazzoli/odh-platform-tools/pkg/module/source"
	"github.com/lburgazzoli/odh-platform-tools/pkg/module/source/git"
)

// Source-chain fixture endpoints and identities. The Git URLs are
// intercepted by go-git's in-memory server transport, never resolved
// publicly; the registry is a loopback in-memory OCI registry whose
// anonymous reads the production metadata provider performs
// unchanged.
const (
	sourceChainChartURL     = "https://git.example.com/modules/source-chain-chart.git"
	sourceChainKustomizeURL = "https://git.example.com/modules/source-chain-kustomize.git"
	sourceChainRepository   = "org/source-chain"
	sourceChainTag          = "stable"
)

// sourceChainWhen is the fixed committer time of every source-chain
// fixture commit.
var sourceChainWhen = time.Date(2026, time.March, 2, 9, 0, 0, 0, time.UTC)

// sourceChainDeploymentTemplateYAML renders the controller Deployment
// with one init container and a manager main container: source-mode
// inference binds the module source's primary image to the manager
// container and keeps the authored init image.
const sourceChainDeploymentTemplateYAML = `apiVersion: apps/v1
kind: Deployment
metadata:
  name: sourcechain-controller
  namespace: {{ .Release.Namespace }}
spec:
  replicas: {{ .Values.replicas }}
  selector:
    matchLabels:
      app: sourcechain
  template:
    metadata:
      labels:
        app: sourcechain
    spec:
      initContainers:
      - name: sourcechain-setup
        image: quay.io/example/sourcechain-setup:v1
      containers:
      - name: manager
        image: quay.io/example/sourcechain-controller:v1
`

// sourceChainRelatedImagesYAML declares one related image inside the
// module source tree: source-mode deploy resolves its current value
// from the acquired tree and injects it as the controller's
// related-image environment variable.
const sourceChainRelatedImagesYAML = `relatedImages:
- name: RELATED_IMAGE_ALPHA
  value: quay.io/example/alpha:v3
`

// writeSourceChainChart materializes the root-level Helm module
// source: the chart sits at the repository root — the acceptance's
// root-level chart — with its related-images file beside it.
func writeSourceChainChart(t *testing.T, dir string) {
	t.Helper()

	writeGenerateChart(t, dir,
		sourceChainDeploymentTemplateYAML,
		validateSourceCRDYAML,
		nil)

	writeModuleFile(t, dir, "related-images.yaml", sourceChainRelatedImagesYAML)
}

// writeSourceChainRepository builds an in-memory Git repository whose
// tree mirrors one directory's regular files plus one symlink entry
// per mapped root path, serves it over go-git's own transport
// machinery as the https protocol for the rest of the test, and
// returns the single commit's hash.
func writeSourceChainRepository(
	t *testing.T,
	url string,
	dir string,
	symlinks map[string]string,
) string {
	t.Helper()

	g := NewWithT(t)

	storer := memory.NewStorage()

	root := sourceChainTree(t, storer, dir, symlinks)

	commit := &object.Commit{
		Author: object.Signature{
			Name:  "Source Chain",
			Email: "source@example.com",
			When:  sourceChainWhen,
		},
		Committer: object.Signature{
			Name:  "Source Chain",
			Email: "source@example.com",
			When:  sourceChainWhen,
		},
		Message:  "source chain fixture",
		TreeHash: root,
	}

	hash := sourceChainObject(t, storer, plumbing.CommitObject, commit.Encode)

	// The served repository advertises the fixture commit as its tip.
	g.Expect(storer.SetReference(
		plumbing.NewHashReference("refs/heads/main", hash))).To(Succeed())
	g.Expect(storer.SetReference(
		plumbing.NewSymbolicReference(plumbing.HEAD, "refs/heads/main"))).To(Succeed())

	endpoint, err := transport.NewEndpoint(url)
	g.Expect(err).NotTo(HaveOccurred())

	served := server.NewClient(server.MapLoader{
		endpoint.String(): storer,
	})

	original := client.Protocols["https"]
	client.InstallProtocol("https", sourceChainExactSHA{inner: served})

	t.Cleanup(func() {
		client.InstallProtocol("https", original)
	})

	return hash.String()
}

// sourceChainTree stores dir's regular files as Git blobs and trees
// in git-canonical entry order, plus one symlink blob per mapped
// root path.
func sourceChainTree(
	t *testing.T,
	storer storage.Storer,
	dir string,
	symlinks map[string]string,
) plumbing.Hash {
	t.Helper()

	g := NewWithT(t)

	items, err := os.ReadDir(dir)
	g.Expect(err).NotTo(HaveOccurred())

	tree := object.Tree{}

	for _, item := range items {
		name := item.Name()
		path := filepath.Join(dir, name)

		if item.IsDir() {
			child := sourceChainTree(t, storer, path, nil)
			tree.Entries = append(tree.Entries, object.TreeEntry{
				Name: name, Mode: filemode.Dir, Hash: child,
			})

			continue
		}

		data, err := os.ReadFile(path)
		g.Expect(err).NotTo(HaveOccurred())

		tree.Entries = append(tree.Entries, object.TreeEntry{
			Name: name, Mode: filemode.Regular, Hash: sourceChainBlob(t, storer, data),
		})
	}

	for name, target := range symlinks {
		tree.Entries = append(tree.Entries, object.TreeEntry{
			Name: name, Mode: filemode.Symlink, Hash: sourceChainBlob(t, storer, []byte(target)),
		})
	}

	sort.Sort(object.TreeEntrySorter(tree.Entries))

	return sourceChainObject(t, storer, plumbing.TreeObject, tree.Encode)
}

// sourceChainBlob stores one blob.
func sourceChainBlob(t *testing.T, storer storage.Storer, data []byte) plumbing.Hash {
	t.Helper()

	g := NewWithT(t)

	obj := &plumbing.MemoryObject{}
	obj.SetType(plumbing.BlobObject)
	_, err := obj.Write(data)
	g.Expect(err).NotTo(HaveOccurred())

	hash, err := storer.SetEncodedObject(obj)
	g.Expect(err).NotTo(HaveOccurred())

	return hash
}

// sourceChainObject encodes and stores one Git object.
func sourceChainObject(
	t *testing.T,
	storer storage.Storer,
	objectType plumbing.ObjectType,
	encode func(plumbing.EncodedObject) error,
) plumbing.Hash {
	t.Helper()

	g := NewWithT(t)

	obj := &plumbing.MemoryObject{}
	obj.SetType(objectType)
	g.Expect(encode(obj)).To(Succeed())

	hash, err := storer.SetEncodedObject(obj)
	g.Expect(err).NotTo(HaveOccurred())

	return hash
}

// sourceChainExactSHA wraps go-git's in-memory server transport so
// its upload-pack advertisement declares exact-SHA fetch support the
// way real HTTPS servers that honor commit-qualified fetches do;
// stock go-git servers do not advertise it.
type sourceChainExactSHA struct {
	inner transport.Transport
}

// NewUploadPackSession implements transport.Transport.
func (t sourceChainExactSHA) NewUploadPackSession(
	endpoint *transport.Endpoint,
	auth transport.AuthMethod,
) (transport.UploadPackSession, error) {
	session, err := t.inner.NewUploadPackSession(endpoint, auth)
	if err != nil {
		return nil, err
	}

	return sourceChainExactSHASession{inner: session}, nil
}

// NewReceivePackSession implements transport.Transport.
func (t sourceChainExactSHA) NewReceivePackSession(
	endpoint *transport.Endpoint,
	auth transport.AuthMethod,
) (transport.ReceivePackSession, error) {
	return t.inner.NewReceivePackSession(endpoint, auth)
}

// sourceChainExactSHASession augments advertised capabilities.
type sourceChainExactSHASession struct {
	inner transport.UploadPackSession
}

// AdvertisedReferences implements transport.Session.
func (s sourceChainExactSHASession) AdvertisedReferences() (*packp.AdvRefs, error) {
	return s.advertise(s.inner.AdvertisedReferences())
}

// AdvertisedReferencesContext implements transport.Session.
func (s sourceChainExactSHASession) AdvertisedReferencesContext(
	ctx context.Context,
) (*packp.AdvRefs, error) {
	return s.advertise(s.inner.AdvertisedReferencesContext(ctx))
}

// advertise sets the exact-SHA capability on one advertisement.
func (s sourceChainExactSHASession) advertise(
	refs *packp.AdvRefs,
	err error,
) (*packp.AdvRefs, error) {
	if err != nil {
		return nil, err
	}

	if refs != nil && refs.Capabilities != nil {
		_ = refs.Capabilities.Set(capability.AllowTipSHA1InWant)
	}

	return refs, nil
}

// UploadPack implements transport.UploadPackSession.
func (s sourceChainExactSHASession) UploadPack(
	ctx context.Context,
	req *packp.UploadPackRequest,
) (*packp.UploadPackResponse, error) {
	return s.inner.UploadPack(ctx, req)
}

// Close implements transport.Session.
func (s sourceChainExactSHASession) Close() error {
	return s.inner.Close()
}

// sourceChainRegistry serves an in-memory OCI registry over loopback
// HTTP.
type sourceChainRegistry struct {
	server *httptest.Server
}

// newSourceChainRegistry starts a fresh registry for one test.
func newSourceChainRegistry(t *testing.T) *sourceChainRegistry {
	t.Helper()

	server := httptest.NewServer(registry.New(registry.Logger(log.New(io.Discard, "", 0))))
	t.Cleanup(server.Close)

	return &sourceChainRegistry{server: server}
}

// host returns the registry host, including its port.
func (r *sourceChainRegistry) host() string {
	return strings.TrimPrefix(r.server.URL, "http://")
}

// push writes one runnable image carrying the Konflux Git label pair
// of the given repository and commit, and returns its tag and digest
// references.
func (r *sourceChainRegistry) push(
	t *testing.T,
	repository string,
	commit string,
) (string, string) {
	t.Helper()

	g := NewWithT(t)

	img, err := random.Image(512, 1)
	g.Expect(err).NotTo(HaveOccurred())

	config, err := img.ConfigFile()
	g.Expect(err).NotTo(HaveOccurred())
	config.Config.Labels = map[string]string{
		"git.url":    repository,
		"git.commit": commit,
	}

	img, err = mutate.ConfigFile(img, config)
	g.Expect(err).NotTo(HaveOccurred())

	ref, err := name.ParseReference(r.host() + "/" + sourceChainRepository + ":" + sourceChainTag)
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(remote.Write(ref, img)).To(Succeed())

	digest, err := img.Digest()
	g.Expect(err).NotTo(HaveOccurred())

	return r.host() + "/" + sourceChainRepository + ":" + sourceChainTag,
		r.host() + "/" + sourceChainRepository + "@" + digest.String()
}

// TestSourceChainImageFirstGenerateAndLint proves the image-first
// workflow across command boundaries: generate acquires the registry
// image's Konflux Git provenance, infers the module from that exact
// commit, and publishes the portable definition; a second command
// lints the saved document from an unrelated working directory,
// re-acquiring the Git tree through the definition's canonical
// locator. The original image reference — tag or digest — survives
// into the document without substitution.
func TestSourceChainImageFirstGenerateAndLint(t *testing.T) {
	chartDir := t.TempDir()
	writeSourceChainChart(t, chartDir)

	commit := writeSourceChainRepository(t, sourceChainChartURL, chartDir, nil)

	reg := newSourceChainRegistry(t)

	t.Run("tag reference survives", func(t *testing.T) {
		tag, _ := reg.push(t, sourceChainChartURL, commit)
		sourceChainGenerateAndLint(t, "image://"+tag, tag, commit)
	})

	t.Run("digest reference survives", func(t *testing.T) {
		_, digest := reg.push(t, sourceChainChartURL, commit)
		sourceChainGenerateAndLint(t, "image://"+digest, digest, commit)
	})
}

// sourceChainGenerateAndLint runs the image-first workflow for one
// image locator: generate infers the module from the labeled Git
// commit and publishes the portable definition to a file, and lint —
// from another working directory — reloads the saved document and
// re-acquires its Git manifest locator, all under the swapped
// transport.
func sourceChainGenerateAndLint(t *testing.T, locator string, image string, commit string) {
	t.Helper()

	g := NewWithT(t)

	output := filepath.Join(t.TempDir(), "module.yaml")

	_, err := generatecli.Action(t.Context(), generator.Options{
		Source:        locator,
		Name:          "sourcechain",
		InitContainer: "sourcechain-setup",
		Output:        output,
		Timeout:       time.Minute,
	})
	g.Expect(err).NotTo(HaveOccurred())

	definition := loadGeneratedDocument(t, output)

	// The portable document authors the exact-commit Git locator and
	// binds the original image reference — tag or digest — to the
	// main container, keeping the authored init image.
	manifests := definition.Spec.Manifests
	g.Expect(manifests.Format).To(Equal(toolApi.FormatHelm))
	g.Expect(manifests.Helm.Path).To(SatisfyAll(
		ContainSubstring("source-chain-chart.git"),
		ContainSubstring("ref="+commit),
	))

	deployment := definition.Spec.Controller.Deployment
	g.Expect(deployment.Container.Image).To(Equal(image))
	g.Expect(deployment.InitContainer).NotTo(BeNil())
	g.Expect(deployment.InitContainer.Name).To(Equal("sourcechain-setup"))
	g.Expect(deployment.InitContainer.Image).To(Equal("quay.io/example/sourcechain-setup:v1"))

	// Lint runs from an unrelated working directory: the saved
	// document's Git locator is self-contained.
	t.Chdir(t.TempDir())

	result, err := lintcli.Action(t.Context(), linter.Options{
		DefinitionFile: output,
		Timeout:        time.Minute,
	})
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(result.Diagnostics).To(BeEmpty())
}

// TestSourceChainLegacyConfigLintsSelfContainedLocator proves the
// legacy local config path of lint renders a saved portable document
// — one whose manifest path is the exact-commit Git locator — from an
// unrelated working directory: the definition file keeps its local
// semantics only for ordinary paths, while a self-contained locator
// acquires through the invocation's resolver.
func TestSourceChainLegacyConfigLintsSelfContainedLocator(t *testing.T) {
	chartDir := t.TempDir()
	writeSourceChainChart(t, chartDir)

	commit := writeSourceChainRepository(t, sourceChainChartURL, chartDir, nil)

	g := NewWithT(t)

	output := filepath.Join(t.TempDir(), "module.yaml")

	_, err := generatecli.Action(t.Context(), generator.Options{
		Source:        "git://" + strings.TrimPrefix(sourceChainChartURL, "https://") + "?ref=" + commit,
		Name:          "sourcechain",
		InitContainer: "sourcechain-setup",
		Output:        output,
		Timeout:       time.Minute,
	})
	g.Expect(err).NotTo(HaveOccurred())

	// The legacy path runs from an unrelated working directory: the
	// plain local config flag, no fs:// or other URI spelling.
	t.Chdir(t.TempDir())

	result, err := lintcli.Action(t.Context(), linter.Options{
		DefinitionFile: output,
		Timeout:        time.Minute,
	})
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(result.Diagnostics).To(BeEmpty())
}

// TestSourceChainKustomizeRendersUnaccessedSymlinks proves a direct
// commit-qualified Git source renders through the kustomize backend
// even when the acquired tree carries an unsupported entry — here a
// root-level symbolic link — the render never opens: materialization
// omits such entries instead of failing the whole tree copy.
func TestSourceChainKustomizeRendersUnaccessedSymlinks(t *testing.T) {
	g := NewWithT(t)

	dir := t.TempDir()
	writeGenerateKustomizeSource(t, dir)

	commit := writeSourceChainRepository(t, sourceChainKustomizeURL, dir,
		map[string]string{".claude": "../../shared/skills"})

	locator := "git://" +
		strings.TrimPrefix(sourceChainKustomizeURL, "https://") +
		"?ref=" + commit

	output := filepath.Join(t.TempDir(), "module.yaml")

	_, err := generatecli.Action(t.Context(), generator.Options{
		Source:  locator,
		Output:  output,
		Timeout: time.Minute,
	})
	g.Expect(err).NotTo(HaveOccurred())

	definition := loadGeneratedDocument(t, output)
	g.Expect(definition.Spec.Manifests.Format).To(Equal(toolApi.FormatKustomize))
	g.Expect(definition.Spec.Manifests.Kustomize.Path).To(
		ContainSubstring("ref=" + commit))
}

// TestSourceChainDeployAppliesBoundImagesAndEnv proves source-mode
// deployment through the production composition: the module source is
// prepared once — acquisition, inference, render — and the deployer
// applies the bound main image, the authored init image, the platform
// environment, and the related-image value resolved from inside the
// acquired tree.
func TestSourceChainDeployAppliesBoundImagesAndEnv(t *testing.T) {
	chartDir := t.TempDir()
	writeSourceChainChart(t, chartDir)

	commit := writeSourceChainRepository(t, sourceChainChartURL, chartDir, nil)

	reg := newSourceChainRegistry(t)
	tag, _ := reg.push(t, sourceChainChartURL, commit)

	g := NewWithT(t)

	harness := newDeployHarness(t)

	output := filepath.Join(t.TempDir(), "module.yaml")
	imagesFile := filepath.Join(chartDir, "related-images.yaml")
	_, err := generatecli.Action(t.Context(), generator.Options{
		Source: "image://" + tag, Name: "sourcechain", InitContainer: "sourcechain-setup",
		RelatedImagesFile: "related-images.yaml", Output: output, Timeout: time.Minute,
	})
	g.Expect(err).NotTo(HaveOccurred())

	_, err = harness.deploy(t.Context(), deployer.Options{
		DefinitionFile: output, RelatedImagesFile: imagesFile,
		PlatformVersion: "2.19.0", Namespace: "run-namespace", Timeout: time.Minute,
		SourceResolver: source.NewResolver(source.WithGitTree(git.TreeFunc())),
	})
	g.Expect(err).NotTo(HaveOccurred())

	// NOTE: the prepared payload renders during preparation with the
	// invocation's deploy namespace, so chart objects templated with
	// {{ .Release.Namespace }} land in the deploy namespace exactly
	// like the local config path's render.
	controller := harness.stored(t, runDeploymentGVK, "run-namespace", "sourcechain-controller")
	g.Expect(controller.Object).To(SatisfyAll(
		// The source's primary image is bound to the manager
		// container; the authored init image stays.
		jq.Match(`.spec.template.spec.containers[0].name == "manager"`),
		jq.Match(`.spec.template.spec.containers[0].image == "`+tag+`"`),
		jq.Match(`.spec.template.spec.initContainers[0].name == "sourcechain-setup"`),
		jq.Match(`.spec.template.spec.initContainers[0].image == "quay.io/example/sourcechain-setup:v1"`),
		// The related-image value resolves from inside the acquired
		// tree, and the platform environment lands with it.
		jq.Match(`.spec.template.spec.containers[0].env // [] | `+
			`map(select(.name == "RELATED_IMAGE_ALPHA"))[0].value == "quay.io/example/alpha:v3"`),
		jq.Match(`.spec.template.spec.containers[0].env // [] | `+
			`map(.name) | index("ODH_MODULE_OPERATOR_PLATFORM_TYPE") != null`),
	))

	platform := harness.stored(t, runConfigMapGVK, "run-namespace", "odh-sourcechain-config")
	g.Expect(platform.Object).To(jq.Match(`.data.platformVersion == "2.19.0"`))
}

// TestCLISourceLocalSpecialCharacters proves literal %, #, ?, and
// colon bytes in the positional source, the values file, the --values
// map, and the generated definition's file name keep their
// operating-system meaning through the real binary: bare local paths
// are never URL-parsed or unescaped, and the old positional chain
// lints its own output through the special-character authored path.
func TestCLISourceLocalSpecialCharacters(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	base := t.TempDir()

	source := "char%t#na?me:x"
	valuesFile := "val%ues#fil?e:x.yaml"
	generated := "gen%era#ted?.yaml:x"

	writeModuleFile(t, filepath.Join(base, source), "Chart.yaml", plainChartYAML)
	writeModuleFile(t, filepath.Join(base, source), "values.yaml", chartValuesYAML)
	writeModuleFile(t, filepath.Join(base, source), "templates/deployment.yaml",
		helmDeploymentTemplateYAML)
	writeModuleFile(t, filepath.Join(base, source), "templates/crd.yaml", moduleCRDYAML)
	writeModuleFile(t, base, valuesFile, "message: special-values\n")

	_, stderr, code := runGenerate(t, base,
		source,
		"--values-file", valuesFile,
		"--values", "special%key=1",
		"--output", generated)
	g.Expect(code).To(Equal(0), stderr)

	definition := loadGeneratedDocument(t, filepath.Join(base, generated))
	g.Expect(definition.Spec.Manifests.Helm.Path).To(Equal(source))
	g.Expect(definition.Spec.Manifests.Helm.Values).To(SatisfyAll(
		HaveKey("message"),
		HaveKey("special%key"),
	))

	// The saved definition lints clean through its special-character
	// authored manifest path and file name.
	g.Expect(runGenerateLint(t, base, generated)).To(Equal(0))
}
