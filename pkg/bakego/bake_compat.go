package bakego

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

const (
	envDisableVarsEnvLookup = "BUILDX_BAKE_DISABLE_VARS_ENV_LOOKUP"
	envGitAuthToken         = "BUILDX_BAKE_GIT_AUTH_TOKEN"
	envGitAuthHeader        = "BUILDX_BAKE_GIT_AUTH_HEADER"
)

var validTargetNameRe = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

// sanitizeTargetName replaces dots with underscores to match docker/buildx bake
// target name sanitization rules.
func sanitizeTargetName(name string) string {
	return strings.ReplaceAll(name, ".", "_")
}

// validateTargetName verifies that name contains only [a-zA-Z0-9_-]+.
func validateTargetName(name string) error {
	if !validTargetNameRe.MatchString(name) {
		return fmt.Errorf("only [a-zA-Z0-9_-]+ characters are allowed: %q", name)
	}
	return nil
}

// envLookupAllowed reports whether environment variable lookup is permitted
// during override/compose evaluation.
func envLookupAllowed() bool {
	v, ok := os.LookupEnv(envDisableVarsEnvLookup)
	if !ok || v == "" {
		return true
	}
	disabled, err := strconv.ParseBool(v)
	if err != nil {
		return true
	}
	return !disabled
}

// removeDupesStr returns a copy of in with duplicate entries removed while
// preserving first-seen order.
func removeDupesStr(in []string) []string {
	if len(in) == 0 {
		return in
	}
	return dedupStrings(in)
}

// isSubset reports whether every element in sub is present in super.
func isSubset(sub, super []string) bool {
	for _, s := range sub {
		if !slices.Contains(super, s) {
			return false
		}
	}
	return true
}

// remoteURLWithSubdir attaches or updates the subdirectory fragment on a remote
// Git or archive URL while preserving any existing ref component before ":".
func remoteURLWithSubdir(rawURL, subdir string) string {
	subdir = strings.TrimPrefix(filepath.ToSlash(subdir), "./")
	subdir = strings.Trim(subdir, "/")
	if subdir == "" || subdir == "." {
		return rawURL
	}
	base, frag, hasFrag := strings.Cut(rawURL, "#")
	if !hasFrag || frag == "" {
		return base + "#:" + subdir
	}
	ref, _, _ := strings.Cut(frag, ":")
	return base + "#" + ref + ":" + subdir
}

// isLocalPath reports whether p refers to a local filesystem path rather than a
// remote URL, image reference, target link, or inline LLB source.
func isLocalPath(p string) bool {
	if p == "" {
		return false
	}
	lower := strings.ToLower(p)
	for _, prefix := range []string{
		"http://",
		"https://",
		"git://",
		"git@",
		"ssh://",
		"docker-image://",
		"target:",
		"llb://",
	} {
		if strings.HasPrefix(lower, prefix) {
			return false
		}
	}
	return true
}

// gitAuthHostFromURL extracts the lowercase hostname from an HTTP(S), SSH, or
// SCP-style Git URL.
func gitAuthHostFromURL(rawURL string) string {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return ""
	}
	if strings.Contains(rawURL, "://") {
		u, err := url.Parse(rawURL)
		if err != nil {
			return ""
		}
		return strings.ToLower(u.Hostname())
	}
	if atIdx := strings.Index(rawURL, "@"); atIdx >= 0 {
		rest := rawURL[atIdx+1:]
		host, _, ok := strings.Cut(rest, ":")
		if ok && !strings.Contains(host, "/") {
			return strings.ToLower(host)
		}
	}
	return ""
}

// shouldAttachGitAuthSecrets reports whether git auth secrets from the
// environment should be forwarded for contextPath given the remote bake URL.
func shouldAttachGitAuthSecrets(inpURL, contextPath string) bool {
	inpHost := gitAuthHostFromURL(inpURL)
	ctxHost := gitAuthHostFromURL(contextPath)
	if inpHost == "" || ctxHost == "" {
		return false
	}
	return strings.EqualFold(inpHost, ctxHost)
}

// findGitAuthEnvKey returns the matching environment variable key for a git auth
// setting (token or header) if set and non-empty.
func findGitAuthEnvKey(baseKey string) (string, bool) {
	if v, ok := os.LookupEnv(baseKey); ok && v != "" {
		return baseKey, true
	}
	return "", false
}

// escapeBakeInterp escapes "${" and "%{" sequences for HCL-compatible JSON
// serialization.
func escapeBakeInterp(s string) string {
	s = strings.ReplaceAll(s, "${", "$${")
	s = strings.ReplaceAll(s, "%{", "%%{")
	return s
}

func escapeStringSlice(in []string) []string {
	if len(in) == 0 {
		return in
	}
	out := make([]string, len(in))
	for i, s := range in {
		out[i] = escapeBakeInterp(s)
	}
	return out
}

func escapeStringPtrMap(in map[string]*string) map[string]*string {
	if len(in) == 0 {
		return in
	}
	out := make(map[string]*string, len(in))
	for k, v := range in {
		if v == nil {
			out[k] = nil
			continue
		}
		esc := escapeBakeInterp(*v)
		out[k] = &esc
	}
	return out
}

// collectLocalPathsFromTarget returns unique local filesystem paths referenced
// by a target's context, dockerfile, and named contexts.
func collectLocalPathsFromTarget(ctxPath, dfPath string, contexts map[string]string) []string {
	var paths []string
	if isLocalPath(ctxPath) {
		paths = append(paths, ctxPath)
	}
	if isLocalPath(dfPath) && !strings.HasPrefix(dfPath, "cwd://") {
		paths = append(paths, dfPath)
	}
	for _, v := range contexts {
		if isLocalPath(v) {
			paths = append(paths, v)
		}
	}
	return removeDupesStr(paths)
}
