package vfs

import "testing"

func TestFSBasic(t *testing.T) {
	backend := NewMemoryBackend()
	fs, err := New(backend)
	if err != nil {
		t.Fatal(err)
	}
	if err := fs.WriteString("/a/b/c.txt", "hello"); err != nil {
		t.Fatal(err)
	}
	if got, err := fs.ReadString("/a/b/c.txt"); err != nil || got != "hello" {
		t.Fatalf("read = %q, %v", got, err)
	}
	if err := fs.AppendString("/a/b/c.txt", " world"); err != nil {
		t.Fatal(err)
	}
	if got, _ := fs.ReadString("/a/b/c.txt"); got != "hello world" {
		t.Fatalf("append = %q", got)
	}
	entries, err := fs.ReadDir("/a")
	if err != nil || len(entries) != 1 || entries[0].Name != "b" || !entries[0].IsDir {
		t.Fatalf("readdir /a = %#v, %v", entries, err)
	}
	entries, err = fs.ReadDir("/a/b")
	if err != nil || len(entries) != 1 || entries[0].Name != "c.txt" || entries[0].IsDir {
		t.Fatalf("readdir /a/b = %#v, %v", entries, err)
	}
	if err := fs.Rename("/a/b/c.txt", "/a/b/d.txt"); err != nil {
		t.Fatal(err)
	}
	if fs.Exists("/a/b/c.txt") || !fs.Exists("/a/b/d.txt") {
		t.Fatal("rename did not move file")
	}
	if got := fs.Walk("/a"); len(got) != 1 || got[0] != "/a/b/d.txt" {
		t.Fatalf("walk = %#v", got)
	}
	if err := fs.Delete("/a"); err != nil {
		t.Fatal(err)
	}
	if fs.Exists("/a/b/d.txt") {
		t.Fatal("recursive delete failed")
	}

	// Persistence: a new FS over the same backend sees the files.
	if err := fs.WriteString("/persist.txt", "x"); err != nil {
		t.Fatal(err)
	}
	fs2, err := New(backend)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := fs2.ReadString("/persist.txt"); got != "x" {
		t.Fatalf("persisted = %q", got)
	}
}
