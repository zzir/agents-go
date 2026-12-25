# Sandbox agents

Expose shell commands and file operations through `sandbox.Sandbox`.
Choose Docker or an E2B-compatible service for isolation. The local backend
runs commands directly on the host and is for trusted code only.

```
agents.Agent ── CodeTool  ──► sandbox.Sandbox (interface)
             ── FileTools ──►   ├── sandbox.LocalSandbox      (dev only, no isolation)
                                ├── sandbox/docker.Sandbox    (ephemeral / persistent containers,
                                │                              local daemon, or remote over SSH/TCP)
                                └── sandbox/e2b.Sandbox       (E2B API: E2B's cloud, self-hosted,
                                                               or a compatible service)
```

All three backends ship in the [SDK module](../tutorial/quickstart.md#create-a-project).
Use `sandbox/docker` for a Docker daemon or `sandbox/e2b` for an E2B-compatible service.

## Persistent shells

Each command starts in a fresh shell by default. Enable named shells
to keep a working directory, exported variables or a virtual environment
across calls. Use persistent Docker or E2B with terminal support.

```go
var shells io.Closer
tool := sandbox.CodeTool(sb, sandbox.CodeToolConfig{
	Sessions:       true,
	RegisterCloser: func(c io.Closer) { shells = c },
})
defer shells.Close()
agent.Tools = append(agent.Tools, tool)
```

The model can now pass a `session_id` to reuse a shell. The pool belongs
to the tool. Close it when the tool is retired, before closing the sandbox.
See [spec §2.7k](../reference/spec.md#27k-persistent-shells).

## Background commands

A build or a test suite that takes minutes should not hold the turn. With
`Background` set, the model may pass `background: true` (an argument that
exists only then): the call returns at once with whatever the host answers — a
handle to follow — and the host runs the `Command` it was handed when it likes:

```go
sandbox.CodeTool(sb, sandbox.CodeToolConfig{
	SpillDir: ".agents/exec", // required: the command's output lands here
	Background: func(ctx context.Context, tc *agents.ToolContext, cmd *sandbox.Command) (agents.ToolResult, error) {
		go func() {
			res, err := cmd.Run(context.Background(), sb) // blocks until the command ends
			_, _ = res, err                              // hand it to the model in a later turn
		}()
		return agents.TextResult("started; you will be told when it ends"), nil
	},
})
```

`Command.Run` redirects stdout and stderr to files under `SpillDir` inside the
sandbox — nothing streams through the host, and `tail -f` on the file is the
live view — and returns a result shaped like a foreground call's, with a
verdict line first (exit code or timeout, duration, bytes per stream, the
files). A non-zero exit and a timeout are results, not errors.
`BackgroundMaxTimeout` (60 minutes) caps the run; `timeout_seconds: 0` means
that cap. The pairing with `agents/tasks` — a task kind whose launcher calls
`Run` and whose ending wakes the parent — is
[examples/exec_background](../../examples/exec_background/main.go); the rules
are [spec §2.7w](../reference/spec.md#27w-background-commands).

## Quickstart

```go
import (
	"github.com/zzir/agents-go/sandbox"
	docker "github.com/zzir/agents-go/sandbox/docker"
)

sb, err := docker.New(docker.Options{Image: "python:3.12-slim", Persistent: true})
if err != nil { … }
defer sb.Close()

// CodeTool runs shell commands; FileTools gives the model native read_file,
// write_file and list_files — no shell needed; ApplyPatchTool adds apply_patch.
tools := []*agents.Tool{sandbox.CodeTool(sb, sandbox.CodeToolConfig{})}
tools = append(tools, sandbox.FileTools(sb, sandbox.FileToolConfig{})...)
tools = append(tools, sandbox.ApplyPatchTool(sb))

agent := &agents.Agent{
	Name:         "data analyst",
	Instructions: agents.StaticInstructions("Write and run Python code to answer the question. Iterate until the output is correct."),
	Tools:        tools,
}
```

`CodeTool` returns the exit code and both output streams. The model can
correct malformed arguments, nonzero exits and timeouts. Infrastructure
failures, such as an unreachable daemon, abort the run.

`FileTools` provides `read_file`, `write_file` and `list_files`.
`read_file` returns numbered lines with a header showing the range,
total and next offset. Set `offset` and `limit` to zero for the first
page. A single line larger than the page budget is truncated. The
[file size limit](#filetools-configuration) applies before paging.

The optional string arguments (`workdir`, `session_id`) accept the zero-value sentinels `null`, `0` and `false` as "unused"; any other non-string scalar is refused as correctable text ([spec §2.7l](../reference/spec.md#27l-sandbox-tool-argument-decoding)).

## CodeTool configuration

`CodeTool` exposes one tool that runs a shell command (`bash -c <cmd>`) in the sandbox; the model picks the command, an optional `timeout_seconds` (capped at 10 minutes) and an optional `workdir`. Output past `MaxOutputBytes` reaches the model as its head and its real tail around a marker counting the bytes the command wrote ([spec §2.7v](../reference/spec.md#27v-exec-output-past-the-cap)).

```go
sandbox.CodeToolConfig{
	Name:           "run_python",       // default "exec_command"
	Description:    "Execute shell commands in a Python sandbox.",
	Timeout:        30 * time.Second,   // default per execution (sandbox.DefaultTimeout)
	MaxOutputBytes: 8192,               // per-stream truncation toward the model
	SpillDir:       ".agents/exec",     // save a truncated stream here, under the working directory
	SpillRetention: 7 * 24 * time.Hour, // prune older files on the next spill; negative keeps them
}
```

With `SpillDir` set, a truncated stream's marker names the saved output,
for example `…[N of Y bytes elided — full output: .agents/exec/<time>-<random>-<call id>.stdout]`.
Pass that path to `read_file` or `grep` instead of rerunning the command.
Only truncated foreground streams write files. The directory gets a
`.gitignore` so git never sees them. Output past the 1 MiB capture cap is
saved with a line marking the bytes that were not captured, and the marker
says so. A spill that fails is logged on the `sandbox.exec` span and the result
comes back as it would have without one. The workbench sets `.agents/exec`
on every workspace sandbox.

## Backends

### Local (development only)

```go
sb := &sandbox.LocalSandbox{WorkDir: "/path/to/workspace"}
```

Commands run with the host user's permissions, including access to that
user's files. The child inherits `PATH`, `HOME` and `TMPDIR`, plus variables
in the request. On Unix, a timeout targets the command's process group.

Commands and file operations share `WorkDir`. Left empty, the sandbox works in one temp directory made on first use and removed by `Close` ([decisions §5.113](../explanation/decisions.md#5113-the-local-sandbox-always-has-a-working-directory)).

### Docker

```go
sb, err := docker.New(docker.Options{
	Image:   "python:3.12-slim",          // pulled on first use when absent
	Network: "",                          // "" = no network; else the docker network name
	Limits:  sandbox.Limits{MemoryBytes: 256 << 20, CPUs: 0.5, PIDs: 128},
	Env:     map[string]string{"TZ": "UTC"}, // set on the container itself
})
```

By default each command runs as the entrypoint of a fresh container with
a read-only root filesystem, all capabilities dropped, `no-new-privileges`
and a per-command timeout. Docker mounts a writable volume at `/workspace`
and tmpfs at `/tmp`. The daemon caps the `json-file` log at 10m.

Set `Options.Limits` to bound memory, CPU and processes. A zero `PIDs`
selects 128. The workbench also [limits memory and CPU by default](../explanation/decisions.md#538-docker-workspaces-have-default-cpu-and-memory-limits).
An empty `User` keeps the image's user and an empty `Network` disables
networking ([spec §2.7o](../reference/spec.md#27o-a-docker-sandbox-runs-as-the-images-user-and-joins-no-network)).

With `Persistent: true` a single container is reused across commands with a writable root filesystem; `VolumeName` mounts a named volume at `/workspace` (durable on any daemon), `TmpfsSize` resizes `/tmp` (default 64m), and `KeepOnClose` stops the container instead of removing it so a later Sandbox with the same `ContainerName` and configuration adopts it (an older configuration of ours is replaced; a foreign holder is a hard error). `Detach` releases the connection and leaves a persistent container exactly as it is, for a later Sandbox that adopted it meanwhile ([spec §2.7p](../reference/spec.md#27p-stop-keeps-the-filesystem-and-promises-nothing-else)). A timed-out exec has its process tree killed best-effort via an `AGENTS_SANDBOX_EXEC` environment marker — the container's PID/memory limits are the backstop for a process that scrubs its environment.

Docker's `Env` applies to commands, persistent shells and terminals.
`ExecRequest.Env` overrides it for one call. Changing `Options.Env` replaces
a persistent container. Use `VolumeName` or `HostDir` for files that must
survive replacement ([spec §2.7n](../reference/spec.md#27n-a-sandboxs-environment-is-part-of-its-container-identity)).

### Remote daemon over SSH

```go
sb, err := docker.New(docker.Options{
	Image: "python:3.12-slim",
	Host:  "ssh://sandbox@dev-box",                    // ssh://user@host[:port][/socket]
	SSH:   docker.SSHAuth{KeyFile: "~/.ssh/id_ed25519"}, // or Password / UseAgent
})
```

`Host: "ssh://…"` reaches a remote daemon's unix socket through SSH, in pure Go: every docker API request opens a `direct-streamlocal` channel on one shared SSH connection — no `ssh` binary locally, no docker CLI on the remote. The remote needs sshd with streamlocal forwarding allowed (the OpenSSH default) and the SSH user able to reach `/var/run/docker.sock` (typically the `docker` group). A severed SSH connection is re-established on the next request. The containers, images and volumes all live on the remote host; everything else about the backend is unchanged — except `HostDir`, which `New` rejects with any non-local `Host`: a bind source resolves on the daemon's filesystem while the file tools run here, so remote daemons use `VolumeName`.

Authentication methods are tried in order — SSH agent (`UseAgent`), an unencrypted private key file (`KeyFile`), then `Password`. Host keys are verified against `~/.ssh/known_hosts` by default; `InsecureIgnoreHostKey` disables this (dev/test only), and `KnownHostsFile` customizes it.

### E2B-compatible services

`sandbox/e2b` works with services that speak the E2B API, including E2B's
own cloud, a self-hosted one, or a compatible service such as Alibaba Cloud's
Function Compute cloud sandbox. It needs an `APIKey`, a `TemplateID` that
already exists on the service, and — for anything but E2B's own cloud — the
`APIURL` that addresses it. `Domain` is optional: a `domain` the service's
create response carries is adopted over it, and it is the fallback for a
service that returns none. A service that authenticates with its own header
(a bearer token, say) sets `Headers`, sent with every request on both planes —
the control plane and the sandbox's daemon — under the client's own credential
headers ([spec §2.7u](../reference/spec.md#27u-an-e2b-compatible-service-is-addressed-by-its-responses)).
The remote sandbox is created lazily on
first use, exactly as the docker container is; `OnSandboxID` is how a caller
remembers which one, so a restart resumes it rather than provisioning a second
([decisions §5.34](../explanation/decisions.md#534-one-backend-for-e2b-compatible-services)). Any template works, including
a stock one: the working directory is created on the sandbox rather than
expected of the image ([spec §2.7q](../reference/spec.md#27q-a-sandbox-makes-its-working-directory)).

`Address` returns the sandbox id and the domain its ports are public under
(`<port>-<id>.<domain>`), reading only — `ErrNoSandbox` when there is none to
address ([decisions §5.70](../explanation/decisions.md#570-e2b-ports-expose-direct-addresses)).

## FileTools configuration

```go
sandbox.FileToolConfig{
	MaxOutputBytes: 8192, // one page of read_file; list_files output is truncated here
}
```

Each file operation is bounded by `sandbox.DefaultTimeout`. File operations require a **persistent working directory**; the one configuration without one, ephemeral Docker without `HostDir`, returns `sandbox.ErrNoWorkDir`.

**Path resolution follows shell semantics, the same view `exec_command` has**: a relative path resolves under the working directory, an absolute path is used as-is, so the paths the model learns from `pwd`/`ls` reach the same file either way. Docker bind-mount mode is the one exception — file operations run on the host side of the mount, confined to `HostDir`, and a path outside it fails with `sandbox.ErrOutsideWorkDir` ([spec §2.7t](../reference/spec.md#27t-sandbox-file-tools-share-execs-path-view), which also fixes what every backend answers for a missing path, a directory read and the order of `list_files`).

`ReadFile` returns `sandbox.ErrReadLimitExceeded` for files larger than
`MaxReadFileBytes` (default 8 MiB). [`apply_patch`](tools.md#file-editing)
can still delete them. File tool errors show the operation, the path the
model supplied and the error kind.

## Writing a backend

Implement [`sandbox.Sandbox`](https://pkg.go.dev/github.com/zzir/agents-go/sandbox#Sandbox) to add your own backend (Firecracker, Kubernetes, remote runners, …). Its one exec method, `ExecStream`, writes output to the caller's writers as it arrives and leaves the result's `Stdout`/`Stderr` empty; `sandbox.Exec(ctx, sb, req)` is the buffered form every backend gets for free ([decisions §5.112](../explanation/decisions.md#5112-sandboxes-expose-one-command-interface)). Optional interfaces the tools and the workbench discover by type assertion: `TerminalOpener` (an interactive PTY shell — what powers the web terminal; the context bounds establishment only, the `Terminal` lives until `Close`), `Lifecycle`, `Detacher` and `Exporter`. The docker backend hosts terminals only in `Persistent` mode and force-kills the shell's process tree on `Close`, e2b always does, and the local backend never does — handing out a host shell is a deliberately bigger grant than running commands. `OpenTerminal` returns an error wrapping `ErrTerminalUnsupported` when the current configuration cannot host one.

Three things a backend must get right:

- `CreateExclusive` is **atomic**: it creates parents, fails with `fs.ErrExist` if the path exists, and leaves no partial file on failure — `apply_patch`'s Add/Move rely on it to reject a clobber race-free.
- `Rename` creates the destination's parents; `apply_patch` parks a file too large to snapshot with it.
- A backend that assembles `sh -c` command lines passes every interpolated value — path, argument, environment entry — through `sandbox.ShellQuote`, the helper the Docker backend uses, so the escaping has one definition.

Run `sandbox/sandboxtest` against it; the suite detects the optional capabilities, so a backend implementing none still passes the core.

See [examples/sandbox](../../examples/sandbox/main.go) and [sandbox/docker/example](../../sandbox/docker/example/main.go) for runnable programs.
