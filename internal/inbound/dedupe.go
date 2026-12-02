package inbound

import (
	"errors"
	"log"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/nullvariable/mattermost-mcp-go/internal/config"
)

// Claim uses O_EXCL across processes. Unexpected I/O errors fail open, as in
// the reference; an existing claim always suppresses delivery.
func Claim(dir, id string) bool {
	if !config.ValidID(id) {
		return false
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		log.Print("dedupe directory unavailable")
		return true
	}
	f, err := os.OpenFile(filepath.Join(dir, id), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if errors.Is(err, os.ErrExist) {
		return false
	}
	if err != nil {
		log.Print("dedupe claim failed")
		return true
	}
	_ = f.Close()
	prune(dir)
	return true
}
func prune(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) <= 500 {
		return
	}
	type entry struct {
		name  string
		mtime time.Time
	}
	files := []entry{}
	for _, e := range entries {
		if info, err := e.Info(); err == nil && info.Mode().IsRegular() {
			files = append(files, entry{e.Name(), info.ModTime()})
		}
	}
	sort.Slice(files, func(i, j int) bool {
		if files[i].mtime.Equal(files[j].mtime) {
			return files[i].name < files[j].name
		}
		return files[i].mtime.Before(files[j].mtime)
	})
	for _, f := range files[:max(0, len(files)-500)] {
		_ = os.Remove(filepath.Join(dir, f.name))
	}
}
