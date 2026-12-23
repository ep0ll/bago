package instructions

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/containerd/platforms"
	"github.com/dexnore/lumet/instructions/from"
	"github.com/moby/buildkit/client/llb"
	"github.com/moby/buildkit/client/llb/sourceresolver"
	dfcommand "github.com/moby/buildkit/frontend/dockerfile/command"
	"github.com/moby/buildkit/frontend/dockerfile/shell"
	"github.com/moby/buildkit/util/system"
	dockerspec "github.com/moby/docker-image-spec/specs-go/v1"
	ocispecs "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/pkg/errors"
)

const emptyImageName = "scratch"

// From initializes a build stage from an image reference, "scratch", or a
// previously registered stage name.
func From(image string, opts from.Options) Instruction {
	return InstructionFunc(func(ctx context.Context, s *State) error {
		return applyFrom(ctx, s, image, opts)
	})
}

// FromScratch initializes a build stage from an empty scratch filesystem.
func FromScratch(opts from.Options) Instruction {
	return From(emptyImageName, opts)
}

// FromStage initializes a build stage by inheriting directly from an existing *State.
func FromStage(base *State, opts from.Options) Instruction {
	return InstructionFunc(func(ctx context.Context, s *State) error {
		if base == nil {
			return errors.New("base stage cannot be nil")
		}
		return inheritStage(ctx, s, base, opts)
	})
}

func applyFrom(ctx context.Context, s *State, baseName string, opts from.Options) error {
	// Expand any global ARGs in the base image name.
	if expanded, _, err := s.ShellLex.ProcessWord(baseName, s.GlobalArgs); err == nil && expanded != "" {
		baseName = expanded
	}

	platform := s.TargetPlatform
	if opts.Platform != nil {
		platform = platforms.Normalize(*opts.Platform)
	}
	s.Platform = platform

	if opts.As != "" {
		s.StageName = opts.As
	}

	// 1. Check if baseName refers to a previously registered stage.
	if base, ok := s.Stage(baseName); ok {
		return inheritStage(ctx, s, base, opts)
	}

	// 2. Check if baseName is "scratch".
	if strings.EqualFold(baseName, emptyImageName) {
		s.LLB = llb.Scratch()
		s.Image = newEmptyImage(platform)
		s.OnBuildHooks = nil
		s.WorkdirSet = false
		s.CmdSet = false
		s.EntrypointSet = false
		s.HealthcheckSet = false
		return finalizeFromStage(ctx, s, opts, true)
	}

	// 3. Check custom ContextResolver (e.g. named contexts).
	if s.ContextResolver != nil {
		if st, img, err := s.ContextResolver(ctx, baseName); err == nil {
			s.LLB = st
			if img != nil {
				s.Image = cloneDockerImage(img)
			} else {
				s.Image = newEmptyImage(platform)
			}
			return finalizeFromStage(ctx, s, opts, img != nil)
		}
	}

	// 4. Check ImageMetaResolver if provided.
	if s.ImageMetaResolver != nil {
		st, img, err := s.ImageMetaResolver(ctx, baseName, &platform)
		if err != nil {
			return err
		}
		s.LLB = st
		if img != nil {
			s.Image = cloneDockerImage(img)
		} else {
			s.Image = newEmptyImage(platform)
		}
		return finalizeFromStage(ctx, s, opts, img != nil)
	}

	// 5. Resolve image config via GatewayClient when available.
	if s.GatewayClient != nil {
		imr := sourceresolver.NewImageMetaResolver(s.GatewayClient)
		resolveRef, dgst, dt, err := imr.ResolveImageConfig(ctx, baseName, sourceresolver.Opt{
			LogName: fmt.Sprintf("[internal] load metadata for %s", baseName),
			ImageOpt: &sourceresolver.ResolveImageOpt{
				Platform:    &platform,
				ResolveMode: opts.ResolveMode.String(),
			},
		})
		if err != nil {
			return err
		}
		var img dockerspec.DockerOCIImage
		if err := json.Unmarshal(dt, &img); err != nil {
			return errors.Wrapf(err, "failed to unmarshal image config for %s", baseName)
		}
		if resolveRef == "" {
			resolveRef = baseName
		}
		if dgst != "" && !strings.Contains(resolveRef, "@") {
			resolveRef = resolveRef + "@" + dgst.String()
		}
		s.LLB = buildImageLLB(s, resolveRef, platform, opts)
		s.Image = cloneDockerImage(&img)
		return finalizeFromStage(ctx, s, opts, true)
	}

	// 6. Default: construct llb.Image directly without overwriting the base image's native ENV/PATH.
	s.LLB = buildImageLLB(s, baseName, platform, opts)
	s.Image = newEmptyImage(platform)
	return finalizeFromStage(ctx, s, opts, false)
}

func finalizeFromStage(ctx context.Context, s *State, opts from.Options, hasImageConfig bool) error {
	s.BaseImage = cloneDockerImage(s.Image)
	if err := initFromBaseImage(ctx, s, opts, hasImageConfig); err != nil {
		return err
	}
	if opts.As != "" {
		s.AddStage(opts.As, s)
	}
	return nil
}

func buildImageLLB(s *State, baseName string, platform ocispecs.Platform, opts from.Options) llb.State {
	rawCmd := fmt.Sprintf("FROM %s", baseName)
	imgOpts := []llb.ImageOption{
		dfCmd(rawCmd),
		llb.Platform(platform),
		opts.ResolveMode,
		llb.WithCustomName(s.prefixCommand(rawCmd)),
	}
	imgOpts = append(imgOpts, opts.ImageOpts...)
	for _, c := range s.Constraints {
		imgOpts = append(imgOpts, c)
	}
	for _, c := range opts.Constraints {
		imgOpts = append(imgOpts, c)
	}
	return llb.Image(baseName, imgOpts...)
}

func inheritStage(ctx context.Context, s *State, base *State, opts from.Options) error {
	s.LLB = base.LLB
	s.Platform = base.Platform
	s.Image = cloneDockerImage(base.Image)
	// ONBUILD triggers do not carry over as config to grandchildren.
	s.Image.Config.OnBuild = nil
	s.OnBuildHooks = nil
	s.BaseImage = cloneDockerImage(base.BaseImage)
	s.WorkdirSet = base.WorkdirSet
	s.StageArgs = append(s.StageArgs, base.StageArgs...)
	for p := range base.Paths {
		s.Paths[p] = struct{}{}
	}
	resetBaseConfig(s, opts.Reset)
	applyPlatformMetaArgs(s)
	if err := triggerOnBuild(ctx, s, base.OnBuildHooks, base.Image.Config.OnBuild, opts); err != nil {
		return err
	}
	if opts.As != "" {
		s.StageName = opts.As
		s.AddStage(opts.As, s)
	}
	return nil
}

func initFromBaseImage(ctx context.Context, s *State, opts from.Options, hasImageConfig bool) error {
	if hasImageConfig {
		// Ensure PATH is populated when the base image didn't define one (except Windows).
		if _, ok := shell.EnvsFromSlice(s.Image.Config.Env).Get("PATH"); !ok && s.Platform.OS != "windows" {
			s.Image.Config.Env = append(s.Image.Config.Env, "PATH="+system.DefaultPathEnv(s.Platform.OS))
		}
		for _, envStr := range s.Image.Config.Env {
			k, v := parseKeyValue(envStr)
			s.LLB = s.LLB.AddEnv(k, v)
		}
	}
	if s.Hostname != "" {
		s.LLB = s.LLB.Hostname(s.Hostname)
	}
	if s.Image.Config.User != "" {
		s.LLB = s.LLB.User(s.Image.Config.User)
	}
	if s.Image.Config.WorkingDir != "" {
		wd := system.ToSlash(s.Image.Config.WorkingDir, s.Platform.OS)
		s.LLB = s.LLB.Dir(wd)
	}
	s.LLB = s.LLB.Network(s.NetworkMode)
	resetBaseConfig(s, opts.Reset)
	applyPlatformMetaArgs(s)

	onbuilds := slices.Clone(s.Image.Config.OnBuild)
	s.Image.Config.OnBuild = nil
	return triggerOnBuild(ctx, s, nil, onbuilds, opts)
}

func isOnbuildDisabled(s *State, opts from.Options) (bool, error) {
	if s.DisableOnbuild || slices.Contains(opts.Reset, dfcommand.Onbuild) {
		return true, nil
	}
	if v, ok := s.BuildArgs["BUILDKIT_DISABLE_ONBUILD"]; ok && v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return false, errors.Wrapf(err, "invalid BUILDKIT_DISABLE_ONBUILD value %q", v)
		}
		return b, nil
	}
	if v, ok := s.GlobalArgs.Get("BUILDKIT_DISABLE_ONBUILD"); ok && v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return false, errors.Wrapf(err, "invalid BUILDKIT_DISABLE_ONBUILD value %q", v)
		}
		return b, nil
	}
	return false, nil
}

func triggerOnBuild(ctx context.Context, s *State, hooks []Instruction, exprs []string, opts from.Options) error {
	disabled, err := isOnbuildDisabled(s, opts)
	if err != nil {
		return err
	}
	if disabled {
		s.OnBuildHooks = nil
		s.Image.Config.OnBuild = nil
		return nil
	}

	prev := s.CmdIsOnBuild
	s.CmdIsOnBuild = true
	defer func() { s.CmdIsOnBuild = prev }()

	if len(hooks) > 0 {
		for _, h := range hooks {
			if h == nil {
				continue
			}
			if err := h.Apply(ctx, s); err != nil {
				return err
			}
		}
		return nil
	}

	if len(exprs) > 0 {
		parseFn := s.OnBuildParser
		if parseFn == nil {
			parseFn = ParseOnBuildInstruction
		}
		for _, expr := range exprs {
			instr, err := parseFn(expr)
			if err != nil {
				return err
			}
			if instr != nil {
				if err := instr.Apply(ctx, s); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func resetBaseConfig(s *State, keys []from.ResetKey) {
	for _, k := range keys {
		switch k {
		case dfcommand.Cmd:
			s.Image.Config.Cmd = nil
		case dfcommand.Entrypoint:
			s.Image.Config.Entrypoint = nil
		case dfcommand.Env:
			for _, env := range slices.Clone(s.Image.Config.Env) {
				key, _ := parseKeyValue(env)
				unsetEnvInState(s, key)
			}
		case dfcommand.Expose:
			s.Image.Config.ExposedPorts = nil
		case dfcommand.Healthcheck:
			s.Image.Config.Healthcheck = nil
		case dfcommand.Label:
			s.Image.Config.Labels = nil
		case dfcommand.Shell:
			s.Image.Config.Shell = nil
		case dfcommand.StopSignal:
			s.Image.Config.StopSignal = ""
		case dfcommand.User:
			s.Image.Config.User = ""
			s.LLB = s.LLB.User("")
		case dfcommand.Volume:
			s.Image.Config.Volumes = nil
		case dfcommand.Workdir:
			s.Image.Config.WorkingDir = ""
			s.LLB = s.LLB.Dir("/")
			s.WorkdirSet = true
		}
	}
	if len(keys) > 0 && len(s.Image.Config.Cmd) == 0 && len(s.Image.Config.Entrypoint) == 0 {
		s.Image.Config.ArgsEscaped = false //nolint:staticcheck
	}
}

func applyPlatformMetaArgs(s *State) {
	tp := s.TargetPlatform
	bp := s.BuildPlatform
	meta := map[string]string{
		"TARGETPLATFORM": platforms.FormatAll(tp),
		"TARGETOS":       tp.OS,
		"TARGETARCH":     tp.Architecture,
		"TARGETVARIANT":  tp.Variant,
		"BUILDPLATFORM":  platforms.FormatAll(bp),
		"BUILDOS":        bp.OS,
		"BUILDARCH":      bp.Architecture,
		"BUILDVARIANT":   bp.Variant,
	}
	for k, v := range meta {
		s.GlobalArgs = s.GlobalArgs.AddOrReplace(k, v)
	}
}

func unsetEnvInState(s *State, key string) {
	for _, k := range s.Env(context.Background()).Keys() {
		if shell.EqualEnvKeys(k, key) {
			s.LLB = s.LLB.DelEnv(k)
		}
	}
	s.Image.Config.Env = delEnvSlice(s.Image.Config.Env, key)
	s.StageArgs = slices.DeleteFunc(s.StageArgs, func(arg ArgValue) bool {
		return shell.EqualEnvKeys(arg.Key, key)
	})
}

var _ = (*dockerspec.DockerOCIImage)(nil)
var _ = ocispecs.Platform{}
