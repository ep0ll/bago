package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// exitCodeError carries a process exit code for --call=check/lint failures
// without requiring buildx's unvendored cobrautil package.
type exitCodeError int

func (e exitCodeError) Error() string {
	return fmt.Sprintf("exit status %d", int(e))
}

func (e exitCodeError) ExitCode() int {
	return int(e)
}

// cleanPaths validates bake file paths from BUILDX_BAKE_FILE while preserving
// "-" for stdin without calling os.Stat on it.
func cleanPaths(p []string) ([]string, error) {
	var paths []string
	for _, f := range p {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}
		if f == "-" {
			paths = append(paths, f)
			continue
		}
		if _, err := os.Stat(f); err != nil {
			return nil, err
		}
		paths = append(paths, f)
	}
	return paths, nil
}

// bakeArgs splits positional CLI arguments into optional remote URL, command
// context, and target names matching docker buildx bake semantics.
func bakeArgs(args []string, isRemote func(string) bool) (url, cmdContext string, targets []string) {
	cmdContext, targets = "cwd://", args
	if len(targets) == 0 || !isRemote(targets[0]) {
		return url, cmdContext, targets
	}
	url, targets = targets[0], targets[1:]
	if len(targets) == 0 || !isRemote(targets[0]) {
		return url, cmdContext, targets
	}
	cmdContext, targets = targets[0], targets[1:]
	return url, cmdContext, targets
}

// bakeJobOptions captures parsed -j/--jobs settings.
type bakeJobOptions struct {
	Mode     string
	Parallel int
}

// parseBakeJobs parses -j/--jobs ("N" or "mode[,parallel=N]").
// Valid modes: fail-fast, defer-output, defer-error.
func parseBakeJobs(value string) (bakeJobOptions, error) {
	out := bakeJobOptions{Mode: "fail-fast"}
	value = strings.TrimSpace(value)
	if value == "" {
		return out, nil
	}
	if n, err := strconv.Atoi(value); err == nil {
		if n < 0 {
			return out, fmt.Errorf("invalid jobs parallel value %q: must be a non-negative integer", value)
		}
		out.Parallel = n
		return out, nil
	}

	seen := map[string]bool{}
	for _, field := range strings.Split(value, ",") {
		field = strings.TrimSpace(field)
		if field == "" {
			continue
		}
		key, val, ok := strings.Cut(field, "=")
		if !ok {
			key, val = "mode", key
		}
		key = strings.ToLower(strings.TrimSpace(key))
		val = strings.TrimSpace(val)
		if seen[key] {
			return out, fmt.Errorf("duplicate jobs option %q", key)
		}
		seen[key] = true
		switch key {
		case "mode":
			switch val {
			case "fail-fast", "defer-output", "defer-error":
				out.Mode = val
			default:
				return out, fmt.Errorf("invalid jobs mode %q", val)
			}
		case "parallel":
			n, err := strconv.Atoi(val)
			if err != nil || n < 0 {
				return out, fmt.Errorf("invalid jobs parallel value %q: must be a non-negative integer", val)
			}
			out.Parallel = n
		default:
			return out, fmt.Errorf("unknown jobs option %q", key)
		}
	}
	return out, nil
}

// decodeExporterResponse attempts to decode JSON-encoded values inside a
// BuildKit SolveResponse ExporterResponse map.
func decodeExporterResponse(in map[string]string) map[string]any {
	out := make(map[string]any, len(in))
	for k, v := range in {
		var decoded any
		if len(v) > 0 && (v[0] == '{' || v[0] == '[') && json.Unmarshal([]byte(v), &decoded) == nil {
			out[k] = decoded
			continue
		}
		out[k] = v
	}
	return out
}

// writeMetadataFile writes build metadata JSON atomically to filename.
func writeMetadataFile(filename string, dt map[string]any) error {
	raw, err := json.MarshalIndent(dt, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')

	dir := filepath.Dir(filename)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}

	tmp, err := os.CreateTemp(dir, ".bago-metadata-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, filename); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// printCallResult renders BuildKit subrequest results (check/lint/outline/targets)
// from a SolveResponse ExporterResponse map and returns a non-zero exit code when
// a check/lint subrequest reports status errors (unless ignoreStatus is true).
func printCallResult(w io.Writer, callName, format string, ignoreStatus bool, res map[string]string) (int, error) {
	if len(res) == 0 {
		return 0, nil
	}

	exitCode := 0
	if !ignoreStatus {
		if rawStatus, ok := res["frontend.result.status"]; ok && rawStatus != "" && rawStatus != "0" {
			if n, err := strconv.Atoi(rawStatus); err == nil && n != 0 {
				exitCode = n
			} else {
				exitCode = 1
			}
		}
	}

	if format == "json" {
		if raw, ok := res["result.json"]; ok && raw != "" {
			_, err := fmt.Fprintln(w, raw)
			return exitCode, err
		}
		if raw, ok := res["frontend.result.txt"]; ok && raw != "" {
			enc, err := json.Marshal(map[string]any{
				callName: raw,
			})
			if err != nil {
				return exitCode, err
			}
			_, err = fmt.Fprintln(w, string(enc))
			return exitCode, err
		}
		decoded := decodeExporterResponse(res)
		raw, err := json.MarshalIndent(decoded, "", "  ")
		if err != nil {
			return exitCode, err
		}
		_, err = fmt.Fprintln(w, string(raw))
		return exitCode, err
	}

	if raw, ok := res["result.txt"]; ok && raw != "" {
		if _, err := fmt.Fprint(w, raw); err != nil {
			return exitCode, err
		}
		if !strings.HasSuffix(raw, "\n") {
			_, _ = fmt.Fprintln(w)
		}
		return exitCode, nil
	}
	if raw, ok := res["frontend.result.txt"]; ok && raw != "" {
		if _, err := fmt.Fprint(w, raw); err != nil {
			return exitCode, err
		}
		if !strings.HasSuffix(raw, "\n") {
			_, _ = fmt.Fprintln(w)
		}
		return exitCode, nil
	}
	if raw, ok := res["result.json"]; ok && raw != "" {
		_, err := fmt.Fprintln(w, raw)
		return exitCode, err
	}

	for _, k := range slices.Sorted(func(yield func(string) bool) {
		for k := range res {
			if !yield(k) {
				return
			}
		}
	}) {
		if strings.HasPrefix(k, "frontend.result.") {
			continue
		}
		if _, err := fmt.Fprintf(w, "%s: %s\n", k, res[k]); err != nil {
			return exitCode, err
		}
	}
	return exitCode, nil
}

// targetResult records the terminal outcome of executing a single bake target.
type targetResult struct {
	Err     error
	Aborted bool
}

// runTargetsWithJobs executes target names according to jobs.Mode (fail-fast,
// defer-output, defer-error) and jobs.Parallel concurrency limit.
func runTargetsWithJobs[T any](
	ctx context.Context,
	jobs bakeJobOptions,
	names []string,
	runOne func(ctx context.Context, name string) (T, error),
) (map[string]T, map[string]targetResult, error) {
	results := make(map[string]targetResult, len(names))
	out := make(map[string]T, len(names))
	if len(names) == 0 {
		return out, results, nil
	}

	limit := jobs.Parallel
	if limit <= 0 || limit > len(names) {
		limit = len(names)
	}

	runCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)

	sem := make(chan struct{}, limit)
	var (
		mu   sync.Mutex
		wg   sync.WaitGroup
		errs []error
	)

	for _, name := range names {
		name := name
		wg.Add(1)
		go func() {
			defer wg.Done()

			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-runCtx.Done():
				mu.Lock()
				results[name] = targetResult{Aborted: true, Err: context.Cause(runCtx)}
				mu.Unlock()
				return
			}

			if err := runCtx.Err(); err != nil {
				mu.Lock()
				results[name] = targetResult{Aborted: true, Err: context.Cause(runCtx)}
				mu.Unlock()
				return
			}

			res, err := runOne(runCtx, name)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				if errors.Is(err, context.Canceled) && jobs.Mode == "fail-fast" && runCtx.Err() != nil {
					results[name] = targetResult{Aborted: true, Err: err}
				} else {
					results[name] = targetResult{Err: err}
				}
				errs = append(errs, fmt.Errorf("target %s: %w", name, err))
				if jobs.Mode == "fail-fast" {
					cancel(err)
				}
				return
			}
			out[name] = res
			results[name] = targetResult{}
		}()
	}

	wg.Wait()
	if len(errs) > 0 {
		return out, results, errors.Join(errs...)
	}
	return out, results, nil
}

// formatTargetSummary renders a human-readable per-target status summary.
func formatTargetSummary(names []string, results map[string]targetResult) string {
	var b strings.Builder
	for _, name := range names {
		status := "not started"
		if r, ok := results[name]; ok {
			switch {
			case r.Aborted:
				status = "aborted"
			case r.Err != nil:
				status = "failed"
			default:
				status = "succeeded"
			}
		}
		fmt.Fprintf(&b, "  %s: %s\n", name, status)
	}
	return b.String()
}

// immutableSort returns a sorted copy of s without mutating s.
func immutableSort(s []string) []string {
	if sort.StringsAreSorted(s) {
		return s
	}
	cpy := make([]string, len(s))
	copy(cpy, s)
	sort.Strings(cpy)
	return cpy
}

func buildWithJobs[R any](
	ctx context.Context,
	jobs bakeJobOptions,
	names []string,
	run func(ctx context.Context, batch []string) (map[string]R, error),
) (map[string]R, map[string]targetResult, error) {
	if jobs.Mode == "fail-fast" && jobs.Parallel == 0 {
		r, err := run(ctx, names)
		return r, nil, err
	}
	perTarget, results, err := runTargetsWithJobs(ctx, jobs, names, func(runCtx context.Context, name string) (R, error) {
		var zero R
		r, err := run(runCtx, []string{name})
		if err != nil {
			return zero, err
		}
		return r[name], nil
	})
	return perTarget, results, err
}

