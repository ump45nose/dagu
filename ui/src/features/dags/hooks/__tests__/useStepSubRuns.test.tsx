// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

import { act, renderHook } from '@testing-library/react';
import type { ReactNode } from 'react';
import { SWRConfig } from 'swr';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import {
  NodeStatus,
  NodeStatusLabel,
  Status,
  StatusLabel,
  type components,
} from '@/api/v1/schema';
import { useSubRuns } from '@/features/workflow-workspace/data/useSubRuns';
import { useStepSubRuns } from '../useStepSubRuns';

type Node = components['schemas']['Node'];

const h = vi.hoisted(() => ({ GET: vi.fn() }));

vi.mock('@/hooks/api', async () => {
  const { createQueryHook } = await import('swr-openapi');
  return { useQuery: createQueryHook({ GET: h.GET } as never, '/') };
});
vi.mock('@/contexts/RemoteNodeContext', () => ({
  useRemoteNode: () => 'local',
}));

/** The child runs that the server has, by ID. One without a run is left out. */
let statuses: Record<string, Status>;

/** A step with the child runs a and b. */
function step(status: NodeStatus, finishedAt = ''): Node {
  return {
    step: { name: 'fan' },
    status,
    statusLabel: NodeStatusLabel.running,
    stdout: '',
    stderr: '',
    startedAt: '',
    finishedAt,
    retryCount: 0,
    doneCount: 0,
    subRuns: [{ dagRunId: 'a' }],
    subRunsRepeated: [{ dagRunId: 'b' }],
  };
}

// The app turns the reads of SWR on focus off.
const wrapper = ({ children }: { children: ReactNode }) => (
  <SWRConfig value={{ provider: () => new Map(), revalidateOnFocus: false }}>
    {children}
  </SWRConfig>
);

function render(node: Node, enabled = true) {
  return renderHook(
    (props: { node: Node; enabled: boolean }) => {
      // The step view under the picker reads the same list, and does not poll.
      useSubRuns(props.enabled ? { name: 'example', runId: 'run-1' } : null);
      return useStepSubRuns(props.node, {
        rootDagName: 'example',
        rootDagRunId: 'run-1',
        dagRunId: 'run-1',
        enabled: props.enabled,
      });
    },
    { wrapper, initialProps: { node, enabled } }
  );
}

/** Passes the time in steps, since React renders at the end of each act. */
async function wait(ms: number) {
  await act(() => vi.advanceTimersByTimeAsync(0));
  for (let passed = 0; passed < ms; passed += 500) {
    await act(() => vi.advanceTimersByTimeAsync(500));
  }
}

/** The number of reads in the next 30 seconds. */
async function readsLater() {
  h.GET.mockClear();
  await wait(30_000);
  return h.GET.mock.calls.length;
}

/** Waits for the reads that follow an answer in which all have ended. */
async function settle() {
  await wait(12_000);
  expect(await readsLater()).toBe(0);
}

beforeEach(() => {
  vi.useFakeTimers();
  h.GET.mockReset();
  h.GET.mockImplementation(async () => ({
    data: {
      subRuns: Object.entries(statuses).map(([dagRunId, status]) => ({
        dagRunId,
        status,
        statusLabel: StatusLabel.running,
        startedAt: '',
      })),
    },
  }));
});

afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
});

describe('useStepSubRuns', () => {
  it('stops once every sub run of the step has ended', async () => {
    statuses = { a: Status.Success, b: Status.Running, other: Status.Running };
    render(step(NodeStatus.Success, '10:00'));
    await wait(0);
    expect(await readsLater()).toBe(10);

    statuses.b = Status.Failed;
    await settle();
  });

  it('goes on while the step can start a sub run that is not in the answer', async () => {
    statuses = { a: Status.Success };
    const { rerender } = render(step(NodeStatus.Running));
    await wait(0);
    expect(await readsLater()).toBe(10);

    // The step was stopped before it started b, which has no run.
    rerender({ node: step(NodeStatus.Aborted, '10:00'), enabled: true });
    await settle();
  });

  it('recovers from an answer that misses a running sub run', async () => {
    statuses = { a: Status.Success };
    const { result } = render(step(NodeStatus.Success, '10:00'));
    await wait(0);
    expect(result.current?.subRuns).toHaveLength(1);

    statuses.b = Status.Running;
    await wait(3000);
    expect(result.current?.subRuns).toHaveLength(2);
    expect(await readsLater()).toBe(10);
  });

  // The retry policy of an enqueued run starts it again without the step.
  it('goes on for the sub runs of an enqueue step', async () => {
    statuses = { a: Status.Success, b: Status.Failed };
    const node = step(NodeStatus.Success, '10:00');
    node.step.executorConfig = { type: 'dag_enqueue' };
    render(node);
    await wait(30_000);
    expect(await readsLater()).toBe(10);
  });

  it('follows sub runs that a retry of the step starts again', async () => {
    statuses = { a: Status.Success, b: Status.Failed };
    const { rerender, result } = render(step(NodeStatus.Failed, '10:00'));
    await settle();

    // The step runs before its sub runs do.
    rerender({ node: step(NodeStatus.Running), enabled: true });
    await wait(0);
    statuses.b = Status.Running;
    await wait(3000);
    expect(result.current?.subRuns[1]?.status).toBe(Status.Running);

    statuses.b = Status.Success;
    rerender({ node: step(NodeStatus.Success, '11:00'), enabled: true });
    await wait(0);
    expect(result.current?.subRuns[1]?.status).toBe(Status.Success);
    await settle();
  });

  it('reads again after a retry that was never seen running', async () => {
    statuses = { a: Status.Success, b: Status.Failed };
    const { rerender, result } = render(step(NodeStatus.Failed, '10:00'));
    await settle();

    statuses.a = Status.Failed;
    rerender({ node: step(NodeStatus.Failed, '11:00'), enabled: true });
    await wait(0);
    expect(result.current?.subRuns[0]?.status).toBe(Status.Failed);
    await settle();
  });

  it('follows a sub run that was retried on its own once the window has the focus', async () => {
    statuses = { a: Status.Success, b: Status.Failed };
    render(step(NodeStatus.Failed, '10:00'));
    await settle();

    statuses.b = Status.Running;
    act(() => void window.dispatchEvent(new Event('focus')));
    expect(await readsLater()).toBe(10);
  });

  it('reads again when the page becomes visible', async () => {
    statuses = { a: Status.Success, b: Status.Failed };
    const { result } = render(step(NodeStatus.Failed, '10:00'));
    await settle();

    const visibility = vi.spyOn(document, 'visibilityState', 'get');
    const show = (state: DocumentVisibilityState) =>
      act(() => {
        visibility.mockReturnValue(state);
        document.dispatchEvent(new Event('visibilitychange'));
      });
    show('hidden');
    expect(await readsLater()).toBe(0);

    statuses.b = Status.Success;
    show('visible');
    await wait(3000);
    expect(result.current?.subRuns[1]?.status).toBe(Status.Success);
    await settle();
  });

  it('makes no request while it is off', async () => {
    statuses = {};
    render(step(NodeStatus.Running), false);
    expect(await readsLater()).toBe(0);
  });
});
