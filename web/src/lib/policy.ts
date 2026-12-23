import type { Action } from '../types'

export const actions: { value: Action; label: string }[] = [
  { value: 'schema_read', label: '查看结构' },
  { value: 'query_read', label: '只读查询' },
  { value: 'query_write', label: '写入查询' },
]

export const deniedOutcomes = ['DENIED', 'REJECTED', 'FAILED']
