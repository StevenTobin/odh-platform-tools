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
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"

	moduleerrors "github.com/lburgazzoli/odh-platform-tools/pkg/module/errors"
)

// Git file modes the tree filesystem distinguishes.
const (
	fileModeDir        = filemode.Dir
	fileModeRegular    = filemode.Regular
	fileModeDeprecated = filemode.Deprecated
	fileModeExecutable = filemode.Executable
)

// lfsPointerPrefix marks a blob as a Git LFS pointer needing
// hydration; such content is unsupported and fails when read.
const lfsPointerPrefix = "version https://git-lfs"

// errIsDirectory is the failure for reads of directory files and for
// paths that must name a directory but do not.
var errIsDirectory = errors.New("is a directory")

// resolveEntry walks name — already fs.ValidPath and not "." — from
// the tree root and returns the entry it names. Traversal only ever
// follows explicit directory entries, and the fs.ValidPath check in
// the callers already rejected absolute, empty, dot, and dot-dot
// components, so the walk cannot escape the tree root.
func (f *treeFS) resolveEntry(op string, name string) (object.TreeEntry, error) {
	tree := f.root
	components := strings.Split(name, "/")

	for index, component := range components {
		entry, found := findTreeEntry(tree, component)
		if !found {
			return object.TreeEntry{}, f.pathNotExist(op, name)
		}

		if index == len(components)-1 {
			return entry, nil
		}

		if entry.Mode != fileModeDir {
			return object.TreeEntry{}, f.pathNotDirectory(op, name)
		}

		next, err := object.GetTree(f.storer, entry.Hash)
		if err != nil {
			return object.TreeEntry{}, f.objectFailure(op, name, err)
		}

		tree = next
	}

	return object.TreeEntry{}, f.pathNotExist(op, name)
}

// findTreeEntry scans one tree's entries by exact name. A linear
// scan is used rather than go-git's cached lookups so trees are
// never mutated and the filesystem stays safe for concurrent use.
func findTreeEntry(tree *object.Tree, name string) (object.TreeEntry, bool) {
	for index := range tree.Entries {
		if tree.Entries[index].Name == name {
			return tree.Entries[index], true
		}
	}

	return object.TreeEntry{}, false
}

// decodeTree decodes a subtree from the object store.
func (f *treeFS) decodeTree(op string, name string, hash plumbing.Hash) (*object.Tree, error) {
	tree, err := object.GetTree(f.storer, hash)
	if err != nil {
		return nil, f.objectFailure(op, name, err)
	}

	return tree, nil
}

// listEntries returns the name-sorted directory entries of tree,
// skipping entries whose names are not valid fs path components so
// malformed tree data can never leak into path handling.
func (f *treeFS) listEntries(tree *object.Tree, dir string) []fs.DirEntry {
	entries := make([]fs.DirEntry, 0, len(tree.Entries))

	for index := range tree.Entries {
		entry := tree.Entries[index]
		if !validPathComponent(entry.Name) {
			continue
		}

		entries = append(entries, treeDirEntry{
			fsys:  f,
			path:  joinTreePath(dir, entry.Name),
			entry: entry,
		})
	}

	sort.Slice(entries, func(i int, j int) bool {
		return entries[i].Name() < entries[j].Name()
	})

	return entries
}

// openDirectory opens a tree as an fs.ReadDirFile.
func (f *treeFS) openDirectory(name string, tree *object.Tree) (fs.File, error) {
	base := "."
	if name != "." {
		base = path.Base(name)
	}

	return &treeDir{
		info: treeFileInfo{
			name:    base,
			mode:    fs.ModeDir | 0o555,
			modTime: f.when,
		},
		entries: f.listEntries(tree, name),
	}, nil
}

// openFile opens a committed blob as a readable file, rejecting Git
// LFS pointers before any content is handed out.
func (f *treeFS) openFile(op string, name string, entry object.TreeEntry) (fs.File, error) {
	blob, err := object.GetBlob(f.storer, entry.Hash)
	if err != nil {
		return nil, f.objectFailure(op, name, err)
	}

	if err := f.checkLFSPointer(op, name, blob); err != nil {
		return nil, err
	}

	reader, err := blob.Reader()
	if err != nil {
		return nil, f.objectFailure(op, name, err)
	}

	return &treeFile{
		info: treeFileInfo{
			name:    path.Base(name),
			size:    blob.Size,
			mode:    entryFileMode(entry.Mode),
			modTime: f.when,
		},
		reader: reader,
	}, nil
}

// checkLFSPointer fails clearly when the blob is a Git LFS pointer
// whose real content would need hydration.
func (f *treeFS) checkLFSPointer(op string, name string, blob *object.Blob) error {
	prefix := []byte(lfsPointerPrefix)
	if blob.Size < int64(len(prefix)) {
		return nil
	}

	reader, err := blob.Reader()
	if err != nil {
		return f.objectFailure(op, name, err)
	}
	defer reader.Close() //nolint:errcheck // read-only peek of an in-memory object

	peek := make([]byte, len(prefix))
	if _, err := io.ReadFull(reader, peek); err != nil && !errors.Is(err, io.EOF) {
		return f.objectFailure(op, name, err)
	}

	if bytes.Equal(peek, prefix) {
		return f.pathFailure(op, name, fs.ErrInvalid,
			fmt.Sprintf("git source path %q in %s is a Git LFS pointer; "+
				"content requiring LFS hydration is not supported", name, f.location()))
	}

	return nil
}

// entryInfo builds the FileInfo for a resolved entry.
func (f *treeFS) entryInfo(op string, name string, entry object.TreeEntry) (fs.FileInfo, error) {
	switch entry.Mode {
	case fileModeDir:
		return treeFileInfo{
			name:    path.Base(name),
			mode:    fs.ModeDir | 0o555,
			modTime: f.when,
		}, nil
	case fileModeRegular, fileModeDeprecated, fileModeExecutable:
		blob, err := object.GetBlob(f.storer, entry.Hash)
		if err != nil {
			return nil, f.objectFailure(op, name, err)
		}

		return treeFileInfo{
			name:    path.Base(name),
			size:    blob.Size,
			mode:    entryFileMode(entry.Mode),
			modTime: f.when,
		}, nil
	default:
		return nil, f.unsupportedEntry(op, name, entry)
	}
}

// rootInfo returns the FileInfo of the tree root.
func (f *treeFS) rootInfo() fs.FileInfo {
	return treeFileInfo{
		name:    ".",
		mode:    fs.ModeDir | 0o555,
		modTime: f.when,
	}
}

// unsupportedEntry fails an access to an entry whose content the
// tool cannot supply.
func (f *treeFS) unsupportedEntry(op string, name string, entry object.TreeEntry) error {
	reason := fmt.Sprintf("uses the unsupported Git file mode %s", entry.Mode)

	switch entry.Mode {
	case filemode.Symlink:
		reason = "is a symbolic link; symbolic link content is not supported"
	case filemode.Submodule:
		reason = "is a submodule reference (gitlink); submodule content is not supported"
	}

	return f.pathFailure(op, name, fs.ErrInvalid,
		fmt.Sprintf("git source path %q in %s %s", name, f.location(), reason))
}

// location renders the safe acquisition context: the repository was
// validated as a credential-free HTTPS URL and the commit as a full
// hexadecimal SHA before acquisition.
func (f *treeFS) location() string {
	return fmt.Sprintf("%s at commit %s", f.repository, f.commit)
}

// pathNotExist reports a path missing from the acquired tree.
func (f *treeFS) pathNotExist(op string, name string) error {
	return f.pathFailure(op, name, fs.ErrNotExist,
		fmt.Sprintf("git source path %q does not exist in %s", name, f.location()))
}

// pathNotDirectory reports a path that names a non-directory where a
// directory is required.
func (f *treeFS) pathNotDirectory(op string, name string) error {
	return f.pathFailure(op, name, errIsDirectory,
		fmt.Sprintf("git source path %q does not name a directory in %s", name, f.location()))
}

// invalidPath reports a name rejected by io/fs path rules, which is
// also how tree-root escape is prevented.
func (f *treeFS) invalidPath(op string, name string) error {
	return f.pathFailure(op, name, fs.ErrInvalid,
		fmt.Sprintf("git source path %q is not a valid slash-separated relative path", name))
}

// objectFailure reports a failure reading an object the acquisition
// claimed to provide: an integrity problem of the acquisition, not a
// source input problem.
func (f *treeFS) objectFailure(op string, name string, cause error) error {
	return moduleerrors.New(moduleerrors.ErrSourceAcquisition,
		fmt.Sprintf("git source path %q in %s could not be read from the acquired objects",
			name, f.location()),
		moduleerrors.WithCause(&fs.PathError{Op: op, Path: name, Err: cause}))
}

// pathFailure builds a moduleerrors.ErrInvalidSourceInput failure
// whose fs.PathError cause keeps fs.ErrNotExist and fs.ErrInvalid
// classifications working through errors.Is.
func (f *treeFS) pathFailure(op string, name string, cause error, message string) error {
	return moduleerrors.New(moduleerrors.ErrInvalidSourceInput, message,
		moduleerrors.WithCause(&fs.PathError{Op: op, Path: name, Err: cause}))
}

// validPathComponent reports whether a tree entry name is safe to
// expose as one fs path component.
func validPathComponent(name string) bool {
	if name == "" || name == "." || name == ".." {
		return false
	}

	return !strings.ContainsAny(name, "/\\\x00")
}

// joinTreePath renders a child's full path within the tree.
func joinTreePath(dir string, name string) string {
	if dir == "." || dir == "" {
		return name
	}

	return dir + "/" + name
}

// entryFileMode maps Git file modes to read-only fs permission bits.
func entryFileMode(mode filemode.FileMode) fs.FileMode {
	if mode == fileModeExecutable {
		return 0o555
	}

	return 0o444
}

// entryTypeBits maps Git file modes to fs.FileMode type bits.
// Submodules and unknown modes report fs.ModeIrregular: they
// enumerate, but accessing them fails with a support-boundary
// message.
func entryTypeBits(mode filemode.FileMode) fs.FileMode {
	switch mode {
	case fileModeDir:
		return fs.ModeDir
	case filemode.Symlink:
		return fs.ModeSymlink
	case fileModeRegular, fileModeDeprecated, fileModeExecutable:
		return 0
	default:
		return fs.ModeIrregular
	}
}

// treeFileInfo is the fs.FileInfo of a tree entry.
type treeFileInfo struct {
	name    string
	size    int64
	mode    fs.FileMode
	modTime time.Time
}

// Name implements fs.FileInfo.
func (info treeFileInfo) Name() string { return info.name }

// Size implements fs.FileInfo.
func (info treeFileInfo) Size() int64 { return info.size }

// Mode implements fs.FileInfo.
func (info treeFileInfo) Mode() fs.FileMode { return info.mode }

// ModTime implements fs.FileInfo.
func (info treeFileInfo) ModTime() time.Time { return info.modTime }

// IsDir implements fs.FileInfo.
func (info treeFileInfo) IsDir() bool { return info.mode.IsDir() }

// Sys implements fs.FileInfo.
func (info treeFileInfo) Sys() any { return nil }

// treeFile is an open committed blob.
type treeFile struct {
	info   treeFileInfo
	reader io.ReadCloser
}

// Stat implements fs.File.
func (file *treeFile) Stat() (fs.FileInfo, error) { return file.info, nil }

// Read implements fs.File.
func (file *treeFile) Read(buffer []byte) (int, error) { return file.reader.Read(buffer) }

// Close implements fs.File.
func (file *treeFile) Close() error { return file.reader.Close() }

// treeDir is an open committed tree.
type treeDir struct {
	info    treeFileInfo
	entries []fs.DirEntry
	offset  int
}

// Stat implements fs.File.
func (dir *treeDir) Stat() (fs.FileInfo, error) { return dir.info, nil }

// Read implements fs.File: directories are not readable.
func (dir *treeDir) Read([]byte) (int, error) {
	return 0, &fs.PathError{Op: "read", Path: dir.info.name, Err: errIsDirectory}
}

// Close implements fs.File.
func (dir *treeDir) Close() error { return nil }

// ReadDir implements fs.ReadDirFile.
func (dir *treeDir) ReadDir(count int) ([]fs.DirEntry, error) {
	if count <= 0 {
		entries := dir.entries[dir.offset:]
		dir.offset = len(dir.entries)

		return entries, nil
	}

	remaining := dir.entries[dir.offset:]
	if count > len(remaining) {
		count = len(remaining)
	}

	dir.offset += count
	if count == 0 {
		return nil, io.EOF
	}

	return remaining[:count], nil
}

// treeDirEntry is one entry of a directory listing.
type treeDirEntry struct {
	fsys  *treeFS
	path  string
	entry object.TreeEntry
}

// Name implements fs.DirEntry.
func (d treeDirEntry) Name() string { return d.entry.Name }

// IsDir implements fs.DirEntry.
func (d treeDirEntry) IsDir() bool { return d.entry.Mode == fileModeDir }

// Type implements fs.DirEntry.
func (d treeDirEntry) Type() fs.FileMode { return entryTypeBits(d.entry.Mode) }

// Info implements fs.DirEntry. Unsupported entries fail here with
// the same support-boundary message direct access produces.
func (d treeDirEntry) Info() (fs.FileInfo, error) {
	return d.fsys.entryInfo("stat", d.path, d.entry)
}
