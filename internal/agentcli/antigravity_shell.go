// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package agentcli

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/dagucloud/dagu/v3/internal/ir"
)

// The permission rules of Antigravity CLI for the shell patterns of a step. A
// rule command(regex:A B) matches a command whose first words match A and B,
// each as a whole. The CLI looks at each command of a line on its own, and
// compares the whole line when it cannot tell what the line runs, as with
// $(...).
//
// A run without a terminal ends at the first command that no rule decides. So
// the rules also deny each command that no pattern allows: the CLI then tells
// the model, and the run goes on. Only a command that has no more than the
// first words of a pattern stays undecided, since a rule that denies it would
// deny the pattern too.

// antigravityShellRules returns the rules that allow and deny the commands of
// shell. A denying rule wins over an allowing one. wholeLine tells that the
// CLI compares only whole command lines, as it does on Windows: a line is then
// the one word of its pattern.
func antigravityShellRules(shell *ir.BuiltinShell, wholeLine bool) (allow, deny []string, err error) {
	var patterns [][]string
	for _, pattern := range shell.Allow {
		words, err := antigravityPatternWords(pattern, wholeLine)
		if err != nil {
			return nil, nil, err
		}
		patterns = append(patterns, words)
		allow = append(allow, antigravityCommandRule(words))
	}
	for _, pattern := range shell.Deny {
		words, err := antigravityPatternWords(pattern, wholeLine)
		if err != nil {
			return nil, nil, err
		}
		deny = append(deny, antigravityCommandRule(words))
	}
	return allow, append(deny, antigravityOtherCommands(nil, patterns)...), nil
}

// antigravityPatternWords returns the words of pattern without a final "*",
// any arguments, or the pattern as one word with wholeLine. A pattern with
// another "*", a quote, or a backslash is an error: the CLI compares the
// words of a command without their quotes, and Dagu reads no wildcard within
// a word.
func antigravityPatternWords(pattern string, wholeLine bool) ([]string, error) {
	words, form := strings.Fields(pattern), `words with no quote, backslash or "*" but a final " *"`
	switch {
	case wholeLine:
		words, form = []string{strings.TrimSpace(pattern)}, `a whole command line with no quote, backslash or "*" on Windows`
	case words[len(words)-1] == "*":
		words = words[:len(words)-1]
	}
	if slices.ContainsFunc(words, func(word string) bool { return strings.ContainsAny(word, `*"'\`) }) {
		return nil, fmt.Errorf(`the provider "antigravity" takes a shell pattern as %s: %q`, form, pattern)
	}
	return words, nil
}

// antigravityOtherCommands returns the rules that match each command that
// starts with the words of prefix and goes on with a word that none of
// patterns has there. patterns are the words after prefix of the patterns
// that start with it.
func antigravityOtherCommands(prefix []string, patterns [][]string) []string {
	rests := map[string][][]string{}
	for _, words := range patterns {
		if len(words) == 0 {
			// This pattern allows any words after prefix.
			return nil
		}
		rests[words[0]] = append(rests[words[0]], words[1:])
	}
	next := slices.Sorted(maps.Keys(rests))
	rules := []string{antigravityCommandRule(prefix, "(?s:"+otherWord(next)+")")}
	for _, word := range next {
		rules = append(rules, antigravityOtherCommands(append(slices.Clone(prefix), word), rests[word])...)
	}
	return rules
}

// antigravityCommandRule returns the rule that matches each command that
// starts with words and then with words that match exprs: every command when
// there are none.
func antigravityCommandRule(words []string, exprs ...string) string {
	if len(words)+len(exprs) == 0 {
		return antigravityShellAll
	}
	all := make([]string, 0, len(words)+len(exprs))
	for _, word := range words {
		all = append(all, antigravityQuote(word))
	}
	return "command(regex:" + strings.Join(append(all, exprs...), " ") + ")"
}

// antigravityQuote returns a regular expression that matches text, without the
// space at which the CLI would split a rule.
func antigravityQuote(text string) string {
	return strings.ReplaceAll(regexp.QuoteMeta(text), " ", `\x20`)
}

// otherWord returns a regular expression of RE2 that matches each word that is
// none of words. RE2 has no way to exclude a word, so the expression follows
// words letter by letter and takes each word that leaves them.
func otherWord(words []string) string {
	rests := map[rune][]string{}
	ends := false
	for _, word := range words {
		if word == "" {
			ends = true
			continue
		}
		letter, size := utf8.DecodeRuneInString(word)
		rests[letter] = append(rests[letter], word[size:])
	}
	if len(rests) == 0 {
		return ".+"
	}
	letters := slices.Sorted(maps.Keys(rests))
	var others []string
	if !ends {
		// The word can also end here.
		others = append(others, "")
	}
	var known strings.Builder
	for _, letter := range letters {
		fmt.Fprintf(&known, `\x{%x}`, letter)
	}
	others = append(others, "[^"+known.String()+"].*")
	for _, letter := range letters {
		others = append(others, antigravityQuote(string(letter))+otherWord(rests[letter]))
	}
	return "(?:" + strings.Join(others, "|") + ")"
}
