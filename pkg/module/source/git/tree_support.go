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
	"fmt"

	gogit "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/config"
	"github.com/go-git/go-git/v5/plumbing/transport"

	moduleerrors "github.com/lburgazzoli/odh-platform-tools/pkg/module/errors"
)

const (
	// remoteName is the single remote the acquisition repository
	// is configured with.
	remoteName = "origin"

	// acquiredRefPrefix is the destination namespace for the
	// exact-SHA fetch refspec. The source side is the requested
	// commit itself, so no branch, tag, or HEAD is ever involved.
	acquiredRefPrefix = "refs/odh-platform-tools/acquired/"
)

// httpsFetcher is the default Fetcher: an anonymous HTTPS go-git
// fetch of the exact requested commit into the repository's
// in-memory object store. It never sets an authentication method,
// never disables TLS verification, and never reads ambient Git
// configuration or credentials.
type httpsFetcher struct{}

// Fetch implements Fetcher.
func (httpsFetcher) Fetch(
	ctx context.Context,
	repo *gogit.Repository,
	repository string,
	commit string,
) error {
	if _, err := repo.CreateRemote(&config.RemoteConfig{
		Name: remoteName,
		URLs: []string{repository},
	}); err != nil {
		return fmt.Errorf("configuring remote %s: %w", remoteName, err)
	}

	spec := config.RefSpec(commit + ":" + acquiredRefPrefix + commit)

	err := repo.FetchContext(ctx, &gogit.FetchOptions{
		RemoteName: remoteName,
		RefSpecs:   []config.RefSpec{spec},
		Force:      true,
	})
	if errors.Is(err, gogit.NoErrAlreadyUpToDate) {
		return nil
	}

	return err
}

// classifyFetchFailure wraps a retrieval failure as a
// moduleerrors.ErrSourceAcquisition error. The repository and commit
// were validated by the source contract before the fetch, so they
// are safe display identities: the repository is a credential-free
// HTTPS URL and the commit a full hexadecimal SHA. The raw cause
// stays attached for errors.Is classification, including
// cancellation and deadline identities.
func classifyFetchFailure(err error, repository string, commit string) error {
	switch {
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return moduleerrors.New(moduleerrors.ErrSourceAcquisition,
			fmt.Sprintf("acquiring %s at commit %s was cancelled", repository, commit),
			moduleerrors.WithCause(err))
	case errors.Is(err, gogit.ErrExactSHA1NotSupported):
		return moduleerrors.New(moduleerrors.ErrSourceAcquisition,
			fmt.Sprintf("the server for %s does not support fetching exact commits, "+
				"so commit %s cannot be acquired; fetching a branch or tag instead is not supported",
				repository, commit),
			moduleerrors.WithCause(err))
	case errors.Is(err, transport.ErrAuthenticationRequired),
		errors.Is(err, transport.ErrAuthorizationFailed):
		return moduleerrors.New(moduleerrors.ErrSourceAcquisition,
			fmt.Sprintf("%s requires authentication; only anonymous HTTPS Git repositories are supported",
				repository),
			moduleerrors.WithCause(err))
	default:
		return moduleerrors.New(moduleerrors.ErrSourceAcquisition,
			fmt.Sprintf("acquiring %s at commit %s failed", repository, commit),
			moduleerrors.WithCause(err))
	}
}
