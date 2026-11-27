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
	"errors"
	"testing"

	. "github.com/onsi/gomega"

	moduleerrors "github.com/lburgazzoli/odh-platform-tools/pkg/module/errors"
)

// Fixture commits and digests shared by the parsing tables.
const (
	fixtureCommit      = "0123456789abcdef0123456789abcdef01234567"
	fixtureCommitUpper = "0123456789ABCDEF0123456789ABCDEF01234567"
	fixtureCommitShort = "0123456789abcdef"
	fixtureDigest      = "sha256:0123456789abcdef0123456789abcdef" +
		"0123456789abcdef0123456789abcdef"
)

// TestParseLiteralPathsPreserveSpecialCharacters proves bare paths are
// literal filesystem bytes: no URL parsing, no unescaping, and the ./
// prefix disambiguates a URI-shaped local name.
func TestParseLiteralPathsPreserveSpecialCharacters(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		input string
	}{
		{name: "relative", input: "module/definition.yaml"},
		{name: "absolute", input: "/opt/modules/definition.yaml"},
		{name: "parent", input: "../sibling/definition.yaml"},
		{name: "explicit dot slash", input: "./definition.yaml"},
		{name: "percent bytes", input: "./dir%20name"},
		{name: "hash bytes", input: "./chart#values"},
		{name: "question bytes", input: "./values?backup"},
		{name: "colon bytes", input: "./charts/not:the:scheme"},
		{name: "windows drive", input: "C:/modules/definition.yaml"},
		{name: "uri shaped local name", input: "./image://reg/repo"},
		{name: "fs scheme without slash stays literal", input: "fs:relative"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			g := NewWithT(t)

			ref, err := Parse(tc.input)

			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(ref.Kind()).To(Equal(KindFilesystem))
			g.Expect(ref.FilesystemPath()).To(Equal(tc.input),
				"bare path bytes must survive verbatim")
			g.Expect(ref.Display()).To(Equal(tc.input))
		})
	}
}

// TestParseFilesystemURIs proves the three explicit fs spellings
// decode their path exactly once and keep it separate from remote
// entry paths.
func TestParseFilesystemURIs(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		input    string
		wantPath string
	}{
		{name: "triple slash absolute", input: "fs:///opt/mod", wantPath: "/opt/mod"},
		{name: "single slash absolute", input: "fs:/opt/mod", wantPath: "/opt/mod"},
		{name: "relative", input: "fs:./mod/def.yaml", wantPath: "./mod/def.yaml"},
		{name: "parent relative", input: "fs:../mod", wantPath: "../mod"},
		{name: "encoded space", input: "fs:./dir%20name", wantPath: "./dir name"},
		{name: "encoded hash", input: "fs:./a%23b", wantPath: "./a#b"},
		{name: "uppercase scheme", input: "FS:/opt/mod", wantPath: "/opt/mod"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			g := NewWithT(t)

			ref, err := Parse(tc.input)

			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(ref.Kind()).To(Equal(KindFilesystem))
			g.Expect(ref.FilesystemPath()).To(Equal(tc.wantPath))
			g.Expect(ref.EntryPath()).To(BeEmpty(),
				"filesystem locations carry no virtual entry path")
			g.Expect(ref.Display()).To(Equal(tc.input))
		})
	}
}

// TestParseFilesystemURIRejections proves fs: URIs reject ambiguous
// authorities with a syntax hint, plus queries, fragments, malformed
// escapes, and blank paths.
func TestParseFilesystemURIRejections(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		input    string
		wantText string
	}{
		{
			name:     "authority is rejected with hint",
			input:    "fs://host/opt/mod",
			wantText: "use fs:///absolute/path or fs:./relative/path",
		},
		{
			name:     "query is unsupported",
			input:    "fs:/opt/mod?ref=x",
			wantText: "query fields are not supported on fs locations",
		},
		{
			name:     "opaque query is unsupported",
			input:    "fs:./mod?ref=x",
			wantText: "query fields are not supported on fs locations",
		},
		{
			name:     "fragment is unsupported",
			input:    "fs:./mod#entry",
			wantText: "fragments are not supported on fs locations",
		},
		{
			name:     "opaque fragment is unsupported",
			input:    "fs:/opt/mod#entry",
			wantText: "fragments are not supported on fs locations",
		},
		{
			name:     "malformed escape",
			input:    "fs:./bad%zz",
			wantText: "escape sequences are malformed",
		},
		{
			name:     "blank path",
			input:    "fs://",
			wantText: "path must not be blank",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			g := NewWithT(t)

			_, err := Parse(tc.input)

			g.Expect(err).To(HaveOccurred())
			g.Expect(errors.Is(err, moduleerrors.ErrInvalidSourceInput)).To(BeTrue())
			g.Expect(err.Error()).To(ContainSubstring(tc.wantText))
		})
	}
}

// TestParseImageURIs proves image locations preserve the authored
// registry reference — authorities, ports, tags, and digests — and
// decode the selected entry path once.
func TestParseImageURIs(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		input     string
		wantImage string
		wantEntry string
	}{
		{
			name:      "tagged with entry",
			input:     "image://quay.io/org/repo:1.2.3#charts/mod",
			wantImage: "quay.io/org/repo:1.2.3",
			wantEntry: "charts/mod",
		},
		{
			name:      "registry port",
			input:     "image://localhost:5000/org/repo:latest#mod",
			wantImage: "localhost:5000/org/repo:latest",
			wantEntry: "mod",
		},
		{
			name:      "digest colon survives",
			input:     "image://quay.io/org/repo@" + fixtureDigest + "#mod",
			wantImage: "quay.io/org/repo@" + fixtureDigest,
			wantEntry: "mod",
		},
		{
			name:      "root entry without fragment",
			input:     "image://quay.io/org/repo:1.2.3",
			wantImage: "quay.io/org/repo:1.2.3",
			wantEntry: "",
		},
		{
			name:      "encoded space in entry",
			input:     "image://quay.io/org/repo:tag#dir%20name",
			wantImage: "quay.io/org/repo:tag",
			wantEntry: "dir name",
		},
		{
			name:      "encoded hash in entry",
			input:     "image://quay.io/org/repo:tag#a%23b",
			wantImage: "quay.io/org/repo:tag",
			wantEntry: "a#b",
		},
		{
			name:      "entry dot moves within repository",
			input:     "image://quay.io/org/repo:tag#charts/../mod",
			wantImage: "quay.io/org/repo:tag",
			wantEntry: "mod",
		},
		{
			name:      "encoded repository name keeps spelling",
			input:     "image://quay.io/org/repo%20name:tag#mod",
			wantImage: "quay.io/org/repo%20name:tag",
			wantEntry: "mod",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			g := NewWithT(t)

			ref, err := Parse(tc.input)

			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(ref.Kind()).To(Equal(KindImage))
			g.Expect(ref.ImageReference()).To(Equal(tc.wantImage))
			g.Expect(ref.EntryPath()).To(Equal(tc.wantEntry))
			g.Expect(ref.Display()).To(Equal(tc.input))
		})
	}
}

// TestParseImageURIRejections proves image locations reject missing
// authorities, queries, malformed escapes, and invalid entry paths.
func TestParseImageURIRejections(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		input    string
		wantText string
	}{
		{
			name:     "missing authority",
			input:    "image:///org/repo:tag",
			wantText: "require a registry authority",
		},
		{
			name:     "unsupported query field",
			input:    "image://quay.io/org/repo:tag?token=x",
			wantText: "query fields are not supported on image locations",
		},
		{
			name:     "missing repository path",
			input:    "image://quay.io",
			wantText: "require a repository path below the registry",
		},
		{
			name:     "malformed escape",
			input:    "image://quay.io/org/repo%2",
			wantText: "escape sequences are malformed",
		},
		{
			name:     "absolute entry path",
			input:    "image://quay.io/org/repo:tag#/charts/mod",
			wantText: "must be repository-relative",
		},
		{
			name:     "entry above repository root",
			input:    "image://quay.io/org/repo:tag#charts/../../mod",
			wantText: "must not traverse above the repository root",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			g := NewWithT(t)

			_, err := Parse(tc.input)

			g.Expect(err).To(HaveOccurred())
			g.Expect(errors.Is(err, moduleerrors.ErrInvalidSourceInput)).To(BeTrue())
			g.Expect(err.Error()).To(ContainSubstring(tc.wantText))
		})
	}
}

// TestParseGitURIs proves git locations normalize to an HTTPS
// repository URL with an exact lowercase commit and a decoded
// repository-relative entry path.
func TestParseGitURIs(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name           string
		input          string
		wantRepository string
		wantCommit     string
		wantEntry      string
	}{
		{
			name:           "full form",
			input:          "git://github.com/owner/repo.git?ref=" + fixtureCommit + "#charts/mod",
			wantRepository: "https://github.com/owner/repo.git",
			wantCommit:     fixtureCommit,
			wantEntry:      "charts/mod",
		},
		{
			name:           "host port",
			input:          "git://gitlab.example.com:8443/owner/repo.git?ref=" + fixtureCommit,
			wantRepository: "https://gitlab.example.com:8443/owner/repo.git",
			wantCommit:     fixtureCommit,
			wantEntry:      "",
		},
		{
			name:           "uppercase commit is lowered",
			input:          "git://github.com/owner/repo.git?ref=" + fixtureCommitUpper + "#mod",
			wantRepository: "https://github.com/owner/repo.git",
			wantCommit:     fixtureCommit,
			wantEntry:      "mod",
		},
		{
			name:           "encoded entry",
			input:          "git://github.com/owner/repo.git?ref=" + fixtureCommit + "#dir%20name",
			wantRepository: "https://github.com/owner/repo.git",
			wantCommit:     fixtureCommit,
			wantEntry:      "dir name",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			g := NewWithT(t)

			ref, err := Parse(tc.input)

			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(ref.Kind()).To(Equal(KindGit))
			g.Expect(ref.Repository()).To(Equal(tc.wantRepository))
			g.Expect(ref.Commit()).To(Equal(tc.wantCommit))
			g.Expect(ref.EntryPath()).To(Equal(tc.wantEntry))
			g.Expect(ref.Display()).To(Equal(tc.input))
		})
	}
}

// TestParseGitURIRejections proves git locations demand a single
// well-formed ref query field carrying a full commit, and validate
// their entry path.
func TestParseGitURIRejections(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		input    string
		wantText string
	}{
		{
			name:     "missing ref",
			input:    "git://github.com/owner/repo.git",
			wantText: "require an explicit commit in the ref query field",
		},
		{
			name:     "short commit",
			input:    "git://github.com/owner/repo.git?ref=" + fixtureCommitShort,
			wantText: "full 40-character hexadecimal commit",
		},
		{
			name:     "branch name is not a commit",
			input:    "git://github.com/owner/repo.git?ref=main",
			wantText: "full 40-character hexadecimal commit",
		},
		{
			name: "duplicate ref",
			input: "git://github.com/owner/repo.git?ref=" + fixtureCommit +
				"&ref=" + fixtureCommit,
			wantText: "must appear exactly once",
		},
		{
			name:     "unsupported query field",
			input:    "git://github.com/owner/repo.git?ref=" + fixtureCommit + "&depth=1",
			wantText: "only ref is allowed",
		},
		{
			name:     "missing repository path",
			input:    "git://github.com?ref=" + fixtureCommit,
			wantText: "require a repository path below the host",
		},
		{
			name:     "absolute entry path",
			input:    "git://github.com/owner/repo.git?ref=" + fixtureCommit + "#/charts/mod",
			wantText: "must be repository-relative",
		},
		{
			name:     "entry above repository root",
			input:    "git://github.com/owner/repo.git?ref=" + fixtureCommit + "#../mod",
			wantText: "must not traverse above the repository root",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			g := NewWithT(t)

			_, err := Parse(tc.input)

			g.Expect(err).To(HaveOccurred())
			g.Expect(errors.Is(err, moduleerrors.ErrInvalidSourceInput)).To(BeTrue())
			g.Expect(err.Error()).To(ContainSubstring(tc.wantText))
		})
	}
}

// TestParseBlankAndUnsupportedLocations proves blank locators and
// unsupported schemes are input failures.
func TestParseBlankAndUnsupportedLocations(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		input    string
		wantText string
	}{
		{name: "empty", input: "", wantText: "must not be blank"},
		{name: "whitespace", input: "   ", wantText: "must not be blank"},
		{name: "http scheme", input: "https://github.com/owner/repo.git", wantText: "not supported"},
		{name: "s3 scheme", input: "s3://bucket/module", wantText: "not supported"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			g := NewWithT(t)

			_, err := Parse(tc.input)

			g.Expect(err).To(HaveOccurred())
			g.Expect(errors.Is(err, moduleerrors.ErrInvalidSourceInput)).To(BeTrue())
			g.Expect(err.Error()).To(ContainSubstring(tc.wantText))
		})
	}
}

// TestParseRejectsCredentialsWithoutEcho proves credentialed locators
// are rejected across all schemes and the public message never echoes
// the userinfo, reporting the nonsecret placeholder instead.
func TestParseRejectsCredentialsWithoutEcho(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		input string
	}{
		{name: "image", input: "image://user:secret@quay.io/org/repo:tag"},
		{name: "git", input: "git://user:secret@github.com/owner/repo.git?ref=" + fixtureCommit},
		{name: "fs", input: "fs://user:secret@/opt/mod"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			g := NewWithT(t)

			_, err := Parse(tc.input)

			g.Expect(err).To(HaveOccurred())
			g.Expect(errors.Is(err, moduleerrors.ErrInvalidSourceInput)).To(BeTrue())
			g.Expect(err.Error()).To(ContainSubstring(invalidLocationDisplay),
				"rejected credentials must surface the nonsecret placeholder")
			g.Expect(err.Error()).NotTo(ContainSubstring("user"))
			g.Expect(err.Error()).NotTo(ContainSubstring("secret"))
		})
	}
}

// TestParseRejectsSecretQueryDataWithoutEcho proves rejected query
// data never reaches the public message: the safe display identity
// keeps the scheme, authority, and path but drops the query.
func TestParseRejectsSecretQueryDataWithoutEcho(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	_, err := Parse("git://github.com/owner/repo.git?ref=" +
		fixtureCommit + "&token=supersecret")

	g.Expect(err).To(HaveOccurred())
	g.Expect(errors.Is(err, moduleerrors.ErrInvalidSourceInput)).To(BeTrue())
	g.Expect(err.Error()).To(ContainSubstring("git://github.com/owner/repo.git"))
	g.Expect(err.Error()).NotTo(ContainSubstring("supersecret"),
		"the rejected query value must never be echoed")
}

// TestParseMalformedURIsUsePlaceholder proves locators that cannot be
// parsed safely report the nonsecret placeholder rather than raw
// bytes.
func TestParseMalformedURIsUsePlaceholder(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		input string
	}{
		{name: "malformed escape", input: "image://quay.io/org/repo%2"},
		{name: "opaque malformed escape", input: "fs:./bad%zz"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			g := NewWithT(t)

			_, err := Parse(tc.input)

			g.Expect(err).To(HaveOccurred())
			g.Expect(err.Error()).To(ContainSubstring(invalidLocationDisplay))
		})
	}
}

// TestGitLocatorCanonicalConstruction proves the canonical git://
// spelling: lowercase commit, single ref query field, escaped entry
// path, and no fragment for the repository root.
func TestGitLocatorCanonicalConstruction(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		repository string
		commit     string
		entry      string
		want       string
	}{
		{
			name:       "entry",
			repository: "https://github.com/owner/repo.git",
			commit:     fixtureCommitUpper,
			entry:      "charts/mod",
			want: "git://github.com/owner/repo.git?ref=" +
				fixtureCommit + "#charts/mod",
		},
		{
			name:       "root",
			repository: "https://github.com/owner/repo.git",
			commit:     fixtureCommit,
			entry:      "",
			want:       "git://github.com/owner/repo.git?ref=" + fixtureCommit,
		},
		{
			name:       "entry with space is escaped",
			repository: "https://gitlab.example.com:8443/owner/repo.git",
			commit:     fixtureCommit,
			entry:      "dir name",
			want: "git://gitlab.example.com:8443/owner/repo.git?ref=" +
				fixtureCommit + "#dir%20name",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			g := NewWithT(t)

			locator, err := GitLocator(tc.repository, tc.commit, tc.entry)

			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(locator).To(Equal(tc.want))
		})
	}
}

// TestGitLocatorRejections proves canonical construction validates its
// inputs without echoing repository values.
func TestGitLocatorRejections(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		repository string
		commit     string
		entry      string
		wantText   string
	}{
		{
			name:       "non https repository",
			repository: "http://github.com/owner/repo.git",
			commit:     fixtureCommit,
			entry:      "",
			wantText:   "must be an HTTPS URL",
		},
		{
			name:       "credentialed repository is not echoed",
			repository: "https://user:secret@github.com/owner/repo.git",
			commit:     fixtureCommit,
			entry:      "",
			wantText:   "must not carry credentials",
		},
		{
			name:       "short commit",
			repository: "https://github.com/owner/repo.git",
			commit:     fixtureCommitShort,
			entry:      "",
			wantText:   "full 40-character hexadecimal SHA",
		},
		{
			name:       "absolute entry",
			repository: "https://github.com/owner/repo.git",
			commit:     fixtureCommit,
			entry:      "/charts/mod",
			wantText:   "must be repository-relative",
		},
		{
			name:       "entry above root",
			repository: "https://github.com/owner/repo.git",
			commit:     fixtureCommit,
			entry:      "../mod",
			wantText:   "must not traverse above the repository root",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			g := NewWithT(t)

			_, err := GitLocator(tc.repository, tc.commit, tc.entry)

			g.Expect(err).To(HaveOccurred())
			g.Expect(errors.Is(err, moduleerrors.ErrInvalidSourceInput)).To(BeTrue())
			g.Expect(err.Error()).To(ContainSubstring(tc.wantText))
			g.Expect(err.Error()).NotTo(ContainSubstring("secret"))
		})
	}
}

// TestNewGitReferenceRoundTrip proves a reference built from
// provenance metadata parses back to identical fields and carries the
// canonical locator as its display identity.
func TestNewGitReferenceRoundTrip(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	ref, err := NewGitReference(
		"https://github.com/owner/repo.git",
		fixtureCommitUpper,
		"charts/mod",
	)

	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(ref.Kind()).To(Equal(KindGit))
	g.Expect(ref.Repository()).To(Equal("https://github.com/owner/repo.git"))
	g.Expect(ref.Commit()).To(Equal(fixtureCommit))
	g.Expect(ref.EntryPath()).To(Equal("charts/mod"))
	g.Expect(ref.Display()).To(Equal(
		"git://github.com/owner/repo.git?ref=" + fixtureCommit + "#charts/mod"))
}

// TestValidateImageProvenance proves provenance metadata checks
// separate absent metadata from malformed values and never echo the
// rejected input.
func TestValidateImageProvenance(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		repository string
		commit     string
		want       error
		wantText   string
	}{
		{
			name:       "valid",
			repository: "https://github.com/owner/repo.git",
			commit:     fixtureCommit,
		},
		{
			name:       "missing repository",
			repository: "",
			commit:     fixtureCommit,
			want:       moduleerrors.ErrSourceMetadataMissing,
			wantText:   "git.url and git.commit",
		},
		{
			name:       "missing commit",
			repository: "https://github.com/owner/repo.git",
			commit:     " ",
			want:       moduleerrors.ErrSourceMetadataMissing,
			wantText:   "git.url and git.commit",
		},
		{
			name:       "non https repository",
			repository: "http://github.com/owner/repo.git",
			commit:     fixtureCommit,
			want:       moduleerrors.ErrInvalidSourceInput,
			wantText:   "must be an HTTPS URL",
		},
		{
			name:       "short commit",
			repository: "https://github.com/owner/repo.git",
			commit:     fixtureCommitShort,
			want:       moduleerrors.ErrInvalidSourceInput,
			wantText:   "full 40-character hexadecimal commit",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			g := NewWithT(t)

			err := ValidateImageProvenance(tc.repository, tc.commit)

			if tc.want == nil {
				g.Expect(err).NotTo(HaveOccurred())
				return
			}

			g.Expect(err).To(HaveOccurred())
			g.Expect(errors.Is(err, tc.want)).To(BeTrue())
			g.Expect(err.Error()).To(ContainSubstring(tc.wantText))
		})
	}
}
