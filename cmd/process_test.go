package cmd

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestParseVarsFlags(t *testing.T) {
	tests := []struct {
		name      string
		flags     []string
		stdinData string
		expected  map[string]string
	}{
		{
			name:      "empty flags",
			flags:     []string{},
			stdinData: "",
			expected:  map[string]string{},
		},
		{
			name:      "single variable",
			flags:     []string{"filename=/path/to/file.txt"},
			stdinData: "",
			expected:  map[string]string{"filename": "/path/to/file.txt"},
		},
		{
			name:      "multiple variables",
			flags:     []string{"key1=value1", "key2=value2"},
			stdinData: "",
			expected:  map[string]string{"key1": "value1", "key2": "value2"},
		},
		{
			name:      "STDIN variable",
			flags:     []string{"data=STDIN"},
			stdinData: "hello world",
			expected:  map[string]string{"data": "hello world"},
		},
		{
			name:      "mixed STDIN and regular variables",
			flags:     []string{"filename=/path/to/file.txt", "content=STDIN"},
			stdinData: "stdin content here",
			expected:  map[string]string{"filename": "/path/to/file.txt", "content": "stdin content here"},
		},
		{
			name:      "value with equals sign",
			flags:     []string{"query=SELECT * FROM users WHERE id=1"},
			stdinData: "",
			expected:  map[string]string{"query": "SELECT * FROM users WHERE id=1"},
		},
		{
			name:      "invalid format without equals",
			flags:     []string{"invalid"},
			stdinData: "",
			expected:  map[string]string{},
		},
		{
			name:      "empty value",
			flags:     []string{"empty="},
			stdinData: "",
			expected:  map[string]string{"empty": ""},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := parseVarsFlags(tt.flags, tt.stdinData)

			if len(result) != len(tt.expected) {
				t.Errorf("parseVarsFlags() returned %d items, want %d", len(result), len(tt.expected))
			}

			for key, expectedValue := range tt.expected {
				if actualValue, ok := result[key]; !ok {
					t.Errorf("parseVarsFlags() missing key %q", key)
				} else if actualValue != expectedValue {
					t.Errorf("parseVarsFlags()[%q] = %q, want %q", key, actualValue, expectedValue)
				}
			}
		})
	}
}

func TestResolveProcessRuntimeDir(t *testing.T) {
	if got := resolveProcessRuntimeDir(""); got != "" {
		t.Fatalf("empty runtime dir = %q, want empty", got)
	}

	tmpDir := t.TempDir()
	oldWd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(oldWd)
	if err := os.Chdir(tmpDir); err != nil {
		t.Fatal(err)
	}

	got := resolveProcessRuntimeDir(".comanda")
	want, err := filepath.Abs(".comanda")
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("relative runtime dir = %q, want %q", got, want)
	}
}

// TestProcessCLIHelper runs the real Cobra entry point in a child process, so
// the regression observes its actual exit status instead of only a Go error.
func TestProcessCLIHelper(t *testing.T) {
	if os.Getenv("COMANDA_TEST_PROCESS_CLI") != "1" {
		return
	}
	for i, arg := range os.Args {
		if arg == "--" {
			os.Args = append(os.Args[:1], os.Args[i+1:]...)
			Execute()
			return
		}
	}
	t.Fatal("missing CLI arguments")
}

func TestProcessCLI(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake Claude executable uses a POSIX shell")
	}
	for _, tc := range []struct {
		name, input, model, skipErrors string
		stdin                          string
		holdPipe, wantFailure          bool
		wantOutput                     string
	}{
		{name: "file inputs ignore open stdin", input: "good.txt", model: "NA", holdPipe: true, wantOutput: "file content"},
		{name: "explicit stdin input", input: "STDIN", model: "NA", stdin: "piped content", wantOutput: "piped content"},
		{name: "model failure reaches exit status", input: "[bad.txt, other-bad.txt]", model: "claude-code-sonnet", wantFailure: true},
		{name: "individual batch does not swallow partial failure", input: "[good.txt, bad.txt]", model: "claude-code-sonnet", wantFailure: true},
		{name: "individual batch can skip an explicit failure", input: "[good.txt, bad.txt]", model: "claude-code-sonnet", skipErrors: "true", wantOutput: "model result"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			write := func(name, data string, mode os.FileMode) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(dir, name), []byte(data), mode); err != nil {
					t.Fatal(err)
				}
			}
			write("config.yaml", "providers:\n  claude-code:\n    api_key: LOCAL\n", 0600)
			write("claude", "#!/bin/sh\ncase \"$(/bin/cat)\" in\n *FAIL_MODEL*) echo 'simulated model error' >&2; exit 1;;\n *) echo 'model result';;\nesac\n", 0700)
			write("good.txt", "file content", 0600)
			write("bad.txt", "FAIL_MODEL", 0600)
			write("other-bad.txt", "FAIL_MODEL", 0600)
			output := filepath.Join(dir, "out.txt")
			skip := tc.skipErrors
			if skip == "" {
				skip = "false"
			}
			write("workflow.yaml", "first:\n  input: "+tc.input+"\n  model: "+tc.model+"\n  action: Summarize\n  skip_errors: "+skip+"\n  output: '"+output+"'\n", 0600)
			binary, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			c := exec.CommandContext(ctx, binary, "-test.run=^TestProcessCLIHelper$", "--", "process", "workflow.yaml")
			c.Dir = dir
			c.Env = append(os.Environ(), "COMANDA_TEST_PROCESS_CLI=1", "COMANDA_ENV="+filepath.Join(dir, "config.yaml"), "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"))
			c.Stdin = strings.NewReader(tc.stdin)
			if tc.holdPipe {
				r, w, err := os.Pipe()
				if err != nil {
					t.Fatal(err)
				}
				defer r.Close()
				defer w.Close() // Intentionally no bytes and no EOF while the child runs.
				c.Stdin = r
			}
			logs, err := c.CombinedOutput()
			if ctx.Err() != nil {
				t.Fatalf("process did not exit: %s", logs)
			}
			if tc.wantFailure {
				var exitErr *exec.ExitError
				if !errors.As(err, &exitErr) || exitErr.ExitCode() != 1 || !strings.Contains(string(logs), "simulated model error") {
					t.Fatalf("expected exit code 1 from failing model; got %v:\n%s", err, logs)
				}
				if _, err := os.Stat(output); !os.IsNotExist(err) {
					t.Fatalf("failed step should not write output: stat error = %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("process failed: %v\n%s", err, logs)
			}
			data, err := os.ReadFile(output)
			if err != nil || strings.TrimSpace(string(data)) != tc.wantOutput {
				t.Fatalf("output = %q, error = %v; want %q\n%s", data, err, tc.wantOutput, logs)
			}
		})
	}
}
