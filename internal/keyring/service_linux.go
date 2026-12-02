package keyring

import (
	"context"
	"os"
	"os/exec"
	"time"
)

// serviceEnv is the environment the agent needs to find its socket.
var serviceEnv = []string{"HOME", "TMPDIR", "BROKER_HOME", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_RUNTIME_DIR"}

// serviceTimeout bounds how long the service manager may take to start
// the agent before the caller starts it itself.
const serviceTimeout = 3 * time.Second

// startService runs cmd as a transient service of the user's service
// manager, and reports whether it did. A command with an environment of
// its own (a test's) is not handed over.
func startService(cmd *exec.Cmd) bool {
	run, err := exec.LookPath("systemd-run")
	if err != nil || cmd.Env != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), serviceTimeout)
	defer cancel()
	return exec.CommandContext(ctx, run, serviceArgs(cmd.Args)...).Run() == nil
}

// serviceArgs is what systemd-run is given to run argv.
func serviceArgs(argv []string) []string {
	args := []string{"--user", "--quiet", "--collect"}
	for _, k := range serviceEnv {
		if v, ok := os.LookupEnv(k); ok {
			args = append(args, "--setenv="+k+"="+v)
		}
	}
	return append(append(args, "--"), argv...)
}
