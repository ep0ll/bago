package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"text/tabwriter"

	"github.com/containerd/platforms"
	"github.com/dexnore/bago/pkg/bakego"
	"github.com/dexnore/bago/pkg/eval"
	"github.com/docker/buildx/bake"
	"github.com/docker/buildx/build"
	"github.com/docker/buildx/builder"
	"github.com/docker/buildx/util/buildflags"
	"github.com/docker/buildx/util/confutil"
	"github.com/docker/buildx/util/dockerutil"
	"github.com/docker/buildx/util/dockerutil/dockerconfig"
	"github.com/docker/buildx/util/progress"
	"github.com/docker/cli/cli/command"
	"github.com/docker/cli/cli/flags"
	"github.com/moby/buildkit/session/auth/authprovider"
	"github.com/moby/buildkit/util/progress/progressui"
	"github.com/pkg/errors"
	"github.com/spf13/cobra"
	"github.com/tonistiigi/go-csvvalue"

	_ "github.com/docker/buildx/driver/docker"
	_ "github.com/docker/buildx/driver/docker-container"
	_ "github.com/docker/buildx/driver/kubernetes"
	_ "github.com/docker/buildx/driver/remote"
	_ "github.com/moby/buildkit/util/grpcutil/encoding/proto"
)

const (
	bakeEnvFileSeparator = "BUILDX_BAKE_PATH_SEPARATOR"
	bakeEnvFilePath      = "BUILDX_BAKE_FILE"
	bakeEnvFileRelative  = "BUILDX_BAKE_FILE_RELATIVE_PATHS"
	sourceDateEpochEnv   = "SOURCE_DATE_EPOCH"
)

var defaultGoBakeFiles = [...]string{
	"docker-bake.go",
	"bago.go",
	"bake.go",
}

type bakeOptions struct {
	files        []string
	overrides    []string
	vars         []string
	sbom         string
	provenance   string
	policy       []string
	allow        []string
	builder      string
	metadataFile string
	exportPush   bool
	exportLoad   bool
	callFunc     string
	jobs         string
	check        bool
	noCache      bool
	noCacheSet   bool
	pull         bool
	pullSet      bool
	progress     string
	print        bool
	list         string
	listTargets  bool
	listVars     bool
	unrestricted bool
}

func main() {
	if err := newBakeCmd().Execute(); err != nil {
		var ec interface{ ExitCode() int }
		if errors.As(err, &ec) {
			os.Exit(ec.ExitCode())
		}
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func newBakeCmd() *cobra.Command {
	var opts bakeOptions

	cmd := &cobra.Command{
		Use:     "bago [OPTIONS] [TARGET...]",
		Aliases: []string{"f"},
		Short:   "Programmable docker buildx bake in Go using BuildKit LLB",
		RunE: func(cmd *cobra.Command, args []string) error {
			opts.noCacheSet = cmd.Flags().Lookup("no-cache").Changed
			opts.pullSet = cmd.Flags().Lookup("pull").Changed
			if opts.check && opts.callFunc == "" {
				opts.callFunc = "check"
			}
			if opts.list == "" {
				if opts.listTargets {
					opts.list = "targets"
				} else if opts.listVars {
					opts.list = "variables"
				}
			}
			filesFromEnv := false
			if len(opts.files) == 0 {
				envFiles, err := bakeEnvFiles(os.LookupEnv)
				if err != nil {
					return err
				}
				if len(envFiles) > 0 {
					opts.files = envFiles
					filesFromEnv = true
				}
			}
			return runBake(cmd.Context(), args, opts, filesFromEnv)
		},
		SilenceUsage:          true,
		SilenceErrors:         true,
		DisableFlagsInUseLine: true,
	}

	f := cmd.Flags()
	f.StringArrayVarP(&opts.files, "file", "f", nil, "Build definition file(s) (defaults to docker-bake.go, bago.go, bake.go)")
	f.BoolVar(&opts.exportLoad, "load", false, `Shorthand for "--set=*.output=type=docker"`)
	f.BoolVar(&opts.exportPush, "push", false, `Shorthand for "--set=*.output=type=registry"`)
	f.StringVar(&opts.sbom, "sbom", "", `Shorthand for "--set=*.attest=type=sbom"`)
	f.StringVar(&opts.provenance, "provenance", "", `Shorthand for "--set=*.attest=type=provenance"`)
	f.StringArrayVar(&opts.policy, "policy", nil, `Global policy evaluation options (format: "[disabled=true|false][,strict=true|false][,log-level=level]")`)
	f.StringArrayVar(&opts.overrides, "set", nil, `Override target value (e.g., "targetpattern.key=value")`)
	f.StringArrayVar(&opts.vars, "var", nil, `Set a variable value (e.g., "name=value")`)
	f.StringVar(&opts.callFunc, "call", "", `Set method for evaluating build ("check", "outline", "targets")`)
	f.StringVarP(&opts.jobs, "jobs", "j", "fail-fast", `Set target execution behavior (format: "N" or "mode[,parallel=N]")`)
	f.BoolVar(&opts.check, "check", false, `Shorthand for "--call=check"`)
	f.StringArrayVar(&opts.allow, "allow", nil, "Allow build to access specified resources")
	f.StringVar(&opts.builder, "builder", "", "Override the configured builder instance")
	f.StringVar(&opts.progress, "progress", "auto", `Set type of progress output ("auto", "plain", "tty", "rawjson")`)
	f.BoolVar(&opts.noCache, "no-cache", false, "Do not use cache when building the image")
	f.BoolVar(&opts.pull, "pull", false, "Always attempt to pull all referenced images")
	f.BoolVar(&opts.print, "print", false, "Print the options without building")
	f.StringVar(&opts.list, "list", "", `List targets or variables ("targets", "variables", or "type=targets,format=json")`)
	f.StringVar(&opts.metadataFile, "metadata-file", "", "Write build result metadata to the file")
	f.BoolVar(&opts.unrestricted, "unrestricted", false, "Allow interpreted bake files to use unrestricted stdlib packages (e.g., os/exec)")

	f.BoolVar(&opts.listTargets, "list-targets", false, "List available targets")
	_ = f.MarkHidden("list-targets")
	_ = f.MarkDeprecated("list-targets", "list-targets is deprecated, use list=targets instead")
	f.BoolVar(&opts.listVars, "list-variables", false, "List defined variables")
	_ = f.MarkHidden("list-variables")
	_ = f.MarkDeprecated("list-variables", "list-variables is deprecated, use list=variables instead")

	return cmd
}

func runBake(ctx context.Context, targets []string, in bakeOptions, filesFromEnv bool) error {
	if in.print && in.list != "" {
		return errors.New("--print and --list are mutually exclusive")
	}
	url, cmdContext, targets := bakeArgs(targets, func(s string) bool {
		return strings.Contains(s, "://") || strings.HasPrefix(s, "git@")
	})
	if len(targets) == 0 {
		targets = []string{"default"}
	}

	jobs, err := parseBakeJobs(in.jobs)
	if err != nil {
		return err
	}

	callFunc, err := buildflags.ParseCallFunc(in.callFunc)
	if err != nil {
		return err
	}

	overrides := append([]string{}, in.overrides...)
	if in.exportPush {
		overrides = append(overrides, "*.push=true")
	}
	if in.exportLoad {
		overrides = append(overrides, "*.load=true")
	}
	if callFunc != nil && callFunc.Name != "" {
		overrides = append(overrides, "*.call="+callFunc.Name)
	}
	if in.noCacheSet {
		overrides = append(overrides, fmt.Sprintf("*.no-cache=%t", in.noCache))
	}
	if in.pullSet {
		overrides = append(overrides, fmt.Sprintf("*.pull=%t", in.pull))
	}
	if in.sbom != "" {
		overrides = append(overrides, "*.attest="+buildflags.CanonicalizeAttest("sbom", in.sbom))
	}
	if in.provenance != "" {
		overrides = append(overrides, "*.attest="+buildflags.CanonicalizeAttest("provenance", in.provenance))
	}

	policyOverrides, disablePolicy, err := bakePolicyOverrides(in.policy)
	if err != nil {
		return err
	}
	overrides = append(overrides, policyOverrides...)

	ent, err := bake.ParseEntitlements(in.allow)
	if err != nil {
		return err
	}
	wd, err := os.Getwd()
	if err != nil {
		return errors.Wrap(err, "failed to get current working directory")
	}
	ent.FSRead = append(ent.FSRead, wd)
	ent.FSWrite = append(ent.FSWrite, wd)

	// Initialize docker CLI and builder only when reading remote bake files or building.
	var (
		dockerCli           *command.DockerCli
		b                   *builder.Builder
		nodes               []builder.Node
		progressTextDesc    string
		progressConsoleDesc string
	)
	if url != "" || (!in.print && in.list == "") {
		dockerCli, err = command.NewDockerCli()
		if err != nil {
			return err
		}
		if err := dockerCli.Initialize(flags.NewClientOptions()); err != nil {
			return err
		}
		b, err = builder.New(dockerCli,
			builder.WithName(in.builder),
			builder.WithContextPathHash(wd),
		)
		if err != nil {
			return err
		}
		nodes, err = b.LoadNodes(ctx)
		if err != nil {
			return err
		}
		progressTextDesc = fmt.Sprintf("building with %q instance using %s driver", b.Name, b.Driver)
		progressConsoleDesc = fmt.Sprintf("%s:%s", b.Driver, b.Name)
	}

	progressMode := progressui.DisplayMode(in.progress)
	var printer *progress.Printer
	defer func() {
		if printer != nil {
			_ = printer.Wait()
		}
	}()

	makePrinter := func() error {
		var err error
		printer, err = progress.NewPrinter(ctx, os.Stderr, progressMode,
			progress.WithDesc(progressTextDesc, progressConsoleDesc),
			progress.WithOnClose(func() {
				if progressMode == progressui.QuietMode || progressMode == progressui.RawJSONMode {
					return
				}
				warnings := printer.Warnings()
				if len(warnings) == 0 {
					return
				}
				fmt.Fprintf(os.Stderr, "\n %d warning(s) found (use docker --debug to expand):\n", len(warnings))
				for _, w := range warnings {
					if len(w.Short) > 0 {
						fmt.Fprintf(os.Stderr, " - %s\n", string(w.Short))
					}
					if w.URL != "" {
						fmt.Fprintf(os.Stderr, "   More info: %s\n", w.URL)
					}
				}
			}),
		)
		return err
	}
	if err := makePrinter(); err != nil {
		return err
	}

	if url == "" && len(in.files) == 0 {
		in.files = findDefaultBakeFiles()
	}

	files, inp, err := readBakeFiles(ctx, nodes, url, in.files, os.Stdin, printer, filesFromEnv)
	if err != nil {
		return err
	}
	if len(files) == 0 {
		return errors.New("couldn't find a bake definition")
	}

	bctx := bakego.NewContext(ctx)
	bctx.Builder = in.builder
	bctx.Defaults["BAKE_CMD_CONTEXT"] = cmdContext
	bctx.Defaults["BAKE_LOCAL_PLATFORM"] = platforms.Format(platforms.DefaultSpec())

	vars, err := parseBakeVars(in.vars)
	if err != nil {
		return err
	}
	maps.Copy(bctx.Vars, vars)

	if _, err := bakeFileRelativePaths(); err != nil {
		return err
	}

	evalStdout := os.Stdout
	if in.print || in.list != "" {
		evalStdout = os.Stderr
	}
	evaluator := eval.New(eval.Options{
		Stdin:        os.Stdin,
		Stdout:       evalStdout,
		Stderr:       os.Stderr,
		Env:          os.Environ(),
		Unrestricted: in.unrestricted,
	})

	var composeFiles []bake.File
	for _, f := range files {
		lower := strings.ToLower(f.Name)
		if strings.HasSuffix(lower, ".yml") || strings.HasSuffix(lower, ".yaml") {
			composeFiles = append(composeFiles, f)
			continue
		}
		if strings.HasSuffix(lower, ".hcl") || strings.HasSuffix(lower, ".json") {
			return fmt.Errorf("%s: HCL/JSON bake files are not evaluated by bago; use Go (.go) or Compose (.yml/.yaml) files", f.Name)
		}
		if err := evaluator.EvalSource(bctx, f.Name, string(f.Data)); err != nil {
			return err
		}
	}

	var composeCfg *bake.Config
	if len(composeFiles) > 0 {
		composeCfg, err = bake.ParseComposeFiles(composeFiles, vars)
		if err != nil {
			return errors.Wrap(err, "failed to parse compose file")
		}
	}

	if in.list != "" {
		if err := printer.Wait(); err != nil {
			return err
		}
		list, err := parseList(in.list)
		if err != nil {
			return err
		}
		switch list.Type {
		case "targets":
			return printTargetList(os.Stdout, list.Format, bctx, composeCfg)
		case "variables":
			return printVars(os.Stdout, list.Format, bctx)
		}
	}

	resolved, err := bctx.Resolve(targets, overrides, &ent)
	if err != nil {
		if composeCfg == nil {
			return err
		}
		resolved = &bakego.ResolvedResult{
			Targets: map[string]*bake.Target{},
			Groups:  map[string]*bake.Group{},
		}
	}
	if composeCfg != nil {
		for _, g := range composeCfg.Groups {
			if _, exists := resolved.Groups[g.Name]; !exists {
				resolved.Groups[g.Name] = g
			}
		}
		for _, t := range composeCfg.Targets {
			if existing, exists := resolved.Targets[t.Name]; exists {
				existing.Merge(t)
			} else {
				resolved.Targets[t.Name] = t
			}
		}
		if len(overrides) > 0 {
			composeOvrs, err := parseComposeOverrides(composeCfg.Targets, overrides)
			if err != nil {
				return err
			}
			for _, t := range composeCfg.Targets {
				if ovs, ok := composeOvrs[t.Name]; ok && len(ovs) > 0 {
					if err := resolved.Targets[t.Name].AddOverrides(ovs, &ent); err != nil {
						return err
					}
				}
			}
		}
	}

	if sde := os.Getenv(sourceDateEpochEnv); sde != "" {
		for _, t := range resolved.Targets {
			if t == nil {
				continue
			}
			if _, ok := t.Args[sourceDateEpochEnv]; ok {
				continue
			}
			if t.Args == nil {
				t.Args = map[string]*string{}
			}
			v := sde
			t.Args[sourceDateEpochEnv] = &v
		}
	}

	bo, err := resolved.ToBuildOpts(inp)
	if err != nil {
		return err
	}

	if in.print {
		if err := printer.Wait(); err != nil {
			return err
		}
		dt, err := resolved.MarshalJSON()
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(os.Stdout, string(dt))
		return err
	}

	if disablePolicy {
		for k, opt := range bo {
			opt.Policy = []buildflags.PolicyConfig{{Disabled: true}}
			bo[k] = opt
		}
	}

	authProvider := authprovider.NewDockerAuthProvider(authprovider.DockerAuthProviderConfig{
		AuthConfigProvider: dockerconfig.LoadAuthConfig(dockerCli),
	})
	for k, opt := range bo {
		opt.Session = append(opt.Session, authProvider)
		if callFunc != nil {
			opt.CallFunc = &build.CallFunc{
				Name:         callFunc.Name,
				Format:       callFunc.Format,
				IgnoreStatus: callFunc.IgnoreStatus,
			}
		} else if opt.CallFunc != nil {
			cf, err := buildflags.ParseCallFunc(opt.CallFunc.Name)
			if err != nil {
				return err
			}
			if cf == nil {
				opt.CallFunc = nil
			} else {
				opt.CallFunc.Name = cf.Name
			}
		}
		bo[k] = opt
	}

	exp, err := ent.Validate(bo)
	if err != nil {
		return err
	}
	if progressMode == progressui.RawJSONMode {
		if exp.LocalOutputDelete {
			return errors.Errorf("local output deletion requires --allow=%s", bake.EntitlementKeyBuildxLocalDelete)
		}
	} else {
		if err := exp.Prompt(ctx, false, &syncWriter{w: os.Stderr, wait: printer.Wait}); err != nil {
			return err
		}
	}
	if printer.IsDone() {
		if err := makePrinter(); err != nil {
			return err
		}
	}

	dockerClient := dockerutil.NewClient(dockerCli)
	cfg := confutil.NewConfig(dockerCli)
	names := slices.Sorted(maps.Keys(bo))

	resp, targetResults, buildErr := buildWithJobs(ctx, jobs, names, func(runCtx context.Context, batch []string) (map[string]map[string]string, error) {
		sub := make(map[string]build.Options, len(batch))
		for _, n := range batch {
			sub[n] = bo[n]
		}
		r, err := build.Build(runCtx, nodes, sub, dockerClient, cfg, printer)
		out := make(map[string]map[string]string, len(r))
		for k, v := range r {
			if v != nil {
				out[k] = v.ExporterResponse
			}
		}
		return out, err
	})
	if buildErr != nil && len(targetResults) > 0 {
		fmt.Fprintf(os.Stderr, "\nTarget results:\n%s", formatTargetSummary(names, targetResults))
	}
	if waitErr := printer.Wait(); buildErr == nil {
		buildErr = waitErr
	}

	if in.metadataFile != "" && (buildErr == nil || jobs.Mode == "defer-error") {
		dt := make(map[string]any, len(resp))
		for name, er := range resp {
			dt[name] = decodeExporterResponse(er)
		}
		if callFunc == nil {
			if warnings := printer.Warnings(); len(warnings) > 0 && confutil.MetadataWarningsEnabled() {
				dt["buildx.build.warnings"] = warnings
			}
		}
		if err := writeMetadataFile(in.metadataFile, dt); err != nil {
			if buildErr != nil {
				return fmt.Errorf("%w; writing metadata: %v", buildErr, err)
			}
			return err
		}
	}
	if buildErr != nil {
		return buildErr
	}

	var callFormatJSON bool
	jsonResults := map[string]map[string]any{}
	if callFunc != nil {
		callFormatJSON = callFunc.Format == "json"
	}
	var sep bool
	var exitCode int

	for _, name := range names {
		req := bo[name]
		if req.CallFunc == nil {
			continue
		}
		cfName := req.CallFunc.Name
		cfFormat := req.CallFunc.Format
		cfIgnoreStatus := req.CallFunc.IgnoreStatus
		if callFunc != nil {
			cfFormat = callFunc.Format
			cfIgnoreStatus = callFunc.IgnoreStatus
		}

		res := resp[name]

		if callFormatJSON {
			jsonResults[name] = map[string]any{}
			var buf bytes.Buffer
			if code, err := printCallResult(&buf, cfName, cfFormat, cfIgnoreStatus, res); err != nil {
				jsonResults[name]["error"] = err.Error()
				exitCode = 1
			} else if code != 0 && exitCode == 0 {
				exitCode = code
			}
			m := map[string]*json.RawMessage{}
			if err := json.Unmarshal(buf.Bytes(), &m); err == nil {
				for k, v := range m {
					jsonResults[name][k] = v
				}
			} else if buf.Len() > 0 {
				jsonResults[name][cfName] = json.RawMessage(buf.Bytes())
			}
		} else {
			if sep {
				fmt.Fprintln(os.Stdout)
			} else {
				sep = true
			}
			fmt.Fprintf(os.Stdout, "%s\n", name)
			if t := resolved.Targets[name]; t != nil && t.Description != "" {
				fmt.Fprintf(os.Stdout, "%s\n", t.Description)
			}
			fmt.Fprintln(os.Stdout)
			if code, err := printCallResult(os.Stdout, cfName, cfFormat, cfIgnoreStatus, res); err != nil {
				fmt.Fprintf(os.Stdout, "error: %v\n", err)
				exitCode = 1
			} else if code != 0 && exitCode == 0 {
				exitCode = code
			}
		}
	}

	if callFormatJSON {
		out := struct {
			Group  map[string]*bake.Group    `json:"group,omitempty"`
			Target map[string]map[string]any `json:"target"`
		}{
			Group:  resolved.Groups,
			Target: map[string]map[string]any{},
		}
		for name, def := range resolved.Targets {
			out.Target[name] = map[string]any{
				"build": def,
			}
			if res, ok := jsonResults[name]; ok {
				printName := bo[name].CallFunc.Name
				if printName == "lint" {
					printName = "check"
				}
				out.Target[name][printName] = res
			}
		}
		dt, err := json.MarshalIndent(out, "", "  ")
		if err != nil {
			return err
		}
		fmt.Fprintln(os.Stdout, string(dt))
	}

	for _, name := range names {
		if er := resp[name]; er != nil {
			if v, ok := er["frontend.result.inlinemessage"]; ok && v != "" {
				fmt.Fprintf(os.Stdout, "\n# %s\n%s\n", name, v)
			}
		}
	}
	if exitCode != 0 {
		return exitCodeError(exitCode)
	}
	return nil
}

func bakePolicyOverrides(in []string) ([]string, bool, error) {
	configs, err := buildflags.ParsePolicyConfigs(in)
	if err != nil {
		return nil, false, err
	}
	overrides := make([]string, 0, len(in))
	for i, cfg := range configs {
		if len(cfg.Files) > 0 {
			return nil, false, errors.New(`--policy does not accept filename; define policy files in the bake definition`)
		}
		if cfg.Reset {
			return nil, false, errors.New(`--policy does not accept reset; define policy composition in the bake definition`)
		}
		if cfg.Disabled {
			if cfg.Strict != nil || cfg.LogLevel != nil || len(configs) > 1 {
				return nil, false, errors.New("disabled policy cannot be combined with other policy flags")
			}
			return nil, true, nil
		}
		overrides = append(overrides, "*.policy+="+in[i])
	}
	return overrides, false, nil
}

func bakeEnvFiles(lookup func(string) (string, bool)) ([]string, error) {
	sep, _ := lookup(bakeEnvFileSeparator)
	if sep == "" {
		sep = string(os.PathListSeparator)
	}
	raw, ok := lookup(bakeEnvFilePath)
	if !ok || raw == "" {
		return nil, nil
	}
	return cleanPaths(strings.Split(raw, sep))
}

func findDefaultBakeFiles() []string {
	for _, candidate := range defaultGoBakeFiles {
		if _, err := os.Stat(candidate); err == nil {
			return []string{candidate}
		}
	}
	return nil
}

func parseBakeVars(values []string) (map[string]string, error) {
	if len(values) == 0 {
		return nil, nil
	}
	vars := make(map[string]string, len(values))
	for _, value := range values {
		if value == "" {
			continue
		}
		key, val, ok := strings.Cut(value, "=")
		if !ok || key == "" {
			return nil, errors.Errorf("invalid variable %q, expected key=value", value)
		}
		vars[key] = val
	}
	return vars, nil
}

type listEntry struct {
	Type   string
	Format string
}

func parseList(input string) (listEntry, error) {
	res := listEntry{}
	fields, err := csvvalue.Fields(input, nil)
	if err != nil {
		return res, err
	}
	if len(fields) == 1 && fields[0] == input && !strings.HasPrefix(input, "type=") {
		res.Type = input
	}
	if res.Type == "" {
		for _, field := range fields {
			key, value, ok := strings.Cut(field, "=")
			if !ok {
				return res, errors.Errorf("invalid value %s", field)
			}
			switch strings.TrimSpace(strings.ToLower(key)) {
			case "type":
				res.Type = value
			case "format":
				res.Format = value
			default:
				return res, errors.Errorf("unexpected key %q in %q", key, field)
			}
		}
	}
	if res.Format == "" {
		res.Format = "table"
	}
	if res.Type != "targets" && res.Type != "variables" {
		return res, errors.Errorf("invalid list type %q", res.Type)
	}
	if res.Format != "table" && res.Format != "json" {
		return res, errors.Errorf("invalid list format %q", res.Format)
	}
	return res, nil
}

func printVars(w io.Writer, format string, bctx *bakego.Context) error {
	type varItem struct {
		Name  string `json:"name"`
		Value string `json:"value"`
	}
	seen := map[string]bool{}
	var keys []string
	for k := range bctx.Defaults {
		seen[k] = true
		keys = append(keys, k)
	}
	for k := range bctx.Vars {
		if !seen[k] {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	items := make([]varItem, 0, len(keys))
	for _, k := range keys {
		items = append(items, varItem{Name: k, Value: bctx.Var(k, "")})
	}
	if format == "json" {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(items)
	}
	tw := tabwriter.NewWriter(w, 1, 8, 1, '\t', 0)
	defer tw.Flush()
	fmt.Fprintln(tw, "VARIABLE\tVALUE")
	for _, it := range items {
		fmt.Fprintf(tw, "%s\t%s\n", it.Name, it.Value)
	}
	return nil
}

func bakeFileRelativePaths() (bool, error) {
	v := strings.TrimSpace(os.Getenv(bakeEnvFileRelative))
	if v == "" {
		return false, nil
	}
	enabled, err := strconv.ParseBool(v)
	if err != nil {
		return false, errors.Wrapf(err, "failed to parse %s value %q", bakeEnvFileRelative, v)
	}
	return enabled, nil
}

func readBakeFiles(ctx context.Context, nodes []builder.Node, url string, names []string, stdin io.Reader, pw progress.Writer, filesFromEnv bool) (files []bake.File, inp *bake.Input, err error) {
	var lnames []string // local (cwd://)
	var rnames []string // remote
	var anames []string // all
	for _, v := range names {
		if tname, ok := strings.CutPrefix(v, "cwd://"); ok {
			lnames = append(lnames, tname)
			anames = append(anames, tname)
		} else {
			rnames = append(rnames, v)
			anames = append(anames, v)
		}
	}

	if url != "" {
		var rfiles []bake.File
		rfiles, inp, err = bake.ReadRemoteFiles(ctx, nodes, url, rnames, pw)
		if err != nil {
			return nil, nil, err
		}
		files = append(files, rfiles...)
	}

	if len(lnames) > 0 || url == "" {
		var lfiles []bake.File
		where := ""
		if filesFromEnv {
			where = " from " + bakeEnvFilePath + " env"
		}
		_ = progress.Wrap("[internal] load local bake definitions"+where, pw.Write, func(sub progress.SubLogger) error {
			if url != "" {
				lfiles, err = bake.ReadLocalFiles(lnames, stdin, sub)
			} else {
				lfiles, err = bake.ReadLocalFiles(anames, stdin, sub)
			}
			return nil
		})
		if err != nil {
			return nil, nil, err
		}
		files = append(files, lfiles...)
	}

	return files, inp, nil
}

func parseComposeOverrides(targets []*bake.Target, raw []string) (map[string]map[string]bake.Override, error) {
	out := map[string]map[string]bake.Override{}
	for _, item := range raw {
		keyPart, val, hasEq := strings.Cut(item, "=")
		appendTo := false
		if strings.HasSuffix(keyPart, "+") {
			appendTo = true
			keyPart = strings.TrimSuffix(keyPart, "+")
		}
		pattern, field, hasDot := strings.Cut(keyPart, ".")
		if !hasDot || !hasEq {
			continue
		}
		base, _, _ := strings.Cut(field, ".")
		for _, t := range targets {
			if t == nil {
				continue
			}
			if pattern != "*" && pattern != t.Name {
				continue
			}
			if out[t.Name] == nil {
				out[t.Name] = map[string]bake.Override{}
			}
			ov := out[t.Name][field]
			switch base {
			case "output", "cache-to", "cache-from", "tags", "platform", "secrets", "ssh", "attest", "entitlements", "network", "annotations", "policy", "no-cache-filter", "ulimits":
				ov.Append = appendTo
				ov.ArrValue = append(ov.ArrValue, val)
			default:
				ov.Value = val
			}
			out[t.Name][field] = ov
		}
	}
	return out, nil
}

func printTargetList(w io.Writer, format string, bctx *bakego.Context, composeCfg *bake.Config) error {
	type targetItem struct {
		Name        string `json:"name"`
		Kind        string `json:"kind"`
		Source      string `json:"source,omitempty"`
		Description string `json:"description,omitempty"`
		Group       bool   `json:"group,omitempty"`
	}
	seenGroups := map[string]bool{}
	seenTargets := map[string]bool{}
	items := make([]targetItem, 0, len(bctx.Groups)+len(bctx.Targets))
	for _, g := range bctx.Groups {
		seenGroups[g.Name] = true
		var members []string
		for _, t := range g.Targets {
			if t != nil {
				members = append(members, t.Name)
			}
		}
		for _, sub := range g.Groups {
			if sub != nil {
				members = append(members, sub.Name)
			}
		}
		slices.Sort(members)
		desc := g.Description
		if len(members) > 0 {
			if desc != "" {
				desc += " (" + strings.Join(members, ", ") + ")"
			} else {
				desc = strings.Join(members, ", ")
			}
		}
		items = append(items, targetItem{Name: g.Name, Kind: "group", Description: desc, Group: true})
	}
	for _, t := range bctx.Targets {
		if strings.HasPrefix(t.Name, "_") {
			continue
		}
		seenTargets[t.Name] = true
		kind, src := "dockerfile", t.Dockerfile
		switch {
		case t.LLB != nil || t.State != nil:
			kind, src = "llb", "llb"
		case t.BaseStage != nil:
			kind, src = "stage", t.BaseStage.String()
		case t.Frontend != nil:
			kind, src = t.Frontend.Kind, t.Frontend.Filename
		}
		items = append(items, targetItem{Name: t.Name, Kind: kind, Source: src, Description: t.Description})
	}
	if composeCfg != nil {
		for _, g := range composeCfg.Groups {
			if seenGroups[g.Name] {
				continue
			}
			desc := g.Description
			if len(g.Targets) > 0 {
				members := slices.Clone(g.Targets)
				slices.Sort(members)
				if desc != "" {
					desc += " (" + strings.Join(members, ", ") + ")"
				} else {
					desc = strings.Join(members, ", ")
				}
			}
			items = append(items, targetItem{Name: g.Name, Kind: "group", Description: desc, Group: true})
		}
		for _, t := range composeCfg.Targets {
			if strings.HasPrefix(t.Name, "_") || seenTargets[t.Name] {
				continue
			}
			src := ""
			if t.Dockerfile != nil {
				src = *t.Dockerfile
			}
			items = append(items, targetItem{Name: t.Name, Kind: "compose", Source: src, Description: t.Description})
		}
	}
	slices.SortFunc(items, func(a, b targetItem) int { return cmp.Compare(a.Name, b.Name) })
	if format == "json" {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(items)
	}
	tw := tabwriter.NewWriter(w, 1, 8, 1, '\t', 0)
	defer tw.Flush()
	fmt.Fprintln(tw, "TARGET\tKIND\tSOURCE\tDESCRIPTION")
	for _, it := range items {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", it.Name, it.Kind, it.Source, it.Description)
	}
	return nil
}

type syncWriter struct {
	w    io.Writer
	once sync.Once
	wait func() error
}

func (w *syncWriter) Write(p []byte) (int, error) {
	var err error
	w.once.Do(func() {
		if w.wait != nil {
			err = w.wait()
		}
	})
	if err != nil {
		return 0, err
	}
	return w.w.Write(p)
}
