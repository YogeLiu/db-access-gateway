import { useEffect, useState } from 'react'
import { api } from './api'
import type { AuditPage } from './types'

const emptyPage: AuditPage = { items: [], page_size: 20, next_cursor: '' }

export type AuditPagination = { page: number; hasNext: boolean; loading: boolean }

export function useAudits(enabled: boolean, overview: boolean) {
  const [cursors, setCursors] = useState([''])
  const [revision, setRevision] = useState(0)
  const [data, setData] = useState<AuditPage>(emptyPage)
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')
  const cursor = overview ? '' : cursors[cursors.length - 1]

  useEffect(() => {
    if (!enabled) {
      setLoading(false)
      setError('')
      return
    }
    const controller = new AbortController()
    setLoading(true)
    setError('')
    setData(emptyPage)
    void api<AuditPage>(`/api/v1/admin/audits?page_size=20&cursor=${cursor}`, { signal: controller.signal })
      .then((page) => { if (!controller.signal.aborted) setData(page) })
      .catch((cause: Error) => { if (!controller.signal.aborted) setError(cause.message) })
      .finally(() => { if (!controller.signal.aborted) setLoading(false) })
    return () => controller.abort()
  }, [enabled, cursor, revision])

  function refresh() {
    setCursors([''])
    setRevision((value) => value + 1)
  }

  function changePage(direction: 'previous' | 'next') {
    if (loading) return
    if (direction === 'previous') {
      setCursors((values) => values.length > 1 ? values.slice(0, -1) : values)
    } else if (data.next_cursor) {
      setCursors((values) => [...values, data.next_cursor])
    }
  }

  return {
    items: enabled ? data.items : [],
    error: enabled ? error : '',
    meta: { page: overview ? 1 : cursors.length, hasNext: !!data.next_cursor, loading } satisfies AuditPagination,
    refresh,
    changePage,
  }
}
