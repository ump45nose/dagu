// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

import { useEffect, useRef, useState } from 'react';
import { components, Status } from '@/api/v1/schema';
import { useRemoteNode } from '@/contexts/RemoteNodeContext';
import { useQuery } from '@/hooks/api';
import { whenEnabled } from '@/hooks/queryUtils';
import { usePageVisible } from '@/hooks/usePageVisible';
import { isActiveNodeStatus } from '@/lib/status-utils';

const REFRESH_MS = 3000;
/**
 * How long the reads go on after all have ended: for two more of them, or for
 * one if the answers are slow.
 */
const SETTLE_MS = 2.5 * REFRESH_MS;

const ENDED_STATUSES: ReadonlySet<Status> = new Set([
  Status.Failed,
  Status.Aborted,
  Status.Success,
  Status.PartialSuccess,
  Status.Rejected,
]);

type Options = {
  rootDagName: string;
  rootDagRunId: string;
  /** The run that holds the step: the root run or one of its sub runs. */
  dagRunId?: string;
  enabled: boolean;
};

/**
 * The sub runs of the run that holds the step `node`, read every 3 seconds
 * until the step and each of its sub runs have ended, and then for a few
 * seconds more. The answer leaves out a sub run that has not started, which
 * only a running step can still start, and one that could not be read, which
 * the next answer has.
 *
 * The reads start again when the step changes, as a retry of it does, so `node`
 * has to be the step as the run has it now. They also do when a person comes
 * back to the page, for a sub run that was retried on its own.
 */
export function useStepSubRuns(
  node: components['schemas']['Node'],
  { rootDagName, rootDagRunId, dagRunId, enabled }: Options
) {
  const remoteNode = useRemoteNode();
  const visible = usePageVisible();
  const [settled, setSettled] = useState(false);
  const { data, mutate } = useQuery(
    '/dag-runs/{name}/{dagRunId}/sub-dag-runs',
    whenEnabled(enabled, {
      params: {
        // Every sub run is stored under the root run.
        path: { name: rootDagName, dagRunId: rootDagRunId },
        query: {
          remoteNode,
          parentSubDAGRunId:
            dagRunId && dagRunId !== rootDagRunId ? dagRunId : undefined,
        },
      },
    }),
    { refreshInterval: enabled && !settled ? REFRESH_MS : 0 }
  );

  const ids = [...(node.subRuns ?? []), ...(node.subRunsRepeated ?? [])].map(
    (subRun) => subRun.dagRunId
  );
  const ofStep = new Set(ids);
  const allEnded =
    data !== undefined &&
    // An enqueued sub run is a run of its own, which its retry policy can start
    // again at any time.
    node.step.executorConfig?.type !== 'dag_enqueue' &&
    !isActiveNodeStatus(node.status) &&
    data.subRuns.every(
      (subRun) =>
        !ofStep.has(subRun.dagRunId) || ENDED_STATUSES.has(subRun.status)
    );
  const step = [node.status, node.finishedAt, ...ids].join('|');

  useEffect(() => {
    let timer: ReturnType<typeof setTimeout> | undefined;
    const readOn = () => {
      clearTimeout(timer);
      setSettled(false);
      if (allEnded) timer = setTimeout(() => setSettled(true), SETTLE_MS);
    };
    readOn();
    window.addEventListener('focus', readOn);
    return () => {
      clearTimeout(timer);
      window.removeEventListener('focus', readOn);
    };
  }, [allEnded, step, visible]);

  const readStep = useRef(step);
  useEffect(() => {
    if (readStep.current === step) return;
    readStep.current = step;
    if (enabled) void mutate();
  }, [enabled, step, mutate]);

  return data;
}
