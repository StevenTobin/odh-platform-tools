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
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/go-containerregistry/pkg/authn"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/types"
	. "github.com/onsi/gomega"

	moduleerrors "github.com/lburgazzoli/odh-platform-tools/pkg/module/errors"
	"github.com/lburgazzoli/odh-platform-tools/pkg/util/option"
)

// newTestInspector returns an inspector whose keychain seam keeps
// tests off the host credential store.
func newTestInspector() Inspector {
	return New(WithKeychain(testKeychain{}))
}

// linuxPlatform returns a linux platform for the given architecture.
func linuxPlatform(architecture string) v1.Platform {
	return v1.Platform{Architecture: architecture, OS: "linux"}
}

// TestInspectSingleManifestByTag proves a single manifest supplies
// its own labels and the original tag stays the controller identity.
func TestInspectSingleManifestByTag(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)
	reg := newTestRegistry(t)

	img := runnableImage(t, konfluxLabels(),
		time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		linuxPlatform("amd64"))
	reg.pushImage(t, "v1", img)

	result, err := newTestInspector().Inspect(t.Context(), reg.reference(fixtureRepo, "v1"))

	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(result.Image()).To(Equal(reg.reference(fixtureRepo, "v1")),
		"the original tag reference must stay the controller identity")
	g.Expect(result.Metadata().Repository()).To(Equal(fixtureRepository))
	g.Expect(result.Metadata().Commit()).To(Equal(fixtureCommit))
	assertFetchedOnlyManifestsAndConfigs(t, reg, []v1.Image{img}, nil)
}

// TestInspectSingleManifestByDigest proves a digest reference is
// preserved verbatim rather than rewritten into another spelling.
func TestInspectSingleManifestByDigest(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)
	reg := newTestRegistry(t)

	img := runnableImage(t, konfluxLabels(),
		time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		linuxPlatform("amd64"))
	digest := reg.pushImage(t, "v1", img)
	image := reg.digestReference("org/mod", digest)

	result, err := newTestInspector().Inspect(t.Context(), image)

	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(result.Image()).To(Equal(image),
		"the original digest reference must stay the controller identity")
	g.Expect(result.Metadata().Commit()).To(Equal(fixtureCommit))
}

// TestInspectMultiarchIndexWithEqualGitLabels proves an index's
// runnable variants must declare the same Git pair while build dates,
// build-date labels and architectures may differ; the index reference
// stays the controller identity and no layer is ever fetched.
func TestInspectMultiarchIndexWithEqualGitLabels(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)
	reg := newTestRegistry(t)

	amd64 := runnableImage(t,
		labelsWith(map[string]string{"build-date": "2026-01-01"}),
		time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), linuxPlatform("amd64"))
	arm64 := runnableImage(t,
		labelsWith(map[string]string{"build-date": "2026-03-03"}),
		time.Date(2026, 3, 3, 0, 0, 0, 0, time.UTC), linuxPlatform("arm64"))
	reg.pushImage(t, "amd64", amd64)
	reg.pushImage(t, "arm64", arm64)
	reg.putIndex(t, "v1",
		imageChild(t, amd64, linuxPlatform("amd64")),
		imageChild(t, arm64, linuxPlatform("arm64")))

	result, err := newTestInspector().Inspect(t.Context(), reg.reference(fixtureRepo, "v1"))

	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(result.Image()).To(Equal(reg.reference(fixtureRepo, "v1")),
		"the index reference must stay the controller identity, not a child digest")
	g.Expect(result.Metadata().Repository()).To(Equal(fixtureRepository))
	g.Expect(result.Metadata().Commit()).To(Equal(fixtureCommit))
	assertFetchedOnlyManifestsAndConfigs(t, reg, []v1.Image{amd64, arm64}, nil)

	configFetches := 0
	for _, path := range reg.fetchedPaths() {
		if strings.Contains(path, "/blobs/") {
			configFetches++
		}
	}
	g.Expect(configFetches).To(Equal(2),
		"both platform configurations must have been read")
}

// TestInspectNestedIndex proves nested indexes are traversed and all
// runnable variants beneath them must agree.
func TestInspectNestedIndex(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)
	reg := newTestRegistry(t)

	amd64 := runnableImage(t, konfluxLabels(),
		time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), linuxPlatform("amd64"))
	arm64 := runnableImage(t, konfluxLabels(),
		time.Date(2026, 2, 2, 0, 0, 0, 0, time.UTC), linuxPlatform("arm64"))
	reg.pushImage(t, "amd64", amd64)
	reg.pushImage(t, "arm64", arm64)

	inner := reg.putIndex(t, "inner",
		imageChild(t, amd64, linuxPlatform("amd64")),
		imageChild(t, arm64, linuxPlatform("arm64")))
	reg.putIndex(t, "v1",
		manifestChild(inner, v1.Platform{}, nil))

	result, err := newTestInspector().Inspect(t.Context(), reg.reference(fixtureRepo, "v1"))

	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(result.Metadata().Repository()).To(Equal(fixtureRepository))
	g.Expect(result.Metadata().Commit()).To(Equal(fixtureCommit))
	assertFetchedOnlyManifestsAndConfigs(t, reg, []v1.Image{amd64, arm64}, nil)
}

// TestInspectMultiarchConflictingLabels proves runnable variants
// declaring different Git pairs fail explicitly.
func TestInspectMultiarchConflictingLabels(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)
	reg := newTestRegistry(t)

	amd64 := runnableImage(t, konfluxLabels(),
		time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), linuxPlatform("amd64"))
	arm64 := runnableImage(t, map[string]string{
		gitURLLabel:    fixtureRepository,
		gitCommitLabel: fixtureOtherCommit,
	}, time.Date(2026, 2, 2, 0, 0, 0, 0, time.UTC), linuxPlatform("arm64"))
	reg.pushImage(t, "amd64", amd64)
	reg.pushImage(t, "arm64", arm64)
	reg.putIndex(t, "v1",
		imageChild(t, amd64, linuxPlatform("amd64")),
		imageChild(t, arm64, linuxPlatform("arm64")))

	_, err := newTestInspector().Inspect(t.Context(), reg.reference(fixtureRepo, "v1"))

	g.Expect(err).To(HaveOccurred())
	g.Expect(errors.Is(err, moduleerrors.ErrSourceMetadataMissing)).To(BeTrue())
	g.Expect(err.Error()).To(ContainSubstring("conflicting"))
}

// TestInspectNestedIndexConflictingLabels proves a nested index's
// pair is compared against sibling runnable variants of the outer
// index.
func TestInspectNestedIndexConflictingLabels(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)
	reg := newTestRegistry(t)

	amd64 := runnableImage(t, konfluxLabels(),
		time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), linuxPlatform("amd64"))
	arm64 := runnableImage(t, map[string]string{
		gitURLLabel:    fixtureRepository,
		gitCommitLabel: fixtureOtherCommit,
	}, time.Date(2026, 2, 2, 0, 0, 0, 0, time.UTC), linuxPlatform("arm64"))
	reg.pushImage(t, "amd64", amd64)
	reg.pushImage(t, "arm64", arm64)

	inner := reg.putIndex(t, "inner",
		imageChild(t, amd64, linuxPlatform("amd64")))
	reg.putIndex(t, "v1",
		manifestChild(inner, v1.Platform{}, nil),
		imageChild(t, arm64, linuxPlatform("arm64")))

	_, err := newTestInspector().Inspect(t.Context(), reg.reference(fixtureRepo, "v1"))

	g.Expect(err).To(HaveOccurred())
	g.Expect(errors.Is(err, moduleerrors.ErrSourceMetadataMissing)).To(BeTrue())
	g.Expect(err.Error()).To(ContainSubstring("conflicting"))
}

// TestInspectSkipsAttestationDescriptors proves recognized
// attestation descriptors are ignored without even fetching their
// manifest, and the runnable variants still agree.
func TestInspectSkipsAttestationDescriptors(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)
	reg := newTestRegistry(t)

	amd64 := runnableImage(t, konfluxLabels(),
		time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), linuxPlatform("amd64"))
	arm64 := runnableImage(t, konfluxLabels(),
		time.Date(2026, 2, 2, 0, 0, 0, 0, time.UTC), linuxPlatform("arm64"))
	reg.pushImage(t, "amd64", amd64)
	reg.pushImage(t, "arm64", arm64)

	attestation := reg.putArtifactManifest(t, "att",
		string(types.OCIEmptyJSON))
	reg.putIndex(t, "v1",
		imageChild(t, amd64, linuxPlatform("amd64")),
		imageChild(t, arm64, linuxPlatform("arm64")),
		attestationChild(attestation))

	result, err := newTestInspector().Inspect(t.Context(), reg.reference(fixtureRepo, "v1"))

	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(result.Metadata().Commit()).To(Equal(fixtureCommit))
	assertFetchedOnlyManifestsAndConfigs(t, reg,
		[]v1.Image{amd64, arm64}, []string{attestation.digest})
}

// TestInspectSkipsArtifactConfigsWithoutPayloadFetch proves a child
// manifest whose config media type marks a recognized artifact is
// skipped after inspecting its manifest, without fetching its config
// payload.
func TestInspectSkipsArtifactConfigsWithoutPayloadFetch(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)
	reg := newTestRegistry(t)

	amd64 := runnableImage(t, konfluxLabels(),
		time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), linuxPlatform("amd64"))
	reg.pushImage(t, "amd64", amd64)

	artifact := reg.putArtifactManifest(t, "artifact",
		string(types.OCIEmptyJSON))
	reg.putIndex(t, "v1",
		imageChild(t, amd64, linuxPlatform("amd64")),
		artifactChild(artifact))

	result, err := newTestInspector().Inspect(t.Context(), reg.reference(fixtureRepo, "v1"))

	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(result.Metadata().Commit()).To(Equal(fixtureCommit))
	assertFetchedOnlyManifestsAndConfigs(t, reg, []v1.Image{amd64}, nil)
}

// TestInspectIndexWithoutRunnableVariants proves an index holding
// only recognized artifacts is invalid input, not successful empty
// metadata.
func TestInspectIndexWithoutRunnableVariants(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)
	reg := newTestRegistry(t)

	first := reg.putArtifactManifest(t, "att1",
		string(types.OCIEmptyJSON))
	second := reg.putArtifactManifest(t, "att2",
		string(types.OCIEmptyJSON))
	reg.putIndex(t, "v1",
		attestationChild(first),
		attestationChild(second))

	_, err := newTestInspector().Inspect(t.Context(), reg.reference(fixtureRepo, "v1"))

	g.Expect(err).To(HaveOccurred())
	g.Expect(errors.Is(err, moduleerrors.ErrInvalidSourceInput)).To(BeTrue())
	g.Expect(err.Error()).To(ContainSubstring("no runnable container image variant"))
}

// TestInspectMissingGitLabels proves a runnable variant without the
// Git labels fails as missing metadata.
func TestInspectMissingGitLabels(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)
	reg := newTestRegistry(t)

	img := runnableImage(t, map[string]string{
		"build-date": "2026-01-01",
	}, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), linuxPlatform("amd64"))
	reg.pushImage(t, "v1", img)

	_, err := newTestInspector().Inspect(t.Context(), reg.reference(fixtureRepo, "v1"))

	g.Expect(err).To(HaveOccurred())
	g.Expect(errors.Is(err, moduleerrors.ErrSourceMetadataMissing)).To(BeTrue())
	g.Expect(err.Error()).To(ContainSubstring("git.url"))
	g.Expect(err.Error()).To(ContainSubstring("git.commit"))
}

// TestInspectTemptingFallbackLabelsDoNotStandIn proves other
// provenance-shaped labels never fill a missing Git pair.
func TestInspectTemptingFallbackLabelsDoNotStandIn(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)
	reg := newTestRegistry(t)

	img := runnableImage(t, map[string]string{
		"org.opencontainers.image.source":   fixtureRepository,
		"org.opencontainers.image.revision": fixtureCommit,
		"org.opencontainers.image.version":  "v1.2.3",
		"vcs-url":                           fixtureRepository,
		"vcs-ref":                           fixtureCommit,
		"io.openshift.build.commit":         fixtureCommit,
	}, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), linuxPlatform("amd64"))
	reg.pushImage(t, "v1", img)

	_, err := newTestInspector().Inspect(t.Context(), reg.reference(fixtureRepo, "v1"))

	g.Expect(err).To(HaveOccurred())
	g.Expect(errors.Is(err, moduleerrors.ErrSourceMetadataMissing)).To(BeTrue())
	g.Expect(err.Error()).To(ContainSubstring("no other label can stand in"))
}

// TestInspectMalformedGitLabels proves malformed repository and
// commit values are rejected through the source contract.
func TestInspectMalformedGitLabels(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		labels map[string]string
	}{
		{
			name: "short commit",
			labels: map[string]string{
				gitURLLabel:    fixtureRepository,
				gitCommitLabel: "fb3bbb90",
			},
		},
		{
			name: "non https repository",
			labels: map[string]string{
				gitURLLabel:    "http://github.com/red-hat-data-services/rhods-operator",
				gitCommitLabel: fixtureCommit,
			},
		},
		{
			name: "credentialed repository",
			labels: map[string]string{
				gitURLLabel:    "https://user:secret@github.com/owner/repo.git",
				gitCommitLabel: fixtureCommit,
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			g := NewWithT(t)
			reg := newTestRegistry(t)

			img := runnableImage(t, tc.labels,
				time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), linuxPlatform("amd64"))
			reg.pushImage(t, "v1", img)

			_, err := newTestInspector().Inspect(t.Context(), reg.reference(fixtureRepo, "v1"))

			g.Expect(err).To(HaveOccurred())
			g.Expect(errors.Is(err, moduleerrors.ErrInvalidSourceInput)).To(BeTrue())
		})
	}
}

// TestInspectUnknownPlatformRunnableChildIsChecked proves a runnable
// child carrying the unknown/unknown descriptor platform cannot
// silently evade the label checks: with labels it contributes, and
// without labels it fails.
func TestInspectUnknownPlatformRunnableChildIsChecked(t *testing.T) {
	t.Parallel()

	t.Run("with labels it contributes", func(t *testing.T) {
		t.Parallel()

		g := NewWithT(t)
		reg := newTestRegistry(t)

		amd64 := runnableImage(t, konfluxLabels(),
			time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), linuxPlatform("amd64"))
		unknown := runnableImage(t, konfluxLabels(),
			time.Date(2026, 2, 2, 0, 0, 0, 0, time.UTC), fixtureUnknownPlatform)
		reg.pushImage(t, "amd64", amd64)
		reg.pushImage(t, "unknown", unknown)
		reg.putIndex(t, "v1",
			imageChild(t, amd64, linuxPlatform("amd64")),
			imageChild(t, unknown, fixtureUnknownPlatform))

		result, err := newTestInspector().Inspect(t.Context(), reg.reference(fixtureRepo, "v1"))

		g.Expect(err).NotTo(HaveOccurred())
		g.Expect(result.Metadata().Commit()).To(Equal(fixtureCommit))
		assertFetchedOnlyManifestsAndConfigs(t, reg, []v1.Image{amd64, unknown}, nil)
	})

	t.Run("without labels it fails", func(t *testing.T) {
		t.Parallel()

		g := NewWithT(t)
		reg := newTestRegistry(t)

		unknown := runnableImage(t, nil,
			time.Date(2026, 2, 2, 0, 0, 0, 0, time.UTC), fixtureUnknownPlatform)
		reg.pushImage(t, "unknown", unknown)
		reg.putIndex(t, "v1",
			imageChild(t, unknown, fixtureUnknownPlatform))

		_, err := newTestInspector().Inspect(t.Context(), reg.reference(fixtureRepo, "v1"))

		g.Expect(err).To(HaveOccurred())
		g.Expect(errors.Is(err, moduleerrors.ErrSourceMetadataMissing)).To(BeTrue())
	})
}

// TestInspectUnrecognizedConfigMediaType proves a child manifest
// whose config media type is neither a runnable image config nor a
// recognized artifact config fails explicitly instead of being
// skipped.
func TestInspectUnrecognizedConfigMediaType(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)
	reg := newTestRegistry(t)

	amd64 := runnableImage(t, konfluxLabels(),
		time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), linuxPlatform("amd64"))
	reg.pushImage(t, "amd64", amd64)

	unheard := reg.putArtifactManifest(t, "unheard",
		"application/vnd.example.unheard+json")
	reg.putIndex(t, "v1",
		imageChild(t, amd64, linuxPlatform("amd64")),
		artifactChild(unheard))

	_, err := newTestInspector().Inspect(t.Context(), reg.reference(fixtureRepo, "v1"))

	g.Expect(err).To(HaveOccurred())
	g.Expect(errors.Is(err, moduleerrors.ErrInvalidSourceInput)).To(BeTrue())
	g.Expect(err.Error()).To(ContainSubstring("unrecognized config media type"))
}

// TestInspectArtifactSingleManifest proves a reference pointing
// directly at a recognized artifact manifest is invalid input.
func TestInspectArtifactSingleManifest(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)
	reg := newTestRegistry(t)

	reg.putArtifactManifest(t, "v1", string(types.OCIEmptyJSON))

	_, err := newTestInspector().Inspect(t.Context(), reg.reference(fixtureRepo, "v1"))

	g.Expect(err).To(HaveOccurred())
	g.Expect(errors.Is(err, moduleerrors.ErrInvalidSourceInput)).To(BeTrue())
	g.Expect(err.Error()).To(ContainSubstring("not a runnable container image"))
}

// TestInspectBlankImageReference proves a blank reference is invalid
// input.
func TestInspectBlankImageReference(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		input string
	}{
		{name: "empty", input: ""},
		{name: "whitespace", input: "   "},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			g := NewWithT(t)

			_, err := newTestInspector().Inspect(t.Context(), tc.input)

			g.Expect(err).To(HaveOccurred())
			g.Expect(errors.Is(err, moduleerrors.ErrInvalidSourceInput)).To(BeTrue())
		})
	}
}

// TestInspectInvalidImageReference proves an unparseable reference is
// invalid input and its bytes are not echoed.
func TestInspectInvalidImageReference(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	_, err := newTestInspector().Inspect(t.Context(), "not a valid reference")

	g.Expect(err).To(HaveOccurred())
	g.Expect(errors.Is(err, moduleerrors.ErrInvalidSourceInput)).To(BeTrue())
}

// TestInspectRegistryFailure proves a registry error — an unknown
// repository — is a source acquisition failure, not invalid input.
func TestInspectRegistryFailure(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)
	reg := newTestRegistry(t)

	_, err := newTestInspector().Inspect(t.Context(), reg.reference("org/missing", "v1"))

	g.Expect(err).To(HaveOccurred())
	g.Expect(errors.Is(err, moduleerrors.ErrSourceAcquisition)).To(BeTrue())
	g.Expect(errors.Is(err, moduleerrors.ErrInvalidSourceInput)).To(BeFalse())
}

// TestInspectCancellationIdentity proves cancellation and deadline
// causes stay discoverable through the acquisition failure.
func TestInspectCancellationIdentity(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		ctx  func(t *testing.T) context.Context
		want error
	}{
		{
			name: "canceled context",
			ctx: func(t *testing.T) context.Context {
				t.Helper()
				ctx, cancel := context.WithCancel(t.Context())
				cancel()
				return ctx
			},
			want: context.Canceled,
		},
		{
			name: "expired deadline",
			ctx: func(t *testing.T) context.Context {
				t.Helper()
				ctx, cancel := context.WithDeadline(t.Context(),
					time.Now().Add(-time.Minute))
				cancel()
				return ctx
			},
			want: context.DeadlineExceeded,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			g := NewWithT(t)
			reg := newTestRegistry(t)

			_, err := newTestInspector().Inspect(tc.ctx(t), reg.reference(fixtureRepo, "v1"))

			g.Expect(err).To(HaveOccurred())
			g.Expect(errors.Is(err, moduleerrors.ErrSourceAcquisition)).To(BeTrue())
			g.Expect(errors.Is(err, tc.want)).To(BeTrue(),
				"the cancellation identity must survive the classified wrapper")
		})
	}
}

// failingTransport fails every round trip with its error, proving the
// transport seam is honored.
type failingTransport struct {
	err error
}

// RoundTrip implements http.RoundTripper.
func (t failingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, t.err
}

// TestInspectTransportSeam proves an injected transport failure
// surfaces as an acquisition failure with the cause reachable.
func TestInspectTransportSeam(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)
	reg := newTestRegistry(t)

	cause := errors.New("transport seam failure")
	inspector := New(
		WithTransport(failingTransport{err: cause}),
		WithKeychain(testKeychain{}))

	_, err := inspector.Inspect(t.Context(), reg.reference(fixtureRepo, "v1"))

	g.Expect(err).To(HaveOccurred())
	g.Expect(errors.Is(err, moduleerrors.ErrSourceAcquisition)).To(BeTrue())
	g.Expect(errors.Is(err, cause)).To(BeTrue())
}

// TestSettingsOptionsAndDefaults proves the settings preset and the
// option constructors: defaults apply, options override, nil options
// are ignored.
func TestSettingsOptionsAndDefaults(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	defaulted := Inspector{settings: Settings{}.withDefaults()}
	g.Expect(defaulted.settings.transport).To(Equal(http.DefaultTransport))
	g.Expect(defaulted.settings.keychain).To(Equal(authn.DefaultKeychain))

	transport := failingTransport{err: errors.New("unused")}
	keychain := testKeychain{}
	configured := Inspector{settings: Settings{
		transport: transport,
		keychain:  keychain,
	}.withDefaults()}
	g.Expect(configured.settings.transport).To(Equal(transport))
	g.Expect(configured.settings.keychain).To(Equal(keychain))

	settings := Settings{}
	var nilFunctional option.FunctionalOption[Settings]
	nilFunctional.ApplyTo(&settings)
	g.Expect(settings).To(Equal(Settings{}))

	g.Expect(func() { _ = New(nil) }).NotTo(Panic(),
		"a nil option must be ignored by the constructor")

	applied := Settings{}
	WithTransport(transport).ApplyTo(&applied)
	WithKeychain(keychain).ApplyTo(&applied)
	g.Expect(applied.transport).To(Equal(transport))
	g.Expect(applied.keychain).To(Equal(keychain))
}

// TestMetadataFuncAdapter proves the adapter satisfies the source
// acquisition contract for both success and classified failure.
func TestMetadataFuncAdapter(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)
	reg := newTestRegistry(t)

	inspector := newTestInspector()
	metadataFunc := inspector.MetadataFunc()

	img := runnableImage(t, konfluxLabels(),
		time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), linuxPlatform("amd64"))
	reg.pushImage(t, "v1", img)

	metadata, err := metadataFunc(t.Context(), reg.reference(fixtureRepo, "v1"))

	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(metadata.Repository()).To(Equal(fixtureRepository))
	g.Expect(metadata.Commit()).To(Equal(fixtureCommit))

	unlabeled := runnableImage(t, nil,
		time.Date(2026, 2, 2, 0, 0, 0, 0, time.UTC), linuxPlatform("amd64"))
	reg.pushImage(t, "v2", unlabeled)

	_, err = metadataFunc(t.Context(), reg.reference(fixtureRepo, "v2"))

	g.Expect(err).To(HaveOccurred())
	g.Expect(errors.Is(err, moduleerrors.ErrSourceMetadataMissing)).To(BeTrue())
}
