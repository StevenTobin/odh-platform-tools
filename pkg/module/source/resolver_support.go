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
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	moduleerrors "github.com/lburgazzoli/odh-platform-tools/pkg/module/errors"
)

// errBaseNotDirectory and errBaseNotFile report base shape mismatches
// with positional messages; the caller's display identity stays out of
// the detail.
var (
	errBaseNotDirectory = errors.New(
		"the resolved base entry must be a directory to anchor relative paths")
	errBaseNotFile = errors.New(
		"the resolved base entry must be a file to anchor its containing directory")
)

// resolveLocalReference maps a filesystem reference onto the caller's
// operating-system filesystem: the native path is resolved against the
// invocation working directory, its placement is kept for local
// consumers, and the selected file or directory becomes the entry of a
// directory-rooted view. Local symlinks are followed — the local
// filesystem is never forced through the remote unsupported-feature
// policy.
func resolveLocalReference(ref Reference) (Resolved, error) {
	native := ref.FilesystemPath()

	absolute, err := filepath.Abs(native)
	if err != nil {
		return Resolved{}, moduleerrors.New(moduleerrors.ErrInvalidSourceInput,
			"the local source location cannot be resolved to an absolute path",
			moduleerrors.WithCause(err))
	}

	info, err := os.Stat(absolute)
	if err != nil {
		return Resolved{}, moduleerrors.New(moduleerrors.ErrInvalidSourceInput,
			"the local source location does not exist or is not reachable",
			moduleerrors.WithCause(err))
	}

	resolved, err := NewResolved(localView(absolute, info.IsDir()),
		localEntry(absolute, info.IsDir()),
		NewOrigin(ref.Display()))
	if err != nil {
		return Resolved{}, err
	}

	resolved.localPath = absolute

	return resolved, nil
}

// localView roots a local view at the selected directory, or at the
// selected file's parent directory.
func localView(absolute string, isDir bool) fs.FS {
	if isDir {
		return os.DirFS(absolute)
	}

	return os.DirFS(filepath.Dir(absolute))
}

// localEntry selects the root of a directory-rooted view, or the
// selected file's base name within its parent's view.
func localEntry(absolute string, isDir bool) string {
	if isDir {
		return ""
	}

	return filepath.Base(absolute)
}

// parentEntry returns the directory containing a virtual entry; the
// repository root contains itself.
func parentEntry(entry string) string {
	if entry == "" {
		return ""
	}

	parent := path.Dir(entry)
	if parent == "." {
		return ""
	}

	return parent
}

// validateBaseShape checks that a remote base entry has the shape its
// anchoring role requires: directories anchor ResolveIn, files anchor
// ResolveBeside. The check reads the base's own filesystem only.
func validateBaseShape(base Resolved, fileBase bool) error {
	statFS, ok := base.filesystem.(fs.StatFS)
	if !ok {
		// Without stat support the shape is proven on first access;
		// anchoring stays permissive rather than failing closed on a
		// capability the view does not offer.
		return nil
	}

	target := base.Entry()
	if target == "" {
		target = "."
	}

	info, err := statFS.Stat(target)
	if err != nil {
		return moduleerrors.New(moduleerrors.ErrInvalidSourceInput,
			"the resolved base entry cannot be inspected",
			moduleerrors.WithCause(err))
	}

	if fileBase && info.IsDir() {
		return moduleerrors.New(moduleerrors.ErrInvalidSourceInput,
			errBaseNotFile.Error())
	}
	if !fileBase && !info.IsDir() {
		return moduleerrors.New(moduleerrors.ErrInvalidSourceInput,
			errBaseNotDirectory.Error())
	}

	return nil
}

// joinRemoteEntry resolves a bare auxiliary path against a virtual
// directory base inside an acquired tree. Absolute selections are
// rejected, lexical cleaning keeps ../ movement within the repository,
// and traversal above the root fails.
func joinRemoteEntry(dirBase string, locator string) (string, error) {
	if strings.HasPrefix(locator, "/") {
		return "", moduleerrors.New(moduleerrors.ErrInvalidSourceInput,
			"relative paths must not be absolute; prefix ./ to select a path"+
				" anchored at the base directory")
	}

	joined := path.Join(dirBase, locator)
	if joined == "." {
		return "", nil
	}
	if joined == ".." || strings.HasPrefix(joined, "../") {
		return "", moduleerrors.New(moduleerrors.ErrInvalidSourceInput,
			"the relative path traverses above the repository root")
	}

	return joined, nil
}

// treeKey keys an acquired tree by repository and commit.
func treeKey(repository string, commit string) string {
	return repository + "\x00" + commit
}
