// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package hostplugin

import (
	"context"
	"errors"
	"fmt"
	"maps"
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
	// pulls has the room that each running pull takes, by digest.
	pulls map[string]int64
	// failed are the images whose last pull failed. By reference too, so that one that names
	// a bad registry does not delay the same image from a good one.
	failed map[source]failure

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

type source struct{ reference, digest string }

// failure is what went wrong with an image, and when it is pulled again.
type failure struct {
	err   error
	wait  time.Duration
	again time.Time
}

// A failed pull waits, so that a broken image is not downloaded without end: firstWait, and
// after each further failure twice as long, up to maxWait. A failure is forgotten when nobody
// asked for the image for maxWait after that.
const (
	firstWait = 10 * time.Second
	maxWait   = 10 * time.Minute
)

func (c *cache) init(p *Plugin) {
	c.p, c.pulls, c.failed = p, map[string]int64{}, map[source]failure{}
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
	_, yes := c.pulls[digest]
	return yes
}

// waiting is Unavailable, with what went wrong the last time, while a must not be pulled
// again yet.
func (c *cache) waiting(a connection.Attributes) error {
	now := c.p.opts.now()
	maps.DeleteFunc(c.failed, func(_ source, f failure) bool { return now.After(f.again.Add(maxWait)) })
	if f, ok := c.failed[source{a.Reference, a.Digest}]; ok && now.Before(f.again) {
		return status.Errorf(codes.Unavailable, "pulling the image %s failed, and is tried again from %s: %s", a.Reference, f.again.UTC().Format(time.RFC3339), ocidisk.PublicError(f.err))
	}
	return nil
}

// pull starts to pull the image of a, unless it is on its way, and says so: Unavailable.
// Core repeats the Stage.
func (c *cache) pull(a connection.Attributes) error {
	src := source{a.Reference, a.Digest}
	if !c.pulling(a.Digest) {
		c.pulls[a.Digest] = a.PullBytes
		c.wg.Go(func() {
			start := time.Now()
			err := c.fetch(a)
			c.p.mu.Lock()
			defer c.p.mu.Unlock()
			// Together, or its room would count twice for a moment.
			delete(c.pulls, a.Digest)
			if err == nil {
				err = os.Rename(c.path(a.Digest)+partial, c.path(a.Digest))
			}
			if err == nil {
				delete(c.failed, src)
				c.p.opts.Log.Info("pulled an image", "image", a.Reference, "digest", a.Digest, "bytes", a.ImageBytes, "took", time.Since(start))
				return
			}
			wait := min(max(2*c.failed[src].wait, firstWait), maxWait)
			c.failed[src] = failure{err: err, wait: wait, again: c.p.opts.now().Add(wait)}
			c.p.opts.Log.Warn("pulling an image failed", "image", a.Reference, "digest", a.Digest, "wait", wait, "error", err)
		})
	}
	if f, ok := c.failed[src]; ok {
		return status.Errorf(codes.Unavailable, "pulling the image %s failed, and is tried again now: %s", a.Reference, ocidisk.PublicError(f.err))
	}
	return status.Errorf(codes.Unavailable, "the host is pulling the image %s", a.Reference)
}

// fetch pulls the image of a into the cache, under its name with partial. It is synced
// before it gets the right one: unlike the disks it is used after a loss of power.
func (c *cache) fetch(a connection.Attributes) (err error) {
	path := c.path(a.Digest)
	scratch := path + ".scratch" + partial
	if err := os.Mkdir(scratch, 0o700); err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(scratch) }()
	_ = os.Remove(path + partial)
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
	return f.Sync()
}

// shrink deletes images until they take no more than room, those used longest ago first,
// but not the one with digest keep, which counts as used now. If that is not enough it
// deletes none, and returns full with the bytes of the images that have to stay.
func (c *cache) shrink(room int64, keep string, full func(images int64) error) error {
	var stay int64
	for digest, bytes := range c.pulls {
		if digest != keep {
			stay += bytes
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
