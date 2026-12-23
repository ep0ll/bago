package instructions

import (
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/dexnore/lumet/instructions/add"
	dfcopy "github.com/dexnore/lumet/instructions/copy"
	"github.com/dexnore/lumet/instructions/healthcheck"
	"github.com/dexnore/lumet/instructions/run"
	dfcommand "github.com/moby/buildkit/frontend/dockerfile/command"
	"github.com/moby/buildkit/frontend/dockerfile/parser"
	"github.com/pkg/errors"
	"github.com/tonistiigi/go-csvvalue"
)

// ParseOnBuildInstruction parses a single Dockerfile instruction expression (such as
// an entry from OCI Image.Config.OnBuild) using BuildKit's dockerfile/parser and
// converts it into a decoupled Instruction callback.
func ParseOnBuildInstruction(expr string) (Instruction, error) {
	if err := validateOnbuildExpr(expr); err != nil {
		return nil, err
	}
	res, err := parser.Parse(strings.NewReader(expr))
	if err != nil {
		return nil, errors.Wrapf(err, "parsing ONBUILD expression %q", expr)
	}
	if len(res.AST.Children) != 1 {
		return nil, errors.Errorf("ONBUILD trigger must be a single instruction, got %d", len(res.AST.Children))
	}
	node := res.AST.Children[0]
	cmdName := strings.ToLower(node.Value)
	if err := validateOnbuildExpr(cmdName); err != nil {
		return nil, err
	}

	args, isJSON := nodeArgs(node)

	switch cmdName {
	case dfcommand.Run:
		return parseOnbuildRun(node, args, isJSON)
	case dfcommand.Copy:
		return parseOnbuildCopy(node.Flags, args)
	case dfcommand.Add:
		return parseOnbuildAdd(node.Flags, args)
	case dfcommand.Env:
		return parseOnbuildEnv(node.Flags, args)
	case dfcommand.Label:
		return parseOnbuildLabel(node.Flags, args)
	case dfcommand.Arg:
		return parseOnbuildArg(args)
	case dfcommand.Workdir:
		if len(args) != 1 {
			return nil, errors.New("WORKDIR requires exactly one argument")
		}
		return Workdir(args[0]), nil
	case dfcommand.User:
		if len(args) != 1 {
			return nil, errors.New("USER requires exactly one argument")
		}
		return User(args[0]), nil
	case dfcommand.Expose:
		return Expose(args...), nil
	case dfcommand.Volume:
		if hasFlag(node.Flags, "--unset") {
			return UnsetVolume(args...), nil
		}
		return Volume(args...), nil
	case dfcommand.StopSignal:
		if len(args) != 1 {
			return nil, errors.New("STOPSIGNAL requires exactly one argument")
		}
		return StopSignal(args[0]), nil
	case dfcommand.Shell:
		if !isJSON || len(args) == 0 {
			return nil, errors.New("SHELL requires JSON array form")
		}
		return Shell(args...), nil
	case dfcommand.Cmd:
		if isJSON {
			return Cmd(args...), nil
		}
		return CmdShell(strings.Join(args, " ")), nil
	case dfcommand.Entrypoint:
		if isJSON {
			return Entrypoint(args...), nil
		}
		return EntrypointShell(strings.Join(args, " ")), nil
	case dfcommand.Healthcheck:
		return parseOnbuildHealthcheck(node.Flags, args)
	default:
		return nil, errors.Errorf("unsupported ONBUILD instruction %q", cmdName)
	}
}

func nodeArgs(node *parser.Node) ([]string, bool) {
	var args []string
	isJSON := false
	for n := node.Next; n != nil; n = n.Next {
		if n.Attributes["json"] {
			isJSON = true
		}
		args = append(args, n.Value)
	}
	return args, isJSON
}

func hasFlag(flags []string, name string) bool {
	for _, f := range flags {
		if f == name {
			return true
		}
	}
	return false
}

func splitFlagKV(flag string) (string, string, bool) {
	k, v, ok := strings.Cut(strings.TrimPrefix(flag, "--"), "=")
	return k, v, ok
}

func parseOnbuildEnv(flags, args []string) (Instruction, error) {
	if hasFlag(flags, "--unset") {
		return UnsetEnv(args...), nil
	}
	kvs, err := parseKVs(args)
	if err != nil {
		return nil, err
	}
	return Env(kvs...), nil
}

func parseOnbuildLabel(flags, args []string) (Instruction, error) {
	if hasFlag(flags, "--unset") {
		return UnsetLabel(args...), nil
	}
	kvs, err := parseKVs(args)
	if err != nil {
		return nil, err
	}
	return Label(kvs...), nil
}

func parseKVs(args []string) ([]KV, error) {
	if len(args) == 0 {
		return nil, errors.New("expected at least one key=value pair")
	}
	// BuildKit's dockerfile/parser emits (key, value, delim) triples for ENV/LABEL,
	// where delim is "=" or "" (for legacy `ENV key value` without '=').
	if len(args)%3 == 0 {
		kvs := make([]KV, 0, len(args)/3)
		validTriples := true
		for i := 0; i < len(args); i += 3 {
			if args[i+2] != "=" && args[i+2] != "" {
				validTriples = false
				break
			}
			kvs = append(kvs, Pair(args[i], args[i+1]))
		}
		if validTriples {
			return kvs, nil
		}
	}
	// Fallback for two-arg form or explicit key=value strings.
	if len(args) == 2 && !strings.Contains(args[0], "=") {
		return []KV{Pair(args[0], args[1])}, nil
	}
	kvs := make([]KV, 0, len(args))
	for _, a := range args {
		k, v, ok := strings.Cut(a, "=")
		if !ok {
			return nil, errors.Errorf("invalid key=value syntax %q", a)
		}
		kvs = append(kvs, Pair(k, v))
	}
	return kvs, nil
}

func parseOnbuildArg(args []string) (Instruction, error) {
	if len(args) == 0 {
		return nil, errors.New("ARG requires at least one argument")
	}
	specs := make([]ArgSpec, 0, len(args))
	for _, a := range args {
		if k, v, ok := strings.Cut(a, "="); ok {
			specs = append(specs, ArgDefault(k, v))
		} else {
			specs = append(specs, ArgDef(a))
		}
	}
	return Arg(specs...), nil
}

func parseOnbuildCopy(flags, args []string) (Instruction, error) {
	if len(args) < 2 {
		return nil, errors.New("COPY requires at least two arguments")
	}
	var opts dfcopy.Options
	for _, f := range flags {
		k, v, ok := splitFlagKV(f)
		switch k {
		case "from":
			opts.From = v
		case "chown":
			opts.Chown = v
		case "chmod":
			opts.Chmod = v
		case "link":
			opts.Link = !ok || v == "true"
		case "parents":
			opts.Parents = !ok || v == "true"
		case "exclude":
			opts.Exclude = append(opts.Exclude, v)
		}
	}
	src := dfcopy.Src(args[:len(args)-1]...)
	dest := dfcopy.Dest(args[len(args)-1])
	return Copy(src, dest, opts), nil
}

func parseOnbuildAdd(flags, args []string) (Instruction, error) {
	if len(args) < 2 {
		return nil, errors.New("ADD requires at least two arguments")
	}
	var opts add.Options
	for _, f := range flags {
		k, v, ok := splitFlagKV(f)
		switch k {
		case "chown":
			opts.Chown = v
		case "chmod":
			opts.Chmod = v
		case "link":
			opts.Link = !ok || v == "true"
		case "exclude":
			opts.Exclude = append(opts.Exclude, v)
		case "checksum":
			opts.Checksum = v
		case "keep-git-dir":
			b := !ok || v == "true"
			opts.KeepGitDir = &b
		case "unpack":
			b := !ok || v == "true"
			opts.Unpack = &b
		}
	}
	src := add.Src(args[:len(args)-1]...)
	dest := add.Dest(args[len(args)-1])
	return Add(src, dest, opts), nil
}

func parseOnbuildRun(node *parser.Node, args []string, isJSON bool) (Instruction, error) {
	var opts run.Options
	for _, f := range node.Flags {
		k, v, _ := splitFlagKV(f)
		switch k {
		case "network":
			opts.Network = v
		case "security":
			opts.Security = v
		case "device":
			fields, err := csvvalue.Fields(v, nil)
			if err != nil {
				return nil, err
			}
			var dev run.Device
			for i, field := range fields {
				if dk, dv, ok := strings.Cut(field, "="); ok {
					switch dk {
					case "id", "name":
						dev.Name = dv
					case "required":
						b, err := strconv.ParseBool(dv)
						if err != nil {
							return nil, err
						}
						dev.Optional = !b
					}
				} else if i == 0 {
					dev.Name = field
				}
			}
			opts.Devices = append(opts.Devices, dev)
		case "mount":
			m, err := parseOnbuildMount(v)
			if err != nil {
				return nil, err
			}
			opts.Mounts = append(opts.Mounts, m)
		}
	}

	var cmd run.Command
	if len(node.Heredocs) > 0 {
		cmd = run.ScriptString(node.Heredocs[0].Name, node.Heredocs[0].Content)
	} else if isJSON {
		cmd = run.Exec(args...)
	} else {
		cmd = run.Shell(strings.Join(args, " "))
	}
	return Run(cmd, opts), nil
}

func parseOnbuildMount(raw string) (run.Mount, error) {
	fields, err := csvvalue.Fields(raw, nil)
	if err != nil {
		return run.Mount{}, err
	}
	m := run.Mount{Type: run.MountBind, ReadOnly: true}
	hasRO := false
	for _, field := range fields {
		k, v, ok := strings.Cut(field, "=")
		switch k {
		case "type":
			m.Type = v
		case "from":
			m.From = v
		case "source", "src":
			m.Source = v
		case "target", "dst", "destination":
			m.Target = v
		case "id":
			m.CacheID = v
		case "sharing":
			m.CacheSharing = v
		case "ro", "readonly":
			hasRO = true
			m.ReadOnly = !ok || v == "true"
		case "rw", "readwrite":
			hasRO = true
			m.ReadOnly = ok && v == "false"
		case "required":
			m.Required = !ok || v == "true"
		case "env":
			ev := v
			m.Env = &ev
		case "size":
			sz, err := strconv.ParseInt(v, 10, 64)
			if err != nil {
				return run.Mount{}, err
			}
			m.SizeLimit = sz
		case "uid":
			u, err := strconv.Atoi(v)
			if err != nil {
				return run.Mount{}, err
			}
			m.UID = &u
		case "gid":
			g, err := strconv.Atoi(v)
			if err != nil {
				return run.Mount{}, err
			}
			m.GID = &g
		case "mode":
			p, err := strconv.ParseUint(v, 8, 32)
			if err != nil {
				return run.Mount{}, err
			}
			mode := os.FileMode(p)
			m.Mode = &mode
		}
	}
	if m.Type == run.MountCache && !hasRO {
		m.ReadOnly = false
	}
	return m, nil
}

func parseOnbuildHealthcheck(flags, args []string) (Instruction, error) {
	if len(args) > 0 && strings.EqualFold(args[0], "NONE") {
		return HealthcheckNone(), nil
	}
	var opts healthcheck.Options
	for _, f := range flags {
		k, v, _ := splitFlagKV(f)
		switch k {
		case "interval":
			d, err := time.ParseDuration(v)
			if err != nil {
				return nil, err
			}
			opts.Interval = d
		case "timeout":
			d, err := time.ParseDuration(v)
			if err != nil {
				return nil, err
			}
			opts.Timeout = d
		case "start-period":
			d, err := time.ParseDuration(v)
			if err != nil {
				return nil, err
			}
			opts.StartPeriod = d
		case "start-interval":
			d, err := time.ParseDuration(v)
			if err != nil {
				return nil, err
			}
			opts.StartInterval = d
		case "retries":
			r, err := strconv.Atoi(v)
			if err != nil {
				return nil, err
			}
			opts.Retries = r
		}
	}
	if len(args) >= 2 && strings.EqualFold(args[0], "CMD") {
		opts.Test = healthcheck.Cmd(args[1:]...)
	} else if len(args) > 0 {
		opts.Test = healthcheck.Shell(strings.Join(args, " "))
	}
	return Healthcheck(opts), nil
}
