// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

import { useRef } from 'react';
import { useI18n } from '@/i18n/I18nProvider';
import type { ApiDAGRunDetails, ApiNode } from '../data/types';
import { ChildRunOutput } from './ChildRunOutput';
import type { ChildRun } from './childRuns';
import { ChildRunsView } from './ChildRunsView';
import { useListFilter } from './listFilter';
import { useOpenRuns } from './openRuns';
import { hasFailed, useListedSubRuns } from './subRuns';

const SUB_RUNS_PER_PAGE = 50;

/**
 * The output of a dag.run step, by child run. One child run shows without the
 * list.
 */
export function SubRunOutput({
  details,
  step,
  initial,
  onOpenStep,
}: {
  /** The run that holds the step. */
  details: ApiDAGRunDetails;
  step: ApiNode;
  /** The ID of the child run that opens first. Without it, the view chooses. */
  initial?: string;
  /** Shows the child runs that a step of a child run started. */
  onOpenStep(run: ChildRun, step: string): void;
}) {
  const { ts } = useI18n();
  const filter = useListFilter();
  const open = useRef<string[]>([]);
  const { runs, error, reread } = useListedSubRuns(details, step, open);

  const q = filter.q.toLowerCase();
  const matches = runs?.filter(
    (run) =>
      (!filter.failedOnly || hasFailed(run)) &&
      run.name.toLowerCase().includes(q)
  );
  const lastPage =
    matches && Math.max(1, Math.ceil(matches.length / SUB_RUNS_PER_PAGE));
  // Fewer matches can leave the chosen page past the last one.
  const page = Math.min(filter.page, lastPage ?? 1);
  const shown = matches?.slice(
    (page - 1) * SUB_RUNS_PER_PAGE,
    page * SUB_RUNS_PER_PAGE
  );
  const selection = useOpenRuns(shown ?? [], initial);
  open.current = selection.open;

  return (
    <ChildRunsView
      texts={{
        label: ts('Sub-runs'),
        search: ts('Search sub-runs'),
        loading: ts('Loading sub-runs...'),
        failure: ts('Could not load the sub-runs.'),
        empty: ts('No sub-runs match the selected filter'),
      }}
      runs={shown}
      listed={runs?.length !== 1}
      filter={filter}
      page={page}
      lastPage={lastPage}
      selection={selection}
      error={error}
      onRetry={reread}
      renderOutput={(id, onClose) => {
        const run = runs?.find((r) => r.id === id);
        return (
          run && (
            <ChildRunOutput
              details={details}
              step={step}
              name={run.name}
              run={run}
              ownStatus
              onOpenStep={onOpenStep}
              onClose={onClose}
            />
          )
        );
      }}
    />
  );
}
