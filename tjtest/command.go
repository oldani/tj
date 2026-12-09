package tjtest

import (
	"strings"
	"testing"
)

type CommandResult struct {
	Args   []string
	Code   int
	Stdout string
	Stderr string
	t      *testing.T
}

func (t *T) Command(args ...string) *CommandResult {
	t.Helper()
	return t.CommandWithInput("", args...)
}

func (t *T) CommandWithInput(stdin string, args ...string) *CommandResult {
	t.Helper()
	var out, errOut strings.Builder
	code := t.app.RunCommand(t.Context(), args, strings.NewReader(stdin), &out, &errOut)
	return &CommandResult{Args: args, Code: code, Stdout: out.String(), Stderr: errOut.String(), t: t.T}
}

func (r *CommandResult) fail(format string, args ...any) {
	r.t.Helper()
	r.t.Fatalf("%s: "+format+"\nexit %d\nstdout:\n%s\nstderr:\n%s", append(append([]any{strings.Join(r.Args, " ")}, args...), r.Code, r.Stdout, r.Stderr)...)
}

func (r *CommandResult) AssertSuccessful() *CommandResult {
	r.t.Helper()
	return r.AssertExitCode(0)
}

func (r *CommandResult) AssertFailed() *CommandResult {
	r.t.Helper()
	if r.Code == 0 {
		r.fail("succeeded, want a failure")
	}
	return r
}

func (r *CommandResult) AssertExitCode(code int) *CommandResult {
	r.t.Helper()
	if r.Code != code {
		r.fail("exit %d, want %d", r.Code, code)
	}
	return r
}

func (r *CommandResult) AssertOutputContains(substr string) *CommandResult {
	r.t.Helper()
	if !strings.Contains(r.Stdout, substr) {
		r.fail("stdout does not contain %q", substr)
	}
	return r
}

func (r *CommandResult) AssertOutputMissing(substr string) *CommandResult {
	r.t.Helper()
	if strings.Contains(r.Stdout, substr) {
		r.fail("stdout contains %q", substr)
	}
	return r
}

func (r *CommandResult) AssertErrorOutputContains(substr string) *CommandResult {
	r.t.Helper()
	if !strings.Contains(r.Stderr, substr) {
		r.fail("stderr does not contain %q", substr)
	}
	return r
}

func (r *CommandResult) AssertErrorOutputMissing(substr string) *CommandResult {
	r.t.Helper()
	if strings.Contains(r.Stderr, substr) {
		r.fail("stderr contains %q", substr)
	}
	return r
}

func (r *CommandResult) AssertNoOutput() *CommandResult {
	r.t.Helper()
	if r.Stdout != "" || r.Stderr != "" {
		r.fail("wrote output, want none")
	}
	return r
}
