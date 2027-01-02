// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

//go:build linux || darwin

package spec117_sandbox_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// claudeSignInStub is a CLI of the provider claude that shows the
// credential of its sign-in where Claude Code finds it, and writes the
// folder of it to sign-in-dir. With a key or a token it needs none, and
// without any it fails as Claude Code does.
const claudeSignInStub = `#!/bin/sh
cat > /dev/null
store=$CLAUDE_SECURESTORAGE_CONFIG_DIR
if [ -n "$store" ] && [ -f "$store/.credentials.json" ]; then
	echo "$store" > sign-in-dir
	cat "$store/.credentials.json"
elif [ -n "$ANTHROPIC_API_KEY" ]; then
	echo "a key"
elif [ -n "$CLAUDE_CODE_OAUTH_TOKEN" ]; then
	echo "a token"
else
	echo "Not logged in · Please run /login"
	exit 1
fi
`

// codexSignInStub is a CLI of the provider codex that shows the credential
// of its sign-in where Codex finds it.
const codexSignInStub = `#!/bin/sh
cat > /dev/null
cat "${CODEX_HOME:-$HOME/.codex}/auth.json"
`

// antigravitySignInStub is a CLI of the provider antigravity that shows the
// credential of its sign-in where Antigravity CLI finds it, and puts a file of
// its own in its place, as a renewal does.
const antigravitySignInStub = `#!/bin/sh
cat > /dev/null
cd "$HOME/.gemini/antigravity-cli"
cat antigravity-oauth-token
echo renewed > renewed
mv renewed antigravity-oauth-token
`

// grokSignInStub is a CLI of the provider grok that renews its sign-in as
// Grok Build does, by a new file in place of the one that its variable names,
// and then shows it.
const grokSignInStub = `#!/bin/sh
sed 's/$/, renewed/' "$GROK_AUTH_PATH" > "$GROK_AUTH_PATH.tmp"
mv "$GROK_AUTH_PATH.tmp" "$GROK_AUTH_PATH"
cat "$GROK_AUTH_PATH"
`

// Once a person signed antigravity, claude, codex, and grok in, agent steps
// without a key get the credential: claude in a named sandbox and in one of its
// run, in the folder that its variable names, grok in the file that its variable
// names, where a renewed one stays, and the other two through a link in their
// own folder. A step with the key or a token of claude gets none. Once the
// agents ended, a run step and a shell of the named sandbox find neither the
// folder nor a link, nor the file that took the place of one. A credential that
// a person made in a named sandbox stays, and codex uses it. dagu sandbox
// sign-in lists the sign-ins, and a sign-out deletes the folder of one.
func TestSandboxSignIn(t *testing.T) {
	t.Parallel()

	h := newSandboxHost(t, smallSandboxes)
	h.dagu.WriteExecutable("stubs/agy", antigravitySignInStub)
	h.dagu.WriteExecutable("stubs/claude", claudeSignInStub)
	h.dagu.WriteExecutable("stubs/codex", codexSignInStub)
	h.dagu.WriteExecutable("stubs/grok", grokSignInStub)
	signIn(t, h.dataDir(), "default", "antigravity", ".gemini/antigravity-cli/antigravity-oauth-token")
	signIn(t, h.dataDir(), "default", "claude", ".credentials.json")
	signIn(t, h.dataDir(), "default", "codex", "auth.json")
	signIn(t, h.dataDir(), "default", "grok", "auth.json")

	steps := h.run(t, 0, "run_sign_in.yaml", "STUBS="+h.dagu.ProjectPath("stubs"))
	for name, want := range map[string]string{
		"antigravity_named": "antigravity of the namespace\n",
		"claude_named":      "claude of the namespace\n",
		"claude_unnamed":    "claude of the namespace\n",
		"claude_keyed":      "a key\n",
		"claude_token":      "a token\n",
		"codex_named":       "codex of the namespace\n",
		"grok_named":        "grok of the namespace, renewed\n",
		"left":              "no folder\nno link\nno link\n",
		"codex_own":         "codex of the sandbox\n",
	} {
		require.Equal(t, "succeeded", steps[name].Status, "%s: %s", name, steps[name].Error)
		require.Contains(t, steps[name].Stdout, want, name)
	}
	h.dagu.RunWithEnv(h.env, "sandbox", "shell", "own", "--", "cat", "/root/.codex/auth.json").ExpectStdout("codex of the sandbox\n")

	list := h.dagu.RunWithEnv(h.env, "sandbox", "sign-in")
	list.ExpectExitCode(0)
	list.ExpectStdout("CLI          SIGNED IN\nantigravity  yes\nclaude       yes\ncodex        yes\ngrok         yes\n")
	renewed, err := os.ReadFile(filepath.Join(h.dataDir(), "sandboxes", "sign-ins", "default", "grok", "auth.json"))
	require.NoError(t, err)
	require.Equal(t, "grok of the namespace, renewed\n", string(renewed))
	data, err := os.ReadFile(h.dagu.ProjectPath("sign-in-dir"))
	require.NoError(t, err)
	dir := strings.TrimSpace(string(data))
	h.dagu.RunWithEnv(h.env, "sandbox", "shell", "sign-in", "--", "test", "-e", dir).ExpectExitCode(1)

	signOut := h.dagu.RunWithEnv(h.env, "sandbox", "sign-out", "claude")
	signOut.ExpectExitCode(0)
	signOut.ExpectStdout("Signed claude out for namespace default.\n")
	require.NoDirExists(t, dir)
}

// A registered agent gets the sign-in under its own name, also in a named
// sandbox where a person signed its CLI in, and one without a sign-in fails
// before its CLI starts, with the sign-in of its CLI there or not.
func TestSandboxSignInRegisteredAgent(t *testing.T) {
	t.Parallel()

	h := newSandboxHost(t, smallSandboxes)
	h.dagu.WriteExecutable("stubs/claude", claudeSignInStub)
	h.dagu.WriteExecutable("stubs/codex", codexSignInStub)
	h.dagu.WriteExecutable("stubs/grok", grokSignInStub)
	signIn(t, h.dataDir(), "default", "codex", "auth.json")
	signIn(t, h.dataDir(), "default", "claude-work", ".credentials.json")
	signIn(t, h.dataDir(), "default", "codex-work", "auth.json")
	signIn(t, h.dataDir(), "default", "grok-work", "auth.json")

	steps := h.run(t, 0, "run_agent_sign_in.yaml", "STUBS="+h.dagu.ProjectPath("stubs"))
	for name, want := range map[string]string{
		"claude_work": "claude-work of the namespace\n",
		"codex_work":  "codex-work of the namespace\n",
		"codex_none":  "codex-work of the namespace\n",
		"grok_work":   "grok-work of the namespace, renewed\n",
	} {
		require.Equal(t, "succeeded", steps[name].Status, "%s: %s", name, steps[name].Error)
		require.Equal(t, want, steps[name].Stdout, name)
	}
	require.Contains(t, steps["codex_none"].Stderr, "attempt 1/2 with codex-none failed")

	list := h.dagu.RunWithEnv(h.env, "sandbox", "sign-in")
	list.ExpectExitCode(0)
	list.ExpectStdout("CLI          SIGNED IN\nantigravity  no\nclaude       no\nclaude-work  yes\ncodex        yes\ncodex-work   yes\ngrok         no\ngrok-work    yes\n")
}

// signIn writes the credential of the agent CLI cli, its file name, where
// Dagu keeps the sign-in of cli for the namespace whose folder is ns on the
// host whose data directory is data, as a sign-in of a person does. The
// sign-in itself needs an account of the vendor.
func signIn(t *testing.T, data, ns, cli, name string) {
	t.Helper()
	file := filepath.Join(data, "sandboxes", "sign-ins", ns, cli, filepath.FromSlash(name))
	require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o700))
	require.NoError(t, os.WriteFile(file, []byte(cli+" of the namespace\n"), 0o600))
}
