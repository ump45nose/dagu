// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

import { Plus } from 'lucide-react';
import { IconButton } from '@/components/ui/icon-button';
import { StatusDot } from '@/components/ui/status-dot';
import { useI18n } from '@/i18n/I18nProvider';
import { cn } from '@/lib/utils';
import type { ChildRun } from './childRuns';
import { MAX_OPEN_RUNS } from './openRuns';

/** Chooses the child runs whose output shows: one, or more to compare. */
export function ChildRunList({
  label,
  runs,
  open,
  onShow,
  onCompare,
}: {
  label: string;
  runs: ChildRun[];
  /** The IDs of the runs whose output shows. */
  open: string[];
  onShow(id: string): void;
  onCompare(id: string): void;
}) {
  const { ts } = useI18n();
  return (
    <ul aria-label={label}>
      {runs.map(({ id, name, status, statusLabel, failedStep }) => {
        const isOpen = open.includes(id);
        return (
          <li
            key={id}
            className={cn(
              'flex items-center rounded',
              isOpen ? 'bg-primary/10' : 'hover:bg-muted/60'
            )}
          >
            <button
              type="button"
              aria-pressed={isOpen}
              // The name can be longer than the list is wide.
              title={
                failedStep ? ts('Failed at {step}', { step: failedStep }) : name
              }
              onClick={() => onShow(id)}
              className="flex min-w-0 flex-1 items-center gap-2 rounded px-2 py-1 text-left pointer-coarse:py-2"
            >
              <StatusDot
                kind="step"
                status={status}
                label={statusLabel && ts(statusLabel)}
              />
              <span className="truncate font-mono">{name}</span>
            </button>
            {!isOpen && open.length < MAX_OPEN_RUNS && (
              <IconButton
                icon={Plus}
                size="sm"
                label={ts('Compare {name}', { name })}
                onClick={() => onCompare(id)}
              />
            )}
          </li>
        );
      })}
    </ul>
  );
}
