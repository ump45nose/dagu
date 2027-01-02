// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

import { useI18n } from '@/i18n/I18nProvider';
import type { ApiDAGRunDetails, ApiNode } from '../data/types';
import { ChildRunOutput } from './ChildRunOutput';
import type { ChildRun } from './childRuns';
import { ChildRunsView } from './ChildRunsView';
import { useListFilter } from './listFilter';
import { hostRuns, useHostRun, useLastPage, useNodeRuns } from './nodeRuns';
import { useOpenRuns } from './openRuns';

/** The output of a step with nodes, by host. */
export function NodeOutput({
  details,
  step,
  initial,
  onOpenStep,
}: {
  /** The run that holds the step. */
  details: ApiDAGRunDetails;
  step: ApiNode;
  /** The host that opens first. Without it, the view chooses. */
  initial?: string;
  /** Shows the child runs that a step of the run of a host started. */
  onOpenStep(run: ChildRun, step: string): void;
}) {
  const { ts } = useI18n();
  const filter = useListFilter();
  const { data, error, mutate } = useNodeRuns(details, {
    failedOnly: filter.failedOnly,
    page: filter.page,
    step: step.step.name,
    q: filter.q || undefined,
  });
  const hosts = data && hostRuns(data, step.step.name);
  const lastPage = useLastPage(data, filter.page, filter.setPage);
  const selection = useOpenRuns(hosts ?? [], initial);
  return (
    <ChildRunsView
      texts={{
        label: ts('Nodes'),
        search: ts('Search nodes'),
        loading: ts('Loading node runs...'),
        failure: ts('Could not load the node runs.'),
        empty: ts('No nodes found'),
      }}
      runs={hosts}
      filter={filter}
      page={filter.page}
      lastPage={lastPage}
      selection={selection}
      error={error}
      onRetry={() => void mutate()}
      renderOutput={(host, onClose) => (
        <HostOutput
          details={details}
          step={step}
          host={host}
          listed={hosts?.find(({ id }) => id === host)}
          onOpenStep={onOpenStep}
          onClose={onClose}
        />
      )}
    />
  );
}

/** The output of one host of a step with nodes. */
function HostOutput({
  details,
  step,
  host,
  listed,
  onOpenStep,
  onClose,
}: {
  details: ApiDAGRunDetails;
  step: ApiNode;
  host: string;
  /** The run of the host, when the host list has it. */
  listed: ChildRun | undefined;
  onOpenStep(run: ChildRun, step: string): void;
  onClose?(): void;
}) {
  const run = useHostRun(details, step.step.name, host, listed);
  return (
    <ChildRunOutput
      // A host that runs again has a new child run, which is read anew.
      key={run?.dagRunId}
      details={details}
      step={step}
      name={host}
      run={run}
      onOpenStep={onOpenStep}
      onClose={onClose}
    />
  );
}
