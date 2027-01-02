# Spec 067: Harness

A harness step is a workflow step that runs a coding agent, such as Claude Code or Codex, with options
that the author writes. In YAML, it is a step with `action: harness.run`.

## Scope

This spec defines:

- the keys of a `harness.run` step, and the block `harness`, which holds their defaults for a DAG
- which agents a step can run, and the block `harnesses`, which adds more and gives an agent a login of
  its own
- how the agent gets its prompt, its options, its skills and its MCP servers
- the keys that Dagu keeps for agents, so that no person has to sign them in
- what happens when an agent fails, and when another one takes over
- what the step returns, and what its log shows while the agent works

Other specs define these neighbouring topics:

| Topic | Spec |
| --- | --- |
| `agent.run`, which controls the tools of the agent and returns the same things for every agent | [Spec 091](091-agent-node.md) |
| `chat.completion`, which calls a model with no agent program | [Spec 059](059-chat-completion.md) |
| Model connections, and the keys `connection`, `model` and `effort` | [Spec 093](093-model-connections.md) |
| The entries of `mcp_servers`, and the MCP gateway | [Spec 095](095-mcp-servers.md) |
| The files and the format of a skill | [Spec 096](096-skills.md) |
| Steps that chat with a person, ask a question or continue a conversation | [Spec 114](114-agent-conversations.md) |
| Sandboxes | [Spec 117](117-sandbox.md) |
| Named outputs of a step | [Spec 012](012-step-outputs.md) |
| The failed check that an agent gets to see when its step repeats | [Spec 075](075-repeat-policy.md#failed-check-output) |
| The progress that an A2A client sees while an ACP agent works | [Spec 111](111-a2a-agents.md#tool-progress-stream_progress) |

This spec does not define what an agent does with its options. Each agent documents its own.

## Goal

A coding agent is a program for a person at a terminal. A harness step runs it as part of a workflow:
the agent gets a task, works without a person, and its answer goes to the next steps.

```yaml
working_dir: ./repo
steps:
  - id: review
    action: harness.run
    with:
      provider: claude
      prompt: Review the last commit. List each defect that you find.
      args: ["--permission-mode", "plan"]
    output: REVIEW
```

The step runs Claude Code in the folder `repo`. The answer becomes the variable `REVIEW`.

A harness step gives the author every option of the agent. In return, the author must know the agent:
its options, its permissions and its sign-in. The step `agent.run` makes the opposite choice, and
hides these differences.

## Terms

- **DAG**: a workflow, written in a YAML file.
- **Base config**: a file with settings that all DAGs share.
- **Agent CLI**: a coding agent that runs as a command-line program.
- **Built-in CLI**: an agent CLI that Dagu knows by name, such as `claude`.
- **ACP agent**: an agent that speaks the Agent Client Protocol. A program talks to it through the
  protocol, not through command-line options.
- **Provider**: the agent that a step names in the key `provider`.
- **Registered agent**: a name for a built-in CLI and one login of it, such as `claude-work`.
- **Agent key**: a key that the vendor of an agent CLI issues for use without a person.
- **Attempt**: one run of an agent for a step. A step makes one attempt, and one more for each entry
  of `fallback` that it needs.
- **Session**: a conversation that an ACP agent keeps, and can continue later.
- **MCP server**: a program that offers tools to an agent through the Model Context Protocol.
- **MCP gateway**: the part of Dagu that stands between the agent and the MCP servers of a step.
- **Worker** and **coordinator**: a worker is a Dagu process that runs steps on another host. The
  coordinator is the Dagu process that sends runs to the workers.

## The action

The step has `action: harness.run`. Its `with` takes these keys:

| Key | Type | Meaning |
| --- | --- | --- |
| `provider` | string | The agent to run. Required, here or in the [defaults](#defaults-for-a-dag). See [Choosing a provider](#choosing-a-provider). |
| `prompt` | string | The task. The step has either `prompt` or `prompt_files`. |
| `prompt_files` | list | Files whose text is the task. See [Prompt files](#prompt-files). |
| `stdin` | string | More text for the agent, such as a patch. See [Prompt and stdin](#prompt-and-stdin). |
| `args` | list | Command-line arguments for the agent CLI. See [Arguments](#arguments). |
| `connection` | string | The model connection of a built-in CLI. Without one, the CLI uses its [agent key](#agent-keys) or its own sign-in. See [Spec 093](093-model-connections.md#keys). |
| `model`, `effort` | string | The model, and how hard it thinks. See [Model and effort](#model-and-effort). |
| `skills` | list | Skills that the agent can read. See [Skills](#skills). |
| `mcp_servers` | list | MCP servers whose tools the agent can use. See [MCP servers](#mcp-servers). |
| `fallback` | list | Other providers to try after a failed attempt. See [Fallback](#fallback). |
| `acp_permission` | string | How Dagu answers when an ACP agent asks for permission. See [Permissions](#permissions). |
| `session`, `session_config` | string, list | The session that an ACP agent continues, and its settings. See [Session continuation](#session-continuation). |
| `managed` | boolean | Whether `opencode` runs on a server that Dagu manages. See [Managed OpenCode](#managed-opencode). |
| `chat`, `ask_user` | boolean | Let a person talk with the agent, or answer its questions, as in [Spec 114](114-agent-conversations.md#chat-steps). `claude` and `grok` take them, and `antigravity` and `kimi` on a model connection. |
| `conversation` | string | The name of a conversation that several steps share, as in [Spec 114](114-agent-conversations.md#conversations-across-steps). `claude` and `grok` take it, and `antigravity` and `kimi` on a model connection. |

Any other key is an option for the agent CLI, in a [deprecated form](#options-as-keys-deprecated).

### Defaults for a DAG

The block `harness`, in a DAG or in the base config, gives defaults to every harness step:

```yaml
working_dir: ./repo
harness:
  provider: claude
  model: sonnet
  fallback:
    - provider: codex

steps:
  - id: review
    action: harness.run
    with:
      prompt: Review the last commit.
  - id: fix
    action: harness.run
    with:
      model: opus
      prompt: Fix the failing test.
```

Both steps run `claude`, and fall back to `codex`. The step `fix` uses another model.

- `provider` is required in the block.
- A key of the step replaces the same key of the block. This holds for `args` and `fallback` too: Dagu
  never joins two lists.
- The other keys still apply when a step names another provider. A step with `provider: codex` in this
  DAG would get `model: sonnet`. A [registered agent](#registered-agents) is different: from a block for
  another provider, it takes only `fallback`.
- `skills`, `mcp_servers`, `session_config`, `chat`, `ask_user` and `conversation` belong to one step.
  They are not valid in the block.
- An ACP agent does not take `session` from the block. A remote one takes only `provider`,
  `acp_permission` and `fallback`.

An `agent.run` step without `provider` runs the agent of this block too, and takes some of its keys
([Spec 091](091-agent-node.md#default-agent)). The block does not change a step that has another action.

## Providers

### Choosing a provider

`provider` names one of these agents:

- a built-in CLI: `aider`, `amp`, `antigravity`, `claude`, `cline`, `codex`, `copilot`, `cursor`, `deepseek`,
  `droid`, `gemini`, `goose`, `grok`, `kilo`, `kimi`, `kiro`, `omp`, `opencode`, `pi` or `qwen`
- an entry of `harnesses`, a block of the DAG or of the base config that adds
  [registered agents](#registered-agents), [other CLIs](#adding-a-cli) and
  [ACP agents](#adding-an-acp-agent)

An entry of `harnesses` that has the name of a built-in CLI replaces it. An entry of the DAG replaces the
whole entry of the base config with the same name, and `null` removes it. An unknown name is a validation
error. When the name looks like a typing mistake, the error suggests the right one.

The name can be a reference, such as `${params.AGENT}`. Dagu then makes the checks that depend on the
provider when the step starts, not at validation.

Dagu does not install the agent. The program must be on the host that runs the step. When it needs a login,
it must be signed in there, or have an [agent key](#agent-keys). `dagu validate` cannot check this. Dagu
looks for the program when its attempt starts, and a missing one fails only that attempt.

### Registered agents

An entry of `harnesses` with the key `cli` registers an agent. Two agents of the same CLI can use two
accounts:

```yaml
working_dir: ./repo
harnesses:
  claude-work:
    cli: claude
    config_dir: ~/.claude-work
  claude-api:
    cli: claude
    connection: anthropic-main
    model: claude-sonnet-4-6

harness:
  provider: claude-work

steps:
  - id: fix
    action: harness.run
    with:
      prompt: Fix the failing test.
  - id: review
    action: agent.run
    with:
      provider: claude-api
      prompt: Review the last release.
```

The step `fix` uses the login in the folder `~/.claude-work`. The step `review` uses the model connection
`anthropic-main`.

| Key of the entry | Meaning |
| --- | --- |
| `cli` | Required. The [built-in CLI](#choosing-a-provider) of the agent. |
| `connection` | The model connection that is the login of the agent, for a CLI that [can use one](093-model-connections.md#clis). |
| `config_dir` | The [folder of the login](#the-folder-of-a-login) on the host, for `claude`, `codex` and `grok`. |
| `model`, `effort` | The [model and the effort](#model-and-effort) of a step that does not set them. |

Each value is literal: a reference such as `${NAME}` is a validation error. So is any other key, since
Dagu knows how to run the CLI.

**The name of the entry.** It is the name of the CLI, or starts with this name and a hyphen, such as
`claude-work`. It has up to 63 lowercase letters, digits and hyphens. So the name alone tells the CLI, as
in `dagu sandbox sign-in claude-work` ([Spec 117](117-sandbox.md#sign-in-for-a-namespace)). Another name is
a validation error.

An entry with the name of the CLI itself, such as `claude`, sets the model, the effort or the login of the
agent `claude`. `antigravity`, `cursor`, `kiro` and `omp` take no other name, because Dagu
cannot keep a second login of them apart from the one that they have. `cursor` and `kiro` read a key
from a variable, but can use that login before the key. `antigravity` always keeps its sign-in in the home
directory.

#### The login of an agent

An agent uses the first login that it has, in [the order of every attempt](#which-login-an-attempt-uses). But
**an agent never uses the login of another agent**, and the login that a CLI finds by itself belongs to the
agent with the name of the CLI. When an agent such as `claude-work` has no login of its own, its attempt
fails before the CLI starts:

```text
harness: claude-work has no login of its own: set config_dir or connection in its entry of harnesses, or give the step its API key in ANTHROPIC_API_KEY
```

The log of the step has this reason too, also when a [fallback](#fallback) runs next, as after any failed
attempt. `llm.connection` of the DAG is not the login of a registered agent.

A variable of a login that only the host or an image sets does not count, and an agent such as `claude-work`
does not get it. Neither does an agent with a `config_dir`, on the host. Two more rules follow from the login:

- An agent such as `claude-work` cannot run in a [container](#containers), because Dagu does not control the
  login there. This is a validation error, or an error of the attempt when `provider` is a reference. Use
  the name of the CLI, which runs on the login that the container has.
- An agent such as `opencode-work` never runs as a [managed session](#managed-opencode), because the
  server of these sessions uses the login of the host.

A [`provider` that is a reference](#choosing-a-provider) can select a registered agent. When the agent runs
on the `connection` of its entry, another step of the DAG must use this connection too, because Dagu has to
know the connections of a run before it starts.

#### The folder of a login

`config_dir` is the folder that the CLI finds in `CLAUDE_CONFIG_DIR`, `CODEX_HOME` or `GROK_HOME`. Sign the CLI
in there once, on each host that runs the step, as the user that runs Dagu:

```sh
CLAUDE_CONFIG_DIR=~/.claude-work claude auth login
CODEX_HOME=~/.codex-work codex login
GROK_HOME=~/.grok-work grok login
```

- `~` at the start is the home directory of the user that runs Dagu.
- A relative folder starts at the working directory of the step, like one in the variables.
- When the step sets the variable itself, its folder replaces `config_dir`.
- With `harness.run`, the CLI also loads its settings from the folder. With `agent.run`, only the login
  counts ([Spec 093](093-model-connections.md#the-own-sign-in-with-agentrun)).

### Adding a CLI

An entry of `harnesses` tells Dagu how to start a CLI that it does not know:

```yaml
working_dir: ./repo
harnesses:
  my_agent:
    binary: my-agent
    prefix_args: [run]
    prompt_mode: flag
    prompt_flag: --task
    option_flags:
      model: --llm

steps:
  - id: review
    action: harness.run
    with:
      provider: my_agent
      model: small
      prompt: Review the last commit.
      args: ["--turns", "3"]
```

The step runs this command, with the prompt as one argument:

```text
my-agent run --task "Review the last commit." --llm small --turns 3
```

| Key of the entry | Default | Meaning |
| --- | --- | --- |
| `binary` | required | The program: a name on the `PATH`, or a path. A relative path starts at the working directory of the step. |
| `prefix_args` | none | Arguments that come before everything else. |
| `prompt_mode` | `arg` | How the CLI gets the prompt: as an argument (`arg`), as the value of an option (`flag`), or on its standard input (`stdin`). |
| `prompt_flag` | none | The option that holds the prompt. Required with `prompt_mode: flag`, and an error with any other mode. |
| `prompt_position` | `before_flags` | Whether the prompt comes before the options (`before_flags`) or after them (`after_flags`). |
| `option_flags` | none | The option of the CLI for a key of the step, such as `--llm` for `model`. |
| `flag_style` | `gnu_long` | The form of a key that `option_flags` does not name: `--key` (`gnu_long`) or `-key` (`single_dash`). |
| `protocol` | `cli` | `cli` for an agent CLI, or `acp` for an [ACP agent](#adding-an-acp-agent). |

An unknown key is a validation error. These settings belong in the entry: a step with `binary` in its
`with` is a validation error too.

### Adding an ACP agent

An entry with `protocol: acp` adds an agent that Dagu talks to through the Agent Client Protocol. The
agent runs on the host of the step, or on another host.

**A local agent** is a program that Dagu starts, often an adapter for another agent. Install it and
sign it in before the workflow runs, since nobody can sign in during the run:

```yaml
working_dir: ./repo
harnesses:
  coding-agent:
    protocol: acp
    binary: codex-acp

steps:
  - id: review
    action: harness.run
    with:
      provider: coding-agent
      prompt: Review the project without changing files.
    output: REVIEW
```

The entry can also have `prefix_args`, `option_flags` and `flag_style`. They and the `args` of a step
apply to the program that Dagu starts. The three `prompt_*` keys are errors, because the prompt goes
through the protocol.

**A remote agent** is one that already runs on another host. Dagu connects to it, and neither starts nor
ends it:

```yaml
harnesses:
  remote-agent:
    protocol: acp
    transport: websocket
    url: wss://agent.example.com/acp
    cwd: /srv/project
    headers:
      Authorization: Bearer ${ACP_TOKEN}

steps:
  - id: review
    action: harness.run
    timeout_sec: 600
    with:
      provider: remote-agent
      prompt: Review the project without changing files.
    output: REVIEW
```

| Key of the entry | Meaning |
| --- | --- |
| `transport` | `websocket`, or `http` for the HTTP transport of ACP. The default, `stdio`, means a local agent. |
| `url` | Required. A `ws://` or `wss://` URL for `websocket`, and an `http://` or `https://` URL for `http`. |
| `cwd` | Required. The folder in which the agent works: an absolute path on the host of the agent. Dagu does not create it. |
| `headers` | Headers for the connection, such as `Authorization`. |
| `ca_file` | A file with more certificate authorities to trust. A relative path starts at the working directory of the step. |
| `bearer_subprotocol` | `true` for a WebSocket server that expects the bearer token as a subprotocol too. The token cannot hold `/` or `=` then. |

`url`, `cwd`, `headers` and `ca_file` can hold value references. The other rules of a remote agent are:

- It takes no command-line options, so an attempt with `args`, `model` or `effort` fails. The keys of
  the entry that start a program, such as `binary`, are errors too.
- Dagu follows no redirect.
- When headers go to another host over `ws://` or `http://`, the log of the step has a warning.
- Dagu limits the time to connect, but not the time that the agent works. Set `timeout_sec` for that.
- A lost connection fails the attempt. Dagu does not connect again, because the agent can have done part
  of the work.

### Managed OpenCode

Dagu can run the provider `opencode` in two ways. As a CLI, it runs once and ends, like the other
providers. As a managed session, it runs on an OpenCode server that Dagu keeps on the host. A person can
then follow the session in the web UI, and answer the permission requests and questions of the agent.

`managed` chooses between the two:

| `managed` | Behavior |
| --- | --- |
| Not set | A managed session when it is possible, or else the CLI. Stderr then says why. |
| `true` | A managed session. The step fails when it is not possible. |
| `false` | The CLI. |

A managed session is possible only in a Dagu server or a worker. It is not possible for a step that runs in
a container or a sandbox, or that has one of these:

- `args`, `connection` or `skills`
- an [identity](116-workload-identity.md)
- an option that only the CLI takes, such as `effort` or `acp_permission`, also when it comes from the
  `harness` block of the DAG

## Prompt

### Prompt and stdin

`prompt` is the task. `stdin` is more text that the agent needs for it. Both can hold value references,
such as `${steps.<id>.outputs.<name>}` ([Spec 003](003-value-resolution.md)):

```yaml
working_dir: ./repo
steps:
  - id: diff
    run: git diff main
    stdout:
      outputs: patch

  - id: review
    depends: [diff]
    action: harness.run
    with:
      provider: codex
      prompt: Review this patch.
      stdin: ${steps.diff.outputs.patch}
```

How the agent gets `stdin` depends on the provider:

- A CLI that reads its standard input beside the prompt gets the text there.
- Any other built-in CLI, an entry with `prompt_mode: stdin` and an ACP agent get the text after the
  prompt and a blank line.

`antigravity` accepts up to 190,000 bytes of prompt and `stdin` together. A longer text fails the attempt, since
the CLI would cut it.

### Prompt files

`prompt_files` takes the task from files, so that several DAGs can share a text:

```yaml
working_dir: ./repo
steps:
  - id: implement
    action: harness.run
    with:
      provider: claude
      prompt_files:
        - prompts/common.md
        - prompts/implement.md
```

Dagu reads the files when the step starts, and joins them in order with a blank line between them. The
text can hold value references, like `prompt`. Dagu runs no command that the text holds.

**Paths.** Each path is relative to the folder of the DAG file, not to the working directory of the
agent. An absolute path, a path with `..`, a pattern such as `*.md` and a value reference are validation
errors. A symbolic link cannot lead out of the folder.

**Content.** The step fails before an agent starts when a file is missing, is blank or is not UTF-8 text,
or when all files together are over 4 MiB.

**References to other steps.** Dagu does not read the files when it loads the DAG, so a reference in a
file does not make the step wait. Name the other step in `depends`. Without that, the step fails.

**On a worker.** The step must list the files under `dependencies`
([Spec 035](035-file-dependencies.md)), so that the worker gets them. The paths there start at the
`working_dir` of the DAG. So the DAG file must be inside that folder, or the DAG must have no
`working_dir`.

## Arguments

`args` holds command-line arguments for the agent CLI. The CLI gets each string as one argument, as
written. Dagu replaces value references in it, but does not split it, convert it or check it:

```yaml
working_dir: ./repo
steps:
  - id: summarize
    action: harness.run
    with:
      provider: claude
      model: sonnet
      prompt: Summarize the open issues.
      args: ["--max-turns", "5"]
```

Every item must be a string, so a number needs quotes. The arguments come after the options that Dagu
passes for other keys, such as `model`. For `deepseek`, they come before most of these options.

Some built-in CLIs get an option from Dagu by default, so that they run without a terminal. For example,
`codex` also runs outside a Git repository. `args` cannot turn such an option off.

A remote ACP agent has no command line, so it takes no `args`.

### Model and effort

A built-in CLI gets `model` as `--model` and `effort` as `--effort`. The CLI decides which values it
accepts. With `connection`, Dagu sets both in the way that the CLI needs, and checks the effort level
([Spec 093](093-model-connections.md#clis)).

An entry of `harnesses` needs an option in `option_flags` for each of the two keys. Beside `args`, a key
without one is an error:

```text
harness: the harnesses entry "my_agent" maps no flag for model; add model to its option_flags, or pass the option in args
```

### Options as keys (deprecated)

Without `args`, a key that this spec does not define becomes an option of the CLI. This form is
deprecated, and a future major release removes it. Use `args`.

| Key and value | Option |
| --- | --- |
| `max_turns: 5` | `--max-turns 5` |
| `verbose: true` | `--verbose` |
| `verbose: false`, or an empty string | None |
| `add_dir: [docs, specs]` | `--add-dir docs --add-dir specs` |

For an entry of `harnesses`, `_` stays as it is, and `option_flags` can name another option for a key. A
key that the provider has no use for, such as `session` with a CLI, becomes an option too.

`dagu validate` warns about each such key, and names the argument to use:

```text
Step "review": with.max_turns is deprecated. Pass "--max-turns" in args.
```

An option that `opencode` takes in a managed session, such as `agent`, gets no warning. `args` cannot
replace it there.

A step, an entry of `fallback` or the block `harness` cannot mix the two forms. Beside `args`, such a key
is a validation error:

```text
field 'with.<key>': beside args, pass each option of the CLI in args
```

## Where the agent runs

The agent runs on the host of the step, with the environment and the resource limits of the step. Set
`sandbox` on the step or on the DAG to run an agent CLI in an isolated environment on that host
([Spec 117](117-sandbox.md#agents)). `kimi` asks for no approval, also on the host: it runs every tool that its
own configuration does not deny.

### Working directory

The agent works in the working directory of the step. Set `working_dir` on the step, on the DAG or in the
base config, so that the agent works in the right project.

`dagu validate` warns about a harness step without it, since the agent would work in a folder that Dagu
chooses. In a container, the warning is about `working_dir` in the `container` block, because the
`working_dir` of the step names a folder of the host. A warning does not fail the validation, and the
editor shows it too. Dagu does not check that the folder exists.

### Containers

With `container` on the step, Dagu starts a new container from the image, and runs the agent CLI as its
program. The image must hold the CLI. With `container` on the DAG, the CLI runs in the container of the
DAG.

```yaml
steps:
  - id: review
    action: harness.run
    container:
      image: registry.example.com/agents:latest
      working_dir: /repo
      volumes: ["./repo:/repo"]
    with:
      provider: codex
      prompt: Review the last commit.
```

These rules fail the step when it starts. `dagu validate` does not check all of them:

- A step cannot set `container.name` together with an image. To use a container that already runs, set
  `container.exec`.
- `skills`, `mcp_servers`, `managed: true`, a local ACP agent and a registered agent
  [with a name of its own](#the-login-of-an-agent) do not work in a container.
- A remote ACP agent ignores the `container` of the DAG, and fails with one on the step.

## Which login an attempt uses

An attempt on a built-in CLI uses the first of these logins that it has:

1. its [model connection](093-model-connections.md#which-connection-a-cli-step-uses): the `connection` of the step, or
   else of its [registered agent](#registered-agents)
2. a login that the workflow sets in a variable, for example in `env` of the step or the DAG, in a dotenv file or as a
   secret
3. the [agent key](#agent-keys) that Dagu keeps for the agent
4. on the host, the login in [`config_dir`](#the-folder-of-a-login). In a sandbox, the
   [namespace sign-in](117-sandbox.md#sign-in-for-a-namespace) with the name of the agent.
5. only for an agent with the name of its CLI, what the CLI finds by itself: a variable of the Dagu process or the
   image, or a stored login

No agent has both 3 and 4, because the CLIs that take an agent key have no `config_dir` and no namespace sign-in.

These variables count as a login of the workflow, unless they are empty:

| CLI | Variables |
| --- | --- |
| `claude`, `codex`, `grok` | Those of [Spec 117](117-sandbox.md#which-access-a-cli-uses). `HOME` counts only there. With `agent.run`, only the variables of the folder count, since the step runs on a [sign-in](093-model-connections.md#the-own-sign-in-with-agentrun) and never on a key. |
| `amp` | `AMP_API_KEY` |
| `copilot` | `COPILOT_GITHUB_TOKEN`. Also `COPILOT_PROVIDER_BASE_URL` and `COPILOT_PROVIDERS_CONFIG`, which choose another model provider. |
| `droid` | `FACTORY_API_KEY` |

- For an agent such as `grok-work`, only `GROK_HOME` and `GROK_AUTH_PATH` count, because `grok` prefers its stored login
  to a key or a token. So a key alone could run the agent on the login of `grok`.
- `GH_TOKEN` and `GITHUB_TOKEN` do not count for `copilot`, because steps often set them for the tools of the agent.
  The agent `copilot` can still find a login in them by itself, when Dagu keeps no key for it.
- A variable that the CLI reads only with one of these does not count alone. For `copilot`, it is
  `COPILOT_PROVIDER_API_KEY` or `COPILOT_PROVIDER_BEARER_TOKEN`, the key of the other model provider. `claude` and
  `codex` have such variables too, for example `ANTHROPIC_FOUNDRY_API_KEY` and `OPENAI_IDENTITY_TOKEN_FILE`. An
  agent such as `copilot-work` never uses one that only the host or an image sets. The general credentials of a
  cloud, such as `AWS_ACCESS_KEY_ID`, stay, because the tools of the agent can need them.
- With `agent.run`, a variable that holds a secret of the run does not count, because
  [the agent never gets it](103-step-secrets.md#values-at-the-agent-step).

## Agent keys

Most agent CLIs need a login at their vendor. A person can sign the CLI in, but only on one host at a time, and
must do it again when the login ends. Some vendors also issue a key for use without a person. Dagu can keep one
such key for each agent of a namespace. Every step of the namespace that runs the agent then uses it, on the host,
in a sandbox and on a worker.

```text
$ dagu agent set-key copilot
Key, not shown:
Set the key of agent copilot in namespace default. Its CLI gets the key in COPILOT_GITHUB_TOKEN.
```

The step needs no other setting:

```yaml
steps:
  - id: review
    action: harness.run
    with:
      provider: copilot
      prompt: Review the last commit.
```

### Agents that take a key

| CLI | Variable of the key | Key to create |
| --- | --- | --- |
| `amp` | `AMP_API_KEY` | An access token, from the [settings](https://ampcode.com/settings/security#access-token) of the Amp account. |
| `copilot` | `COPILOT_GITHUB_TOKEN` | A [fine-grained personal access token](https://github.com/settings/personal-access-tokens/new) of GitHub with the account permission "Copilot Requests". Dagu refuses a classic token (`ghp_`), because the CLI ignores it. |
| `droid` | `FACTORY_API_KEY` | An API key, from the [settings](https://app.factory.ai/settings/api-keys) of the Factory account. |

Dagu takes a key only for a CLI that uses the variable even when a login is stored on the host, and that does not go
on with the stored login when the vendor refuses the key. With any other CLI, a step could run on another account and
nobody would notice. For this reason, `cursor` and `kiro` take none: `kiro` prefers its stored login, and the
documents of `cursor` do not say what comes first. A step can still set the variable of such a CLI itself.

A [registered agent](#registered-agents) of one of these CLIs takes a key of its own, which no other agent gets:

```sh
dagu agent set-key copilot-work
```

A key belongs to a namespace, not to a DAG. So the entry of the agent must be in the base config of the namespace.
`set-key` refuses a name that only a DAG file defines. A [custom harness](#adding-a-cli) takes no key, even when it has
the name of a built-in CLI.

### How the CLI gets its key

The key is the third in [the order of logins](#which-login-an-attempt-uses).

- The key replaces a variable of the same name that the Dagu process has. For `copilot`, Dagu also removes the two
  variables of the model provider.
- When GitHub refuses a key, `copilot` goes on with its stored login, or with that of `gh`. So Dagu starts the CLI with
  `--auth-token-env COPILOT_GITHUB_TOKEN --no-auto-login`, and a step with an expired key fails. An agent such as
  `copilot-work` always gets these options, also when the step sets its key. The agent `copilot` gets them only with
  the key that Dagu keeps.
- The key does not change the files of the CLI. With `harness.run`, a file of the user that chooses another model
  provider, such as `~/.copilot/providers.json`, still applies.
- When Dagu has a key for the agent but cannot read it, the attempt fails. It does not run on another login.

### Where a key does not work

- With `agent.run`, only an agent of `amp` uses its key. One of `copilot` or `droid` needs a
  [model connection](093-model-connections.md#which-connection-a-cli-step-uses) there, and validation says so.
- `ai.require_connections: true` refuses a step that would use a key ([Spec 093](093-model-connections.md#policy)).
- A step in a [container](#containers) gets no key.
- A [workflow test](101-workflow-tests.md) and a run of the embedded engine read no key.

### Who can read a key

Dagu stores a key [encrypted](107-connections.md#encryption-key). No command, page or API answer shows it, and Dagu
masks it in the logs and outputs of the step. Only the process of the CLI gets it, not a step beside it. On a worker,
[Spec 107](107-connections.md#keys-of-agents-on-a-worker) applies.

**The agent can read the key**, and can send it to any address that it reaches. So everyone who can write and run
DAGs in the namespace can use the account. Give a step that works on text that you do not trust a
[model connection](093-model-connections.md) instead, whose key no agent gets.

### Setting and removing a key

`dagu agent` calls a Dagu server, as [`dagu connection`](107-connections.md#cli) does. `dagu agents` is the same
command.

| Command | Use |
| --- | --- |
| `list` | Lists the agents that take a key, the CLI and the variable of each, and when its key was set. |
| `set-key NAME` | Sets the key of an agent, or replaces it. It asks for the key without showing it, or reads the first line of the standard input with `--key-stdin`. No option takes the key as its value. |
| `remove-key NAME` | Removes the key. It asks first, unless `--yes` is set. Without a terminal, it needs `--yes`. |

The REST API has the same operations. `namespace` selects the namespace:

| Route | Use |
| --- | --- |
| `GET /agents` | Lists the agents that take a key. |
| `PUT /agents/{name}/key` | Sets or replaces the key. 400 for an agent that takes no key or is not in the base config, and for a key that cannot be right. |
| `DELETE /agents/{name}/key` | Removes the key. 404 when the agent has none. |

- To see the list, a person needs the role `viewer` or higher in the namespace. To set or remove a key, `manager` or
  higher.
- The audit log records each set and each remove, without the key.
- Dagu does not try the key when it is set. A wrong key fails the next step, with the error of the CLI.
- A removed key stays valid at its vendor until a person revokes it there. So does a key that Dagu removes with its
  namespace.
- Keys work whether or not [connections are turned off](107-connections.md#turning-connections-off).

## ACP agents

These keys apply only to an ACP agent. A CLI has its own options for the same things.

### Permissions

An ACP agent asks before it uses some of its tools. No person is there to answer, so `acp_permission`
answers for the whole step:

| Value | Answer |
| --- | --- |
| `deny` (default) | Dagu refuses the request, and the attempt fails. |
| `allow` | Dagu allows the request once. When the agent offers no such choice, Dagu refuses, and the attempt fails. |

This key is not a sandbox. An agent can use a tool without asking, and then Dagu does not know about it.

A CLI never gets `acp_permission`, so the block `harness` can set it for a DAG that uses both kinds of
agent.

### Session continuation

Each attempt starts a new session, unless `session` names an earlier one. The agent then knows what was
said before. When a step declares the output `session_id`, it publishes the ID of its session there
([Spec 012](012-step-outputs.md)):

```yaml
working_dir: ./repo
harnesses:
  coding-agent:
    protocol: acp
    binary: codex-acp

steps:
  - id: plan
    action: harness.run
    with:
      provider: coding-agent
      prompt: Plan how to split the parser into two packages.
    outputs:
      - name: session_id

  - id: build
    depends: [plan]
    action: harness.run
    with:
      provider: coding-agent
      acp_permission: allow
      session: ${steps.plan.outputs.session_id}
      prompt: Do the first part of the plan.
```

- An empty `session` starts a new session.
- When the agent cannot continue the session, the step fails. Dagu never starts a new session instead.
- The stdout of the step holds only the new answer, not the earlier conversation.
- A failed attempt publishes no `session_id`. A step that cannot publish the ID fails, although the agent
  finished its work.

At the end of an attempt, Dagu asks the agent to close the session, which frees what the agent holds for
it. A closed session can still be continued. When this fails, the log has a warning, and the result of
the step stays the same.

### Chat and conversation

An ACP agent in `harnesses` can hold a chat (`chat: true`) or a named `conversation` of its root DAG-run, in
`harness.run` and `agent.run` ([Spec 114](114-agent-conversations.md#acp-agents)). Dagu keeps the session for you, so
`session`, `fallback`, `ask_user` and `output_schema` are validation errors in such a step.

```yaml
steps:
  - id: plan
    action: harness.run
    with: { provider: coding-agent, prompt: Propose a plan., chat: true, conversation: main }
  - id: implement
    action: harness.run
    depends: [plan]
    with: { provider: coding-agent, prompt: Implement the plan., conversation: main }
```

- The first turn starts a session. Each later turn, in a new process (a new connection for a remote agent),
  loads it, so the agent must advertise `loadSession`. Dagu checks this before the first prompt.
- The turns continue with the same provider, endpoint or command, working directory and host. A rotated
  credential does not matter.
- Dagu stores the session and a mark of the prompt, not its text, before it sends it, and records the prompt
  when the turn ends. It never sends one again by itself that the agent may have seen. In a chat, a person's
  message continues the session. Another step fails, and a person can retry it.
- The conversation runs on the host of the server, not on a worker, and not in a sandbox.

### Session configuration

`session_config` sets options of the session before the agent gets the prompt. The agent decides which
options exist, such as its model:

```yaml
working_dir: ./repo
harnesses:
  coding-agent:
    protocol: acp
    binary: codex-acp

steps:
  - id: review
    action: harness.run
    with:
      provider: coding-agent
      prompt: Review the last commit.
      session_config:
        - model: large
        - thought_level: high
```

It is a list, because the order matters: the value of one option can change which others exist. Each value
is a string that the agent offers for the option. An option or a value that the agent does not offer fails
the step before the agent gets the prompt. The error names the option.

### Stopping an ACP agent

When a step is stopped or reaches its `timeout_sec`, Dagu asks the agent to end its work. After a stop or a
timeout, the agent has the time of `max_clean_up_time_sec` for that. Then Dagu ends a local agent, and closes the
connection to a remote one. A remote agent must honor the request itself, or it can go on working.

## Skills

A skill is a folder with instructions that an agent reads when it needs them. `skills` lists the skills
of the step. An item comes from one of two places:

```yaml
working_dir: ./repo
steps:
  - id: review
    action: harness.run
    with:
      provider: claude
      prompt: Review the last commit.
      skills:
        - review-rules
        - source: example/agent-skills@v1.2.0
          name: security-check
```

- **A name** is a skill of the skills directory of Dagu ([Spec 096](096-skills.md)).
- **`source` and `name`** are a skill from GitHub. `source` is `owner/repo`, and can end with `@` and a
  tag or a full commit SHA. Without one, Dagu takes the default branch of the repository. A branch name
  after `@` does not work.

A skill name can occur only once in a step. In one DAG, a name must always have the same source, because
steps can share a working directory. `dagu validate` checks both rules, and refuses a skill of the skills
directory that does not exist, has a wrong format or is over a limit
([Spec 090](090-agent-tools.md#skill-errors)).

A handler that takes its skills from the base config can clear them with `skills: []`.

### Which providers can use skills

- A skill of the skills directory works with every provider, except a remote ACP agent and `opencode`
  with `managed: true`.
- A skill from GitHub works with a built-in CLI, except `aider`, `deepseek` and `omp`.
- `codex`, `cursor`, `grok` and `omp` have an option that moves the agent to another folder. A step with
  skills cannot use it for that, because the agent would not find the skills. Short options in `args`, such
  as `-C`, are errors for these four, since Dagu cannot tell what they mean.

### How the agent gets the skills

Dagu copies each skill into the working directory before each attempt, to the folder where the agent looks
for skills, such as `.claude/skills/<name>`. Files that can be executed stay so. The prompt ends with a
line that names the skills and their files, so that an agent without its own support for skills can read
them. In a sandbox, the copies are in a separate folder of the attempt.

The copies stay after the step. When the folder of a skill already exists:

| Existing folder | What Dagu does |
| --- | --- |
| It has the same content. | Uses it. |
| Dagu made it, and nobody changed it. | Replaces it with the new content. |
| Anything else | Leaves it as it is. The step fails. |

A skill that Dagu cannot provide fails the step. The run records the name, the description and the hash of
each skill of the skills directory.

**On a worker**, the skills of the skills directory come from the coordinator.

**Skills from GitHub** need access to GitHub and to the npm registry. The one exception is a full commit
SHA whose unchanged copy is already there. Dagu adds Node.js to the DAG for the installation, unless the
DAG has its own `nodejs/node` in `tools`.

Of the variables of the step, the installer gets only the ones for the host, a proxy, certificates and npm,
such as `HTTPS_PROXY` and `NPM_CONFIG_*`. When the workflow sets one of them, the installer gets that
value. It gets no other variable or secret.

### Skills from a parameter

`skills` can be a reference to a JSON array, so that a caller chooses the skills of a shared DAG:

```yaml
working_dir: ./repo
params:
  - SKILLS: '[{"source": "example/agent-skills@v1.2.0", "name": "security-check"}]'
steps:
  - id: review
    action: harness.run
    with:
      provider: claude
      prompt: Review the last commit.
      skills: ${params.SKILLS}
```

The array can hold only skills from GitHub, as objects with `source` and `name`. An empty array means no
skills. Dagu checks the value when the step starts.

Whoever sets the parameter chooses instructions that the agent follows. Use this only with callers that
you trust.

## MCP servers

`mcp_servers` gives the agent the tools of MCP servers, through the MCP gateway.
[Spec 095](095-mcp-servers.md#the-key-mcp_servers) defines the entries and the rules for tools that change something.

It works with `claude` and `grok`, with `antigravity` and `kimi` on a [model connection](093-model-connections.md),
and with a local ACP agent. Any other provider, also in `fallback`, is a validation error, and so are `antigravity`
and `kimi` without a connection. These rules apply to `antigravity`, `claude`, `grok` and `kimi`:

- It sees no other MCP server, such as one of the user's own setup. `antigravity` still sees those of the
  project, and `grok` on its own sign-in those of its own setup. `mcp_servers` approves none of their tools, but a
  [sandbox](117-sandbox.md#permissions-with-harnessrun) approves every tool. One with the name of the gateway does not
  replace it.
- It can call each tool that the gateway offers without asking.
- The step cannot pass options that set its MCP servers or its tool permissions, such as `--mcp-config` or
  `--allowedTools` of `claude`, or `--agent` of `antigravity`, `grok` and `kimi`. Nor can it pass short options in
  `args`, since Dagu cannot tell what they mean. Both are validation errors, also for a step with `ask_user`.
- The step can pass the option that approves every tool, `--dangerously-skip-permissions` of `antigravity` and
  `claude`, or `--always-approve` of `grok`. With `antigravity`, it also approves the tools of the project's MCP
  servers, and with `grok` those of its own setup. `grok` also takes `--allow` and `--deny`, which a step needs to let
  the agent run some commands. A `--deny` can take away a tool of the gateway. The gateway still refuses a tool that
  `unattended` does not name.
- `grok` runs as its default agent, since Dagu gives it the gateway in an agent file. An agent that the settings of
  the user name does not apply to such a step. The variable `GROK_AGENT` in the `env` of the step or of the DAG
  is a validation error.

**When the agent does not reach the gateway.** An agent that ends normally, but never connected to the
gateway, worked without its tools. Such a step fails with `gateway_unavailable`.
[Spec 095](095-mcp-servers.md#errors) lists the other errors.

### MCP servers for a local ACP agent

- The agent must support MCP servers over HTTP. Otherwise the step fails with `gateway_unavailable`.
- Dagu allows each request to use a tool of the gateway, whatever `acp_permission` says. This works only
  with an agent that tells Dagu which MCP server a tool belongs to, as the adapter for Claude Code does.
  With another agent, `acp_permission` decides.
- The agent keeps the MCP servers of its own setup.
- An agent that connects only when it calls a tool fails the step when it calls none.
- In a continued session, a server that the step no longer names should be gone. The agent decides that,
  and Dagu cannot enforce it.
- On a worker, the step fails with `gateway_unavailable`.

## Fallback

`fallback` lists other providers to try, in order, when an attempt fails:

```yaml
working_dir: ./repo
steps:
  - id: fix
    action: harness.run
    with:
      provider: claude
      model: sonnet
      prompt: Fix the failing test.
      fallback:
        - provider: codex
          args: ["--sandbox", "workspace-write"]
        - provider: gemini
```

Every attempt gets the prompt, `stdin`, `skills` and `mcp_servers` of the step. An entry takes nothing else
from the step or from the block `harness`, so `codex` runs without `model: sonnet` here. A
[registered agent](#registered-agents) in an entry has the model and the effort of its own. An entry can have
its own `args`, `connection`, `model`, `effort` and `managed`, and the keys of an ACP agent. It cannot have
`skills`, `mcp_servers`, `chat`, `ask_user`, `conversation` or a `fallback` of its own.

**When the next entry runs.** It runs after any failed attempt, also when the program is missing. The step
succeeds with the first attempt that succeeds, and returns only the output of that attempt. When every
attempt fails, the step fails like the last one. Before each new attempt, the step writes a line to stderr:

```text
harness: attempt <n>/<total> with <name> failed; trying fallback <n+1>/<total> with <name>
```

**When no other entry runs.**

- The step was stopped or reached its `timeout_sec`.
- Dagu could not provide a [skill](#skills).
- The agent did its work, but its answer does not match [`output_schema`](#typed-reply), or Dagu could not
  publish its `session_id`. Another agent would do the same work twice.
- Dagu could not start the [MCP gateway](#mcp-servers), or the agent never connected to it. The agent can
  already have done part of the work.
- An ACP agent could not [continue its session](#session-continuation) or set
  [an option of it](#session-configuration). A conversation never moves to another agent.

A new attempt starts the task again. It does not undo what the failed attempt did, such as files that it
changed.

## Result

The answer of the agent is the stdout of the step. A later step reads it as it reads the stdout of any
step, for example through `output`.

- For a CLI, it is what the CLI writes to its stdout.
- For an ACP agent, it is the text of the answer, without its thoughts and tool calls. An attempt
  succeeds only when the agent ends its answer normally. For example, a refusal fails it.

### Exit codes

| Cause of the failure | Exit code |
| --- | --- |
| The CLI failed. | The exit code of the CLI |
| The step reached its `timeout_sec`. | 124 |
| The step was stopped. | 128 plus the number of the signal: 143 for a normal stop, 137 for a forced one |
| An ACP agent failed. | 1, or the exit code of a local agent that ended by itself |
| Dagu could not start the agent, for example because the program is missing. | 1 |

### Typed reply

With `output_schema`, the step asks the agent for JSON that matches a schema. Each property is then an
output of the step:

```yaml
working_dir: ./repo
steps:
  - id: triage
    action: harness.run
    with:
      provider: claude
      prompt: Read report.txt. How severe is the problem?
    output_schema:
      type: object
      properties:
        severity: { type: string, enum: [low, high] }
        summary: { type: string }
      required: [severity, summary]

  - id: page
    depends: [triage]
    preconditions:
      - condition: ${steps.triage.outputs.severity}
        expected: high
    env:
      - SUMMARY: ${steps.triage.outputs.summary}
    run: ./page.sh "$SUMMARY"
```

Dagu adds the schema to the end of the prompt, and checks the answer:

- When the answer is one JSON value that matches, the stdout holds that JSON alone. The answer can be in a
  code block, or follow a `<think>` block.
- When it does not match, Dagu asks the same agent once to correct it, and writes the reason to stderr. The
  agent gets its answer, the reason and the schema, but not the task or the MCP servers. So it does not do
  the work again.
- When the correction does not match either, the step fails. Its stdout holds the first answer.

An answer over 64 KiB gets no correction. One over 1 MiB must match the schema as the agent wrote it, with
nothing around the JSON.

**A CLI that prints its own JSON.** Some options make a CLI print JSON of its own, such as
`--output-format json`. Dagu then changes neither the prompt nor the answer, and the output of the CLI must
match the schema as it is.

### Live progress

While `antigravity`, `claude`, `grok` or `kimi` works, the stderr of the step shows what the agent says and does:

```text
I look at the tests first.
[Bash] npm test
[Bash] failed: Exit code 1 3 tests failed
Model request failed (429 rate_limit): retry 1 of 10 in 2.4s
[Edit] src/parser.ts
[github/create_issue] {"title":"Flaky parser test"}
```

- A message of the agent is there as written. It appears when something follows it, or when the agent ends,
  since the last message can be the answer.
- A tool call is one line: the name of the tool, and what the call does. The tool of an MCP server has the
  name `server/tool`. A long line is cut.
- With `claude`, a failed call has a second line with the reason, and the lines of a subagent are indented.
  `kimi` tells neither, and can report several calls together, once the first of them ends.
- With `antigravity`, a failed call has the second line too. The start of a subagent is one line with its task,
  and the CLI tells nothing else about it.
- With `grok`, a failed call has the second line too. What a subagent does is left out.
- Secrets are masked, as in every log.

The stdout of the step holds only the final answer, and arrives when the agent ends. With `antigravity`, it holds
every message of the agent, as the CLI prints them without the progress. When `claude` ends without an answer,
for example at its limit of turns, the stdout holds the reason. With `antigravity` and `kimi`, it is then empty.
The answer of `grok` is each of its messages, with an empty line between them. When it ends without an answer, the
stdout holds the messages before, and the stderr the reason.
When `antigravity` ends in the middle of its answer, the step fails.
The web UI shows the stderr of a running step while its stdout is empty, so a person sees the progress
and then the answer.

**Turning it off.** A pattern of `fail_on.output` also matches the progress. To match only the answer of
`claude` or `grok`, pass `args: ["--output-format", "text"]`. Any output format that the step chooses turns the
progress off. With `claude` and `grok`, so does a short option in `args`, such as `-c`, since Dagu cannot tell what
it means.

With `text`, `kimi` prints each message of the agent, with a bullet and indented lines, and not only the
answer. So match its answer in a later step. For the same reason, Dagu takes the answer from the events of
`kimi` in a container too, unless the step chooses an output format.

**Answers of `grok` after work in the background.** The end of a command or a subagent that `grok` left running in
the background can wake the agent, which then answers again. `grok` does not tell where this answer starts when the
agent calls no tool before it. So it follows the one before it with nothing between them. With
`args: ["--output-format", "text"]`, the step has the empty line.

The progress of `grok` needs Grok Build 1.0.97 or later. An older version fails, since it does not know the format
`stream-json`.

For another provider, and for an agent in a container, the stderr holds what the CLI writes there. An
`agent.run` step has its own rules ([Spec 091](091-agent-node.md#live-progress)).

### Model output in shell commands

An agent can repeat text from anything that it read, such as an issue or a web page. When a later step puts
that text into a shell command, the shell can run a part of it as code. Dagu does not escape inserted values
([Spec 003](003-value-resolution.md#string-insertion)).

So `dagu validate` warns when a command contains the output of a `harness.run`, `agent.run` or
`chat.completion` step. Pass the value through `env` instead, as the step `page` of the
[example above](#typed-reply) does.

This is safe in a POSIX shell on the host of the step. In a container with a shell, write
`"$(printenv SUMMARY)"` in place of `"$SUMMARY"`, because Dagu itself puts the value of `$SUMMARY` into the
command there.

These values give no warning, because they cannot hold free text:

- a field that `output_schema` declares with `enum`, or as a boolean, an integer or a number
- the exit code of a step, and the path of its log
