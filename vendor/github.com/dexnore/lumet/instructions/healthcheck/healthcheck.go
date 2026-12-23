// Package healthcheck provides test and option types for the HEALTHCHECK instruction.
package healthcheck

import "time"

// Test specifies the command or NONE value for HEALTHCHECK.
type Test struct {
	Args []string
}

// Cmd creates an exec-form healthcheck test (CMD ["..."]).
func Cmd(args ...string) Test {
	return Test{Args: append([]string{"CMD"}, args...)}
}

// Shell creates a shell-form healthcheck test (CMD-SHELL ...).
func Shell(cmd string) Test {
	return Test{Args: []string{"CMD-SHELL", cmd}}
}

// None disables any healthcheck inherited from the base image (HEALTHCHECK NONE).
func None() Test {
	return Test{Args: []string{"NONE"}}
}

// Options configures a HEALTHCHECK instruction.
type Options struct {
	Test          Test
	Interval      time.Duration
	Timeout       time.Duration
	StartPeriod   time.Duration
	StartInterval time.Duration
	Retries       int
}
