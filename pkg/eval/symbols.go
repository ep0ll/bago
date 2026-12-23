package eval

import (
	"context"
	"reflect"

	"github.com/containerd/platforms"
	"github.com/dexnore/bago/pkg/bakego"
	"github.com/moby/buildkit/client/llb"
	ocispecs "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/traefik/yaegi/interp"
)

// Symbols returns the Yaegi interp.Exports table exposing bago's programmable
// bake API (bakego), core BuildKit LLB constructors and options (llb), OCI
// platform specs (v1), and containerd platform helpers (platforms).
func Symbols() interp.Exports {
	return interp.Exports{
		"github.com/dexnore/bago/pkg/bakego/bakego": {
			// Constants
			"DefaultLLBDockerfile": reflect.ValueOf(bakego.DefaultLLBDockerfile),

			// Context & lifecycle
			"NewContext":       reflect.ValueOf(bakego.NewContext),
			"SetActiveContext": reflect.ValueOf(bakego.SetActiveContext),
			"Active":           reflect.ValueOf(bakego.Active),

			// Target & composition
			"NewTarget": reflect.ValueOf(bakego.NewTarget),

			// Context sources
			"LocalContext":  reflect.ValueOf(bakego.LocalContext),
			"GitContext":    reflect.ValueOf(bakego.GitContext),
			"HTTPContext":   reflect.ValueOf(bakego.HTTPContext),
			"ImageContext":  reflect.ValueOf(bakego.ImageContext),
			"TargetContext": reflect.ValueOf(bakego.TargetContext),
			"StageContext":  reflect.ValueOf(bakego.StageContext),
			"LLBContext":    reflect.ValueOf(bakego.LLBContext),

			// Outputs
			"OutputDocker":    reflect.ValueOf(bakego.OutputDocker),
			"OutputRegistry":  reflect.ValueOf(bakego.OutputRegistry),
			"OutputCacheOnly": reflect.ValueOf(bakego.OutputCacheOnly),
			"OutputLocal":     reflect.ValueOf(bakego.OutputLocal),
			"OutputOCI":       reflect.ValueOf(bakego.OutputOCI),
			"OutputTar":       reflect.ValueOf(bakego.OutputTar),
			"OutputImage":     reflect.ValueOf(bakego.OutputImage),

			// Caches
			"CacheRegistry": reflect.ValueOf(bakego.CacheRegistry),
			"CacheLocal":    reflect.ValueOf(bakego.CacheLocal),
			"CacheGHA":      reflect.ValueOf(bakego.CacheGHA),

			// Secrets & SSH
			"SecretEnv":  reflect.ValueOf(bakego.SecretEnv),
			"SecretFile": reflect.ValueOf(bakego.SecretFile),
			"SSHDefault": reflect.ValueOf(bakego.SSHDefault),
			"SSHKey":     reflect.ValueOf(bakego.SSHKey),

			// Attestations
			"AttestSBOM":       reflect.ValueOf(bakego.AttestSBOM),
			"AttestProvenance": reflect.ValueOf(bakego.AttestProvenance),

			// Frontends & stage resolution
			"Dockerfile":               reflect.ValueOf(bakego.Dockerfile),
			"CustomFrontend":           reflect.ValueOf(bakego.CustomFrontend),
			"WithFrontendContext":      reflect.ValueOf(bakego.WithFrontendContext),
			"WithFrontendArg":          reflect.ValueOf(bakego.WithFrontendArg),
			"WithFrontendOpt":          reflect.ValueOf(bakego.WithFrontendOpt),
			"DecodeOutline":            reflect.ValueOf(bakego.DecodeOutline),
			"DecodeTargets":            reflect.ValueOf(bakego.DecodeTargets),
			"NewBuildKitStageResolver": reflect.ValueOf(bakego.NewBuildKitStageResolver),

			// Types
			"Context":               reflect.ValueOf((*bakego.Context)(nil)),
			"Group":                 reflect.ValueOf((*bakego.Group)(nil)),
			"Target":                reflect.ValueOf((*bakego.Target)(nil)),
			"ContextSource":         reflect.ValueOf((*bakego.ContextSource)(nil)),
			"Output":                reflect.ValueOf((*bakego.Output)(nil)),
			"Cache":                 reflect.ValueOf((*bakego.Cache)(nil)),
			"Secret":                reflect.ValueOf((*bakego.Secret)(nil)),
			"SSH":                   reflect.ValueOf((*bakego.SSH)(nil)),
			"Attest":                reflect.ValueOf((*bakego.Attest)(nil)),
			"Policy":                reflect.ValueOf((*bakego.Policy)(nil)),
			"Resources":             reflect.ValueOf((*bakego.Resources)(nil)),
			"Frontend":              reflect.ValueOf((*bakego.Frontend)(nil)),
			"FrontendOption":        reflect.ValueOf((*bakego.FrontendOption)(nil)),
			"StageRef":              reflect.ValueOf((*bakego.StageRef)(nil)),
			"Outline":               reflect.ValueOf((*bakego.Outline)(nil)),
			"OutlineArg":            reflect.ValueOf((*bakego.OutlineArg)(nil)),
			"OutlineSecret":         reflect.ValueOf((*bakego.OutlineSecret)(nil)),
			"OutlineSSH":            reflect.ValueOf((*bakego.OutlineSSH)(nil)),
			"FrontendTarget":        reflect.ValueOf((*bakego.FrontendTarget)(nil)),
			"StageResolver":         reflect.ValueOf((*bakego.StageResolver)(nil)),
			"BuildKitStageResolver": reflect.ValueOf((*bakego.BuildKitStageResolver)(nil)),
			"ResolvedResult":        reflect.ValueOf((*bakego.ResolvedResult)(nil)),

			// Interface wrappers
			"_StageResolver": reflect.ValueOf((*_bakego_StageResolver)(nil)),
		},

		"github.com/moby/buildkit/client/llb/llb": {
			// Platform constraint vars
			"LinuxAmd64":   reflect.ValueOf(llb.LinuxAmd64),
			"LinuxArmhf":   reflect.ValueOf(llb.LinuxArmhf),
			"LinuxArm":     reflect.ValueOf(llb.LinuxArm),
			"LinuxArmel":   reflect.ValueOf(llb.LinuxArmel),
			"LinuxArm64":   reflect.ValueOf(llb.LinuxArm64),
			"LinuxS390x":   reflect.ValueOf(llb.LinuxS390x),
			"LinuxPpc64":   reflect.ValueOf(llb.LinuxPpc64),
			"LinuxPpc64le": reflect.ValueOf(llb.LinuxPpc64le),
			"LinuxRiscv64": reflect.ValueOf(llb.LinuxRiscv64),
			"Darwin":       reflect.ValueOf(llb.Darwin),
			"Windows":      reflect.ValueOf(llb.Windows),

			// Sources & state combinators
			"Scratch": reflect.ValueOf(llb.Scratch),
			"Image":   reflect.ValueOf(llb.Image),
			"Local":   reflect.ValueOf(llb.Local),
			"HTTP":    reflect.ValueOf(llb.HTTP),
			"Git":     reflect.ValueOf(llb.Git),
			"Merge":   reflect.ValueOf(llb.Merge),
			"Diff":    reflect.ValueOf(llb.Diff),

			// File actions
			"Mkdir":   reflect.ValueOf(llb.Mkdir),
			"Mkfile":  reflect.ValueOf(llb.Mkfile),
			"Copy":    reflect.ValueOf(llb.Copy),
			"Rm":      reflect.ValueOf(llb.Rm),
			"Symlink": reflect.ValueOf(llb.Symlink),

			// Run / Exec options
			"Shlex":          reflect.ValueOf(llb.Shlex),
			"Shlexf":         reflect.ValueOf(llb.Shlexf),
			"Args":           reflect.ValueOf(llb.Args),
			"ReadonlyRootFS": reflect.ValueOf(llb.ReadonlyRootFS),
			"WithProxy":      reflect.ValueOf(llb.WithProxy),

			// State metadata options
			"AddEnv":  reflect.ValueOf(llb.AddEnv),
			"AddEnvf": reflect.ValueOf(llb.AddEnvf),
			"Dir":     reflect.ValueOf(llb.Dir),
			"User":    reflect.ValueOf(llb.User),

			// Local / source options
			"IncludePatterns": reflect.ValueOf(llb.IncludePatterns),
			"ExcludePatterns": reflect.ValueOf(llb.ExcludePatterns),
			"FollowPaths":     reflect.ValueOf(llb.FollowPaths),
			"SharedKeyHint":   reflect.ValueOf(llb.SharedKeyHint),
			"Chmod":           reflect.ValueOf(llb.Chmod),
			"Chown":           reflect.ValueOf(llb.Chown),

			// Constraints options
			"Platform":        reflect.ValueOf(llb.Platform),
			"Require":         reflect.ValueOf(llb.Require),
			"WithCustomName":  reflect.ValueOf(llb.WithCustomName),
			"WithCustomNamef": reflect.ValueOf(llb.WithCustomNamef),

			// Types
			"State":          reflect.ValueOf((*llb.State)(nil)),
			"ExecState":      reflect.ValueOf((*llb.ExecState)(nil)),
			"FileAction":     reflect.ValueOf((*llb.FileAction)(nil)),
			"Constraints":    reflect.ValueOf((*llb.Constraints)(nil)),
			"ConstraintsOpt": reflect.ValueOf((*llb.ConstraintsOpt)(nil)),
			"StateOption":    reflect.ValueOf((*llb.StateOption)(nil)),
			"RunOption":      reflect.ValueOf((*llb.RunOption)(nil)),
			"ImageOption":    reflect.ValueOf((*llb.ImageOption)(nil)),
			"LocalOption":    reflect.ValueOf((*llb.LocalOption)(nil)),
			"HTTPOption":     reflect.ValueOf((*llb.HTTPOption)(nil)),
			"GitOption":      reflect.ValueOf((*llb.GitOption)(nil)),
			"CopyOption":     reflect.ValueOf((*llb.CopyOption)(nil)),
			"MkfileOption":   reflect.ValueOf((*llb.MkfileOption)(nil)),
			"MkdirOption":    reflect.ValueOf((*llb.MkdirOption)(nil)),
			"RmOption":       reflect.ValueOf((*llb.RmOption)(nil)),
			"SymlinkOption":  reflect.ValueOf((*llb.SymlinkOption)(nil)),
			"FileInfoOption": reflect.ValueOf((*llb.FileInfoOption)(nil)),
			"ProxyEnv":       reflect.ValueOf((*llb.ProxyEnv)(nil)),

			// Interface wrappers
			"_ConstraintsOpt": reflect.ValueOf((*_llb_ConstraintsOpt)(nil)),
		},

		"github.com/opencontainers/image-spec/specs-go/v1/v1": {
			"Platform":    reflect.ValueOf((*ocispecs.Platform)(nil)),
			"Descriptor":  reflect.ValueOf((*ocispecs.Descriptor)(nil)),
			"Image":       reflect.ValueOf((*ocispecs.Image)(nil)),
			"ImageConfig": reflect.ValueOf((*ocispecs.ImageConfig)(nil)),
			"Manifest":    reflect.ValueOf((*ocispecs.Manifest)(nil)),
			"Index":       reflect.ValueOf((*ocispecs.Index)(nil)),
			"RootFS":      reflect.ValueOf((*ocispecs.RootFS)(nil)),
			"History":     reflect.ValueOf((*ocispecs.History)(nil)),
		},

		"github.com/containerd/platforms/platforms": {
			"Default":       reflect.ValueOf(platforms.Default),
			"DefaultSpec":   reflect.ValueOf(platforms.DefaultSpec),
			"DefaultString": reflect.ValueOf(platforms.DefaultString),
			"Format":        reflect.ValueOf(platforms.Format),
			"FormatAll":     reflect.ValueOf(platforms.FormatAll),
			"Parse":         reflect.ValueOf(platforms.Parse),
			"MustParse":     reflect.ValueOf(platforms.MustParse),
			"Normalize":     reflect.ValueOf(platforms.Normalize),
			"Only":          reflect.ValueOf(platforms.Only),
			"OnlyStrict":    reflect.ValueOf(platforms.OnlyStrict),
			"All":           reflect.ValueOf(platforms.All),
			"Ordered":       reflect.ValueOf(platforms.Ordered),

			"Platform":      reflect.ValueOf((*platforms.Platform)(nil)),
			"Matcher":       reflect.ValueOf((*platforms.Matcher)(nil)),
			"MatchComparer": reflect.ValueOf((*platforms.MatchComparer)(nil)),
		},
	}
}

type _bakego_StageResolver struct {
	IValue       any
	WOutline     func(ctx context.Context, fe *bakego.Frontend, target string) (*bakego.Outline, error)
	WListTargets func(ctx context.Context, fe *bakego.Frontend) ([]bakego.FrontendTarget, error)
	WStageState  func(ctx context.Context, stage *bakego.StageRef) (llb.State, error)
}

func (w _bakego_StageResolver) Outline(ctx context.Context, fe *bakego.Frontend, target string) (*bakego.Outline, error) {
	return w.WOutline(ctx, fe, target)
}

func (w _bakego_StageResolver) ListTargets(ctx context.Context, fe *bakego.Frontend) ([]bakego.FrontendTarget, error) {
	return w.WListTargets(ctx, fe)
}

func (w _bakego_StageResolver) StageState(ctx context.Context, stage *bakego.StageRef) (llb.State, error) {
	return w.WStageState(ctx, stage)
}

type _llb_ConstraintsOpt struct {
	IValue                any
	WSetConstraintsOption func(c *llb.Constraints)
}

func (w _llb_ConstraintsOpt) SetConstraintsOption(c *llb.Constraints) {
	w.WSetConstraintsOption(c)
}
