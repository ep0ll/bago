package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCleanPathsAllowsStdin(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "docker-bake.go")
	if err := os.WriteFile(f, []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	got, err := cleanPaths([]string{"  ", "-", " " + f + " "})
	if err != nil {
		t.Fatalf("cleanPaths failed: %v", err)
	}
	if len(got) != 2 || got[0] != "-" || got[1] != f {
		t.Fatalf("unexpected paths: %v", got)
	}

	if _, err := cleanPaths([]string{filepath.Join(dir, "missing.go")}); err == nil {
		t.Fatalf("expected error for missing file")
	}
}

func TestBakeArgs(t *testing.T) {
	isRemote := func(s string) bool {
		return strings.Contains(s, "://") || strings.HasPrefix(s, "git@")
	}

	url, cmdCtx, targets := bakeArgs([]string{"api", "web"}, isRemote)
	if url != "" || cmdCtx != "cwd://" || len(targets) != 2 {
		t.Fatalf("unexpected local args result: %q %q %v", url, cmdCtx, targets)
	}

	url, cmdCtx, targets = bakeArgs([]string{"git://host/repo.git", "api"}, isRemote)
	if url != "git://host/repo.git" || cmdCtx != "cwd://" || len(targets) != 1 || targets[0] != "api" {
		t.Fatalf("unexpected remote url result: %q %q %v", url, cmdCtx, targets)
	}

	url, cmdCtx, targets = bakeArgs([]string{"git://host/repo.git", "git@host:org/ctx.git", "api"}, isRemote)
	if url != "git://host/repo.git" || cmdCtx != "git@host:org/ctx.git" || len(targets) != 1 {
		t.Fatalf("unexpected remote url + ctx result: %q %q %v", url, cmdCtx, targets)
	}
}

func TestParseBakeJobs(t *testing.T) {
	got, err := parseBakeJobs("4")
	if err != nil || got.Mode != "fail-fast" || got.Parallel != 4 {
		t.Fatalf("unexpected jobs(4): %+v err=%v", got, err)
	}

	got, err = parseBakeJobs("defer-error,parallel=2")
	if err != nil || got.Mode != "defer-error" || got.Parallel != 2 {
		t.Fatalf("unexpected jobs(defer-error,parallel=2): %+v err=%v", got, err)
	}

	for _, bad := range []string{"-1", "bogus", "mode=fail-fast,mode=defer-error", "unknown=1"} {
		if _, err := parseBakeJobs(bad); err == nil {
			t.Fatalf("expected error for %q", bad)
		}
	}
}

func TestDecodeExporterResponseAndWriteMetadata(t *testing.T) {
	decoded := decodeExporterResponse(map[string]string{
		"containerimage.digest": "sha256:abc",
		"containerimage.config": `{"os":"linux"}`,
	})
	if decoded["containerimage.digest"] != "sha256:abc" {
		t.Fatalf("unexpected digest: %#v", decoded["containerimage.digest"])
	}
	if _, ok := decoded["containerimage.config"].(map[string]any); !ok {
		t.Fatalf("expected decoded JSON object, got %T", decoded["containerimage.config"])
	}

	path := filepath.Join(t.TempDir(), "nested", "metadata.json")
	if err := writeMetadataFile(path, decoded); err != nil {
		t.Fatalf("writeMetadataFile failed: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var roundTrip map[string]any
	if err := json.Unmarshal(raw, &roundTrip); err != nil {
		t.Fatalf("invalid metadata JSON: %v", err)
	}
}

func TestPrintCallResult(t *testing.T) {
	var buf bytes.Buffer
	code, err := printCallResult(&buf, "check", "text", false, map[string]string{
		"frontend.result.status": "1",
		"result.txt":             "Check failed: missing USER",
	})
	if err != nil {
		t.Fatalf("printCallResult failed: %v", err)
	}
	if code != 1 {
		t.Fatalf("expected exit code 1, got %d", code)
	}
	if !strings.Contains(buf.String(), "missing USER") {
		t.Fatalf("unexpected output: %q", buf.String())
	}

	buf.Reset()
	code, err = printCallResult(&buf, "check", "json", true, map[string]string{
		"frontend.result.status": "2",
		"result.json":            `{"warnings":[]}`,
	})
	if err != nil {
		t.Fatalf("printCallResult json failed: %v", err)
	}
	if code != 0 {
		t.Fatalf("expected ignored exit code 0, got %d", code)
	}
	if !strings.Contains(buf.String(), `"warnings"`) {
		t.Fatalf("unexpected json output: %q", buf.String())
	}
}

func TestRunTargetsWithJobsAndSummary(t *testing.T) {
	got, results, err := runTargetsWithJobs(context.Background(), bakeJobOptions{Mode: "defer-error", Parallel: 2}, []string{"a", "b", "c"}, func(ctx context.Context, name string) (string, error) {
		if name == "b" {
			return "", errors.New("boom")
		}
		return "ok:" + name, nil
	})
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("expected boom error, got %v", err)
	}
	if got["a"] != "ok:a" || got["c"] != "ok:c" {
		t.Fatalf("expected healthy targets to finish in defer-error mode, got %v", got)
	}
	summary := formatTargetSummary([]string{"a", "b", "c"}, results)
	for _, want := range []string{"a: succeeded", "b: failed", "c: succeeded"} {
		if !strings.Contains(summary, want) {
			t.Fatalf("summary %q missing %q", summary, want)
		}
	}
}

func TestBuildWithJobsFastPath(t *testing.T) {
	calls := 0
	got, results, err := buildWithJobs(context.Background(), bakeJobOptions{Mode: "fail-fast", Parallel: 0}, []string{"api", "web"}, func(ctx context.Context, batch []string) (map[string]string, error) {
		calls++
		if len(batch) != 2 {
			t.Fatalf("expected single batched call, got %v", batch)
		}
		return map[string]string{"api": "1", "web": "2"}, nil
	})
	if err != nil || calls != 1 || results != nil || len(got) != 2 {
		t.Fatalf("unexpected fast path result: calls=%d results=%v got=%v err=%v", calls, results, got, err)
	}
}
