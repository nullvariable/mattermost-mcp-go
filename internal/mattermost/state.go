package mattermost

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

type position struct {
	CreateAt int64  `json:"create_at"`
	PostID   string `json:"post_id"`
}

func loadPosition(path string) *position {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var p struct {
		CreateAt *int64  `json:"create_at"`
		PostID   *string `json:"post_id"`
	}
	if json.Unmarshal(b, &p) != nil || p.CreateAt == nil || p.PostID == nil {
		return nil
	}
	return &position{*p.CreateAt, *p.PostID}
}

// Lock the read/compare/replace across sibling processes. Rename prevents a
// reader seeing truncated JSON; the separate lock inode survives replacement.
func savePosition(path string, p Post) {
	if path == "" {
		return
	}
	if err := writePosition(path, p); err != nil {
		log.Print("failed to save last-seen state")
	}
}
func writePosition(path string, p Post) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	lock, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err = unix.Flock(int(lock.Fd()), unix.LOCK_EX); err != nil {
		return err
	}
	defer unix.Flock(int(lock.Fd()), unix.LOCK_UN)
	if cur := loadPosition(path); cur != nil && cur.CreateAt >= p.CreateAt {
		return nil
	}
	b, err := json.Marshal(position{p.CreateAt, p.ID})
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".last-seen-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err = f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
