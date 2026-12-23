// Package copy provides source, destination, and option types for the COPY instruction.
package copy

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

// Source represents one or more path or inline io.Reader sources for COPY.
type Source struct {
	Paths   []string
	Inlines []InlineSource
}

// Src specifies one or more file or directory paths to copy.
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

// Options configures a COPY instruction.
type Options struct {
	// From copies from a named stage or named build context instead of the main build context.
	From string

	// FromState copies directly from the given llb.State, overriding From if set.
	FromState *llb.State

	// Chown sets ownership (user:group or uid:gid) on copied files.
	Chown string

	// Chmod sets file permissions (octal string or symbolic mode) on copied files.
	Chmod string

	// Link creates an independent layer merged via LLB MergeOp.
	Link bool

	// Exclude lists glob patterns to exclude from copying.
	Exclude []string

	// Parents preserves relative parent directory structure (supports /./ pivot).
	Parents bool

	// Constraints passes extra llb.ConstraintsOpt values (e.g. source locations).
	Constraints []llb.ConstraintsOpt
}
