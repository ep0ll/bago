// Package run provides command, mount, network, security, device, and option
// types for the RUN instruction.
package run

import (
	"io"
	"os"
	"strings"

	"github.com/moby/buildkit/client/llb"
)

// Command represents what a RUN instruction executes.
type Command struct {
	Args         []string
	PrependShell bool
	ScriptName   string
	ScriptReader io.Reader
}

// Shell creates a shell-form RUN command (prepended with the stage's SHELL or default shell).
func Shell(cmd string) Command {
	return Command{
		Args:         []string{cmd},
		PrependShell: true,
	}
}

// Exec creates an exec-form RUN command (executed directly without a shell).
func Exec(args ...string) Command {
	return Command{
		Args:         args,
		PrependShell: false,
	}
}

// Script creates a RUN command backed by an io.Reader (replaces Dockerfile <<EOF heredocs).
// If the script begins with a shebang (#!) on non-Windows platforms, it is mounted
// as an executable file and invoked directly; otherwise it is passed to the shell.
func Script(name string, r io.Reader) Command {
	return Command{
		ScriptName:   name,
		ScriptReader: r,
	}
}

// ScriptString is a convenience wrapper around Script using strings.NewReader.
func ScriptString(name, script string) Command {
	return Script(name, strings.NewReader(script))
}

// MountType identifies the kind of mount attached to a RUN instruction.
type MountType = string

const (
	MountBind   MountType = "bind"
	MountCache  MountType = "cache"
	MountTmpfs  MountType = "tmpfs"
	MountSecret MountType = "secret"
	MountSSH    MountType = "ssh"
)

// CacheSharing controls concurrency for cache mounts.
type CacheSharing = string

const (
	SharingShared  CacheSharing = "shared"
	SharingPrivate CacheSharing = "private"
	SharingLocked  CacheSharing = "locked"
)

// NetworkMode controls network access for a RUN instruction.
type NetworkMode = string

const (
	NetworkDefault NetworkMode = "default"
	NetworkNone    NetworkMode = "none"
	NetworkHost    NetworkMode = "host"
)

// SecurityMode controls sandbox security for a RUN instruction.
type SecurityMode = string

const (
	SecuritySandbox  SecurityMode = "sandbox"
	SecurityInsecure SecurityMode = "insecure"
)

// Device requests a CDI device for a RUN instruction.
type Device struct {
	Name     string
	Optional bool
}

// Mount configures a mount for a RUN instruction.
type Mount struct {
	Type         MountType
	From         string
	FromState    *llb.State
	Source       string
	Target       string
	ReadOnly     bool
	CacheID      string
	CacheSharing CacheSharing
	UID          *int
	GID          *int
	Mode         *os.FileMode
	SizeLimit    int64
	Env          *string
	Required     bool
}

// MountOption configures a Mount.
type MountOption func(*Mount)

// From sets the stage or named context to mount from.
func From(stageOrContext string) MountOption {
	return func(m *Mount) { m.From = stageOrContext }
}

// FromState sets an explicit llb.State to mount from.
func FromState(st llb.State) MountOption {
	return func(m *Mount) { m.FromState = &st }
}

// SourcePath sets the source path within the mount's source state (or secret ID).
func SourcePath(src string) MountOption {
	return func(m *Mount) { m.Source = src }
}

// ReadOnly marks the mount as read-only.
func ReadOnly() MountOption {
	return func(m *Mount) { m.ReadOnly = true }
}

// ReadWrite marks the mount as read-write.
func ReadWrite() MountOption {
	return func(m *Mount) { m.ReadOnly = false }
}

// CacheID sets the persistent cache identifier for a cache mount.
func CacheID(id string) MountOption {
	return func(m *Mount) { m.CacheID = id }
}

// Sharing sets the cache sharing mode (SharingShared, SharingPrivate, SharingLocked).
func Sharing(s CacheSharing) MountOption {
	return func(m *Mount) { m.CacheSharing = s }
}

// UID sets the user ID for cache, secret, or SSH mounts.
func UID(uid int) MountOption {
	return func(m *Mount) { m.UID = &uid }
}

// GID sets the group ID for cache, secret, or SSH mounts.
func GID(gid int) MountOption {
	return func(m *Mount) { m.GID = &gid }
}

// Mode sets file permissions for cache, secret, or SSH mounts.
func Mode(mode os.FileMode) MountOption {
	return func(m *Mount) { m.Mode = &mode }
}

// SizeLimit sets the tmpfs size limit in bytes.
func SizeLimit(bytes int64) MountOption {
	return func(m *Mount) { m.SizeLimit = bytes }
}

// Target sets the mount target path inside the container.
func Target(path string) MountOption {
	return func(m *Mount) { m.Target = path }
}

// Env exposes a secret as an environment variable instead of (or in addition to) a file.
func Env(name string) MountOption {
	return func(m *Mount) { m.Env = &name }
}

// Required marks a secret or SSH mount as mandatory.
func Required() MountOption {
	return func(m *Mount) { m.Required = true }
}

// BindMount creates a bind mount (default read-only, matching Dockerfile).
func BindMount(target string, opts ...MountOption) Mount {
	m := Mount{Type: MountBind, Target: target, ReadOnly: true}
	for _, opt := range opts {
		if opt != nil {
			opt(&m)
		}
	}
	return m
}

// CacheMount creates a persistent cache mount.
func CacheMount(target string, opts ...MountOption) Mount {
	m := Mount{Type: MountCache, Target: target, CacheSharing: SharingShared}
	for _, opt := range opts {
		if opt != nil {
			opt(&m)
		}
	}
	return m
}

// TmpfsMount creates a tmpfs mount.
func TmpfsMount(target string, opts ...MountOption) Mount {
	m := Mount{Type: MountTmpfs, Target: target}
	for _, opt := range opts {
		if opt != nil {
			opt(&m)
		}
	}
	return m
}

// SecretMount creates a secret mount.
func SecretMount(id string, opts ...MountOption) Mount {
	m := Mount{Type: MountSecret, CacheID: id}
	for _, opt := range opts {
		if opt != nil {
			opt(&m)
		}
	}
	return m
}

// SSHMount creates an SSH agent socket mount.
func SSHMount(opts ...MountOption) Mount {
	m := Mount{Type: MountSSH}
	for _, opt := range opts {
		if opt != nil {
			opt(&m)
		}
	}
	return m
}

// Options configures a RUN instruction.
type Options struct {
	Mounts      []Mount
	Network     NetworkMode
	Security    SecurityMode
	Devices     []Device
	IgnoreCache bool
	CustomName  string
	Constraints []llb.ConstraintsOpt
}
