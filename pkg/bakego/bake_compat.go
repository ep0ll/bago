package bakego

import (
	"fmt"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

const envDisableVarsEnvLookup = "BUILDX_BAKE_DISABLE_VARS_ENV_LOOKUP"

var validTargetNameRe = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

// sanitizeTargetName mirrors buildx/bake's unexported sanitizeTargetName.
func sanitizeTargetName(name string) string {
	return strings.ReplaceAll(name, ".", "_")
}

// validateTargetName mirrors buildx/bake's unexported validateTargetName.
func validateTargetName(name string) error {
	if !validTargetNameRe.MatchString(name) {
		return fmt.Errorf("only [a-zA-Z0-9_-]+ characters are allowed: %q", name)
	}
	return nil
}

// envLookupAllowed mirrors buildx/bake's unexported envLookupAllowed.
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

// isSubset mirrors buildx/bake's unexported isSubset check for multi-platform
// linked targets.
func isSubset(sub, super []string) bool {
	for _, s := range sub {
		if !slices.Contains(super, s) {
			return false
		}
	}
	return true
}
