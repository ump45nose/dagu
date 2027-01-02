// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

import { useEffect } from 'react';
import { act, fireEvent, render, screen, within } from '@testing-library/react';
import { SWRConfig } from 'swr';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { NodeRunStatus, NodeStatus, Status } from '@/api/v1/schema';
import {
  connectedSSE,
  idleSSE,
  node,
  run,
} from '../../data/__tests__/fixtures';
import type { ApiDAGRunDetails, ApiNode } from '../../data/types';
import { ChildRunsOutput } from '../ChildRunsOutput';

type Query = {
  page: number;
  step: string;
  node?: string;
  q?: string;
  failedOnly?: boolean;
};
type Init = { params: { path: Record<string, string>; query: Query } };
type SubRunsInit = {
  params: { query: { parentSubDAGRunId?: string; subDAGRunId?: string[] } };
};
type Target = { parentName: string; parentDAGRunId: string };

// The reads go through the hooks, which decide what stays shown and what is
// read again. Only the server is a fake.
const server = vi.hoisted(() => ({
  nodeRuns: vi.fn(),
  subRuns: vi.fn(),
  child: vi.fn(),
  stream: vi.fn(),
  rereadTail: vi.fn(),
  fullLog: vi.fn(),
}));
vi.mock('@/hooks/api', async () => {
  const { createQueryHook } = await import('swr-openapi');
  const GET = async (_: string, { params }: Init) =>
    server.nodeRuns(params.query, params.path);
  const client = {
    GET: async (_: string, { params }: SubRunsInit) =>
      server.subRuns(params.query),
  };
  return {
    useQuery: createQueryHook({ GET } as never, '/'),
    useClient: () => client,
  };
});
vi.mock(
  '@/features/dag-runs/hooks/dagRunDetailsRequest',
  async (importOriginal) => ({
    ...(await importOriginal<object>()),
    fetchDAGRunDetails: ({
      subDAGRunId,
      ...target
    }: Target & { subDAGRunId: string }) => server.child(subDAGRunId, target),
  })
);
vi.mock('@/hooks/useSSE', async (importOriginal) => ({
  ...(await importOriginal<object>()),
  useSSE: () => server.stream(),
}));
vi.mock('@/contexts/RemoteNodeContext', () => ({
  useRemoteNode: () => 'local',
}));
vi.mock('@/hooks/usePrefersReducedMotion', () => ({
  usePrefersReducedMotion: () => true,
}));
vi.mock('@/features/dags/hooks/useStepLogTail', () => ({
  useStepLogTail: (
    { dagRunId, stepName }: { dagRunId: string; stepName: string },
    { stream, live }: { stream: string; live: boolean }
  ) => ({
    data: {
      content: `${dagRunId} ${stepName} ${stream}${live ? ' live' : ''}`,
    },
    retry: () => server.rereadTail(stream),
  }),
}));
vi.mock('@/features/dags/components/dag-execution/StepLog', () => ({
  default: ({ dagRunId }: { dagRunId: string }) => {
    useEffect(() => void server.fullLog(dagRunId), [dagRunId]);
    return <span>full {dagRunId}</span>;
  },
}));

const { failed, running, succeeded, not_started, disabled } = NodeRunStatus;

const notFound = () =>
  Object.assign(new Error('not found'), { response: { status: 404 } });

const log = (name: string) => ({
  stdout: `${name}.out`,
  stderr: `${name}.err`,
});

/** A page of hosts, in the order that the server gives them. */
function hosts(statuses: Record<string, NodeRunStatus>, totalPages = 1) {
  return {
    data: {
      steps: [],
      pagination: { totalPages },
      items: Object.entries(statuses).map(([name, status]) => ({
        node: name,
        runs: [{ step: 'rollout', status, dagRunId: `run-${name}` }],
      })),
    },
  };
}

function childRun(id: string, extra: Partial<ApiDAGRunDetails> = {}) {
  return run(id, [node('deploy', undefined, log('deploy'))], undefined, extra);
}

/** The parent run. Its counts change with each step of the run. */
function show(tick = 0, extra: Partial<ApiDAGRunDetails> = {}) {
  const step = node('rollout', NodeStatus.Running, {
    ...log('rollout'),
    nodeRuns: { total: 100, succeeded: tick, failed: 0, running: 1 },
  });
  return (
    <SWRConfig value={cache}>
      <ChildRunsOutput
        details={run('root', [step], Status.Running, extra)}
        step={step}
      />
    </SWRConfig>
  );
}

const output = (host: string) => screen.findByRole('region', { name: host });
const row = (host: string) =>
  within(screen.getByRole('list', { name: 'Nodes' })).getByText(host);
const openHosts = () =>
  screen.getAllByRole('region').map((el) => el.getAttribute('aria-label'));

let cache: { provider: () => Map<string, never> };

beforeEach(() => {
  const entries = new Map<string, never>();
  cache = { provider: () => entries };
  server.nodeRuns.mockReset();
  server.subRuns.mockReset();
  server.child.mockReset().mockImplementation(async (id) => childRun(id));
  server.stream.mockReset().mockReturnValue(idleSSE);
  server.rereadTail.mockReset();
  server.fullLog.mockReset();
});
afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
});

/** Hides or shows the browser tab. */
function setHidden(hidden: boolean) {
  vi.spyOn(document, 'visibilityState', 'get').mockReturnValue(
    hidden ? 'hidden' : 'visible'
  );
  act(() => void document.dispatchEvent(new Event('visibilitychange')));
}

describe('the output of a step with nodes', () => {
  it('opens the first host and reads no other', async () => {
    server.nodeRuns.mockResolvedValue(
      hosts({ 'web-3': failed, 'web-1': running, 'web-2': running })
    );
    render(show(0, { rootDAGRunName: 'top', rootDAGRunId: 'top-id' }));
    expect(await screen.findByText('run-web-3 deploy stdout')).toBeVisible();
    expect(screen.getByText('run-web-3 deploy stderr')).toBeVisible();
    expect(openHosts()).toEqual(['web-3']);
    expect(server.child.mock.calls).toEqual([
      [
        'run-web-3',
        expect.objectContaining({
          parentName: 'top',
          parentDAGRunId: 'top-id',
        }),
      ],
    ]);
  });

  it('follows a live run to the next host until the reader uses it', async () => {
    server.nodeRuns.mockResolvedValue(
      hosts({ 'web-1': running, 'web-2': not_started })
    );
    const view = render(show(0));
    await output('web-1');

    server.nodeRuns.mockResolvedValue(
      hosts({ 'web-2': running, 'web-1': succeeded })
    );
    view.rerender(show(1));
    await output('web-2');
    expect(openHosts()).toEqual(['web-2']);

    fireEvent.wheel(await screen.findByText(/^run-web-2 deploy stdout/));
    server.nodeRuns.mockResolvedValue(
      hosts({ 'web-3': failed, 'web-1': succeeded, 'web-2': succeeded })
    );
    view.rerender(show(2));
    await vi.waitFor(() => expect(row('web-3')).toBeVisible());
    expect(openHosts()).toEqual(['web-2']);
  });

  // The server puts failed hosts first and running ones next: a host leaves
  // the page as it succeeds, or as others fail.
  it.each([
    ['it succeeds', succeeded],
    ['others fail', running],
  ])('keeps the open host when it leaves the page as %s', async (_, now) => {
    server.nodeRuns.mockResolvedValue(
      hosts({ 'web-1': running, 'web-2': running }, 2)
    );
    const view = render(show(0));
    await output('web-1');
    fireEvent.click(await screen.findByText('Full log'));
    expect(screen.getByText('full run-web-1')).toBeVisible();

    server.nodeRuns.mockImplementation(({ node }: Query) =>
      node === 'web-1'
        ? hosts({ 'web-1': now })
        : hosts({ 'web-3': failed, 'web-2': running }, 2)
    );
    view.rerender(show(1));
    await vi.waitFor(() => expect(row('web-3')).toBeVisible());
    expect(screen.getByText('full run-web-1')).toBeVisible();
    // Its own read tells how it goes on.
    const header = within(await output('web-1'));
    expect(
      await header.findByText(now === succeeded ? 'Succeeded' : /running/i)
    ).toBeVisible();
  });

  it('keeps the open host when the list shows other hosts', async () => {
    server.nodeRuns.mockImplementation(({ node, page, failedOnly }: Query) =>
      node === 'web-1' || (page === 1 && !failedOnly)
        ? hosts({ 'web-1': succeeded }, 2)
        : hosts(failedOnly ? { 'web-9': failed } : { 'web-2': succeeded }, 2)
    );
    render(show());
    expect(await screen.findByText('run-web-1 deploy stdout')).toBeVisible();

    fireEvent.click(screen.getByText('Next'));
    await vi.waitFor(() => expect(row('web-2')).toBeVisible());
    expect(openHosts()).toEqual(['web-1']);

    // A filter starts again at its first page.
    fireEvent.click(screen.getByLabelText('Failed only'));
    await vi.waitFor(() => expect(row('web-9')).toBeVisible());
    expect(server.nodeRuns).toHaveBeenCalledWith(
      expect.objectContaining({ step: 'rollout', failedOnly: true, page: 1 }),
      expect.anything()
    );
    expect(openHosts()).toEqual(['web-1']);

    fireEvent.click(row('web-9'));
    expect(openHosts()).toEqual(['web-9']);
  });

  it('searches the hosts by a part of their name', async () => {
    server.nodeRuns.mockImplementation(({ q }: Query) =>
      hosts(q === 'b-2' ? { 'web-2': succeeded } : { 'web-1': succeeded })
    );
    render(show());
    await output('web-1');

    fireEvent.change(screen.getByRole('searchbox'), {
      target: { value: ' b-2 ' },
    });
    await vi.waitFor(() => expect(row('web-2')).toBeVisible());
    expect(openHosts()).toEqual(['web-1']);
  });

  it('compares up to four hosts', async () => {
    server.nodeRuns.mockResolvedValue(
      hosts({
        'web-1': succeeded,
        'web-2': succeeded,
        'web-3': succeeded,
        'web-4': succeeded,
        'web-5': succeeded,
      })
    );
    render(show());
    await output('web-1');
    expect(screen.queryByRole('button', { name: /^Close/ })).toBeNull();

    for (const host of ['web-3', 'web-2', 'web-5']) {
      fireEvent.click(screen.getByRole('button', { name: `Compare ${host}` }));
    }
    expect(openHosts()).toEqual(['web-1', 'web-3', 'web-2', 'web-5']);
    expect(screen.queryByRole('button', { name: /^Compare/ })).toBeNull();

    fireEvent.click(screen.getByRole('button', { name: 'Close web-1' }));
    expect(openHosts()).toEqual(['web-3', 'web-2', 'web-5']);
  });

  it('reads no child run of a host that did not run', async () => {
    server.nodeRuns.mockResolvedValue(hosts({ 'web-1': disabled }));
    render(show());
    expect(
      within(await output('web-1')).getByText('No output recorded.')
    ).toBeVisible();
    expect(server.child).not.toHaveBeenCalled();
  });

  it('keeps the hosts when they cannot be read again, and retries', async () => {
    server.nodeRuns.mockResolvedValueOnce(hosts({ 'web-1': succeeded }));
    const view = render(show(0));
    expect(await screen.findByText('run-web-1 deploy stdout')).toBeVisible();

    server.nodeRuns.mockResolvedValueOnce({ error: { message: 'down' } });
    view.rerender(show(1));
    expect(
      await screen.findByText('Could not load the node runs.')
    ).toBeVisible();
    expect(screen.getByText('run-web-1 deploy stdout')).toBeVisible();

    server.nodeRuns.mockResolvedValueOnce(
      hosts({ 'web-1': succeeded, 'web-2': succeeded })
    );
    fireEvent.click(screen.getByText('Retry'));
    await vi.waitFor(() => expect(row('web-2')).toBeVisible());
    expect(screen.queryByText('Could not load the node runs.')).toBeNull();
  });

  describe('the child run of a running host', () => {
    beforeEach(() => {
      vi.useFakeTimers({ shouldAdvanceTime: true });
      server.nodeRuns.mockResolvedValue(hosts({ 'web-1': running }));
    });

    // A host is running for a moment before its child run is recorded.
    it.each([
      ['with a live stream', connectedSSE],
      ['without a live stream', idleSSE],
    ])('is waited for %s', async (_, stream) => {
      server.stream.mockReturnValue(stream);
      server.child.mockRejectedValueOnce(notFound());
      render(show());
      expect(await screen.findByText('Waiting for execution...')).toBeVisible();
      expect(screen.queryByText('Failed to load DAG run details')).toBeNull();

      await act(() => vi.advanceTimersByTimeAsync(1000));
      expect(await screen.findByText('run-web-1 deploy stdout')).toBeVisible();
    });

    it('is polled only without a live stream, until it ends', async () => {
      const live = childRun('run-web-1', { status: Status.Running });
      server.child.mockResolvedValue(live);
      server.stream.mockReturnValue(connectedSSE);
      const view = render(show(0));
      await screen.findByText(/^run-web-1 deploy stdout/);
      await act(() => vi.advanceTimersByTimeAsync(10_000));
      expect(server.child).toHaveBeenCalledTimes(1);

      server.stream.mockReturnValue(idleSSE);
      view.rerender(show(0));
      await act(() => vi.advanceTimersByTimeAsync(4000));
      expect(server.child.mock.calls.length).toBeGreaterThan(1);

      server.child.mockResolvedValue(childRun('run-web-1'));
      server.nodeRuns.mockResolvedValue(hosts({ 'web-1': succeeded }));
      view.rerender(show(1));
      await screen.findByText('Succeeded');
      const reads = server.child.mock.calls.length;
      await act(() => vi.advanceTimersByTimeAsync(10_000));
      expect(server.child.mock.calls.length).toBeLessThanOrEqual(reads + 1);
    });

    it('is the one of the new run when the host runs again meanwhile', async () => {
      let answer = (_: ApiDAGRunDetails) => {};
      server.child.mockImplementation((id) =>
        id === 'run-web-1'
          ? new Promise((resolve) => (answer = resolve))
          : Promise.resolve(childRun(id))
      );
      const view = render(show(0));
      await vi.waitFor(() => expect(server.child).toHaveBeenCalled());

      const again = hosts({ 'web-1': running });
      again.data.items[0]!.runs[0]!.dagRunId = 'run-again';
      server.nodeRuns.mockResolvedValue(again);
      view.rerender(show(1));
      await act(() => vi.advanceTimersByTimeAsync(4000));
      await act(async () => answer(childRun('run-web-1')));
      expect(await screen.findByText(/^run-again deploy stdout/)).toBeVisible();
    });

    it('keeps the step that the reader scrolled', async () => {
      server.child
        .mockResolvedValueOnce(
          childRun('run-web-1', {
            status: Status.Running,
            nodes: [
              node('build', NodeStatus.Running, log('build')),
              node('deploy', NodeStatus.NotStarted),
            ],
          })
        )
        .mockResolvedValue(
          childRun('run-web-1', {
            status: Status.Running,
            nodes: [
              node('build', NodeStatus.Success, log('build')),
              node('deploy', NodeStatus.Running, log('deploy')),
            ],
          })
        );
      render(show());
      fireEvent.wheel(await screen.findByText('run-web-1 build stdout live'));

      await act(() => vi.advanceTimersByTimeAsync(2000));
      // The picker shows once the second step has a log.
      expect(await screen.findByRole('combobox')).toHaveValue('build');
      expect(screen.getByText('run-web-1 build stdout')).toBeVisible();
    });
  });

  // The log of such a step has its own lines, besides what its child runs print.
  it('leads from a step of a host to its child runs, next to its log', async () => {
    server.nodeRuns.mockResolvedValue(hosts({ 'web-1': succeeded }));
    server.child.mockImplementation(async (id) =>
      id === 'run-web-1'
        ? childRun(id, {
            nodes: [
              node('fetch', undefined, {
                ...log('fetch'),
                step: { call: 'fetch', executorConfig: { type: 'dag' } },
                subRuns: [{ dagRunId: 'run-leaf', dagName: 'fetch' }],
              }),
            ],
          })
        : childRun(id)
    );
    render(show());
    expect(await screen.findByText('run-web-1 fetch stdout')).toBeVisible();
    expect(screen.getByText('Full log')).toBeVisible();

    fireEvent.click(screen.getByRole('button', { name: 'Show output' }));
    expect(await screen.findByText('run-leaf deploy stdout')).toBeVisible();
    expect(openHosts()).toEqual(['fetch']);
  });

  it('offers the handlers of a child run next to its steps', async () => {
    server.nodeRuns.mockResolvedValue(hosts({ 'web-1': succeeded }));
    server.child.mockImplementation(async (id) =>
      childRun(id, { onExit: node('cleanup', undefined, log('cleanup')) })
    );
    render(show());
    fireEvent.change(await screen.findByRole('combobox'), {
      target: { value: 'cleanup' },
    });
    expect(screen.getByText('run-web-1 cleanup stdout')).toBeVisible();
  });
});

describe('the output of a dag.run step', () => {
  const { Running, Success, Failed, Aborted } = NodeStatus;
  const REGIONS = ['us', 'eu', 'asia'];

  /** A parallel dag.run step, with the statuses that its details tell. */
  function reports(
    status: NodeStatus,
    regions: string[] = REGIONS,
    statuses: Record<string, Status> = {},
    extra: Record<string, unknown> = {}
  ) {
    return node('reports', status, {
      ...log('reports'),
      step: { call: 'report', executorConfig: { type: 'parallel' } },
      subRuns: regions.map((region) => ({
        dagRunId: `run-${region}`,
        dagName: 'report',
        params: `region=${region}`,
        status: statuses[region],
      })),
      ...extra,
    });
  }

  function output(step: ApiNode) {
    return (
      <SWRConfig value={cache}>
        <ChildRunsOutput
          details={run('root', [step], Status.Running)}
          step={step}
        />
      </SWRConfig>
    );
  }

  /** The list of child runs as the server has it. */
  function serve(runs: Record<string, object>) {
    server.subRuns.mockImplementation(({ subDAGRunId }) => ({
      data: {
        subRuns: Object.entries(runs)
          .map(([region, rest]) => ({ dagRunId: `run-${region}`, ...rest }))
          .filter(({ dagRunId }) => subDAGRunId?.includes(dagRunId) ?? true),
      },
    }));
  }

  const list = () => screen.findByRole('list', { name: 'Sub-runs' });
  const rows = async () =>
    within(await list())
      .getAllByRole('listitem')
      .map((el) => el.textContent);
  const asked = () =>
    server.subRuns.mock.calls.map(([query]) => query.subDAGRunId);

  it('opens the failed run of an ended step without reading the list', async () => {
    render(
      output(
        reports(Failed, REGIONS, {
          us: Status.Success,
          eu: Status.Failed,
          asia: Status.Success,
        })
      )
    );
    expect(await screen.findByText('run-eu deploy stdout')).toBeVisible();
    expect(await rows()).toEqual(['region=eu', 'region=us', 'region=asia']);

    fireEvent.click(within(await list()).getByText('region=us'));
    expect(await screen.findByText('run-us deploy stdout')).toBeVisible();
    expect(openHosts()).toEqual(['region=us']);
    expect(server.subRuns).not.toHaveBeenCalled();
  });

  it('shows one child run without a list once it is recorded', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    server.child.mockRejectedValueOnce(notFound());
    render(output(reports(Running, ['us'])));
    expect(await screen.findByText('Waiting for execution...')).toBeVisible();

    await act(() => vi.advanceTimersByTimeAsync(1000));
    expect(await screen.findByText('run-us deploy stdout')).toBeVisible();
    expect(openHosts()).toEqual(['report region=us']);
    expect(screen.queryByRole('list')).toBeNull();
    expect(server.subRuns).not.toHaveBeenCalled();
  });

  // A person can change a child run after the step recorded its status.
  it('shows the status of an open run in place of the recorded one', async () => {
    render(
      output(
        reports(Failed, REGIONS, {
          us: Status.Success,
          eu: Status.Failed,
          asia: Status.Success,
        })
      )
    );
    const eu = within(await screen.findByRole('region'));
    expect(await eu.findByText('Succeeded')).toBeVisible();
  });

  it('says that a run that never started has no output', async () => {
    server.child.mockRejectedValue(notFound());
    render(output(reports(Failed, ['us'], { us: Status.Failed })));
    expect(await screen.findByText('No output recorded.')).toBeVisible();
  });

  it('numbers the runs of a repeated step, whose params are equal', async () => {
    serve({ us: { status: Status.Success }, old: { status: Status.Failed } });
    const step = reports(Success, ['us']);
    step.subRunsRepeated = [
      { dagRunId: 'run-old', dagName: 'report', params: 'region=us' },
    ];
    render(output(step));
    expect(await rows()).toEqual(['#02 region=us', '#01 region=us']);
  });

  it('pages and searches the runs that it has', async () => {
    const regions = Array.from({ length: 120 }, (_, i) => `r${i + 1}`);
    const all = Object.fromEntries(regions.map((r) => [r, Status.Success]));
    render(output(reports(Failed, regions, { ...all, r120: Status.Failed })));
    expect(await rows()).toHaveLength(50);
    expect((await rows())[0]).toBe('region=r120');

    fireEvent.click(screen.getByText('Next'));
    fireEvent.click(screen.getByText('Next'));
    expect(await rows()).toHaveLength(20);

    fireEvent.change(screen.getByRole('searchbox'), {
      target: { value: 'R11' },
    });
    await vi.waitFor(async () => expect(await rows()).toHaveLength(11));
    fireEvent.click(screen.getByLabelText('Failed only'));
    expect(
      screen.getByText('No sub-runs match the selected filter')
    ).toBeVisible();
  });

  describe('reads the list', () => {
    beforeEach(() => {
      vi.useFakeTimers({ shouldAdvanceTime: true });
      server.stream.mockReturnValue(connectedSSE);
    });
    const wait = (ms: number) =>
      act(async () => void (await vi.advanceTimersByTimeAsync(ms)));

    it('once for an aborted step', async () => {
      serve({ us: { status: Status.Success }, eu: { status: Status.Aborted } });
      render(output(reports(Aborted)));
      expect(await rows()).toEqual(['region=eu', 'region=us', 'region=asia']);
      await wait(10_000);
      setHidden(true);
      setHidden(false);
      await wait(10_000);
      expect(asked()).toEqual([undefined]);
    });

    it('once and then without the runs that succeeded, until the step ends', async () => {
      serve({ us: { status: Status.Success }, eu: { status: Status.Running } });
      const view = render(output(reports(Running)));
      expect(await rows()).toEqual(['region=eu', 'region=us', 'region=asia']);
      expect(asked()).toEqual([undefined]);

      serve({
        eu: { status: Status.Success },
        asia: { status: Status.Failed },
      });
      await wait(3000);
      await wait(3000);
      expect(asked().slice(1)).toEqual([['run-eu', 'run-asia'], ['run-asia']]);
      expect(await rows()).toEqual(['region=asia', 'region=us', 'region=eu']);

      view.rerender(
        output(
          reports(Failed, REGIONS, {
            us: Status.Success,
            eu: Status.Success,
            asia: Status.Failed,
          })
        )
      );
      await wait(10_000);
      expect(asked()).toHaveLength(3);
    });

    it('for 50 runs at most, the open ones first', async () => {
      const regions = Array.from({ length: 200 }, (_, i) => `r${i + 1}`);
      serve({ r1: { status: Status.Running } });
      render(output(reports(Running, regions)));
      expect(await rows()).toHaveLength(50);
      fireEvent.click(screen.getByText('Next'));
      fireEvent.click(within(await list()).getByText('region=r90'));

      await wait(3000);
      const polled = asked()[1];
      expect(polled).toHaveLength(50);
      expect(polled.slice(0, 3)).toEqual(['run-r90', 'run-r1', 'run-r2']);
    });

    // A failed run can run again, also when a person retries it alone.
    it('for the runs with a failure in turns, behind those that go on', async () => {
      const ids = (from: number, to: number) =>
        Array.from({ length: to - from + 1 }, (_, i) => `r${from + i}`);
      const all = (regions: string[], status: Status) =>
        Object.fromEntries(regions.map((region) => [region, { status }]));
      serve({
        ...all(ids(1, 30), Status.Failed),
        ...all(ids(31, 60), Status.PartialSuccess),
        ...all(ids(61, 90), Status.Running),
        ...all(ids(91, 99), Status.Success),
      });
      render(output(reports(Running, ids(1, 99))));
      await list();
      await wait(3000);
      await wait(3000);
      // The first one is open.
      const poll = (failedOnes: string[]) =>
        ['r1', ...ids(61, 90), ...failedOnes].map((id) => `run-${id}`);
      expect(asked().slice(1)).toEqual([poll(ids(2, 20)), poll(ids(21, 39))]);
    });

    it('once more when a step that waits is stopped', async () => {
      serve({ us: { status: Status.Waiting }, eu: { status: Status.Success } });
      const view = render(output(reports(NodeStatus.Waiting, ['us', 'eu'])));
      await list();
      await wait(10_000);
      expect(asked()).toEqual([undefined]);

      serve({ us: { status: Status.Aborted }, eu: { status: Status.Success } });
      view.rerender(output(reports(Aborted, ['us', 'eu'])));
      await wait(10_000);
      expect(asked()).toEqual([undefined, undefined]);
      fireEvent.click(screen.getByLabelText('Failed only'));
      expect(await rows()).toEqual(['region=us']);
    });

    it('not while the browser tab is hidden, and then once', async () => {
      setHidden(true);
      serve({ us: { status: Status.Running } });
      render(output(reports(Running)));
      await wait(10_000);
      expect(asked()).toEqual([]);

      setHidden(false);
      await list();
      expect(asked()).toEqual([undefined]);
      setHidden(true);
      await wait(10_000);
      expect(asked()).toHaveLength(1);
      expect(await rows()).toHaveLength(3);
    });
  });

  describe('an open child run without a live stream', () => {
    beforeEach(() => void vi.useFakeTimers({ shouldAdvanceTime: true }));
    const wait = (ms: number) =>
      act(async () => void (await vi.advanceTimersByTimeAsync(ms)));
    const reads = (id: string) =>
      server.child.mock.calls.filter(([read]) => read === id).length;
    /** A child run whose step has the status that fits. */
    const child = (id: string, status: Status, step: NodeStatus, at = '') =>
      childRun(id, {
        status,
        nodes: [node('deploy', step, { ...log('deploy'), startedAt: at })],
      });
    /** A child run whose only step has the child run `run-leaf`. */
    const caller = (id: string) =>
      childRun(id, {
        nodes: [
          node('fetch', Success, {
            ...log('fetch'),
            step: { call: 'fetch', executorConfig: { type: 'dag' } },
            subRuns: [{ dagRunId: 'run-leaf', dagName: 'fetch' }],
          }),
        ],
      });

    it('is read while it waits and after it resumed, until it ends', async () => {
      server.child.mockResolvedValue(
        child('run-us', Status.Waiting, NodeStatus.Waiting)
      );
      render(output(reports(NodeStatus.Waiting, ['us'])));
      expect(await screen.findByText('Waiting')).toBeVisible();

      server.child.mockResolvedValue(child('run-us', Status.Running, Running));
      await wait(2000);
      expect(screen.getByText('run-us deploy stdout live')).toBeVisible();

      server.child.mockResolvedValue(child('run-us', Status.Success, Success));
      await wait(2000);
      expect(screen.getByText('run-us deploy stdout')).toBeVisible();
      const before = reads('run-us');
      await wait(10_000);
      expect(reads('run-us')).toBe(before);
    });

    it('is read again when the list has another end for it', async () => {
      server.child.mockResolvedValue(
        child('run-eu', Status.Failed, Failed, '2026-01-15T02:00:00Z')
      );
      serve({ us: { status: Status.Running }, eu: { status: Status.Failed } });
      render(output(reports(Running, ['us', 'eu'])));
      fireEvent.click(await screen.findByText('run-eu deploy stdout'));
      expect(server.rereadTail).not.toHaveBeenCalled();

      server.child.mockResolvedValue(
        child('run-eu', Status.Success, Success, '2026-01-15T02:05:00Z')
      );
      serve({ us: { status: Status.Running }, eu: { status: Status.Success } });
      await wait(3000);
      const eu = within(screen.getByRole('region', { name: 'region=eu' }));
      expect(await eu.findByText('Succeeded')).toBeVisible();
      expect(server.rereadTail.mock.calls).toEqual([['stdout'], ['stderr']]);
    });

    // A stop or a failure of the step can leave it waiting.
    it.each([
      ['', async () => {}],
      [
        ' on the path',
        async () => {
          fireEvent.click(await screen.findByText('Show output'));
          await screen.findByText('run-leaf deploy stdout');
        },
      ],
    ])('that waits%s is read once after its step ended', async (_, open) => {
      server.child.mockImplementation(async (id) =>
        id === 'run-us'
          ? { ...caller(id), status: Status.Waiting }
          : childRun(id)
      );
      const statuses = { us: Status.Waiting, eu: Status.Success };
      const view = render(
        output(reports(NodeStatus.Waiting, ['us', 'eu'], statuses))
      );
      fireEvent.click(within(await list()).getByText('region=us'));
      await screen.findByText('Show output');
      await open();
      const before = reads('run-us');
      await wait(4000);
      expect(reads('run-us')).toBe(before + 2);

      view.rerender(output(reports(Failed, ['us', 'eu'], statuses)));
      await wait(10_000);
      expect(reads('run-us')).toBe(before + 3);
    });

    it('keeps the full log open when its step ran again', async () => {
      const at = (time: string) =>
        child('run-us', Status.Running, Running, `2026-01-15T02:${time}:00Z`);
      server.child.mockResolvedValue(at('00'));
      render(output(reports(Running, ['us'])));
      fireEvent.click(await screen.findByText('Full log'));
      await wait(10_000);
      expect(server.fullLog).toHaveBeenCalledTimes(1);

      server.child.mockResolvedValue(at('05'));
      await wait(2000);
      expect(server.fullLog).toHaveBeenCalledTimes(2);
      expect(screen.getByText('full run-us')).toBeVisible();
    });

    // A stop leaves it queued.
    it.each([
      ['is followed while its step runs', Running, 'stdout live'],
      ['is read once after its step was stopped', Aborted, 'stdout'],
    ])('that waits for a retry %s', async (_, status, tail) => {
      server.child.mockResolvedValue(
        child('run-us', Status.Queued, NodeStatus.Retrying)
      );
      serve({ us: { status: Status.Queued }, eu: { status: Status.Success } });
      render(output(reports(status, ['us', 'eu'])));
      fireEvent.click(within(await list()).getByText('region=us'));
      expect(await screen.findByText(`run-us deploy ${tail}`)).toBeVisible();
      const us = within(screen.getByRole('region', { name: 'region=us' }));
      expect(us.getByText('Queued')).toBeVisible();

      await wait(10_000);
      if (status === Aborted) expect(reads('run-us')).toBe(1);
      else expect(reads('run-us')).toBeGreaterThan(3);
    });

    it('is followed on the path while it waits, until it ends', async () => {
      const serveCaller = (status: Status) =>
        server.child.mockImplementation(async (id) =>
          id === 'run-us' ? { ...caller(id), status } : childRun(id)
        );
      serveCaller(Status.Waiting);
      render(output(reports(NodeStatus.Waiting, ['us'])));
      fireEvent.click(await screen.findByText('Show output'));
      await screen.findByText('run-leaf deploy stdout');
      const opened = reads('run-us');
      await wait(4000);
      expect(reads('run-us')).toBe(opened + 2);

      serveCaller(Status.Success);
      await wait(10_000);
      expect(reads('run-us')).toBe(opened + 3);
    });

    it('says once that a run on the path is gone', async () => {
      server.child.mockImplementation(async (id) => ({
        ...caller(id),
        status: Status.Running,
      }));
      render(output(reports(Running, ['us'])));
      const button = await screen.findByText('Show output');
      server.child.mockRejectedValue(notFound());
      const before = reads('run-us');
      fireEvent.click(button);
      expect(await screen.findByText('Run not found')).toBeVisible();
      await wait(10_000);
      expect(reads('run-us')).toBe(before + 1);
    });
  });

  it('opens the child runs of a child run in its place, with the path back', async () => {
    const statuses = { us: Status.Success, eu: Status.Success };
    server.child.mockImplementation(async (id) =>
      id === 'run-eu'
        ? childRun(id, {
            nodes: [
              node('fetch', Success, {
                ...log('fetch'),
                step: { call: 'fetch', executorConfig: { type: 'dag' } },
                subRuns: [{ dagRunId: 'run-leaf', dagName: 'fetch' }],
              }),
            ],
          })
        : childRun(id)
    );
    render(output(reports(Success, ['us', 'eu'], statuses)));
    fireEvent.click(within(await list()).getByText('region=eu'));
    expect(
      await screen.findByText('This step ran fetch as a sub-run.')
    ).toBeVisible();
    expect(screen.getByText('run-eu fetch stdout')).toBeVisible();

    fireEvent.click(screen.getByRole('button', { name: 'Show output' }));
    expect(await screen.findByText('run-leaf deploy stdout')).toBeVisible();
    expect(openHosts()).toEqual(['fetch']);
    const path = screen.getByRole('navigation', { name: 'breadcrumb' });
    expect(path).toHaveTextContent('reportsregion=eu / fetch');

    fireEvent.click(within(path).getByRole('button', { name: 'reports' }));
    expect(await rows()).toEqual(['region=us', 'region=eu']);
    expect(openHosts()).toEqual(['region=eu']);
  });
});
