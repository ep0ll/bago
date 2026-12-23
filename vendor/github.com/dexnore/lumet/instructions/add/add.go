// Package add provides source, destination, and option types for the ADD instruction.
package add

import (
	"bytes"
	"io"
	"strings"

	"github.com/moby/buildkit/client/llb"
)

// InlineSource represents an in-memory or streamed file source backed by an io.Reader.
type InlineSource struct {
	Name   string
	Reader io.Reader
	Expand bool
}

// Source represents one or more path, URL, git ref, or inline io.Reader sources for ADD.
type Source struct {
	Paths   []string
	Inlines []InlineSource
}

// Src specifies one or more local paths, HTTP(S) URLs, or Git refs to add.
func Src(srcs ...string) Source {
	return Source{Paths: srcs}
}

// Reader creates an inline file source from an io.Reader, written to dest as name.
func Reader(name string, r io.Reader) Source {
	return Source{Inlines: []InlineSource{{Name: name, Reader: r}}}
}

// ExpandReader creates an inline file source whose contents undergo env/arg expansion.
func ExpandReader(name string, r io.Reader) Source {
	return Source{Inlines: []InlineSource{{Name: name, Reader: r, Expand: true}}}
}

// Bytes creates an inline file source from a byte slice.
func Bytes(name string, data []byte) Source {
	return Reader(name, bytes.NewReader(data))
}

// String creates an inline file source from a string.
func String(name string, data string) Source {
	return Reader(name, strings.NewReader(data))
}

// Merge combines multiple Source values into a single Source.
func Merge(srcs ...Source) Source {
	var out Source
	for _, s := range srcs {
		out.Paths = append(out.Paths, s.Paths...)
		out.Inlines = append(out.Inlines, s.Inlines...)
	}
	return out
}

// Destination specifies the target path in the container filesystem.
type Destination string

// Dest constructs a Destination path.
func Dest(path string) Destination {
	return Destination(path)
}

// Options configures an ADD instruction.
type Options struct {
	// Chown sets ownership (user:group or uid:gid) on added files.
	Chown string

	// Chmod sets file permissions (octal string or symbolic mode) on added files.
	Chmod string

	// Link creates an independent layer merged via LLB MergeOp.
	Link bool

	// Exclude lists glob patterns to exclude.
	Exclude []string

	// KeepGitDir preserves the .git directory when adding from a Git source.
	KeepGitDir *bool

	// Checksum verifies the digest of an HTTP(S) or Git source.
	Checksum string

	// Unpack controls archive extraction (defaults to true for local archives, false for HTTP).
	Unpack *bool

	// Constraints passes extra llb.ConstraintsOpt values (e.g. source locations).
	Constraints []llb.ConstraintsOpt
}
