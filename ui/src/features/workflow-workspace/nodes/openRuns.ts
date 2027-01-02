// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

import { useCallback, useState } from 'react';
import { NodeStatus } from '@/api/v1/schema';
import { didNotRun, type ChildRun } from './childRuns';

// Each open run reads its steps and its logs.
export const MAX_OPEN_RUNS = 4;

/** False for a run with nothing left to look at, or nothing yet. */
function isWorthALook(run: ChildRun): boolean {
  return run.status !== NodeStatus.Success && !didNotRun(run.status);
}

/**
 * The run to show next: the shown one until it succeeded, then the first of
 * the list, which has the failed runs and then the running ones at its top.
 */
function followedRun(
  runs: ChildRun[],
  shown: string | undefined
): string | undefined {
  if (runs.some((run) => run.id === shown && isWorthALook(run))) return shown;
  const first = runs[0];
  return first && (!shown || isWorthALook(first)) ? first.id : shown;
}

/**
 * The child runs whose output shows. It is one run that follows the step, until
 * the reader picks a run or uses the view (`hold`): from then on nothing but
 * a pick replaces what they read, also when the run leaves the list.
 * `initial` is a run that the reader picked before.
 */
export function useOpenRuns(runs: ChildRun[], initial?: string) {
  const [open, setOpen] = useState<string[]>(initial ? [initial] : []);
  const [held, setHeld] = useState(!!initial);
  const followed =
    held && open.length > 0 ? open[0] : followedRun(runs, open[0]);
  if (followed !== open[0]) setOpen(followed ? [followed] : []);

  const hold = useCallback(() => setHeld(true), []);
  const show = useCallback((id: string) => {
    setOpen([id]);
    setHeld(true);
  }, []);
  const compare = useCallback((id: string) => {
    setOpen((current) =>
      current.includes(id) || current.length >= MAX_OPEN_RUNS
        ? current
        : [...current, id]
    );
    setHeld(true);
  }, []);
  const close = useCallback((id: string) => {
    setOpen((current) => current.filter((other) => other !== id));
    setHeld(true);
  }, []);
  return { open, hold, show, compare, close };
}
