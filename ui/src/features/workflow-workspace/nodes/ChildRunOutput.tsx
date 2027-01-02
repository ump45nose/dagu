// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

import { X } from 'lucide-react';
import { useEffect, useRef, useState } from 'react';
import { NodeStatus, Status } from '@/api/v1/schema';
import { IconButton } from '@/components/ui/icon-button';
import { useRemoteNode } from '@/contexts/RemoteNodeContext';
import { useBoundedDAGRunDetails } from '@/features/dag-runs/hooks/useBoundedDAGRunDetails';
import NodeStatusChip from '@/features/dags/components/common/NodeStatusChip';
import { usePageVisible } from '@/hooks/usePageVisible';
import { useI18n } from '@/i18n/I18nProvider';
import { isNotFoundQueryError, readFailure } from '@/lib/queryErrors';
import {
  isActiveNodeStatus,
  isLiveNodeStatus,
  nodeStatusText,
} from '@/lib/status-utils';
import { startsChildRuns, stepsWithLog } from '../data/runFacts';
import type { ApiDAGRunDetails, ApiNode } from '../data/types';
import { useDockHidden } from '../dock/FreezeWhenHidden';
import type { ChildRun } from './childRuns';
import { ChildRunsLink } from './ChildRunsLink';
import { LoadFailure } from './LoadFailure';
import { rootRunPath } from './nodeRuns';
import { holdOnUse, useShownStep } from './shownStep';
import { StepPicker } from './StepPicker';
import { StepTail } from './StepTail';
import { subRunStatus } from './subRuns';

const CHILD_POLL_MS = 2000;
const CHILD_RETRY_MS = 1000;

/** The output of one child run of a step. */
export function ChildRunOutput({
  details,
  step,
  name,
  run,
  ownStatus = false,
  onOpenStep,
  onClose,
}: {
  /** The run that holds the step. */
  details: ApiDAGRunDetails;
  step: ApiNode;
  /** The name of the run in the list. */
  name: string;
  /** Undefined while nothing is known of the run. */
  run: ChildRun | undefined;
  /**
   * Shows the status that the child run itself has, once it is read: the one
   * of `run` can be from the end of the step, and a person can change it since.
   */
  ownStatus?: boolean;
  /** Shows the child runs that a step of this run started. */
  onOpenStep(run: ChildRun, step: string): void;
  /** Closes the output. Without it, the output cannot be closed. */
  onClose?(): void;
}) {
  const { ts } = useI18n();
  const { child, error, live, reread } = useChildRun(
    details,
    step,
    run,
    run?.status
  );
  const shown = ownStatus && child ? subRunStatus(child.status) : run;
  return (
    <section aria-label={name} className="min-w-0 rounded border">
      <header className="flex min-h-8 flex-wrap items-center gap-2 bg-muted/50 px-2 py-1">
        <span className="break-all font-mono font-semibold">{name}</span>
        {shown && (
          <NodeStatusChip status={shown.status} size="sm">
            {shown.statusLabel ?? nodeStatusText(shown.status)}
          </NodeStatusChip>
        )}
        {run?.failedStep && (
          <span className="text-destructive">
            {ts('Failed at {step}', { step: run.failedStep })}
          </span>
        )}
        {onClose && (
          <IconButton
            icon={X}
            size="sm"
            label={ts('Close {name}', { name })}
            onClick={onClose}
            className="ml-auto"
          />
        )}
      </header>
      {run?.dagRunId ? (
        <ChildSteps
          key={run.dagRunId}
          child={child}
          error={error}
          live={live}
          failedStep={run.failedStep}
          onRetry={reread}
          onOpenStep={(name) => onOpenStep(run, name)}
        />
      ) : (
        <p className="p-2 text-muted-foreground">
          {ts(live ? 'Waiting for execution...' : 'No output recorded.')}
        </p>
      )}
    </section>
  );
}

/** The output of a child run, one step at a time. */
function ChildSteps({
  child,
  error,
  live,
  failedStep,
  onRetry,
  onOpenStep,
}: {
  child: ApiDAGRunDetails | null;
  error: Error | null;
  live: boolean;
  failedStep: string | undefined;
  onRetry(): void;
  onOpenStep(step: string): void;
}) {
  const { ts } = useI18n();
  const failed = !!readFailure(error);
  const steps = child ? stepsWithLog(child) : [];
  const { step, pick, hold } = useShownStep(steps, failedStep);

  return (
    <div className="space-y-1 px-2 pb-2 pt-1" {...holdOnUse(hold)}>
      {failed && (
        <LoadFailure onRetry={onRetry}>
          {ts('Failed to load DAG run details')}
        </LoadFailure>
      )}
      {child && step ? (
        <>
          {startsChildRuns(step) && (
            <ChildRunsLink
              step={step}
              onOpen={() => onOpenStep(step.step.name)}
            />
          )}
          <StepTail
            key={step.step.name}
            details={child}
            step={step}
            live={live && isActiveNodeStatus(step.status)}
            picker={
              steps.length > 1 && (
                <StepPicker steps={steps} step={step} onPick={pick} />
              )
            }
          />
        </>
      ) : (
        !failed && (
          <p className="text-muted-foreground">
            {child?.error ||
              ts(
                !child && !error
                  ? 'Loading...'
                  : live
                    ? 'Waiting for execution...'
                    : 'No output recorded.'
              )}
          </p>
        )
      )}
    </div>
  );
}

/**
 * Whether a child run goes on. One that waits, for a person or for a retry, can
 * stay so after its step ended, so it goes on only while `step` does.
 */
function goesOn(status: NodeStatus | undefined, step: ApiNode): boolean {
  const waits =
    status === NodeStatus.Waiting || status === NodeStatus.NotStarted;
  return waits ? isLiveNodeStatus(step.status) : isActiveNodeStatus(status);
}

/**
 * Follows a child run over its live stream, and polls it while it goes on and
 * shows when there is no stream. Its own status tells whether it goes on. Until
 * its details are read, `listed` does: the status that a list has for it, if
 * any. A change of `listed`, and the end of `step`, read the details again.
 */
export function useChildRun(
  parent: ApiDAGRunDetails,
  /** The step of `parent` that the run belongs to, directly or not. */
  step: ApiNode,
  run: Pick<ChildRun, 'dagName' | 'dagRunId'> | undefined,
  listed: NodeStatus | undefined
) {
  const remoteNode = useRemoteNode();
  const root = rootRunPath(parent);
  const pageVisible = usePageVisible();
  const dockHidden = useDockHidden();
  const childRunId = run?.dagRunId;
  const [own, setOwn] = useState<Status>();
  const live = goesOn(
    own === undefined ? listed : subRunStatus(own).status,
    step
  );
  const watched = live && pageVisible && !dockHidden;
  const { data, error, refresh } = useBoundedDAGRunDetails({
    target: childRunId
      ? {
          remoteNode,
          name: run.dagName ?? '',
          dagRunId: childRunId,
          parentName: root.name,
          parentDAGRunId: root.dagRunId,
          subDAGRunId: childRunId,
        }
      : null,
    pollIntervalMs: watched ? CHILD_POLL_MS : 0,
  });
  const missing = isNotFoundQueryError(error);
  // After a change of the run, the data is for a moment that of the last one.
  const child = !missing && data?.dagRunId === childRunId ? data : null;
  if (child?.status !== own) setOwn(child?.status);

  // A child run is running for a moment before it is recorded. Each read that
  // fails has a new error, which sets the timer of the next one.
  useEffect(() => {
    if (!watched || !missing) return;
    const timer = setTimeout(() => void refresh(), CHILD_RETRY_MS);
    return () => clearTimeout(timer);
  }, [watched, missing, error, refresh]);

  // The run can have ended or started again between two reads. A new run is
  // read anyway.
  const stepLive = isLiveNodeStatus(step.status);
  const seen = useRef({ childRunId, listed, stepLive });
  useEffect(() => {
    const before = seen.current;
    seen.current = { childRunId, listed, stepLive };
    if (
      before.childRunId === childRunId &&
      (before.listed !== listed || before.stepLive !== stepLive)
    ) {
      void refresh();
    }
  }, [childRunId, listed, stepLive, refresh]);

  return { child, error, live, reread: () => void refresh() };
}
