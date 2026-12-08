package workspace

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestConfigReaderKeepsSnapshotDuringWindowsReplacement(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	oldRepo := filepath.Join(filepath.Dir(path), "old-repo")
	if err := Save(path, Config{Version: 1, Repositories: []string{oldRepo}}); err != nil {
		t.Fatal(err)
	}
	reader, err := openConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	newRepo := filepath.Join(filepath.Dir(path), "new-repo")
	if err := Save(path, Config{Version: 1, Repositories: []string{newRepo}}); err != nil {
		t.Fatal(err)
	}
	var original Config
	if err := json.NewDecoder(reader).Decode(&original); err != nil {
		t.Fatal(err)
	}
	if original.Version != 1 || len(original.Repositories) != 1 || original.Repositories[0] != oldRepo {
		t.Fatalf("reader lost its original snapshot: %+v", original)
	}
	updated, err := Load(path)
	if err != nil || updated.Version != 1 || len(updated.Repositories) != 1 || updated.Repositories[0] != newRepo {
		t.Fatalf("reader did not load the replacement: %+v, %v", updated, err)
	}
}

func TestSaveWaitsForWindowsReader(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := Save(path, Config{Version: 1}); err != nil {
		t.Fatal(err)
	}
	reader, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	repo := filepath.Join(filepath.Dir(path), "repo")
	done := make(chan error, 1)
	go func() { done <- Save(path, Config{Version: 1, Repositories: []string{repo}}) }()
	select {
	case err := <-done:
		t.Fatalf("Save completed while a reader prevented replacement: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Save did not finish after the reader closed")
	}
	cfg, err := Load(path)
	if err != nil || len(cfg.Repositories) != 1 || cfg.Repositories[0] != repo {
		t.Fatalf("replacement config: %+v, %v", cfg, err)
	}
}

func TestUpdateCancellationPreservesWindowsReaderConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := Save(path, Config{Version: 1}); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	reader, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	err = Update(ctx, path, func(cfg *Config) error {
		cfg.Repositories = append(cfg.Repositories, filepath.Join(dir, "new-repo"))
		return nil
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Update error = %v, want deadline exceeded", err)
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("cancelled replacement changed config: %s, %v", after, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "config.json" {
		t.Fatalf("cancelled replacement left temporary files or a lock: %v", entries)
	}
}

func TestUpdateWaitsForWindowsPendingLockDeletion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := Save(path, Config{Version: 1}); err != nil {
		t.Fatal(err)
	}
	lockPath := path + ".lock"
	if err := os.WriteFile(lockPath, []byte("old writer\n"), 0600); err != nil {
		t.Fatal(err)
	}
	name, err := syscall.UTF16PtrFromString(lockPath)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := syscall.CreateFile(name, syscall.GENERIC_READ,
		syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE,
		nil, syscall.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if handle != syscall.InvalidHandle {
			syscall.CloseHandle(handle)
		}
	}()
	if err := os.Remove(lockPath); err != nil {
		t.Fatal(err)
	}
	probe, err := os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err == nil {
		probe.Close()
		os.Remove(lockPath)
		t.Skip("filesystem permits recreating files before their deleted handles close")
	}
	done := make(chan error, 1)
	go func() {
		done <- Update(context.Background(), path, func(cfg *Config) error {
			cfg.Repositories = append(cfg.Repositories, filepath.Join(filepath.Dir(path), "repo"))
			return nil
		})
	}()
	select {
	case err := <-done:
		t.Fatalf("Update completed before the old lock handle closed: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	if err := syscall.CloseHandle(handle); err != nil {
		t.Fatal(err)
	}
	handle = syscall.InvalidHandle
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Update did not finish after the deleted lock handle closed")
	}
	cfg, err := Load(path)
	if err != nil || len(cfg.Repositories) != 1 {
		t.Fatalf("replacement lock did not protect the update: %+v, %v", cfg, err)
	}
}
