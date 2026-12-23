import { useEffect, useMemo, useState } from 'react'

// Pass a module-level matches function; an inline one defeats the memo.
export function useClientPagination<T>(
  items: T[],
  query: string,
  matches: (item: T, normalizedQuery: string) => boolean,
  pageSize = 8,
) {
  const [page, setPage] = useState(1)
  const filtered = useMemo(() => {
    const normalizedQuery = query.trim().toLowerCase()
    return normalizedQuery ? items.filter((item) => matches(item, normalizedQuery)) : items
  }, [items, matches, query])
  const totalPages = Math.max(1, Math.ceil(filtered.length / pageSize))
  const rows = filtered.slice((page - 1) * pageSize, page * pageSize)

  useEffect(() => setPage(1), [query])
  useEffect(() => {
    if (page > totalPages) setPage(totalPages)
  }, [page, totalPages])

  return { page, setPage, rows, total: filtered.length, totalPages }
}

export function matchesText(values: (string | undefined)[], normalizedQuery: string) {
  return values.some((value) => value?.toLowerCase().includes(normalizedQuery))
}
