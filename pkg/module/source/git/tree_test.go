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

package git

import (
	"context"
	"errors"
	"io/fs"
	"sort"
	"testing"
	"time"

	gogit "github.com/go-git/go-git/v5"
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
	. "github.com/onsi/gomega"

	moduleerrors "github.com/lburgazzoli/odh-platform-tools/pkg/module/errors"
	"github.com/lburgazzoli/odh-platform-tools/pkg/module/source"
)

// Fixture identities and content. The fixture repository carries a
// parent commit with a clean tree and a HEAD commit whose tree adds
// an unsupported-entries directory, so every acquisition and
// filesystem behaviour is exercised with real go-git objects.
const (
	fixtureRepositoryURL = "https://git.example.com/modules/example.git"

	fixtureReadmeV1     = "example module readme\n"
	fixtureReadmeV2     = "example module readme, second revision\n"
	fixtureDefinition   = "apiVersion: platform.opendatahub.io/v1alpha1\n"
	fixtureChartYaml    = "apiVersion: v2\nname: example\n"
	fixtureRunScript    = "#!/bin/sh\nexec echo run\n"
	fixtureGuide        = "guide\n"
	fixtureLinkTarget   = "module"
	fixtureLFSPointer   = "version https://git-lfs.github.com/spec/v1\noid sha256:8b1a\nsize 1234\n"
	fixtureMissingSHA   = "0000000000000000000000000000000000000001"
	fixtureSubmoduleSHA = "1234567890abcdef1234567890abcdef12345678"
)

// fixtureWhen is the fixed committer time of every fixture commit.
var fixtureWhen = time.Date(2026, time.January, 15, 10, 0, 0, 0, time.UTC)

// fixtureRepository is an in-memory Git repository served over
// go-git's own transport machinery during tests.
type fixtureRepository struct {
	storer storage.Storer
	parent string
	head   string
}

// newFixtureRepository builds the fixture repository with real
// go-git blobs, trees, and commits in memory storage.
func newFixtureRepository(t *testing.T) fixtureRepository {
	t.Helper()

	g := NewWithT(t)

	storer := memory.NewStorage()

	readme := fixtureBlob(t, storer, fixtureReadmeV1)
	definition := fixtureBlob(t, storer, fixtureDefinition)
	chartYaml := fixtureBlob(t, storer, fixtureChartYaml)
	runScript := fixtureBlob(t, storer, fixtureRunScript)
	guide := fixtureBlob(t, storer, fixtureGuide)

	docs := fixtureTree(t, storer,
		fixtureEntry("guide.md", filemode.Regular, guide))
	scripts := fixtureTree(t, storer,
		fixtureEntry("run.sh", filemode.Executable, runScript))
	chart := fixtureTree(t, storer,
		fixtureEntry("Chart.yaml", filemode.Regular, chartYaml),
		fixtureEntry("scripts", filemode.Dir, scripts))
	module := fixtureTree(t, storer,
		fixtureEntry("chart", filemode.Dir, chart),
		fixtureEntry("definition.yaml", filemode.Regular, definition),
		fixtureEntry("docs", filemode.Dir, docs))
	cleanRoot := fixtureTree(t, storer,
		fixtureEntry("README.md", filemode.Regular, readme),
		fixtureEntry("module", filemode.Dir, module))

	parent := fixtureCommit(t, storer, cleanRoot)

	readmeV2 := fixtureBlob(t, storer, fixtureReadmeV2)
	link := fixtureBlob(t, storer, fixtureLinkTarget)
	pointer := fixtureBlob(t, storer, fixtureLFSPointer)

	unsupported := fixtureTree(t, storer,
		fixtureEntry("dep", filemode.Submodule, plumbing.NewHash(fixtureSubmoduleSHA)),
		fixtureEntry("link", filemode.Symlink, link),
		fixtureEntry("pointer.bin", filemode.Regular, pointer))
	mixedRoot := fixtureTree(t, storer,
		fixtureEntry("README.md", filemode.Regular, readmeV2),
		fixtureEntry("module", filemode.Dir, module),
		fixtureEntry("unsupported", filemode.Dir, unsupported))

	head := fixtureCommit(t, storer, mixedRoot, parent)

	g.Expect(storer.SetReference(
		plumbing.NewHashReference("refs/heads/main", head))).To(Succeed())
	g.Expect(storer.SetReference(
		plumbing.NewSymbolicReference(plumbing.HEAD, "refs/heads/main"))).To(Succeed())

	return fixtureRepository{
		storer: storer,
		parent: parent.String(),
		head:   head.String(),
	}
}

// fixtureBlob writes one blob.
func fixtureBlob(t *testing.T, storer storage.Storer, content string) plumbing.Hash {
	t.Helper()

	g := NewWithT(t)

	obj := &plumbing.MemoryObject{}
	obj.SetType(plumbing.BlobObject)
	_, err := obj.Write([]byte(content))
	g.Expect(err).NotTo(HaveOccurred())

	hash, err := storer.SetEncodedObject(obj)
	g.Expect(err).NotTo(HaveOccurred())

	return hash
}

// fixtureEntry builds one tree entry.
func fixtureEntry(name string, mode filemode.FileMode, hash plumbing.Hash) object.TreeEntry {
	return object.TreeEntry{Name: name, Mode: mode, Hash: hash}
}

// fixtureTree writes one tree with git-canonical entry ordering.
func fixtureTree(
	t *testing.T,
	storer storage.Storer,
	entries ...object.TreeEntry,
) plumbing.Hash {
	t.Helper()

	sort.Sort(object.TreeEntrySorter(entries))

	tree := &object.Tree{Entries: entries}

	return writeFixtureObject(t, storer, plumbing.TreeObject, tree.Encode)
}

// fixtureCommit writes one commit.
func fixtureCommit(
	t *testing.T,
	storer storage.Storer,
	tree plumbing.Hash,
	parents ...plumbing.Hash,
) plumbing.Hash {
	t.Helper()

	commit := &object.Commit{
		Author: object.Signature{
			Name:  "Fixture Author",
			Email: "author@example.com",
			When:  fixtureWhen,
		},
		Committer: object.Signature{
			Name:  "Fixture Committer",
			Email: "committer@example.com",
			When:  fixtureWhen,
		},
		Message:      "fixture commit",
		TreeHash:     tree,
		ParentHashes: parents,
	}

	return writeFixtureObject(t, storer, plumbing.CommitObject, commit.Encode)
}

// writeFixtureObject encodes and stores one object.
func writeFixtureObject(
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

// withHTTPSTransport swaps the global https client transport for the
// duration of one test and restores it afterwards. Tests using it
// must not run in parallel.
func withHTTPSTransport(t *testing.T, replacement transport.Transport) {
	t.Helper()

	original := client.Protocols["https"]
	client.InstallProtocol("https", replacement)

	t.Cleanup(func() {
		client.InstallProtocol("https", original)
	})
}

// serveFixture installs go-git's in-memory server transport for the
// fixture repository as the https protocol. exactSHA advertises
// allow-tip-sha1-in-want the way real HTTPS servers that support
// exact-commit fetches do; stock go-git servers do not advertise it.
func serveFixture(t *testing.T, storer storage.Storer, exactSHA bool) {
	t.Helper()

	g := NewWithT(t)

	endpoint, err := transport.NewEndpoint(fixtureRepositoryURL)
	g.Expect(err).NotTo(HaveOccurred())

	served := server.NewClient(server.MapLoader{
		endpoint.String(): storer,
	})

	if exactSHA {
		served = exactSHATransport{inner: served}
	}

	withHTTPSTransport(t, served)
}

// exactSHATransport wraps a transport so its upload-pack
// advertisement declares exact-SHA fetch support.
type exactSHATransport struct {
	inner transport.Transport
}

// NewUploadPackSession implements transport.Transport.
func (t exactSHATransport) NewUploadPackSession(
	endpoint *transport.Endpoint,
	auth transport.AuthMethod,
) (transport.UploadPackSession, error) {
	session, err := t.inner.NewUploadPackSession(endpoint, auth)
	if err != nil {
		return nil, err
	}

	return exactSHASession{inner: session}, nil
}

// NewReceivePackSession implements transport.Transport.
func (t exactSHATransport) NewReceivePackSession(
	endpoint *transport.Endpoint,
	auth transport.AuthMethod,
) (transport.ReceivePackSession, error) {
	return t.inner.NewReceivePackSession(endpoint, auth)
}

// exactSHASession augments advertised capabilities.
type exactSHASession struct {
	inner transport.UploadPackSession
}

// AdvertisedReferences implements transport.Session.
func (s exactSHASession) AdvertisedReferences() (*packp.AdvRefs, error) {
	refs, err := s.inner.AdvertisedReferences()

	return augmentExactSHA(refs, err)
}

// AdvertisedReferencesContext implements transport.Session.
func (s exactSHASession) AdvertisedReferencesContext(
	ctx context.Context,
) (*packp.AdvRefs, error) {
	refs, err := s.inner.AdvertisedReferencesContext(ctx)

	return augmentExactSHA(refs, err)
}

// UploadPack implements transport.UploadPackSession.
func (s exactSHASession) UploadPack(
	ctx context.Context,
	req *packp.UploadPackRequest,
) (*packp.UploadPackResponse, error) {
	return s.inner.UploadPack(ctx, req)
}

// Close implements transport.Session.
func (s exactSHASession) Close() error {
	return s.inner.Close()
}

// augmentExactSHA adds the exact-SHA fetch capability to an
// advertisement.
func augmentExactSHA(refs *packp.AdvRefs, err error) (*packp.AdvRefs, error) {
	if err != nil {
		return nil, err
	}

	if refs != nil && refs.Capabilities != nil {
		_ = refs.Capabilities.Set(capability.AllowTipSHA1InWant)
	}

	return refs, nil
}

// authRequiredTransport simulates a private repository.
type authRequiredTransport struct{}

// NewUploadPackSession implements transport.Transport.
func (authRequiredTransport) NewUploadPackSession(
	*transport.Endpoint,
	transport.AuthMethod,
) (transport.UploadPackSession, error) {
	return authRequiredSession{}, nil
}

// NewReceivePackSession implements transport.Transport.
func (authRequiredTransport) NewReceivePackSession(
	*transport.Endpoint,
	transport.AuthMethod,
) (transport.ReceivePackSession, error) {
	return nil, transport.ErrAuthenticationRequired
}

// authRequiredSession rejects every request as requiring
// authentication.
type authRequiredSession struct{}

// AdvertisedReferences implements transport.Session.
func (authRequiredSession) AdvertisedReferences() (*packp.AdvRefs, error) {
	return nil, transport.ErrAuthenticationRequired
}

// AdvertisedReferencesContext implements transport.Session.
func (authRequiredSession) AdvertisedReferencesContext(
	context.Context,
) (*packp.AdvRefs, error) {
	return nil, transport.ErrAuthenticationRequired
}

// UploadPack implements transport.UploadPackSession.
func (authRequiredSession) UploadPack(
	context.Context,
	*packp.UploadPackRequest,
) (*packp.UploadPackResponse, error) {
	return nil, transport.ErrAuthenticationRequired
}

// Close implements transport.Session.
func (authRequiredSession) Close() error {
	return nil
}

// blockingTransport simulates a slow server that never answers
// before the caller's context ends.
type blockingTransport struct{}

// NewUploadPackSession implements transport.Transport.
func (blockingTransport) NewUploadPackSession(
	*transport.Endpoint,
	transport.AuthMethod,
) (transport.UploadPackSession, error) {
	return blockingSession{}, nil
}

// NewReceivePackSession implements transport.Transport.
func (blockingTransport) NewReceivePackSession(
	*transport.Endpoint,
	transport.AuthMethod,
) (transport.ReceivePackSession, error) {
	return nil, errors.New("receive-pack is not available")
}

// blockingSession waits for the caller's context before answering.
type blockingSession struct{}

// AdvertisedReferences implements transport.Session.
func (blockingSession) AdvertisedReferences() (*packp.AdvRefs, error) {
	return nil, errors.New("blocking session requires a context")
}

// AdvertisedReferencesContext implements transport.Session.
func (blockingSession) AdvertisedReferencesContext(
	ctx context.Context,
) (*packp.AdvRefs, error) {
	<-ctx.Done()

	return nil, ctx.Err()
}

// UploadPack implements transport.UploadPackSession.
func (blockingSession) UploadPack(
	context.Context,
	*packp.UploadPackRequest,
) (*packp.UploadPackResponse, error) {
	return nil, errors.New("blocking session never advertises references")
}

// Close implements transport.Session.
func (blockingSession) Close() error {
	return nil
}

// noopFetcher is an injected seam that fetches nothing and reports
// success, standing in for a server that answers without providing
// the requested commit.
type noopFetcher struct{}

// Fetch implements Fetcher.
func (noopFetcher) Fetch(context.Context, *gogit.Repository, string, string) error {
	return nil
}

// failingFetcher is an injected seam that fails with a fixed error.
type failingFetcher struct {
	failure error
}

// Fetch implements Fetcher.
func (f failingFetcher) Fetch(
	context.Context,
	*gogit.Repository,
	string,
	string,
) error {
	return f.failure
}

// TestTreeFuncSatisfiesTheSourceContract proves the adapter is
// usable as the pkg/module/source acquisition contract: the
// acquirer's Tree method value converts to source.GitTreeFunc.
func TestTreeFuncSatisfiesTheSourceContract(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	tree := source.GitTreeFunc(NewAcquirer().Tree)
	g.Expect(tree).NotTo(BeNil())
}

// TestTreeAcquiresExactNonHeadCommit proves the exact requested
// commit is acquired — a parent commit that is not any branch head —
// with no fallback to HEAD, a branch, or a tag.
func TestTreeAcquiresExactNonHeadCommit(t *testing.T) {
	g := NewWithT(t)

	fixture := newFixtureRepository(t)
	serveFixture(t, fixture.storer, true)

	tree := TreeFunc()

	filesystem, err := tree(context.Background(), fixtureRepositoryURL, fixture.parent)
	g.Expect(err).NotTo(HaveOccurred())

	content, err := fs.ReadFile(filesystem, "README.md")
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(string(content)).To(Equal(fixtureReadmeV1),
		"the parent commit's content must be served, not the branch head's")

	// The acquired view also composes into the source resolution model.
	resolved, err := source.NewResolved(
		filesystem,
		"module",
		source.NewOrigin(fixtureRepositoryURL,
			source.WithRepository(fixtureRepositoryURL),
			source.WithCommit(fixture.parent)),
	)
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(resolved.Entry()).To(Equal("module"))
}

// TestTreeServesHeadCommitTree proves the default flow against the
// branch head commit as well, exercising a fetch with a parent in
// the object graph.
func TestTreeServesHeadCommitTree(t *testing.T) {
	g := NewWithT(t)

	fixture := newFixtureRepository(t)
	serveFixture(t, fixture.storer, true)

	acquirer := NewAcquirer()

	filesystem, err := acquirer.Tree(context.Background(), fixtureRepositoryURL, fixture.head)
	g.Expect(err).NotTo(HaveOccurred())

	content, err := fs.ReadFile(filesystem, "README.md")
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(string(content)).To(Equal(fixtureReadmeV2))
}

// TestTreeRejectsInvalidSourceInputs proves repository and commit
// inputs are validated through the source contract before any
// retrieval, keeping credential-bearing locations out of fetches
// and diagnostics.
func TestTreeRejectsInvalidSourceInputs(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		repository string
		commit     string
	}{
		{name: "short commit", repository: fixtureRepositoryURL, commit: "abcdef"},
		{
			name:       "ref name instead of commit",
			repository: fixtureRepositoryURL,
			commit:     "main",
		},
		{
			name:       "credentialed repository",
			repository: "https://user:secret@git.example.com/modules/example.git",
			commit:     fixtureMissingSHA,
		},
		{
			name:       "non https repository",
			repository: "http://git.example.com/modules/example.git",
			commit:     fixtureMissingSHA,
		},
		{
			name:       "ssh repository",
			repository: "ssh://git.example.com/modules/example.git",
			commit:     fixtureMissingSHA,
		},
		{name: "blank repository", repository: "", commit: fixtureMissingSHA},
	}

	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			g := NewWithT(t)

			filesystem, err := NewAcquirer().Tree(
				context.Background(), test.repository, test.commit)
			g.Expect(err).To(HaveOccurred())
			g.Expect(errors.Is(err, moduleerrors.ErrInvalidSourceInput)).To(BeTrue())
			g.Expect(filesystem).To(BeNil())
			g.Expect(err.Error()).NotTo(ContainSubstring("secret"))
		})
	}
}

// TestTreeClassifiesExactSHAUnsupportedAsAcquisitionFailure proves
// the capability failure path: a server that does not advertise
// exact-SHA fetch support fails acquisition with a support-boundary
// diagnostic and never falls back to a branch, tag, or HEAD.
func TestTreeClassifiesExactSHAUnsupportedAsAcquisitionFailure(t *testing.T) {
	g := NewWithT(t)

	fixture := newFixtureRepository(t)
	serveFixture(t, fixture.storer, false)

	filesystem, err := NewAcquirer().Tree(
		context.Background(), fixtureRepositoryURL, fixture.head)
	g.Expect(err).To(HaveOccurred())
	g.Expect(filesystem).To(BeNil())
	g.Expect(errors.Is(err, moduleerrors.ErrSourceAcquisition)).To(BeTrue())
	g.Expect(errors.Is(err, gogit.ErrExactSHA1NotSupported)).To(BeTrue(),
		"the go-git capability failure must stay reachable through the cause")
	g.Expect(err.Error()).To(ContainSubstring("does not support fetching exact commits"))
}

// TestTreeClassifiesMissingRemoteCommitAsAcquisitionFailure proves a
// well-formed commit the remote does not have fails acquisition.
func TestTreeClassifiesMissingRemoteCommitAsAcquisitionFailure(t *testing.T) {
	g := NewWithT(t)

	fixture := newFixtureRepository(t)
	serveFixture(t, fixture.storer, true)

	filesystem, err := NewAcquirer().Tree(
		context.Background(), fixtureRepositoryURL, fixtureMissingSHA)
	g.Expect(err).To(HaveOccurred())
	g.Expect(filesystem).To(BeNil())
	g.Expect(errors.Is(err, moduleerrors.ErrSourceAcquisition)).To(BeTrue())
}

// TestTreeClassifiesEmptyFetchAsMissingCommit proves that a fetch
// that completes without providing the requested commit is an
// acquisition failure, never a fallback to another revision.
func TestTreeClassifiesEmptyFetchAsMissingCommit(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	filesystem, err := NewAcquirer(WithFetcher(noopFetcher{})).Tree(
		context.Background(), fixtureRepositoryURL, fixtureMissingSHA)
	g.Expect(err).To(HaveOccurred())
	g.Expect(filesystem).To(BeNil())
	g.Expect(errors.Is(err, moduleerrors.ErrSourceAcquisition)).To(BeTrue())
	g.Expect(err.Error()).To(ContainSubstring(fixtureMissingSHA))
}

// TestTreeClassifiesAuthenticationRequiredAsAcquisitionFailure
// proves authentication-required responses are clear acquisition
// failures naming the anonymous-HTTPS support boundary.
func TestTreeClassifiesAuthenticationRequiredAsAcquisitionFailure(t *testing.T) {
	g := NewWithT(t)

	withHTTPSTransport(t, authRequiredTransport{})

	filesystem, err := NewAcquirer().Tree(
		context.Background(), fixtureRepositoryURL, fixtureMissingSHA)
	g.Expect(err).To(HaveOccurred())
	g.Expect(filesystem).To(BeNil())
	g.Expect(errors.Is(err, moduleerrors.ErrSourceAcquisition)).To(BeTrue())
	g.Expect(errors.Is(err, transport.ErrAuthenticationRequired)).To(BeTrue())
	g.Expect(err.Error()).To(ContainSubstring("anonymous HTTPS"))
}

// TestTreeFetchCancellationRetainsContextIdentity proves
// cancellation during fetch keeps its errors.Is identity.
func TestTreeFetchCancellationRetainsContextIdentity(t *testing.T) {
	g := NewWithT(t)

	withHTTPSTransport(t, blockingTransport{})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	failure := make(chan error, 1)

	go func() {
		_, err := NewAcquirer().Tree(ctx, fixtureRepositoryURL, fixtureMissingSHA)
		failure <- err
	}()

	cancel()

	var err error
	g.Eventually(failure).Should(Receive(&err))
	g.Expect(err).To(HaveOccurred())
	g.Expect(errors.Is(err, moduleerrors.ErrSourceAcquisition)).To(BeTrue())
	g.Expect(errors.Is(err, context.Canceled)).To(BeTrue())
}

// TestTreePreExpiredDeadlineRetainsContextIdentity proves a deadline
// that is already exhausted fails before any retrieval with its
// identity intact.
func TestTreePreExpiredDeadlineRetainsContextIdentity(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	ctx, cancel := context.WithTimeout(context.Background(), 0)
	defer cancel()

	filesystem, err := NewAcquirer(WithFetcher(failingFetcher{
		failure: errors.New("the fetch seam must not be reached"),
	})).Tree(ctx, fixtureRepositoryURL, fixtureMissingSHA)
	g.Expect(err).To(HaveOccurred())
	g.Expect(filesystem).To(BeNil())
	g.Expect(errors.Is(err, moduleerrors.ErrSourceAcquisition)).To(BeTrue())
	g.Expect(errors.Is(err, context.DeadlineExceeded)).To(BeTrue())
}
