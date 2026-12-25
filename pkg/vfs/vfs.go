// Package vfs is the in-memory virtual filesystem of Nene. Every file is
// persisted through a Backend (localStorage in the browser, an in-memory map
// in tests/native builds).
package vfs

import (
	"errors"
	"fmt"
	"path"
	"sort"
	"strings"
	"sync"
)

var (
	ErrNotExist = errors.New("vfs: file does not exist")
	ErrIsDir    = errors.New("vfs: is a directory")
	ErrQuota    = errors.New("vfs: file quota exceeded")
)

const (
	// MaxUserFileBytes is the per-file quota on the local user virtual disk
	// (IndexedDB-backed in the browser): 64 MiB.
	MaxUserFileBytes = 64 << 20
	// MaxSystemFileBytes is the per-file quota for the localStorage system
	// partition (/etc, /var, /prompts, /skills): 8 MiB.
	MaxSystemFileBytes = 8 << 20
	// MaxUserDiskBytes is the total user virtual disk quota: 512 MiB.
	MaxUserDiskBytes = 512 << 20
	// MaxFileBytes is kept as a compatibility alias for user files.
	MaxFileBytes = MaxUserFileBytes
)

// IsUserPath reports whether p belongs to the user virtual disk partition
// (/workspace, /home, /tmp, /mnt) rather than the system partition.
func IsUserPath(p string) bool {
	np := clean(p)
	for _, prefix := range []string{"/workspace", "/home", "/tmp", "/mnt"} {
		if np == prefix || strings.HasPrefix(np, prefix+"/") {
			return true
		}
	}
	return false
}

// FileQuotaBytes returns the per-file write quota for a VFS path.
func FileQuotaBytes(p string) int {
	if IsUserPath(p) {
		return MaxUserFileBytes
	}
	return MaxSystemFileBytes
}

func quotaError(np string, limit int) error {
	return fmt.Errorf("%w: %s exceeds max_file_bytes=%d (%.1f MiB)", ErrQuota, np, limit, float64(limit)/(1024*1024))
}

func diskQuotaError(np string, total int) error {
	return fmt.Errorf("%w: %s would exceed max_user_disk_bytes=%d (%.1f MiB, current=%d)", ErrQuota, np, MaxUserDiskBytes, float64(MaxUserDiskBytes)/(1024*1024), total)
}

func (fs *FS) userDiskBytesLocked(exclude string) int {
	total := 0
	for p, data := range fs.files {
		if p == exclude {
			continue
		}
		if IsUserPath(p) {
			total += len(data)
		}
	}
	return total
}

type Backend interface {
	LoadAll() (map[string][]byte, error)
	Save(path string, data []byte) error
	Delete(path string) error
}

type Entry struct {
	Name  string `json:"name"`
	Path  string `json:"path"`
	IsDir bool   `json:"is_dir"`
	Size  int    `json:"size"`
}

type FS struct {
	mu      sync.RWMutex
	files   map[string][]byte
	dirs    map[string]bool
	backend Backend
}

// New creates a filesystem and loads persisted files from backend.
func New(backend Backend) (*FS, error) {
	fs := &FS{
		files:   map[string][]byte{},
		dirs:    map[string]bool{"/": true},
		backend: backend,
	}
	if backend != nil {
		loaded, err := backend.LoadAll()
		if err != nil {
			return nil, err
		}
		for p, data := range loaded {
			np := clean(p)
			if np == "/" || strings.HasSuffix(np, "/") {
				continue
			}
			cp := make([]byte, len(data))
			copy(cp, data)
			fs.files[np] = cp
			fs.addParentDirs(np)
		}
	}
	return fs, nil
}

func clean(p string) string {
	p = strings.ReplaceAll(p, "\\", "/")
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	p = path.Clean(p)
	if p == "." {
		return "/"
	}
	return p
}

func (fs *FS) addParentDirs(p string) {
	dir := path.Dir(p)
	for dir != "/" && dir != "." {
		fs.dirs[dir] = true
		dir = path.Dir(dir)
	}
}

// ReadFile returns the file contents.
func (fs *FS) ReadFile(p string) ([]byte, error) {
	fs.mu.RLock()
	defer fs.mu.RUnlock()
	np := clean(p)
	data, ok := fs.files[np]
	if !ok {
		if fs.dirs[np] {
			return nil, ErrIsDir
		}
		return nil, ErrNotExist
	}
	cp := make([]byte, len(data))
	copy(cp, data)
	return cp, nil
}

func (fs *FS) ReadString(p string) (string, error) {
	b, err := fs.ReadFile(p)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func (fs *FS) Exists(p string) bool {
	fs.mu.RLock()
	defer fs.mu.RUnlock()
	np := clean(p)
	if fs.dirs[np] {
		return true
	}
	_, ok := fs.files[np]
	return ok
}

// WriteFile writes a file atomically (to the backend and memory) and creates
// parent directories.
func (fs *FS) WriteFile(p string, data []byte) error {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	np := clean(p)
	if np == "/" || fs.dirs[np] {
		return ErrIsDir
	}
	if limit := FileQuotaBytes(np); len(data) > limit {
		return quotaError(np, limit)
	}
	if IsUserPath(np) {
		if total := fs.userDiskBytesLocked(np) + len(data); total > MaxUserDiskBytes {
			return diskQuotaError(np, total)
		}
	}
	cp := make([]byte, len(data))
	copy(cp, data)
	if fs.backend != nil {
		if err := fs.backend.Save(np, cp); err != nil {
			return fmt.Errorf("vfs: save %s failed (storage quota or backend error): %w", np, err)
		}
	}
	fs.files[np] = cp
	fs.addParentDirs(np)
	return nil
}

func (fs *FS) WriteString(p, s string) error {
	return fs.WriteFile(p, []byte(s))
}

func (fs *FS) AppendFile(p string, data []byte) error {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	np := clean(p)
	if fs.dirs[np] {
		return ErrIsDir
	}
	cur := fs.files[np]
	if limit := FileQuotaBytes(np); len(cur)+len(data) > limit {
		return quotaError(np, limit)
	}
	if IsUserPath(np) {
		if total := fs.userDiskBytesLocked(np) + len(cur) + len(data); total > MaxUserDiskBytes {
			return diskQuotaError(np, total)
		}
	}
	next := make([]byte, 0, len(cur)+len(data))
	next = append(next, cur...)
	next = append(next, data...)
	if fs.backend != nil {
		if err := fs.backend.Save(np, next); err != nil {
			return fmt.Errorf("vfs: save %s failed (storage quota or backend error): %w", np, err)
		}
	}
	fs.files[np] = next
	fs.addParentDirs(np)
	return nil
}

func (fs *FS) AppendString(p, s string) error {
	return fs.AppendFile(p, []byte(s))
}

func (fs *FS) Delete(p string) error {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	np := clean(p)
	if fs.dirs[np] {
		// Delete directory recursively.
		var toDelete []string
		for f := range fs.files {
			if strings.HasPrefix(f, np+"/") {
				toDelete = append(toDelete, f)
			}
		}
		for _, f := range toDelete {
			if fs.backend != nil {
				if err := fs.backend.Delete(f); err != nil {
					return err
				}
			}
			delete(fs.files, f)
		}
		for d := range fs.dirs {
			if d == np || strings.HasPrefix(d, np+"/") {
				delete(fs.dirs, d)
			}
		}
		fs.dirs["/"] = true
		return nil
	}
	if _, ok := fs.files[np]; !ok {
		return ErrNotExist
	}
	if fs.backend != nil {
		if err := fs.backend.Delete(np); err != nil {
			return err
		}
	}
	delete(fs.files, np)
	return nil
}

func (fs *FS) Rename(oldPath, newPath string) error {
	data, err := fs.ReadFile(oldPath)
	if err != nil {
		return err
	}
	if err := fs.WriteFile(newPath, data); err != nil {
		return err
	}
	return fs.Delete(oldPath)
}

func (fs *FS) MkdirAll(p string) error {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	np := clean(p)
	if _, ok := fs.files[np]; ok {
		return ErrIsDir
	}
	fs.dirs[np] = true
	fs.addParentDirs(np)
	return nil
}

// ReadDir lists direct children of a directory.
func (fs *FS) ReadDir(p string) ([]Entry, error) {
	fs.mu.RLock()
	defer fs.mu.RUnlock()
	np := clean(p)
	if np != "/" && !fs.dirs[np] {
		if _, ok := fs.files[np]; ok {
			return nil, ErrIsDir
		}
		return nil, ErrNotExist
	}
	seen := map[string]Entry{}
	prefix := np
	if prefix == "/" {
		prefix = ""
	}
	for f, data := range fs.files {
		if !strings.HasPrefix(f, prefix+"/") {
			continue
		}
		rest := strings.TrimPrefix(f, prefix+"/")
		if rest == "" {
			continue
		}
		name, _, isSub := strings.Cut(rest, "/")
		if isSub {
			childPath := prefix + "/" + name
			seen[name] = Entry{Name: name, Path: childPath, IsDir: true}
		} else {
			seen[name] = Entry{Name: name, Path: f, Size: len(data)}
		}
	}
	for d := range fs.dirs {
		if d == np || d == "/" {
			continue
		}
		if !strings.HasPrefix(d, prefix+"/") {
			continue
		}
		rest := strings.TrimPrefix(d, prefix+"/")
		name, _, isSub := strings.Cut(rest, "/")
		if isSub {
			continue
		}
		if _, ok := seen[name]; !ok {
			seen[name] = Entry{Name: name, Path: d, IsDir: true}
		}
	}
	out := make([]Entry, 0, len(seen))
	for _, e := range seen {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].IsDir != out[j].IsDir {
			return out[i].IsDir
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

// Walk returns all file paths under prefix (or all files when prefix is "/").
func (fs *FS) Walk(prefix string) []string {
	fs.mu.RLock()
	defer fs.mu.RUnlock()
	np := clean(prefix)
	var out []string
	for f := range fs.files {
		if np == "/" || f == np || strings.HasPrefix(f, np+"/") {
			out = append(out, f)
		}
	}
	sort.Strings(out)
	return out
}

// TotalBytes returns the total size of all files in the VFS.
func (fs *FS) TotalBytes() int {
	fs.mu.RLock()
	defer fs.mu.RUnlock()
	total := 0
	for _, data := range fs.files {
		total += len(data)
	}
	return total
}

// Snapshot returns a copy of all files (used by the OS export/reset APIs).
func (fs *FS) Snapshot() map[string][]byte {
	fs.mu.RLock()
	defer fs.mu.RUnlock()
	out := make(map[string][]byte, len(fs.files))
	for p, data := range fs.files {
		cp := make([]byte, len(data))
		copy(cp, data)
		out[p] = cp
	}
	return out
}
