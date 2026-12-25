// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

// Command ectobase-local-ephemeral-volumeplugin is the VolumePlugin of one host for local
// ephemeral disks. The disks are files on the host, and stay when the plugin restarts.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"google.golang.org/grpc"
	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/ectobase/ectobase/eri/socket"

	"github.com/ectobase/ectobase-provider-local-ephemeral/internal/probe"
	"github.com/ectobase/ectobase-provider-local-ephemeral/pkg/hostplugin"
	"github.com/ectobase/ectobase-provider-local-ephemeral/pkg/images"
)

const defaultEndpoint = "unix:///run/ectobase/plugins/local-ephemeral-volume-plugin.sock"

func main() { os.Exit(run(os.Args[1:])) }

func run(args []string) int {
	if len(args) > 0 && args[0] == "probe" {
		return probe.Run(args[1:], defaultEndpoint, os.Stderr)
	}
	c, err := parseFlags(args)
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := serve(ctx, c); err != nil {
		c.options.Log.Error("running the VolumePlugin", "error", err)
		return 1
	}
	return 0
}

type config struct {
	endpoint string
	puller   images.Puller
	options  hostplugin.Options
}

// newFlagSet returns the binary's flags, and a function that checks them once parsed.
func newFlagSet() (*flag.FlagSet, func() (*config, error)) {
	fs := flag.NewFlagSet("ectobase-local-ephemeral-volumeplugin", flag.ContinueOnError)
	c := &config{}
	o := &c.options
	var level slog.Level
	fs.StringVar(&c.endpoint, "endpoint", defaultEndpoint, "Unix socket to serve, in the computelet's --plugin-dir.")
	fs.StringVar(&o.Dir, "dir", "/var/lib/ectobase/local-ephemeral", "Directory of the disks, the cached images and the records, on XFS or btrfs. Give it a file system of its own: a guest whose disk finds that file system full gets write errors.")
	fs.StringVar(&o.RunDir, "run-dir", "/run/ectobase", "Directory that is empty after a restart of the host, for the mark that the plugin began.")
	capacity := fs.String("capacity", "", "How much the disks and the cached images may take together, each with its full size, e.g. 800Gi. Empty: 95% of the file system.")
	group := fs.String("disk-group", "", "Group (name or id) that may open the disks, for a hypervisor that does not run as root. Empty: root only.")
	fs.StringVar(&c.puller.Tools.QemuImg, "qemu-img", "qemu-img", "qemu-img binary, for images that are qcow2.")
	fs.StringVar(&c.puller.Tools.Prlimit, "prlimit", "prlimit", "util-linux prlimit, which runs qemu-img under resource limits.")
	c.puller.BindFlags(fs)
	fs.TextVar(&level, "log-level", slog.LevelInfo, "Log level: debug, info, warn or error.")
	return fs, func() (*config, error) {
		if fs.NArg() > 0 {
			return nil, fmt.Errorf("unexpected arguments: %q", fs.Args())
		}
		o.Log = slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
		if *capacity != "" {
			q, err := resource.ParseQuantity(*capacity)
			if err != nil || q.Value() <= 0 {
				return nil, fmt.Errorf("--capacity %q is no size", *capacity)
			}
			o.Capacity = q.Value()
		}
		for _, tool := range []string{c.puller.Tools.QemuImg, c.puller.Tools.Prlimit} {
			if _, err := exec.LookPath(tool); err != nil {
				return nil, fmt.Errorf("--qemu-img and --prlimit: %w", err)
			}
		}
		o.Puller = &c.puller
		var err error
		if o.DiskGID, err = gid(*group); err != nil {
			return nil, fmt.Errorf("--disk-group: %w", err)
		}
		return c, nil
	}
}

func parseFlags(args []string) (*config, error) {
	fs, finish := newFlagSet()
	if err := fs.Parse(args); err != nil {
		return nil, err
	}
	return finish()
}

// gid is the id of a group given by name or id, and -1 for none.
func gid(group string) (int, error) {
	if group == "" {
		return -1, nil
	}
	if id, err := strconv.Atoi(group); err == nil && id >= 0 {
		return id, nil
	}
	g, err := user.LookupGroup(group)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(g.Gid)
}

// serve serves the VolumePlugin until ctx ends.
func serve(ctx context.Context, c *config) error {
	log := c.options.Log
	unlock, err := lock(ctx, c.options.Dir, log)
	if err != nil {
		return err
	}
	defer unlock()
	p, err := hostplugin.New(c.options)
	if err != nil {
		return err
	}
	defer p.Close()
	path := strings.TrimPrefix(c.endpoint, "unix://")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	lis, err := socket.Listen(c.endpoint)
	if err != nil {
		return err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		return err
	}
	srv := grpc.NewServer()
	p.Register(srv)
	failed := make(chan error, 1)
	go func() { failed <- srv.Serve(lis) }()
	log.Info("serving the VolumePlugin", "endpoint", c.endpoint, "dir", c.options.Dir)
	select {
	case <-ctx.Done():
		srv.GracefulStop()
		return nil
	case err := <-failed:
		return err
	}
}

// lock waits until no other plugin uses dir, as the one before may still be ending.
func lock(ctx context.Context, dir string, log *slog.Logger) (unlock func(), err error) {
	if err := os.MkdirAll(dir, 0o711); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	for waited := false; ; waited = true {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() { _ = f.Close() }, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			_ = f.Close()
			return nil, fmt.Errorf("locking %s: %w", f.Name(), err)
		}
		if !waited {
			log.Warn("another plugin uses the directory: waiting for its end", "dir", dir)
		}
		select {
		case <-ctx.Done():
			_ = f.Close()
			return nil, ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
}
