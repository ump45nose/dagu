// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package harness

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/dagucloud/dagu/v3/internal/agentcli"
	"github.com/dagucloud/dagu/v3/internal/cmn/fileutil"
	cmnvalue "github.com/dagucloud/dagu/v3/internal/cmn/value"
	"github.com/dagucloud/dagu/v3/internal/ir"
	"github.com/dagucloud/dagu/v3/internal/runtime"
	"github.com/dagucloud/dagu/v3/internal/runtime/sandboxstep"
)

// stepEnv returns the variables that the workflow sets for a CLI: none of the
// Dagu process.
func stepEnv(ctx context.Context) []string {
	return runtime.GetEnv(ctx).Scope.Except(cmnvalue.EnvSourceOS, cmnvalue.EnvSourceTools).ToSlice()
}

// agentKey returns the key that Dagu keeps for the agent of cfg, an attempt
// without a model connection, and masks it in the logs of the step (Spec 067,
// "Agent keys"). It returns "" when Dagu keeps none, when the CLI takes none,
// and when the step gives the CLI a login. It fails when the agent can have a
// key that it does not get, since the CLI would run on another login.
func (e *harnessExecutor) agentKey(ctx context.Context, cfg providerConfig, env []string) (string, error) {
	keys, agent := runtime.GetDAGContext(ctx).AgentKeys, cfg.provider()
	if keys == nil || agent.CLI == nil || agent.CLI.AgentKey == nil {
		return "", nil
	}
	if e.step.AgentRun != nil {
		// A secret of the run does not reach the CLI (Spec 103).
		env = withoutSecretValues(env, runSecrets(ctx), io.Discard)
	}
	if agentcli.GivesLogin(env, agent.HostVars()) {
		return "", nil
	}
	key, err := keys.AgentKey(ctx, agent.Name, agent.CLI.Name)
	if err != nil {
		return "", fmt.Errorf("%s: read the key of agent %s: %w", e.errorPrefix(), agent.Name, err)
	}
	if key != "" && e.maskSecrets != nil {
		e.maskSecrets(key)
	}
	return key, nil
}

// loginArgs returns the options by which the CLI of an attempt without a model
// connection takes no login but the one that login gives it: for a key that Dagu
// keeps, and for an agent with a name other than that of its CLI.
func (at *cliAttempt) loginArgs() []string {
	agent := at.cfg.provider()
	if agent.CLI == nil || agent.CLI.AgentKey == nil || at.key == "" && !agent.Named() {
		return nil
	}
	return agent.CLI.AgentKey.Args
}

// loginPlace is where the CLI of an attempt without a model connection runs,
// as far as it decides the login of the agent.
type loginPlace struct {
	// vars names the variables by which a step gives the CLI a login there.
	vars []string
	// configDir is the folder config_dir of the agent, or "" where the CLI
	// does not see it.
	configDir string
	// signedIn tells that the CLI gets the sign-in that Dagu keeps under the
	// name of the agent.
	signedIn bool
	// none returns the error of an agent without a login there.
	none func() error
}

// login returns env, the variables of the CLI of an attempt without a model
// connection, with the first login that the attempt has (Spec 067 "Which login
// an attempt uses"). The key is one only when the step gives none. An entry of
// harnesses chooses a login by a name other than that of its CLI, or by
// config_dir. The CLI then gets no login that only the host or an image sets,
// and an agent without one of its own fails.
func (at *cliAttempt) login(env []string, place loginPlace) ([]string, error) {
	agent := at.cfg.provider()
	switch {
	case at.key != "":
		return agent.CLI.KeyEnviron(env, at.key), nil
	case !agent.Named() && place.configDir == "":
		return env, nil
	}
	env = agentcli.StepLogin(env, slices.Concat(place.vars, agent.CLI.CredentialPartEnv), at.stepEnv)
	if place.configDir != "" {
		folder, err := expandHome(place.configDir)
		if err != nil {
			return nil, at.withoutLogin(err)
		}
		// A later entry of env, the folder that the step sets, replaces it.
		return slices.Insert(env, 0, agent.CLI.ConfigDirEnv()+"="+folder), nil
	}
	if !place.signedIn && !agentcli.GivesLogin(env, place.vars) {
		return nil, at.withoutLogin(place.none())
	}
	return env, nil
}

// withoutLogin writes err, the reason why the CLI of the attempt does not start,
// to the log of the step, and returns it. The error of the step does not hold it
// when a fallback follows.
func (at *cliAttempt) withoutLogin(err error) error {
	_, _ = fmt.Fprintln(at.stepLog, err)
	return err
}

// hostLogin is login for a CLI on this host, which gets a login of its own
// from vars.
func (at *cliAttempt) hostLogin(env, vars []string) ([]string, error) {
	return at.login(env, loginPlace{
		vars: vars, configDir: at.cfg.configDir(),
		none: func() error { return noLogin(at.cfg.provider(), vars) },
	})
}

// configDir returns config_dir of the registered agent of cfg, or "".
func (cfg providerConfig) configDir() string {
	if cfg.registered == nil {
		return ""
	}
	return cfg.registered.ConfigDir
}

// sandboxLogin is login for the CLI of at in the sandbox of the step, which
// gets signIn of the sign-in that Dagu keeps.
func (e *harnessExecutor) sandboxLogin(at *cliAttempt, env []string, signIn sandboxstep.SignIn) ([]string, error) {
	agent := at.cfg.provider()
	vars := agent.SandboxVars()
	return at.login(env, loginPlace{
		vars: vars, signedIn: signIn.Given(),
		none: func() error {
			if _, ok := agentcli.SignInOf(agent.Name); ok {
				return errors.New(e.sandbox.NotSignedIn(agent, at.cfg.binaryName(), signIn))
			}
			return noLogin(agent, vars)
		},
	})
}

// configDirKey is the key config_dir of an entry of harnesses.
const configDirKey = "config_dir"

// noLogin is the error of agent, which has no login of its own where a CLI
// can take one from vars.
func noLogin(agent agentcli.Provider, vars []string) error {
	var keys, ways []string
	if agent.CLI.ConfigDirEnv() != "" {
		keys = append(keys, configDirKey)
	}
	if agent.CLI.Model != nil {
		keys = append(keys, ir.HarnessConnectionKey)
	}
	if len(keys) > 0 {
		ways = append(ways, fmt.Sprintf("set %s in its entry of harnesses", strings.Join(keys, " or ")))
	}
	if agent.CLI.AgentKey != nil {
		ways = append(ways, fmt.Sprintf("set its key with %q", setKeyCommand(agent)))
	}
	if slices.Contains(vars, agent.CLI.KeyEnv) {
		ways = append(ways, "give the step its API key in "+agent.CLI.KeyEnv)
	}
	return fmt.Errorf("%s has no login of its own: %s", agent.Name, strings.Join(ways, ", or "))
}

// setKeyCommand returns the command by which a person sets the key of agent.
func setKeyCommand(agent agentcli.Provider) string {
	return "dagu agent set-key " + agent.Name
}

// expandHome returns dir, a config_dir, with the home directory of the user
// that runs Dagu in place of a leading ~, as the shell gives it to a CLI. A
// relative folder starts at the working directory of the step, as the CLI
// reads the variable.
func expandHome(dir string) (string, error) {
	if !strings.HasPrefix(dir, "~") {
		return dir, nil
	}
	path, err := fileutil.ResolvePathLiteral(dir)
	if err != nil {
		return "", fmt.Errorf("%s: %w", configDirKey, err)
	}
	return path, nil
}
