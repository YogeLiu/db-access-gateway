import { useMemo, useState } from 'react'
import { EmptyState, SearchField, SectionHeader, Status } from '../../components/ui'
import { formatDate } from '../../lib/format'
import { matchesText } from '../../lib/pagination'
import type { Audit } from '../../types'
import type { AuditPagination } from '../../useAudits'

export function Audits({ audits, meta, onPageChange }: { audits: Audit[]; meta: AuditPagination; onPageChange: (direction: 'previous' | 'next') => void }) {
  const [query, setQuery] = useState('')
  const [filter, setFilter] = useState('')
  const outcomes = useMemo(() => Array.from(new Set(audits.map((audit) => audit.outcome))), [audits])
  const rows = useMemo(() => {
    const normalizedQuery = query.trim().toLowerCase()
    return audits.filter((audit) => {
      const matchesStatus = !filter || audit.outcome === filter
      const matchesQuery = !normalizedQuery || matchesText([audit.username, audit.resource_key, audit.sql_text, audit.request_id, audit.error_code], normalizedQuery)
      return matchesStatus && matchesQuery
    })
  }, [audits, filter, query])

  return (
    <div className="pageStack">
      <section className="panel">
        <SectionHeader kicker="请求追踪" title="审计记录" detail="每条记录对应一次请求，展示 SQL 和最终执行结果。搜索和状态筛选仅作用于当前页。" />
        <div className="auditToolbar">
          <SearchField value={query} onChange={setQuery} placeholder="搜索账号、资源、SQL 或 Request ID" />
          <select className="compactSelect" value={filter} onChange={(event) => setFilter(event.target.value)} aria-label="按状态筛选"><option value="">全部状态</option>{outcomes.map((outcome) => <option key={outcome} value={outcome}>{outcome}</option>)}</select>
        </div>
        {meta.loading ? <EmptyState title="正在加载审计记录" /> : rows.length ? <AuditTable audits={rows} /> : <EmptyState title="没有匹配的审计记录" detail="可以尝试清空搜索或切换状态筛选。" />}
        <div className="pagination" aria-label="审计分页">
          <span>按最新记录翻页，不统计全历史总数</span>
          <div className="paginationControls">
            <button type="button" disabled={meta.loading || meta.page <= 1} onClick={() => onPageChange('previous')}>上一页</button>
            <strong>第 {meta.page} 页</strong>
            <button type="button" disabled={meta.loading || !meta.hasNext} onClick={() => onPageChange('next')}>下一页</button>
          </div>
        </div>
      </section>
    </div>
  )
}

export function AuditTable({ audits }: { audits: Audit[] }) {
  return (
    <div className="tableScroll">
      <table className="auditTable">
        <caption className="visuallyHidden">审计记录列表</caption>
        <thead><tr><th>时间</th><th>账号 / 资源</th><th>SQL</th><th>动作</th><th>结果</th><th>行数</th><th>敏感列</th><th>耗时</th><th>Request ID</th></tr></thead>
        <tbody>{audits.map((audit) => (
          <tr key={audit.id}>
            <td>{formatDate(audit.created_at)}</td>
            <td><strong>{audit.username || '—'}</strong><small>{audit.resource_key || '—'}</small></td>
            <td><code className="auditSql">{audit.sql_text || '—'}</code></td>
            <td><code>{audit.action || audit.tool}</code></td>
            <td><Status value={audit.outcome} />{audit.error_code && <small>{audit.error_code}</small>}</td>
            <td>{audit.row_count ?? '—'}<small>{audit.action === 'query_write' ? '影响行数' : '返回行数'}</small>{audit.truncated && <small>已截断：{audit.truncation_reason === 'row_limit' ? '行数上限' : '结果大小上限'}</small>}</td>
            <td><Sensitivity audit={audit} /></td>
            <td>{audit.duration_ms ?? '—'} ms</td>
            <td><code className="dim">{audit.request_id.slice(0, 8)}</code></td>
          </tr>
        ))}</tbody>
      </table>
    </div>
  )
}

const sensitivityUsage: Record<string, string> = { select: '输出', where: '条件', join: '关联', group_by: '分组', having: '分组条件', order_by: '排序', insert: '插入', update: '更新' }
function Sensitivity({ audit }: { audit: Audit }) {
  const refs = audit.sensitive_columns || []
  return <>
    {audit.sensitivity_status === 'unconfigured' ? '未配置敏感列' : audit.sensitivity_status !== 'complete' ? '无法判定' : refs.length ? '涉及敏感列' : '未命中已配置规则'}
    {refs.length > 0 && <details><summary>{refs.length} 项引用</summary>{refs.map((r, i) => <small key={i}><code>{r.table}.{r.column}</code> · {sensitivityUsage[r.usage] || r.usage} · {r.mode}</small>)}</details>}
  </>
}
