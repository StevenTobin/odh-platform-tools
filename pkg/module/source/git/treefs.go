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
	"io/fs"
	"time"

	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/storage"
)

// treeFS exposes a committed Git tree as a read-only fs.FS, fs.StatFS
// and fs.ReadDirFS backed entirely by in-memory objects. Reads never
// touch the network, the disk, subprocesses, or hooks, and never
// mutate the object store.
//
// Path semantics follow io/fs: names are slash-separated, "." is the
// tree root, and invalid names are rejected before any lookup, which
// also prevents escaping the tree root. Ordinary and executable
// files are readable with their exact committed bytes. Entries whose
// content the tool cannot supply — symbolic links, submodule
// gitlinks, and Git LFS pointers needing hydration — enumerate in
// directory listings but fail clearly when accessed, so unsupported
// entries elsewhere in the tree never fail a request that does not
// touch them.
type treeFS struct {
	storer     storage.Storer
	root       *object.Tree
	repository string
	commit     string
	when       time.Time
}

// Compile-time interface checks.
var (
	_ fs.FS        = (*treeFS)(nil)
	_ fs.StatFS    = (*treeFS)(nil)
	_ fs.ReadDirFS = (*treeFS)(nil)
)

// newTreeFS builds a filesystem view over the root tree of an
// acquired commit. The repository and commit must already be
// validated safe display identities.
func newTreeFS(
	storer storage.Storer,
	root *object.Tree,
	repository string,
	commit string,
	when time.Time,
) *treeFS {
	return &treeFS{
		storer:     storer,
		root:       root,
		repository: repository,
		commit:     commit,
		when:       when,
	}
}

// Open implements fs.FS. Opening a directory returns an fs.
// ReadDirFile whose Read fails; opening an unsupported entry fails
// with a moduleerrors.ErrInvalidSourceInput error carrying a clear
// support-boundary message.
func (f *treeFS) Open(name string) (fs.File, error) {
	if !fs.ValidPath(name) {
		return nil, f.invalidPath("open", name)
	}

	if name == "." {
		return f.openDirectory(".", f.root)
	}

	entry, err := f.resolveEntry("open", name)
	if err != nil {
		return nil, err
	}

	switch entry.Mode {
	case fileModeDir:
		tree, err := f.decodeTree("open", name, entry.Hash)
		if err != nil {
			return nil, err
		}

		return f.openDirectory(name, tree)
	case fileModeRegular, fileModeDeprecated, fileModeExecutable:
		return f.openFile("open", name, entry)
	default:
		return nil, f.unsupportedEntry("open", name, entry)
	}
}

// Stat implements fs.StatFS. Stating an unsupported entry fails like
// opening it; stating a Git LFS pointer succeeds because its blob
// metadata is honest, while reading its content still fails.
func (f *treeFS) Stat(name string) (fs.FileInfo, error) {
	if !fs.ValidPath(name) {
		return nil, f.invalidPath("stat", name)
	}

	if name == "." {
		return f.rootInfo(), nil
	}

	entry, err := f.resolveEntry("stat", name)
	if err != nil {
		return nil, err
	}

	return f.entryInfo("stat", name, entry)
}

// ReadDir implements fs.ReadDirFS. Unsupported entries in the listed
// directory are enumerated like any other entry; only accessing them
// fails.
func (f *treeFS) ReadDir(name string) ([]fs.DirEntry, error) {
	if !fs.ValidPath(name) {
		return nil, f.invalidPath("readdir", name)
	}

	tree := f.root

	if name != "." {
		entry, err := f.resolveEntry("readdir", name)
		if err != nil {
			return nil, err
		}

		switch entry.Mode {
		case fileModeDir:
			tree, err = f.decodeTree("readdir", name, entry.Hash)
			if err != nil {
				return nil, err
			}
		case fileModeRegular, fileModeDeprecated, fileModeExecutable:
			return nil, f.pathNotDirectory("readdir", name)
		default:
			return nil, f.unsupportedEntry("readdir", name, entry)
		}
	}

	return f.listEntries(tree, name), nil
}
