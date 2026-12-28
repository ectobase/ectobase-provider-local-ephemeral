// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package hostplugin

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/ectobase/ectobase/eri/subject"
)

// records are what the plugin keeps of one boot of the host.
type records struct {
	BootID string `json:"bootID"`
	// Subjects are the volumes' epochs and holders (subject.Tracker).
	Subjects map[string]subject.SubjectState `json:"subjects,omitempty"`
	// Attachments are those of this boot. One that is over stays, as does what the tracker
	// knows of it, until a later epoch of its volume comes (dropOver): it is never staged
	// again.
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
	// Released: the disk was deleted, or there never was one.
	Released bool `json:"released,omitempty"`
}

func (p *Plugin) recordsFile() string { return filepath.Join(p.opts.Dir, "records.json") }

// bootFile names the last boot in which the plugin began. With it, records that somebody
// deleted while the host runs are told from those of a new boot, which begin empty.
func (p *Plugin) bootFile() string {
	return filepath.Join(p.opts.RunDir, "local-ephemeral-volumeplugin.boot")
}

// begun reports whether the plugin began before in this boot.
func (p *Plugin) begun() (bool, error) {
	last, err := os.ReadFile(p.bootFile())
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return string(last) == p.boot, err
}

// ours is an error if Dir may be somebody else's: it has files where the plugin keeps disks
// and images, and deletes them, but no records. The records file, whatever is in it, shows
// that the plugin worked here, as it is there before the first disk (load).
func (p *Plugin) ours() error {
	if _, err := os.Lstat(p.recordsFile()); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if begun, err := p.begun(); begun || err != nil {
		return err // Their records are lost, and load leaves them alone.
	}
	for _, dir := range []string{p.disksDir(), p.imagesDir()} {
		files, err := os.ReadDir(dir)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if len(files) > 0 {
			return fmt.Errorf("%s has files (%s, ...) but %s is missing, so they may not be this plugin's, which would delete them; give another directory (--dir), or, if they are old local ephemeral disks and no VM uses them, delete them by hand", dir, files[0].Name(), p.recordsFile())
		}
	}
	return nil
}

// load reads the records of this boot, and deletes every disk that is not on them. It
// writes them in any case, so that they are there before the first disk (ours).
func (p *Plugin) load() error {
	p.records = &records{}
	raw, err := os.ReadFile(p.recordsFile())
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	// After a loss of power the file may be anything: then it is not of this boot.
	broken := json.Unmarshal(raw, p.records)
	if broken != nil || p.records.BootID != p.boot {
		begun, err := p.begun()
		if err != nil {
			return err
		}
		if begun {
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
	files, err := os.ReadDir(p.disksDir())
	if err != nil {
		return err
	}
	for _, file := range files {
		f := filepath.Join(p.disksDir(), file.Name())
		if keep[f] || !file.Type().IsRegular() || filepath.Ext(f) != ".raw" {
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

// dropOver forgets the attachments of a volume that are over, below epoch, which a new one
// is staged at. Else the records would grow with every run.
//
// What stays is one number, the highest epoch forgotten: the tracker's fence watermark,
// which nothing else raises on a host. It refuses each Stage up to it, as the tombstones
// did. So it stays below every attachment that still has a disk.
func (p *Plugin) dropOver(volumeID string, epoch int64) error {
	st, ok := p.tracker.Snapshot(volumeID)
	if !ok {
		return nil
	}
	for _, h := range st.Holders {
		epoch = min(epoch, h.Epoch)
	}
	over := map[string]bool{}
	for id, a := range p.records.Attachments {
		if a.VolumeID == volumeID && a.Released && a.Epoch > 0 && a.Epoch < epoch {
			over[id] = true
			st.FencedUpTo = max(st.FencedUpTo, a.Epoch)
		}
	}
	if len(over) == 0 {
		return nil
	}
	st.ReleasedIDs = slices.DeleteFunc(st.ReleasedIDs, func(id string) bool { return over[id] })
	st.ReleasedTargets = slices.DeleteFunc(st.ReleasedTargets, func(e int64) bool { return e <= st.FencedUpTo })
	if err := p.tracker.Restore(volumeID, st); err != nil {
		return status.Errorf(codes.Internal, "forgetting what is over of volume %s: %v", volumeID, err)
	}
	maps.DeleteFunc(p.records.Attachments, func(id string, _ *attachment) bool { return over[id] })
	return nil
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
