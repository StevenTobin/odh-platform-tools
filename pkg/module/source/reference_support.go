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
	"fmt"
	"net/url"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	moduleerrors "github.com/lburgazzoli/odh-platform-tools/pkg/module/errors"
)

// uriSchemePattern matches an explicit scheme:// prefix, the marker of
// an authority-carrying URI input.
var uriSchemePattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.\-]*://`)

// fsSchemePrefix introduces the filesystem scheme spellings whose
// authority-less forms are still URI inputs.
const fsSchemePrefix = "fs:"

// invalidLocationDisplay is the nonsecret placeholder reported for a
// rejected locator whose bytes cannot be shown safely.
const invalidLocationDisplay = "<invalid-source-location>"

// Entry path validation failures: plain errors so public messages stay
// positional and never echo the rejected fragment bytes.
var (
	errEntryAbsolute = errors.New(
		"the entry path must be repository-relative, not absolute")
	errEntryAboveRoot = errors.New(
		"the entry path must not traverse above the repository root")
)

// commitPattern matches a full 40-character hexadecimal Git SHA-1
// commit; ref names are never guessed.
var commitPattern = regexp.MustCompile(`^[0-9a-fA-F]{40}$`)

// isURIInput reports whether a locator is a URI input rather than a
// literal filesystem path: an explicit scheme:// form, or one of the
// supported fs:/, fs:./ and fs:../ spellings. Scheme matching is
// case-insensitive; every other byte sequence is a literal path.
func isURIInput(locator string) bool {
	if uriSchemePattern.MatchString(locator) {
		return true
	}

	if len(locator) < len(fsSchemePrefix) ||
		!strings.EqualFold(locator[:len(fsSchemePrefix)], fsSchemePrefix) {
		return false
	}

	rest := locator[len(fsSchemePrefix):]

	return strings.HasPrefix(rest, "/") ||
		strings.HasPrefix(rest, "./") ||
		strings.HasPrefix(rest, "../")
}

// parseURI parses an already-classified URI input with net/url and
// dispatches on the supported schemes.
func parseURI(locator string) (Reference, error) {
	parsed, err := url.Parse(locator)
	if err != nil {
		return Reference{}, invalidInput(locator,
			"the locator is not a valid URI; escape sequences are malformed")
	}
	if parsed.User != nil {
		return Reference{}, invalidInput(locator,
			"credentials are not supported; source locations must be anonymous")
	}

	switch parsed.Scheme {
	case "fs":
		return parseFilesystemURI(locator, parsed)
	case "image":
		return parseImageURI(locator, parsed)
	case "git":
		return parseGitURI(locator, parsed)
	default:
		return Reference{}, invalidInput(locator,
			"scheme %q is not supported; supported schemes are fs, image and git",
			parsed.Scheme)
	}
}

// parseFilesystemURI parses an fs: URI input. Explicit fs: always
// means the caller's operating-system filesystem: authorities,
// queries, and fragments are rejected, and the decoded path becomes
// native path bytes.
func parseFilesystemURI(locator string, parsed *url.URL) (Reference, error) {
	if parsed.Host != "" {
		return Reference{}, invalidInput(locator,
			"fs locations must not carry an authority; "+
				"use fs:///absolute/path or fs:./relative/path")
	}
	if parsed.RawQuery != "" {
		return Reference{}, invalidInput(locator,
			"query fields are not supported on fs locations")
	}
	if parsed.Fragment != "" || parsed.RawFragment != "" {
		return Reference{}, invalidInput(locator,
			"fragments are not supported on fs locations")
	}

	decoded := parsed.Path
	if parsed.Opaque != "" {
		// Rootless fs spellings keep their path opaque in net/url;
		// decode it exactly once here.
		unescaped, err := url.PathUnescape(parsed.Opaque)
		if err != nil {
			return Reference{}, invalidInput(locator,
				"the locator is not a valid URI; escape sequences are malformed")
		}
		decoded = unescaped
	}
	if decoded == "" {
		return Reference{}, invalidInput(locator,
			"the fs location path must not be blank")
	}

	return Reference{
		kind:           KindFilesystem,
		display:        locator,
		filesystemPath: filepath.FromSlash(decoded),
	}, nil
}

// parseImageURI parses an image: URI input. The registry reference is
// preserved exactly as authored apart from the removed scheme and
// fragment; tags are never rewritten into digests.
func parseImageURI(locator string, parsed *url.URL) (Reference, error) {
	if parsed.Host == "" {
		return Reference{}, invalidInput(locator,
			"image locations require a registry authority")
	}
	if parsed.RawQuery != "" {
		return Reference{}, invalidInput(locator,
			"query fields are not supported on image locations")
	}

	repositoryPath := parsed.EscapedPath()
	if repositoryPath == "" || repositoryPath == "/" {
		return Reference{}, invalidInput(locator,
			"image locations require a repository path below the registry")
	}

	entry, err := normalizeEntry(parsed.Fragment)
	if err != nil {
		return Reference{}, invalidInput(locator, "%s", err)
	}

	return Reference{
		kind:           KindImage,
		display:        locator,
		imageReference: parsed.Host + repositoryPath,
		entryPath:      entry,
	}, nil
}

// parseGitURI parses a git: URI input: an HTTPS repository locator
// with an explicit full-SHA commit in the single supported ref query
// field and a repository-relative selected entry path.
func parseGitURI(locator string, parsed *url.URL) (Reference, error) {
	if parsed.Host == "" {
		return Reference{}, invalidInput(locator,
			"git locations require a repository host")
	}
	if parsed.Path == "" || parsed.Path == "/" {
		return Reference{}, invalidInput(locator,
			"git locations require a repository path below the host")
	}

	values, err := url.ParseQuery(parsed.RawQuery)
	if err != nil {
		return Reference{}, invalidInput(locator,
			"the git locator query is malformed")
	}
	for field := range values {
		if field != "ref" {
			return Reference{}, invalidInput(locator,
				"query field %q is not supported; only ref is allowed", field)
		}
	}

	refs := values["ref"]
	if len(refs) == 0 {
		return Reference{}, invalidInput(locator,
			"git locations require an explicit commit in the ref query field")
	}
	if len(refs) > 1 {
		return Reference{}, invalidInput(locator,
			"the ref query field must appear exactly once")
	}

	commit, err := normalizeCommit(refs[0])
	if err != nil {
		return Reference{}, invalidInput(locator,
			"the ref query field must carry a full 40-character hexadecimal commit")
	}

	entry, err := normalizeEntry(parsed.Fragment)
	if err != nil {
		return Reference{}, invalidInput(locator, "%s", err)
	}

	return Reference{
		kind:       KindGit,
		display:    locator,
		repository: "https://" + parsed.Host + parsed.EscapedPath(),
		commit:     commit,
		entryPath:  entry,
	}, nil
}

// GitLocator renders the canonical git:// locator for an HTTPS
// repository URL, an exact commit, and a repository-relative entry
// path. An empty entry omits the fragment and selects the repository
// root. Malformed inputs are rejected with
// moduleerrors.ErrInvalidSourceInput.
func GitLocator(
	repository string,
	commit string,
	entry string,
) (string, error) {
	repositoryURL, err := parseRepositoryURL(repository)
	if err != nil {
		return "", moduleerrors.New(moduleerrors.ErrInvalidSourceInput,
			"invalid git source location: "+err.Error())
	}

	normalizedCommit, err := normalizeCommit(commit)
	if err != nil {
		return "", moduleerrors.New(moduleerrors.ErrInvalidSourceInput,
			"invalid git source location: "+
				"the commit must be a full 40-character hexadecimal SHA")
	}

	normalizedEntry, err := normalizeEntry(entry)
	if err != nil {
		return "", moduleerrors.New(moduleerrors.ErrInvalidSourceInput,
			"invalid git source location: "+err.Error())
	}

	locator := &url.URL{
		Scheme:   "git",
		Host:     repositoryURL.Host,
		Path:     repositoryURL.Path,
		RawPath:  repositoryURL.RawPath,
		RawQuery: url.Values{"ref": []string{normalizedCommit}}.Encode(),
	}
	if normalizedEntry != "" {
		locator.Fragment = normalizedEntry
	}

	return locator.String(), nil
}

// NewGitReference builds a validated Git reference from provenance
// metadata: an HTTPS repository URL, a full 40-character hexadecimal
// commit, and a repository-relative entry path (empty selects the
// repository root). The reference's display identity is the canonical
// locator spelling.
func NewGitReference(
	repository string,
	commit string,
	entry string,
) (Reference, error) {
	locator, err := GitLocator(repository, commit, entry)
	if err != nil {
		return Reference{}, err
	}

	return Parse(locator)
}

// ValidateImageProvenance checks image provenance metadata before any
// retrieval. Both values must be present — a missing value is
// moduleerrors.ErrSourceMetadataMissing — and well formed: an
// anonymous HTTPS repository URL and a full 40-character hexadecimal
// commit, otherwise moduleerrors.ErrInvalidSourceInput. Rejected
// values are never echoed.
func ValidateImageProvenance(repository string, commit string) error {
	if strings.TrimSpace(repository) == "" || strings.TrimSpace(commit) == "" {
		return moduleerrors.New(moduleerrors.ErrSourceMetadataMissing,
			"image provenance metadata is missing: "+
				"git.url and git.commit labels must both carry a value")
	}

	if _, err := parseRepositoryURL(repository); err != nil {
		return moduleerrors.New(moduleerrors.ErrInvalidSourceInput,
			"invalid image provenance: "+err.Error())
	}

	if _, err := normalizeCommit(commit); err != nil {
		return moduleerrors.New(moduleerrors.ErrInvalidSourceInput,
			"invalid image provenance: "+
				"the git.commit label must be a full 40-character hexadecimal commit")
	}

	return nil
}

// parseRepositoryURL validates a Git repository URL: an anonymous
// HTTPS URL with a host and a repository path. The parsed value is
// never echoed in its error messages.
func parseRepositoryURL(repository string) (*url.URL, error) {
	parsed, err := url.Parse(repository)
	if err != nil {
		return nil, errors.New(
			"the git repository URL is malformed")
	}

	if parsed.User != nil {
		return nil, errors.New(
			"the git repository URL must not carry credentials")
	}
	if parsed.Scheme != "https" || parsed.Host == "" || parsed.Path == "" || parsed.Path == "/" {
		return nil, errors.New(
			"the git repository URL must be an HTTPS URL with a host and a repository path")
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, errors.New(
			"the git repository URL must not carry a query or fragment")
	}

	return parsed, nil
}

// normalizeCommit validates a Git commit as a full 40-character
// hexadecimal SHA-1 and returns its lowercase spelling. Ref names are
// never guessed or resolved.
func normalizeCommit(commit string) (string, error) {
	if !commitPattern.MatchString(commit) {
		return "", errors.New(
			"the commit must be a full 40-character hexadecimal SHA")
	}

	return strings.ToLower(commit), nil
}

// normalizeEntry validates and lexically cleans a repository-relative
// entry path: no leading slash, no traversal above the repository
// root, and a single clean pass that keeps ../ movement within the
// repository. The empty value selects the root.
func normalizeEntry(entry string) (string, error) {
	if entry == "" {
		return "", nil
	}

	if strings.HasPrefix(entry, "/") {
		return "", errEntryAbsolute
	}

	cleaned := path.Clean(entry)
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", errEntryAboveRoot
	}
	if cleaned == "." {
		return "", nil
	}

	return cleaned, nil
}

// invalidInput builds a moduleerrors.ErrInvalidSourceInput failure
// whose public message carries the locator's safe display identity
// followed by the rejection detail.
func invalidInput(locator string, format string, args ...any) error {
	detail := fmt.Sprintf(format, args...)

	return moduleerrors.New(moduleerrors.ErrInvalidSourceInput,
		fmt.Sprintf("invalid source location %s: %s", rejectedDisplay(locator), detail))
}

// rejectedDisplay returns a safe display identity for a rejected
// locator. Only an authority-carrying URI that parses cleanly, carries
// no credentials, and keeps its path in the authority form is shown
// reduced to scheme, host, and path — query and fragment bytes are
// dropped. Everything else, including every form whose redaction
// cannot be guaranteed, reports the nonsecret placeholder.
func rejectedDisplay(locator string) string {
	parsed, err := url.Parse(locator)
	if err != nil ||
		parsed.User != nil ||
		parsed.Opaque != "" ||
		parsed.Scheme == "" ||
		parsed.Host == "" {
		return invalidLocationDisplay
	}

	return parsed.Scheme + "://" + parsed.Host + parsed.EscapedPath()
}
