// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

import { Fragment, useRef, useState } from 'react';
import {
  Breadcrumb,
  BreadcrumbItem,
  BreadcrumbList,
  BreadcrumbPage,
  BreadcrumbSeparator,
} from '@/components/ui/breadcrumb';
import { useI18n } from '@/i18n/I18nProvider';
import { readFailure } from '@/lib/queryErrors';
import { nodesByStep } from '../data/runFacts';
import type { ApiDAGRunDetails, ApiNode } from '../data/types';
import { useChildRun } from './ChildRunOutput';
import type { ChildRun } from './childRuns';
import { LoadFailure } from './LoadFailure';
import { NodeOutput } from './NodeOutput';
import { SubRunOutput } from './SubRunOutput';

/** A step that started child runs, in the child run that holds it. */
type OpenedStep = { run: ChildRun; step: string };

/**
 * The output of the child runs of a step. The child runs that one of them
 * started open in the same place, with the path back.
 */
export function ChildRunsOutput({
  details,
  step,
}: {
  /** The run that holds the step. */
  details: ApiDAGRunDetails;
  step: ApiNode;
}) {
  const { ts } = useI18n();
  const [path, setPath] = useState<OpenedStep[]>([]);
  // The child run that the reader came back from: it is open again.
  const [left, setLeft] = useState<string>();
  const view = useRef<HTMLDivElement>(null);
  const goTo = (next: OpenedStep[]) => {
    setLeft(path[next.length]?.run.id);
    setPath(next);
    // The control that was used goes away, and the focus would go with it.
    view.current?.focus();
  };
  const props = {
    initial: left,
    onOpenStep: (run: ChildRun, name: string) =>
      goTo([...path, { run, step: name }]),
  };
  const opened = path[path.length - 1];
  return (
    <div
      ref={view}
      role="group"
      aria-label={ts('Command output')}
      tabIndex={-1}
      className="flex h-full flex-col gap-1 outline-none"
    >
      {opened && <StepPath root={step.step.name} path={path} onGoBack={goTo} />}
      <div className="min-h-0 flex-1">
        {opened ? (
          <OpenedStepOutput
            key={path.map(({ run }) => run.id).join()}
            root={details}
            rootStep={step}
            opened={opened}
            {...props}
          />
        ) : (
          <StepRuns details={details} step={step} {...props} />
        )}
      </div>
    </div>
  );
}

type StepRunsProps = {
  initial?: string;
  onOpenStep(run: ChildRun, step: string): void;
};

function StepRuns(
  props: StepRunsProps & { details: ApiDAGRunDetails; step: ApiNode }
) {
  return props.step.nodeRuns ? (
    <NodeOutput {...props} />
  ) : (
    <SubRunOutput {...props} />
  );
}

/** The output of the child runs that a step of a child run started. */
function OpenedStepOutput({
  root,
  rootStep,
  opened,
  ...props
}: StepRunsProps & {
  /** The run and the step at the start of the path. */
  root: ApiDAGRunDetails;
  rootStep: ApiNode;
  opened: OpenedStep;
}) {
  const { ts } = useI18n();
  // The status that the run had when it was opened says nothing about now.
  const { child, error, reread } = useChildRun(
    root,
    rootStep,
    opened.run,
    undefined
  );
  const step = child && nodesByStep(child).get(opened.step);
  if (step) return <StepRuns details={child} step={step} {...props} />;
  return readFailure(error) ? (
    <LoadFailure onRetry={reread}>
      {ts('Failed to load DAG run details')}
    </LoadFailure>
  ) : (
    <p className="text-xs text-muted-foreground">
      {ts(error ? 'Run not found' : 'Loading...')}
    </p>
  );
}

/** The steps from `root` to the one that shows, each a way back. */
function StepPath({
  root,
  path,
  onGoBack,
}: {
  root: string;
  path: OpenedStep[];
  onGoBack(path: OpenedStep[]): void;
}) {
  const names = [root, ...path.map(({ run, step }) => `${run.name} / ${step}`)];
  return (
    <Breadcrumb className="shrink-0 text-xs">
      <BreadcrumbList>
        {names.map((name, depth) => (
          <Fragment key={depth}>
            {depth > 0 && <BreadcrumbSeparator />}
            <BreadcrumbItem className="min-w-0">
              {depth === path.length ? (
                <BreadcrumbPage className="break-all">{name}</BreadcrumbPage>
              ) : (
                <button
                  type="button"
                  onClick={() => onGoBack(path.slice(0, depth))}
                  className="break-all text-left hover:text-foreground hover:underline"
                >
                  {name}
                </button>
              )}
            </BreadcrumbItem>
          </Fragment>
        ))}
      </BreadcrumbList>
    </Breadcrumb>
  );
}
