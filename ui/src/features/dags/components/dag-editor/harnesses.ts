// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

import type { components } from '../../../../api/v1/schema';

export type InheritedHarness = components['schemas']['InheritedHarnessHint'];

/** A registered agent: an entry of `harnesses` with `cli` (Spec 067). */
export interface RegisteredAgent {
  cli: string;
  connection?: string;
  model?: string;
}

/** What the entries of `harnesses` of a DAG define. */
export interface Harnesses {
  /** The registered agents by name, those of the base config included. */
  agents: Record<string, RegisteredAgent>;
  /** The names of the custom harnesses of the document. */
  custom: string[];
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function textOf(value: unknown): string | undefined {
  return typeof value === 'string' && value.trim() !== ''
    ? value.trim()
    : undefined;
}

/**
 * Reads `harnesses`, the plain value of the key in a document, over the
 * agents of inherited, as the loader merges them: an entry replaces the
 * inherited one of its name, and a null entry removes it.
 */
export function readHarnesses(
  harnesses: unknown,
  inherited?: InheritedHarness
): Harnesses {
  const agents: Record<string, RegisteredAgent> = {};
  for (const { name, cli, connection, model } of inherited?.agents ?? []) {
    agents[name] = { cli, connection, model };
  }
  const custom: string[] = [];
  for (const [key, entry] of Object.entries(
    isRecord(harnesses) ? harnesses : {}
  )) {
    const name = key.trim();
    delete agents[name];
    if (name === '' || !isRecord(entry)) {
      continue;
    }
    const cli = textOf(entry.cli);
    if (cli) {
      agents[name] = {
        cli,
        connection: textOf(entry.connection),
        model: textOf(entry.model),
      };
    } else {
      custom.push(name);
    }
  }
  return { agents, custom };
}

/** The names of harnesses, sorted, the registered agents first. */
export function harnessNames({ agents, custom }: Harnesses): string[] {
  return [...Object.keys(agents).sort(), ...[...custom].sort()];
}
