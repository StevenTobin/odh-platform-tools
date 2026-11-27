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

package kustomize

import (
	"errors"
	"fmt"
	"io/fs"
	"path"

	"sigs.k8s.io/kustomize/kyaml/filesys"

	mkfs "github.com/k8s-manifest-kit/renderer-kustomize/pkg/fs"

	moduleerrors "github.com/lburgazzoli/odh-platform-tools/pkg/module/errors"
)

// materializeTree copies a read-only tree into a fresh in-memory
// filesystem addressable by the absolute-style paths kustomize's
// loader roots on, returning the loader root for entry. The whole
// tree is copied, not only the entry subtree: same-repository bases
// above the entry stay reachable under RootOnly restrictions. The
// copy stays entirely in memory; nothing touches the
// operating-system disk.
//
// Unsupported entry kinds — symbolic links, submodule gitlinks,
// unknown Git modes — enumerate in acquired trees but fail on
// access. Copying one would fail the whole materialization on
// entries the render never opens, so they are omitted instead: a
// kustomization referencing such a path fails on the missing copy,
// while unrelated entries cannot break the render. Entries whose
// content the tree cannot supply — Git LFS pointers needing
// hydration — follow the same policy: regular files that fail to
// read with the tree's unsupported-content classification are
// omitted, while genuine acquisition and integrity failures still
// fail the copy.
func materializeTree(
	filesystem fs.FS,
	entry string,
) (filesys.FileSystem, string, error) {
	memory := mkfs.NewMemoryFs()

	err := fs.WalkDir(filesystem, ".", func(
		current string,
		entry fs.DirEntry,
		walkErr error,
	) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		if !entry.Type().IsRegular() {
			return nil
		}

		data, err := fs.ReadFile(filesystem, current)
		if err != nil {
			if unsupportedTreeContent(err) {
				return nil
			}

			return fmt.Errorf("read tree entry %s: %w", current, err)
		}

		return memory.WriteFile("/"+current, data)
	})
	if err != nil {
		return nil, "", err
	}

	root := "/" + path.Clean(entry)

	return memory, root, nil
}

// unsupportedTreeContent reports whether a tree read failed because
// the entry's content cannot be supplied — a Git LFS pointer needing
// hydration — rather than through an acquisition or integrity
// failure: the acquired-tree filesystem classifies such reads as
// invalid source input carrying fs.ErrInvalid, while object failures
// carry the acquisition category and propagate.
func unsupportedTreeContent(err error) bool {
	return errors.Is(err, moduleerrors.ErrInvalidSourceInput) &&
		errors.Is(err, fs.ErrInvalid)
}
