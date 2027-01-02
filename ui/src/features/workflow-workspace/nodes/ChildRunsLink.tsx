// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

import { Button } from '@/components/ui/button';
import { useI18n } from '@/i18n/I18nProvider';
import type { ApiNode } from '../data/types';
import { matchedNodesText, subRunsText } from '../step/StepSubRunStrip';

/** Tells what a step with child runs ran, and leads to their output. */
export function ChildRunsLink({
  step,
  onOpen,
}: {
  step: ApiNode;
  onOpen(): void;
}) {
  const { ts } = useI18n();
  return (
    <div className="flex flex-wrap items-center gap-2">
      <span className="text-muted-foreground">
        {step.nodeRuns
          ? matchedNodesText(step.nodeRuns, ts)
          : subRunsText(step, ts)}
      </span>
      <Button type="button" size="xs" variant="outline" onClick={onOpen}>
        {ts('Show output')}
      </Button>
    </div>
  );
}
