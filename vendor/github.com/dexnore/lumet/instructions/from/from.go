// Package from provides option and reset-key types for the FROM instruction.
package from

import (
	"github.com/moby/buildkit/client/llb"
	dfcommand "github.com/moby/buildkit/frontend/dockerfile/command"
	ocispecs "github.com/opencontainers/image-spec/specs-go/v1"
)

// ResetKey identifies a base image configuration field that FROM --reset can clear.
type ResetKey = string

const (
	ResetCmd         ResetKey = dfcommand.Cmd
	ResetEntrypoint  ResetKey = dfcommand.Entrypoint
	ResetEnv         ResetKey = dfcommand.Env
	ResetExpose      ResetKey = dfcommand.Expose
	ResetHealthcheck ResetKey = dfcommand.Healthcheck
	ResetLabel       ResetKey = dfcommand.Label
	ResetOnbuild     ResetKey = dfcommand.Onbuild
	ResetShell       ResetKey = dfcommand.Shell
	ResetStopSignal  ResetKey = dfcommand.StopSignal
	ResetUser        ResetKey = dfcommand.User
	ResetVolume      ResetKey = dfcommand.Volume
	ResetWorkdir     ResetKey = dfcommand.Workdir
)

// Options configures a FROM instruction.
type Options struct {
	// As names the stage so later COPY --from, RUN --mount=from, or FROM can reference it.
	As string

	// Platform overrides the target platform for this stage's base image.
	Platform *ocispecs.Platform

	// Reset clears specified base image config fields (e.g. from.ResetEnv, from.ResetCmd).
	Reset []ResetKey

	// ResolveMode controls how the base image is resolved (e.g. llb.ResolveModeDefault).
	ResolveMode llb.ResolveMode

	// ImageOpts passes extra llb.ImageOption values when pulling an external image.
	ImageOpts []llb.ImageOption

	// Constraints passes extra llb.ConstraintsOpt values (e.g. source locations).
	Constraints []llb.ConstraintsOpt
}
