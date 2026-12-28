// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

// Package hostplugin is the VolumePlugin of local ephemeral disks on one host. The first
// Stage of an attachment makes its disk, a file cloned from the cached image, and its
// Unstage deletes it. After a restart of the host every disk is deleted, as no attachment
// from before is ever staged again.
//
// So nothing here is worth keeping over a loss of power, and only the images are synced.
// The records have to outlive the plugin's process, not the host.
package hostplugin

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/ectobase/ectobase/eri/capability"
	"github.com/ectobase/ectobase/eri/eristatus"
	corev1alpha1 "github.com/ectobase/ectobase/eri/gen/ectobase/eri/core/v1alpha1"
	identityv1alpha1 "github.com/ectobase/ectobase/eri/gen/ectobase/eri/identity/v1alpha1"
	volumepluginv1alpha1 "github.com/ectobase/ectobase/eri/gen/ectobase/eri/volumeplugin/v1alpha1"
	"github.com/ectobase/ectobase/eri/subject"

	"github.com/ectobase/ectobase-provider-local-ephemeral/internal/connection"
	"github.com/ectobase/ectobase-provider-local-ephemeral/internal/identity"
	"github.com/ectobase/ectobase-provider-local-ephemeral/internal/version"
)

// Options configure a Plugin.
type Options struct {
	// Dir has the disks, the cached images and the records, on a file system that clones
	// files (XFS or btrfs) and that nothing else fills. Required.
	Dir string
	// RunDir has the mark that the plugin began in this boot of the host (begun). It has
	// to be empty after a restart of the host. Required.
	RunDir string
	// Capacity is how many bytes the disks and the images may take, each with its full
	// size. Default: 95% of Dir's file system.
	Capacity int64
	// DiskGID is the group that may open the disks, besides root. Below 0: none.
	DiskGID int
	// Puller fetches images. Without it only blank disks are made.
	Puller Puller
	// Log receives what happens to disks. Default: slog.Default().
	Log *slog.Logger

	// clone makes dst share the content of src; tests replace it, where the file system
	// cannot. bootID reads the id of the host's boot. now is the time.
	clone  func(dst, src *os.File) error
	bootID func() (string, error)
	now    func() time.Time
}

// Plugin is the VolumePlugin of a host.
type Plugin struct {
	volumepluginv1alpha1.UnimplementedVolumePluginServer

	opts     Options
	identity *identity.Server
	boot     string

	// mu is held for a whole call. Making a disk is a clone, which copies no data.
	mu      sync.Mutex
	tracker *subject.Tracker
	records *records
	// lost: the records of this boot are gone. The host may have disks that guests use,
	// and nobody knows whose they are.
	lost   bool
	images cache
}

// New returns the Plugin of this host. It deletes what a boot before this one and an
// interrupted call left behind.
func New(o Options) (*Plugin, error) {
	if o.Dir == "" || o.RunDir == "" {
		return nil, errors.New("hostplugin: Dir and RunDir are required")
	}
	if o.Log == nil {
		o.Log = slog.Default()
	}
	if o.clone == nil {
		o.clone = func(dst, src *os.File) error { return unix.IoctlFileClone(int(dst.Fd()), int(src.Fd())) }
	}
	if o.now == nil {
		o.now = time.Now
	}
	if o.bootID == nil {
		o.bootID = kernelBootID
	}
	p := &Plugin{opts: o, tracker: subject.NewTracker(subject.NodeTier)}
	var err error
	if p.boot, err = o.bootID(); err != nil {
		return nil, fmt.Errorf("reading the boot id: %w", err)
	}
	if err := p.ours(); err != nil {
		return nil, err
	}
	// The hypervisor may run as another user, and has to reach the disks by their names.
	for _, dir := range []string{o.Dir, p.disksDir()} {
		if err := errors.Join(os.MkdirAll(dir, 0o711), os.Chmod(dir, 0o711)); err != nil {
			return nil, err
		}
	}
	if err := errors.Join(os.MkdirAll(p.imagesDir(), 0o700), os.MkdirAll(o.RunDir, 0o755)); err != nil {
		return nil, err
	}
	if err := p.tryClone(); err != nil {
		return nil, err
	}
	if o.Capacity <= 0 {
		var st unix.Statfs_t
		if err := unix.Statfs(o.Dir, &st); err != nil {
			return nil, fmt.Errorf("reading the size of the file system of %s: %w", o.Dir, err)
		}
		p.opts.Capacity = int64(st.Blocks) * st.Bsize / 100 * 95
	}
	if err := p.load(); err != nil {
		return nil, err
	}
	p.images.init(p)
	p.identity = identity.New(volumepluginv1alpha1.VolumePlugin_ServiceDesc.ServiceName,
		map[string]string{capability.VolumeDrivers: version.Driver, capability.SafeRetry: capability.SafeRetryStage}, p.ready)
	return p, nil
}

// Register installs the Plugin and its Identity on s.
func (p *Plugin) Register(s *grpc.Server) {
	identityv1alpha1.RegisterIdentityServer(s, p.identity)
	volumepluginv1alpha1.RegisterVolumePluginServer(s, p)
}

// Close ends the pulls. The disks stay, and a new Plugin finds them.
func (p *Plugin) Close() { p.images.close() }

func (p *Plugin) disksDir() string  { return filepath.Join(p.opts.Dir, "disks") }
func (p *Plugin) imagesDir() string { return filepath.Join(p.opts.Dir, "images") }

// disk is the path of attachment id's disk.
func (p *Plugin) disk(id string) string {
	return filepath.Join(p.disksDir(), url.PathEscape(id)+".raw")
}

func (p *Plugin) ready(context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.known()
}

// known is an error if the plugin lost the records of this boot. Then it does nothing at
// all until the host restarts or the records are back: it could give a guest's disk away.
func (p *Plugin) known() error {
	if p.lost {
		return status.Errorf(codes.FailedPrecondition, "the records of this boot are missing from %s; restart the host, which ends its VMs and deletes their disks", p.opts.Dir)
	}
	return nil
}

// tryClone fails unless files of Dir can be cloned.
func (p *Plugin) tryClone() error {
	src, err := os.CreateTemp(p.opts.Dir, "clone-*")
	if err != nil {
		return err
	}
	defer func() { _ = src.Close(); _ = os.Remove(src.Name()) }()
	dst, err := os.CreateTemp(p.opts.Dir, "clone-*")
	if err != nil {
		return err
	}
	defer func() { _ = dst.Close(); _ = os.Remove(dst.Name()) }()
	if _, err := src.Write(make([]byte, 4096)); err != nil {
		return err
	}
	if err := p.opts.clone(dst, src); err != nil {
		return fmt.Errorf("the file system of %s cannot clone files, which needs XFS or btrfs: %w", p.opts.Dir, err)
	}
	return nil
}

var digestForm = regexp.MustCompile(`^[a-z0-9]+:[a-f0-9]+$`)

// newAttachment is what req asks for, as the records have it.
func newAttachment(req *volumepluginv1alpha1.StageRequest) (*attachment, connection.Attributes, error) {
	conn := req.GetConnection()
	if conn.GetDriver() != version.Driver {
		return nil, connection.Attributes{}, status.Errorf(codes.InvalidArgument, "the connection has driver %q, not %s", conn.GetDriver(), version.Driver)
	}
	a, err := connection.Parse(conn.GetAttributes())
	if err != nil {
		return nil, a, status.Errorf(codes.InvalidArgument, "the connection: %v", err)
	}
	if a.Digest != "" && !digestForm.MatchString(a.Digest) {
		return nil, a, status.Errorf(codes.InvalidArgument, "the connection: %q is no digest", a.Digest)
	}
	return &attachment{VolumeID: req.GetVolumeId(), Epoch: req.GetEpoch(), ReadOnly: req.GetReadOnly(), SizeBytes: a.SizeBytes, Digest: a.Digest}, a, nil
}

// Stage makes the attachment's disk, unless it has one.
func (p *Plugin) Stage(_ context.Context, req *volumepluginv1alpha1.StageRequest) (*volumepluginv1alpha1.StageResponse, error) {
	id := req.GetAttachmentId()
	if id == "" || req.GetVolumeId() == "" {
		return nil, status.Error(codes.InvalidArgument, "Stage needs an attachment_id and a volume_id")
	}
	if req.GetEncryption() != nil {
		return nil, eristatus.Unsupported("local ephemeral disks are not encrypted")
	}
	mode, err := grantMode(req.GetMode())
	if err != nil {
		return nil, err
	}
	want, attrs, err := newAttachment(req)
	if err != nil {
		return nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.known(); err != nil {
		return nil, err
	}
	if host := req.GetHost(); !subject.OfBoot(host.GetGeneration(), p.boot) {
		return nil, eristatus.New(codes.FailedPrecondition, eristatus.ReasonStaleHostIncarnation, "generation %q of host %s is not of its present boot %s", host.GetGeneration(), host.GetName(), p.boot)
	}
	have := p.records.Attachments[id]
	if have != nil && have.VolumeID != want.VolumeID {
		return nil, eristatus.Conflict("attachment %s is of volume %s", id, have.VolumeID)
	}
	var image string
	if have == nil {
		// First, as a refusal leaves nothing behind.
		if image, err = p.prepare(id, attrs); err != nil {
			return nil, err
		}
		if err := p.dropOver(want.VolumeID, want.Epoch); err != nil {
			return nil, err
		}
	}
	if err := p.tracker.Acquire(want.VolumeID, id, want.Epoch, mode); err != nil {
		return nil, err
	}
	if have != nil {
		if *have != *want {
			return nil, eristatus.Conflict("attachment %s is already staged with different content", id)
		}
		if _, err := os.Stat(p.disk(id)); err != nil {
			// Another disk would be one that lost its content without a new run.
			return nil, status.Errorf(codes.Internal, "the disk of attachment %s is gone: %v", id, err)
		}
	} else {
		if err := p.makeDisk(id, image, want); err != nil {
			return nil, err
		}
		p.records.Attachments[id] = want
		p.opts.Log.Info("made a local ephemeral disk", "attachment", id, "volume", want.VolumeID, "bytes", want.SizeBytes, "image", want.Digest)
	}
	if err := p.save(); err != nil {
		return nil, err
	}
	return &volumepluginv1alpha1.StageResponse{Device: &corev1alpha1.VolumeDevice{Kind: &corev1alpha1.VolumeDevice_BlockPath{BlockPath: p.disk(id)}}}, nil
}

// prepare makes sure that there is room for a new disk, and returns the path of its image,
// "" for a blank one. While the image is pulled it is Unavailable.
func (p *Plugin) prepare(id string, a connection.Attributes) (image string, err error) {
	if a.Digest == "" {
		return "", p.fit(id, a.SizeBytes, "")
	}
	image = p.images.path(a.Digest)
	if _, err := os.Stat(image); err == nil {
		return image, p.fit(id, a.SizeBytes, a.Digest)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", status.Errorf(codes.Unavailable, "the cached image %s: %v", a.Digest, err)
	}
	if p.opts.Puller == nil {
		return "", eristatus.Unsupported("this host pulls no images")
	}
	if !p.images.pulling(a.Digest) {
		if err := p.images.waiting(a); err != nil {
			return "", err
		}
		if err := p.fit(id, a.SizeBytes+a.PullBytes, a.Digest); err != nil {
			return "", err
		}
	}
	return "", p.images.pull(a)
}

// fit is INSUFFICIENT_CAPACITY if bytes more have no room, for attachment id. It deletes
// cached images to make some, those not used for the longest time first, but not keep.
func (p *Plugin) fit(id string, bytes int64, keep string) error {
	var disks int64
	for _, a := range p.records.Attachments {
		if !a.Released {
			disks += a.SizeBytes
		}
	}
	return p.images.shrink(p.opts.Capacity-disks-bytes, keep, func(images int64) error {
		return eristatus.InsufficientCapacity("no room for the local ephemeral disk of attachment %s: it needs %d bytes, and of the %d here disks take %d and images in use %d", id, bytes, p.opts.Capacity, disks, images)
	})
}

// makeDisk makes attachment id's disk. One that a call before left without a record is
// replaced: no guest ever had it.
func (p *Plugin) makeDisk(id, image string, a *attachment) (err error) {
	path := p.disk(id)
	defer func() {
		if err == nil {
			return
		}
		_ = os.Remove(path)
		if errors.Is(err, unix.ENOSPC) {
			err = eristatus.InsufficientCapacity("no room for the local ephemeral disk of attachment %s: the file system of %s is full", id, p.opts.Dir)
			return
		}
		err = status.Errorf(codes.Unavailable, "making the disk of attachment %s: %v", id, err)
	}()
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	dst, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, dst.Close()) }()
	if image != "" {
		src, err := os.Open(image)
		if err != nil {
			return err
		}
		defer func() { _ = src.Close() }()
		if err := p.opts.clone(dst, src); err != nil {
			return err
		}
	}
	if err := dst.Truncate(a.SizeBytes); err != nil {
		return err
	}
	if p.opts.DiskGID >= 0 {
		return errors.Join(dst.Chown(-1, p.opts.DiskGID), dst.Chmod(0o660))
	}
	return nil
}

// Promote switches a migration target's disk to active.
func (p *Plugin) Promote(_ context.Context, req *volumepluginv1alpha1.PromoteRequest) (*volumepluginv1alpha1.PromoteResponse, error) {
	id := req.GetAttachmentId()
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.known(); err != nil {
		return nil, err
	}
	a := p.records.Attachments[id]
	if a == nil {
		return nil, status.Errorf(codes.NotFound, "attachment %s is not staged", id)
	}
	if a.VolumeID != req.GetVolumeId() || a.Epoch != req.GetEpoch() {
		return nil, eristatus.Conflict("attachment %s is of volume %s at epoch %d", id, a.VolumeID, a.Epoch)
	}
	if err := p.tracker.Promote(a.VolumeID, a.Epoch); err != nil {
		return nil, err
	}
	return &volumepluginv1alpha1.PromoteResponse{}, p.save()
}

// Unstage deletes the attachment's disk, with all that is on it, once no process has it
// open. It answers no statement: the backend needs none.
func (p *Plugin) Unstage(_ context.Context, req *volumepluginv1alpha1.UnstageRequest) (*volumepluginv1alpha1.UnstageResponse, error) {
	id, volumeID := req.GetAttachmentId(), req.GetVolumeId()
	if id == "" || volumeID == "" {
		return nil, status.Error(codes.InvalidArgument, "Unstage needs an attachment_id and a volume_id")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.known(); err != nil {
		return nil, err
	}
	a := p.records.Attachments[id]
	if a != nil {
		volumeID = a.VolumeID
	}
	if st, ok := p.tracker.Snapshot(volumeID); a == nil && ok && req.GetEpoch() <= st.FencedUpTo {
		return &volumepluginv1alpha1.UnstageResponse{}, nil // Its epoch is refused already (dropOver).
	}
	// From here on it is never staged again, whatever becomes of the disk.
	p.tracker.Tombstone(volumeID, id)
	if a == nil {
		p.records.Attachments[id] = &attachment{VolumeID: volumeID, Epoch: req.GetEpoch(), Released: true}
		return &volumepluginv1alpha1.UnstageResponse{}, p.save()
	}
	if a.Released {
		return &volumepluginv1alpha1.UnstageResponse{}, p.save()
	}
	path := p.disk(id)
	if err := unused(path); err != nil {
		return nil, errors.Join(p.save(), status.Errorf(codes.Unavailable, "the disk of attachment %s stays: %v", id, err))
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, status.Errorf(codes.Unavailable, "deleting the disk of attachment %s: %v", id, err)
	}
	a.Released = true
	p.opts.Log.Info("deleted a local ephemeral disk", "attachment", id, "volume", volumeID)
	return &volumepluginv1alpha1.UnstageResponse{}, p.save()
}

// unused is an error if another process has the file path open. The kernel gives a write
// lease only on a file that nobody else has open.
func unused(path string) error {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	_, err = unix.FcntlInt(f.Fd(), unix.F_SETLEASE, unix.F_WRLCK)
	if errors.Is(err, unix.EAGAIN) {
		return errors.New("a process has it open")
	}
	return err
}

func grantMode(m corev1alpha1.GrantMode) (subject.Mode, error) {
	switch m {
	case corev1alpha1.GrantMode_GRANT_MODE_ACTIVE:
		return subject.Active, nil
	case corev1alpha1.GrantMode_GRANT_MODE_MIGRATION_TARGET:
		return subject.MigrationTarget, nil
	}
	return 0, status.Errorf(codes.InvalidArgument, "grant mode %v is not allowed", m)
}

func kernelBootID() (string, error) {
	b, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	return strings.TrimSpace(string(b)), err
}
