// Package backend builds the isolation primitive a run executes in. This is the seed of the `bwrap` AgentRuntime
// backend (ADR-0079, ADR-0080): commands run in a namespace, with read-only OS binds, an ephemeral HOME, no network
// and a scrubbed environment. There is no unsandboxed backend.
package backend

import (
	"context"
	"os/exec"
)

// Mount is an extra bind into the sandbox.
type Mount struct {
	Src      string
	Dest     string
	ReadOnly bool
}

// BwrapSandbox confines a process to the given mounts and a control socket.
type BwrapSandbox struct {
	// Mounts are extra binds beyond the read-only OS binds.
	Mounts []Mount
	// Socket is the control socket (model proxy + tool surface), mounted read-write at /run/control.sock.
	Socket string
	// Env is the complete environment inside the sandbox; nothing else is inherited.
	Env map[string]string
	// ShareNet keeps the host network namespace (a profile whose network the local runtime cannot enforce, ADR-0151);
	// the default is no network.
	ShareNet bool
}

// Command builds the bwrap invocation that runs argv.
func (s BwrapSandbox) Command(argv ...string) *exec.Cmd {
	return s.CommandContext(context.Background(), argv...)
}

// CommandContext builds the bwrap invocation and binds it to ctx, so a cancelled context kills the sandbox (and, with
// --die-with-parent, its children).
func (s BwrapSandbox) CommandContext(ctx context.Context, argv ...string) *exec.Cmd {
	args := []string{
		"--ro-bind", "/usr", "/usr",
		"--ro-bind", "/bin", "/bin",
		"--ro-bind", "/lib", "/lib",
		"--ro-bind", "/lib64", "/lib64",
		"--ro-bind", "/etc/ssl", "/etc/ssl",
		"--proc", "/proc",
		"--dev", "/dev",
		"--tmpfs", "/tmp",
		"--dir", "/run",
		"--dir", "/home",
	}
	for _, mount := range s.Mounts {
		flag := "--bind"
		if mount.ReadOnly {
			flag = "--ro-bind"
		}
		args = append(args, flag, mount.Src, mount.Dest)
	}
	if s.Socket != "" {
		args = append(args, "--bind", s.Socket, "/run/control.sock")
	}
	args = append(args, "--unshare-pid")
	if !s.ShareNet {
		args = append(args, "--unshare-net")
	} else {
		// DNS needs the host's resolver configuration.
		args = append(args, "--ro-bind-try", "/etc/resolv.conf", "/etc/resolv.conf", "--ro-bind-try", "/etc/hosts", "/etc/hosts")
	}
	args = append(args, "--die-with-parent", "--")
	// bwrap 0.4.0 has no --clearenv, so clear the inherited environment with `env -i` inside the sandbox and set only
	// what the run needs.
	envArgs := []string{"/usr/bin/env", "-i"}
	for key, value := range s.Env {
		envArgs = append(envArgs, key+"="+value)
	}
	envArgs = append(envArgs, argv...)
	args = append(args, envArgs...)
	return exec.CommandContext(ctx, "bwrap", args...)
}
