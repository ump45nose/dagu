// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

import { Fragment, useRef, type ReactNode } from 'react';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { useI18n } from '@/i18n/I18nProvider';
import { ChildRunList } from './ChildRunList';
import type { ChildRun } from './childRuns';
import type { useListFilter } from './listFilter';
import { LoadFailure } from './LoadFailure';
import type { useOpenRuns } from './openRuns';
import { holdOnUse } from './shownStep';

/** The texts of a list of child runs, in the language of the reader. */
type ListTexts = {
  label: string;
  search: string;
  loading: string;
  failure: string;
  empty: string;
};

/**
 * The list of the child runs of a step, failed ones first, next to the output
 * of the open ones. The list changes with the run and the search. An open run
 * stays, so that nothing moves what the reader reads.
 */
export function ChildRunsView({
  texts,
  runs,
  listed = true,
  filter,
  page,
  lastPage,
  selection,
  error,
  onRetry,
  renderOutput,
}: {
  texts: ListTexts;
  /** The page of the list that shows, undefined before the first read. */
  runs: ChildRun[] | undefined;
  /** False shows the output without the list. */
  listed?: boolean;
  filter: ReturnType<typeof useListFilter>;
  page: number;
  /** The number of the last page, undefined before the first read. */
  lastPage: number | undefined;
  selection: ReturnType<typeof useOpenRuns>;
  /** Why the list could not be read. */
  error: unknown;
  onRetry(): void;
  /** Without `onClose`, the output cannot be closed. */
  renderOutput(id: string, onClose?: () => void): ReactNode;
}) {
  const { ts } = useI18n();
  const { open, hold, show, compare, close } = selection;
  const list = useRef<HTMLDivElement>(null);
  const turnTo = (next: number) => {
    filter.setPage(next);
    if (list.current) list.current.scrollTop = 0;
  };

  return (
    <div className="@container h-full text-xs" {...holdOnUse(hold)}>
      <div className="flex flex-col gap-2 @2xl:h-full @2xl:flex-row">
        {listed && (
          <div className="flex shrink-0 flex-col gap-1.5 @2xl:w-64">
            <div className="flex shrink-0 items-center gap-2">
              <Input
                type="search"
                aria-label={texts.search}
                placeholder={texts.search}
                className="h-7 flex-1 px-2"
                value={filter.search}
                onChange={(e) => filter.setSearch(e.target.value)}
              />
              <label className="flex items-center gap-1 whitespace-nowrap">
                <input
                  type="checkbox"
                  checked={filter.failedOnly}
                  onChange={(e) => filter.setFailedOnly(e.target.checked)}
                />
                {ts('Failed only')}
              </label>
            </div>
            {!!error && (
              <LoadFailure onRetry={onRetry}>{texts.failure}</LoadFailure>
            )}
            {!runs && !error && <p>{texts.loading}</p>}
            {runs?.length === 0 && <p>{texts.empty}</p>}
            {/* The dock is short: the pager scrolls with the list. */}
            <div
              ref={list}
              className="max-h-40 min-h-0 overflow-y-auto @2xl:max-h-none @2xl:flex-1"
            >
              <ChildRunList
                label={texts.label}
                runs={runs ?? []}
                open={open}
                onShow={show}
                onCompare={compare}
              />
              {lastPage !== undefined && lastPage > 1 && (
                <div className="flex items-center justify-between gap-2 py-1 tabular-nums">
                  <Button
                    type="button"
                    size="xs"
                    variant="outline"
                    disabled={page <= 1}
                    onClick={() => turnTo(page - 1)}
                  >
                    {ts('Previous')}
                  </Button>
                  {page} / {lastPage}
                  <Button
                    type="button"
                    size="xs"
                    variant="outline"
                    disabled={page >= lastPage}
                    onClick={() => turnTo(page + 1)}
                  >
                    {ts('Next')}
                  </Button>
                </div>
              )}
            </div>
          </div>
        )}
        <div className="grid min-w-0 flex-1 content-start gap-2 @2xl:grid-cols-[repeat(auto-fit,minmax(20rem,1fr))] @2xl:overflow-y-auto">
          {open.map((id) => (
            <Fragment key={id}>
              {renderOutput(id, open.length > 1 ? () => close(id) : undefined)}
            </Fragment>
          ))}
        </div>
      </div>
    </div>
  );
}
