// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package hostplugin

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/ectobase/ectobase/pkg/ocidisk"

	"github.com/ectobase/ectobase-provider-local-ephemeral/internal/connection"
)

// Puller fetches images.
type Puller interface {
	// Pull writes the raw disk of bytes bytes in the artifact that reference and digest
	// name to the empty file to, and never more. scratch is an empty directory for what it
	// needs meanwhile. A pull that makes no progress has to end. The user gets the text of
	// ocidisk.PublicError, the log the error.
	Pull(ctx context.Context, reference, digest string, bytes int64, to *os.File, scratch string) error
}

// partial ends the name of an image that is not complete, and of its scratch directory.
const partial = ".part"

// cache are the images in imagesDir, each a raw file named by its digest. A disk is a
// clone and does not need its image any more, so any image may be deleted at any time.
// The Plugin's mu guards it.
type cache struct {
	p *Plugin
	// pulls are those that run, and those that failed and that no Stage heard of yet.
	pulls map[string]*pull

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// pull is one image on its way.
type pull struct {
	bytes int64
	done  bool
	err   error
}

func (c *cache) init(p *Plugin) {
	c.p, c.pulls = p, map[string]*pull{}
	c.ctx, c.cancel = context.WithCancel(context.Background())
	left, _ := filepath.Glob(filepath.Join(p.imagesDir(), "*"+partial))
	for _, f := range left {
		_ = os.RemoveAll(f)
	}
}

func (c *cache) close() {
	c.cancel()
	c.wg.Wait()
}

func (c *cache) path(digest string) string {
	return filepath.Join(c.p.imagesDir(), strings.ReplaceAll(digest, ":", "-")+".raw")
}

func (c *cache) pulling(digest string) bool {
	return c.pulls[digest] != nil && !c.pulls[digest].done
}

// pull starts to pull the image of a, unless it is on its way, and says so: Unavailable,
// with what went wrong the last time. Core repeats the Stage.
func (c *cache) pull(a connection.Attributes) error {
	last := c.pulls[a.Digest]
	if last != nil && !last.done {
		return status.Errorf(codes.Unavailable, "the host is pulling the image %s", a.Reference)
	}
	now := &pull{bytes: a.PullBytes}
	c.pulls[a.Digest] = now
	c.wg.Go(func() {
		start := time.Now()
		err := c.fetch(a)
		c.p.mu.Lock()
		defer c.p.mu.Unlock()
		if now.done, now.err = true, err; err == nil {
			delete(c.pulls, a.Digest)
			c.p.opts.Log.Info("pulled an image", "image", a.Reference, "digest", a.Digest, "bytes", a.ImageBytes, "took", time.Since(start))
			return
		}
		c.p.opts.Log.Warn("pulling an image failed", "image", a.Reference, "digest", a.Digest, "error", err)
	})
	if last != nil {
		return status.Errorf(codes.Unavailable, "pulling the image %s failed, and is tried again: %s", a.Reference, ocidisk.PublicError(last.err))
	}
	return status.Errorf(codes.Unavailable, "the host is pulling the image %s", a.Reference)
}

// fetch pulls the image of a into the cache. It is synced before it has its name: unlike
// the disks it is used after a loss of power.
func (c *cache) fetch(a connection.Attributes) (err error) {
	path := c.path(a.Digest)
	scratch := path + ".scratch" + partial
	if err := os.Mkdir(scratch, 0o700); err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(scratch) }()
	f, err := os.OpenFile(path+partial, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		if err = errors.Join(err, f.Close()); err != nil {
			_ = os.Remove(path + partial)
		}
	}()
	if err := c.p.opts.Puller.Pull(c.ctx, a.Reference, a.Digest, a.ImageBytes, f, scratch); err != nil {
		return err
	}
	if fi, err := f.Stat(); err != nil {
		return err
	} else if fi.Size() != a.ImageBytes {
		return fmt.Errorf("the disk in it has %d bytes, and its manifest says %d", fi.Size(), a.ImageBytes)
	}
	if err := f.Sync(); err != nil {
		return err
	}
	return os.Rename(path+partial, path)
}

// shrink deletes images until they take no more than room, those used longest ago first,
// but not the one with digest keep, which counts as used now. If that is not enough it
// deletes none, and returns full with the bytes of the images that have to stay.
func (c *cache) shrink(room int64, keep string, full func(images int64) error) error {
	var stay int64
	for digest, p := range c.pulls {
		if !p.done && digest != keep {
			stay += p.bytes
		}
	}
	files, err := filepath.Glob(filepath.Join(c.p.imagesDir(), "*.raw"))
	if err != nil {
		return err
	}
	type cached struct {
		path string
		os.FileInfo
	}
	var spare []cached
	for _, f := range files {
		fi, err := os.Lstat(f)
		if err != nil {
			return status.Errorf(codes.Unavailable, "the cached image %s: %v", f, err)
		}
		if !fi.Mode().IsRegular() {
			continue
		}
		if keep != "" && f == c.path(keep) {
			stay += fi.Size()
			_ = os.Chtimes(f, time.Now(), time.Now())
			continue
		}
		spare = append(spare, cached{f, fi})
	}
	if stay > room {
		return full(stay)
	}
	slices.SortFunc(spare, func(a, b cached) int { return a.ModTime().Compare(b.ModTime()) })
	total := stay
	for _, i := range spare {
		total += i.Size()
	}
	for _, i := range spare {
		if total <= room {
			break
		}
		if err := os.Remove(i.path); err != nil {
			return status.Errorf(codes.Unavailable, "deleting a cached image: %v", err)
		}
		total -= i.Size()
		c.p.opts.Log.Info("deleted a cached image to make room", "path", i.path)
	}
	return nil
}
