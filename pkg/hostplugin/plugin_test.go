// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package hostplugin

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/ectobase/ectobase/eri/eristatus"
	volumepluginv1alpha1 "github.com/ectobase/ectobase/eri/gen/ectobase/eri/volumeplugin/v1alpha1"
	"github.com/ectobase/ectobase/pkg/ocidisk"

	"github.com/ectobase/ectobase-provider-local-ephemeral/internal/connection"
)

// The disk is the image, as large as the volume, and nobody else's: a guest changes
// neither the image nor another disk.
func TestDisksOfAnImage(t *testing.T) {
	h := newHost(t, 20*diskBytes)
	first, second := h.staged("vol-1", "att-1", 1, "sha256:0a"), h.staged("vol-2", "att-2", 1, "sha256:0a")
	if err := os.WriteFile(first, []byte("changed by its guest"), 0); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{second, h.staged("vol-3", "att-3", 1, "sha256:0a")} {
		raw, err := os.ReadFile(path)
		if err != nil || len(raw) != diskBytes || !strings.HasPrefix(string(raw), content) {
			t.Errorf("%s: %d bytes, not those of the image (%v)", path, len(raw), err)
		}
	}
	if fi, err := os.Stat(second); err != nil || fi.Mode().Perm() != 0o660 {
		t.Errorf("the disk: %v, %v; want mode 0660", fi, err)
	}
	if n := h.opts.Puller.(*puller).pulls; n != 1 {
		t.Errorf("the image was pulled %d times, want once", n)
	}
}

// A disk that a process has open is not deleted, and the attachment never comes back.
func TestUnstageOfADiskInUse(t *testing.T) {
	h := newHost(t, 20*diskBytes)
	path := h.staged("vol-1", "att-1", 1, "")
	guest, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.unstage("vol-1", "att-1", 1); status.Code(err) != codes.Unavailable {
		t.Fatalf("Unstage of a disk in use: %v, want Unavailable", err)
	}
	h.start()
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("the disk in use is gone: %v", err)
	}
	if _, err := h.stage(h.request("vol-1", "att-1", 1, "")); err == nil {
		t.Fatal("the attachment that is being unstaged was staged")
	}
	if err := guest.Close(); err != nil {
		t.Fatal(err)
	}
	h.unstaged("vol-1", "att-1", 1)
	if left := h.files("disks"); len(left) > 0 {
		t.Fatalf("disks left: %v", left)
	}
}

// What a killed plugin left without a record goes at the next start, and so does every
// disk after a reboot, also if the loss of power broke the records.
func TestStartDeletesWhatIsOver(t *testing.T) {
	h := newHost(t, 20*diskBytes)
	kept := h.staged("vol-1", "att-1", 1, "sha256:0a")
	for _, name := range []string{h.p.disk("att-2"), h.p.images.path("sha256:0b") + partial} {
		if err := os.WriteFile(name, []byte("half of it"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	h.start()
	if left := h.files("disks"); len(left) != 1 || left[0] != filepath.Base(kept) {
		t.Fatalf("disks after a restart of the plugin: %v, want that of att-1", left)
	}
	if err := os.WriteFile(h.p.recordsFile(), []byte("\x00\x00"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.reboot()
	if left := h.files("disks"); len(left) != 0 {
		t.Fatalf("disks after a reboot: %v", left)
	}
	if left := h.files("images"); len(left) != 1 {
		t.Fatalf("images after a reboot: %v, want the one that was complete", left)
	}
	if err := h.p.ready(t.Context()); err != nil {
		t.Fatalf("after a reboot: %v", err)
	}
}

// A directory with files of somebody else, which has no records, is left alone.
func TestForeignDirectory(t *testing.T) {
	for _, sub := range []string{"disks", "images"} {
		h := newHost(t, 20*diskBytes)
		h.opts.Dir, h.opts.RunDir = t.TempDir(), t.TempDir()
		foreign := filepath.Join(h.opts.Dir, sub, "somebody's.raw")
		if err := errors.Join(os.Mkdir(filepath.Dir(foreign), 0o700), os.WriteFile(foreign, []byte("dear to somebody"), 0o600)); err != nil {
			t.Fatal(err)
		}
		for range 2 { // The first refusal leaves nothing that makes the directory ours.
			if _, err := New(h.opts); err == nil || !strings.Contains(err.Error(), filepath.Dir(foreign)) || !strings.Contains(err.Error(), "--dir") {
				t.Fatalf("New in a directory with foreign %s: %v", sub, err)
			}
		}
		if raw, err := os.ReadFile(foreign); err != nil || string(raw) != "dear to somebody" {
			t.Fatalf("the foreign file: %q, %v", raw, err)
		}
		if fi, err := os.Stat(filepath.Dir(foreign)); err != nil || fi.Mode().Perm() != 0o700 {
			t.Fatalf("the foreign directory: %v, %v; want mode 0700 as before", fi, err)
		}
	}
}

// The disks of guests stay when both the records and the mark of the boot are gone.
func TestNeitherRecordsNorMark(t *testing.T) {
	h := newHost(t, 20*diskBytes)
	path := h.staged("vol-1", "att-1", 1, "")
	if err := errors.Join(os.Remove(h.p.recordsFile()), os.Remove(h.p.bootFile())); err != nil {
		t.Fatal(err)
	}
	if _, err := New(h.opts); err == nil {
		t.Fatal("New began anew beside the disks of guests")
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
}

// Only what looks like a disk is ever deleted.
func TestStartDeletesOnlyDisks(t *testing.T) {
	h := newHost(t, 20*diskBytes)
	h.staged("vol-1", "att-1", 1, "")
	for _, err := range []error{
		os.WriteFile(filepath.Join(h.p.disksDir(), "notes.txt"), nil, 0o600),
		os.Mkdir(filepath.Join(h.p.disksDir(), "dir.raw"), 0o700),
		os.Symlink("/dev/null", filepath.Join(h.p.disksDir(), "link.raw")),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	h.reboot()
	if got := fmt.Sprint(h.files("disks")); got != "[dir.raw link.raw notes.txt]" {
		t.Fatalf("left after a reboot: %s; want all but the disk", got)
	}
}

// Cached images make room for a disk, the ones not used for longest first. A refusal
// deletes none.
func TestImagesMakeRoom(t *testing.T) {
	h := newHost(t, 2*diskBytes+2*mib)
	h.staged("vol-1", "att-1", 1, "sha256:0a")
	h.unstaged("vol-1", "att-1", 1)
	h.staged("vol-2", "att-2", 1, "sha256:0b")
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(h.p.images.path("sha256:0a"), old, old); err != nil {
		t.Fatal(err)
	}
	h.staged("vol-3", "att-3", 1, "sha256:0b") // Two disks and two images: full.
	large := h.request("vol-4", "att-4", 1, "")
	large.Connection.Attributes = connection.Attributes{SizeBytes: diskBytes + mib}.Map()
	if _, err := h.stage(large); eristatus.Reason(err) != eristatus.ReasonInsufficientCapacity {
		t.Fatalf("a disk that does not fit without any image: %v, want INSUFFICIENT_CAPACITY", err)
	}
	if got := h.files("images"); len(got) != 2 {
		t.Fatalf("a refusal left the images %v, want both", got)
	}
	h.unstaged("vol-3", "att-3", 1)
	h.staged("vol-5", "att-5", 1, "sha256:0c")
	if got := fmt.Sprint(h.files("images")); got != "[sha256-0b.raw sha256-0c.raw]" {
		t.Fatalf("images: %s, want 0a gone", got)
	}
}

// While an image is pulled its room is taken, and other disks do not wait for it.
func TestPull(t *testing.T) {
	h := newHost(t, diskBytes+mib)
	p := &puller{hold: make(chan struct{}), err: errors.New("the registry is away")}
	h.opts.Puller = p
	h.start()
	req := h.request("vol-1", "att-1", 1, "sha256:0a")
	pulling := func() string {
		t.Helper()
		_, err := h.p.Stage(t.Context(), req)
		if status.Code(err) != codes.Unavailable {
			t.Fatalf("Stage while the image is pulled: %v, want Unavailable", err)
		}
		return status.Convert(err).Message()
	}
	pulling()
	pulling()
	h.staged("vol-2", "att-2", 1, "")
	h.unstaged("vol-2", "att-2", 1)
	large := h.request("vol-3", "att-3", 1, "")
	large.Connection.Attributes = connection.Attributes{SizeBytes: diskBytes + mib}.Map()
	if _, err := h.stage(large); eristatus.Reason(err) != eristatus.ReasonInsufficientCapacity {
		t.Fatalf("a disk that takes the room of the pull: %v, want INSUFFICIENT_CAPACITY", err)
	}
	close(p.hold)
	for !strings.Contains(pulling(), "the registry is away") {
		time.Sleep(time.Millisecond)
	}
	// What the other end answered is for the log only.
	h.opts.Puller = &puller{err: ocidisk.SourceFailure(errors.New("10.0.0.7 says no"))}
	h.start()
	for pulling(); ; time.Sleep(time.Millisecond) {
		if msg := pulling(); strings.Contains(msg, "failed") {
			if !strings.HasSuffix(msg, ": it could not be pulled") {
				t.Fatalf("the message is %q", msg)
			}
			break
		}
	}
	// A crash leaves a part of an image, and a scratch directory with a qcow2.
	h.p.Close()
	part := h.p.images.path("sha256:0a")
	if err := errors.Join(os.MkdirAll(part+".scratch"+partial, 0o700), os.WriteFile(part+".scratch"+partial+"/disk.qcow2", nil, 0o600), os.WriteFile(part+partial, nil, 0o600)); err != nil {
		t.Fatal(err)
	}
	h.opts.Puller = &puller{}
	h.start()
	h.staged("vol-1", "att-1", 1, "sha256:0a")
	if got := h.files("images"); len(got) != 1 {
		t.Fatalf("images: %v, want one", got)
	}
}

// A broken image is not downloaded without end. The wait takes no room, and holds only for
// that image from that registry.
func TestWaitAfterAFailedPull(t *testing.T) {
	h := newHost(t, diskBytes+mib)
	p, now := &puller{err: errors.New("broken")}, time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	h.opts.Puller, h.opts.now = p, func() time.Time { return now }
	h.start()
	// stage returns the message once no pull runs any more.
	stage := func(req *volumepluginv1alpha1.StageRequest) string {
		t.Helper()
		_, err := h.p.Stage(t.Context(), req)
		h.p.images.wg.Wait()
		if err != nil && status.Code(err) != codes.Unavailable {
			t.Fatalf("Stage: %v, want Unavailable", err)
		}
		return status.Convert(err).Message()
	}
	bad := h.request("vol-1", "att-1", 1, "sha256:0a")
	for n, wait := range []time.Duration{10 * time.Second, 20 * time.Second, 40 * time.Second, 80 * time.Second, 160 * time.Second, 320 * time.Second, 10 * time.Minute, 10 * time.Minute} {
		stage(bad)
		if p.pulls != n+1 {
			t.Fatalf("%d pulls after %d waits", p.pulls, n)
		}
		again := now.Add(wait)
		now = again.Add(-time.Second)
		if msg, want := stage(bad), "is tried again from "+again.Format(time.RFC3339)+": broken"; p.pulls != n+1 || !strings.Contains(msg, want) {
			t.Fatalf("a second before the end of wait %d: %d pulls, message %q, want %q", n, p.pulls, msg, want)
		}
		now = again
	}

	stage(bad)
	h.staged("vol-2", "att-2", 1, "") // of the room that the pull had
	h.unstaged("vol-2", "att-2", 1)
	p.err = nil
	good := h.request("vol-3", "att-3", 1, "sha256:0a")
	good.Connection.Attributes["imageReference"] = "good.example/disk"
	if stage(good); len(h.files("images")) != 1 {
		t.Fatal("the same image from another registry waits too")
	}

	// A success, and that nobody asks any more, end the record of a failure.
	h = newHost(t, 2*diskBytes)
	h.opts.Puller, h.opts.now = p, func() time.Time { return now }
	h.start()
	p.err = errors.New("broken")
	stage(bad)
	stage(h.request("vol-4", "att-4", 1, "sha256:0b"))
	if n := len(h.p.images.failed); n != 2 {
		t.Fatalf("%d failures on record, want 2", n)
	}
	now, p.err = now.Add(firstWait), nil
	stage(bad)
	if n := len(h.p.images.failed); n != 1 {
		t.Fatalf("%d failures on record after a success, want 1", n)
	}
	now = now.Add(maxWait + time.Second)
	stage(h.request("vol-5", "att-5", 1, "sha256:0c"))
	if n := len(h.p.images.failed); n != 0 {
		t.Fatalf("%d failures on record that nobody asks about", n)
	}
}

func TestFileSystemWithoutClones(t *testing.T) {
	h := newHost(t, 0)
	h.opts.clone = func(*os.File, *os.File) error { return unix.EOPNOTSUPP }
	if _, err := New(h.opts); err == nil || !strings.Contains(err.Error(), "XFS or btrfs") {
		t.Fatalf("New: %v", err)
	}
}

// TestClone is of the real clone, in the directory that LOCAL_EPHEMERAL_TEST_DIR names,
// on XFS or btrfs.
func TestClone(t *testing.T) {
	base := os.Getenv("LOCAL_EPHEMERAL_TEST_DIR")
	if base == "" {
		t.Skip("LOCAL_EPHEMERAL_TEST_DIR is not set")
	}
	dir, err := os.MkdirTemp(base, "clone-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	h := newHost(t, 0)
	// Another directory for the disks is another host, with a run directory of its own: the
	// first one has the mark that a plugin began in this boot.
	h.opts.Dir, h.opts.RunDir, h.opts.clone = dir, t.TempDir(), nil
	h.start()
	path := h.staged("vol-1", "att-1", 1, "sha256:0a")
	if raw, err := os.ReadFile(path); err != nil || len(raw) != diskBytes || !strings.HasPrefix(string(raw), content) {
		t.Fatalf("the disk has %d bytes, not those of the image (%v)", len(raw), err)
	}
	if err := os.WriteFile(path, []byte("changed"), 0); err != nil {
		t.Fatal(err)
	}
	if raw, err := os.ReadFile(h.p.images.path("sha256:0a")); err != nil || !strings.HasPrefix(string(raw), content) {
		t.Fatalf("the image changed with the disk (%v)", err)
	}
	h.unstaged("vol-1", "att-1", 1)
}

// A volume that comes back for run after run leaves one record, and no run that is over comes back.
func TestTheRecordsDoNotGrow(t *testing.T) {
	h := newHost(t, 20*diskBytes)
	h.staged("vol-1", "att-0", 1, "")
	h.unstaged("vol-1", "att-0", 1)
	for epoch := int64(2); epoch < 40; epoch += 2 {
		// One that never had a disk comes in between.
		h.unstaged("vol-1", fmt.Sprint("never-", epoch), epoch)
		id := fmt.Sprint("att-", epoch)
		h.staged("vol-1", id, epoch+1, "")
		h.unstaged("vol-1", id, epoch+1)
		if n := len(h.p.records.Attachments); n != 1 {
			t.Fatalf("after epoch %d: %d records, want that of the last run", epoch+1, n)
		}
		if st := h.p.records.Subjects["vol-1"]; len(st.ReleasedIDs) != 1 {
			t.Fatalf("after epoch %d the tracker keeps %v", epoch+1, st.ReleasedIDs)
		}
	}
	for range 2 {
		for id, epoch := range map[string]int64{"att-0": 1, "never-2": 2, "att-2": 3, "att-38": 39} {
			if _, err := h.stage(h.request("vol-1", id, epoch, "")); err == nil {
				t.Fatalf("%s, which is over, was staged again", id)
			}
			h.unstaged("vol-1", id, epoch)
		}
		if n := len(h.p.records.Attachments); n != 1 {
			t.Fatalf("a late Unstage of what is forgotten left %d records", n)
		}
		h.start()
	}
}

// A run whose disk is still here is not forgotten for a later one.
func TestADiskInUseIsNotForgotten(t *testing.T) {
	h := newHost(t, 20*diskBytes)
	guest, err := os.OpenFile(h.staged("vol-1", "att-1", 1, ""), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.unstage("vol-1", "att-1", 1); status.Code(err) != codes.Unavailable {
		t.Fatalf("Unstage of a disk in use: %v, want Unavailable", err)
	}
	h.staged("vol-1", "att-2", 2, "")
	if err := guest.Close(); err != nil {
		t.Fatal(err)
	}
	h.start()
	if left := h.files("disks"); len(left) != 2 {
		t.Fatalf("the disks %v, want both", left)
	}
	h.unstaged("vol-1", "att-1", 1)
	if left := h.files("disks"); len(left) != 1 {
		t.Fatalf("the disks %v, want that of the second run", left)
	}
}
