package instructions

import (
	"bytes"
	"context"
	"io"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/dexnore/lumet/instructions/add"
	dfcopy "github.com/dexnore/lumet/instructions/copy"
	"github.com/moby/buildkit/client/llb"
	"github.com/moby/buildkit/frontend/dockerfile/dfgitutil"
	"github.com/moby/buildkit/identity"
	"github.com/moby/buildkit/solver/pb"
	"github.com/moby/buildkit/util/system"
	digest "github.com/opencontainers/go-digest"
	ocispecs "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/pkg/errors"
	mode "github.com/tonistiigi/dchapes-mode"
)

type inlineContent struct {
	name   string
	reader io.Reader
	expand bool
}

type copyAddConfig struct {
	paths           []string
	inlines         []inlineContent
	dest            string
	from            string
	fromState       *llb.State
	isAdd           bool
	chown           string
	chmod           string
	link            bool
	excludePatterns []string
	parents         bool
	keepGitDir      *bool
	checksum        string
	unpack          *bool
	constraints     []llb.ConstraintsOpt
}

// Copy copies files, directories, or io.Reader inline sources into the image
// filesystem (Dockerfile COPY).
func Copy(src dfcopy.Source, dest dfcopy.Destination, opts dfcopy.Options) Instruction {
	return InstructionFunc(func(ctx context.Context, s *State) error {
		inlines := make([]inlineContent, len(src.Inlines))
		for i, in := range src.Inlines {
			inlines[i] = inlineContent{name: in.Name, reader: in.Reader, expand: in.Expand}
		}
		return dispatchCopyAdd(ctx, s, copyAddConfig{
			paths:           slices.Clone(src.Paths),
			inlines:         inlines,
			dest:            string(dest),
			from:            opts.From,
			fromState:       opts.FromState,
			isAdd:           false,
			chown:           opts.Chown,
			chmod:           opts.Chmod,
			link:            opts.Link,
			excludePatterns: slices.Clone(opts.Exclude),
			parents:         opts.Parents,
			constraints:     opts.Constraints,
		})
	})
}

// Add adds files, URLs, Git repositories, or io.Reader inline sources into the
// image filesystem (Dockerfile ADD).
func Add(src add.Source, dest add.Destination, opts add.Options) Instruction {
	return InstructionFunc(func(ctx context.Context, s *State) error {
		inlines := make([]inlineContent, len(src.Inlines))
		for i, in := range src.Inlines {
			inlines[i] = inlineContent{name: in.Name, reader: in.Reader, expand: in.Expand}
		}
		return dispatchCopyAdd(ctx, s, copyAddConfig{
			paths:           slices.Clone(src.Paths),
			inlines:         inlines,
			dest:            string(dest),
			isAdd:           true,
			chown:           opts.Chown,
			chmod:           opts.Chmod,
			link:            opts.Link,
			excludePatterns: slices.Clone(opts.Exclude),
			keepGitDir:      opts.KeepGitDir,
			checksum:        opts.Checksum,
			unpack:          opts.Unpack,
			constraints:     opts.Constraints,
		})
	})
}

func dispatchCopyAdd(ctx context.Context, s *State, cfg copyAddConfig) error {
	if len(cfg.paths) == 0 && len(cfg.inlines) == 0 {
		return errors.New("at least one source path or reader is required")
	}

	// Expand variables in paths, dest, chown, chmod, checksum.
	for i, p := range cfg.paths {
		ep, err := s.Expand(ctx, p)
		if err != nil {
			return err
		}
		cfg.paths[i] = ep
	}
	var err error
	if cfg.dest, err = s.Expand(ctx, cfg.dest); err != nil {
		return err
	}
	if cfg.chown, err = s.Expand(ctx, cfg.chown); err != nil {
		return err
	}
	if cfg.chmod, err = s.Expand(ctx, cfg.chmod); err != nil {
		return err
	}
	if cfg.checksum, err = s.Expand(ctx, cfg.checksum); err != nil {
		return err
	}

	// Resolve source state.
	sourceState := s.BuildContext
	var sourceStage *State
	if cfg.fromState != nil {
		sourceState = *cfg.fromState
	} else if cfg.from != "" {
		if st, ok := s.Stage(cfg.from); ok {
			sourceState = st.LLB
			sourceStage = st
		} else if nc, ok := s.NamedContexts[cfg.from]; ok {
			sourceState = nc
		} else if s.ContextResolver != nil {
			st, _, err := s.ContextResolver(ctx, cfg.from)
			if err != nil {
				return errors.Wrapf(err, "resolving --from=%s", cfg.from)
			}
			sourceState = st
		} else {
			return errors.Errorf("unknown stage or named context %q in --from", cfg.from)
		}
	}

	dest, err := pathRelativeToWorkingDir(ctx, s.LLB, cfg.dest, s.Platform)
	if err != nil {
		return err
	}

	var copyOpt []llb.CopyOption
	if cfg.chown != "" {
		if cfg.link && chownByName(cfg.chown) {
			return errors.Errorf("--chown=%s: user and group names can't be resolved when used with --link, use numeric uid[:gid] instead", cfg.chown)
		}
		copyOpt = append(copyOpt, llb.WithUser(cfg.chown))
	}
	if len(cfg.excludePatterns) > 0 {
		copyOpt = append(copyOpt, llb.WithExcludePatterns(cfg.excludePatterns))
	}

	chopt, err := parseChmodOpt(cfg.chmod)
	if err != nil {
		return err
	}

	if cfg.checksum != "" {
		if !cfg.isAdd {
			return errors.New("checksum can't be specified for COPY")
		}
		if len(cfg.paths) != 1 || len(cfg.inlines) > 0 {
			return errors.New("checksum can't be specified for multiple sources")
		}
		if !isHTTPSource(cfg.paths[0]) && !isGitSource(cfg.paths[0]) {
			return errors.New("checksum requires HTTP(S) or Git sources")
		}
	}

	cmdName := "COPY"
	if cfg.isAdd {
		cmdName = "ADD"
	}

	commitMsg := bytes.NewBufferString(cmdName)
	if cfg.parents {
		commitMsg.WriteString(" --parents")
	}
	if cfg.chown != "" {
		commitMsg.WriteString(" --chown=" + cfg.chown)
	}
	if cfg.chmod != "" {
		commitMsg.WriteString(" --chmod=" + cfg.chmod)
	}

	var rawSources []string
	rawSources = append(rawSources, cfg.paths...)
	for _, in := range cfg.inlines {
		rawSources = append(rawSources, in.name)
	}
	rawCmd := cmdName + " " + strings.Join(rawSources, " ") + " " + cfg.dest
	pgName := s.prefixCommand(processCmdEnv(s.ShellLex, rawCmd, s.Env(ctx)))

	var a *llb.FileAction
	appendCopy := func(srcSt llb.State, srcPath, dstPath string, opts ...llb.CopyOption) {
		if a == nil {
			a = llb.Copy(srcSt, srcPath, dstPath, opts...)
		} else {
			a = a.Copy(srcSt, srcPath, dstPath, opts...)
		}
	}

	for _, src := range cfg.paths {
		commitMsg.WriteString(" " + src)
		gitRef, isGit, gitRefErr := dfgitutil.ParseGitRef(src)
		if gitRefErr != nil && isGit {
			return gitRefErr
		}
		if gitRefErr == nil && !gitRef.IndistinguishableFromLocal {
			if !cfg.isAdd {
				return errors.New("source can't be a git ref for COPY")
			}
			gitOptions := []llb.GitOption{
				llb.WithCustomName(pgName),
				llb.GitRef(gitRef.Ref),
			}
			if s.GitAdvice {
				gitOptions = append(gitOptions, llb.GitAdvice(true))
			}
			if s.GitDebugCommands {
				gitOptions = append(gitOptions, llb.GitDebugCommands(true))
			}
			if cfg.keepGitDir != nil && gitRef.KeepGitDir != nil && *cfg.keepGitDir != *gitRef.KeepGitDir {
				return errors.New("inconsistent keep-git-dir configuration")
			}
			keepGitDir := cfg.keepGitDir
			if gitRef.KeepGitDir != nil {
				keepGitDir = gitRef.KeepGitDir
			}
			if keepGitDir != nil && *keepGitDir {
				gitOptions = append(gitOptions, llb.KeepGitDir())
			}
			checksum := cfg.checksum
			if checksum != "" && gitRef.Checksum != "" && checksum != gitRef.Checksum {
				return errors.Errorf("checksum mismatch %q != %q", checksum, gitRef.Checksum)
			}
			if gitRef.Checksum != "" {
				checksum = gitRef.Checksum
			}
			if checksum != "" {
				gitOptions = append(gitOptions, llb.GitChecksum(checksum))
			}
			if gitRef.SubDir != "" {
				gitOptions = append(gitOptions, llb.GitSubDir(gitRef.SubDir))
			}
			if gitRef.Submodules != nil && !*gitRef.Submodules {
				gitOptions = append(gitOptions, llb.GitSkipSubmodules())
			}
			if gitRef.FetchByCommit {
				gitOptions = append(gitOptions, llb.GitFetchByCommit())
			}

			st := llb.Git(gitRef.Remote, "", gitOptions...)
			opts := append([]llb.CopyOption{&llb.CopyInfo{
				Mode:           chopt,
				CreateDestPath: true,
			}}, copyOpt...)
			appendCopy(st, "/", dest, opts...)
			continue
		}

		if isHTTPSource(src) {
			if !cfg.isAdd {
				return errors.New("source can't be a URL for COPY")
			}
			u, uerr := url.Parse(src)
			f := "__unnamed__"
			if uerr == nil {
				if base := path.Base(u.Path); base != "." && base != "/" {
					f = base
				}
			}
			var checksum digest.Digest
			if cfg.checksum != "" {
				checksum, err = digest.Parse(cfg.checksum)
				if err != nil {
					return err
				}
			}
			st := llb.HTTP(src, llb.Filename(f), llb.WithCustomName(pgName), llb.Checksum(checksum), dfCmd(rawCmd))
			var unpack bool
			if cfg.unpack != nil {
				unpack = *cfg.unpack
			}
			opts := append([]llb.CopyOption{&llb.CopyInfo{
				Mode:           chopt,
				CreateDestPath: true,
				AttemptUnpack:  unpack,
			}}, copyOpt...)
			appendCopy(st, f, dest, opts...)
			continue
		}

		var patterns []string
		var requiredPaths []string
		normSrc := src
		if cfg.parents {
			parent, pattern, ok := strings.Cut(normSrc, "/./")
			if !ok {
				pattern = normSrc
				normSrc = "/"
			} else {
				normSrc = parent
			}
			pattern, err = system.NormalizePath("/", pattern, s.Platform.OS, false)
			if err != nil {
				return errors.Wrap(err, "normalizing --parents pattern")
			}
			patterns = []string{strings.TrimPrefix(pattern, "/")}
			if !containsWildcards(normSrc) && !containsWildcards(pattern) {
				requiredPaths = []string{filepath.Join(normSrc, pattern)}
			}
		}

		normSrc, err = system.NormalizePath("/", normSrc, s.Platform.OS, false)
		if err != nil {
			return errors.Wrap(err, "normalizing source path")
		}
		for i, rp := range requiredPaths {
			p, err := system.NormalizePath("/", rp, s.Platform.OS, false)
			if err != nil {
				return errors.Wrap(err, "normalizing required path")
			}
			requiredPaths[i] = p
		}

		unpack := cfg.isAdd
		if cfg.unpack != nil {
			unpack = *cfg.unpack
		}
		opts := append([]llb.CopyOption{&llb.CopyInfo{
			Mode:                chopt,
			FollowSymlinks:      true,
			CopyDirContentsOnly: true,
			IncludePatterns:     patterns,
			RequiredPaths:       requiredPaths,
			AttemptUnpack:       unpack,
			CreateDestPath:      true,
			AllowWildcard:       true,
			AllowEmptyWildcard:  true,
		}}, copyOpt...)
		appendCopy(sourceState, normSrc, dest, opts...)
	}

	for _, in := range cfg.inlines {
		if in.reader == nil {
			return errors.Errorf("inline source %q has nil io.Reader", in.name)
		}
		commitMsg.WriteString(" <reader:" + in.name + ">")
		dt, err := io.ReadAll(in.reader)
		if err != nil {
			return errors.Wrapf(err, "reading inline source %q", in.name)
		}
		if in.expand {
			expanded, err := s.ExpandRaw(ctx, string(dt))
			if err != nil {
				return err
			}
			dt = []byte(expanded)
		}
		f, err := system.CheckSystemDriveAndRemoveDriveLetter(in.name, s.Platform.OS, false)
		if err != nil {
			return errors.Wrap(err, "removing drive letter")
		}
		st := llb.Scratch().File(
			llb.Mkfile(f, 0644, dt),
			llb.WithCustomName("[internal] preparing inline reader"),
			llb.Platform(s.Platform),
		)
		opts := append([]llb.CopyOption{&llb.CopyInfo{
			Mode:           chopt,
			CreateDestPath: true,
		}}, copyOpt...)
		appendCopy(st, system.ToSlash(f, s.Platform.OS), dest, opts...)
	}

	commitMsg.WriteString(" " + cfg.dest)

	fileOpt := []llb.ConstraintsOpt{
		llb.WithCustomName(pgName),
		dfCmd(rawCmd),
	}
	if s.IgnoreCache {
		fileOpt = append(fileOpt, llb.IgnoreCache)
	}
	fileOpt = append(fileOpt, s.Constraints...)
	fileOpt = append(fileOpt, cfg.constraints...)

	if (s.LLBCaps == nil || s.LLBCaps.Supports(pb.CapMergeOp) == nil) && cfg.link && cfg.chmod == "" {
		pgID := identity.NewID()
		copyOpts := append([]llb.ConstraintsOpt{llb.Platform(s.Platform)}, fileOpt...)
		copyOpts = append(copyOpts, llb.ProgressGroup(pgID, pgName, true))

		mergeOpts := slices.Clone(fileOpt)
		mergeOpts = append(mergeOpts,
			llb.ProgressGroup(pgID, pgName, false),
			llb.WithCustomName("LINK "+pgName),
		)
		s.LLB = s.LLB.WithOutput(llb.Merge([]llb.State{s.LLB, llb.Scratch().File(a, copyOpts...)}, mergeOpts...).Output())
	} else {
		s.LLB = s.LLB.File(a, fileOpt...)
	}

	// Track used paths.
	if cfg.from == "" && cfg.fromState == nil {
		for _, src := range cfg.paths {
			if !cfg.isAdd || (!isHTTPSource(src) && !isGitSource(src)) {
				s.CtxPaths[path.Join("/", filepath.ToSlash(src))] = struct{}{}
			}
		}
	} else if sourceStage != nil {
		for _, src := range cfg.paths {
			sourceStage.Paths[path.Join("/", filepath.ToSlash(src))] = struct{}{}
		}
	}

	s.CommitHistory(commitMsg.String(), true)
	return nil
}

func pathRelativeToWorkingDir(ctx context.Context, st llb.State, p string, platform ocispecs.Platform) (string, error) {
	dir, err := st.GetDir(ctx, llb.Platform(platform))
	if err != nil {
		return "", err
	}
	p, err = system.CheckSystemDriveAndRemoveDriveLetter(p, platform.OS, true)
	if err != nil {
		return "", errors.Wrap(err, "removing drive letter")
	}
	if system.IsAbs(p, platform.OS) {
		return system.NormalizePath("/", p, platform.OS, true)
	}
	if p == "." || p == "" {
		p = "./"
	}
	return system.NormalizePath(dir, p, platform.OS, true)
}

func parseChmodOpt(chmod string) (*llb.ChmodOpt, error) {
	if chmod == "" {
		return nil, nil
	}
	chopt := &llb.ChmodOpt{}
	p, err := strconv.ParseUint(chmod, 8, 32)
	nonOctalErr := errors.Errorf("invalid chmod parameter: '%v'. it should be octal string and between 0 and 07777", chmod)
	if err == nil {
		if p > 0o7777 {
			return nil, nonOctalErr
		}
		chopt.Mode = os.FileMode(p)
		return chopt, nil
	}
	if _, err := mode.Parse(chmod); err != nil {
		var ne *strconv.NumError
		if errors.As(err, &ne) {
			return nil, nonOctalErr
		}
		return nil, err
	}
	chopt.ModeStr = chmod
	return chopt, nil
}

func isHTTPSource(src string) bool {
	if !strings.HasPrefix(src, "http://") && !strings.HasPrefix(src, "https://") {
		return false
	}
	return !isGitSource(src)
}

func isGitSource(src string) bool {
	if gitRef, isGit, _ := dfgitutil.ParseGitRef(src); gitRef != nil && isGit {
		return true
	}
	return false
}

func chownByName(chown string) bool {
	co, ok := llb.WithUser(chown).(llb.ChownOpt)
	if !ok {
		return false
	}
	return (co.User != nil && co.User.Name != "") || (co.Group != nil && co.Group.Name != "")
}

func containsWildcards(name string) bool {
	for i := 0; i < len(name); i++ {
		switch name[i] {
		case '*', '?', '[':
			return true
		case '\\':
			i++
		}
	}
	return false
}
