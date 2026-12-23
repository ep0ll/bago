// Command bago is a programmable docker buildx bake CLI powered by Go (Yaegi)
// and BuildKit LLB. It mirrors docker buildx bake's full CLI surface while
// passing a typed *bakego.Context directly into Go bake programs.
package main

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/dexnore/bago/pkg/bakego"
	"github.com/dexnore/bago/pkg/interp"

	"github.com/containerd/platforms"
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
)

var defaultBakeFiles = []string{
	"docker-bake.go",
	"bago.go",
	"bake.go",
	"docker-bake.override.go",
	"bago.override.go",
}

type options struct {
	files        []string
	overrides    []string
	vars         []string
	policy       []string
	allow        []string
	builderName  string
	progressMode string
	sbom         string
	provenance   string
	callFunc     string
	check        bool
	exportPush   bool
	exportLoad   bool
	noCache      bool
	noCacheSet   bool
	pull         bool
	pullSet      bool
	printOnly    bool
	list         string
	metadataFile string
}

func main() {
	cmd := newRootCmd()
	if err := cmd.Execute(); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func newRootCmd() *cobra.Command {
	var opts options

	cmd := &cobra.Command{
		Use:   "bago [OPTIONS] [TARGET...]",
		Short: "Programmable docker buildx bake powered by Go (Yaegi) and BuildKit LLB",
		RunE: func(cmd *cobra.Command, args []string) error {
			opts.noCacheSet = cmd.Flags().Lookup("no-cache").Changed
			opts.pullSet = cmd.Flags().Lookup("pull").Changed
			if opts.check && opts.callFunc == "" {
				opts.callFunc = "check"
			}
			return run(cmd.Context(), args, opts)
		},
		SilenceUsage:  true,
		SilenceErrors: true,
	}

	f := cmd.Flags()
	f.StringArrayVarP(&opts.files, "file", "f", nil, "Go bake program file (defaults to docker-bake.go, bago.go, bake.go)")
	f.StringArrayVar(&opts.overrides, "set", nil, `Override target value (e.g., "targetpattern.key=value")`)
	f.StringArrayVar(&opts.vars, "var", nil, `Set a variable value (e.g., "name=value")`)
	f.StringArrayVar(&opts.policy, "policy", nil, `Global policy evaluation options (format: "[disabled=true|false][,strict=true|false][,log-level=level]")`)
	f.StringArrayVar(&opts.allow, "allow", nil, "Allow build to access specified resources")
	f.StringVar(&opts.builderName, "builder", "", "Override the configured builder instance")
	f.StringVar(&opts.progressMode, "progress", "auto", `Set type of progress output ("auto", "plain", "tty", "rawjson")`)
	f.StringVar(&opts.sbom, "sbom", "", `Shorthand for "--set=*.attest=type=sbom"`)
	f.StringVar(&opts.provenance, "provenance", "", `Shorthand for "--set=*.attest=type=provenance"`)
	f.StringVar(&opts.callFunc, "call", "", `Set method for evaluating build ("check", "outline", "targets")`)
	f.BoolVar(&opts.check, "check", false, `Shorthand for "--call=check"`)
	f.BoolVar(&opts.exportLoad, "load", false, `Shorthand for "--set=*.output=type=docker"`)
	f.BoolVar(&opts.exportPush, "push", false, `Shorthand for "--set=*.output=type=registry"`)
	f.BoolVar(&opts.noCache, "no-cache", false, "Do not use cache when building the image")
	f.BoolVar(&opts.pull, "pull", false, "Always attempt to pull all referenced images")
	f.BoolVar(&opts.printOnly, "print", false, "Print the resolved bake graph as JSON without building")
	f.StringVar(&opts.list, "list", "", `List targets or variables (e.g., "targets", "variables", or "type=targets,format=json")`)
	f.StringVar(&opts.metadataFile, "metadata-file", "", "Write build result metadata to the file")

	return cmd
}

func run(ctx context.Context, targets []string, opts options) error {
	if opts.printOnly && opts.list != "" {
		return errors.New("--print and --list are mutually exclusive")
	}

	files, err := discoverFiles(opts.files)
	if err != nil {
		return err
	}
	if len(files) == 0 {
		return errors.New("couldn't find a Go bake definition (expected docker-bake.go, bago.go, or -f <file>)")
	}

	vars, err := parseVars(opts.vars)
	if err != nil {
		return err
	}

	defaults := map[string]string{
		"BAKE_CMD_CONTEXT":    "cwd://",
		"BAKE_LOCAL_PLATFORM": platforms.Format(platforms.DefaultSpec()),
	}

	ev := interp.New(interp.Options{
		Vars:     vars,
		Defaults: defaults,
		Builder:  opts.builderName,
	})
	bctx, err := ev.EvalFiles(ctx, files)
	if err != nil {
		return err
	}

	if opts.list != "" {
		return handleList(os.Stdout, opts.list, bctx)
	}

	overrides := append([]string{}, opts.overrides...)
	if opts.exportPush {
		overrides = append(overrides, "*.push=true")
	}
	if opts.exportLoad {
		overrides = append(overrides, "*.load=true")
	}
	if opts.callFunc != "" {
		overrides = append(overrides, fmt.Sprintf("*.call=%s", opts.callFunc))
	}
	if opts.noCacheSet {
		overrides = append(overrides, fmt.Sprintf("*.no-cache=%t", opts.noCache))
	}
	if opts.pullSet {
		overrides = append(overrides, fmt.Sprintf("*.pull=%t", opts.pull))
	}
	if opts.sbom != "" {
		overrides = append(overrides, fmt.Sprintf("*.attest=%s", buildflags.CanonicalizeAttest("sbom", opts.sbom)))
	}
	if opts.provenance != "" {
		overrides = append(overrides, fmt.Sprintf("*.attest=%s", buildflags.CanonicalizeAttest("provenance", opts.provenance)))
	}
	for _, p := range opts.policy {
		overrides = append(overrides, "*.policy+="+p)
	}

	ent, err := bake.ParseEntitlements(opts.allow)
	if err != nil {
		return err
	}
	wd, err := os.Getwd()
	if err != nil {
		return errors.Wrap(err, "failed to get working directory")
	}
	ent.FSRead = append(ent.FSRead, wd)
	ent.FSWrite = append(ent.FSWrite, wd)

	resolved, err := bctx.Resolve(targets, overrides, &ent)
	if err != nil {
		return err
	}

	if opts.printOnly {
		dt, err := resolved.MarshalJSON()
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(os.Stdout, string(dt))
		return err
	}

	bo, err := resolved.ToBuildOpts(nil)
	if err != nil {
		return err
	}

	dockerCli, err := command.NewDockerCli()
	if err != nil {
		return err
	}
	if err := dockerCli.Initialize(flags.NewClientOptions()); err != nil {
		return err
	}

	authProvider := authprovider.NewDockerAuthProvider(authprovider.DockerAuthProviderConfig{
		AuthConfigProvider: dockerconfig.LoadAuthConfig(dockerCli),
	})
	for k, opt := range bo {
		opt.Session = append(opt.Session, authProvider)
		bo[k] = opt
	}

	b, err := builder.New(dockerCli,
		builder.WithName(opts.builderName),
		builder.WithContextPathHash(wd),
	)
	if err != nil {
		return err
	}
	nodes, err := b.LoadNodes(ctx)
	if err != nil {
		return err
	}

	progressMode := progressui.DisplayMode(opts.progressMode)
	printer, err := progress.NewPrinter(ctx, os.Stderr, progressMode,
		progress.WithDesc(
			fmt.Sprintf("building with %q instance using %s driver", b.Name, b.Driver),
			fmt.Sprintf("%s:%s", b.Driver, b.Name),
		),
	)
	if err != nil {
		return err
	}

	resp, buildErr := build.Build(ctx, nodes, bo, dockerutil.NewClient(dockerCli), confutil.NewConfig(dockerCli), printer)
	if waitErr := printer.Wait(); buildErr == nil {
		buildErr = waitErr
	}
	if buildErr != nil {
		return buildErr
	}

	if opts.metadataFile != "" {
		dt := map[string]any{}
		for name, r := range resp {
			dt[name] = r.ExporterResponse
		}
		raw, err := json.MarshalIndent(dt, "", "  ")
		if err != nil {
			return err
		}
		if err := os.WriteFile(opts.metadataFile, raw, 0o644); err != nil {
			return err
		}
	}

	return nil
}

func discoverFiles(explicit []string) ([]string, error) {
	if len(explicit) > 0 {
		for _, f := range explicit {
			if _, err := os.Stat(f); err != nil {
				return nil, err
			}
		}
		return explicit, nil
	}
	var found []string
	for _, candidate := range defaultBakeFiles {
		if _, err := os.Stat(candidate); err == nil {
			found = append(found, candidate)
		}
	}
	return found, nil
}

func parseVars(raw []string) (map[string]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	out := make(map[string]string, len(raw))
	for _, entry := range raw {
		k, v, ok := strings.Cut(entry, "=")
		if !ok || k == "" {
			return nil, fmt.Errorf("invalid variable %q, expected key=value", entry)
		}
		out[k] = v
	}
	return out, nil
}

func parseListSpec(spec string) (listType, format string, err error) {
	format = "table"
	if !strings.Contains(spec, "=") {
		listType = spec
	} else {
		for _, part := range strings.Split(spec, ",") {
			k, v, ok := strings.Cut(part, "=")
			if !ok {
				return "", "", fmt.Errorf("invalid list option %q", part)
			}
			switch strings.TrimSpace(k) {
			case "type":
				listType = strings.TrimSpace(v)
			case "format":
				format = strings.TrimSpace(v)
			default:
				return "", "", fmt.Errorf("unknown list key %q", k)
			}
		}
	}
	if listType != "targets" && listType != "variables" {
		return "", "", fmt.Errorf("invalid list type %q (expected targets or variables)", listType)
	}
	if format != "table" && format != "json" {
		return "", "", fmt.Errorf("invalid list format %q (expected table or json)", format)
	}
	return listType, format, nil
}

func handleList(w io.Writer, spec string, bctx *bakego.Context) error {
	listType, format, err := parseListSpec(spec)
	if err != nil {
		return err
	}

	switch listType {
	case "targets":
		type item struct {
			Name        string `json:"name"`
			Kind        string `json:"kind"`
			Source      string `json:"source,omitempty"`
			Description string `json:"description,omitempty"`
		}
		var items []item
		for _, g := range bctx.Groups {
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
			items = append(items, item{Name: g.Name, Kind: "group", Description: desc})
		}
		for _, t := range bctx.Targets {
			if strings.HasPrefix(t.Name, "_") {
				continue
			}
			kind := "dockerfile"
			src := t.Dockerfile
			switch {
			case t.LLB != nil || t.State != nil:
				kind = "llb"
				src = "llb"
			case t.BaseStage != nil:
				kind = "stage"
				src = t.BaseStage.String()
			case t.Frontend != nil:
				kind = t.Frontend.Kind
				src = t.Frontend.Filename
			}
			items = append(items, item{
				Name:        t.Name,
				Kind:        kind,
				Source:      src,
				Description: t.Description,
			})
		}
		slices.SortFunc(items, func(a, b item) int { return cmp.Compare(a.Name, b.Name) })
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

	case "variables":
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
		var items []varItem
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
	return nil
}
