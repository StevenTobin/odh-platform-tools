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
	"errors"
	"io"
	"io/fs"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
	. "github.com/onsi/gomega"

	moduleerrors "github.com/lburgazzoli/odh-platform-tools/pkg/module/errors"
)

// fixtureCleanFS builds a filesystem view over the fixture's clean
// parent tree without any transport, so filesystem behaviour tests
// stay hermetic and safe to run in parallel.
func fixtureCleanFS(t *testing.T) fs.FS {
	t.Helper()

	return fixtureCommitFS(t, newFixtureRepository(t).parent)
}

// fixtureMixedFS builds a filesystem view over the fixture's HEAD
// tree, which adds unsupported entries beside supported content.
func fixtureMixedFS(t *testing.T) fs.FS {
	t.Helper()

	return fixtureCommitFS(t, newFixtureRepository(t).head)
}

// fixtureCommitFS builds a filesystem view over one fixture commit.
func fixtureCommitFS(t *testing.T, commit string) fs.FS {
	t.Helper()

	g := NewWithT(t)

	fixture := newFixtureRepository(t)

	commitObject, err := object.GetCommit(fixture.storer, plumbing.NewHash(commit))
	g.Expect(err).NotTo(HaveOccurred())

	tree, err := commitObject.Tree()
	g.Expect(err).NotTo(HaveOccurred())

	return newTreeFS(
		fixture.storer,
		tree,
		fixtureRepositoryURL,
		commit,
		commitObject.Committer.When,
	)
}

// TestTreeFSPassesFSTest proves the committed tree satisfies the
// standard io/fs contract over ordinary files, executable files, and
// nested directories.
func TestTreeFSPassesFSTest(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	filesystem := fixtureCleanFS(t)

	g.Expect(fstest.TestFS(
		filesystem,
		"README.md",
		"module/definition.yaml",
		"module/chart/Chart.yaml",
		"module/chart/scripts/run.sh",
		"module/docs/guide.md",
	)).To(Succeed())
}

// TestTreeFSEnumeratesDirectoriesAndSiblings proves directory
// enumeration works across the whole committed tree, including
// sibling directories, sorted by name.
func TestTreeFSEnumeratesDirectoriesAndSiblings(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	filesystem := fixtureMixedFS(t)

	root, err := fs.ReadDir(filesystem, ".")
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(dirNames(root)).To(Equal([]string{"README.md", "module", "unsupported"}))

	module, err := fs.ReadDir(filesystem, "module")
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(dirNames(module)).To(Equal([]string{"chart", "definition.yaml", "docs"}))

	chart, err := fs.ReadDir(filesystem, "module/chart")
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(dirNames(chart)).To(Equal([]string{"Chart.yaml", "scripts"}))
	g.Expect(chart[0].Type()).To(BeZero(), "Chart.yaml is a regular file")
	g.Expect(chart[1].IsDir()).To(BeTrue())

	unsupported, err := fs.ReadDir(filesystem, "unsupported")
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(dirNames(unsupported)).To(Equal([]string{"dep", "link", "pointer.bin"}))
}

// dirNames renders a listing as sorted names.
func dirNames(entries []fs.DirEntry) []string {
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}

	return names
}

// TestTreeFSOpenReturnsReadDirFile proves opened directories follow
// the fs.ReadDirFile contract: enumeration works, reads fail.
func TestTreeFSOpenReturnsReadDirFile(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	filesystem := fixtureCleanFS(t)

	directory, err := filesystem.Open(".")
	g.Expect(err).NotTo(HaveOccurred())
	defer directory.Close() //nolint:errcheck // read-only view

	readDirFile, ok := directory.(fs.ReadDirFile)
	g.Expect(ok).To(BeTrue(), "opened directories must implement fs.ReadDirFile")

	entries, err := readDirFile.ReadDir(-1)
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(dirNames(entries)).To(Equal([]string{"README.md", "module"}))

	_, err = readDirFile.ReadDir(-1)
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(readDirFile.ReadDir(-1)).To(BeEmpty())

	_, err = readDirFile.ReadDir(1)
	g.Expect(err).To(MatchError(io.EOF))

	_, err = directory.Read(make([]byte, 1))
	g.Expect(err).To(HaveOccurred())
}

// TestTreeFSReadsFilesAndPreservesExecutableContent proves ordinary
// and executable file contents survive acquisition byte for byte
// with their mode distinctions.
func TestTreeFSReadsFilesAndPreservesExecutableContent(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	filesystem := fixtureMixedFS(t)

	script, err := fs.ReadFile(filesystem, "module/chart/scripts/run.sh")
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(string(script)).To(Equal(fixtureRunScript))

	scriptInfo, err := fs.Stat(filesystem, "module/chart/scripts/run.sh")
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(scriptInfo.Mode().Perm()).To(Equal(fs.FileMode(0o555)))
	g.Expect(scriptInfo.IsDir()).To(BeFalse())
	g.Expect(scriptInfo.Size()).To(Equal(int64(len(fixtureRunScript))))

	readme, err := fs.ReadFile(filesystem, "README.md")
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(string(readme)).To(Equal(fixtureReadmeV2))

	readmeInfo, err := fs.Stat(filesystem, "README.md")
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(readmeInfo.Mode().Perm()).To(Equal(fs.FileMode(0o444)))

	definition, err := fs.ReadFile(filesystem, "module/definition.yaml")
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(string(definition)).To(Equal(fixtureDefinition))

	info, err := fs.Stat(filesystem, "module")
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(info.IsDir()).To(BeTrue())
	g.Expect(info.Name()).To(Equal("module"))
}

// TestTreeFSMissingPathsAreSourceInputFailures proves paths missing
// inside an acquired tree are source-input failures that keep the
// fs.ErrNotExist classification.
func TestTreeFSMissingPathsAreSourceInputFailures(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	filesystem := fixtureMixedFS(t)

	missing := []string{"missing", "module/missing", "module/chart/missing/deeper"}
	for _, name := range missing {
		_, err := filesystem.Open(name)
		g.Expect(err).To(HaveOccurred(), "Open(%q)", name)
		g.Expect(errors.Is(err, moduleerrors.ErrInvalidSourceInput)).To(BeTrue(), "Open(%q)", name)
		g.Expect(errors.Is(err, fs.ErrNotExist)).To(BeTrue(), "Open(%q)", name)

		_, err = fs.Stat(filesystem, name)
		g.Expect(err).To(HaveOccurred(), "Stat(%q)", name)
		g.Expect(errors.Is(err, moduleerrors.ErrInvalidSourceInput)).To(BeTrue(), "Stat(%q)", name)
		g.Expect(errors.Is(err, fs.ErrNotExist)).To(BeTrue(), "Stat(%q)", name)

		_, err = fs.ReadDir(filesystem, name)
		g.Expect(err).To(HaveOccurred(), "ReadDir(%q)", name)
		g.Expect(errors.Is(err, moduleerrors.ErrInvalidSourceInput)).To(BeTrue(), "ReadDir(%q)", name)
	}

	_, err := fs.ReadDir(filesystem, "module/definition.yaml")
	g.Expect(err).To(HaveOccurred())
	g.Expect(errors.Is(err, moduleerrors.ErrInvalidSourceInput)).To(BeTrue())

	_, err = filesystem.Open("module/definition.yaml/deeper")
	g.Expect(err).To(HaveOccurred())
	g.Expect(errors.Is(err, moduleerrors.ErrInvalidSourceInput)).To(BeTrue())
	g.Expect(err.Error()).To(ContainSubstring("does not name a directory"))
}

// TestTreeFSRejectsInvalidPathsAndEscapeAttempts proves names
// outside the io/fs path rules are rejected, which is how escape
// from the tree root is prevented.
func TestTreeFSRejectsInvalidPathsAndEscapeAttempts(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	filesystem := fixtureMixedFS(t)

	invalid := []string{"", "..", "/etc/passwd", "module/../README.md", "a/./b", "a//b"}
	for _, name := range invalid {
		_, err := filesystem.Open(name)
		g.Expect(err).To(HaveOccurred(), "Open(%q)", name)
		g.Expect(errors.Is(err, moduleerrors.ErrInvalidSourceInput)).To(BeTrue(), "Open(%q)", name)
		g.Expect(errors.Is(err, fs.ErrInvalid)).To(BeTrue(), "Open(%q)", name)

		_, err = fs.Stat(filesystem, name)
		g.Expect(err).To(HaveOccurred(), "Stat(%q)", name)
		g.Expect(errors.Is(err, fs.ErrInvalid)).To(BeTrue(), "Stat(%q)", name)

		_, err = fs.ReadDir(filesystem, name)
		g.Expect(err).To(HaveOccurred(), "ReadDir(%q)", name)
		g.Expect(errors.Is(err, fs.ErrInvalid)).To(BeTrue(), "ReadDir(%q)", name)
	}
}

// TestTreeFSUnsupportedEntriesFailOnlyWhenAccessed proves accessed
// symlinks, submodule gitlinks, and LFS pointers fail clearly with
// support-boundary diagnostics, while the same entries elsewhere
// never fail enumerations or unrelated reads.
func TestTreeFSUnsupportedEntriesFailOnlyWhenAccessed(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	filesystem := fixtureMixedFS(t)

	// Enumerations that merely list unsupported entries keep working.
	_, err := fs.ReadDir(filesystem, ".")
	g.Expect(err).NotTo(HaveOccurred())

	entries, err := fs.ReadDir(filesystem, "unsupported")
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(dirNames(entries)).To(HaveLen(3))

	// Unrelated subtrees keep working while unsupported content sits
	// elsewhere in the same tree.
	content, err := fs.ReadFile(filesystem, "module/definition.yaml")
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(string(content)).To(Equal(fixtureDefinition))

	// Accessed symbolic links fail clearly.
	_, err = filesystem.Open("unsupported/link")
	g.Expect(err).To(HaveOccurred())
	g.Expect(errors.Is(err, moduleerrors.ErrInvalidSourceInput)).To(BeTrue())
	g.Expect(err.Error()).To(ContainSubstring("symbolic link"))

	// Accessed submodule gitlinks fail clearly.
	_, err = fs.Stat(filesystem, "unsupported/dep")
	g.Expect(err).To(HaveOccurred())
	g.Expect(errors.Is(err, moduleerrors.ErrInvalidSourceInput)).To(BeTrue())
	g.Expect(err.Error()).To(ContainSubstring("submodule"))

	// Accessed LFS pointers fail clearly on content access; their
	// blob metadata stays statable.
	_, err = fs.ReadFile(filesystem, "unsupported/pointer.bin")
	g.Expect(err).To(HaveOccurred())
	g.Expect(errors.Is(err, moduleerrors.ErrInvalidSourceInput)).To(BeTrue())
	g.Expect(err.Error()).To(ContainSubstring("LFS"))

	info, err := fs.Stat(filesystem, "unsupported/pointer.bin")
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(info.Size()).To(Equal(int64(len(fixtureLFSPointer))))
}

// TestTreeFSIsSafeForConcurrentReads proves the in-memory view
// supports concurrent readers without shared mutable tree state.
func TestTreeFSIsSafeForConcurrentReads(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	filesystem := fixtureMixedFS(t)

	reads := []string{
		"README.md",
		"module/definition.yaml",
		"module/chart/Chart.yaml",
		"module/chart/scripts/run.sh",
		"module/docs/guide.md",
	}

	var group sync.WaitGroup
	failures := make(chan error, len(reads)*4)

	for worker := 0; worker < 4; worker++ {
		group.Add(1)

		go func() {
			defer group.Done()

			for _, name := range reads {
				if _, err := fs.ReadFile(filesystem, name); err != nil {
					failures <- err

					return
				}
			}

			if _, err := fs.ReadDir(filesystem, "module"); err != nil {
				failures <- err
			}
		}()
	}

	group.Wait()
	close(failures)

	for failure := range failures {
		g.Expect(failure).NotTo(HaveOccurred())
	}
}
