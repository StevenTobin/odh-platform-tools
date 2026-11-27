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

// Package git acquires commit-pinned Git repository content over
// anonymous HTTPS and exposes it as a read-only fs.FS.
//
// Acquisition uses go-git with in-memory object storage: no working
// tree is created, no temporary files are written, no external Git
// command runs, and no ambient Git credentials are read. The exact
// requested commit is fetched and verified — never a branch head,
// tag, or any other commit as a fallback — and its tree is served
// directly from memory. Repository and commit inputs are validated
// through the pkg/module/source contracts before any retrieval, so
// diagnostics never echo credential-bearing locations.
package git

import (
	"context"
	"fmt"
	"io/fs"

	gogit "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/storage/memory"

	moduleerrors "github.com/lburgazzoli/odh-platform-tools/pkg/module/errors"
	"github.com/lburgazzoli/odh-platform-tools/pkg/module/source"
)

// Acquirer retrieves read-only filesystem views of Git repositories
// at exact commits over anonymous HTTPS. The zero value is not
// usable; construct it with NewAcquirer. It is safe for concurrent
// use.
type Acquirer struct {
	fetcher Fetcher
}

// NewAcquirer returns an acquirer using the injected fetch seam, or
// the default go-git anonymous HTTPS fetcher when no seam is
// supplied. Nil options are ignored.
func NewAcquirer(opts ...AcquirerOption) *Acquirer {
	options := AcquirerOptions{}.preset()

	for _, opt := range opts {
		if opt != nil {
			opt.ApplyTo(&options)
		}
	}

	return &Acquirer{
		fetcher: options.Fetcher,
	}
}

// Tree acquires the repository tree at the exact commit and returns
// it as a read-only fs.FS. The repository must be an anonymous HTTPS
// URL and the commit a full 40-character hexadecimal SHA, as enforced
// by the source contract; failures to honor those shapes are
// moduleerrors.ErrInvalidSourceInput. Retrieval failures — network,
// transport, authentication, unsupported exact-commit fetch, or a
// commit the remote does not have — are moduleerrors.
// ErrSourceAcquisition, and cancellation or deadline causes stay
// discoverable with errors.Is. Nothing is ever written to disk.
func (a *Acquirer) Tree(
	ctx context.Context,
	repository string,
	commit string,
) (fs.FS, error) {
	reference, err := source.NewGitReference(repository, commit, "")
	if err != nil {
		return nil, err
	}

	repository = reference.Repository()
	commit = reference.Commit()

	if err := ctx.Err(); err != nil {
		return nil, classifyFetchFailure(err, repository, commit)
	}

	storer := memory.NewStorage()

	repo, err := gogit.Init(storer, nil)
	if err != nil {
		return nil, moduleerrors.New(moduleerrors.ErrSourceAcquisition,
			fmt.Sprintf("preparing the in-memory object store for %s failed", repository),
			moduleerrors.WithCause(err))
	}

	if err := a.fetcher.Fetch(ctx, repo, repository, commit); err != nil {
		return nil, classifyFetchFailure(err, repository, commit)
	}

	commitHash := plumbing.NewHash(commit)

	commitObject, err := repo.CommitObject(commitHash)
	if err != nil {
		return nil, moduleerrors.New(moduleerrors.ErrSourceAcquisition,
			fmt.Sprintf("commit %s was not retrievable from %s", commit, repository),
			moduleerrors.WithCause(err))
	}

	if commitObject.Hash != commitHash {
		return nil, moduleerrors.New(moduleerrors.ErrSourceAcquisition,
			fmt.Sprintf("%s did not return the requested commit %s", repository, commit))
	}

	tree, err := commitObject.Tree()
	if err != nil {
		return nil, moduleerrors.New(moduleerrors.ErrSourceAcquisition,
			fmt.Sprintf("the tree of commit %s in %s was not retrievable", commit, repository),
			moduleerrors.WithCause(err))
	}

	return newTreeFS(
		storer,
		tree,
		repository,
		commit,
		commitObject.Committer.When,
	), nil
}

// TreeFunc adapts an acquirer to the source.GitTreeFunc contract:
// the returned function acquires exact-commit trees with the same
// options the acquirer was built with.
func TreeFunc(opts ...AcquirerOption) source.GitTreeFunc {
	acquirer := NewAcquirer(opts...)

	return acquirer.Tree
}

// Fetcher is the acquisition seam: it populates repo's in-memory
// object store with every object reachable from commit in
// repository. The default implementation performs an anonymous
// HTTPS go-git fetch with an exact-SHA refspec; tests inject stubs
// to exercise transport-level behaviour hermetically.
type Fetcher interface {
	Fetch(
		ctx context.Context,
		repo *gogit.Repository,
		repository string,
		commit string,
	) error
}
