// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

import { useState } from 'react';
import { useDebouncedValue } from '@/hooks/useDebouncedValue';

const SEARCH_DELAY_MS = 250;

/**
 * What the reader narrowed a list of child runs to. `q` is the search once
 * the typing paused. A new search or filter starts at the first page.
 */
export function useListFilter() {
  const [failedOnly, setFailedOnly] = useState(false);
  const [page, setPage] = useState(1);
  const [search, setSearch] = useState('');
  return {
    failedOnly,
    page,
    search,
    q: useDebouncedValue(search.trim(), SEARCH_DELAY_MS),
    setPage,
    setFailedOnly: (next: boolean) => {
      setFailedOnly(next);
      setPage(1);
    },
    setSearch: (next: string) => {
      setSearch(next);
      setPage(1);
    },
  };
}
