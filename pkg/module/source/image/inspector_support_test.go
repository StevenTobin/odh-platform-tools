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
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	jsonv2 "encoding/json/v2"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/random"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/types"
	. "github.com/onsi/gomega"
)

// Fixture provenance values shaped like the real RHAI Konflux labels
// examined in planning.
const (
	fixtureRepository  = "https://github.com/red-hat-data-services/rhods-operator"
	fixtureCommit      = "fb3bbb902d2d5bd79fb1fba34cb3d321881267b1"
	fixtureOtherCommit = "0123456789abcdef0123456789abcdef01234567"
)

// fixtureRepo is the single repository name every fixture lives in.
const fixtureRepo = "org/mod"

// fixtureUnknownPlatform is the platform convention non-runnable
// artifact descriptors carry; a runnable child carrying it must not
// be skipped for it.
var fixtureUnknownPlatform = v1.Platform{
	Architecture: "unknown",
	OS:           "unknown",
}

// testKeychain resolves anonymous credentials for every registry, so
// no host credential store is consulted and tests stay deterministic.
type testKeychain struct{}

// Resolve implements authn.Keychain.
func (testKeychain) Resolve(authn.Resource) (authn.Authenticator, error) {
	return authn.Anonymous, nil
}

// testRegistry serves an in-memory OCI registry over loopback HTTP
// and records every GET path, so tests can prove only manifests and
// configuration blobs were fetched — never image layers or artifact
// payloads.
type testRegistry struct {
	server *httptest.Server
	mutex  sync.Mutex
	gets   []string
}

// newTestRegistry starts a fresh registry for one test.
func newTestRegistry(t *testing.T) *testRegistry {
	t.Helper()

	reg := &testRegistry{}
	handler := registry.New(registry.Logger(log.New(io.Discard, "", 0)))
	recorded := http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method == http.MethodGet {
			reg.record(request.URL.Path)
		}
		handler.ServeHTTP(writer, request)
	})
	reg.server = httptest.NewServer(recorded)
	t.Cleanup(reg.server.Close)

	return reg
}

func (r *testRegistry) record(path string) {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	r.gets = append(r.gets, path)
}

// fetchedPaths returns a copy of the recorded GET paths.
func (r *testRegistry) fetchedPaths() []string {
	r.mutex.Lock()
	defer r.mutex.Unlock()

	paths := make([]string, len(r.gets))
	copy(paths, r.gets)

	return paths
}

// host returns the registry host, including its port.
func (r *testRegistry) host() string {
	return strings.TrimPrefix(r.server.URL, "http://")
}

// reference renders a tagged image reference in the test registry.
func (r *testRegistry) reference(repo string, tag string) string {
	return r.host() + "/" + repo + ":" + tag
}

// digestReference renders a digest image reference in the test
// registry.
func (r *testRegistry) digestReference(repo string, digest string) string {
	return r.host() + "/" + repo + "@" + digest
}

// konfluxLabels returns the Konflux git label pair.
func konfluxLabels() map[string]string {
	return map[string]string{
		gitURLLabel:    fixtureRepository,
		gitCommitLabel: fixtureCommit,
	}
}

// labelsWith returns the Konflux git pair plus extra non-Git labels,
// proving only the Git pair is compared.
func labelsWith(extra map[string]string) map[string]string {
	labels := konfluxLabels()
	for key, value := range extra {
		labels[key] = value
	}

	return labels
}

// runnableImage builds a platform image whose configuration carries
// the given labels and build time. Layers are random bytes: their
// blobs exist in the registry, so any layer fetch is detectable.
func runnableImage(
	t *testing.T,
	labels map[string]string,
	created time.Time,
	platform v1.Platform,
) v1.Image {
	t.Helper()
	g := NewWithT(t)

	img, err := random.Image(512, 2)
	g.Expect(err).NotTo(HaveOccurred())

	config, err := img.ConfigFile()
	g.Expect(err).NotTo(HaveOccurred())
	config.Architecture = platform.Architecture
	config.OS = platform.OS
	config.Created = v1.Time{Time: created}
	config.Config.Labels = labels

	img, err = mutate.ConfigFile(img, config)
	g.Expect(err).NotTo(HaveOccurred())

	return img
}

// pushImage writes a runnable image under the fixture repository and
// returns its manifest digest.
func (r *testRegistry) pushImage(
	t *testing.T,
	tag string,
	img v1.Image,
) string {
	t.Helper()
	g := NewWithT(t)

	ref, err := name.ParseReference(r.reference(fixtureRepo, tag))
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(remote.Write(ref, img)).To(Succeed())

	digest, err := img.Digest()
	g.Expect(err).NotTo(HaveOccurred())

	return digest.String()
}

// rawDescriptor is a hand-authored manifest descriptor.
type rawDescriptor struct {
	MediaType   string            `json:"mediaType"`
	Size        int64             `json:"size"`
	Digest      string            `json:"digest"`
	Annotations map[string]string `json:"annotations,omitempty"`
	Platform    *rawPlatform      `json:"platform,omitempty"`
}

// rawPlatform is a hand-authored descriptor platform.
type rawPlatform struct {
	Architecture string `json:"architecture"`
	OS           string `json:"os"`
}

// rawImageManifest is a hand-authored image manifest.
type rawImageManifest struct {
	SchemaVersion int           `json:"schemaVersion"`
	MediaType     string        `json:"mediaType"`
	Config        rawDescriptor `json:"config"`
}

// rawIndexManifest is a hand-authored index manifest.
type rawIndexManifest struct {
	SchemaVersion int             `json:"schemaVersion"`
	MediaType     string          `json:"mediaType"`
	Manifests     []rawDescriptor `json:"manifests"`
}

// pushedManifest identifies a manifest stored in the test registry.
type pushedManifest struct {
	digest string
	size   int64
}

// putManifest stores a hand-authored manifest under repo:ref and
// returns its registry-assigned digest and size.
func (r *testRegistry) putManifest(
	t *testing.T,
	repo string,
	ref string,
	mediaType string,
	manifest any,
) pushedManifest {
	t.Helper()
	g := NewWithT(t)

	body, err := jsonv2.Marshal(manifest)
	g.Expect(err).NotTo(HaveOccurred())

	request, err := http.NewRequest(http.MethodPut,
		r.server.URL+"/v2/"+repo+"/manifests/"+ref, bytes.NewReader(body))
	g.Expect(err).NotTo(HaveOccurred())
	request.Header.Set("Content-Type", mediaType)

	response, err := r.server.Client().Do(request)
	g.Expect(err).NotTo(HaveOccurred())
	defer func() {
		_ = response.Body.Close()
	}()
	g.Expect(response.StatusCode).To(Equal(http.StatusCreated))

	return pushedManifest{
		digest: response.Header.Get("Docker-Content-Digest"),
		size:   int64(len(body)),
	}
}

// putArtifactManifest stores a non-runnable artifact manifest whose
// config descriptor carries the given media type and points at a blob
// that is never uploaded: any attempt to fetch its payload fails
// loudly.
func (r *testRegistry) putArtifactManifest(
	t *testing.T,
	ref string,
	configMediaType string,
) pushedManifest {
	t.Helper()

	manifest := rawImageManifest{
		SchemaVersion: 2,
		MediaType:     string(types.OCIManifestSchema1),
		Config: rawDescriptor{
			MediaType: configMediaType,
			Digest:    "sha256:" + strings.Repeat("ab", 32),
			Size:      2,
		},
	}

	return r.putManifest(t, fixtureRepo, ref, string(types.OCIManifestSchema1), manifest)
}

// putIndex stores an index manifest referencing the given children in
// the fixture repository.
func (r *testRegistry) putIndex(
	t *testing.T,
	ref string,
	children ...rawDescriptor,
) pushedManifest {
	t.Helper()

	manifest := rawIndexManifest{
		SchemaVersion: 2,
		MediaType:     string(types.OCIImageIndex),
		Manifests:     children,
	}

	return r.putManifest(t, fixtureRepo, ref, string(types.OCIImageIndex), manifest)
}

// imageChild describes a pushed runnable image as an index child.
func imageChild(
	t *testing.T,
	img v1.Image,
	platform v1.Platform,
) rawDescriptor {
	t.Helper()
	g := NewWithT(t)

	raw, err := img.RawManifest()
	g.Expect(err).NotTo(HaveOccurred())
	digest, err := img.Digest()
	g.Expect(err).NotTo(HaveOccurred())
	mediaType, err := img.MediaType()
	g.Expect(err).NotTo(HaveOccurred())

	return rawDescriptor{
		MediaType: string(mediaType),
		Size:      int64(len(raw)),
		Digest:    digest.String(),
		Platform: &rawPlatform{
			Architecture: platform.Architecture,
			OS:           platform.OS,
		},
	}
}

// manifestChild references an already pushed manifest as an index
// child. An empty platform omits the descriptor platform, as nested
// index children usually do.
func manifestChild(
	pushed pushedManifest,
	platform v1.Platform,
	annotations map[string]string,
) rawDescriptor {
	child := rawDescriptor{
		MediaType:   string(types.OCIImageIndex),
		Size:        pushed.size,
		Digest:      pushed.digest,
		Annotations: annotations,
	}
	if platform.OS != "" || platform.Architecture != "" {
		child.Platform = &rawPlatform{
			Architecture: platform.Architecture,
			OS:           platform.OS,
		}
	}

	return child
}

// artifactChild references a pushed artifact manifest carrying the
// unknown/unknown descriptor platform and no annotation, so its
// classification must come from its own manifest content.
func artifactChild(pushed pushedManifest) rawDescriptor {
	return rawDescriptor{
		MediaType: string(types.OCIManifestSchema1),
		Size:      pushed.size,
		Digest:    pushed.digest,
		Platform: &rawPlatform{
			Architecture: fixtureUnknownPlatform.Architecture,
			OS:           fixtureUnknownPlatform.OS,
		},
	}
}

// attestationChild references a pushed artifact manifest with the
// buildx attestation descriptor convention, which is recognized on
// the descriptor alone.
func attestationChild(pushed pushedManifest) rawDescriptor {
	child := artifactChild(pushed)
	child.Annotations = map[string]string{
		referenceTypeAnnotation: attestationManifestType,
	}

	return child
}

// assertFetchedOnlyManifestsAndConfigs proves the inspection fetched
// no image layer and no artifact payload: every fetched blob must be
// one of the given images' configuration blobs, and the given
// manifest digests must never have been fetched as manifests.
func assertFetchedOnlyManifestsAndConfigs(
	t *testing.T,
	reg *testRegistry,
	images []v1.Image,
	unfetchedManifests []string,
) {
	t.Helper()
	g := NewWithT(t)

	allowed := make(map[string]bool, len(images))
	for _, img := range images {
		configDigest, err := img.ConfigName()
		g.Expect(err).NotTo(HaveOccurred())
		allowed[configDigest.String()] = true
	}

	for _, path := range reg.fetchedPaths() {
		if !strings.Contains(path, "/blobs/") {
			continue
		}
		digest := path[strings.LastIndex(path, "/")+1:]
		g.Expect(allowed[digest]).To(BeTrue(),
			"only configuration blobs may be fetched, got %s", path)
	}

	for _, digest := range unfetchedManifests {
		manifestPath := "/manifests/" + digest
		fetched := false
		for _, path := range reg.fetchedPaths() {
			if strings.HasSuffix(path, manifestPath) {
				fetched = true
				break
			}
		}
		g.Expect(fetched).To(BeFalse(),
			"the artifact manifest %s must not be fetched", digest)
	}
}
