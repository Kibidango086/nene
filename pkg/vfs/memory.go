package vfs

import "sync"

// MemoryBackend keeps files in memory (tests and native builds).
type MemoryBackend struct {
	mu    sync.RWMutex
	files map[string][]byte
}

func NewMemoryBackend() *MemoryBackend {
	return &MemoryBackend{files: map[string][]byte{}}
}

func (b *MemoryBackend) LoadAll() (map[string][]byte, error) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	out := make(map[string][]byte, len(b.files))
	for p, data := range b.files {
		cp := make([]byte, len(data))
		copy(cp, data)
		out[p] = cp
	}
	return out, nil
}

func (b *MemoryBackend) Save(path string, data []byte) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	cp := make([]byte, len(data))
	copy(cp, data)
	b.files[path] = cp
	return nil
}

func (b *MemoryBackend) Delete(path string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.files, path)
	return nil
}
