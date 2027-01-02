// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

import type { RefObject } from 'react';
import useSWR, { unstable_serialize, useSWRConfig } from 'swr';
import { NodeStatus, Status, type components } from '@/api/v1/schema';
import { useRequestNamespace } from '@/contexts/NamespaceContext';
import { useRemoteNode } from '@/contexts/RemoteNodeContext';
import { isSubDAGRun } from '@/features/dags/hooks/useStepLogQuery';
import { useClient } from '@/hooks/api';
import { usePageVisible } from '@/hooks/usePageVisible';
import {
  isActiveNodeStatus,
  isLiveNodeStatus,
  runStatusText,
} from '@/lib/status-utils';
import type { ApiDAGRunDetails, ApiNode } from '../data/types';
import { useDockHidden } from '../dock/FreezeWhenHidden';
import { allSubRunsOf } from '../step/useStepRunActions';
import type { ChildRun } from './childRuns';
import { rootRunPath } from './nodeRuns';

type SubRun = components['schemas']['SubDAGRun'];
/** The child runs that were recorded when they were last read, by their ID. */
type ReadRuns = Readonly<Record<string, { status: Status; readAt: number }>>;

const SUB_RUNS_PATH = '/dag-runs/{name}/{dagRunId}/sub-dag-runs';
const POLL_MS = 3000;
// The server looks up each child run on its own.
const MAX_POLLED_RUNS = 50;

const SUB_RUN_STATUS: Record<Status, NodeStatus> = {
  [Status.NotStarted]: NodeStatus.NotStarted,
  [Status.Queued]: NodeStatus.NotStarted,
  [Status.Running]: NodeStatus.Running,
  [Status.Waiting]: NodeStatus.Waiting,
  [Status.Success]: NodeStatus.Success,
  [Status.PartialSuccess]: NodeStatus.PartialSuccess,
  [Status.Failed]: NodeStatus.Failed,
  [Status.Aborted]: NodeStatus.Aborted,
  [Status.Rejected]: NodeStatus.Rejected,
};

/** The status of a child run, as the list and the output show it. */
export function subRunStatus(
  status: Status
): Pick<ChildRun, 'status' | 'statusLabel'> {
  return {
    status: SUB_RUN_STATUS[status],
    // Tells a queued run, which can have output, from one that did not start.
    statusLabel: runStatusText(status),
  };
}

export function hasFailed({ status }: Pick<ChildRun, 'status'>): boolean {
  return (
    status === NodeStatus.Failed ||
    status === NodeStatus.Aborted ||
    status === NodeStatus.Rejected
  );
}

/** Failed runs come first and then those that go on, as the server sorts hosts. */
function rank(run: ChildRun): number {
  if (hasFailed(run)) return 0;
  return isLiveNodeStatus(run.status) ? 1 : 2;
}

/**
 * The names of the child runs of a step: their params, with the DAG when the
 * params do not tell them apart. Equal names, as those of a repeated step, get
 * the number that the dialog of child runs has too.
 */
function subRunNames(subRuns: SubRun[]): string[] {
  const oneDAG = new Set(subRuns.map((run) => run.dagName)).size === 1;
  const names = subRuns.map(({ dagName, params, dagRunId }) =>
    subRuns.length > 1 && oneDAG && params
      ? params
      : [dagName, params].filter(Boolean).join(' ') || dagRunId
  );
  const seen = new Set<string>();
  const repeated = new Set(
    names.filter((name) => seen.has(name) || !seen.add(name))
  );
  return names.map((name, i) =>
    repeated.has(name) ? `#${String(i + 1).padStart(2, '0')} ${name}` : name
  );
}

/**
 * The child runs that the next poll names. Only one that fully succeeded stays
 * as it is while the step runs: one with a failed step can run again. The open
 * ones come first. Those that can run again come last, the one read longest ago
 * first, so that they take turns and keep no other one from being read.
 */
function nextPoll(ids: string[], read: ReadRuns, open: string[]): string[] {
  const order = (id: string) => {
    if (open.includes(id)) return 0;
    const run = read[id];
    const canRunAgain =
      run &&
      (run.status === Status.PartialSuccess ||
        hasFailed(subRunStatus(run.status)));
    return canRunAgain ? 1 + run.readAt : 1;
  };
  return ids
    .filter((id) => read[id]?.status !== Status.Success)
    .sort((a, b) => order(a) - order(b))
    .slice(0, MAX_POLLED_RUNS);
}

/**
 * The child runs of a dag.run step, failed ones first, or undefined until their
 * statuses are known. The details of the run have the statuses once a parallel
 * step ended. Otherwise the list of child runs is read: all of it once, and
 * while the step runs, every POLL_MS the ones of `nextPoll`. `open` has the IDs
 * of those that the reader looks at. Nothing is read while the view is hidden.
 * One child run reads as its step does, without the list.
 */
export function useListedSubRuns(
  details: ApiDAGRunDetails,
  step: ApiNode,
  open: RefObject<string[]>
): { runs: ChildRun[] | undefined; error: unknown; reread: () => void } {
  const client = useClient();
  const { cache } = useSWRConfig();
  const remoteNode = useRemoteNode();
  const namespace = useRequestNamespace();
  const pageVisible = usePageVisible();
  const dockHidden = useDockHidden();
  const subRuns = allSubRunsOf(step);
  const single = subRuns.length === 1;
  const active = isActiveNodeStatus(step.status);
  const reads = !single && subRuns.some((run) => run.status === undefined);
  const path = rootRunPath(details);
  const query = {
    remoteNode,
    parentSubDAGRunId: isSubDAGRun(details) ? details.dagRunId : undefined,
  };
  // The list is read whole again when the step starts again, and when it waits
  // for a person or ends, since any child run can have ended after the last poll.
  const key = [
    'step-sub-runs',
    SUB_RUNS_PATH,
    { path, query, namespace },
    {
      step: step.step.name,
      startedAt: step.startedAt,
      active,
      waiting: step.status === NodeStatus.Waiting,
    },
  ] as const;
  const { data, error, mutate } = useSWR<ReadRuns>(
    reads && pageVisible && !dockHidden ? key : null,
    async () => {
      const ids = subRuns.map((run) => run.dagRunId);
      const read: ReadRuns | undefined = cache.get(
        unstable_serialize(key)
      )?.data;
      const polled =
        active && read ? nextPoll(ids, read, open.current) : undefined;
      if (read && polled?.length === 0) return read;
      const { data: list, error: failure } = await client.GET(SUB_RUNS_PATH, {
        params: { path, query: { ...query, subDAGRunId: polled } },
      });
      if (failure) throw failure;
      // The whole list has the child runs of the other steps too.
      const own = new Set(ids);
      const readAt = Date.now();
      const entries = list.subRuns
        .filter((run) => own.has(run.dagRunId))
        .map(({ dagRunId, status }) => [dagRunId, { status, readAt }] as const);
      return { ...read, ...Object.fromEntries(entries) };
    },
    {
      refreshInterval: active ? POLL_MS : 0,
      keepPreviousData: true,
      // The list of a step that ended is not read again when it shows again.
      revalidateIfStale: active,
      revalidateOnFocus: false,
    }
  );

  const names = subRunNames(subRuns);
  const runs = subRuns.map((run, i): ChildRun => {
    const status = run.status ?? data?.[run.dagRunId]?.status;
    return {
      id: run.dagRunId,
      name: names[i]!,
      dagName: run.dagName,
      ...(status !== undefined
        ? { ...subRunStatus(status), dagRunId: run.dagRunId }
        : single
          ? { status: step.status, dagRunId: run.dagRunId }
          : // Not recorded yet: there is nothing to read.
            { status: NodeStatus.NotStarted }),
    };
  });
  return {
    runs: reads && !data ? undefined : runs.sort((a, b) => rank(a) - rank(b)),
    error: reads ? error : undefined,
    reread: () => void mutate(),
  };
}
