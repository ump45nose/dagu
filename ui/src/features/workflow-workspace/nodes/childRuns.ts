// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

import { NodeStatus } from '@/api/v1/schema';

/**
 * A child run of a step, as a list shows it: that of one host for a step with
 * nodes, and that of one set of params for dag.run.
 */
export interface ChildRun {
  /** Tells the run from the others of its step. */
  id: string;
  /** The host or the params. */
  name: string;
  status: NodeStatus;
  /** Says more than the text of `status`, which has no word for it. */
  statusLabel?: string;
  /** The step that the run is known to fail at. */
  failedStep?: string;
  dagName?: string;
  /** Missing for a run that has nothing to read yet. */
  dagRunId?: string;
}

/** Whether a status tells that the run did not start. */
export function didNotRun(status: NodeStatus): boolean {
  return status === NodeStatus.NotStarted || status === NodeStatus.Skipped;
}
