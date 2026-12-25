// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package hostplugin

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/ectobase/ectobase/eri/subject"
)

// records are what the plugin keeps of one boot of the host.
type records struct {
	BootID string `json:"bootID"`
	// Subjects are the volumes' epochs and holders (subject.Tracker).
	Subjects map[string]subject.SubjectState `json:"subjects,omitempty"`
	// Attachments are those that had a disk in this boot. They are kept until it ends,
	// as is what the tracker knows of them: none is ever staged again.
	Attachments map[string]*attachment `json:"attachments,omitempty"`
}

// attachment is one disk.
type attachment struct {
	VolumeID  string `json:"volumeID"`
	Epoch     int64  `json:"epoch"`
	ReadOnly  bool   `json:"readOnly,omitempty"`
	SizeBytes int64  `json:"sizeBytes"`
	// Digest is that of its image, empty for a disk that began blank.
	Digest string `json:"digest,omitempty"`
	// Released: the disk was deleted.
	Released bool `json:"released,omitempty"`
}

func (p *Plugin) recordsFile() string { return filepath.Join(p.opts.Dir, "records.json") }

// bootFile names the last boot in which the plugin began. With it, records that somebody
// deleted while the host runs are told from those of a new boot, which begin empty.
func (p *Plugin) bootFile() string {
	return filepath.Join(p.opts.RunDir, "local-ephemeral-volumeplugin.boot")
}

// load reads the records of this boot, and deletes every disk that is not on them.
func (p *Plugin) load() error {
	p.records = &records{}
	raw, err := os.ReadFile(p.recordsFile())
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	// After a loss of power the file may be anything: then it is not of this boot.
	broken := json.Unmarshal(raw, p.records)
	if broken != nil || p.records.BootID != p.boot {
		last, err := os.ReadFile(p.bootFile())
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if string(last) == p.boot {
			p.lost = true
			p.opts.Log.Error("the records of this boot are missing: serving nothing until the host restarts", "file", p.recordsFile(), "error", broken)
			return nil
		}
		p.records = &records{BootID: p.boot}
	}
	if p.records.Attachments == nil {
		p.records.Attachments = map[string]*attachment{}
	}
	for id, st := range p.records.Subjects {
		if err := p.tracker.Restore(id, st); err != nil {
			return fmt.Errorf("%s: %w", p.recordsFile(), err)
		}
	}
	keep := map[string]bool{}
	for id, a := range p.records.Attachments {
		keep[p.disk(id)] = !a.Released
	}
	files, err := filepath.Glob(filepath.Join(p.disksDir(), "*"))
	if err != nil {
		return err
	}
	for _, f := range files {
		if keep[f] {
			continue
		}
		if err := os.Remove(f); err != nil {
			return fmt.Errorf("deleting a disk that is over: %w", err)
		}
		p.opts.Log.Info("deleted a local ephemeral disk that is over", "path", f)
	}
	if err := p.save(); err != nil {
		return err
	}
	return os.WriteFile(p.bootFile(), []byte(p.boot), 0o600)
}

// save writes the records. It replaces the file, so a plugin that is killed leaves the
// old records or the new ones.
func (p *Plugin) save() error {
	p.records.Subjects = map[string]subject.SubjectState{}
	for _, id := range p.tracker.SubjectIDs() {
		if st, ok := p.tracker.Snapshot(id); ok {
			p.records.Subjects[id] = st
		}
	}
	raw, err := json.Marshal(p.records)
	if err == nil {
		err = os.WriteFile(p.recordsFile()+".new", raw, 0o600)
	}
	if err == nil {
		err = os.Rename(p.recordsFile()+".new", p.recordsFile())
	}
	if err != nil {
		return status.Errorf(codes.Unavailable, "writing the plugin's records: %v", err)
	}
	return nil
}
