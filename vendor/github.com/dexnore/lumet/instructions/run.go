package instructions

import (
	"context"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/dexnore/lumet/instructions/run"
	"github.com/moby/buildkit/client/llb"
	"github.com/moby/buildkit/frontend/dockerfile/shell"
	"github.com/moby/buildkit/solver/pb"
	"github.com/moby/buildkit/util/system"
	"github.com/pkg/errors"
)

// Run executes a command or io.Reader script in the container state
// (Dockerfile RUN).
func Run(cmd run.Command, opts run.Options) Instruction {
	return InstructionFunc(func(ctx context.Context, s *State) error {
		return dispatchRun(ctx, s, cmd, opts)
	})
}

func dispatchRun(ctx context.Context, s *State, cmd run.Command, opts run.Options) error {
	var runOpts []llb.RunOption

	// RUN can potentially access any file in the stage.
	s.Paths["/"] = struct{}{}

	args := slices.Clone(cmd.Args)
	prependShell := cmd.PrependShell

	if cmd.ScriptReader != nil {
		dt, err := io.ReadAll(cmd.ScriptReader)
		if err != nil {
			return errors.Wrapf(err, "reading RUN script %q", cmd.ScriptName)
		}
		data := string(dt)
		if s.Image.OS != "windows" && strings.HasPrefix(data, "#!") {
			name := cmd.ScriptName
			if name == "" {
				name = "script.sh"
			}
			destPath := "/dev/pipes/"
			st := llb.Scratch().Dir("/").File(
				llb.Mkfile(name, 0755, dt),
				llb.WithCustomName("[internal] preparing inline script"),
				llb.Platform(s.Platform),
			)
			runOpts = append(runOpts, llb.AddMount(destPath, st, llb.SourcePath("/"), llb.Readonly))
			args = []string{path.Join(destPath, name)}
			prependShell = false
		} else {
			args = []string{data}
			prependShell = true
		}
	}

	if len(args) == 0 {
		return errors.New("RUN command requires arguments or a script reader")
	}

	if prependShell {
		args = withShell(s.Image, args)
	}

	rawCmd := opts.CustomName
	if rawCmd == "" {
		rawCmd = "RUN " + strings.Join(args, " ")
	}

	runOpts = append(runOpts, llb.Args(args), dfCmd(rawCmd))
	if s.IgnoreCache || opts.IgnoreCache {
		runOpts = append(runOpts, llb.IgnoreCache)
	}
	if s.ProxyEnv != nil {
		runOpts = append(runOpts, llb.WithProxy(*s.ProxyEnv))
	}

	mountOpts, err := dispatchRunMounts(ctx, s, opts.Mounts)
	if err != nil {
		return err
	}
	runOpts = append(runOpts, mountOpts...)

	if secOpt, err := dispatchRunSecurity(opts.Security); err != nil {
		return err
	} else if secOpt != nil {
		runOpts = append(runOpts, secOpt)
	}

	if netOpt, err := dispatchRunNetwork(opts.Network); err != nil {
		return err
	} else if netOpt != nil {
		runOpts = append(runOpts, netOpt)
	}

	if s.LLBCaps == nil || s.LLBCaps.Supports(pb.CapExecMetaUlimit) == nil {
		for _, u := range s.Ulimits {
			runOpts = append(runOpts, llb.AddUlimit(llb.UlimitName(u.Name), u.Soft, u.Hard))
		}
	}

	if s.LLBCaps == nil || s.LLBCaps.Supports(pb.CapExecMetaCDI) == nil {
		for _, dev := range s.Devices {
			dOpts := []llb.CDIDeviceOption{llb.CDIDeviceName(dev.Name)}
			if dev.Optional {
				dOpts = append(dOpts, llb.CDIDeviceOptional)
			}
			runOpts = append(runOpts, llb.AddCDIDevice(dOpts...))
		}
		for _, dev := range opts.Devices {
			dOpts := []llb.CDIDeviceOption{llb.CDIDeviceName(dev.Name)}
			if dev.Optional {
				dOpts = append(dOpts, llb.CDIDeviceOptional)
			}
			runOpts = append(runOpts, llb.AddCDIDevice(dOpts...))
		}
	}

	for _, h := range s.ExtraHosts {
		runOpts = append(runOpts, llb.AddExtraHost(h.Host, h.IP))
	}

	if (s.LLBCaps == nil || s.LLBCaps.Supports(pb.CapExecMountTmpfsSize) == nil) && s.ShmSize > 0 {
		runOpts = append(runOpts, llb.AddMount("/dev/shm", llb.Scratch(), llb.Tmpfs(llb.TmpfsSize(s.ShmSize))))
	}

	if (s.LLBCaps == nil || s.LLBCaps.Supports(pb.CapExecMetaCgroupParent) == nil) && s.CgroupParent != "" {
		runOpts = append(runOpts, llb.WithCgroupParent(s.CgroupParent))
	}

	if (s.LLBCaps == nil || s.LLBCaps.Supports(pb.CapExecMetaLinuxResources) == nil) && s.LinuxResources != nil {
		runOpts = append(runOpts, llb.WithLinuxResources(llb.LinuxResources{
			Memory:     s.LinuxResources.Memory,
			MemorySwap: s.LinuxResources.MemorySwap,
			CPUShares:  s.LinuxResources.CpuShares,
			CPUPeriod:  s.LinuxResources.CpuPeriod,
			CPUQuota:   s.LinuxResources.CpuQuota,
			CpusetCpus: s.LinuxResources.CpusetCpus,
			CpusetMems: s.LinuxResources.CpusetMems,
		}))
	}

	env := s.Env(ctx)
	maskedEnv := withSecretEnvMask(opts.Mounts, env)
	displayName := s.prefixCommand(processCmdEnv(s.ShellLex, rawCmd, maskedEnv))
	runOpts = append(runOpts, llb.WithCustomName(displayName))
	for _, c := range s.Constraints {
		runOpts = append(runOpts, c)
	}
	for _, c := range opts.Constraints {
		runOpts = append(runOpts, c)
	}

	s.LLB = s.LLB.Run(runOpts...).Root()
	s.CommitHistory("RUN "+runCommandString(args, s.StageArgs, env), true)
	return nil
}

func dispatchRunMounts(ctx context.Context, s *State, mounts []run.Mount) ([]llb.RunOption, error) {
	var out []llb.RunOption
	for _, m := range mounts {
		var err error
		if m.From != "" {
			if m.From, err = s.Expand(ctx, m.From); err != nil {
				return nil, err
			}
		}
		if m.Source != "" {
			if m.Source, err = s.Expand(ctx, m.Source); err != nil {
				return nil, err
			}
		}
		if m.Target != "" {
			if m.Target, err = s.Expand(ctx, m.Target); err != nil {
				return nil, err
			}
		}
		if m.CacheID != "" {
			if m.CacheID, err = s.Expand(ctx, m.CacheID); err != nil {
				return nil, err
			}
		}
		if m.Env != nil {
			ev, err := s.Expand(ctx, *m.Env)
			if err != nil {
				return nil, err
			}
			m.Env = &ev
		}

		switch m.Type {
		case run.MountSecret:
			opt, err := dispatchSecretMount(s, m)
			if err != nil {
				return nil, err
			}
			out = append(out, opt)
			continue
		case run.MountSSH:
			opt, err := dispatchSSHMount(s, m)
			if err != nil {
				return nil, err
			}
			out = append(out, opt)
			continue
		}

		from := m.From
		if from == "" && m.Type == run.MountCache {
			from = emptyImageName
		}

		st := s.BuildContext
		var srcStage *State
		if m.FromState != nil {
			st = *m.FromState
		} else if from != "" {
			if strings.EqualFold(from, emptyImageName) {
				st = llb.Scratch()
			} else if stage, ok := s.Stage(from); ok {
				st = stage.LLB
				srcStage = stage
			} else if nc, ok := s.NamedContexts[from]; ok {
				st = nc
			} else if s.ContextResolver != nil {
				resolved, _, err := s.ContextResolver(ctx, from)
				if err != nil {
					return nil, errors.Wrapf(err, "resolving mount from %q", from)
				}
				st = resolved
			} else {
				return nil, errors.Errorf("cannot mount from unknown stage or context %q", from)
			}
		}

		var mountOpts []llb.MountOption
		if m.Type == run.MountTmpfs {
			st = llb.Scratch()
			mountOpts = append(mountOpts, llb.Tmpfs(llb.TmpfsSize(m.SizeLimit)))
		}
		if m.ReadOnly {
			mountOpts = append(mountOpts, llb.Readonly)
		} else if m.Type == run.MountBind && (s.LLBCaps == nil || s.LLBCaps.Supports(pb.CapExecMountBindReadWriteNoOutput) == nil) {
			mountOpts = append(mountOpts, llb.ForceNoOutput)
		}
		if m.Type == run.MountCache {
			sharing := llb.CacheMountShared
			switch m.CacheSharing {
			case run.SharingPrivate:
				sharing = llb.CacheMountPrivate
			case run.SharingLocked:
				sharing = llb.CacheMountLocked
			}
			cacheID := m.CacheID
			if cacheID == "" {
				cacheID = path.Clean(m.Target)
			}
			mountOpts = append(mountOpts, llb.AsPersistentCacheDir(s.CacheIDNamespace+"/"+cacheID, sharing))
		}

		target := m.Target
		if !system.IsAbsolutePath(filepath.Clean(target)) {
			dir, err := s.LLB.GetDir(ctx)
			if err != nil {
				return nil, err
			}
			target = filepath.Join("/", dir, target)
		}
		if target == "/" {
			return nil, errors.Errorf("invalid mount target %q", target)
		}

		if src := path.Join("/", m.Source); src != "/" {
			mountOpts = append(mountOpts, llb.SourcePath(src))
		} else if m.UID != nil || m.GID != nil || m.Mode != nil {
			st = setCacheUIDGID(m, st)
			mountOpts = append(mountOpts, llb.SourcePath("/cache"))
		}

		out = append(out, llb.AddMount(target, st, mountOpts...))

		if m.From == "" && m.FromState == nil {
			s.CtxPaths[path.Join("/", filepath.ToSlash(m.Source))] = struct{}{}
		} else if srcStage != nil {
			srcStage.Paths[path.Join("/", filepath.ToSlash(m.Source))] = struct{}{}
		}
	}
	return out, nil
}

func setCacheUIDGID(m run.Mount, st llb.State) llb.State {
	uid, gid := 0, 0
	mode := os.FileMode(0755)
	if m.UID != nil {
		uid = *m.UID
	}
	if m.GID != nil {
		gid = *m.GID
	}
	if m.Mode != nil {
		mode = *m.Mode
	}
	return st.File(llb.Mkdir("/cache", mode, llb.WithUIDGID(uid, gid)), llb.WithCustomName("[internal] setting cache mount permissions"))
}

func dispatchSecretMount(s *State, m run.Mount) (llb.RunOption, error) {
	isWindows := s.Platform.OS == "windows"
	targetPath := m.Target
	if isWindows {
		targetPath = system.ToSlash(targetPath, "windows")
	}

	id := m.CacheID
	if m.Source != "" {
		id = m.Source
	}
	if id == "" {
		if targetPath == "" {
			return nil, errors.New("one of source, id, or target required for secret mount")
		}
		id = path.Base(targetPath)
	}
	if isWindows && targetPath != "" && !system.IsAbs(targetPath, "windows") {
		return nil, errors.Errorf("secret target %q must be an absolute path with forward slashes on Windows", targetPath)
	}

	var target *string
	if targetPath != "" {
		target = &targetPath
	}
	if m.Env == nil {
		dest := targetPath
		if dest == "" {
			if isWindows {
				return nil, errors.Errorf("secret target is required on Windows for secret %q", id)
			}
			dest = "/run/secrets/" + path.Base(id)
		}
		target = &dest
	}

	if _, ok := s.Secrets[id]; !ok {
		s.Secrets[id] = SecretInfo{Required: m.Required}
	}

	opts := []llb.SecretOption{llb.SecretID(id)}
	if !m.Required {
		opts = append(opts, llb.SecretOptional)
	}
	if m.Env != nil {
		opts = append(opts, llb.SecretAsEnvName(*m.Env))
	}
	if m.UID != nil || m.GID != nil || m.Mode != nil {
		uid, gid, mode := 0, 0, 0400
		if m.UID != nil {
			uid = *m.UID
		}
		if m.GID != nil {
			gid = *m.GID
		}
		if m.Mode != nil {
			mode = int(*m.Mode)
		}
		opts = append(opts, llb.SecretFileOpt(uid, gid, mode))
	}
	return llb.AddSecretWithDest(id, target, opts...), nil
}

func dispatchSSHMount(s *State, m run.Mount) (llb.RunOption, error) {
	if m.Source != "" {
		return nil, errors.New("ssh mount does not support source")
	}
	id := m.CacheID
	if id == "" {
		id = "default"
	}
	if _, ok := s.SSH[id]; !ok {
		s.SSH[id] = SSHInfo{Required: m.Required}
	}

	opts := []llb.SSHOption{llb.SSHID(m.CacheID)}
	if m.Target != "" {
		opts = append(opts, llb.SSHSocketTarget(m.Target))
	}
	if !m.Required {
		opts = append(opts, llb.SSHOptional)
	}
	if m.UID != nil || m.GID != nil || m.Mode != nil {
		uid, gid, mode := 0, 0, 0600
		if m.UID != nil {
			uid = *m.UID
		}
		if m.GID != nil {
			gid = *m.GID
		}
		if m.Mode != nil {
			mode = int(*m.Mode)
		}
		opts = append(opts, llb.SSHSocketOpt(m.Target, uid, gid, mode))
	}
	return llb.AddSSHSocket(opts...), nil
}

func dispatchRunNetwork(network run.NetworkMode) (llb.RunOption, error) {
	switch network {
	case "", run.NetworkDefault:
		return nil, nil
	case run.NetworkNone:
		return llb.Network(pb.NetMode_NONE), nil
	case run.NetworkHost:
		return llb.Network(pb.NetMode_HOST), nil
	default:
		return nil, errors.Errorf("unsupported network mode %q", network)
	}
}

func dispatchRunSecurity(security run.SecurityMode) (llb.RunOption, error) {
	switch security {
	case "", run.SecuritySandbox:
		return llb.Security(pb.SecurityMode_SANDBOX), nil
	case run.SecurityInsecure:
		return llb.Security(pb.SecurityMode_INSECURE), nil
	default:
		return nil, errors.Errorf("unsupported security mode %q", security)
	}
}

func withSecretEnvMask(mounts []run.Mount, env shell.EnvGetter) shell.EnvGetter {
	ev := &llb.EnvList{}
	set := false
	for _, m := range mounts {
		if m.Type == run.MountSecret && m.Env != nil {
			ev = ev.AddOrReplace(*m.Env, "****")
			set = true
		}
	}
	if !set {
		return env
	}
	return &secretEnv{base: env, env: ev}
}

type secretEnv struct {
	base shell.EnvGetter
	env  *llb.EnvList
}

func (s *secretEnv) Get(key string) (string, bool) {
	if v, ok := s.env.Get(key); ok {
		return v, true
	}
	return s.base.Get(key)
}

func (s *secretEnv) Keys() []string {
	bkeys := s.base.Keys()
	skeys := s.env.Keys()
	keys := make([]string, 0, len(bkeys)+len(skeys))
	for _, k := range bkeys {
		if _, ok := s.env.Get(k); !ok {
			keys = append(keys, k)
		}
	}
	return append(keys, skeys...)
}

func processCmdEnv(shlex *shell.Lex, cmd string, env shell.EnvGetter) string {
	if shlex == nil {
		return cmd
	}
	lex := *shlex
	lex.RawQuotes = true
	lex.RawEscapes = true
	lex.SkipUnsetEnv = true
	w, _, err := lex.ProcessWord(cmd, env)
	if err != nil {
		return cmd
	}
	return w
}

func runCommandString(args []string, buildArgs []ArgValue, env shell.EnvGetter) string {
	var tmpBuildEnv []string
	tmpIdx := map[string]int{}
	for _, arg := range buildArgs {
		v, ok := env.Get(arg.Key)
		if !ok {
			v = arg.ValueString()
		}
		if idx, ok := tmpIdx[arg.Key]; ok {
			tmpBuildEnv[idx] = arg.Key + "=" + v
		} else {
			tmpIdx[arg.Key] = len(tmpBuildEnv)
			tmpBuildEnv = append(tmpBuildEnv, arg.Key+"="+v)
		}
	}
	if len(tmpBuildEnv) > 0 {
		tmpBuildEnv = append([]string{fmt.Sprintf("|%d", len(tmpBuildEnv))}, tmpBuildEnv...)
	}
	return strings.Join(append(tmpBuildEnv, args...), " ")
}
